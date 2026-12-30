package control

// The phone gets the real app over the remote listener: the page and its
// files, and behind them exactly the routes the paired-device allowlist
// names - every other API route answers 403, because a stolen phone or
// token may stop and steer but must not widen what an agent may do or
// add access.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// remoteOn turns the listener on and returns a client that trusts it,
// plus a paired device's token.
func remoteOn(t *testing.T, ts *testServer, deviceName string) (*http.Client, string, string) {
	t.Helper()
	ts.do("PUT", "/api/remote", map[string]any{"listen": "127.0.0.1:0", "hosts": []string{"hcc.test"}}, nil)
	cli, base, hub := remoteClient(t, ts)
	code, _, err := hub.newPairCode()
	if err != nil {
		t.Fatal(err)
	}
	token, err := hub.pair("127.0.0.1", code, deviceName)
	if err != nil {
		t.Fatal(err)
	}
	return cli, base, token
}

func remoteGet(t *testing.T, cli *http.Client, url string, token string) (int, string, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set(sessionHeader, token)
	}
	resp, err := cli.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, resp.Header.Get("Content-Type"), body
}

func remoteCall(t *testing.T, cli *http.Client, method, rawURL, token, body string) (int, []byte) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, rawURL, rd)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set(sessionHeader, token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
		u, perr := url.Parse(rawURL)
		if perr != nil {
			t.Fatal(perr)
		}
		req.Header.Set("Origin", "https://"+u.Host) // what a real phone sends
	}
	resp, err := cli.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, out
}

const savedHarness = `apiVersion: hcc/v1alpha1
kind: Harness
metadata:
  name: haiku
spec:
  runtime: claude-code
  prompt: Write a haiku.
  sandbox:
    image: claude-code
`

func saveHarness(t *testing.T, ts *testServer, yaml string) {
	t.Helper()
	var out struct {
		Error string `json:"error"`
	}
	ts.do("PUT", "/api/harnesses", map[string]string{"yaml": yaml}, &out)
	if out.Error != "" {
		t.Fatalf("saving: %s", out.Error)
	}
}

// A harness that runs on its own, and one that brings others with it:
// both add reach beyond one watched run, so neither starts from a phone.
const scheduledHarness = `apiVersion: hcc/v1alpha1
kind: Harness
metadata:
  name: nightly
spec:
  runtime: claude-code
  prompt: Collect the digest.
  sandbox:
    image: claude-code
  trigger: {schedule: '30 4 * * *'}
`

const supervisorHarness = `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: boss}
spec:
  runtime: claude-code
  prompt: watch over them
  model: {name: m, endpoint: 'https://api.anthropic.com'}
  permissions: {network: {egress: [{host: api.anthropic.com}]}}
  session: {idleTimeout: 5m}
  supervise: {maxStarts: 2}
`

// The app itself travels to paired devices: the page, its modules, its
// styles, its icons - by fixed names only.
func TestRemoteServesTheApp(t *testing.T) {
	ts := newTestServer(t)
	cli, base, _ := remoteOn(t, ts, "Pixel")
	for _, want := range []struct{ path, ctype, contains string }{
		{"/", "text/html", "id=\"shell\""},
		{"/app.js", "text/javascript", "Harness Control Center UI"},
		{"/shell.js", "text/javascript", "mountShell"},
		{"/agent.js", "text/javascript", "agentView"},
		{"/style.css", "text/css", "--surface"},
		{"/icon.svg", "image/svg", "<svg"},
		{"/manifest.webmanifest", "manifest", "\"display\""},
		{"/icon-192.png", "image/png", "\x89PNG"},
	} {
		code, ctype, body := remoteGet(t, cli, base+want.path, "")
		if code != 200 {
			t.Errorf("GET %s: %d", want.path, code)
			continue
		}
		if !strings.Contains(ctype, want.ctype) {
			t.Errorf("GET %s: content-type %q, want %q", want.path, ctype, want.ctype)
		}
		if !strings.Contains(string(body), want.contains) {
			t.Errorf("GET %s: body does not contain %q", want.path, want.contains)
		}
	}
	// Names the app does not have are not fetched from anywhere.
	for _, bad := range []string{"/../control.yaml", "/nope.js", "/harnesses/haiku.yaml"} {
		if code, _, _ := remoteGet(t, cli, base+bad, ""); code == 200 {
			t.Errorf("GET %s: %d, want a refusal", bad, code)
		}
	}
}

