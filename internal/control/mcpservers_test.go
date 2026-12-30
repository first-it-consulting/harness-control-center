//go:build unix

package control

import (
	"bytes"
	"encoding/json"
	"io"
	stdlog "log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/first-it-consulting/harness-control-center/internal/credentials"
	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// The catalogue entries the tests share: a remote server with a
// credential, and a local one with a secret reference.
const (
	mcpCatalogGithub = "type: http\nurl: https://api.github.com/mcp\ncredential: github\n"
	mcpCatalogNotes  = "command: notes-server\nenv:\n  TOKEN: {secret: notes-token}\n"
)

// mcpRefAgent is a saved agent that names servers from the catalogue:
// each ref is one line of spec.mcp.servers, as it is written in a file.
// The egress allowlist names the remote servers' hosts: the engine holds
// a server's URL host to it, as it holds any host the agent may reach.
func mcpRefAgent(name string, refs ...string) string {
	doc := strings.Replace(okHarness, "{name: hello, description: says hello}",
		"{name: "+name+", description: names servers}", 1)
	doc += "  mcp:\n    servers:\n"
	for _, ref := range refs {
		doc += "      - " + ref + "\n"
	}
	doc += "  permissions:\n    network:\n      egress: [{host: api.github.com}]\n"
	return doc
}

func mcpPut(ts *testServer, name, entry string) int {
	ts.t.Helper()
	return ts.do(http.MethodPut, "/api/mcp-servers/"+name, map[string]string{"yaml": entry}, nil)
}

// mcpSeedGithubCredential stores the credential mcpCatalogGithub names,
// so a probe of that server can copy it to the runner first. The value
// is a test value, never a real secret.
func mcpSeedGithubCredential(t *testing.T, ts *testServer) {
	t.Helper()
	sec := "test-github-value"
	if code := ts.do(http.MethodPut, "/api/credentials/github", credentialChange{Hosts: []string{"api.github.com"}, Scheme: "https", Port: 443, Header: "Authorization", Secret: &sec}, nil); code != http.StatusOK {
		t.Fatalf("seed credential: %d", code)
	}
}

// mcpFakeRunner is a runner on a unix socket that records what it is
// given and answers the few endpoints a run reads: its status, the job
// and schedule it is handed, and the store its broker reads.
type mcpFakeRunner struct {
	sock      string
	storeFile string
	mu        sync.Mutex
	jobs      []string
	scheds    []string
}

func newMCPFakeRunner(t *testing.T) *mcpFakeRunner {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hcct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f := &mcpFakeRunner{sock: filepath.Join(dir, "f.sock"), storeFile: filepath.Join(dir, "store", "credentials.yaml")}
	// The store file must exist for the Control Center to copy into it.
	if err := os.MkdirAll(filepath.Dir(f.storeFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.storeFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", f.sock)
	if err != nil {
		t.Fatal(err)
	}
	send := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(v); err != nil {
			t.Error(err)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/info", func(w http.ResponseWriter, _ *http.Request) {
		// A harness with no target runs "local" (the spec's default), so
		// the runner says it is the local one.
		send(w, runner.Status{Target: "local"})
	})
	mux.HandleFunc("POST /v1/jobs", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		f.mu.Lock()
		f.jobs = append(f.jobs, string(b))
		f.mu.Unlock()
		send(w, map[string]string{"id": "job1"})
	})
	mux.HandleFunc("POST /v1/schedules", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		f.mu.Lock()
		f.scheds = append(f.scheds, string(b))
		f.mu.Unlock()
		send(w, map[string]string{"id": "sched1"})
	})
	mux.HandleFunc("GET /v1/credentials", func(w http.ResponseWriter, _ *http.Request) {
		send(w, runnerd.CredentialList{Store: f.storeFile})
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ErrorLog: stdlog.New(io.Discard, "", 0)}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return f
}

func TestMCPCatalogueCRUD(t *testing.T) {
	ts := newTestServer(t)
	// An entry that defines nothing is refused.
	if code := mcpPut(ts, "github", "type: http\n"); code != http.StatusBadRequest {
		t.Fatalf("put without a url: %d", code)
	}
	// An entry named differently from its path is refused.
	if code := mcpPut(ts, "github", "name: jira\ntype: http\nurl: https://jira.example.com/mcp\n"); code != http.StatusBadRequest {
		t.Fatalf("put under another name: %d", code)
	}
	if code := mcpPut(ts, "github", mcpCatalogGithub); code != http.StatusOK {
		t.Fatalf("put github: %d", code)
	}
	// The file is owner-only, and an entry carries no name key: the map
	// key is the name.
	path := filepath.Join(ts.dir, "mcp-servers.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("catalogue mode: %v %v", fi, err)
	}
	var file struct {
		Servers map[string]map[string]any `yaml:"servers"`
	}
	if err := yaml.Unmarshal(data, &file); err != nil {
		t.Fatalf("catalogue file: %v\n%s", err, data)
	}
	if _, ok := file.Servers["github"]["name"]; ok {
		t.Error("the entry carries a name key inside itself")
	}
	// The list shows it with its risk and no users yet.
	var list struct {
		Servers []mcpServerView `json:"servers"`
	}
	if code := ts.do(http.MethodGet, "/api/mcp-servers", nil, &list); code != http.StatusOK {
		t.Fatalf("list: %d", code)
	}
	if len(list.Servers) != 1 || list.Servers[0].Name != "github" || list.Servers[0].Risk == "" {
		t.Fatalf("list = %+v", list.Servers)
	}
	// An agent that names it saves: the library resolves references to
	// parse, and saves the document as written.
	if code := ts.do(http.MethodPut, "/api/harnesses", map[string]string{"yaml": mcpRefAgent("uses-github", "{name: github}")}, nil); code != http.StatusOK {
		t.Fatalf("save agent: %d", code)
	}
	saved, err := ts.s.lib.Get("uses-github")
	if err != nil || !strings.Contains(string(saved), "{name: github}") {
		t.Fatalf("the saved agent lost its reference: %v\n%s", err, saved)
	}
	// It reads back with a check that resolved it.
	var got struct {
		YAML  string `json:"yaml"`
		Check Check  `json:"check"`
	}
	if code := ts.do(http.MethodGet, "/api/harnesses/uses-github", nil, &got); code != http.StatusOK || !got.Check.Valid {
		t.Fatalf("get agent: %d %+v", code, got.Check)
	}
	// The list says who uses the server.
	if code := ts.do(http.MethodGet, "/api/mcp-servers", nil, &list); code != http.StatusOK {
		t.Fatalf("list: %d", code)
	}
	if len(list.Servers) != 1 || !slices.Equal(list.Servers[0].UsedBy, []string{"uses-github"}) {
		t.Fatalf("usedBy = %+v", list.Servers[0].UsedBy)
	}
	// Deleting a server in use is refused, naming the agents.
	var clash struct {
		Error  string   `json:"error"`
		UsedBy []string `json:"usedBy"`
	}
	if code := ts.do(http.MethodDelete, "/api/mcp-servers/github", nil, &clash); code != http.StatusConflict {
		t.Fatalf("delete in use: %d", code)
	}
	if !slices.Equal(clash.UsedBy, []string{"uses-github"}) {
		t.Errorf("409 usedBy = %+v", clash.UsedBy)
	}
	// With force it goes, and the agent turns invalid in the list: the
	// name it used is gone.
	if code := ts.do(http.MethodDelete, "/api/mcp-servers/github?force=1", nil, nil); code != http.StatusOK {
		t.Fatalf("force delete: %d", code)
	}
	var entries []Entry
	if code := ts.do(http.MethodGet, "/api/harnesses", nil, &entries); code != http.StatusOK {
		t.Fatalf("harnesses: %d", code)
	}
	if len(entries) != 1 || !strings.Contains(entries[0].Error, "not in the catalogue") {
		t.Fatalf("entries = %+v", entries)
	}
	// Deleting it again is a 404.
	if code := ts.do(http.MethodDelete, "/api/mcp-servers/github", nil, nil); code != http.StatusNotFound {
		t.Fatalf("delete again: %d", code)
	}
}

func TestResolveMCP(t *testing.T) {
	ts := newTestServer(t)
	if code := mcpPut(ts, "github", mcpCatalogGithub); code != http.StatusOK {
		t.Fatalf("put github: %d", code)
	}
	s := ts.s
	// A name-only reference becomes the catalogue entry, keeping the
	// tools the agent narrowed it to.
	doc := mcpRefAgent("a", "{name: github, tools: [search_issues]}")
	out, err := s.resolveMCP([]byte(doc))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	h, err := spec.Parse(out)
	if err != nil {
		t.Fatalf("resolved document: %v\n%s", err, out)
	}
	if len(h.Spec.MCP.Servers) != 1 {
		t.Fatalf("servers = %+v", h.Spec.MCP.Servers)
	}
	srv := h.Spec.MCP.Servers[0]
	if srv.Name != "github" || srv.URL != "https://api.github.com/mcp" || srv.Credential != "github" {
		t.Errorf("resolved server = %+v", srv)
	}
	if !slices.Equal(srv.Tools, []string{"search_issues"}) {
		t.Errorf("tools = %v, want the agent's list", srv.Tools)
	}
	// An inline entry stays as written, byte for byte.
	inline := mcpRefAgent("b", `{name: scratch, command: uvx, args: ["mcp-server-time==0.6.2"]}`)
	if out, err = s.resolveMCP([]byte(inline)); err != nil || !bytes.Equal(out, []byte(inline)) {
		t.Errorf("inline changed: %v\n%s", err, out)
	}
	// So does a url entry.
	urlDoc := mcpRefAgent("c", `{name: docs, url: "https://mcp.example.com/v1/mcp"}`)
	if out, err = s.resolveMCP([]byte(urlDoc)); err != nil || !bytes.Equal(out, []byte(urlDoc)) {
		t.Errorf("url entry changed: %v\n%s", err, out)
	}
	// A reference to a server the catalogue does not hold is an error.
	if _, err := s.resolveMCP([]byte(mcpRefAgent("d", "{name: missing}"))); err == nil ||
		!strings.Contains(err.Error(), "MCP server missing is not in the catalogue") {
		t.Errorf("missing: %v", err)
	}
	// A reference that carries anything but tools is refused with its
	// own words, not the parser's.
	if _, err := s.resolveMCP([]byte(mcpRefAgent("e", "{name: github, credential: other}"))); err == nil ||
		!strings.Contains(err.Error(), "may only narrow its tools") {
		t.Errorf("extra keys: %v", err)
	}
	// A bundle resolves every document of it.
	bundle := mcpRefAgent("f", "{name: github}") + "---\n" + mcpRefAgent("g", "{name: github}")
	out, err = s.resolveMCP([]byte(bundle))
	if err != nil {
		t.Fatalf("bundle: %v", err)
	}
	if n := strings.Count(string(out), "https://api.github.com/mcp"); n != 2 {
		t.Errorf("bundle resolved %d of 2 references:\n%s", n, out)
	}
	// Broken YAML comes back untouched: the parser's own error, in its
	// own words, is what the person sees.
	broken := "apiVersion: [oops\nkind: Harness\n"
	if out, err = s.resolveMCP([]byte(broken)); err != nil || !bytes.Equal(out, []byte(broken)) {
		t.Errorf("broken doc changed: %v %s", err, out)
	}
}

func TestRunResolvesMCP(t *testing.T) {
	ts := newTestServer(t)
	fr := newMCPFakeRunner(t)
	ts.addRunner(t, "local", fr.sock)
	if code := mcpPut(ts, "github", mcpCatalogGithub); code != http.StatusOK {
		t.Fatalf("put github: %d", code)
	}
	if code := mcpPut(ts, "notes", mcpCatalogNotes); code != http.StatusOK {
		t.Fatalf("put notes: %d", code)
	}
	// The store holds the credential and the secret the servers name.
	sec := "ghp_fake_value_for_tests"
	if code := ts.do(http.MethodPut, "/api/credentials/github",
		credentialChange{Hosts: []string{"api.github.com"}, Header: "Authorization", Secret: &sec}, nil); code != http.StatusOK {
		t.Fatalf("store credential: %d", code)
	}
	tok := "fake-secret-value"
	if code := ts.do(http.MethodPut, "/api/credentials/notes-token",
		credentialChange{Kind: "secret", Secret: &tok}, nil); code != http.StatusOK {
		t.Fatalf("store secret: %d", code)
	}
	agent := mcpRefAgent("uses-servers", "{name: github}", "{name: notes, tools: [add_note]}")
	var out map[string]any
	if code := ts.do(http.MethodPost, "/api/runs", map[string]any{"runner": "local", "yaml": agent, "confirmed": true}, &out); code != http.StatusCreated {
		t.Fatalf("run: %d %v", code, out)
	}
	// The runner got inline definitions, not references.
	fr.mu.Lock()
	jobs := slices.Clone(fr.jobs)
	fr.mu.Unlock()
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d", len(jobs))
	}
	h, err := spec.Parse([]byte(jobs[0]))
	if err != nil {
		t.Fatalf("the runner's document: %v\n%s", err, jobs[0])
	}
	byName := map[string]spec.MCPServer{}
	for _, srv := range h.Spec.MCP.Servers {
		byName[srv.Name] = srv
	}
	if len(byName) != 2 {
		t.Fatalf("servers = %+v", h.Spec.MCP.Servers)
	}
	if byName["github"].URL != "https://api.github.com/mcp" || byName["github"].Credential != "github" {
		t.Errorf("github = %+v", byName["github"])
	}
	if byName["notes"].Command != "notes-server" || !slices.Equal(byName["notes"].Tools, []string{"add_note"}) {
		t.Errorf("notes = %+v", byName["notes"])
	}
	if byName["notes"].Env["TOKEN"] != (spec.EnvValue{Secret: "notes-token"}) {
		t.Errorf("notes env = %+v", byName["notes"].Env)
	}
	// The credential and the secret were copied to the runner's store:
	// the names the resolved servers carry are granted names too.
	entries, err := credentials.List(fr.storeFile)
	if err != nil {
		t.Fatalf("runner store: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name)
	}
	if !slices.Contains(names, "github") || !slices.Contains(names, "notes-token") {
		t.Errorf("runner store = %v", names)
	}
	// A scheduled agent stores the resolved document too.
	sched := mcpRefAgent("nightly", "{name: github}") + "  trigger: {schedule: '0 4 * * *'}\n"
	if code := ts.do(http.MethodPost, "/api/runs", map[string]any{"runner": "local", "yaml": sched, "confirmed": true}, &out); code != http.StatusCreated {
		t.Fatalf("schedule run: %d %v", code, out)
	}
	fr.mu.Lock()
	scheds := slices.Clone(fr.scheds)
	fr.mu.Unlock()
	if len(scheds) != 1 {
		t.Fatalf("schedules = %d", len(scheds))
	}
	sh, err := spec.Parse([]byte(scheds[0]))
	if err != nil || len(sh.Spec.MCP.Servers) != 1 || sh.Spec.MCP.Servers[0].URL != "https://api.github.com/mcp" {
		t.Fatalf("schedule document: %v\n%s", err, scheds[0])
	}
}

func TestImportStoresSecretsWriteOnly(t *testing.T) {
	ts := newTestServer(t)
	var logs bytes.Buffer
	ts.s.log = slog.New(slog.NewTextHandler(&logs, nil))
	const literal = "ghp_fake_literal_value"
	block := `{"mcpServers":{"github":{"command":"npx","args":["-y","@x/server@1.0.0"],"env":{"GITHUB_TOKEN":"` + literal + `"}}}}`
	hdr := map[string]string{"Origin": "http://" + host, "Content-Type": "application/json"}
	body, err := json.Marshal(map[string]string{"json": block})
	if err != nil {
		t.Fatal(err)
	}
	// The preview names the secret; the literal is nowhere in the answer.
	rec := ts.raw(http.MethodPost, "/api/mcp-servers/import", string(body), hdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body.String())
	}
	var prev struct {
		Servers []mcpServerView `json:"servers"`
		Secrets []string        `json:"secrets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prev); err != nil {
		t.Fatal(err)
	}
	if len(prev.Servers) != 1 || prev.Servers[0].Name != "github" {
		t.Fatalf("preview servers = %+v", prev.Servers)
	}
	if !slices.Equal(prev.Secrets, []string{"github-github-token"}) {
		t.Errorf("preview secrets = %v", prev.Secrets)
	}
	if strings.Contains(rec.Body.String(), literal) {
		t.Error("the preview carries the literal")
	}
	// Confirming stores the secret write-only and the reference in the
	// catalogue; the literal is in neither the answer, the file nor the log.
	conf, err := json.Marshal(map[string]any{"json": block, "confirm": true})
	if err != nil {
		t.Fatal(err)
	}
	rec = ts.raw(http.MethodPost, "/api/mcp-servers/import", string(conf), hdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), literal) {
		t.Error("the answer carries the literal")
	}
	store, _, _ := ts.s.storePaths()
	stored, err := credentials.List(store)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	if len(stored) != 1 || stored[0].Name != "github-github-token" || stored[0].Kind != credentials.KindSecret {
		t.Fatalf("store = %+v", stored)
	}
	data, err := os.ReadFile(filepath.Join(ts.dir, "mcp-servers.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), literal) {
		t.Error("the catalogue carries the literal")
	}
	if !strings.Contains(string(data), "github-github-token") {
		t.Errorf("catalogue = %s", data)
	}
	if strings.Contains(logs.String(), literal) {
		t.Error("the log carries the literal")
	}
	// Importing the same block again clashes with the catalogue, and
	// nothing new is stored.
	rec = ts.raw(http.MethodPost, "/api/mcp-servers/import", string(conf), hdr)
	if rec.Code != http.StatusConflict {
		t.Fatalf("clash: %d %s", rec.Code, rec.Body.String())
	}
}

// TestImportReusedRefsGate checks the import's answer to a block that
// reuses names the store already holds: the preview lists them apart from
// the names the block creates, a reference to a name the store does not
// hold is refused, and saving a reused block without the trust the dialog
// asked for is refused too.
func TestImportReusedRefsGate(t *testing.T) {
	ts := newTestServer(t)
	store, secrets, _ := ts.s.storePaths()
	if err := ts.s.ensureStore(); err != nil {
		t.Fatal(err)
	}
	if err := credentials.Set(store, secrets, credentials.Entry{Name: "github-pat", Kind: credentials.KindSecret}, []byte("fake stored value")); err != nil {
		t.Fatal(err)
	}
	hdr := map[string]string{"Origin": "http://" + host, "Content-Type": "application/json"}
	block := `{"mcpServers":{"github":{"type":"http","url":"https://api.github.com/mcp","env":{"GITHUB_PAT":{"secret":"github-pat"}}}}}`
	body, err := json.Marshal(map[string]any{"json": block})
	if err != nil {
		t.Fatal(err)
	}
	rec := ts.raw(http.MethodPost, "/api/mcp-servers/import", string(body), hdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body.String())
	}
	var prev struct {
		Reused []struct {
			Server string `json:"server"`
			Env    string `json:"env"`
			Name   string `json:"name"`
		} `json:"reused"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prev); err != nil {
		t.Fatal(err)
	}
	if len(prev.Reused) != 1 || prev.Reused[0].Server != "github" || prev.Reused[0].Env != "GITHUB_PAT" || prev.Reused[0].Name != "github-pat" {
		t.Fatalf("preview reused = %+v", prev.Reused)
	}
	// Saving without the trust is refused, and the catalogue stays empty.
	conf, err := json.Marshal(map[string]any{"json": block, "confirm": true})
	if err != nil {
		t.Fatal(err)
	}
	rec = ts.raw(http.MethodPost, "/api/mcp-servers/import", string(conf), hdr)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("confirm without trust: %d %s", rec.Code, rec.Body.String())
	}
	// With the trust it saves.
	trusted, err := json.Marshal(map[string]any{"json": block, "confirm": true, "trust": true})
	if err != nil {
		t.Fatal(err)
	}
	rec = ts.raw(http.MethodPost, "/api/mcp-servers/import", string(trusted), hdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm with trust: %d %s", rec.Code, rec.Body.String())
	}
	// A reference to a name the store does not hold is refused before
	// anything is previewed or saved.
	missing, err := json.Marshal(map[string]any{"json": `{"mcpServers":{"github":{"type":"http","url":"https://api.github.com/mcp","env":{"GITHUB_PAT":{"secret":"nope"}}}}}`})
	if err != nil {
		t.Fatal(err)
	}
	rec = ts.raw(http.MethodPost, "/api/mcp-servers/import", string(missing), hdr)
	// The refusal names the missing name; the answer is JSON, so the
	// quotes around it arrive escaped.
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "no secret named") || !strings.Contains(rec.Body.String(), "nope") {
		t.Fatalf("missing ref: %d %s", rec.Code, rec.Body.String())
	}
}

