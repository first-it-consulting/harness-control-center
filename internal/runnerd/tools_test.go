// The runner's tools endpoint (ADR-0026): the names the harness form's
// picker suggests. These tests cover the HTTP surface - what a query is
// allowed to ask for and what comes back - because the runner package tests
// what the names actually are.

package runnerd

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// toolsServer is a runnerd server over a runner with the given tool setup.
func toolsServer(t *testing.T, cfg runner.Config) *Server {
	t.Helper()
	cfg.Provider = testProvider{}
	cfg.Images = []string{"base", "claude-code"}
	r, err := runner.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	return NewServer(r, t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// callTools asks the endpoint and decodes the answer when there is one.
func callTools(t *testing.T, s *Server, query string) (int, ToolsAvailable) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/tools/available"+query, nil))
	var out ToolsAvailable
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decoding %s: %v", rec.Body, err)
		}
	}
	return rec.Code, out
}

func catalogOf(t *testing.T, lines string) *tools.Catalog {
	t.Helper()
	cat, err := tools.Parse(strings.NewReader(lines))
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

// TestToolsAvailableListsTheCatalog: no mirror is configured, so the
// runner says so and offers what the image already carries.
func TestToolsAvailableListsTheCatalog(t *testing.T) {
	s := toolsServer(t, runner.Config{Tools: map[string]*tools.Catalog{
		"base": catalogOf(t, "git 2.47-r0 git-2.47-r0.apk\nmake 4.4-r2 make-4.4-r2.apk\n"),
	}})
	code, got := callTools(t, s, "")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if got.Mirror != runner.MirrorNone {
		t.Errorf("mirror = %q, want %q", got.Mirror, runner.MirrorNone)
	}
	if strings.Join(got.Names, ",") != "git,make" {
		t.Errorf("names = %v, want git and make", got.Names)
	}
	// The prefix reaches the runner: a picker that typed "ma" is told about
	// make and not about git.
	if _, got := callTools(t, s, "?q=ma"); strings.Join(got.Names, ",") != "make" {
		t.Errorf("q=ma gave %v, want make alone", got.Names)
	}
	// An image the runner does not have answers with nothing rather than an
	// error: the picker is showing one image at a time and may be behind.
	if code, got := callTools(t, s, "?image=elsewhere"); code != http.StatusOK || len(got.Names) != 0 {
		t.Errorf("unknown image: %d %v, want 200 and no names", code, got.Names)
	}
}

// TestToolsAvailableBoundsTheAnswer: the default is a handful of names and
// the cap is what one response may hold, however many the runner carries.
func TestToolsAvailableBoundsTheAnswer(t *testing.T) {
	// Eighty distinct names, well over either bound: the catalog refuses a
	// duplicate, so each needs its own name.
	var lines strings.Builder
	for i := range 80 {
		name := "pkg" + strconv.Itoa(i)
		lines.WriteString(name + " 1.0-r0 " + name + "-1.0-r0.apk\n")
	}
	s := toolsServer(t, runner.Config{Tools: map[string]*tools.Catalog{
		"base": catalogOf(t, lines.String()),
	}})
	if _, got := callTools(t, s, ""); len(got.Names) != defaultToolLimit {
		t.Errorf("default limit gave %d names, want %d", len(got.Names), defaultToolLimit)
	}
	if _, got := callTools(t, s, "?limit=5"); len(got.Names) != 5 {
		t.Errorf("limit 5 gave %d names", len(got.Names))
	}
	if _, got := callTools(t, s, "?limit=1000"); len(got.Names) != maxToolLimit {
		t.Errorf("limit 1000 gave %d names, want the cap of %d", len(got.Names), maxToolLimit)
	}
	// A limit that is not a positive number is refused, not clamped: a
	// caller that meant something else should be told.
	for _, q := range []string{"?limit=0", "?limit=-3", "?limit=many", "?limit="} {
		if q == "?limit=" {
			continue // an empty limit is the default, which is allowed
		}
		if code, _ := callTools(t, s, q); code != http.StatusBadRequest {
			t.Errorf("%s gave %d, want 400", q, code)
		}
	}
}

// TestToolsAvailableRefusesAQueryItCannotSearchFor: q is a package-name
// prefix and nothing more. A prefix no real name could begin with is not
// searched for, and one long enough to be a payload is not carried.
func TestToolsAvailableRefusesAQueryItCannotSearchFor(t *testing.T) {
	s := toolsServer(t, runner.Config{Tools: map[string]*tools.Catalog{
		"base": catalogOf(t, "git 2.47-r0 git-2.47-r0.apk\n"),
	}})
	bad := []string{
		"?q=../etc",        // a path
		"?q=git%20rm",      // a space
		"?q=%3B%20drop",    // a separator
		"?q=-leading-dash", // a name may not begin with one
		"?q=" + strings.Repeat("a", maxToolQueryLen+1), // too long
	}
	for _, q := range bad {
		if code, _ := callTools(t, s, q); code != http.StatusBadRequest {
			t.Errorf("%s gave %d, want 400", q, code)
		}
	}
	// The longest allowed prefix is accepted, and so is the empty one.
	if code, _ := callTools(t, s, "?q="+strings.Repeat("a", maxToolQueryLen)); code != http.StatusOK {
		t.Errorf("a %d-character prefix gave %d, want 200", maxToolQueryLen, code)
	}
	if code, _ := callTools(t, s, "?q="); code != http.StatusOK {
		t.Errorf("an empty prefix gave %d, want 200", code)
	}
}

// TestToolsAvailableWhenTheMirrorIsDown: a runner whose mirror does not
// answer still answers, with the names it has and the state said plainly.
func TestToolsAvailableWhenTheMirrorIsDown(t *testing.T) {
	s := toolsServer(t, runner.Config{
		Tools: map[string]*tools.Catalog{"base": catalogOf(t, "git 2.47-r0 git-2.47-r0.apk\n")},
		// Keys that are not there: the index cannot be verified, which is
		// the same outcome for the picker as a mirror that never answers.
		ToolSources: map[string]tools.Source{"base": {Mirror: "https://mirror.invalid/alpine", Repos: []string{"main"}, Keys: t.TempDir()}},
	})
	code, got := callTools(t, s, "")
	if code != http.StatusOK {
		t.Fatalf("a mirror that is down gave %d, want 200 and the catalog", code)
	}
	if got.Mirror != runner.MirrorUnreachable {
		t.Errorf("mirror = %q, want %q", got.Mirror, runner.MirrorUnreachable)
	}
	if strings.Join(got.Names, ",") != "git" {
		t.Errorf("names = %v, want the catalog's own", got.Names)
	}
}
