package main

import (
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/credentials"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

func TestBrokerModel(t *testing.T) {
	llm := credentials.Credential{Name: "llm", Hosts: []string{"llm.example"}, Scheme: "http", Port: 4000, Header: "x-api-key", Value: "s"}
	api := credentials.Credential{Name: "api", Hosts: []string{"api.example"}, Scheme: "https", Port: 443, Header: "x-api-key", Value: "s"}
	tests := map[string]struct {
		have    map[string]credentials.Credential
		model   spec.Model
		wantErr string
		metered bool // a credential-less entry was added
	}{
		"https without credential is metered": {map[string]credentials.Credential{}, spec.Model{Name: "m", Endpoint: "https://open.example"}, "", true},
		"matching credential":                 {map[string]credentials.Credential{"llm.example": llm}, spec.Model{Name: "m", Endpoint: "http://llm.example:4000", Credential: "llm"}, "", false},
		"http needs a credential":             {map[string]credentials.Credential{}, spec.Model{Name: "m", Endpoint: "http://llm.example:4000"}, "give its connection a key on the Models page", false},
		"port mismatch":                       {map[string]credentials.Credential{"llm.example": llm}, spec.Model{Name: "m", Endpoint: "http://llm.example:5000", Credential: "llm"}, "does not match", false},
		"scheme mismatch":                     {map[string]credentials.Credential{"api.example": api}, spec.Model{Name: "m", Endpoint: "http://api.example:443", Credential: "api"}, "does not match", false},
		"credential for another host":         {map[string]credentials.Credential{"api.example": api}, spec.Model{Name: "m", Endpoint: "https://open.example", Credential: "api"}, "is not for the model endpoint", false},
		"host covered by another credential":  {map[string]credentials.Credential{"api.example": api}, spec.Model{Name: "m", Endpoint: "https://api.example", Credential: "other"}, "not \"other\"", false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := brokerModel(tt.have, &tt.model)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			_, host, _ := tt.model.EndpointHostPort()
			c, ok := tt.have[host]
			if !ok {
				t.Fatal("model endpoint not brokered")
			}
			if tt.metered && (c.Header != "" || c.Value != "") {
				t.Errorf("metering-only entry carries a credential: %v", c)
			}
		})
	}
}

func TestBrokerMCPCreds(t *testing.T) {
	jira := credentials.Credential{Name: "jira", Hosts: []string{"mcp.example"}, Scheme: "https", Port: 443, Header: "Authorization", Value: "Bearer s"}
	secret := credentials.Credential{Name: "tok", Kind: credentials.KindSecret, Value: "s"}
	other := credentials.Credential{Name: "other", Hosts: []string{"mcp.example"}, Scheme: "https", Port: 443, Header: "x-api-key", Value: "v"}
	yes := func(string, int) bool { return true }
	no := func(string, int) bool { return false }
	tests := map[string]struct {
		byHost   map[string]credentials.Credential
		store    map[string]credentials.Credential
		servers  []spec.MCPServer
		allowed  func(string, int) bool
		wantErr  string
		brokered string // host that must end up in byHost with the named credential
		wantName string
	}{
		"remote server without a credential is left alone": {
			map[string]credentials.Credential{}, map[string]credentials.Credential{},
			[]spec.MCPServer{{Name: "jira", Type: "http", URL: "https://mcp.example/mcp"}}, yes, "", "", "",
		},
		"stdio server is skipped": {
			map[string]credentials.Credential{}, map[string]credentials.Credential{},
			[]spec.MCPServer{{Name: "local", Command: "mcp-local", Credential: "jira"}}, yes, "", "", "",
		},
		"matching credential is brokered": {
			map[string]credentials.Credential{}, map[string]credentials.Credential{"jira": jira},
			[]spec.MCPServer{{Name: "jira", Type: "http", URL: "https://mcp.example/mcp", Credential: "jira"}}, yes, "", "mcp.example", "jira",
		},
		"credential not on the runner": {
			map[string]credentials.Credential{}, map[string]credentials.Credential{},
			[]spec.MCPServer{{Name: "jira", Type: "http", URL: "https://mcp.example/mcp", Credential: "jira"}}, yes, "does not exist on this runner", "", "",
		},
		"a secret is never brokered": {
			map[string]credentials.Credential{}, map[string]credentials.Credential{"tok": secret},
			[]spec.MCPServer{{Name: "jira", Type: "http", URL: "https://mcp.example/mcp", Credential: "tok"}}, yes, "is a secret for the agent", "", "",
		},
		"credential for another host": {
			map[string]credentials.Credential{}, map[string]credentials.Credential{"jira": {Name: "jira", Hosts: []string{"other.example"}, Scheme: "https", Port: 443}},
			[]spec.MCPServer{{Name: "jira", Type: "http", URL: "https://mcp.example/mcp", Credential: "jira"}}, yes, "is not for https://mcp.example:443", "", "",
		},
		"scheme mismatch": {
			map[string]credentials.Credential{}, map[string]credentials.Credential{"jira": {Name: "jira", Hosts: []string{"mcp.example"}, Scheme: "http", Port: 443}},
			[]spec.MCPServer{{Name: "jira", Type: "http", URL: "https://mcp.example/mcp", Credential: "jira"}}, yes, "is not for https://mcp.example:443", "", "",
		},
		"port mismatch": {
			map[string]credentials.Credential{}, map[string]credentials.Credential{"jira": {Name: "jira", Hosts: []string{"mcp.example"}, Scheme: "https", Port: 443}},
			[]spec.MCPServer{{Name: "jira", Type: "http", URL: "https://mcp.example:8443/mcp", Credential: "jira"}}, yes, "is not for https://mcp.example:8443", "", "",
		},
		"host the harness may not reach": {
			map[string]credentials.Credential{}, map[string]credentials.Credential{"jira": jira},
			[]spec.MCPServer{{Name: "jira", Type: "http", URL: "https://mcp.example/mcp", Credential: "jira"}}, no, "may not reach on port 443", "", "",
		},
		"host already covered by another credential": {
			map[string]credentials.Credential{"mcp.example": other}, map[string]credentials.Credential{"jira": jira},
			[]spec.MCPServer{{Name: "jira", Type: "http", URL: "https://mcp.example/mcp", Credential: "jira"}}, yes, "already covered by credential \"other\"", "", "",
		},
		"host already covered by the same credential is fine": {
			map[string]credentials.Credential{"mcp.example": jira}, map[string]credentials.Credential{"jira": jira},
			[]spec.MCPServer{{Name: "jira", Type: "http", URL: "https://mcp.example/mcp", Credential: "jira"}}, yes, "", "mcp.example", "jira",
		},
		"unreadable url": {
			map[string]credentials.Credential{}, map[string]credentials.Credential{"jira": jira},
			[]spec.MCPServer{{Name: "jira", Type: "http", URL: "http://[::1", Credential: "jira"}}, yes, "has an unreadable url", "", "",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := brokerMCPCreds(tt.byHost, tt.store, tt.servers, tt.allowed)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tt.brokered == "" {
				if len(tt.byHost) != 0 {
					t.Errorf("byHost = %v, want empty", tt.byHost)
				}
				return
			}
			c, ok := tt.byHost[tt.brokered]
			if !ok {
				t.Fatalf("host %q not brokered: %v", tt.brokered, tt.byHost)
			}
			if c.Name != tt.wantName {
				t.Errorf("brokered credential = %q, want %q", c.Name, tt.wantName)
			}
		})
	}
}
