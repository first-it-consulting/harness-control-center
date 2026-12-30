// The tool cache report (ADR-0026): what the runner page shows. The promise
// these tests hold is that reporting is free - no fetch, no write - because
// the page asks every few seconds.

package runner

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// newCacheRunner is a runner with one image, a catalog, a mirror and a
// cache, for the report tests below.
func newCacheRunner(t *testing.T, mirror *mirrorFixture, cache *tools.Cache) *Runner {
	t.Helper()
	cat, err := tools.Parse(strings.NewReader("git 2.47-r0 git-2.47-r0.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Provider: newFakeProvider(),
		Images:   []string{"base", "claude-code"},
		Tools:    map[string]*tools.Catalog{"base": cat},
	}
	if mirror != nil {
		cfg.ToolSources = map[string]tools.Source{"base": mirror.Source()}
	}
	if cache != nil {
		cfg.ToolCache = cache
	}
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(t.Context()) })
	return r
}

// status reports the tool cache, failing when the runner has none.
func status(t *testing.T, r *Runner) ToolCache {
	t.Helper()
	st := r.Status()
	if st.ToolCache == nil {
		t.Fatal("the runner reported no tool cache")
	}
	return *st.ToolCache
}

// TestToolCacheStatusOfAnEmptyCache: a runner that has fetched nothing says
// so, and - the part that matters - asking it does not fetch. The page asks
// every few seconds; a report that downloaded the index would put a
// multi-megabyte request on the mirror every few seconds.
func TestToolCacheStatusOfAnEmptyCache(t *testing.T) {
	mirror := newMirrorFixture(t, map[string]string{"ripgrep": "14.1-r0"})
	cache, err := tools.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := newCacheRunner(t, mirror, cache)

	got := status(t, r)
	if got.Packages != 0 || got.Bytes != 0 {
		t.Errorf("an empty cache reports %d packages and %d bytes, want none", got.Packages, got.Bytes)
	}
	if len(got.Held) != 0 {
		t.Errorf("an empty cache lists %v, want nothing", got.Held)
	}
	if got.Cap != tools.DefaultTotalCache {
		t.Errorf("cap = %d, want the default %d", got.Cap, tools.DefaultTotalCache)
	}
	if got.Mirror != MirrorUntried {
		t.Errorf("mirror = %q, want %q: a mirror nobody has asked is not unreachable", got.Mirror, MirrorUntried)
	}
	if !got.IndexAt.IsZero() {
		t.Errorf("index read at %v, want no time", got.IndexAt)
	}
	if hits := mirror.IndexHit.Load(); hits != 0 {
		t.Errorf("reporting fetched the mirror's index %d times, want 0", hits)
	}
}

// TestToolCacheStatusReportsWhatIsHeld: the numbers the card shows, and the
// sorted name@version list it lists them under.
func TestToolCacheStatusReportsWhatIsHeld(t *testing.T) {
	cache, err := tools.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var wantBytes int64
	// Added out of order on purpose: the list is sorted, the manifest is
	// not.
	for _, p := range []struct{ name, version string }{
		{name: "ripgrep", version: "14.1-r0"},
		{name: "git", version: "2.47-r0"},
		{name: "make", version: "4.4-r2"},
	} {
		apk, cValue := apkFixture(t, p.name, p.version)
		if err := cache.Add(tools.IndexPkg{Name: p.name, Version: p.version, Checksum: cValue}, apk); err != nil {
			t.Fatal(err)
		}
		wantBytes += int64(len(apk))
	}
	r := newCacheRunner(t, nil, cache)

	got := status(t, r)
	if got.Packages != 3 {
		t.Errorf("packages = %d, want 3", got.Packages)
	}
	if got.Bytes != wantBytes {
		t.Errorf("bytes = %d, want %d", got.Bytes, wantBytes)
	}
	if want := []string{"git@2.47-r0", "make@4.4-r2", "ripgrep@14.1-r0"}; !slices.Equal(got.Held, want) {
		t.Errorf("held = %v, want %v", got.Held, want)
	}
	// No image configures a mirror here, so the state says none rather than
	// pretending to know anything about a mirror.
	if got.Mirror != MirrorNone {
		t.Errorf("mirror = %q, want %q", got.Mirror, MirrorNone)
	}
}

