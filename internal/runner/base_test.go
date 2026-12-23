package runner

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/policy"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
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

// Another base of a program the runner has is built, put in place and taken
// into service while the runner runs; everything else unknown stays unknown.
func TestAddABase(t *testing.T) {
	const image = "claude-code-wolfi"
	events := make(chan HarnessUpdate, 8)
	addErr := errors.New("the disk is full")
	var added []string
	cfg := Config{
		HarnessUpdateEvents: events, Provider: newFakeProvider(), Images: []string{"base", "claude-code"},
		HarnessBuilder: func(string, string, string, bool) ([]HarnessVersion, string, error) {
			return []HarnessVersion{{Name: "claude-code", Version: "2.1.353"}}, "staging", nil
		},
		HarnessSwap: func(string, string) error { return nil },
		HarnessAdd: func(image string) (*tools.Catalog, error) {
			added = append(added, image)
			if addErr != nil {
				return nil, addErr
			}
			return tools.Parse(strings.NewReader("jq 1.8-r0 jq-1.8-r0.apk\n"))
		},
	}
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	for _, name := range []string{"claude-code-debian", "nope-wolfi", "base2", "-wolfi", "base-wolfi", "claude-code-wolfi-wolfi"} {
		if err := r.StartHarnessUpdate(name, "2.1.353", sum353, "", false); !errors.Is(err, ErrUnknownImage) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := r.StartHarnessUpdate(image, "2.1.353", sum353, "", true); !errors.Is(err, ErrUnknownImage) {
		t.Errorf("a roll back of an image that is not there: %v", err)
	}

	// It could not be added: the runner says why and does not offer it.
	if err := r.StartHarnessUpdate(image, "2.1.353", sum353, "", false); err != nil {
		t.Fatal(err)
	}
	readState(t, events, HarnessUpdateFailed)
	st := r.Status()
	if slices.Contains(st.Images, image) || !strings.Contains(st.HarnessUpdates[image].Detail, "disk is full") {
		t.Errorf("after a failure: images %v, state %+v", st.Images, st.HarnessUpdates[image])
	}

	addErr = nil
	if err := r.StartHarnessUpdate(image, "2.1.353", sum353, "owner", false); err != nil {
		t.Fatal(err)
	}
	readState(t, events, HarnessUpdateReady)
	st = r.Status()
	if len(st.AddableImages) != 0 {
		t.Errorf("still addable: %v", st.AddableImages)
	}
	if !slices.Contains(st.Images, image) || st.Harnesses[image][0].Version != "2.1.353" || len(st.Tools[image]) != 1 || len(added) != 2 {
		t.Errorf("after adding: %+v, added %v", st, added)
	}
	id, err := r.Submit(wolfiHarness(t))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, r, id, StateSucceeded)

	// A runner whose images are fixed adds none.
	cfg.HarnessAdd, cfg.HarnessUpdateEvents = nil, nil
	fixed, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := fixed.StartHarnessUpdate(image, "2.1.353", sum353, "", false); !errors.Is(err, ErrUnknownImage) {
		t.Errorf("a runner that cannot add: %v", err)
	}
	_ = fixed.Shutdown(context.Background())
}
