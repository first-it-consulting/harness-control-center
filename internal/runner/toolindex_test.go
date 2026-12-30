// The mirror index cache (ADR-0026): the runner verifies the mirror's index
// once and keeps it, because resolving a tool and answering a search in the
// harness form both need the same package list.

package runner

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" // #nosec G505 -- apk signs its index with SHA-1 by Alpine's design (ADR-0026)
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// mirrorFixture is a mirror a test can point a runner at: an https server
// serving one signed index per repository, laid out the way Alpine's is
// (<root>/<repo>/<arch>/), and the key that signed them. IndexHit counts
// the index requests, which is the number the cache exists to keep down.
//
// Dead and Forged are how a test says a repository is down or its index
// does not verify, which is how the per-repository promises are tested:
// one repository failing must not decide what another one offers.
type mirrorFixture struct {
	URL      string
	Keys     string
	Client   *http.Client
	Repos    []string
	IndexHit atomic.Int64
	Dead     map[string]bool
	Forged   map[string]bool

	mu       sync.Mutex
	fileHits map[string]int
}

// FileHits counts the requests per path, which is how a test says a package
// came from the repository it should have come from.
func (f *mirrorFixture) FileHits() map[string]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.fileHits)
}

// Source is the runner config a fixture is pointed at: the mirror root,
// the repositories in order and the keys that signed them.
func (f *mirrorFixture) Source() tools.Source {
	return tools.Source{Mirror: f.URL, Repos: f.Repos, Keys: f.Keys, Client: f.Client}
}

// fixturePkg is one package the fake mirror serves.
type fixturePkg struct {
	Version string
	// Deps are the packages it depends on. A test sets them to say a
	// dependency lives in another repository than the package naming it,
	// which is how the real repositories behave: community's go needs
	// main's binutils (ADR-0027).
	Deps []string
}

// newMirrorFixture serves one repository, main, holding exactly pkgs.
func newMirrorFixture(t *testing.T, pkgs map[string]string) *mirrorFixture {
	t.Helper()
	one := map[string]fixturePkg{}
	for n, v := range pkgs {
		one[n] = fixturePkg{Version: v}
	}
	return newMirrorFixtureRepos(t, []string{"main"}, map[string]map[string]fixturePkg{"main": one})
}