// Everything the allowlist does not name answers 403 to a paired device,
// even with a good token: reading and steering yes, widening no.
func TestRemoteDeniesTheDesktopOnlyRoutes(t *testing.T) {
	ts := newTestServer(t)
	saveHarness(t, ts, savedHarness)
	cli, base, token := remoteOn(t, ts, "Pixel")
	denied := []struct{ method, path, body string }{
		{"GET", "/api/remote", ""},
		{"GET", "/api/activity", ""},
		{"PUT", "/api/remote", `{"listen":"","hosts":[]}`},
		{"POST", "/api/remote/paircode", `{}`},
		{"POST", "/api/logout", `{}`},
		{"GET", "/api/service", ""},
		{"POST", "/api/service", `{"on":true}`},
		{"GET", "/api/ssh-hosts", ""},
		{"GET", "/api/runner-version", ""},
		{"POST", "/api/runners", `{"name":"x","ssh":"h"}`},
		{"PUT", "/api/runners/local", `{"name":"local","socket":"/run/hcc/r.sock"}`},
		{"DELETE", "/api/runners/local", ""},
		{"POST", "/api/runners/local/install", `{"target":"server:x","confirmed":true}`},
		{"GET", "/api/runners/local/settings", ""},
		{"PUT", "/api/runners/local/settings", `{"maxConcurrent":1}`},
		{"PUT", "/api/harnesses", `{"name":"x","yaml":"nope"}`},
		{"DELETE", "/api/harnesses/haiku", ""},
		{"POST", "/api/harness/encode", `{}`},
		{"POST", "/api/harness/decode", `{}`},
		{"GET", "/api/harness/limits", ""},
		// GET /api/credentials is one of the reads a device may make; the
		// writes beside it are not.
		{"PUT", "/api/credentials/secret", `{"value":"x"}`},
		{"DELETE", "/api/credentials/secret", ""},
		{"POST", "/api/credentials/secret/copy", `{}`},
		{"GET", "/api/variables", ""},
		{"GET", "/api/sets", ""},
		{"PUT", "/api/sets/homelab", `{"secrets":["a"]}`},
		{"PUT", "/api/variables/V", `{"value":"x"}`},
		{"DELETE", "/api/variables/V", ""},
		{"PUT", "/api/policies", `{"policies":[]}`},
		{"PUT", "/api/providers", `{"providers":[]}`},
		{"POST", "/api/providers/test", `{}`},
		{"POST", "/api/providers/anthropic/models", `{}`},
		{"POST", "/api/local/setup", `{}`},
		{"POST", "/api/local/stop", `{}`},
		{"DELETE", "/api/runners/local/schedules/s1", ""},
		{"POST", "/api/harnesses/../x", `{}`},
		// Check is for the editor on the computer: a phone must never hand
		// the Control Center an arbitrary document to parse.
		{"POST", "/api/check", `{"yaml":` + quoteJSON(savedHarness) + `}`},
	}
	for _, d := range denied {
		code, body := remoteCall(t, cli, d.method, base+d.path, token, d.body)
		if code != http.StatusForbidden {
			t.Errorf("%s %s: %d (%s), want 403", d.method, d.path, code, body)
		}
		if !json.Valid(body) || !strings.Contains(string(body), "computer") {
			t.Errorf("%s %s: body %q must say what to do instead", d.method, d.path, body)
		}
	}
}

