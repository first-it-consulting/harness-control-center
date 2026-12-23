package control

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// Adding a base builds the runner's own version on it, from the npm package
// with the other C library, and each image is updated apart from then on.
func TestAddABaseOnARunner(t *testing.T) {
	glibcOld := "sha512-" + strings.Repeat("G", 86) + "=="
	glibcNew := "sha512-" + strings.Repeat("N", 86) + "=="
	pack := func(a, b string) string {
		return fmt.Sprintf(`{"dist-tags":{"latest":"2.1.354"},"time":{"2.1.354":"2026-12-20T10:00:00.000Z"},"versions":{"2.1.353":{"dist":{"integrity":%q}},"2.1.354":{"dist":{"integrity":%q}}}}`, a, b)
	}
	packs := map[string]string{
		"/@anthropic-ai/claude-code":                  pack(oldSum, newSum),
		"/@anthropic-ai/claude-code-linux-arm64-musl": pack(oldSum, newSum),
		"/@anthropic-ai/claude-code-linux-arm64":      pack(glibcOld, glibcNew),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, ok := packs[r.URL.Path]; ok {
			_, _ = io.WriteString(w, p)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	pointRegistry(t, srv.URL+"/")

	ts := newTestServer(t)
	built := make(chan string, 1)
	tune := func(canAdd bool) func(runner.Config) runner.Config {
		return func(c runner.Config) runner.Config {
			c.Arch = "arm64"
			c.HarnessBuilder = func(image, version, integrity string, _ bool) ([]runner.HarnessVersion, string, error) {
				built <- image + " " + version + " " + integrity
				return []runner.HarnessVersion{{Name: "claude-code", Version: version}}, "staging", nil
			}
			c.HarnessSwap = func(string, string) error { return nil }
			if canAdd {
				c.HarnessAdd = func(string) (*tools.Catalog, error) { return nil, nil }
			}
			c.Harnesses = map[string][]runner.HarnessVersion{"claude-code": {{Name: "claude-code", Version: "2.1.353"}}}
			return c
		}
	}
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "mac", Socket: startRunnerTuned(t, tune(true))}, nil)
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "old", Socket: startRunnerTuned(t, tune(false))}, nil)
	post := func(runnerName, action, base string) (int, string) {
		var out map[string]any
		code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": runnerName, "action": action, "base": base}, &out)
		return code, fmt.Sprint(out)
	}
	for _, c := range []struct {
		runner, action, base string
		want                 int
	}{
		{"mac", "add", "", http.StatusBadRequest},
		{"mac", "add", "alpine", http.StatusBadRequest},
		{"mac", "add", "debian", http.StatusBadRequest},
		{"mac", "update", "../x", http.StatusBadRequest},
		{"mac", "rebuild", "wolfi", http.StatusConflict}, // it is not there yet
		{"old", "add", "wolfi", http.StatusConflict},
	} {
		if code, out := post(c.runner, c.action, c.base); code != c.want {
			t.Errorf("%s %s %q: %d %s, want %d", c.runner, c.action, c.base, code, out, c.want)
		}
	}

	wait := func(want string) {
		t.Helper()
		select {
		case got := <-built:
			if got != want {
				t.Fatalf("built %q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("nothing was built")
		}
	}
	if code, out := post("mac", "add", "wolfi"); code != http.StatusAccepted {
		t.Fatalf("add: %d %s", code, out)
	}
	wait("claude-code-wolfi 2.1.353 " + glibcOld)

	c, err := ts.s.client("mac")
	if err != nil {
		t.Fatal(err)
	}
	var st runner.Status
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && !slices.Contains(st.Images, "claude-code-wolfi"); time.Sleep(5 * time.Millisecond) {
		if st, err = c.Info(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Contains(st.Images, "claude-code-wolfi") || len(st.AddableImages) != 0 {
		t.Fatalf("after adding: images %v, addable %v", st.Images, st.AddableImages)
	}
	if code, out := post("mac", "add", "wolfi"); code != http.StatusConflict {
		t.Errorf("adding it twice: %d %s", code, out)
	}
	if code, out := post("mac", "update", "wolfi"); code != http.StatusAccepted {
		t.Fatalf("update: %d %s", code, out)
	}
	wait("claude-code-wolfi 2.1.354 " + glibcNew)
}
