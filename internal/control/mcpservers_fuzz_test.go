package control

import "testing"

// FuzzMCPRefsIn feeds arbitrary YAML to the reference scan. The scan
// decides who uses a catalogue server - and the same walk runs inside
// resolveMCP before a document is checked, saved or submitted - so a
// document that crashes it would take the Control Center down.
func FuzzMCPRefsIn(f *testing.F) {
	f.Add([]byte("spec:\n  mcp:\n    servers:\n      - {name: github}\n"))
	f.Add([]byte("spec:\n  mcp:\n    servers:\n      - name: github\n        tools: [a, b]\n"))
	f.Add([]byte("apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: m}\n"))
	f.Add([]byte("- a\n- b\n"))
	f.Add([]byte("mcp:\n  servers:\n    - name: github\n      credential: x\n"))
	f.Add([]byte("\x00\xfe\xff"))
	f.Fuzz(func(t *testing.T, doc []byte) {
		for name := range mcpRefsIn(doc) {
			// The scan only names what a reference could be: a name the
			// catalogue could hold.
			if !nameRe.MatchString(name) {
				t.Fatalf("reference %q is not a valid name", name)
			}
		}
	})
}
