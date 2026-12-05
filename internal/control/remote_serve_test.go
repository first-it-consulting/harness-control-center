package control

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// The remote listener's HTTP face: TLS only, Host allowlist, pairing
// without a session, a device token for everything else, and no login
// page ever.

func testRemote(t *testing.T, ca []byte) (*httptest.Server, *remoteHub) {
	t.Helper()
	hub, _ := testHub()
	api := http.NewServeMux()
	api.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		name, _ := r.Context().Value(remoteDeviceKey{}).(string)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"name": name})
	})
	rl := &remoteListener{
		hub:   hub,
		hosts: []string{"hcc.test", "127.0.0.1"},
		caPEM: ca,
		api:   api,
		log:   slog.New(slog.DiscardHandler),
	}
	srv := httptest.NewTLSServer(rl.handler())
	t.Cleanup(srv.Close)
	return srv, hub
}

// remoteReply is a finished answer: read and closed, so no test can
// leak a body.
type remoteReply struct {
	code   int
	header http.Header
	body   []byte
}

func doRemote(t *testing.T, srv *httptest.Server, method, path, body string, hdr map[string]string) remoteReply {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, srv.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v // Go sends req.Host, not a Host header entry
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return remoteReply{resp.StatusCode, resp.Header, b}
}

func TestRemotePlainHTTPRefused(t *testing.T) {
	hub, _ := testHub()
	rl := &remoteListener{hub: hub, hosts: []string{"127.0.0.1"}, log: slog.New(slog.DiscardHandler)}
	srv := httptest.NewServer(rl.handler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/me")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusOK || !strings.Contains(strings.ToLower(string(b)), "https") {
		t.Errorf("plain HTTP got %d %q, want a refusal naming https", resp.StatusCode, b)
	}
}

func TestRemoteWrongHostRefused(t *testing.T) {
	srv, _ := testRemote(t, nil)
	rep := doRemote(t, srv, "GET", "/api/me", "", map[string]string{"Host": "evil.example"})
	if rep.code != http.StatusMisdirectedRequest {
		t.Errorf("a foreign Host got %d, want 421", rep.code)
	}
}

func TestRemotePairThenMe(t *testing.T) {
	srv, hub := testRemote(t, nil)
	code, _, err := hub.newPairCode()
	if err != nil {
		t.Fatal(err)
	}
	rep := doRemote(t, srv, "POST", "/api/pair", `{"code":"`+code+`","name":"Pixel"}`, nil)
	if rep.code != http.StatusOK {
		t.Fatalf("pair got %d %s", rep.code, rep.body)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rep.body, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Token) < 32 {
		t.Fatalf("token %q", out.Token)
	}
	rep = doRemote(t, srv, "GET", "/api/me", "", map[string]string{sessionHeader: out.Token})
	if rep.code != http.StatusOK {
		t.Fatalf("/api/me got %d", rep.code)
	}
	var me struct{ Name string }
	if err := json.Unmarshal(rep.body, &me); err != nil {
		t.Fatal(err)
	}
	if me.Name != "Pixel" {
		t.Errorf("me says %q", me.Name)
	}
	// Security headers ride along.
	if !strings.Contains(rep.header.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Errorf("CSP %q", rep.header.Get("Content-Security-Policy"))
	}
	if !strings.Contains(rep.header.Get("Content-Security-Policy"), "manifest-src 'self'") {
		t.Errorf("CSP %q", rep.header.Get("Content-Security-Policy"))
	}
}

// TestRemoteServesManifest checks the phone face serves the PWA manifest
// (the name and icon Add to Home Screen reads) and its CSP lets the
// browser read it: without manifest-src the default-src 'none' refuses.
func TestRemoteServesManifest(t *testing.T) {
	srv, _ := testRemote(t, nil)
	rep := doRemote(t, srv, "GET", "/manifest.webmanifest", "", nil)
	if rep.code != http.StatusOK {
		t.Fatalf("manifest got %d", rep.code)
	}
	if !strings.Contains(rep.header.Get("Content-Type"), "manifest+json") {
		t.Errorf("manifest content type %q", rep.header.Get("Content-Type"))
	}
	if !strings.Contains(rep.header.Get("Content-Security-Policy"), "manifest-src 'self'") {
		t.Errorf("CSP %q", rep.header.Get("Content-Security-Policy"))
	}
}

