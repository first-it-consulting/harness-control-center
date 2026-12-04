package control

import (
	"net/http"
	"net/url"
	"os"
	"strconv"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// A switched-off connection is a connection an agent cannot use: every
// start path in the Control Center refuses with the same sentence
// (user report: "in the setting page from the agents i can run an agent
// even if the provider is diabled."). A run at an off connection only
// fails later, at the model, far from the switch that caused it.

// atEndpoint is a harness whose model sits at one address. The egress
// rule names that address and its port, as the harness form builds it.
func atEndpoint(name, endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		panic(err)
	}
	port := 443
	if u.Scheme == "http" {
		port = 80
	}
	if p := u.Port(); p != "" {
		port, _ = strconv.Atoi(p)
	}
	return `apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: ` + name + `}
spec:
  runtime: claude-code
  prompt: hi
  model: {name: m, endpoint: '` + endpoint + `'}
  permissions: {network: {allowPrivateNetworks: true, egress: [{host: ` + u.Hostname() + `, ports: [` + strconv.Itoa(port) + `]}]}}
`
}

// setProviders writes the catalog as the Connections page saves it.
func (ts *testServer) setProviders(t *testing.T, yaml string) {
	t.Helper()
	if err := os.WriteFile(ts.s.modelsPath(), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
}

const offProviders = `providers:
  - name: lab
    type: ollama
    url: http://lab.lan:11434
    disabled: true
  - name: anth
    type: anthropic
    url: https://api.anthropic.com
`

func TestOffConnectionMatching(t *testing.T) {
	ts := newTestServer(t)
	ts.setProviders(t, offProviders+`  - name: twin
    type: other
    url: http://lab.lan:11434
    credential: twin-key
    disabled: true
`)
	cases := []struct {
		name     string
		endpoint string
		want     string
	}{
		{"the off connection", "http://lab.lan:11434", "lab"},
		{"another port is another server", "http://lab.lan:11435", ""},
		{"the on connection", "https://api.anthropic.com", ""},
	}
	for _, tc := range cases {
		_, h := checkHarness(atEndpoint("worker", tc.endpoint))
		got, off := ts.s.offConnection(h.Spec.Model)
		if off != (tc.want != "") || (off && got != tc.want) {
			t.Errorf("%s: offConnection = %q,%v want %q", tc.name, got, off, tc.want)
		}
	}
	// A harness without a model meets no connection.
	if _, h := checkHarness(okHarness); h.Spec.Model != nil {
		t.Fatal("okHarness grew a model")
	} else if _, off := ts.s.offConnection(h.Spec.Model); off {
		t.Error("a harness without a model met a connection")
	}
	// Two connections at one address with different keys: the model
	// without a credential meets the credential-less "lab" (first match,
	// and the only one its key-less model could use).
	if conn, off := ts.s.offConnection(modelAt("http://lab.lan:11434", "")); !off || conn != "lab" {
		t.Errorf("a credential-less model blamed %q,%v, want lab", conn, off)
	}
	// A credential the store does not hold matches no connection: the
	// run goes on to the failure the switch did not cause.
	if _, off := ts.s.offConnection(modelAt("http://lab.lan:11434", "twin-key")); off {
		t.Error("a credential nobody holds blamed a connection")
	}
	// The twin's credential, stored as the Connections page stores it:
	// for that host, so the keyed twin is blamed - not the lab.
	secret := "sk-twin-0123456789abcdef"
	if code := ts.do(http.MethodPut, "/api/credentials/twin-key", credentialChange{
		Hosts: []string{"lab.lan"}, Scheme: "http", Port: 11434, Header: "Authorization", Prefix: "Bearer ", Secret: &secret,
	}, nil); code != http.StatusOK {
		t.Fatalf("store twin-key: %d", code)
	}
	// lab comes first in the catalog and has no credential, so a model
	// naming twin-key must skip it and blame twin.
	if conn, off := ts.s.offConnection(modelAt("http://lab.lan:11434", "twin-key")); !off || conn != "twin" {
		t.Errorf("the keyed model blamed %q,%v, want twin", conn, off)
	}
	// A credential of that name but for another host is not the twin's:
	// the same host under another name, and another port.
	if code := ts.do(http.MethodPut, "/api/credentials/elsewhere-key", credentialChange{
		Hosts: []string{"elsewhere.lan"}, Scheme: "http", Port: 9999, Header: "Authorization", Prefix: "Bearer ", Secret: &secret,
	}, nil); code != http.StatusOK {
		t.Fatalf("store elsewhere-key: %d", code)
	}
	if _, off := ts.s.offConnection(modelAt("http://lab.lan:11434", "elsewhere-key")); off {
		t.Error("a credential for another host blamed a connection")
	}
	// And the store's own host rule stands: a credential elsewhere-key
	// for elsewhere.lan:9999 is simply not the lab's or the twin's.
	if _, off := ts.s.offConnection(modelAt("http://elsewhere.lan:9999", "twin-key")); off {
		t.Error("a model at a host no connection has blamed one")
	}
}

// modelAt is a harness model as a stored harness would carry it.
func modelAt(endpoint, credential string) *spec.Model {
	m := &spec.Model{Name: "m", Endpoint: endpoint}
	if credential != "" {
		m.Credential = credential
	}
	return m
}

func TestOffConnectionUnreadableCatalog(t *testing.T) {
	ts := newTestServer(t)
	if err := os.WriteFile(ts.s.modelsPath(), []byte("providers: [\n  broken: : :\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// An unreadable catalog is not a refusal: the run goes on to the
	// failure the switch did not cause.
	if _, off := ts.s.offConnection(modelAt("http://lab.lan:11434", "")); off {
		t.Error("an unreadable catalog refused a run it knows nothing about")
	}
}
