//go:build unix

package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/egress"
	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// TestEgressFactoryBrokersMCPCredential proves the wiring end to end: a
// harness whose remote MCP server names a credential gets that credential
// into the egress proxy's list (so the broker adds it to the server's
// requests) and its https host into the CA (so the request is seen). The
// credential is NOT in permissions.credentials - that is the point: the
// broker reads it from the store for the server that names it.
func TestEgressFactoryBrokersMCPCredential(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "jira-token")
	if err := os.WriteFile(secret, []byte("Bearer s"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(dir, "credentials.yaml")
	storeYAML := "jira:\n  hosts: [mcp.example]\n  scheme: https\n  port: 443\n  header: Authorization\n  secretFile: " + secret + "\n"
	if err := os.WriteFile(store, []byte(storeYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	h, err := spec.Parse([]byte(`
apiVersion: hcc/v1alpha1
kind: Harness
metadata:
  name: mcp-cred
spec:
  runtime: claude-code
  prompt: Use the jira MCP server.
  mcp:
    servers:
      - name: jira
        url: https://mcp.example/mcp
        credential: jira
  permissions:
    network:
      egress:
        - host: mcp.example
`))
	if err != nil {
		t.Fatal(err)
	}

	factory := egressFactory(nil, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	proxy, err := factory(runner.EgressJob{Harness: h, JobID: "job-1"})
	if err != nil {
		t.Fatal(err)
	}
	p, ok := proxy.(*egress.Proxy)
	if !ok {
		t.Fatalf("proxy is %T, want *egress.Proxy", proxy)
	}
	c, ok := p.Credentials["mcp.example"]
	if !ok {
		t.Fatalf("mcp.example not brokered, have %v", p.Credentials)
	}
	if c.Name != "jira" || c.Scheme != "https" || c.Port != 443 {
		t.Errorf("brokered credential = %s, want jira https mcp.example:443", c.Name)
	}
	if p.CA == nil {
		t.Error("the https MCP host did not join the CA, its request would not be seen")
	}
}

// TestEgressFactoryRefusesMCPCredentialNotOnTheRunner is the denial path:
// the server names a credential the runner's store does not have, so the
// job must not start with an unauthenticated hole.
func TestEgressFactoryRefusesMCPCredentialNotOnTheRunner(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, "credentials.yaml")
	if err := os.WriteFile(store, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := spec.Parse([]byte(`
apiVersion: hcc/v1alpha1
kind: Harness
metadata:
  name: mcp-cred
spec:
  runtime: claude-code
  prompt: Use the jira MCP server.
  mcp:
    servers:
      - name: jira
        url: https://mcp.example/mcp
        credential: jira
  permissions:
    network:
      egress:
        - host: mcp.example
`))
	if err != nil {
		t.Fatal(err)
	}
	factory := egressFactory(nil, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := factory(runner.EgressJob{Harness: h, JobID: "job-1"}); err == nil {
		t.Fatal("a missing MCP credential was accepted")
	}
}