func TestRemoteRemovedDeviceIs401(t *testing.T) {
	srv, hub := testRemote(t, nil)
	code, _, _ := hub.newPairCode()
	rep := doRemote(t, srv, "POST", "/api/pair", `{"code":"`+code+`","name":"Pixel"}`, nil)
	var out struct{ Token string }
	_ = json.Unmarshal(rep.body, &out)
	if err := hub.remove("Pixel"); err != nil {
		t.Fatal(err)
	}
	rep = doRemote(t, srv, "GET", "/api/me", "", map[string]string{sessionHeader: out.Token})
	if rep.code != http.StatusUnauthorized {
		t.Errorf("a removed device got %d, want 401", rep.code)
	}
	if !strings.Contains(strings.ToLower(string(rep.body)), "pair") {
		t.Errorf("the 401 says %q, want a hint to pair again", rep.body)
	}
}

func TestRemoteFiveWrongCodesBlock(t *testing.T) {
	srv, hub := testRemote(t, nil)
	for i := 0; i < 5; i++ {
		rep := doRemote(t, srv, "POST", "/api/pair", `{"code":"WRONGCOD","name":"x"}`, nil)
		if rep.code >= 500 {
			t.Fatalf("a wrong code caused %d", rep.code)
		}
	}
	code, _, _ := hub.newPairCode()
	rep := doRemote(t, srv, "POST", "/api/pair", `{"code":"`+code+`","name":"x"}`, nil)
	if rep.code != http.StatusTooManyRequests {
		t.Errorf("the blocked address got %d, want 429", rep.code)
	}
}

func TestRemoteNeverLogsIn(t *testing.T) {
	srv, hub := testRemote(t, nil)
	// The pages a link-token login would need are simply not there.
	for _, p := range []string{"/login", "/login?token=abc"} {
		rep := doRemote(t, srv, "GET", p, "", nil)
		if rep.code != http.StatusNotFound {
			t.Errorf("%s got %d, want 404: the remote listener has no login", p, rep.code)
		}
	}
	// /api/login is not mounted even for a paired device: the answer is
	// "no such path", never a login form or token check.
	code, _, _ := hub.newPairCode()
	rep := doRemote(t, srv, "POST", "/api/pair", `{"code":"`+code+`","name":"Pixel"}`, nil)
	var out struct{ Token string }
	_ = json.Unmarshal(rep.body, &out)
	rep = doRemote(t, srv, "GET", "/api/login", "", map[string]string{sessionHeader: out.Token})
	if rep.code != http.StatusNotFound {
		t.Errorf("a paired device at /api/login got %d, want 404", rep.code)
	}
}

func TestRemoteBadPairRequests(t *testing.T) {
	srv, _ := testRemote(t, nil)
	bad := []string{"", "not json", `{"code":"X","name":"y","extra":1}`, `{"code":1,"name":"y"}`,
		`{"code":"` + strings.Repeat("A", 5000) + `"}`}
	for _, b := range bad {
		rep := doRemote(t, srv, "POST", "/api/pair", b, nil)
		if rep.code == http.StatusOK {
			t.Errorf("%q was accepted", b)
		}
		if rep.code >= 500 {
			t.Errorf("%q caused %d", b, rep.code)
		}
	}
}

func TestRemoteCADownload(t *testing.T) {
	ca := []byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n")
	srv, _ := testRemote(t, ca)
	rep := doRemote(t, srv, "GET", "/ca.pem", "", nil)
	if rep.code != http.StatusOK {
		t.Fatalf("ca.pem got %d", rep.code)
	}
	if string(rep.body) != string(ca) {
		t.Errorf("ca.pem served %q", rep.body)
	}
	if !strings.Contains(rep.header.Get("Content-Disposition"), "attachment") {
		t.Error("the CA should be offered as a download")
	}
	// Without our own CA there is nothing to download.
	srv2, _ := testRemote(t, nil)
	if rep := doRemote(t, srv2, "GET", "/ca.pem", "", nil); rep.code != http.StatusNotFound {
		t.Error("ca.pem answered without a CA of ours")
	}
}

func TestRemotePairPageNeedsNoToken(t *testing.T) {
	srv, _ := testRemote(t, nil)
	rep := doRemote(t, srv, "GET", "/pair", "", nil)
	if rep.code != http.StatusOK {
		t.Fatalf("/pair got %d", rep.code)
	}
	if !strings.Contains(string(rep.body), "pair") || !strings.Contains(string(rep.body), "<form") {
		t.Errorf("/pair does not look like a pairing page: %q", rep.body)
	}
}