// The allowed routes answer: the reads the phone pages show and the
// steering the person does from them.
func TestRemoteAllowedRoutes(t *testing.T) {
	ts := newTestServer(t)
	saveHarness(t, ts, savedHarness)
	cli, base, token := remoteOn(t, ts, "Pixel")
	reads := []string{
		"/api/session", "/api/agents", "/api/jobs", "/api/runners", "/api/schedules",
		"/api/approvals", "/api/approvals/decisions", "/api/harnesses", "/api/harnesses/haiku",
		"/api/local", "/api/me",
	}
	for _, p := range reads {
		code, body := remoteCall(t, cli, "GET", base+p, token, "")
		if code != 200 {
			t.Errorf("GET %s: %d (%s)", p, code, body)
		}
	}
	// A bad runner is a bad-runner answer, never a 403: the route is open.
	steer := []struct{ method, path, body string }{
		{"POST", "/api/kill", `{}`},
		{"POST", "/api/resume", `{}`},
		{"POST", "/api/runs", `{"name":"haiku","runner":"gone","confirmed":true}`},
		{"POST", "/api/runners/gone/jobs/j1/cancel", `{}`},
		{"POST", "/api/runners/gone/jobs/j1/end", `{}`},
		{"POST", "/api/runners/gone/jobs/j1/messages", `{"text":"go"}`},
		{"POST", "/api/runners/gone/approvals/a1", `{"approve":true}`},
		{"POST", "/api/runners/gone/schedules/s1/pause", `{}`},
		{"POST", "/api/runners/gone/schedules/s1/resume", `{}`},
		{"POST", "/api/runners/gone/resume", `{}`},
	}
	for _, s := range steer {
		code, body := remoteCall(t, cli, s.method, base+s.path, token, s.body)
		if code == http.StatusForbidden || code == http.StatusUnauthorized || code == 404 && strings.Contains(string(body), "no page") {
			t.Errorf("%s %s: %d (%s), want the route open", s.method, s.path, code, body)
		}
	}
	// One runner's page is a read the phone may make: an unknown runner is
	// a "no runner" answer, never a 403 - the route itself is open.
	if code, body := remoteCall(t, cli, "GET", base+"/api/runners/gone", token, ""); code == http.StatusForbidden {
		t.Errorf("GET one runner: %d (%s), want the route open", code, body)
	}
	// A schedule action that is not pause or resume stays refused.
	if code, _ := remoteCall(t, cli, "POST", base+"/api/runners/gone/schedules/s1/delete", token, `{}`); code == 200 {
		t.Error("delete of a schedule answered 200 from a phone")
	}
}

// Run-now from a phone names a saved harness; the Control Center loads
// the stored file itself. YAML from the remote face is refused outright:
// a stolen token cannot run a new permission set, and cannot even hand
// the server a document to parse.
func TestRemoteRunNowByName(t *testing.T) {
	ts := newTestServer(t)
	saveHarness(t, ts, savedHarness)
	cli, base, token := remoteOn(t, ts, "Pixel")
	// A body that carries YAML at all is refused by the shape check, before
	// any run is considered: the answer names the shape it wanted, not a
	// runner - proof the document never reached the run itself.
	code, body := remoteCall(t, cli, "POST", base+"/api/runs", token,
		`{"runner":"gone","yaml":`+quoteJSON(savedHarness)+`,"confirmed":true}`)
	if code != http.StatusBadRequest || !strings.Contains(string(body), "harness name") {
		t.Errorf("run-now with a YAML body: %d (%s), want the shape refusal", code, body)
	}
	// A name the library does not hold is a 404 that says so.
	code, body = remoteCall(t, cli, "POST", base+"/api/runs", token,
		`{"name":"never-saved","runner":"gone","confirmed":true}`)
	if code != http.StatusNotFound || !strings.Contains(string(body), "never-saved") {
		t.Errorf("run-now of an unknown name: %d (%s), want a 404 naming it", code, body)
	}
	// The saved name reaches the run itself (and then the missing runner).
	code, body = remoteCall(t, cli, "POST", base+"/api/runs", token,
		`{"name":"haiku","runner":"gone","confirmed":true}`)
	if code == http.StatusForbidden || strings.Contains(string(body), "never-saved") {
		t.Errorf("run-now of the saved harness: %d (%s), want the run asked for", code, body)
	}
	// Without the confirmation it does not start.
	code, body = remoteCall(t, cli, "POST", base+"/api/runs", token,
		`{"name":"haiku","runner":"gone"}`)
	if code == http.StatusOK || code == 201 {
		t.Errorf("run-now without confirm: %d (%s)", code, body)
	}
}

