package spec

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	yaml "go.yaml.in/yaml/v4"
)

// importOK imports a block that must succeed and returns the result. The
// store lookup vouches for every name unless a test hands its own: a
// reference in a block finds its name in the store, as in a real one.
func importOK(t *testing.T, block string, known ...func(string) bool) ImportResult {
	t.Helper()
	res, err := ImportMCPServers([]byte(block), storeKnown(known))
	if err != nil {
		t.Fatalf("ImportMCPServers(%s): %v", block, err)
	}
	return res
}

// importFail imports a block that must fail, checks that a failed import
// leaves nothing behind, and returns the error text.
func importFail(t *testing.T, block string, known ...func(string) bool) string {
	t.Helper()
	res, err := ImportMCPServers([]byte(block), storeKnown(known))
	if err == nil {
		t.Fatalf("ImportMCPServers(%s) succeeded; want an error", block)
	}
	if len(res.Servers) != 0 || len(res.Secrets) != 0 || len(res.Credentials) != 0 || len(res.Notes) != 0 {
		t.Errorf("a failed import returned a result: %+v", res)
	}
	return err.Error()
}

// storeKnown is the store lookup a test hands the importer: the one it
// was given, or - with none - every name, as a store that holds them all.
func storeKnown(known []func(string) bool) func(string) bool {
	if len(known) > 0 && known[0] != nil {
		return known[0]
	}
	return func(string) bool { return true }
}

// assertNoLiteral checks that none of the literals survives in the
// servers, however they are written down.
func assertNoLiteral(t *testing.T, res ImportResult, literals ...string) {
	t.Helper()
	y, err := yaml.Marshal(res.Servers)
	if err != nil {
		t.Fatalf("marshal servers: %v", err)
	}
	j, err := json.Marshal(res.Servers)
	if err != nil {
		t.Fatalf("json servers: %v", err)
	}
	for _, lit := range literals {
		if lit == "" {
			continue
		}
		if strings.Contains(string(y), lit) || strings.Contains(string(j), lit) {
			t.Errorf("the imported servers still carry the literal %q:\n%s\n%s", lit, y, j)
		}
	}
}

