package spec

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

// TestPrivateSuffixesMatchTheWeb pins the web's PRIVATE_SUFFIXES to the
// parser's own list: the rating's words, the form's private hint and the
// parser must agree on what "internal" means, or a name can be private
// for one and public for another. The test reads the web file itself, so
// changing one list without the other fails here.
func TestPrivateSuffixesMatchTheWeb(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "control", "web", "harness-form.js"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`const PRIVATE_SUFFIXES = \[([^\]]*)\];`).FindSubmatch(src)
	if m == nil {
		t.Fatal("the web's PRIVATE_SUFFIXES list is gone; this test must follow it")
	}
	var js []string
	for _, q := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(string(m[1]), -1) {
		js = append(js, q[1])
	}
	if len(js) == 0 {
		t.Fatal("the web's PRIVATE_SUFFIXES list is empty")
	}
	want := slices.Clone(privateNames)
	slices.Sort(js)
	slices.Sort(want)
	if !slices.Equal(js, want) {
		t.Errorf("the web's private suffixes %v are not the parser's %v", js, want)
	}
}