func TestPairRequestParser(t *testing.T) {
	got, err := parsePairRequest(strings.NewReader(`{"code":"ABCD2345","name":"Pixel 8"}`))
	if err != nil || got.code != "ABCD2345" || got.name != "Pixel 8" {
		t.Errorf("parse: %+v, %v", got, err)
	}
	if _, err := parsePairRequest(strings.NewReader(`{"code":"X","extra":1}`)); err == nil {
		t.Error("an unknown field was accepted")
	}
	if _, err := parsePairRequest(strings.NewReader(`{"code":"X","name":7}`)); err == nil {
		t.Error("a number for the name was accepted")
	}
	if _, err := parsePairRequest(strings.NewReader(strings.Repeat(" ", 9000))); err == nil {
		t.Error("an oversized body was accepted")
	}
}

// FuzzPairRequest hammers the pairing body parser with arbitrary bytes:
// it must answer with an error or a value, never a panic, and never
// echo the input back into the error.
func FuzzPairRequest(f *testing.F) {
	f.Add([]byte(`{"code":"ABCD2345","name":"Pixel"}`))
	f.Add([]byte(`{"code":"`))
	f.Add([]byte(`{"code":"X","name":"`))
	f.Add([]byte("\x00\xff"))
	f.Fuzz(func(t *testing.T, body []byte) {
		got, err := parsePairRequest(strings.NewReader(string(body)))
		if err != nil {
			if strings.Contains(err.Error(), string(body)) && len(body) > 8 {
				t.Errorf("the error repeats the request body: %v", err)
			}
			return
		}
		_ = got
	})
}

func TestRemotePairPageAssets(t *testing.T) {
	srv, _ := testRemote(t, nil)
	// The pairing page links its stylesheet and script; without them
	// the form is dead in a browser that passes the HTML check.
	for _, p := range []string{"/style.css", "/pair.js"} {
		rep := doRemote(t, srv, "GET", p, "", nil)
		if rep.code != http.StatusOK {
			t.Errorf("%s got %d: the pairing page cannot work without it", p, rep.code)
		}
	}
	// But only the fixed names: files the app does not ship under these
	// names are not fetched from anywhere. (The app's own files became
	// part of the remote face in the phone-layout step.)
	for _, p := range []string{"/nope.js", "/harnesses/haiku.yaml", "/../control.yaml"} {
		if rep := doRemote(t, srv, "GET", p, "", nil); rep.code == http.StatusOK {
			t.Errorf("GET %s got 200: the web directory is being read by path", p)
		}
	}
}

func TestRemoteBadTokensRateLimited(t *testing.T) {
	srv, hub := testRemote(t, nil)
	code, _, _ := hub.newPairCode()
	rep := doRemote(t, srv, "POST", "/api/pair", `{"code":"`+code+`","name":"x"}`, nil)
	if rep.code != http.StatusOK {
		t.Fatalf("pair got %d", rep.code)
	}
	var out struct{ Token string }
	if err := json.Unmarshal(rep.body, &out); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		rep := doRemote(t, srv, "GET", "/api/me", "", map[string]string{sessionHeader: "wrong"})
		if rep.code != http.StatusUnauthorized {
			t.Fatalf("bad token %d got %d, want 401", i, rep.code)
		}
	}
	rep = doRemote(t, srv, "GET", "/api/me", "", map[string]string{sessionHeader: out.Token})
	if rep.code != http.StatusTooManyRequests {
		t.Errorf("a good token from the blocked address got %d, want 429", rep.code)
	}
}

// A module graph is only as good as the registry: app.js importing a new
// file that appFiles does not serve breaks the whole app on every phone
// at once (the browser fails the import chain, not one page). This reads
// the served scripts' own imports, so a new web/*.js cannot be added to
// the app without adding it to the remote listener too.
func TestRemoteServesEveryImportedModule(t *testing.T) {
	served := map[string]bool{}
	for _, f := range appFiles {
		served[f.name] = true
	}
	imports := regexp.MustCompile(`from "\./([A-Za-z0-9._-]+\.js)"`)
	for _, f := range appFiles {
		if !strings.HasSuffix(f.name, ".js") {
			continue
		}
		src, err := webFS.ReadFile("web/" + f.name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range imports.FindAllStringSubmatch(string(src), -1) {
			if !served[m[1]] {
				t.Errorf("%s imports ./%s, which the remote listener does not serve", f.name, m[1])
			}
		}
	}
}