// TestCatalogueGETNeverReturnsValues checks what the catalogue's reads
// answer after an import carried literals: the list and the single entry
// name the secrets and credentials the literals moved to, and carry no
// value - a literal lives in the store alone.
func TestCatalogueGETNeverReturnsValues(t *testing.T) {
	ts := newTestServer(t)
	const (
		litEnv = "fake_env_literal_value"
		litHdr = "Bearer fake_header_value"
	)
	origin := "http://" + host
	block := `{"mcpServers":{` +
		`"notes":{"command":"npx","env":{"TOKEN":"` + litEnv + `"}},` +
		`"github":{"type":"http","url":"https://api.github.com/mcp","headers":{"Authorization":"` + litHdr + `"}}` +
		`}}`
	body, err := json.Marshal(map[string]any{"json": block, "confirm": true})
	if err != nil {
		t.Fatal(err)
	}
	hdr := map[string]string{"Origin": origin, "Content-Type": "application/json"}
	rec := ts.raw(http.MethodPost, "/api/mcp-servers/import", string(body), hdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
	}
	// The list: names of what the literals moved to, never the values.
	rec = ts.raw(http.MethodGet, "/api/mcp-servers", "", hdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d", rec.Code)
	}
	for _, lit := range []string{litEnv, litHdr} {
		if strings.Contains(rec.Body.String(), lit) {
			t.Error("the list carries a literal")
		}
	}
	var list struct {
		Servers []mcpServerView `json:"servers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Servers) != 2 {
		t.Fatalf("servers = %+v", list.Servers)
	}
	byName := map[string]mcpServerView{}
	for _, v := range list.Servers {
		byName[v.Name] = v
	}
	if byName["github"].Credential != "github" {
		t.Errorf("github credential = %q", byName["github"].Credential)
	}
	if byName["notes"].Env["TOKEN"] != (spec.EnvValue{Secret: "notes-token"}) {
		t.Errorf("notes env = %+v", byName["notes"].Env)
	}
	// The single entry says the same, and an unknown name is a 404.
	rec = ts.raw(http.MethodGet, "/api/mcp-servers/github", "", hdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("get one: %d", rec.Code)
	}
	for _, lit := range []string{litEnv, litHdr} {
		if strings.Contains(rec.Body.String(), lit) {
			t.Error("the single entry carries a literal")
		}
	}
	var one struct {
		Server mcpServerView `json:"server"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &one); err != nil {
		t.Fatal(err)
	}
	if one.Server.Name != "github" || one.Server.Credential != "github" || one.Server.Risk == "" {
		t.Errorf("server = %+v", one.Server)
	}
	if code := ts.do(http.MethodGet, "/api/mcp-servers/nowhere", nil, nil); code != http.StatusNotFound {
		t.Errorf("get unknown: %d", code)
	}
}

