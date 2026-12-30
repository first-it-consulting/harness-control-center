package control

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/credentials"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// The web forms say what is wrong with a text before it is saved
// (web/textrules.js). Every sample here goes to that rule and to the server's
// own check, and the two have to agree: a form stricter than the server locks
// people out, a laxer one lets them find out after Save.
func TestTextRulesParity(t *testing.T) {
	inRange := func(lo, hi time.Duration) func(string) error {
		return func(s string) error {
			d, err := time.ParseDuration(s) // as runnerd's Config.Validate does
			if err == nil && (d < lo || d > hi) {
				err = errString("out of range")
			}
			return err
		}
	}
	rules := []struct {
		js     string // an expression of (v), "" when fine
		server func(string) error
		good   []string
		bad    []string
	}{
		{js: `r.urlProblem(v)`, server: func(v string) error {
			return spec.ValidateModel(&spec.Model{Name: "m", Endpoint: v}, true)
		},
			good: []string{"https://api.example.com", "http://nas.lan:8443/v1", "https://api.example.com/", "https://a.example.com/v1/x-y_z"},
			bad:  []string{"api.example.com", "ftp://a.example.com", "https://", "https://me:pw@a.example.com", "https://a.example.com?x=1", "https://a.example.com#x", "https://a.example.com:99999", "https://a.example.com:x", "https://10.0.0.1", "https://nodot", "https://a_b.example.com", "https://a.example.com/a b"}},
		{js: `r.urlProblem(v, { https: true })`, server: func(v string) error {
			return spec.ValidateMCPServer(spec.MCPServer{Name: "m", URL: v})
		},
			good: []string{"https://api.example.com/mcp", "https://claude-memory.internal.example.com/mcp"},
			bad:  []string{"http://api.example.com/mcp", "https://api.example.com/mcp?key=1", "https://user@api.example.com/mcp", "https://192.168.1.4/mcp"}},
		{js: `r.hostListProblem(v)`, server: func(v string) error {
			return spec.ValidateHostName(spec.NormalizeHost(v))
		},
			good: []string{"api.example.com", "API.Example.com", "nas.lan", "a.example.com."},
			bad:  []string{"*.example.com", "10.0.0.1", "nodot", "a_b.example.com", "-a.example.com", "a..example.com"}},
		{js: `r.policyHostsProblem(v)`, server: func(v string) error {
			host, ports, _ := strings.Cut(v, ":")
			p := PolicyHost{Host: strings.ToLower(host)}
			for _, s := range strings.FieldsFunc(ports, func(c rune) bool { return c == '/' }) {
				var n int
				if json.Unmarshal([]byte(s), &n) != nil {
					return errString("not a number")
				}
				p.Ports = append(p.Ports, n)
			}
			ps := Policies{Policies: []Policy{{Name: "p", Hosts: []PolicyHost{p}, Private: true}}}
			return ps.Validate()
		},
			good: []string{"github.com", "*.example.com", "nas.lan:8443", "git.lan:22/443"},
			bad:  []string{"https://github.com", "*.com", "nas.lan:0", "nas.lan:70000", "nas.lan:abc", "10.0.0.1", "nodot"}},
		{js: `r.envNameProblem(v)`, server: spec.CheckEnvName,
			good: []string{"DB_HOST", "_x", "a1"},
			bad:  []string{"1A", "A-B", "A B", "PATH", "path", "ANTHROPIC_KEY", "HTTPS_PROXY", "HCC_X", "LD_PRELOAD", strings.Repeat("A", 65)}},
		{js: `r.secretFileProblem(v)`, server: func(v string) error {
			_, err := spec.Parse([]byte("apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata:\n  name: a\nspec:\n  target: local\n  runtime: claude-code\n  prompt: x\n  model:\n    name: m\n    endpoint: https://m.example.com\n  permissions:\n    secrets:\n      - name: s\n        file: " + string(must(json.Marshal(v))) + "\n"))
			return err
		},
			good: []string{".kube/config", "token", "a/b/c", ".ssh/id_ed25519"},
			bad:  []string{"/etc/passwd", "../x", "a/../b", "./x", "a b", ".bashrc", ".claude/settings.json", ".ssh/authorized_keys", "a//b", "a/"}},
		{js: `r.sshAddressProblem(v)`, server: func(v string) error {
			return RunnerRef{Name: "r", SSH: v}.Validate()
		},
			good: []string{"box", "me@10.0.0.5", "build-box.example.com", "_x"},
			bad:  []string{"box:22", "a b", "-oProxyCommand=x", "ssh://box", "me@box/x", "[fd00::1]"}},
		{js: `r.socketPathProblem(v)`, server: func(v string) error {
			if runtime.GOOS == "windows" {
				v = "C:" + filepath.FromSlash(v) // an absolute path there has a drive
				if !strings.HasPrefix(v, `C:\`) {
					return errString("not absolute")
				}
			}
			return RunnerRef{Name: "r", Socket: v}.Validate()
		},
			good: []string{"/run/hcc/runner.sock", "/tmp/a b.sock"},
			bad:  []string{"runner.sock", "./runner.sock", "/run//x.sock", "/run/../x.sock", "/run/./x", "/run/"}},
		{js: `r.nameProblem(v)`, server: func(v string) error {
			if !spec.ValidName(v) {
				return errString("name")
			}
			return nil
		},
			good: []string{"a", "db-password", strings.Repeat("a", 63)},
			bad:  []string{"-a", "a-", "A", "a_b", "a b", strings.Repeat("a", 64)}},
		{js: `r.listenNamesProblem(v)`, server: func(v string) error {
			return Remote{Listen: "127.0.0.1:7443", Hosts: []string{strings.ToLower(v)}}.Validate()
		},
			good: []string{"mac.fritz.box", "mac", "10.0.0.5", "fd00::1"},
			bad:  []string{"mac:7443", "a_b", "-mac"}},
		{js: `r.durationProblem(v, { min: "1m", max: "24h" })`, server: inRange(time.Minute, 24*time.Hour),
			good: []string{"1m", "30m", "1h30m", "24h", "1.5h", "90s"},
			bad:  []string{"30", "abc", "59s", "25h", "-5m", "5 m", "1d"}},
		{js: `r.durationProblem(v, { min: "1h", max: "87600h" })`, server: inRange(time.Hour, 87600*time.Hour),
			good: []string{"1h", "60m", "720h", "87600h"},
			bad:  []string{"59m", "87601h", "off"}},
		{js: `r.headerProblem(v)`, server: func(v string) error {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "credentials.yaml"), nil, 0o600); err != nil {
				return err
			}
			return credentials.Set(filepath.Join(dir, "credentials.yaml"), filepath.Join(dir, "secrets"),
				credentials.Entry{Name: "c", Hosts: []string{"a.example.com"}, Scheme: "https", Port: 443, Header: v}, []byte("x"))
		},
			good: []string{"x-api-key", "Authorization"},
			bad:  []string{"x_api_key", "x api", "Host", "content-length", "Proxy-Authorization", strings.Repeat("a", 65)}},
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	abs, err := filepath.Abs(filepath.Join("web", "textrules.js"))
	if err != nil {
		t.Fatal(err)
	}
	mod := "file:///" + strings.TrimPrefix(filepath.ToSlash(abs), "/")
	for _, r := range rules {
		if strings.Contains(r.js, "header") && runtime.GOOS == "windows" {
			continue // credentials are not edited on Windows
		}
		samples := append(append([]string{}, r.good...), r.bad...)
		in, err := json.Marshal(samples)
		if err != nil {
			t.Fatal(err)
		}
		src := "import * as r from " + string(must(json.Marshal(mod))) + ";\nconsole.log(JSON.stringify(" + string(in) + ".map((v) => " + r.js + ")));"
		out, err := exec.Command(node, "--input-type=module", "-e", src).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", r.js, err, out)
		}
		var said []string
		if err := json.Unmarshal(out, &said); err != nil {
			t.Fatalf("%s: %q", r.js, out)
		}
		for i, v := range samples {
			want := i < len(r.good)
			if err := r.server(v); (err == nil) != want {
				t.Errorf("%s: the server on %q: %v, the sample says fine=%v", r.js, v, err, want)
			}
			if (said[i] == "") != want {
				t.Errorf("%s on %q: %q, the server says fine=%v", r.js, v, said[i], want)
			}
		}
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}
