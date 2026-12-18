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