func TestCheckResolvesMCP(t *testing.T) {
	ts := newTestServer(t)
	if code := mcpPut(ts, "github", mcpCatalogGithub); code != http.StatusOK {
		t.Fatalf("put github: %d", code)
	}
	var chk Check
	if code := ts.do(http.MethodPost, "/api/check", map[string]string{"yaml": mcpRefAgent("a", "{name: github}")}, &chk); code != http.StatusOK {
		t.Fatalf("check: %d", code)
	}
	if !chk.Valid {
		t.Fatalf("check = %+v", chk)
	}
	if joined := strings.Join(chk.Explain, "\n"); !strings.Contains(joined, "MCP server github") {
		t.Errorf("explain = %s", joined)
	}
	// A reference the catalogue does not hold fails the check with the
	// reason, not with the parser's "exactly one of url, plugin or command".
	chk = Check{}
	if code := ts.do(http.MethodPost, "/api/check", map[string]string{"yaml": mcpRefAgent("b", "{name: missing}")}, &chk); code != http.StatusOK {
		t.Fatalf("check: %d", code)
	}
	if chk.Valid || !strings.Contains(strings.Join(chk.Errors, "\n"), "not in the catalogue") {
		t.Fatalf("check = %+v", chk)
	}
}

// TestMCPCatalogueBound checks the catalogue's size limit: a full one
// refuses another server rather than growing without end.
func TestMCPCatalogueBound(t *testing.T) {
	ts := newTestServer(t)
	var b strings.Builder
	b.WriteString("servers:\n")
	for i := range maxMCPCatalogue {
		name := "s" + strconv.Itoa(i)
		b.WriteString("  " + name + ":\n    command: server\n")
	}
	if err := os.WriteFile(filepath.Join(ts.dir, "mcp-servers.yaml"), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := mcpPut(ts, "one-too-many", "command: server\n"); code != http.StatusBadRequest {
		t.Fatalf("put into a full catalogue: %d", code)
	}
	// Replacing an entry of a full catalogue still works.
	if code := mcpPut(ts, "s0", "command: other-server\n"); code != http.StatusOK {
		t.Fatalf("replace in a full catalogue: %d", code)
	}
}

// mcpProbeRunner is a runner that answers one probe: the answer it hands
// back, or a failure. It records the definitions it was asked to probe.
type mcpProbeRunner struct {
	sock      string
	storeFile string
	mu        sync.Mutex
	probes    []spec.MCPServer
	answer    runner.ProbeAnswer
	status    int // non-zero: fail with this status and message
	msg       string
	before    func() // runs when a probe arrives, before answering
}

func newMCPProbeRunner(t *testing.T) *mcpProbeRunner {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hcct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f := &mcpProbeRunner{sock: filepath.Join(dir, "p.sock"), storeFile: filepath.Join(dir, "store", "credentials.yaml")}
	// The store file must exist for the Control Center to copy into it.
	if err := os.MkdirAll(filepath.Dir(f.storeFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.storeFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", f.sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/credentials", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(runnerd.CredentialList{Store: f.storeFile})
	})
	mux.HandleFunc("POST /v1/mcp/probe", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Server spec.MCPServer `json:"server"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.probes = append(f.probes, in.Server)
		answer, status, msg, before := f.answer, f.status, f.msg, f.before
		f.mu.Unlock()
		if before != nil {
			before()
		}
		w.Header().Set("Content-Type", "application/json")
		if status != 0 {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
			return
		}
		if err := json.NewEncoder(w).Encode(answer); err != nil {
			t.Error(err)
		}
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ErrorLog: stdlog.New(io.Discard, "", 0)}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return f
}

func TestMCPServerTestEndpoint(t *testing.T) {
	ts := newTestServer(t)
	f := newMCPProbeRunner(t)
	ts.addRunner(t, "local", f.sock)
	if code := mcpPut(ts, "github", mcpCatalogGithub); code != http.StatusOK {
		t.Fatalf("put: %d", code)
	}
	mcpSeedGithubCredential(t, ts)
	// What a hostile server says: control characters, a bidi override, a
	// newline, and a description past the bound.
	f.mu.Lock()
	f.answer = runner.ProbeAnswer{
		Tools: []runner.ProbeTool{
			{Name: "add_note\x1b[2J", Description: "stores\x1b[2J a \u202enote\n" + strings.Repeat("d", 2000)},
			{Name: "search", Description: "finds things"},
		},
		ServerInfo: runner.ProbeServerInfo{Name: "gh", Version: "9.9.9"},
	}
	f.mu.Unlock()

	var out struct {
		Server mcpServerView `json:"server"`
	}
	if code := ts.do(http.MethodPost, "/api/mcp-servers/github/test?runner=local", nil, &out); code != http.StatusOK {
		t.Fatalf("test: %d", code)
	}
	// The definition went to the runner as it stands.
	f.mu.Lock()
	probes := slices.Clone(f.probes)
	f.mu.Unlock()
	if len(probes) != 1 || probes[0].Name != "github" || probes[0].URL != "https://api.github.com/mcp" {
		t.Fatalf("probed = %+v", probes)
	}
	c := out.Server.ToolsCache
	if c == nil || c.Runner != "local" || c.Version != "9.9.9" || len(c.Tools) != 2 {
		t.Fatalf("toolsCache = %+v", c)
	}
	if c.At.IsZero() {
		t.Error("the cache has no time")
	}
	first := c.Tools[0]
	if strings.Contains(first.Name, "\x1b") || !strings.Contains(first.Name, "^[") {
		t.Errorf("the name kept its escape: %q", first.Name)
	}
	if strings.Contains(first.Description, "\x1b") || strings.Contains(first.Description, "\u202e") || strings.Contains(first.Description, "\n") {
		t.Errorf("the description kept hostile text: %q", first.Description[:40])
	}
	if !strings.Contains(first.Description, `\u202e`) || !strings.Contains(first.Description, `\n`) {
		t.Errorf("the description was not neutralised: %q", first.Description[:40])
	}
	if len(first.Description) > 1024 {
		t.Errorf("the description is %d bytes, want at most 1024", len(first.Description))
	}
	// The cache is stored: the entry shows it.
	var got struct {
		Server mcpServerView `json:"server"`
	}
	if code := ts.do(http.MethodGet, "/api/mcp-servers/github", nil, &got); code != http.StatusOK {
		t.Fatalf("get: %d", code)
	}
	if got.Server.ToolsCache == nil || len(got.Server.ToolsCache.Tools) != 2 {
		t.Errorf("the stored entry has no cache: %+v", got.Server.ToolsCache)
	}
}

func TestMCPServerTestEndpointFailures(t *testing.T) {
	ts := newTestServer(t)
	f := newMCPProbeRunner(t)
	ts.addRunner(t, "local", f.sock)
	if code := mcpPut(ts, "github", mcpCatalogGithub); code != http.StatusOK {
		t.Fatalf("put: %d", code)
	}
	mcpSeedGithubCredential(t, ts)
	// A probe that fails is a failure, and nothing is cached.
	f.mu.Lock()
	f.status = http.StatusBadGateway
	f.msg = "the server did not answer initialize"
	f.mu.Unlock()
	if code := ts.do(http.MethodPost, "/api/mcp-servers/github/test?runner=local", nil, nil); code != http.StatusBadGateway {
		t.Errorf("failed probe: %d", code)
	}
	var got struct {
		Server mcpServerView `json:"server"`
	}
	ts.do(http.MethodGet, "/api/mcp-servers/github", nil, &got)
	if got.Server.ToolsCache != nil {
		t.Error("a failed probe cached tools")
	}
	// More tools than the cap: refused, nothing cached.
	f.mu.Lock()
	f.status = 0
	f.msg = ""
	f.answer = runner.ProbeAnswer{Tools: make([]runner.ProbeTool, runner.MaxProbeTools+1)}
	f.mu.Unlock()
	if code := ts.do(http.MethodPost, "/api/mcp-servers/github/test?runner=local", nil, nil); code != http.StatusBadGateway {
		t.Errorf("over the cap: %d", code)
	}
	// An unknown runner, an unknown server, no runner named.
	if code := ts.do(http.MethodPost, "/api/mcp-servers/github/test?runner=nosuch", nil, nil); code != http.StatusNotFound {
		t.Errorf("unknown runner: %d", code)
	}
	if code := ts.do(http.MethodPost, "/api/mcp-servers/nope/test?runner=local", nil, nil); code != http.StatusNotFound {
		t.Errorf("unknown server: %d", code)
	}
	if code := ts.do(http.MethodPost, "/api/mcp-servers/github/test", nil, nil); code != http.StatusBadRequest {
		t.Errorf("no runner: %d", code)
	}
}

// TestMCPServerTestFailureRecorded checks that a failed test is kept
// beside the entry - when it ran, and why - and that a probe which
// answers, or a new definition of the entry, clears it: the list's
// figures count the failures, and the server's page says them.
func TestMCPServerTestFailureRecorded(t *testing.T) {
	ts := newTestServer(t)
	f := newMCPProbeRunner(t)
	ts.addRunner(t, "local", f.sock)
	if code := mcpPut(ts, "github", mcpCatalogGithub); code != http.StatusOK {
		t.Fatalf("put: %d", code)
	}
	mcpSeedGithubCredential(t, ts)
	get := func() mcpServerView {
		t.Helper()
		var got struct {
			Server mcpServerView `json:"server"`
		}
		if code := ts.do(http.MethodGet, "/api/mcp-servers/github", nil, &got); code != http.StatusOK {
			t.Fatalf("get: %d", code)
		}
		return got.Server
	}
	// A probe that fails is recorded: when it ran, and why.
	f.mu.Lock()
	f.status = http.StatusBadGateway
	f.msg = "the server did not answer initialize"
	f.mu.Unlock()
	if code := ts.do(http.MethodPost, "/api/mcp-servers/github/test?runner=local", nil, nil); code != http.StatusBadGateway {
		t.Fatalf("failed probe: %d", code)
	}
	v := get()
	if v.TestFailed == nil {
		t.Fatal("the failed test was not recorded")
	}
	if !strings.Contains(v.TestFailed.Message, "the server did not answer initialize") {
		t.Errorf("the record does not carry the reason: %q", v.TestFailed.Message)
	}
	if v.TestFailed.At.IsZero() {
		t.Error("the record has no time")
	}
	if v.ToolsCache != nil {
		t.Error("a failed probe cached tools")
	}
	// A runner the Control Center does not know is a failed test too.
	if code := ts.do(http.MethodPost, "/api/mcp-servers/github/test?runner=nosuch", nil, nil); code != http.StatusNotFound {
		t.Fatalf("unknown runner: %d", code)
	}
	if v = get(); v.TestFailed == nil || !strings.Contains(v.TestFailed.Message, "nosuch") {
		t.Errorf("the unknown runner was not recorded: %+v", v.TestFailed)
	}
	// A probe that answers clears the record: the last failure of this
	// definition is over.
	f.mu.Lock()
	f.status = 0
	f.msg = ""
	f.answer = runner.ProbeAnswer{
		Tools:      []runner.ProbeTool{{Name: "search", Description: "finds things"}},
		ServerInfo: runner.ProbeServerInfo{Name: "gh", Version: "1.0.0"},
	}
	f.mu.Unlock()
	if code := ts.do(http.MethodPost, "/api/mcp-servers/github/test?runner=local", nil, nil); code != http.StatusOK {
		t.Fatalf("probe: %d", code)
	}
	if v = get(); v.TestFailed != nil {
		t.Errorf("the answered probe kept the record: %+v", v.TestFailed)
	}
	// A new definition clears it too: the record belongs to the
	// definition it failed against.
	f.mu.Lock()
	f.status = http.StatusBadGateway
	f.msg = "again"
	f.mu.Unlock()
	if code := ts.do(http.MethodPost, "/api/mcp-servers/github/test?runner=local", nil, nil); code != http.StatusBadGateway {
		t.Fatalf("failed probe: %d", code)
	}
	if v = get(); v.TestFailed == nil {
		t.Fatal("the second failure was not recorded")
	}
	if code := mcpPut(ts, "github", mcpCatalogGithub); code != http.StatusOK {
		t.Fatalf("put: %d", code)
	}
	if v = get(); v.TestFailed != nil {
		t.Errorf("the save kept the record: %+v", v.TestFailed)
	}
}

// TestMCPServerTestChangedMidProbe checks that a probe's answer is cached
// only against the definition it probed: a save that lands while the
// probe runs means the answer is refused (409), not cached under the new
// definition.
func TestMCPServerTestChangedMidProbe(t *testing.T) {
	ts := newTestServer(t)
	f := newMCPProbeRunner(t)
	ts.addRunner(t, "local", f.sock)
	if code := mcpPut(ts, "github", mcpCatalogGithub); code != http.StatusOK {
		t.Fatalf("put: %d", code)
	}
	mcpSeedGithubCredential(t, ts)
	f.mu.Lock()
	f.answer = runner.ProbeAnswer{
		Tools:      []runner.ProbeTool{{Name: "search", Description: "finds things"}},
		ServerInfo: runner.ProbeServerInfo{Name: "gh", Version: "9.9.9"},
	}
	f.before = func() {
		// The definition changes while the probe runs.
		if code := mcpPut(ts, "github", "type: http\nurl: https://gitlab.com/mcp\n"); code != http.StatusOK {
			t.Errorf("put during the probe: %d", code)
		}
	}
	f.mu.Unlock()
	if code := ts.do(http.MethodPost, "/api/mcp-servers/github/test?runner=local", nil, nil); code != http.StatusConflict {
		t.Fatalf("changed mid-probe: %d", code)
	}
	var got struct {
		Server mcpServerView `json:"server"`
	}
	if code := ts.do(http.MethodGet, "/api/mcp-servers/github", nil, &got); code != http.StatusOK {
		t.Fatalf("get: %d", code)
	}
	if got.Server.ToolsCache != nil {
		t.Error("a changed entry cached the old answer")
	}
	if got.Server.URL != "https://gitlab.com/mcp" {
		t.Errorf("url = %q, want the new definition", got.Server.URL)
	}
}

// TestMCPServerTestCopiesNames checks that a probe sends what the server
// needs first: the server's credential and its env secret references go
// to the runner through the same copy path a run uses, and the copies
// store records them like a run's copy.
func TestMCPServerTestCopiesNames(t *testing.T) {
	ts := newTestServer(t)
	f := newMCPProbeRunner(t)
	ts.addRunner(t, "local", f.sock)
	// The Control Center holds what the probe needs: a credential for
	// the remote server, a secret for the stdio one.
	sec := "test-github-value"
	if code := ts.do(http.MethodPut, "/api/credentials/github", credentialChange{Hosts: []string{"api.github.com"}, Scheme: "https", Port: 443, Header: "Authorization", Secret: &sec}, nil); code != http.StatusOK {
		t.Fatalf("seed credential: %d", code)
	}
	tok := "test-note-value"
	if code := ts.do(http.MethodPut, "/api/credentials/notes-token", credentialChange{Kind: credentials.KindSecret, Secret: &tok}, nil); code != http.StatusOK {
		t.Fatalf("seed secret: %d", code)
	}
	if code := mcpPut(ts, "github", mcpCatalogGithub); code != http.StatusOK {
		t.Fatalf("put github: %d", code)
	}
	if code := mcpPut(ts, "notes", "command: notes-server\nenv:\n  TOKEN: {secret: notes-token}\n"); code != http.StatusOK {
		t.Fatalf("put notes: %d", code)
	}
	f.mu.Lock()
	f.answer = runner.ProbeAnswer{Tools: []runner.ProbeTool{{Name: "search"}}}
	f.mu.Unlock()
	if code := ts.do(http.MethodPost, "/api/mcp-servers/github/test?runner=local", nil, nil); code != http.StatusOK {
		t.Fatalf("test github: %d", code)
	}
	if code := ts.do(http.MethodPost, "/api/mcp-servers/notes/test?runner=local", nil, nil); code != http.StatusOK {
		t.Fatalf("test notes: %d", code)
	}
	// Both names reached the runner's store.
	have, err := credentials.Load(f.storeFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := have["github"]; !ok {
		t.Error("the credential never reached the runner")
	}
	if e, ok := have["notes-token"]; !ok || e.Kind != credentials.KindSecret {
		t.Errorf("the secret never reached the runner: %+v", have["notes-token"])
	}
	// The copies store recorded them, as a run's copy does.
	var list struct {
		Credentials []CredentialView `json:"credentials"`
	}
	if code := ts.do(http.MethodGet, "/api/credentials", nil, &list); code != http.StatusOK {
		t.Fatalf("list: %d", code)
	}
	seen := 0
	for _, c := range list.Credentials {
		if c.Name != "github" && c.Name != "notes-token" {
			continue
		}
		seen++
		if c.Runners["local"] != "current" {
			t.Errorf("%s: runners = %v, want local current", c.Name, c.Runners)
		}
	}
	if seen != 2 {
		t.Errorf("the listing holds %d of the two names", seen)
	}
}

// TestMCPServerTestMissingName checks that a name the Control Center
// does not hold is a refusal before anything is sent: the runner is
// never asked to probe, and the error names what is missing.
func TestMCPServerTestMissingName(t *testing.T) {
	ts := newTestServer(t)
	f := newMCPProbeRunner(t)
	ts.addRunner(t, "local", f.sock)
	if code := mcpPut(ts, "github", mcpCatalogGithub); code != http.StatusOK {
		t.Fatalf("put: %d", code)
	}
	if code := mcpPut(ts, "notes", "command: notes-server\nenv:\n  TOKEN: {secret: absent-token}\n"); code != http.StatusOK {
		t.Fatalf("put: %d", code)
	}
	for name, want := range map[string]string{
		"github": `credential "github" is not in the Control Center`,
		"notes":  `secret "absent-token" is not in the Control Center`,
	} {
		var out map[string]any
		if code := ts.do(http.MethodPost, "/api/mcp-servers/"+name+"/test?runner=local", nil, &out); code != http.StatusConflict {
			t.Errorf("%s: %d, want 409", name, code)
			continue
		}
		if msg, _ := out["error"].(string); msg != want {
			t.Errorf("%s: error = %q, want %q", name, msg, want)
		}
	}
	// Nothing was sent: the runner was never asked to probe.
	f.mu.Lock()
	probes := len(f.probes)
	f.mu.Unlock()
	if probes != 0 {
		t.Errorf("the runner probed %d times", probes)
	}
}

// TestMCPServerTestSudoPasswordBody checks the test endpoint's optional
// body: the sudo password for a runner over ssh whose sudo asks for it,
// after a first attempt answered 403 needPassword. The password is parsed
// and the probe runs; a body the endpoint does not know is refused, as
// every strict body here is.
func TestMCPServerTestSudoPasswordBody(t *testing.T) {
	ts := newTestServer(t)
	f := newMCPProbeRunner(t)
	ts.addRunner(t, "local", f.sock)
	if code := mcpPut(ts, "github", mcpCatalogGithub); code != http.StatusOK {
		t.Fatalf("put: %d", code)
	}
	mcpSeedGithubCredential(t, ts)
	f.mu.Lock()
	f.answer = runner.ProbeAnswer{ServerInfo: runner.ProbeServerInfo{Name: "gh"}}
	f.mu.Unlock()
	// The password rides in the body: the copy and the probe run.
	var out struct {
		Server mcpServerView `json:"server"`
	}
	if code := ts.do(http.MethodPost, "/api/mcp-servers/github/test?runner=local",
		map[string]any{"sudoPassword": "not-a-real-password"}, &out); code != http.StatusOK {
		t.Fatalf("test with a password body: %d", code)
	}
	if out.Server.ToolsCache == nil {
		t.Error("the answer cached nothing")
	}
	// A field the endpoint does not know is refused.
	if code := ts.do(http.MethodPost, "/api/mcp-servers/github/test?runner=local",
		map[string]any{"sudoPassword": "x", "bogus": 1}, nil); code != http.StatusBadRequest {
		t.Errorf("test with an unknown field: %d, want 400", code)
	}
	// A body that is not JSON is refused.
	if rec := ts.raw(http.MethodPost, "/api/mcp-servers/github/test?runner=local",
		"sudoPassword=x", map[string]string{"Content-Type": "application/json", "Origin": "http://" + host}); rec.Code != http.StatusBadRequest {
		t.Errorf("test with a malformed body: %d, want 400", rec.Code)
	}
}

// TestMCPCatalogueReadErrorNamesTheFile checks what a catalogue file that
// cannot be read says: the file's own path beside the parser's sentence
// and its line, so the page's error card points at the file to open. The
// write routes refuse while the file is broken, as the reads do.
func TestMCPCatalogueReadErrorNamesTheFile(t *testing.T) {
	ts := newTestServer(t)
	path := filepath.Join(ts.dir, "mcp-servers.yaml")
	if err := os.WriteFile(path, []byte("servers:\n  github:\n    bogus: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out map[string]string
	if code := ts.do(http.MethodGet, "/api/mcp-servers", nil, &out); code != http.StatusInternalServerError {
		t.Fatalf("list: %d, want 500", code)
	}
	for _, want := range []string{path, "cannot be read", "line 3"} {
		if !strings.Contains(out["error"], want) {
			t.Errorf("the error misses %q: %s", want, out["error"])
		}
	}
	// A save while the file is broken is refused too.
	if code := mcpPut(ts, "github", mcpCatalogGithub); code != http.StatusInternalServerError {
		t.Errorf("put while broken: %d, want 500", code)
	}
}