// From a phone the device list is names and times only - never token
// hashes, never another device's address - and a device removes itself,
// never another one.
func TestRemoteDevicesAreNamesAndSelfOnly(t *testing.T) {
	ts := newTestServer(t)
	cli, base, token := remoteOn(t, ts, "Pixel 8")
	hubPairDevice(t, ts, "Office Mac")
	_, body := remoteCall(t, cli, "GET", base+"/api/devices", token, "")
	var out struct {
		Devices []map[string]any `json:"devices"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("devices body %q: %v", body, err)
	}
	if len(out.Devices) != 2 {
		t.Fatalf("devices: %s", body)
	}
	for _, d := range out.Devices {
		if _, bad := d["lastIP"]; bad {
			t.Errorf("device %v shows another address", d)
		}
		if _, bad := d["tokenHash"]; bad {
			t.Errorf("device %v shows a hash", d)
		}
		if d["name"] == nil || d["created"] == nil {
			t.Errorf("device %v must carry name and created", d)
		}
	}
	// Removing another device is a desktop act.
	if code, body := remoteCall(t, cli, "DELETE", base+"/api/devices/Office%20Mac", token, ""); code != http.StatusForbidden {
		t.Errorf("removing another device: %d (%s), want 403", code, body)
	}
	// And its own is its own.
	if code, body := remoteCall(t, cli, "DELETE", base+"/api/devices/Pixel%208", token, ""); code != 200 {
		t.Errorf("removing this device: %d (%s), want 200", code, body)
	}
}

// The phone reads what a stored harness allows - the check - but the
// stored document itself stays on the computer: its YAML carries the
// prompt, the model and the names of the secrets the sandbox may use,
// and a phone page never shows them. A stolen phone learns what an agent
// may do, not what it was told to say.
func TestRemoteHarnessGetCarriesNoYaml(t *testing.T) {
	ts := newTestServer(t)
	saveHarness(t, ts, savedHarness)
	cli, base, token := remoteOn(t, ts, "Pixel")
	code, body := remoteCall(t, cli, "GET", base+"/api/harnesses/haiku", token, "")
	if code != 200 {
		t.Fatalf("GET harness: %d (%s)", code, body)
	}
	text := string(body)
	for _, leak := range []string{"apiVersion", "Write a haiku", `"yaml"`} {
		if strings.Contains(text, leak) {
			t.Errorf("the remote harness answer leaks %q: %s", leak, text)
		}
	}
	var doc struct {
		Check *struct {
			Valid bool   `json:"valid"`
			Risk  string `json:"risk"`
		} `json:"check"`
	}
	if err := json.Unmarshal(body, &doc); err != nil || doc.Check == nil || !doc.Check.Valid {
		t.Errorf("the remote harness answer lost the check: %s (%v)", text, err)
	}
	// The desktop keeps the full document: the editor edits what is stored.
	var raw json.RawMessage
	if code := ts.do("GET", "/api/harnesses/haiku", nil, &raw); code != 200 || !strings.Contains(string(raw), "Write a haiku") {
		t.Errorf("the desktop lost the YAML: %d", code)
	}
}

// A scheduled or supervising stored harness cannot be started from a
// phone even by name: a schedule adds unattended runs, and a supervisor
// brings a whole agent list with it. The UI refuses both; the server
// refuses them too, because the UI is the last thing a stolen phone has.
func TestRemoteRunNowRefusesTriggeredAndSupervisor(t *testing.T) {
	ts := newTestServer(t)
	saveHarness(t, ts, scheduledHarness)
	saveHarness(t, ts, supervisorHarness)
	cli, base, token := remoteOn(t, ts, "Pixel")
	for _, name := range []string{"nightly", "boss"} {
		code, body := remoteCall(t, cli, "POST", base+"/api/runs", token,
			`{"name":"`+name+`","runner":"gone","confirmed":true}`)
		if code != http.StatusForbidden || !strings.Contains(string(body), "computer") {
			t.Errorf("run-now of %s: %d (%s), want a 403 that says computer", name, code, body)
		}
	}
}

// "Remove this device" unpairs exactly the device asking - by its token,
// not by name - and no other device is touched. (Two phones could not
// carry the same name anyway: the device store refuses duplicate names,
// but self-removal does not lean on that.)
func TestRemoteSelfRemoveIsByIdentity(t *testing.T) {
	ts := newTestServer(t)
	cli, base, token := remoteOn(t, ts, "Pixel")
	other := hubPairDevice(t, ts, "Office Mac")
	if code, body := remoteCall(t, cli, "DELETE", base+"/api/devices/Pixel", token, ""); code != 200 {
		t.Fatalf("self-remove: %d (%s)", code, body)
	}
	if code, _ := remoteCall(t, cli, "GET", base+"/api/devices", token, ""); code != http.StatusUnauthorized {
		t.Errorf("the caller is still paired after removing itself: %d", code)
	}
	if code, body := remoteCall(t, cli, "GET", base+"/api/devices", other, ""); code != 200 {
		t.Errorf("the other device lost its pairing: %d (%s)", code, body)
	}
}

// hubPairDevice pairs a second device the plain way, from the desktop side.
func hubPairDevice(t *testing.T, ts *testServer, name string) string {
	t.Helper()
	code, _, err := ts.s.hub.newPairCode()
	if err != nil {
		t.Fatal(err)
	}
	token, err := ts.s.hub.pair("10.0.0.9", code, name)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// The secret values the remote-read tests seed. They are test values,
// never real secrets, and each is distinct enough that a hit names the
// place it leaked from.
const (
	remoteCredValue = "test-cred-value-7f3a91" //nolint:gosec // a test value, never a secret
	remoteMCPValue  = "test-mcp-value-3c02be"
	remoteURLUser   = "qauser"
	remoteURLPass   = "test-url-pass-d41f77" //nolint:gosec // a test value, never a secret
)

// remoteSeedSetup writes the three places a secret can live: the
// credential store (an MCP server's env secret is a reference to one), an
// MCP catalogue entry, and a connection at url - models.yaml is the
// person's own file, so it is written here the way a hand-edited catalog
// would be, past the parser that would otherwise refuse it.
func remoteSeedSetup(t *testing.T, ts *testServer, url string) {
	t.Helper()
	cred := remoteCredValue
	if code := ts.do(http.MethodPut, "/api/credentials/llm",
		credentialChange{Hosts: []string{"llm.lan"}, Scheme: "http", Port: 8080, Header: "Authorization", Secret: &cred}, nil); code != http.StatusOK {
		t.Fatalf("seed credential: %d", code)
	}
	mcp := remoteMCPValue
	if code := ts.do(http.MethodPut, "/api/credentials/notes-token",
		credentialChange{Kind: "secret", Secret: &mcp}, nil); code != http.StatusOK {
		t.Fatalf("seed mcp credential: %d", code)
	}
	// The PUT is spelled out rather than calling mcpservers_test.go's
	// mcpPut: that file is unix-only, and this one must build everywhere.
	entry := "command: notes-server\nenv:\n  TOKEN: {secret: notes-token}\n"
	if code := ts.do(http.MethodPut, "/api/mcp-servers/notes", map[string]string{"yaml": entry}, nil); code != http.StatusOK {
		t.Fatalf("seed mcp server: %d", code)
	}
	remoteWriteModels(t, ts, url)
}

// remoteValidModels is a connection with no credentials in its URL: the
// only shape a catalog may hold.
const remoteValidModels = "http://llm.lan:8080/v1"

// remoteBadModels is the same connection with credentials in the URL, the
// shape the parser refuses.
func remoteBadModels() string {
	return "http://" + remoteURLUser + ":" + remoteURLPass + "@llm.lan:8080/v1"
}

// remoteWriteModels puts a connection at url in models.yaml, the file the
// person owns and the parser never sees.
func remoteWriteModels(t *testing.T, ts *testServer, url string) {
	t.Helper()
	doc := "providers:\n  - name: mlx\n    type: omlx\n    url: " + url + "\n    credential: llm\n"
	if err := os.WriteFile(filepath.Join(ts.dir, "models.yaml"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
}

// remoteSecrets are the values no answer may carry.
func remoteSecrets() []string {
	return []string{remoteCredValue, remoteMCPValue, remoteURLUser, remoteURLPass}
}

// dirHashes is every file under dir with its contents, so a test can
// prove a refused request wrote nothing anywhere.
func dirHashes(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	var walk func(rel string)
	walk = func(rel string) {
		entries, err := os.ReadDir(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			sub := filepath.Join(rel, e.Name())
			if e.IsDir() {
				walk(sub)
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, sub))
			if err != nil {
				t.Fatal(err)
			}
			out[filepath.ToSlash(sub)] = string(b)
		}
	}
	walk("")
	return out
}

// A paired device reads the Setup pages, so every GET the listener answers
// is checked for the secret values the Control Center holds. The loop
// walks remoteGets - the table the mux registers from - so a route added
// there is covered here without a second list to keep in step.
func TestRemoteReadsNeverCarryASecret(t *testing.T) {
	requireCredentialStore(t)
	ts := newTestServer(t)
	saveHarness(t, ts, savedHarness)
	addRunner(t, ts, "local", filepath.Join(t.TempDir(), "hcc.sock"))
	remoteSeedSetup(t, ts, remoteValidModels)
	cli, base, token := remoteOn(t, ts, "Pixel")

	fill := strings.NewReplacer("{runner}", "local", "{name}", "haiku", "{id}", "j1")
	newReads := map[string]bool{
		"/api/providers": true, "/api/credentials": true, "/api/policies": true,
		"/api/mcp-servers": true, "/api/harness-catalog": true,
	}
	for _, g := range remoteGets {
		path := fill.Replace(g.pattern)
		code, body := remoteCall(t, cli, http.MethodGet, base+path, token, "")
		if code == http.StatusForbidden {
			t.Errorf("GET %s: 403, the route must be open", path)
			continue
		}
		if newReads[path] && code != http.StatusOK {
			t.Errorf("GET %s: %d (%s), want the read to answer", path, code, body)
		}
		for _, s := range remoteSecrets() {
			if strings.Contains(string(body), s) {
				t.Errorf("GET %s carries a secret value", path)
			}
		}
	}
	// Each new read answers with what it holds, so an empty or failed body
	// would not pass for a read that worked - and the absence of the secret
	// from it means something.
	for _, want := range []struct{ path, holds string }{
		{"/api/providers", "mlx"},
		{"/api/credentials", "llm"},
		{"/api/mcp-servers", "notes"},
	} {
		_, got := remoteCall(t, cli, http.MethodGet, base+want.path, token, "")
		if !strings.Contains(string(got), want.holds) {
			t.Errorf("GET %s is missing %q: %s", want.path, want.holds, got)
		}
	}
}

// A connection URL with credentials in it is refused at both ends: saved
// through the API it is a 400 and nothing is stored, and a hand-edited
// models.yaml is refused when the catalog is read, so no answer - on the
// remote listener included - ever carries a key.
func TestRemoteProviderURLKeepsNoUserinfo(t *testing.T) {
	ts := newTestServer(t)
	// Saved through the API: the parser refuses it and nothing is stored.
	body := map[string]any{"providers": []any{map[string]any{
		"name": "mlx", "type": "omlx", "credential": "llm",
		"url": remoteBadModels(),
	}}}
	var out struct {
		Error  string   `json:"error"`
		Errors []string `json:"errors"`
	}
	if code := ts.do(http.MethodPut, "/api/providers", body, &out); code != http.StatusBadRequest {
		t.Fatalf("PUT /api/providers with credentials in the URL: %d %+v", code, out)
	}
	if strings.Contains(out.Error+strings.Join(out.Errors, ";"), remoteURLPass) {
		t.Error("the refusal echoed the credentials")
	}
	if data, err := os.ReadFile(filepath.Join(ts.dir, "models.yaml")); err == nil && strings.Contains(string(data), remoteURLPass) {
		t.Error("the refused URL was written to models.yaml")
	}
	// A hand-edited file: the catalog is refused on read, and whatever the
	// answer is, it carries no credentials.
	remoteWriteModels(t, ts, remoteBadModels())
	cli, base, token := remoteOn(t, ts, "Pixel")
	code, got := remoteCall(t, cli, http.MethodGet, base+"/api/providers", token, "")
	for _, s := range remoteSecrets() {
		if strings.Contains(string(got), s) {
			t.Errorf("the connection answer carries %q: %s", s, got)
		}
	}
	if code == http.StatusOK {
		t.Errorf("a catalog with credentials in a URL was served: %s", got)
	}
}

// The five reads a device may make are reads only: every other method on
// them is refused, and the refusal writes nothing anywhere.
func TestRemoteNewReadsRefuseEveryWrite(t *testing.T) {
	requireCredentialStore(t)
	ts := newTestServer(t)
	saveHarness(t, ts, savedHarness)
	remoteSeedSetup(t, ts, remoteValidModels)
	cli, base, token := remoteOn(t, ts, "Pixel")
	before := dirHashes(t, ts.dir)

	paths := []string{"/api/providers", "/api/credentials", "/api/policies", "/api/mcp-servers", "/api/harness-catalog"}
	methods := []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
	for _, p := range paths {
		for _, m := range methods {
			code, body := remoteCall(t, cli, m, base+p, token, `{"providers":[],"yaml":"x"}`)
			if code != http.StatusForbidden && code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s: %d (%s), want a refusal", m, p, code, body)
				continue
			}
			if code == http.StatusForbidden && !strings.Contains(string(body), "computer") {
				t.Errorf("%s %s: body %q must say what to do instead", m, p, body)
			}
		}
	}
	after := dirHashes(t, ts.dir)
	// The activity log is exactly where a refused request must leave a trace
	// (ADR-0034), so it and its rotated files are excluded; every other file
	// must be untouched.
	skip := func(name string) bool {
		return name == "activity.jsonl" || strings.HasPrefix(name, "activity.jsonl.")
	}
	count := func(m map[string]string) int {
		n := 0
		for k := range m {
			if !skip(k) {
				n++
			}
		}
		return n
	}
	if count(before) != count(after) {
		t.Errorf("a refused request wrote a new file: %d -> %d", count(before), count(after))
	}
	for name, want := range before {
		if skip(name) {
			continue
		}
		if got, ok := after[name]; !ok {
			t.Errorf("a refused request removed %s", name)
		} else if got != want {
			t.Errorf("a refused request changed %s", name)
		}
	}
	// The other half: the refusals are in the activity stream, named by the
	// device that made them, and carry none of the body that was sent.
	var refused int
	for _, e := range ts.s.activity.Snapshot(0, true, 0) {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `"yaml":"x"`) || strings.Contains(string(b), `"providers":[]`) {
			t.Errorf("an activity event carries the request body: %s", b)
		}
		if e.Kind == "request" && fieldOf(e, "who") == "device:Pixel" {
			refused++
		}
	}
	if refused == 0 {
		t.Error("the refused device requests are not in the activity stream")
	}
	// A refusal with a bad token says "not signed in", never a device name.
	if code, _ := remoteCall(t, cli, http.MethodPost, base+"/api/providers", "not-a-token", `{"x":1}`); code == http.StatusOK {
		t.Fatalf("a bad token was accepted: %d", code)
	}
	var anon bool
	for _, e := range ts.s.activity.Snapshot(0, true, 0) {
		if e.Kind == "request" && fieldOf(e, "who") == "not signed in" {
			anon = true
		}
	}
	if !anon {
		t.Error("a refusal with a bad token must be logged as \"not signed in\"")
	}
}