// newMirrorFixtureRepos serves every repository in repos, each holding
// exactly its own packages, and points a runner at them in order: order is
// the order the runner tries the repositories in, so a test that cares
// about it says it here rather than leaving a map to sort "community"
// before "main".
func newMirrorFixtureRepos(t *testing.T, order []string, repos map[string]map[string]fixturePkg) *mirrorFixture {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keys := t.TempDir()
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keys, keyName), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}

	// A signature over bytes that are not the index: a tarball built with
	// it verifies against the pinned key and still does not hold, which is
	// what a tampered index looks like from here.
	wrong := signBytes(t, key, gzMember(t, buildTar(tarEntry("APKINDEX", []byte("not this index")))))

	type served struct {
		// sigMember and body are the tarball's two gzip members: the
		// signature, and the index the signature covers.
		sigMember []byte
		body      []byte
		files     map[string][]byte
	}
	byRepo := map[string]served{}
	for _, rn := range order {
		if _, ok := repos[rn]; !ok {
			t.Fatalf("fixture: repository %q is ordered but serves nothing", rn)
		}
	}
	f := &mirrorFixture{Keys: keys, Dead: map[string]bool{}, Forged: map[string]bool{}, fileHits: map[string]int{}}
	for _, rn := range order {
		pkgs := repos[rn]
		ordered := make([]string, 0, len(pkgs))
		for n := range pkgs {
			ordered = append(ordered, n)
		}
		slices.Sort(ordered) // the index is built once; keep its bytes the same every run
		var index strings.Builder
		files := map[string][]byte{}
		for _, n := range ordered {
			p := pkgs[n]
			apk, cValue := apkFixture(t, n, p.Version)
			files[n+"-"+p.Version+".apk"] = apk
			fmt.Fprintf(&index, "C:%s\nP:%s\nV:%s\n", cValue, n, p.Version)
			for _, d := range p.Deps {
				fmt.Fprintf(&index, "D:%s\n", d)
			}
			index.WriteString("\n")
		}
		body := gzMember(t, buildTar(tarEntry("APKINDEX", []byte(index.String()))))
		byRepo[rn] = served{
			sigMember: gzMember(t, buildTar(tarEntry(".SIGN.RSA."+keyName, signBytes(t, key, body)))),
			body:      body,
			files:     files,
		}
		f.Repos = append(f.Repos, rn)
	}

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.fileHits[r.URL.Path]++
		f.mu.Unlock()
		repo, rest, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		arch, file, ok2 := strings.Cut(rest, "/")
		if !ok || !ok2 || arch != tools.DefaultArch {
			http.NotFound(w, r)
			return
		}
		s, ok := byRepo[repo]
		if !ok || f.Dead[repo] {
			http.NotFound(w, r)
			return
		}
		if file == "APKINDEX.tar.gz" {
			f.IndexHit.Add(1)
			// A forged repository gets the signature over the wrong
			// bytes in front of its real index: the pinned key
			// matches it, and the signature still does not hold.
			tarball := append(append([]byte{}, s.sigMember...), s.body...)
			if f.Forged[repo] {
				tarball = append(append([]byte{}, wrong...), s.body...)
			}
			_, _ = w.Write(tarball)
			return
		}
		b, ok := s.files[file]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	f.URL = srv.URL
	f.Client = srv.Client()
	return f
}

// signBytes signs raw with the fixture's key, the way apk signs an index.
func signBytes(t *testing.T, key *rsa.PrivateKey, raw []byte) []byte {
	t.Helper()
	sum := sha1.Sum(raw) // #nosec G401 -- apk signs its index with SHA-1 by Alpine's design (ADR-0026)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

// countingFetch stands in for the mirror's index fetch. It counts the calls
// - the number the cache exists to keep down - and can be told to fail,
// which is how the cache's two promises are tested: it keeps a good fetch
// and never keeps a bad one.
type countingFetch struct {
	mu   sync.Mutex
	n    int
	fail error
}

func (f *countingFetch) fetch(context.Context) (*tools.Index, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	if f.fail != nil {
		return nil, f.fail
	}
	return &tools.Index{}, nil
}

func (f *countingFetch) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n
}

// TestToolIndexCacheKeepsAFetchForItsTTL: within the TTL the mirror is
// asked once; past it, the next caller fetches again.
func TestToolIndexCacheKeepsAFetchForItsTTL(t *testing.T) {
	var (
		mu  sync.Mutex
		now = time.Unix(0, 0)
	)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}
	f := &countingFetch{}
	c := newToolIndexes(time.Hour, clock)
	get := func() {
		t.Helper()
		if _, err := c.get(context.Background(), "base", f.fetch); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		get()
	}
	if got := f.calls(); got != 1 {
		t.Errorf("mirror fetched %d times inside the TTL, want 1", got)
	}
	advance(time.Hour - time.Millisecond) // the last millisecond of the TTL
	get()
	if got := f.calls(); got != 1 {
		t.Errorf("mirror fetched %d times just inside the TTL, want 1", got)
	}
	advance(2 * time.Millisecond)
	get()
	if got := f.calls(); got != 2 {
		t.Errorf("mirror fetched %d times past the TTL, want 2", got)
	}
}

