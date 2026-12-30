package policy

import (
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// FuzzModelLocalNeverChangesDecisions pins the boundary of the model's
// "runs in my own network" declaration: it reaches the rating's words and
// nothing else. For a random harness shape, every decision the Engine makes
// must be identical with spec.model.local set and unset - the allowlist,
// the resolved-IP rule and the broker never read it (ADR-0028).
func FuzzModelLocalNeverChangesDecisions(f *testing.F) {
	f.Add([]byte(base+modelOnHome), "mac-studio.fritz.box", 8000, "llm", "tree")
	f.Add([]byte(base+modelOnPublic), "api.anthropic.com", 443, "anthropic", "tree")
	f.Add([]byte(base), "nas.lan", 11434, "", "")
	f.Fuzz(func(t *testing.T, doc []byte, host string, port int, cred, tool string) {
		h, err := spec.Parse(doc)
		if err != nil {
			return
		}
		// The same harness with the declaration toggled: a shallow copy is
		// enough, because nothing but the model's flag is touched.
		toggled := *h
		if h.Spec.Model != nil {
			m := *h.Spec.Model
			m.Local = !m.Local
			toggled.Spec.Model = &m
		}
		e1, err := New(h)
		if err != nil {
			return
		}
		e2, err := New(&toggled)
		if err != nil {
			t.Fatalf("the declaration changed whether the harness is valid: %v", err)
		}
		if e1.CheckEgress(host, port) != e2.CheckEgress(host, port) {
			t.Fatalf("the declaration changed the egress decision for %s:%d", host, port)
		}
		if e1.CheckCredential(cred) != e2.CheckCredential(cred) {
			t.Fatalf("the declaration changed the credential decision for %q", cred)
		}
		if e1.CheckToolInstall(tool) != e2.CheckToolInstall(tool) {
			t.Fatalf("the declaration changed the install decision for %q", tool)
		}
		if e1.CheckSpawnSubagent(1) != e2.CheckSpawnSubagent(1) {
			t.Fatal("the declaration changed the subagent decision")
		}
		if e1.RequiresApproval("fs.read") != e2.RequiresApproval("fs.read") {
			t.Fatal("the declaration changed an approval gate")
		}
		if e1.CheckChild(h.Spec.Permissions) != e2.CheckChild(h.Spec.Permissions) {
			t.Fatal("the declaration changed the child check")
		}
	})
}
