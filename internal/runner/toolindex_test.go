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
// serving a signed index of the given packages and the key that signed it.
// IndexHits counts the index requests, which is the number the cache exists
// to keep down.
type mirrorFixture struct {
	URL      string
	Keys     string
	Client   *http.Client
	IndexHit atomic.Int64
}

// newMirrorFixture serves an index holding exactly pkgs (name -> version).
func newMirrorFixture(t *testing.T, pkgs map[string]string) *mirrorFixture {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(pkgs))
	for n := range pkgs {
		names = append(names, n)
	}
	slices.Sort(names) // the index is built once; keep its bytes the same every run
	var index strings.Builder
	files := map[string][]byte{}
	for _, n := range names {
		v := pkgs[n]
		apk, cValue := apkFixture(t, n, v)
		files[n+"-"+v+".apk"] = apk
		fmt.Fprintf(&index, "C:%s\nP:%s\nV:%s\n\n", cValue, n, v)
	}
	rest := gzMember(t, buildTar(tarEntry("APKINDEX", []byte(index.String()))))
	sum := sha1.Sum(rest) // #nosec G401 -- apk signs its index with SHA-1 by Alpine's design (ADR-0026)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	tarball := append(gzMember(t, buildTar(tarEntry(".SIGN.RSA."+keyName, sig))), rest...)

	keys := t.TempDir()
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keys, keyName), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}

	f := &mirrorFixture{Keys: keys}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/APKINDEX.tar.gz" {
			f.IndexHit.Add(1)
			_, _ = w.Write(tarball)
			return
		}
		body, ok := files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	f.URL = srv.URL
	f.Client = srv.Client()
	return f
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
		ToolSources: map[string]tools.Source{"base": {Mirror: mirror.URL, Keys: mirror.Keys, Client: mirror.Client}},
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
		Images:      []string{"base"},
		Tools:       map[string]*tools.Catalog{"base": cat},
		ToolSources: map[string]tools.Source{"base": {Mirror: "https://mirror.invalid/alpine", Keys: t.TempDir()}},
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
		Images:      []string{"base"},
		ToolSources: map[string]tools.Source{"base": {Mirror: mirror.URL, Keys: mirror.Keys, Client: mirror.Client}},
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
  sandbox: {image: base, cpus: 2, memoryMiB: 512, timeout: 10m}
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