// TestToolIndexCacheDoesNotKeepAFailedFetch: a mirror that was down for one
// call must not keep every caller told about it for six hours.
func TestToolIndexCacheDoesNotKeepAFailedFetch(t *testing.T) {
	f := &countingFetch{fail: fmt.Errorf("mirror is down")}
	c := newToolIndexes(time.Hour, time.Now)
	if _, err := c.get(context.Background(), "base", f.fetch); err == nil {
		t.Fatal("a failed fetch was reported as success")
	}
	if _, err := c.get(context.Background(), "base", f.fetch); err == nil {
		t.Fatal("the failure was reported as success the second time")
	}
	if got := f.calls(); got != 2 {
		t.Fatalf("mirror fetched %d times, want one attempt per call while it fails", got)
	}
	f.mu.Lock()
	f.fail = nil
	f.mu.Unlock()
	if ix, err := c.get(context.Background(), "base", f.fetch); err != nil {
		t.Fatalf("after the mirror came back: %v", err)
	} else if ix == nil {
		t.Fatal("no index")
	}
	if _, err := c.get(context.Background(), "base", f.fetch); err != nil {
		t.Fatal(err)
	}
	if got := f.calls(); got != 3 {
		t.Errorf("mirror fetched %d times once the index is held, want 3", got)
	}
}

// TestToolIndexCacheFetchesOnceForConcurrentCallers: a burst of jobs, or a
// search typed quickly, must cost one download and not one per caller.
//
// The first caller is held inside the fetch until the rest have signalled
// they are on their way, so they meet a fetch already under way. The
// counting cannot go wrong either way: a caller that arrives while the
// fetch is running joins it, and one that arrives after it lands finds the
// result already stored - the cache drops the in-flight marker and stores
// the result under one lock, so there is no moment where a caller sees
// neither.
func TestToolIndexCacheFetchesOnceForConcurrentCallers(t *testing.T) {
	const callers = 8
	var (
		arrived sync.WaitGroup
		once    sync.Once
	)
	arrived.Add(callers)
	f := &countingFetch{}
	fetch := func(ctx context.Context) (*tools.Index, error) {
		once.Do(func() {
			arrived.Wait()
			time.Sleep(20 * time.Millisecond) // let the others reach get()
		})
		return f.fetch(ctx)
	}
	c := newToolIndexes(time.Hour, time.Now)
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			arrived.Done()
			if _, err := c.get(context.Background(), "base", fetch); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got := f.calls(); got != 1 {
		t.Errorf("mirror fetched %d times for %d concurrent callers, want 1", got, callers)
	}
}

// TestAvailableTools: what the harness form's picker suggests. The image's
// own catalog comes first - those packages are baked in and are there
// whatever the network is doing - then the mirror's, with a name the two
// share listed once.
func TestAvailableTools(t *testing.T) {
	mirror := newMirrorFixture(t, map[string]string{
		"golang": "1.23-r0", "make": "4.4-r0", "ripgrep": "14.1-r0",
	})
	cat, err := tools.Parse(strings.NewReader("git 2.47-r0 git-2.47-r0.apk\nmake 4.4-r2 make-4.4-r2.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	cache, err := tools.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Config{
		Provider:    newFakeProvider(),
		Images:      []string{"base", "plain"},
		Tools:       map[string]*tools.Catalog{"base": cat},
		ToolSources: map[string]tools.Source{"base": mirror.Source()},
		ToolCache:   cache,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(t.Context()) })

	// An empty image means every image this runner has: "plain" carries
	// neither a catalog nor a mirror, so it adds nothing.
	if names, state := r.AvailableTools(t.Context(), "", "", 20); state != MirrorOK ||
		!slices.Equal(names, []string{"git", "make", "golang", "ripgrep"}) {
		t.Errorf("AvailableTools = %v %q, want the catalog then the mirror, mirror ok", names, state)
	}
	// The prefix narrows both halves.
	if names, _ := r.AvailableTools(t.Context(), "", "g", 20); !slices.Equal(names, []string{"git", "golang"}) {
		t.Errorf("prefix \"g\" = %v, want git and golang", names)
	}
	if names, _ := r.AvailableTools(t.Context(), "", "zz", 20); len(names) != 0 {
		t.Errorf("prefix \"zz\" = %v, want none", names)
	}
	// The limit bounds the whole answer, catalog included.
	if names, _ := r.AvailableTools(t.Context(), "", "", 2); !slices.Equal(names, []string{"git", "make"}) {
		t.Errorf("limit 2 = %v, want the two catalog names", names)
	}
	// One image only.
	if names, state := r.AvailableTools(t.Context(), "plain", "", 20); state != MirrorNone || len(names) != 0 {
		t.Errorf("image plain = %v %q, want nothing and no mirror", names, state)
	}
	// The mirror was asked once for all of the above: the cache is on this
	// path too, so typing in the harness form does not download an index
	// per keystroke.
	if got := mirror.IndexHit.Load(); got != 1 {
		t.Errorf("the mirror's index was fetched %d times, want 1", got)
	}
}

