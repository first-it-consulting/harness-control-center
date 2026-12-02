package control

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
		json.NewEncoder(w).Encode(map[string]string{"name": name})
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

func doRemote(t *testing.T, srv *httptest.Server, method, path, body string, hdr map[string]string) *http.Response {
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
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestRemotePlainHTTPRefused(t *testing.T) {
	hub, _ := testHub()
	rl := &remoteListener{hub: hub, hosts: []string{"127.0.0.1"}, log: slog.New(slog.DiscardHandler)}
	srv := httptest.NewServer(rl.handler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/me") //nolint:bodyclose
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
	resp := doRemote(t, srv, "GET", "/api/me", "", map[string]string{"Host": "evil.example"})
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("a foreign Host got %d, want 421", resp.StatusCode)
	}
}

func TestRemotePairThenMe(t *testing.T) {
	srv, hub := testRemote(t, nil)
	code, _, err := hub.newPairCode(5 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	resp := doRemote(t, srv, "POST", "/api/pair", `{"code":"`+code+`","name":"Pixel"}`, nil)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("pair got %d %s", resp.StatusCode, b)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Token) < 32 {
		t.Fatalf("token %q", out.Token)
	}
	resp = doRemote(t, srv, "GET", "/api/me", "", map[string]string{sessionHeader: out.Token})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/me got %d", resp.StatusCode)
	}
	var me struct{ Name string }
	if err := json.NewDecoder(resp.Body).Decode(&me); err != nil {
		t.Fatal(err)
	}
	if me.Name != "Pixel" {
		t.Errorf("me says %q", me.Name)
	}
	// Security headers ride along.
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Errorf("CSP %q", resp.Header.Get("Content-Security-Policy"))
	}
}

func TestRemoteRemovedDeviceIs401(t *testing.T) {
	srv, hub := testRemote(t, nil)
	code, _, _ := hub.newPairCode(5 * time.Minute)
	resp := doRemote(t, srv, "POST", "/api/pair", `{"code":"`+code+`","name":"Pixel"}`, nil)
	var out struct{ Token string }
	json.NewDecoder(resp.Body).Decode(&out)
	if err := hub.remove("Pixel"); err != nil {
		t.Fatal(err)
	}
	resp = doRemote(t, srv, "GET", "/api/me", "", map[string]string{sessionHeader: out.Token})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a removed device got %d, want 401", resp.StatusCode)
	}
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(strings.ToLower(string(b)), "pair") {
		t.Errorf("the 401 says %q, want a hint to pair again", b)
	}
}

func TestRemoteFiveWrongCodesBlock(t *testing.T) {
	srv, hub := testRemote(t, nil)
	for i := 0; i < 5; i++ {
		resp := doRemote(t, srv, "POST", "/api/pair", `{"code":"WRONGCOD","name":"x"}`, nil)
		if resp.StatusCode >= 500 {
			t.Fatalf("a wrong code caused %d", resp.StatusCode)
		}
	}
	code, _, _ := hub.newPairCode(5 * time.Minute)
	resp := doRemote(t, srv, "POST", "/api/pair", `{"code":"`+code+`","name":"x"}`, nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("the blocked address got %d, want 429", resp.StatusCode)
	}
}

func TestRemoteNeverLogsIn(t *testing.T) {
	srv, hub := testRemote(t, nil)
	// The pages a link-token login would need are simply not there.
	for _, p := range []string{"/login", "/login?token=abc"} {
		resp := doRemote(t, srv, "GET", p, "", nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s got %d, want 404: the remote listener has no login", p, resp.StatusCode)
		}
	}
	// /api/login is not mounted even for a paired device: the answer is
	// "no such path", never a login form or token check.
	code, _, _ := hub.newPairCode(5 * time.Minute)
	resp := doRemote(t, srv, "POST", "/api/pair", `{"code":"`+code+`","name":"Pixel"}`, nil)
	var out struct{ Token string }
	json.NewDecoder(resp.Body).Decode(&out)
	resp = doRemote(t, srv, "GET", "/api/login", "", map[string]string{sessionHeader: out.Token})
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("a paired device at /api/login got %d, want 404", resp.StatusCode)
	}
}

func TestRemoteBadPairRequests(t *testing.T) {
	srv, _ := testRemote(t, nil)
	bad := []string{"", "not json", `{"code":"X","name":"y","extra":1}`, `{"code":1,"name":"y"}`,
		`{"code":"` + strings.Repeat("A", 5000) + `"}`}
	for _, b := range bad {
		resp := doRemote(t, srv, "POST", "/api/pair", b, nil)
		if resp.StatusCode == http.StatusOK {
			t.Errorf("%q was accepted", b)
		}
		if resp.StatusCode >= 500 {
			t.Errorf("%q caused %d", b, resp.StatusCode)
		}
	}
}

func TestRemoteCADownload(t *testing.T) {
	ca := []byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n")
	srv, _ := testRemote(t, ca)
	resp := doRemote(t, srv, "GET", "/ca.pem", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ca.pem got %d", resp.StatusCode)
	}
	b, _ := io.ReadAll(resp.Body)
	if string(b) != string(ca) {
		t.Errorf("ca.pem served %q", b)
	}
	if !strings.Contains(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Error("the CA should be offered as a download")
	}
	// Without our own CA there is nothing to download.
	srv2, _ := testRemote(t, nil)
	if resp := doRemote(t, srv2, "GET", "/ca.pem", "", nil); resp.StatusCode != http.StatusNotFound {
		t.Error("ca.pem answered without a CA of ours")
	}
}

func TestRemotePairPageNeedsNoToken(t *testing.T) {
	srv, _ := testRemote(t, nil)
	resp := doRemote(t, srv, "GET", "/pair", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/pair got %d", resp.StatusCode)
	}
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), "pair") || !strings.Contains(string(b), "<form") {
		t.Errorf("/pair does not look like a pairing page: %q", b)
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
