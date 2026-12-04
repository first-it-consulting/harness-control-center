package control

import (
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
