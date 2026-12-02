package control

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The desktop side of remote access, all of it behind the loopback
// session: switch it on, look at it, hand out codes, watch the devices.

func TestRemoteOffByDefault(t *testing.T) {
	ts := newTestServer(t)
	var out struct {
		Listen  string   `json:"listen"`
		Hosts   []string `json:"hosts"`
		Running bool     `json:"running"`
		Finger  string   `json:"fingerprint"`
	}
	if code := ts.do("GET", "/api/remote", nil, &out); code != 200 {
		t.Fatalf("GET /api/remote: %d", code)
	}
	if out.Listen != "" || out.Running || out.Finger != "" {
		t.Errorf("remote starts on: %+v", out)
	}
	// No devices, no codes, no QR.
	var devs struct {
		Devices []Device `json:"devices"`
	}
	ts.do("GET", "/api/devices", nil, &devs)
	if len(devs.Devices) != 0 {
		t.Errorf("devices at birth: %+v", devs.Devices)
	}
	if code := ts.do("POST", "/api/remote/paircode", nil, nil); code != 400 {
		t.Errorf("a code while remote is off: %d, want 400", code)
	}
	if rec := ts.raw("GET", "/api/remote/qr.png", "", nil); rec.Code != 404 {
		t.Errorf("qr.png with no code: %d", rec.Code)
	}
}

