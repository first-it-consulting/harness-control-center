package runner

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/policy"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

func wolfiHarness(t *testing.T) *spec.Harness {
	t.Helper()
	h, err := spec.Parse([]byte(`apiVersion: hcc/v1alpha1
kind: Harness
metadata:
  name: glibc-agent
spec:
  runtime: claude-code
  prompt: x
  sandbox:
    base: wolfi
`))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// A base boots its own image, and only on a runner that has it: never the
// default one in its place, which could not run what the agent needs.
func TestBaseBootsItsOwnImage(t *testing.T) {
	r := newRunner(t, newFakeProvider(), 1)
	if _, err := r.Submit(wolfiHarness(t)); err == nil || !strings.Contains(err.Error(), "not on wolfi (Wolfi, glibc)") {
		t.Fatalf("a runner without the base: %v", err)
	}

	p := newFakeProvider()
	r, err := New(Config{Provider: p, Images: []string{"base", "claude-code", "claude-code-wolfi"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	id, err := r.Submit(wolfiHarness(t))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateSucceeded)
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.specs) != 1 || p.specs[0].Image != "claude-code-wolfi" {
		t.Errorf("booted %+v", p.specs)
	}
}

func TestExplainNamesTheBase(t *testing.T) {
	h := wolfiHarness(t)
	for base, want := range map[string]string{
		"wolfi":  "in the claude-code-wolfi image (Wolfi, glibc).",
		"alpine": "in the claude-code image.",
		"":       "in the claude-code image.",
	} {
		h.Spec.Sandbox.Base = base
		e, err := policy.New(h)
		if err != nil {
			t.Fatal(err)
		}
		if text := strings.Join(e.Explain(), "\n"); !strings.Contains(text, want) {
			t.Errorf("base %q: the explanation lacks %q:\n%s", base, want, text)
		}
	}
}