// TestAvailableToolsWhenTheMirrorIsDown: a mirror that does not answer is
// not a failure. The runner still offers its own catalog, and says which of
// the two the list came from instead of returning an error.
func TestAvailableToolsWhenTheMirrorIsDown(t *testing.T) {
	cat, err := tools.Parse(strings.NewReader("git 2.47-r0 git-2.47-r0.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	// A mirror address whose keys are not there: the fetch fails, which is
	// the same outcome as a mirror that never answers. The states themselves
	// are exercised against a real signed index in TestAvailableTools.
	r, err := New(Config{
		Provider:    newFakeProvider(),
		Images:      []string{"base", "claude-code"},
		Tools:       map[string]*tools.Catalog{"base": cat},
		ToolSources: map[string]tools.Source{"base": {Mirror: "https://mirror.invalid/alpine", Repos: []string{"main"}, Keys: t.TempDir()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(t.Context()) })
	names, state := r.AvailableTools(t.Context(), "", "", 20)
	if state != MirrorUnreachable {
		t.Errorf("mirror state = %q, want %q", state, MirrorUnreachable)
	}
	if !slices.Equal(names, []string{"git"}) {
		t.Errorf("names = %v, want the catalog's own", names)
	}
}

// TestOnDemandToolUsesTheCachedIndex: the cache is on the path that
// resolves a job, not only on the search's. Two jobs asking for the same
// on-demand tool read the mirror's index once.
func TestOnDemandToolUsesTheCachedIndex(t *testing.T) {
	mirror := newMirrorFixture(t, map[string]string{"testtool": "1.0-r0"})
	cache, err := tools.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := newFakeProvider()
	r, err := New(Config{
		Provider:    p,
		Target:      "local",
		Images:      []string{"base", "claude-code"},
		ToolSources: map[string]tools.Source{"claude-code": mirror.Source()},
		ToolCache:   cache,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(t.Context()) })

	for range 2 {
		h, err := spec.Parse([]byte(`
apiVersion: hcc/v1alpha1
kind: Harness
metadata: {name: hello}
spec:
  runtime: claude-code
  target: local
  prompt: hi
  sandbox: {image: claude-code, cpus: 2, memoryMiB: 512, timeout: 10m}
  permissions: {tools: {install: [testtool]}}
`))
		if err != nil {
			t.Fatal(err)
		}
		id, err := r.Submit(h)
		if err != nil {
			t.Fatal(err)
		}
		waitState(t, r, id, StateSucceeded)
	}
	if got := mirror.IndexHit.Load(); got != 1 {
		t.Errorf("the mirror's index was fetched %d times for two jobs, want 1", got)
	}
}

// newCommunityRunner is a runner fetching from main and community, where
// community carries what main does not: go and npm, as the real v3.24
// repositories do (ADR-0027).
func newCommunityRunner(t *testing.T, dead, forged map[string]bool) (*Runner, *mirrorFixture) {
	t.Helper()
	// main first, then community: a name both carry resolves to main's,
	// so adding community cannot change what a pick that already worked
	// installs (ADR-0027).
	mirror := newMirrorFixtureRepos(t, []string{"main", "community"}, map[string]map[string]fixturePkg{
		"main": {
			"git":      {Version: "2.54-r0"},
			"make":     {Version: "4.4-r0"},
			"binutils": {Version: "2.45-r1"},
			"nodejs":   {Version: "24.22-r0"},
		},
		// go and npm are community's in the real v3.24 repositories, and
		// each needs something from main: a dependency may live in
		// another repository than the package that names it.
		"community": {
			"go":  {Version: "1.26-r0", Deps: []string{"binutils"}},
			"npm": {Version: "11.12-r0", Deps: []string{"nodejs"}},
		},
	})
	mirror.Dead, mirror.Forged = dead, forged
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

// TestAvailableToolsCoversCommunity: a name that lives only in community
// is on offer, beside the ones main carries, and listed once when both
// repositories have it.
func TestAvailableToolsCoversCommunity(t *testing.T) {
	r, mirror := newCommunityRunner(t, nil, nil)
	names, state := r.AvailableTools(t.Context(), "", "", 20)
	if state != MirrorOK {
		t.Errorf("mirror state = %q, want %q", state, MirrorOK)
	}
	want := []string{"binutils", "git", "go", "make", "nodejs", "npm"}
	if !slices.Equal(names, want) {
		t.Errorf("AvailableTools = %v, want %v", names, want)
	}
	// Each repository was asked once, and only once: the index cache
	// holds one entry per repository, not one per search.
	if got := mirror.IndexHit.Load(); got != 2 {
		t.Errorf("the mirror's indexes were fetched %d times, want 2", got)
	}
	if names, _ := r.AvailableTools(t.Context(), "", "n", 20); !slices.Equal(names, []string{"nodejs", "npm"}) {
		t.Errorf("prefix \"n\" = %v, want nodejs from main and npm from community", names)
	}
}

// TestCommunityDownWhileMainIsOk: one repository not answering does not
// take the others with it. The names main carries are still on offer, the
// state says the listing is not the whole answer, and a pick from the
// missing repository is refused when the job starts rather than guessed at.
func TestCommunityDownWhileMainIsOk(t *testing.T) {
	r, _ := newCommunityRunner(t, map[string]bool{"community": true}, nil)
	// Before anything asks the mirror the card says so, rather than calling
	// a repository that was never contacted unreachable.
	if got := status(t, r); got.Mirror != MirrorUntried {
		t.Errorf("the card before anything ran says %q, want %q", got.Mirror, MirrorUntried)
	}
	names, state := r.AvailableTools(t.Context(), "", "", 20)
	if state != MirrorPartial {
		t.Errorf("mirror state = %q, want %q: main answered and community did not", state, MirrorPartial)
	}
	if !slices.Equal(names, []string{"binutils", "git", "make", "nodejs"}) {
		t.Errorf("names = %v, want main's own and nothing from community", names)
	}
	// The card says the same thing without fetching: the runner page asks
	// every few seconds and must not put a download on a mirror that is
	// not answering.
	if got := status(t, r); got.Mirror != MirrorPartial {
		t.Errorf("the card after the search says %q, want %q", got.Mirror, MirrorPartial)
	}
}

// TestCommunityIndexTampered: a community index whose signature does not
// hold is refused on its own. Main's index still verifies and its names are
// still on offer, and a pick that only community carries is refused rather
// than resolved from an index nobody signed.
func TestCommunityIndexTampered(t *testing.T) {
	r, _ := newCommunityRunner(t, nil, map[string]bool{"community": true})
	names, state := r.AvailableTools(t.Context(), "", "", 20)
	if state != MirrorPartial {
		t.Errorf("mirror state = %q, want %q", state, MirrorPartial)
	}
	if !slices.Equal(names, []string{"binutils", "git", "make", "nodejs"}) {
		t.Errorf("names = %v, want main's own and nothing from a tampered community", names)
	}
	if err := r.resolveToolSetForTest([]string{"go"}); err == nil {
		t.Error("a tool only the tampered repository carries was resolved")
	}
}

// resolveToolSetForTest resolves grants the way a job does, for the tests
// that only care about the refusal.
func (r *Runner) resolveToolSetForTest(grants []string) error {
	_, _, _, _, err := r.resolveToolSet("base", nil, grants)
	return err
}

// TestCrossRepoDependencyIsFetched: a package in one repository may need
// one from another - go is community's and binutils, which it needs, is
// main's (ADR-0027). Both are fetched, each from the directory its own
// signed index named, because a package carries the repository it came from.
func TestCrossRepoDependencyIsFetched(t *testing.T) {
	r, mirror := newCommunityRunner(t, nil, nil)
	if err := r.resolveToolSetForTest([]string{"go"}); err != nil {
		t.Fatalf("resolving go: %v", err)
	}
	hits := mirror.FileHits()
	arch := "/" + tools.DefaultArch + "/"
	for _, want := range []string{"/community" + arch + "go-1.26-r0.apk", "/main" + arch + "binutils-2.45-r1.apk"} {
		if hits[want] != 1 {
			t.Errorf("%s was fetched %d times, want 1 (hits: %v)", want, hits[want], hits)
		}
	}
	// The pick itself resolved to community's version, not to a name main
	// happens to share.
	if got, ok := mirror.FileHits()["/main"+arch+"go-1.26-r0.apk"]; ok && got != 0 {
		t.Error("go was fetched from main, which does not carry it")
	}
}

// TestMainWinsWhenBothRepositoriesCarryAName: the order is the whole policy
// for a name two repositories both carry, so adding community cannot
// silently change what a pick that already worked installs.
func TestMainWinsWhenBothRepositoriesCarryAName(t *testing.T) {
	mirror := newMirrorFixtureRepos(t, []string{"main", "community"}, map[string]map[string]fixturePkg{
		"main":      {"shared": {Version: "9.0-r0"}},
		"community": {"shared": {Version: "1.0-r0"}},
	})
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
	if err := r.resolveToolSetForTest([]string{"shared"}); err != nil {
		t.Fatalf("resolving shared: %v", err)
	}
	if hits := mirror.FileHits(); hits["/main/"+tools.DefaultArch+"/shared-9.0-r0.apk"] != 1 {
		t.Errorf("main's shared was fetched %d times, want 1 (hits: %v)", hits["/main/"+tools.DefaultArch+"/shared-9.0-r0.apk"], hits)
	}
}

// TestMirrorThisRunnerWillNotFetchFrom: a mirror that is not https, or a
// repository name that is not a plain directory name, is a configuration
// this runner refuses - and says "not answering" rather than "answering",
// because it asked nothing and will ask nothing.
func TestMirrorThisRunnerWillNotFetchFrom(t *testing.T) {
	for name, src := range map[string]tools.Source{
		"not https":       {Mirror: "http://mirror.invalid/alpine", Repos: []string{"main"}, Keys: t.TempDir()},
		"repository path": {Mirror: "https://mirror.invalid/alpine", Repos: []string{"../etc"}, Keys: t.TempDir()},
	} {
		t.Run(name, func(t *testing.T) {
			cache, err := tools.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			r, err := New(Config{Provider: newFakeProvider(), Images: []string{"base", "claude-code"},
				ToolSources: map[string]tools.Source{"base": src}, ToolCache: cache})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = r.Shutdown(t.Context()) })
			if _, state := r.AvailableTools(t.Context(), "", "", 20); state != MirrorUnreachable {
				t.Errorf("state = %q, want %q", state, MirrorUnreachable)
			}
			if err := r.resolveToolSetForTest([]string{"git"}); err == nil {
				t.Error("a pick was resolved from a mirror this runner refuses")
			}
		})
	}
}