// TestToolCacheStatusAfterTheMirrorAnswered: once the runner has read the
// index, the card can say the mirror is answering and when the list was
// read.
func TestToolCacheStatusAfterTheMirrorAnswered(t *testing.T) {
	mirror := newMirrorFixture(t, map[string]string{"ripgrep": "14.1-r0"})
	cache, err := tools.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := newCacheRunner(t, mirror, cache)
	if _, state := r.AvailableTools(t.Context(), "", "", 5); state != MirrorOK {
		t.Fatalf("mirror state after a good fetch = %q, want %q", state, MirrorOK)
	}
	got := status(t, r)
	if got.Mirror != MirrorOK {
		t.Errorf("mirror = %q, want %q", got.Mirror, MirrorOK)
	}
	if got.IndexAt.IsZero() {
		t.Error("the report says the mirror answered but gives no time for the index")
	}
	// Asking again changes nothing: the report reads what is held.
	before := mirror.IndexHit.Load()
	_ = status(t, r)
	if after := mirror.IndexHit.Load(); after != before {
		t.Errorf("reporting fetched the mirror's index again (%d -> %d)", before, after)
	}
}

// TestToolCacheStatusWhenTheMirrorIsDown: a mirror that was tried and did
// not answer is said to be unreachable, and the report does not try again.
func TestToolCacheStatusWhenTheMirrorIsDown(t *testing.T) {
	cat, err := tools.Parse(strings.NewReader("git 2.47-r0 git-2.47-r0.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	cache, err := tools.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Config{
		Provider:    newFakeProvider(),
		Images:      []string{"base", "claude-code"},
		Tools:       map[string]*tools.Catalog{"base": cat},
		ToolSources: map[string]tools.Source{"base": {Mirror: "https://mirror.invalid/alpine", Repos: []string{"main"}, Keys: t.TempDir()}},
		ToolCache:   cache,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(t.Context()) })
	if _, state := r.AvailableTools(t.Context(), "", "", 5); state != MirrorUnreachable {
		t.Fatalf("mirror state after a failed fetch = %q, want %q", state, MirrorUnreachable)
	}
	got := status(t, r)
	if got.Mirror != MirrorUnreachable {
		t.Errorf("mirror = %q, want %q", got.Mirror, MirrorUnreachable)
	}
	if !got.IndexAt.IsZero() {
		t.Errorf("index read at %v, want no time: no index was read", got.IndexAt)
	}
}

// TestToolCacheStatusBoundsTheList: a runner holding thousands of packages
// still answers in a bounded response. The count stays the true one, so the
// page can say how many it is not showing.
func TestToolCacheStatusBoundsTheList(t *testing.T) {
	cache, err := tools.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxHeldListed + 5 {
		name := fmt.Sprintf("pkg%03d", i)
		apk, cValue := apkFixture(t, name, "1.0-r0")
		if err := cache.Add(tools.IndexPkg{Name: name, Version: "1.0-r0", Checksum: cValue}, apk); err != nil {
			t.Fatal(err)
		}
	}
	r := newCacheRunner(t, nil, cache)

	got := status(t, r)
	if got.Packages != maxHeldListed+5 {
		t.Errorf("packages = %d, want %d", got.Packages, maxHeldListed+5)
	}
	if len(got.Held) != maxHeldListed {
		t.Errorf("the list carries %d names, want at most %d", len(got.Held), maxHeldListed)
	}
}

// TestStatusHasNoToolCacheWithoutOne: a runner with no cache directory
// reports no cache at all, rather than an empty one that reads as "nothing
// fetched" when the truth is "this runner keeps none".
func TestStatusHasNoToolCacheWithoutOne(t *testing.T) {
	r := newCacheRunner(t, nil, nil)
	if st := r.Status(); st.ToolCache != nil {
		t.Errorf("a runner with no cache reports %v, want none", st.ToolCache)
	}
}

// TestToolCacheStatusReportsTheMirrorRelease: the page writes the release
// the mirror serves in front of the mirror's state ("Alpine 3.24 · ok"). The
// release is read from the mirror's own URL, and a URL that names no release
// leaves it empty rather than guessing one.
func TestToolCacheStatusReportsTheMirrorRelease(t *testing.T) {
	for _, c := range []struct{ url, want string }{
		{"https://dl-cdn.alpinelinux.org/alpine/v3.24", "3.24"},
		{"https://dl-cdn.alpinelinux.org/alpine/v3.24/main", "3.24"},
		{"https://mirror.example.org/alpine", ""},
		{"https://mirror.example.org/v3.24x", ""},
	} {
		if got := mirrorRelease(c.url); got != c.want {
			t.Errorf("mirrorRelease(%q) = %q, want %q", c.url, got, c.want)
		}
	}

	mirror := newMirrorFixture(t, map[string]string{"ripgrep": "14.1-r0"})
	cache, err := tools.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mirror.URL = "https://dl-cdn.alpinelinux.org/alpine/v3.24"
	if got := status(t, newCacheRunner(t, mirror, cache)).Release; got != "3.24" {
		t.Errorf("release = %q, want 3.24", got)
	}
	mirror.URL = "https://mirror.example.org/alpine"
	if got := status(t, newCacheRunner(t, mirror, cache)).Release; got != "" {
		t.Errorf("release = %q, want none from a URL that names no release", got)
	}
}
