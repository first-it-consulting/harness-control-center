package spec

import (
	"strings"
	"testing"
)

func TestImageFor(t *testing.T) {
	for _, tt := range []struct{ image, base, want string }{
		{"claude-code", "", "claude-code"},
		{"claude-code", BaseAlpine, "claude-code"},
		{"claude-code", BaseWolfi, "claude-code-wolfi"},
	} {
		got := ImageFor(tt.image, tt.base)
		if got != tt.want {
			t.Errorf("ImageFor(%q, %q) = %q, want %q", tt.image, tt.base, got, tt.want)
		}
		image, base := SplitImage(got)
		if image != tt.image || (base != tt.base && tt.base != "") {
			t.Errorf("SplitImage(%q) = %q, %q", got, image, base)
		}
	}
	for _, name := range []string{"-wolfi", "wolfi", "claude-code-debian", "my-image"} {
		if image, base := SplitImage(name); image != name || base != BaseAlpine {
			t.Errorf("SplitImage(%q) = %q, %q", name, image, base)
		}
	}
}

func TestSandboxBase(t *testing.T) {
	doc := func(sandbox string) string {
		return "apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata:\n  name: a\nspec:\n  runtime: claude-code\n  prompt: x\n  model:\n    name: m\n    endpoint: https://m.example.com\n  sandbox:\n" + sandbox
	}
	for in, want := range map[string]string{
		"    cpus: 1\n":                             "claude-code",
		"    base: alpine\n":                        "claude-code",
		"    base: wolfi\n":                         "claude-code-wolfi",
		"    image: claude-code\n    base: wolfi\n": "claude-code-wolfi",
		"    image: claude-code-wolfi\n":            "claude-code-wolfi",
	} {
		h, err := Parse([]byte(doc(in)))
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if got := h.Spec.Sandbox.ImageName(); got != want {
			t.Errorf("%q boots %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"    base: debian\n": "planned but not available yet",
		"    base: Wolfi\n":  "must be one of alpine, wolfi",
		"    base: ../x\n":   "must be one of",
		"    image: claude-code-wolfi\n    base: wolfi\n": "names its base already",
	} {
		if _, err := Parse([]byte(doc(in))); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "spec.sandbox.base") {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
	// A helper runs on what its parent runs on.
	h, err := Parse([]byte(doc("    base: wolfi\n    timeout: 30m\n")))
	if err != nil {
		t.Fatal(err)
	}
	c, err := Child(h, &Subagent{Prompt: "y"}, h.Spec.Sandbox.Timeout.Duration)
	if err != nil || c.Spec.Sandbox.ImageName() != "claude-code-wolfi" {
		t.Errorf("the helper: %+v, %v", c, err)
	}
}
