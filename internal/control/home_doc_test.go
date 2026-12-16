package control

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestHomeDocChecksAsHarness pins the contract between the Home page and
// the spec: the document buildDoc builds must survive the server's own
// path - the form encoder, then the parse and check behind the Start
// button. #75 renamed the wording "harness" to "agent" and carried the
// spec literal along with it (kind: "Agent"), so Home could not start
// anything: the server refused the document and the dialog said Start
// "undefined"?. The JS-side view tests stub the check answer, so only
// this test feeds the built document through the real parser.
func TestHomeDocChecksAsHarness(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed; the home document is only checked in the browser")
	}
	abs, err := filepath.Abs(filepath.Join("web", "home.js"))
	if err != nil {
		t.Fatal(err)
	}
	// node's module loader takes a URL, and on Windows it reads a bare
	// "d:\..." as a protocol, so hand it the file URL it asks for.
	src := `
const { buildDoc } = await import(new URL("__HOME_JS__"));
const doc = buildDoc({
  sentence: "Check the nightly backups and tell me what changed.",
  target: "server:hcc-dev",
  provider: { name: "anthropic", url: "https://api.anthropic.com", credential: "anth-key" },
  model: "claude-x",
  when: "once",
  cron: "",
});
process.stdout.write(JSON.stringify(doc));
`
	src = strings.ReplaceAll(src, "__HOME_JS__", "file:///"+strings.TrimPrefix(filepath.ToSlash(abs), "/"))
	script := filepath.Join(t.TempDir(), "home.mjs")
	if err := os.WriteFile(script, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, script).Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	// The server's own path: the form document becomes YAML, and the check
	// behind the Start button parses and rates it.
	yamlDoc, err := encodeForm(out)
	if err != nil {
		t.Fatalf("the home document does not encode: %v", err)
	}
	c, h := checkHarness(yamlDoc)
	if !c.Valid {
		t.Fatalf("the home document does not check: %v", c.Errors)
	}
	if h == nil || h.Metadata.Name != "check-the-nightly-backups" {
		t.Fatalf("the home document does not carry its name: %+v", h)
	}
}
