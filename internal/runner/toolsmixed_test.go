// A job that needs a package the image's catalog does not carry stages its
// own tool drive (ADR-0026), and the guest installs every file the task
// names from that one drive. These tests pin what that promise demands
// when a harness mixes a catalog tool with an on-demand one - the user's
// [curl, jq] job died in the guest with "zlib … (no such package)"
// because the staged drive held only the fetched files.

package runner

import (
	"slices"
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// mixedMirror is the user's case in miniature: curl with its dependency
// chain (libssl3, which needs zlib) as the image's catalog carries it,
// and jq, which the catalog does not offer, next door on the mirror.
func mixedMirror(t *testing.T) *mirrorFixture {
	t.Helper()
	return newMirrorFixtureRepos(t, []string{"main"}, map[string]map[string]fixturePkg{"main": {
		"curl":      {Version: "8.23.0-r0", Deps: []string{"libssl3"}},
		"libssl3":   {Version: "3.5.10-r0", Deps: []string{"zlib"}},
		"zlib":      {Version: "1.4-r0"},
		"jq":        {Version: "1.8.2-r0", Deps: []string{"oniguruma"}},
		"oniguruma": {Version: "3.2.5-r0"},
	}})
}

func mixedRunner(t *testing.T) (*Runner, *mirrorFixture) {
	t.Helper()
	mirror := mixedMirror(t)
	cache, err := tools.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Config{
		Provider:    newFakeProvider(),
		Images:      []string{"base", "claude-code"},
		ToolSources: map[string]tools.Source{"base": mirror.Source()},
		ToolCache:   cache,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(t.Context()) })
	return r, mirror
}

// mixedCatalog is the image's offer: curl and the files of its chain,
// exactly as install-runner.sh writes tools.txt.
func mixedCatalog(t *testing.T) *tools.Catalog {
	t.Helper()
	cat, err := tools.Parse(strings.NewReader("curl 8.23.0-r0 curl-8.23.0-r0.apk libssl3-3.5.10-r0.apk zlib-1.4-r0.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

// TestMixedToolSetStagesEveryFileItNames: a job that fetches anything at
// all stages its own drive, so every file the task names must travel with
// the job - the catalog's own files included. A file named in the task
// but not staged is a file the guest cannot open.
func TestMixedToolSetStagesEveryFileItNames(t *testing.T) {
	r, _ := mixedRunner(t)
	_, files, _, fetched, err := r.resolveToolSet("base", mixedCatalog(t), []string{"curl@8.23.0-r0", "jq@1.8.2-r0"})
	if err != nil {
		t.Fatalf("resolving curl+jq: %v", err)
	}
	onDrive := map[string]bool{}
	for _, f := range fetched {
		onDrive[f] = true
	}
	for _, f := range files {
		if !onDrive[f] {
			t.Errorf("%s is named in the task but the staged drive does not carry it (staged: %v)", f, fetched)
		}
	}
}

// TestCatalogOnlyToolSetNeedsNoMirror: the same curl on its own stays on
// the image's catalog drive: no mirror request, nothing staged, so an
// offline runner keeps working (ADR-0026).
func TestCatalogOnlyToolSetNeedsNoMirror(t *testing.T) {
	r, mirror := mixedRunner(t)
	_, files, _, fetched, err := r.resolveToolSet("base", mixedCatalog(t), []string{"curl@8.23.0-r0"})
	if err != nil {
		t.Fatalf("resolving curl: %v", err)
	}
	if len(fetched) != 0 {
		t.Errorf("a catalog-only job fetched %v from the mirror", fetched)
	}
	if len(files) == 0 {
		t.Error("a catalog-only job named no files")
	}
	for path, n := range mirror.FileHits() {
		if n > 0 {
			t.Errorf("the mirror was asked for %s %d times for a catalog-only job", path, n)
		}
	}
}

// TestPinnedToolVersionTheMirrorDoesNotOfferIsRefused: a pinned pick the
// mirror no longer carries is refused with a plain message, never silently
// upgraded to whatever the mirror offers today (ADR-0026).
func TestPinnedToolVersionTheMirrorDoesNotOfferIsRefused(t *testing.T) {
	r, _ := mixedRunner(t)
	if _, _, _, _, err := r.resolveToolSet("base", nil, []string{"jq@1.7.0-r0"}); err == nil {
		t.Error("jq@1.7.0-r0 was resolved although the mirror offers only 1.8.2-r0")
	} else if !strings.Contains(err.Error(), "1.7.0-r0") {
		t.Errorf("the refusal does not name the pinned version: %v", err)
	}
	// The version the mirror does carry resolves exactly, and says so.
	_, _, resolved, _, err := r.resolveToolSet("base", nil, []string{"jq@1.8.2-r0"})
	if err != nil {
		t.Fatalf("resolving the version the mirror offers: %v", err)
	}
	if !slices.Contains(resolved, "jq@1.8.2-r0") {
		t.Errorf("resolved = %v, want jq@1.8.2-r0", resolved)
	}
}

// TestToolsErrorFromTheConsoleNamesTheFailure: init says in one console
// line why the tools could not be installed; the failed run's message
// carries that line instead of the useless "agent exited with status 1" -
// the agent never started.
func TestToolsErrorFromTheConsoleNamesTheFailure(t *testing.T) {
	var w resultWatcher
	_, _ = w.Write([]byte("HCC-TOOLS-ERROR apk failed: zlib-1.4-r0.apk (no such package): required by: world[/tmp/hcc-tools/libssl3-3.5.10-r0.apk]\n" +
		resultMarker + "1\n"))
	te := strings.TrimSpace(w.toolsError())
	if !strings.Contains(te, "zlib-1.4-r0.apk") {
		t.Fatalf("the watcher did not keep the tool error: %q", te)
	}
	if got := w.exitCode(); got != 1 {
		t.Errorf("exit code = %d, want 1", got)
	}
	msg := exitFailMessage(w.exitCode(), te, "", "")
	if !strings.HasPrefix(msg, "the tools could not be installed: ") {
		t.Errorf("the run says %q, want the tools to be named", msg)
	}
	if strings.Contains(msg, "agent exited") {
		t.Errorf("the run still blames the agent: %q", msg)
	}
	// Without a tool error the words stay as they were.
	if msg := exitFailMessage(1, "", "", ""); msg != "agent exited with status 1" {
		t.Errorf("plain failure = %q", msg)
	}
}
