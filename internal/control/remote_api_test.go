package control

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/control/qr"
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
	// The QR image route is gone: an <img> request carries no session
	// header, so the page gets the matrix from the paircode response
	// instead. A request for the old route is a plain unknown path.
	if rec := ts.raw("GET", "/api/remote/qr.png", "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("the removed qr.png route: %d, want 404", rec.Code)
	}
}

// qrMustRows encodes the same bytes the server encodes for the
// response, so the response can be compared against the encoder's own
// matrix rather than only its drawing patterns.
func qrMustRows(t *testing.T, url string) []string {
	t.Helper()
	m, err := qr.Encode([]byte(url))
	if err != nil {
		t.Fatal(err)
	}
	return m.Rows()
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
	// A code exists now, and the QR matrix the page draws with it.
	var pc struct {
		Code string   `json:"code"`
		URL  string   `json:"url"`
		QR   []string `json:"qr"`
	}
	if code := ts.do("POST", "/api/remote/paircode", nil, &pc); code != 200 {
		t.Fatalf("paircode: %d", code)
	}
	// The URL is the listener's address, never a name: the phone may
	// not resolve any name (a real iPhone test found exactly that).
	if len(pc.Code) != 8 || !strings.HasPrefix(pc.URL, "https://127.0.0.1:") {
		t.Errorf("paircode: %+v", pc)
	}
	// The matrix is a square of "0"/"1" rows - a QR version 1-10 is
	// 21..57 modules wide - and carries no other character, because the
	// page paints exactly what these rows say. And the pairing patterns
	// sit where ISO/IEC 18004 puts them, so a camera reads the same
	// symbol the qr package drew: a response that only looks like a
	// matrix is worth nothing to a phone.
	if len(pc.QR) < 21 || len(pc.QR) > 57 {
		t.Fatalf("qr rows: %d, want a version 1-10 symbol", len(pc.QR))
	}
	size := len(pc.QR)
	dark := func(r, c int) bool {
		if r < 0 || c < 0 || r >= size || c >= size || pc.QR[r][c] != '1' {
			return false
		}
		return true
	}
	for i, row := range pc.QR {
		if len(row) != size {
			t.Fatalf("qr row %d: %d modules, want %d", i, len(row), size)
		}
		if strings.Trim(row, "01") != "" {
			t.Fatalf("qr row %d: %q holds more than 0 and 1", i, row)
		}
	}
	// The dark cells of the response are the dark cells of the encoder's
	// own matrix, row-major - otherwise this test would only ever prove
	// the drawing patterns of a matrix that is not the one drawn.
	want := qrMustRows(t, pc.URL)
	if len(want) != size {
		t.Fatalf("the url encodes to %d modules, the response says %d", len(want), size)
	}
	for r := range want {
		if want[r] != pc.QR[r] {
			t.Fatalf("response row %d is not the encoder's row:\n got %s\nwant %s", r, pc.QR[r], want[r])
		}
	}
	// The three finder patterns are the standard's 7x7 squares: a dark
	// ring, a light ring, a 3x3 dark centre.
	for _, corner := range [][2]int{{0, 0}, {0, size - 7}, {size - 7, 0}} {
		r0, c0 := corner[0], corner[1]
		for i := 0; i < 7; i++ {
			for j := 0; j < 7; j++ {
				ring := i == 0 || i == 6 || j == 0 || j == 6
				inner := i >= 2 && i <= 4 && j >= 2 && j <= 4
				want := ring || inner
				if got := dark(r0+i, c0+j); got != want {
					t.Fatalf("finder at (%d,%d)+(row %d, col %d): %v, the standard says %v", r0, c0, i, j, got, want)
				}
			}
		}
	}
	// The separators beside each finder stay light, and the timing
	// patterns run alternating from the edge along rows and columns 6 -
	// together they pin the axes, so a transposed matrix cannot pass.
	for _, sep := range []struct{ r0, c0, dr, dc int }{
		// Left finders: the column at 7, rows 0..7. Top finders: the
		// row at 7, columns 0..7 and size-8..size-1. Bottom-left
		// finder: the row at size-8, columns 0..7.
		{0, 7, 1, 0}, {7, 0, 0, 1},
		{0, size - 8, 1, 0}, {7, size - 8, 0, 1},
		{size - 8, 0, 0, 1},
	} {
		for i := 0; i < 8; i++ {
			r, c := sep.r0+sep.dr*i, sep.c0+sep.dc*i
			if dark(r, c) {
				t.Fatalf("the separator at (row %d, col %d) is not light", r, c)
			}
		}
	}
	for i := 8; i < size-8; i++ {
		if dark(6, i) != (i%2 == 0) {
			t.Fatalf("horizontal timing at column %d: %v, want %v", i, dark(6, i), i%2 == 0)
		}
		if dark(i, 6) != (i%2 == 0) {
			t.Fatalf("vertical timing at row %d: %v, want %v", i, dark(i, 6), i%2 == 0)
		}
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

// TestRemoteOffKeepsTheAddress pins the switch's other half: turning the
// listener off stops it but keeps the address in the config, so turning it
// back on comes up on the same address and port instead of a default.
func TestRemoteOffKeepsTheAddress(t *testing.T) {
	ts := newTestServer(t)
	on := map[string]any{"listen": "127.0.0.1:0", "hosts": []string{"hcc.test"}}
	if code := ts.do("PUT", "/api/remote", on, nil); code != 200 {
		t.Fatalf("PUT on: %d", code)
	}
	var out struct {
		Listen  string `json:"listen"`
		Running bool   `json:"running"`
		Off     bool   `json:"off"`
	}
	ts.do("GET", "/api/remote", nil, &out)
	if !out.Running || out.Off {
		t.Fatalf("after on: %+v", out)
	}
	// Off: the listener stops, the address stays in the file.
	off := map[string]any{"listen": "127.0.0.1:0", "hosts": []string{"hcc.test"}, "off": true}
	if code := ts.do("PUT", "/api/remote", off, nil); code != 200 {
		t.Fatalf("PUT off: %d", code)
	}
	ts.do("GET", "/api/remote", nil, &out)
	if out.Running {
		t.Error("the listener kept running after off")
	}
	if !out.Off || out.Listen != "127.0.0.1:0" {
		t.Errorf("off did not keep the address: %+v", out)
	}
	data, err := os.ReadFile(filepath.Join(ts.dir, "control.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "listen: 127.0.0.1:0") {
		t.Errorf("control.yaml lost the address while off:\n%s", data)
	}
	// On again: the kept address comes back up.
	if code := ts.do("PUT", "/api/remote", on, nil); code != 200 {
		t.Fatalf("PUT on again: %d", code)
	}
	ts.do("GET", "/api/remote", nil, &out)
	if !out.Running || out.Off {
		t.Errorf("on again did not restart on the kept address: %+v", out)
	}
}

func TestRemoteBadSettings(t *testing.T) {
	ts := newTestServer(t)
	if code := ts.do("PUT", "/api/remote", map[string]any{"listen": "hcc:7443"}, nil); code != 400 {
		t.Errorf("a hostname as listen address: %d, want 400", code)
	}
	// A wildcard address answers to no name of its own, and the self-made
	// certificate would have to name every address this machine has: it
	// is refused, and the listener stays off.
	if code := ts.do("PUT", "/api/remote", map[string]any{"listen": "0.0.0.0:7443", "hosts": []string{"hcc.test"}}, nil); code != 400 {
		t.Errorf("a wildcard listen: %d, want 400", code)
	}
	// No names typed is fine: the address itself and this machine's
	// <hostname>.local answer, and the certificate names them.
	var out struct {
		Running bool `json:"running"`
	}
	if code := ts.do("PUT", "/api/remote", map[string]any{"listen": "127.0.0.1:0"}, nil); code != 200 {
		t.Fatalf("listen without hosts: %d, want 200", code)
	}
	ts.do("GET", "/api/remote", nil, &out)
	if !out.Running {
		t.Error("the listener with only its own address did not start")
	}
	// Turning it off again.
	if code := ts.do("PUT", "/api/remote", map[string]any{"listen": ""}, nil); code != 200 {
		t.Fatalf("turning it off again: %d", code)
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
	code, _, _ := hub.newPairCode()
	resp, err := cli.Post(base+"/api/pair", "application/json",
		strings.NewReader(`{"code":"`+code+`","name":"Pixel"}`))
	if err != nil {
		t.Fatal(err)
	}
	var tok struct{ Token string }
	_ = json.NewDecoder(resp.Body).Decode(&tok)
	_ = resp.Body.Close()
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
	// The pairing line is the LISTENER'S ADDRESS, never a name: a
	// typed name, a machine name - the phone may not be able to resolve
	// any of them (a real iPhone could not resolve the Mac's .fritz.box
	// name while the Mac itself could). The address is always on the
	// certificate, so the QR works wherever a name would not.
	wantPrefix := "https://127.0.0.1:"
	if !strings.HasPrefix(url, wantPrefix) || !strings.HasSuffix(url, "/pair") || !strings.Contains(fp, ":") {
		t.Errorf("RemoteInfo: %q %q, want the pair URL at %s", url, fp, wantPrefix)
	}
	// A flag run does not rewrite the config file.
	data, _ := os.ReadFile(filepath.Join(ts.dir, "control.yaml"))
	if strings.Contains(string(data), "remote:") {
		t.Errorf("--remote wrote the config:\n%s", data)
	}
}

func TestRemoteFailedSaveKeepsListener(t *testing.T) {
	ts := newTestServer(t)
	ts.do("PUT", "/api/remote", map[string]any{"listen": "127.0.0.1:0", "hosts": []string{"hcc.test"}}, nil)
	got := ts.do("PUT", "/api/remote", map[string]any{"listen": "127.0.0.1:0", "hosts": []string{"hcc.test"},
		"certFile": "/nonexistent/c.pem", "keyFile": "/nonexistent/k.key"}, nil)
	if got == 200 {
		t.Fatal("a garbage certificate path was accepted")
	}
	var out struct {
		Running bool `json:"running"`
	}
	ts.do("GET", "/api/remote", nil, &out)
	if !out.Running {
		t.Error("the failed save took the working listener down with it")
	}
}

func TestRemoteStopsWithServe(t *testing.T) {
	ts := newTestServer(t)
	if err := ts.s.StartRemote("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	l, err := ListenLoopback("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ts.s.Serve(ctx, l) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Serve did not return")
	}
	if url, _ := ts.s.RemoteInfo(); url != "" {
		t.Error("the remote face outlived the Control Center's shutdown")
	}
}

func TestDevicePersistHoldsNoServerLocks(t *testing.T) {
	ts := newTestServer(t)
	// A device's last-seen persist runs while the hub's lock is held.
	// If it ever waits for s.mu again, the Settings save - which takes
	// s.mu and reaches the hub - can deadlock the whole Control
	// Center. So: with both locks held by "someone else", the save
	// must still finish, using only its own cfgMu.
	devs := ts.s.hub.list()
	ts.s.hub.mu.Lock()
	ts.s.mu.Lock()
	done := make(chan error, 1)
	go func() { done <- ts.s.saveRemoteDevices(devs) }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("save: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the device persist waits for a lock a settings save also holds")
	}
	ts.s.mu.Unlock()
	ts.s.hub.mu.Unlock()
}

func TestRemoteTLSPanicsOnCorruptKey(t *testing.T) {
	dir := t.TempDir()
	r := Remote{Listen: "192.168.1.10:7443", Hosts: []string{"hcc.test"}}
	if _, err := remoteTLS(dir, r, mustNames(t, r)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "remote-ca.key"), []byte("not PEM"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := remoteTLS(dir, r, mustNames(t, r)); err == nil {
		t.Error("a corrupt CA key was accepted")
	}
}

func TestRemoteTLSCoversNewNames(t *testing.T) {
	dir := t.TempDir()
	r1 := Remote{Listen: "192.168.1.10:7443", Hosts: []string{"one.test"}}
	first, err := remoteTLS(dir, r1, mustNames(t, r1))
	if err != nil {
		t.Fatal(err)
	}
	r2 := Remote{Listen: "192.168.1.10:7443", Hosts: []string{"one.test", "two.test"}}
	second, err := remoteTLS(dir, r2, mustNames(t, r2))
	if err != nil {
		t.Fatal(err)
	}
	if second.Cert.Leaf == first.Cert.Leaf {
		t.Error("the new name is not on a new certificate")
	}
	var has bool
	for _, n := range second.Cert.Leaf.DNSNames {
		if n == "two.test" {
			has = true
		}
	}
	if !has {
		t.Errorf("the certificate does not cover the newly added name: %v", second.Cert.Leaf.DNSNames)
	}
	// The CA stays: the phone keeps its trust.
	if !bytes.Equal(second.CAPEM, first.CAPEM) {
		t.Error("the CA turned over with the certificate")
	}
}

func TestPairBaseIPv6(t *testing.T) {
	ts := newTestServer(t)
	if err := ts.s.StartRemote("[::1]:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ts.s.remoteStop() })
	url, _ := ts.s.RemoteInfo()
	// The address, never a name (a phone may not resolve any name):
	// an IPv6 address carries its brackets.
	if !strings.HasPrefix(url, "https://[::1]:") {
		t.Errorf("pair URL %q: an IPv6 address needs brackets", url)
	}
}

// TestPairBaseUsesAddressNotName is the regression a real iPhone test
// found: the QR preferred the first typed name, and the phone could not
// resolve it ("server can't be found") while the Mac itself could. The
// pairing URL is the listener's address even when names are configured.
func TestPairBaseUsesAddressNotName(t *testing.T) {
	ts := newTestServer(t)
	ts.do("PUT", "/api/remote", map[string]any{"listen": "127.0.0.1:0", "hosts": []string{"my-macbook-pro.fritz.box"}}, nil)
	t.Cleanup(func() { ts.s.remoteStop() })
	url, _ := ts.s.RemoteInfo()
	if !strings.HasPrefix(url, "https://127.0.0.1:") {
		t.Errorf("pair URL %q: a typed name must not replace the address", url)
	}
	if strings.Contains(url, "fritz.box") {
		t.Errorf("pair URL %q still carries the name", url)
	}
}