func TestRemoteOnOff(t *testing.T) {
	ts := newTestServer(t)
	body := map[string]any{"listen": "127.0.0.1:0", "hosts": []string{"hcc.test"}}
	if code := ts.do("PUT", "/api/remote", body, nil); code != 200 {
		t.Fatalf("PUT /api/remote: %d", code)
	}
	var out struct {
		Listen  string `json:"listen"`
		Running bool   `json:"running"`
		Finger  string `json:"fingerprint"`
		OwnCA   bool   `json:"ownCA"`
	}
	ts.do("GET", "/api/remote", nil, &out)
	if !out.Running {
		t.Fatal("the listener did not start")
	}
	if !out.OwnCA || !strings.Contains(out.Finger, ":") {
		t.Errorf("own CA or fingerprint wrong: %+v", out)
	}
	// The config file carries the setting, so a restart brings it back.
	data, err := os.ReadFile(filepath.Join(ts.dir, "control.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "listen: 127.0.0.1:0") {
		t.Errorf("control.yaml lost the remote block:\n%s", data)
	}
	// A code exists now, and the QR with it.
	var pc struct {
		Code string `json:"code"`
		URL  string `json:"url"`
	}
	if code := ts.do("POST", "/api/remote/paircode", nil, &pc); code != 200 {
		t.Fatalf("paircode: %d", code)
	}
	if len(pc.Code) != 8 || !strings.HasPrefix(pc.URL, "https://hcc.test:") {
		t.Errorf("paircode: %+v", pc)
	}
	rec := ts.raw("GET", "/api/remote/qr.png", "", nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "\x89PNG") {
		t.Errorf("qr.png: %d, not a PNG", rec.Code)
	}
	// Off again.
	if code := ts.do("PUT", "/api/remote", map[string]any{"listen": ""}, nil); code != 200 {
		t.Fatalf("turning it off: %d", code)
	}
	ts.do("GET", "/api/remote", nil, &out)
	if out.Running {
		t.Error("the listener kept running after the settings said off")
	}
}

func TestRemoteBadSettings(t *testing.T) {
	ts := newTestServer(t)
	if code := ts.do("PUT", "/api/remote", map[string]any{"listen": "hcc:7443"}, nil); code != 400 {
		t.Errorf("a hostname as listen address: %d, want 400", code)
	}
	if code := ts.do("PUT", "/api/remote", map[string]any{"listen": "127.0.0.1:0"}, nil); code != 400 {
		t.Errorf("listen without hosts: %d, want 400", code)
	}
	var out struct {
		Running bool `json:"running"`
	}
	ts.do("GET", "/api/remote", nil, &out)
	if out.Running {
		t.Error("a refused setting still started the listener")
	}
}

func TestRemoteDevicesListedAndRemoved(t *testing.T) {
	ts := newTestServer(t)
	ts.do("PUT", "/api/remote", map[string]any{"listen": "127.0.0.1:0", "hosts": []string{"hcc.test"}}, nil)
	// Pair one the way a phone would: through the remote listener.
	cli, base, hub := remoteClient(t, ts)
	code, _, _ := hub.newPairCode(pairCodeTTL)
	resp, err := cli.Post(base+"/api/pair", "application/json",
		strings.NewReader(`{"code":"`+code+`","name":"Pixel"}`))
	if err != nil {
		t.Fatal(err)
	}
	var tok struct{ Token string }
	json.NewDecoder(resp.Body).Decode(&tok)
	resp.Body.Close()
	if tok.Token == "" {
		t.Fatal("pairing through the server listener failed")
	}
	var devs struct {
		Devices []Device `json:"devices"`
	}
	if code := ts.do("GET", "/api/devices", nil, &devs); code != 200 {
		t.Fatalf("GET /api/devices: %d", code)
	}
	if len(devs.Devices) != 1 || devs.Devices[0].Name != "Pixel" {
		t.Fatalf("devices: %+v", devs.Devices)
	}
	raw, _ := json.Marshal(devs.Devices)
	if strings.Contains(string(raw), "tokenHash") {
		t.Errorf("the device list carries a token hash: %s", raw)
	}
	// The token itself never touches the config file.
	data, _ := os.ReadFile(filepath.Join(ts.dir, "control.yaml"))
	if strings.Contains(string(data), tok.Token) {
		t.Error("the device token was written to control.yaml")
	}
	if !strings.Contains(string(data), "tokenHash:") {
		t.Error("the hash was not written to control.yaml")
	}
	if code := ts.do("DELETE", "/api/devices/Pixel", nil, nil); code != 200 {
		t.Fatalf("remove: %d", code)
	}
	ts.do("GET", "/api/devices", nil, &devs)
	if len(devs.Devices) != 0 {
		t.Errorf("still there: %+v", devs.Devices)
	}
	if _, ok := hub.check(tok.Token); ok {
		t.Error("the removed device still works over the listener")
	}
	if code := ts.do("DELETE", "/api/devices/Pixel", nil, nil); code != 404 {
		t.Errorf("removing twice: %d, want 404", code)
	}
}

// remoteClient talks to the server's own remote listener over https,
// trusting the CA exactly the way a phone would: by downloading it
// first. It returns the client, the base URL, and the hub.
func remoteClient(t *testing.T, ts *testServer) (*http.Client, string, *remoteHub) {
	t.Helper()
	rec := ts.raw("GET", "/api/remote/ca.pem", "", nil)
	if rec.Code != 200 {
		t.Fatalf("ca.pem: %d", rec.Code)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(rec.Body.Bytes()) {
		t.Fatal("the CA is not valid PEM")
	}
	var out struct {
		Addr string `json:"addr"`
	}
	ts.do("GET", "/api/remote", nil, &out)
	if out.Addr == "" {
		t.Fatal("the listener did not report its address")
	}
	cli := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "hcc.test"},
	}}
	return cli, "https://" + out.Addr, ts.s.hub
}

func TestStartRemoteOverride(t *testing.T) {
	ts := newTestServer(t)
	if err := ts.s.StartRemote("not-an-address"); err == nil {
		t.Error("a hostname was accepted as a listen address")
	}
	if err := ts.s.StartRemote(""); err != nil {
		t.Errorf("off stays off: %v", err)
	}
	if url, fp := ts.s.RemoteInfo(); url != "" || fp != "" {
		t.Errorf("off but announcing %q %q", url, fp)
	}
	if err := ts.s.StartRemote("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ts.s.remoteStop() })
	url, fp := ts.s.RemoteInfo()
	if !strings.HasPrefix(url, "https://127.0.0.1:") || !strings.HasSuffix(url, "/pair") || !strings.Contains(fp, ":") {
		t.Errorf("RemoteInfo: %q %q", url, fp)
	}
	// A flag run does not rewrite the config file.
	data, _ := os.ReadFile(filepath.Join(ts.dir, "control.yaml"))
	if strings.Contains(string(data), "remote:") {
		t.Errorf("--remote wrote the config:\n%s", data)
	}
}
