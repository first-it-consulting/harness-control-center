package control

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The agent page saves through the editor it mounts, so the editor has to
// hand itself back and its save has to answer. A test with a stand-in editor
// passed while the real one answered nothing and the question never came;
// hack/handover's "unsaved-run" step clicks the whole way.
func TestEditorHandsItselfBack(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("web", "harness-form.js"))
	if err != nil {
		t.Fatal(err)
	}
	for what, re := range map[string]string{
		"harnessEditor does not return the editor": `(?s)export async function harnessEditor\(.*?\n  return ed;[^\n]*\n}\n`,
		"save does not answer the saved name":      `(?s)\nasync function save\(ed\) \{.*?\n    return r\.name;\n`,
	} {
		if !regexp.MustCompile(re).Match(src) {
			t.Error(what)
		}
	}
}