func TestImportMCPServers(t *testing.T) {
	t.Run("wrapped stdio", func(t *testing.T) {
		res := importOK(t, `{"mcpServers":{"notes":{"command":"npx","args":["-y","mcp-server-notes@1.0.0"]}}}`)
		if len(res.Servers) != 1 {
			t.Fatalf("servers = %+v", res.Servers)
		}
		s := res.Servers[0]
		if s.Name != "notes" || s.Command != "npx" || !reflect.DeepEqual(s.Args, []string{"-y", "mcp-server-notes@1.0.0"}) {
			t.Errorf("server = %+v", s)
		}
		if s.Transport() != "stdio" {
			t.Errorf("transport = %q", s.Transport())
		}
		if len(res.Secrets) != 0 || len(res.Credentials) != 0 || len(res.Notes) != 0 {
			t.Errorf("result = %+v", res)
		}
	})

	t.Run("bare map", func(t *testing.T) {
		res := importOK(t, `{"notes":{"command":"npx","args":["-y","mcp-server-notes@1.0.0"]}}`)
		if len(res.Servers) != 1 || res.Servers[0].Name != "notes" {
			t.Fatalf("servers = %+v", res.Servers)
		}
	})

	t.Run("env literal moves to the store", func(t *testing.T) {
		const lit = "ghp_literal123"
		res := importOK(t, `{"mcpServers":{"github":{"command":"npx","args":["-y","@x/y@1.0.0"],"env":{"GITHUB_TOKEN":"`+lit+`"}}}}`)
		if len(res.Servers) != 1 {
			t.Fatalf("servers = %+v", res.Servers)
		}
		want := EnvValue{Secret: "github-github-token"} //nolint:gosec // a name the import generates, not a credential
		if got := res.Servers[0].Env["GITHUB_TOKEN"]; got != want {
			t.Errorf("env[GITHUB_TOKEN] = %+v, want %+v", got, want)
		}
		if want := []ImportedSecret{{Name: "github-github-token", Value: lit}}; !reflect.DeepEqual(res.Secrets, want) {
			t.Errorf("secrets = %+v, want %+v", res.Secrets, want)
		}
		assertNoLiteral(t, res, lit)
		// The servers round-trip through YAML and JSON unchanged.
		y, err := yaml.Marshal(res.Servers)
		if err != nil {
			t.Fatal(err)
		}
		var back []MCPServer
		if err := yaml.Unmarshal(y, &back); err != nil {
			t.Fatalf("round trip: %v\n%s", err, y)
		}
		if !reflect.DeepEqual(back, res.Servers) {
			t.Errorf("round trip = %+v, want %+v", back, res.Servers)
		}
		j, err := json.Marshal(res.Servers)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(j), `"secret":"github-github-token"`) {
			t.Errorf("json = %s", j)
		}
	})

	t.Run("env reference passes through", func(t *testing.T) {
		res := importOK(t, `{"mcpServers":{"github":{"command":"npx","env":{"TOKEN":{"secret":"my-pat"}}}}}`)
		if got := res.Servers[0].Env["TOKEN"]; got != (EnvValue{Secret: "my-pat"}) {
			t.Errorf("env[TOKEN] = %+v", got)
		}
		if len(res.Secrets) != 0 {
			t.Errorf("secrets = %+v", res.Secrets)
		}
	})

	t.Run("empty env literal moves too", func(t *testing.T) {
		res := importOK(t, `{"mcpServers":{"github":{"command":"npx","env":{"TOKEN":""}}}}`)
		if want := []ImportedSecret{{Name: "github-token", Value: ""}}; !reflect.DeepEqual(res.Secrets, want) {
			t.Errorf("secrets = %+v, want %+v", res.Secrets, want)
		}
		if got := res.Servers[0].Env["TOKEN"]; got != (EnvValue{Secret: "github-token"}) {
			t.Errorf("env[TOKEN] = %+v", got)
		}
	})

	t.Run("header literal becomes a credential", func(t *testing.T) {
		const lit = "Bearer xyz"
		res := importOK(t, `{"mcpServers":{"jira":{"type":"http","url":"https://Jira.Example.com/mcp","headers":{"Authorization":"`+lit+`"}}}}`)
		if len(res.Servers) != 1 {
			t.Fatalf("servers = %+v", res.Servers)
		}
		if res.Servers[0].Credential != "jira" {
			t.Errorf("credential = %q", res.Servers[0].Credential)
		}
		want := []ImportedCredential{{Name: "jira", Host: "jira.example.com", Port: 443, Header: "Authorization", Value: lit}}
		if !reflect.DeepEqual(res.Credentials, want) {
			t.Errorf("credentials = %+v, want %+v", res.Credentials, want)
		}
		assertNoLiteral(t, res, lit)
	})

	t.Run("the credential keeps the URL's port", func(t *testing.T) {
		const lit = "Bearer xyz"
		res := importOK(t, `{"mcpServers":{"jira":{"type":"http","url":"https://jira.example.com:8443/mcp","headers":{"Authorization":"`+lit+`"}}}}`)
		want := []ImportedCredential{{Name: "jira", Host: "jira.example.com", Port: 8443, Header: "Authorization", Value: lit}}
		if !reflect.DeepEqual(res.Credentials, want) {
			t.Errorf("credentials = %+v, want %+v", res.Credentials, want)
		}
		assertNoLiteral(t, res, lit)
	})

	t.Run("header reference passes through", func(t *testing.T) {
		res := importOK(t, `{"mcpServers":{"jira":{"type":"http","url":"https://jira.example.com/mcp","headers":{"Authorization":{"credential":"jira-token"}}}}}`)
		if res.Servers[0].Credential != "jira-token" {
			t.Errorf("credential = %q", res.Servers[0].Credential)
		}
		if len(res.Credentials) != 0 {
			t.Errorf("credentials = %+v", res.Credentials)
		}
	})

	t.Run("two headers are refused", func(t *testing.T) {
		err := importFail(t, `{"mcpServers":{"jira":{"type":"http","url":"https://jira.example.com/mcp","headers":{"Authorization":"a","X-Key":"b"}}}}`)
		if !strings.Contains(err, "only one header per remote server can be imported; add the rest as credentials") {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("headers on a stdio server are refused", func(t *testing.T) {
		err := importFail(t, `{"mcpServers":{"x":{"command":"npx","headers":{"Authorization":"a"}}}}`)
		if !strings.Contains(err, "only remote servers (http, sse) can have headers") {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("client-specific keys are noted, not errors", func(t *testing.T) {
		res := importOK(t, `{"mcpServers":{"github":{"command":"npx","disabled":true,"autoApprove":["x"]}}}`)
		if len(res.Servers) != 1 {
			t.Fatalf("servers = %+v", res.Servers)
		}
		want := []string{`github: ignored "autoApprove"`, `github: ignored "disabled"`}
		if !reflect.DeepEqual(res.Notes, want) {
			t.Errorf("notes = %q, want %q", res.Notes, want)
		}
	})

	t.Run("unknown top-level key is an error", func(t *testing.T) {
		err := importFail(t, `{"mcpServers":{},"theme":"dark"}`)
		if !strings.Contains(err, `unknown top-level key "theme"`) {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("a name is normalised with a note", func(t *testing.T) {
		res := importOK(t, `{"My Server":{"command":"npx"}}`)
		if len(res.Servers) != 1 || res.Servers[0].Name != "my-server" {
			t.Fatalf("servers = %+v", res.Servers)
		}
		if want := []string{`My Server: renamed to "my-server"`}; !reflect.DeepEqual(res.Notes, want) {
			t.Errorf("notes = %q, want %q", res.Notes, want)
		}
	})

	t.Run("names that collide are refused", func(t *testing.T) {
		err := importFail(t, `{"My Server":{"command":"npx"},"my-server":{"command":"uvx"}}`)
		if !strings.Contains(err, `both import to "my-server"`) {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("a name with nothing to normalise to is refused", func(t *testing.T) {
		err := importFail(t, `{"!!!":{"command":"npx"}}`)
		if !strings.Contains(err, "a server name needs letters or digits") {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("an error never carries a value", func(t *testing.T) {
		const lit = "ghp_secret_value"
		for _, block := range []string{
			`{"mcpServers":{"github":{"command":"npx","env":"` + lit + `"}}}`,
			`{"mcpServers":{"github":{"command":"npx","env":{"TOKEN":[1,"` + lit + `"]}}}}`,
			`{"mcpServers":{"github":{"command":"npx","args":"` + lit + `"}}}`,
		} {
			if err := importFail(t, block); strings.Contains(err, lit) {
				t.Errorf("the error carries the literal: %q", err)
			}
		}
	})

	t.Run("duplicate keys are refused", func(t *testing.T) {
		err := importFail(t, `{"mcpServers":{"a":{"command":"npx"},"a":{"command":"uvx"}}}`)
		if !strings.Contains(err, "not an mcpServers block") {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("a block carries at most 200 servers", func(t *testing.T) {
		var b strings.Builder
		b.WriteString(`{"mcpServers":{`)
		for i := range 201 {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `"s%03d":{"command":"npx"}`, i)
		}
		b.WriteString("}}")
		err := importFail(t, b.String())
		if !strings.Contains(err, "at most 200 servers") {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("a block is at most 256 KiB", func(t *testing.T) {
		big := `{"mcpServers":{"s":{"command":"npx","args":["` + strings.Repeat("x", 256*1024) + `"]}}}`
		err := importFail(t, big)
		if !strings.Contains(err, "at most 256 KiB") {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("not a JSON object", func(t *testing.T) {
		for _, block := range []string{`null`, `[1,2]`, `"str"`} {
			if err := importFail(t, block); !strings.Contains(err, "an mcpServers block is a JSON object") {
				t.Errorf("block %s: error = %q", block, err)
			}
		}
		if err := importFail(t, `not json`); !strings.Contains(err, "not valid JSON near byte") {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("an error never echoes the block", func(t *testing.T) {
		const lit = "ghp_secretvalue"
		for _, block := range []string{
			`{"mcpServers":{"github":{"command":"` + lit + `",},}}`, // a syntax error beside the literal
			`{"` + lit + `":1,"` + lit + `":2}`,                     // the same key twice, and it looks like a secret
		} {
			if err := importFail(t, block); strings.Contains(err, lit) {
				t.Errorf("the error echoes the block: %q", err)
			}
		}
	})

	t.Run("a token in the URL never surfaces", func(t *testing.T) {
		for _, tt := range []struct{ raw, token, want string }{
			{"https://x.example.com/mcp?api_key=ghpquerytok", "ghpquerytok", "the query carries a token"},
			{"https://x.example.com/mcp?v=1", "", "must not contain credentials, a query or a fragment"},
			{"https://usr:ghpusertok@x.example.com/mcp", "ghpusertok", "put the password in a credential"},
			{"https://x.example.com/ghppathtok /seg", "ghppathtok", "url is not valid"},
		} {
			err := importFail(t, `{"mcpServers":{"x":{"type":"http","url":"`+tt.raw+`"}}}`)
			if !strings.Contains(err, tt.want) {
				t.Errorf("url %s: error = %q, want it to say %q", tt.raw, err, tt.want)
			}
			if tt.token != "" && strings.Contains(err, tt.token) {
				t.Errorf("url %s: the error carries the token: %q", tt.raw, err)
			}
		}
	})

	t.Run("streamable-http is read as http", func(t *testing.T) {
		res := importOK(t, `{"mcpServers":{"jira":{"type":"streamable-http","url":"https://jira.example.com/mcp"}}}`)
		if len(res.Servers) != 1 || res.Servers[0].Type != "http" || res.Servers[0].Transport() != "http" {
			t.Fatalf("servers = %+v", res.Servers)
		}
		if want := []string{`jira: type streamable-http is read as http`}; !reflect.DeepEqual(res.Notes, want) {
			t.Errorf("notes = %q, want %q", res.Notes, want)
		}
		res = importOK(t, `{"mcpServers":{"jira":{"type":"streamableHttp","url":"https://jira.example.com/mcp"}}}`)
		if res.Servers[0].Type != "http" || !reflect.DeepEqual(res.Notes, []string{`jira: type streamableHttp is read as http`}) {
			t.Errorf("servers = %+v notes = %q", res.Servers, res.Notes)
		}
	})

	t.Run("mcpServers that is not an object", func(t *testing.T) {
		err := importFail(t, `{"mcpServers":"x"}`)
		if !strings.Contains(err, "mcpServers must be an object of servers") {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("a server that is not an object", func(t *testing.T) {
		err := importFail(t, `{"mcpServers":{"github":"npx"}}`)
		if !strings.Contains(err, "a server is a JSON object") {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("an empty block imports nothing", func(t *testing.T) {
		res := importOK(t, `{}`)
		if len(res.Servers) != 0 {
			t.Errorf("servers = %+v", res.Servers)
		}
	})

	t.Run("two variables importing to one secret name are refused", func(t *testing.T) {
		err := importFail(t, `{"mcpServers":{"s":{"command":"npx","env":{"FOO_BAR":"v1","foo-bar":"v2"}}}}`)
		if !strings.Contains(err, `import to the same secret name "s-foo-bar"`) {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("a secret name over 63 characters is refused", func(t *testing.T) {
		key := strings.Repeat("A", 62)
		err := importFail(t, `{"mcpServers":{"s":{"command":"npx","env":{"`+key+`":"v"}}}}`)
		if !strings.Contains(err, "longer than 63 characters") {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("the validator still runs on every server", func(t *testing.T) {
		err := importFail(t, `{"mcpServers":{"x":{"type":"http","url":"http://x.example.com/mcp"}}}`)
		if !strings.Contains(err, "must be an https:// URL") {
			t.Errorf("error = %q", err)
		}
		err = importFail(t, `{"mcpServers":{"x":{}}}`)
		if !strings.Contains(err, "exactly one of url, plugin or command") {
			t.Errorf("error = %q", err)
		}
		err = importFail(t, `{"mcpServers":{"x":{"type":"grpc","url":"https://x.example.com/mcp"}}}`)
		if !strings.Contains(err, `must be "stdio", "http" or "sse"`) {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("an sse server imports like a remote one", func(t *testing.T) {
		res := importOK(t, `{"mcpServers":{"events":{"type":"sse","url":"https://sse.example.com/events"}}}`)
		if len(res.Servers) != 1 || res.Servers[0].Transport() != "sse" {
			t.Fatalf("servers = %+v", res.Servers)
		}
	})

	t.Run("servers come out in name order", func(t *testing.T) {
		res := importOK(t, `{"zeta":{"command":"npx"},"alpha":{"command":"uvx"}}`)
		if len(res.Servers) != 2 || res.Servers[0].Name != "alpha" || res.Servers[1].Name != "zeta" {
			t.Fatalf("servers = %+v", res.Servers)
		}
	})
}

// TestImportReusedRefsAreListed checks that a pasted block reusing names
// the store already holds lists them apart from the names it creates:
// the env variable or the header, the server and the store's name - a
// name, never a value.
func TestImportReusedRefsAreListed(t *testing.T) {
	res := importOK(t, `{"mcpServers":{"github":{"type":"http","url":"https://api.github.com/mcp",`+
		`"env":{"GITHUB_PAT":{"secret":"github-pat"}},"headers":{"Authorization":{"credential":"gh-token"}}}}}`,
		func(name string) bool { return name == "github-pat" || name == "gh-token" })
	want := []ImportedReuse{
		{Server: "github", Name: "gh-token", Header: "Authorization"},
		{Server: "github", Name: "github-pat", Env: "GITHUB_PAT"},
	}
	if !reflect.DeepEqual(res.Reused, want) {
		t.Fatalf("reused = %+v", res.Reused)
	}
	// A block of references only creates no names of its own.
	if len(res.Secrets) != 0 || len(res.Credentials) != 0 {
		t.Fatalf("a block of references only created names: %+v %+v", res.Secrets, res.Credentials)
	}
}

// TestImportMissingRefsAreRefused checks that a reference to a name the
// store does not hold is refused - in words that name the missing name
// and never a value - for both kinds of reference.
func TestImportMissingRefsAreRefused(t *testing.T) {
	holds := func(names ...string) func(string) bool {
		set := map[string]bool{}
		for _, n := range names {
			set[n] = true
		}
		return func(name string) bool { return set[name] }
	}
	msg := importFail(t, `{"mcpServers":{"github":{"type":"http","url":"https://api.github.com/mcp","env":{"GITHUB_PAT":{"secret":"github-pat"}}}}}`, holds())
	if !strings.Contains(msg, `no secret named "github-pat"`) {
		t.Errorf("the refusal says: %s", msg)
	}
	msg = importFail(t, `{"mcpServers":{"github":{"type":"http","url":"https://api.github.com/mcp","headers":{"Authorization":{"credential":"gh-token"}}}}}`, holds())
	if !strings.Contains(msg, `no credential named "gh-token"`) {
		t.Errorf("the refusal says: %s", msg)
	}
	// One held and one not: the refusal names the missing one, and the
	// held one is not refused for its neighbour.
	msg = importFail(t, `{"mcpServers":{"github":{"type":"http","url":"https://api.github.com/mcp","env":{"A":{"secret":"held"},"B":{"secret":"missing"}}}}}`, holds("held"))
	if !strings.Contains(msg, `no secret named "missing"`) || strings.Contains(msg, `"held"`) {
		t.Errorf("the refusal says: %s", msg)
	}
}

func FuzzImportMCPServers(f *testing.F) {
	for _, seed := range []string{
		`{"mcpServers":{"github":{"command":"npx","args":["-y","@x/y@1.0.0"],"env":{"GITHUB_TOKEN":"ghp_literal"}}}}`,
		`{"My Server":{"type":"http","url":"https://Jira.Example.com/mcp","headers":{"Authorization":"Bearer t"}}}`,
		`{"mcpServers":{"s":{"command":"npx","env":{"A_B":"v","a-b":"w"}}}}`,
		`{}`,
		`{"mcpServers":{}}`,
		`null`,
		`not json`,
		`{"mcpServers":{"a":{"command":"npx"},"a":{"command":"uvx"}}}`,
		`{"mcpServers":{"a":{"env":"ghp_x"}}}`,
		`{"mcpServers":{"日本":{"command":"npx"}}}`,
		// A block that reuses names the store holds: the reference path
		// the importer checks and lists.
		`{"mcpServers":{"github":{"type":"http","url":"https://api.github.com/mcp","env":{"GITHUB_PAT":{"secret":"github-pat"}},"headers":{"Authorization":{"credential":"gh-token"}}}}}`,
		// The same block against a store that holds nothing: every
		// reference refused.
		`{"mcpServers":{"github":{"type":"http","url":"https://api.github.com/mcp","env":{"GITHUB_PAT":{"secret":"github-pat"}}}}}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		// The store vouches for every name: the reused path is the one
		// under test, and the refusal path has its own tests.
		res, err := ImportMCPServers(data, func(string) bool { return true })
		if err != nil {
			// A failed import leaves nothing behind, so no literal can
			// escape through the result.
			if len(res.Servers) != 0 || len(res.Secrets) != 0 || len(res.Credentials) != 0 || len(res.Reused) != 0 || len(res.Notes) != 0 {
				t.Fatal("a failed import returned a result")
			}
			return
		}
		// The literals moved out: every env value of an imported server
		// is a reference (a literal that stayed would be one that did
		// not move), every moved secret is referenced by some server,
		// and every moved header is named by its server's credential.
		// A substring check on the whole server cannot say this - a
		// short literal like "0" sits inside any name or command that
		// contains it, which is the user's own text, not a leak.
		refs := map[string]bool{}
		for _, s := range res.Servers {
			for k, v := range s.Env {
				if v.Secret == "" {
					t.Fatalf("server %s env %s kept a literal value", s.Name, k)
				}
				refs[v.Secret] = true
			}
		}
		for _, sec := range res.Secrets {
			if !refs[sec.Name] {
				t.Fatalf("secret %s is not referenced by any server", sec.Name)
			}
		}
		for _, c := range res.Credentials {
			found := false
			for _, s := range res.Servers {
				if s.Name == c.Name && s.Credential == c.Name {
					found = true
				}
			}
			if !found {
				t.Fatalf("credential %s is not named by its server", c.Name)
			}
		}
		// And the servers stay parseable: what the import produced is
		// what the catalogue can store and read back.
		y, mErr := yaml.Marshal(res.Servers)
		if mErr != nil {
			t.Fatalf("marshal: %v", mErr)
		}
		var back []MCPServer
		if err := yaml.Unmarshal(y, &back); err != nil {
			t.Fatalf("round trip: %v\n%s", err, y)
		}
		// A nil slice and an empty one are the same import; yaml reads
		// "[]" as empty, not nil.
		if len(back) != len(res.Servers) {
			t.Fatalf("round trip differs:\n%+v\n%+v", back, res.Servers)
		}
		for i := range back {
			if !reflect.DeepEqual(back[i], res.Servers[i]) {
				t.Fatalf("round trip differs:\n%+v\n%+v", back, res.Servers)
			}
		}
	})
}
