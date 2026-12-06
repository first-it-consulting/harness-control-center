package tools

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/sha1" // #nosec G505 -- the fixtures carry the C: checksum the way Alpine does (ADR-0026)
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// apkFixture builds a package file the way a mirror carries one: a
// signature member, a control member and a data member, each its own gzip
// member. It returns the file and the C: value the index would carry.
func apkFixture(t *testing.T, name, version string) (data []byte, cValue string) {
	t.Helper()
	control := buildTar(tarEntry(".PKGINFO", []byte("pkgbase: "+name+"\npkgver: "+version+"\n")))
	sign := buildTar(tarEntry(".SIGN.RSA."+testKeyName, []byte("not checked here")))
	m0 := gzipMember(t, sign)
	m1 := gzipMember(t, control)
	m2 := gzipMember(t, buildTar(tarEntry("usr/bin/"+name, []byte("#!\n"))))
	sum := sha1.Sum(m1) // #nosec G401 -- the fixtures carry the C: checksum the way Alpine does (ADR-0026)
	cValue = "Q1" + base64.StdEncoding.EncodeToString(sum[:])
	return append(append(append([]byte{}, m0...), m1...), m2...), cValue
}

// indexText builds an APKINDEX the way the mirror's carries it: the C:
// line before the P: line of each record.
func indexText(pkgs ...IndexPkg) string {
	var b strings.Builder
	for _, p := range pkgs {
		b.WriteString("C:" + p.Checksum + "\nP:" + p.Name + "\nV:" + p.Version + "\n")
		if len(p.Deps) > 0 {
			b.WriteString("D:" + strings.Join(p.Deps, " ") + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}

func mustIndex(t *testing.T, text string) *Index {
	t.Helper()
	ix, err := parseIndex(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return ix
}

// fetchFrom is the single-repository fetch: a mirror and one verified
// index, which is what a runner with only main configured has. The
// production path is Indexes.Fetch, which may hold several.
func fetchFrom(t *testing.T, mirror Mirror, ix *Index, cache *Cache, name, version string, opts FetchOpts) ([]string, error) {
	t.Helper()
	s, err := NewIndexes(RepoIndex{Name: "main", Index: ix, Mirror: mirror})
	if err != nil {
		t.Fatal(err)
	}
	// Nothing is held to begin with: these tests fetch from an empty image.
	return s.Fetch(context.Background(), cache, name, version, nil, opts)
}

func TestParseIndexAndClosure(t *testing.T) {
	_, cA := apkFixture(t, "alpha", "1.0-r0")
	_, cB := apkFixture(t, "beta", "2.0-r0")
	ix := mustIndex(t, indexText(
		IndexPkg{Name: "alpha", Version: "1.0-r0", Checksum: cA, Deps: []string{"so:libc.musl-x86_64.so.1=1", "beta>=2.0"}},
		IndexPkg{Name: "beta", Version: "2.0-r0", Checksum: cB},
	))
	// An unpinned pick takes the index's version; a pinned one must match.
	if p, ok := ix.Lookup("alpha", ""); !ok || p.Version != "1.0-r0" {
		t.Errorf("unpinned lookup: %+v %v", p, ok)
	}
	if _, ok := ix.Lookup("alpha", "9.9-r0"); ok {
		t.Error("a pinned version the index lacks was found")
	}
	// The closure takes the dependency, drops the pseudo-dependency, and
	// subtracts what the image already has.
	got, err := ix.Closure("alpha", "1.0-r0", map[string]bool{"beta": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "alpha" {
		t.Errorf("closure with beta held: %+v", got)
	}
	got, err = ix.Closure("alpha", "1.0-r0", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Errorf("closure: %+v", got)
	}
	// A dependency the index does not carry is an error.
	ix2 := mustIndex(t, indexText(IndexPkg{Name: "alpha", Version: "1.0-r0", Checksum: cA, Deps: []string{"nosuch"}}))
	if _, err := ix2.Closure("alpha", "1.0-r0", nil); err == nil {
		t.Error("a missing dependency was accepted")
	}
}

// TestIndexNames covers the picker's suggestions: a prefix decides what
// matches, the order is sorted so the same typing gives the same list, and
// the limit is the bound that keeps one answer from being the whole index.
func TestIndexNames(t *testing.T) {
	ix := mustIndex(t, indexText(
		IndexPkg{Name: "git", Version: "2.47-r0", Checksum: "Q1a"},
		IndexPkg{Name: "github-cli", Version: "2.63-r0", Checksum: "Q1b"},
		IndexPkg{Name: "make", Version: "4.4-r2", Checksum: "Q1c"},
	))
	if got := ix.Names("", 10); !slices.Equal(got, []string{"git", "github-cli", "make"}) {
		t.Errorf("Names(\"\") = %v, want all three, sorted", got)
	}
	if got := ix.Names("git", 10); !slices.Equal(got, []string{"git", "github-cli"}) {
		t.Errorf("Names(\"git\") = %v", got)
	}
	if got := ix.Names("nosuch", 10); len(got) != 0 {
		t.Errorf("Names(\"nosuch\") = %v, want none", got)
	}
	if got := ix.Names("", 2); !slices.Equal(got, []string{"git", "github-cli"}) {
		t.Errorf("Names with a limit of 2 = %v, want the first two", got)
	}
	// A caller that does not bound the ask gets nothing, not the whole index:
	// an empty prefix with no limit is every package the mirror carries.
	if got := ix.Names("", 0); got != nil {
		t.Errorf("Names with no limit = %v, want none", got)
	}
	if got := ix.Names("", -1); got != nil {
		t.Errorf("Names with a negative limit = %v, want none", got)
	}
}

func TestFetchBindsAndCaches(t *testing.T) {
	dataA, cA := apkFixture(t, "alpha", "1.0-r0")
	dataB, cB := apkFixture(t, "beta", "2.0-r0")
	files := map[string][]byte{"alpha-1.0-r0.apk": dataA, "beta-2.0-r0.apk": dataB}
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits[r.URL.Path]++
		body, ok := files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	mirror := Mirror{Base: srv.URL, HTTP: srv.Client()}
	ix := mustIndex(t, indexText(
		IndexPkg{Name: "alpha", Version: "1.0-r0", Checksum: cA, Deps: []string{"beta"}},
		IndexPkg{Name: "beta", Version: "2.0-r0", Checksum: cB},
	))
	cache, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	got, err := fetchFrom(t, mirror, ix, cache, "alpha", "1.0-r0", FetchOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || hits["/alpha-1.0-r0.apk"] != 1 || hits["/beta-2.0-r0.apk"] != 1 {
		t.Errorf("fetch: %v hits=%v", got, hits)
	}
	// The second fetch is a cache hit: the mirror is not asked again.
	got2, err := fetchFrom(t, mirror, ix, cache, "alpha", "1.0-r0", FetchOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got2) != 2 || hits["/alpha-1.0-r0.apk"] != 1 {
		t.Errorf("the cache was not used: %v hits=%v", got2, hits)
	}
	// A tampered file: the checksum refuses it, and nothing is cached.
	bad := append([]byte{}, dataB...)
	bad[len(bad)-1] ^= 0xff
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bad)
	}))
	defer srv2.Close()
	cache2, _ := Open(t.TempDir())
	mirror2 := Mirror{Base: srv2.URL, HTTP: srv2.Client()}
	ixBad := mustIndex(t, indexText(IndexPkg{Name: "beta", Version: "2.0-r0", Checksum: cB}))
	if _, err := fetchFrom(t, mirror2, ixBad, cache2, "beta", "2.0-r0", FetchOpts{}); err == nil {
		t.Error("a tampered package was fetched")
	}
	if n, _, _ := cache2.Stats(); n != 0 {
		t.Error("a tampered package was cached")
	}
	// The caps: a file over PerFile, a job over PerJob, a cache over
	// TotalCache, each refused.
	if _, err := fetchFrom(t, mirror, ix, cache2, "alpha", "1.0-r0", FetchOpts{PerFile: 10}); err == nil {
		t.Error("a file over the per-file cap was accepted")
	}
	if _, err := fetchFrom(t, mirror, ix, cache2, "alpha", "1.0-r0", FetchOpts{PerJob: 10}); err == nil {
		t.Error("a job over the per-job cap was accepted")
	}
	if _, err := fetchFrom(t, mirror, ix, cache2, "alpha", "1.0-r0", FetchOpts{TotalCache: 10}); err == nil {
		t.Error("a cache over the total cap was accepted")
	}
}

func TestMirrorRefusesWhatItMust(t *testing.T) {
	if _, err := NewMirror("http://mirror.example/alpine"); err == nil {
		t.Error("an http mirror was accepted")
	}
	if _, err := NewMirror("https://user@mirror.example/alpine"); err == nil {
		t.Error("a mirror with userinfo was accepted")
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("elsewhere"))
	}))
	defer other.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound) // #nosec G710 -- the test server is the redirecting host
	}))
	defer first.Close()
	mirror := Mirror{Base: first.URL, HTTP: first.Client()}
	ix := mustIndex(t, indexText(IndexPkg{Name: "alpha", Version: "1.0-r0", Checksum: "Q1x"}))
	cache, _ := Open(t.TempDir())
	if _, err := fetchFrom(t, mirror, ix, cache, "alpha", "1.0-r0", FetchOpts{}); err == nil {
		t.Error("a redirect to another host was followed")
	}
}

func TestIndexFromTarball(t *testing.T) {
	_, cA := apkFixture(t, "alpha", "1.0-r0")
	text := indexText(IndexPkg{Name: "alpha", Version: "1.0-r0", Checksum: cA})
	key := testKey(t)
	signed := gzipMember(t, buildTar(tarEntry("APKINDEX", []byte(text))))
	sig := signSHA1(t, key, signed)
	tarball := append(gzipMember(t, buildTar(tarEntry(".SIGN.RSA."+testKeyName, sig))), signed...)
	ix, err := IndexFromTarball(tarball, map[string]*rsa.PublicKey{testKeyName: &key.PublicKey})
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := ix.Lookup("alpha", "1.0-r0"); !ok || p.Checksum != cA {
		t.Errorf("index from tarball: %+v %v", p, ok)
	}
	if _, err := IndexFromTarball(gzipMember(t, buildTar(tarEntry("other", []byte("x")))), map[string]*rsa.PublicKey{testKeyName: &key.PublicKey}); err == nil {
		t.Error("a tarball without APKINDEX was accepted")
	}
	if _, err := IndexFromTarball(tarball, map[string]*rsa.PublicKey{}); err == nil {
		t.Error("an unsigned tarball was parsed")
	}
}

func TestRedirectGuard(t *testing.T) {
	g := redirectGuard("mirror.example", "")
	mk := func(raw string) *http.Request {
		r, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if err := g(mk("https://mirror.example/x"), nil); err != nil {
		t.Errorf("the same host was refused: %v", err)
	}
	if err := g(mk("http://mirror.example/x"), nil); err == nil {
		t.Error("an http redirect was accepted")
	}
	if err := g(mk("https://other.example/x"), nil); err == nil {
		t.Error("another host was accepted")
	}
	if err := g(mk("https://user@mirror.example/x"), nil); err == nil {
		t.Error("a redirect with userinfo was accepted")
	}
	gp := redirectGuard("mirror.example", "8443")
	if err := gp(mk("https://mirror.example:8443/x"), nil); err != nil {
		t.Errorf("the same host and port was refused: %v", err)
	}
	if err := gp(mk("https://mirror.example/x"), nil); err == nil {
		t.Error("a port-less redirect was accepted")
	}
}

func TestIndexRejectsBadNames(t *testing.T) {
	if _, err := parseIndex(strings.NewReader("C:Q1x\nP:../evil\nV:1.0-r0\n\n")); err == nil {
		t.Error("an index with a path-shaped name was accepted")
	}
}

// TestFetchRefetchesTamperedCache pins the tampered-cache case: an entry
// whose binding does not hold is refetched from the mirror, not used.
func TestFetchRefetchesTamperedCache(t *testing.T) {
	dataA, cA := apkFixture(t, "alpha", "1.0-r0")
	bad := append([]byte{}, dataA...)
	bad[len(bad)-1] ^= 0xff
	ix := mustIndex(t, indexText(IndexPkg{Name: "alpha", Version: "1.0-r0", Checksum: cA, Size: int64(len(dataA))}))
	cache, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := cache.Add(ix.pkgs["alpha"], bad); err != nil {
		t.Fatal(err)
	}
	hits := 0
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write(dataA)
	}))
	defer srv2.Close()
	mirror2 := Mirror{Base: srv2.URL, HTTP: srv2.Client()}
	got, err := fetchFrom(t, mirror2, ix, cache, "alpha", "1.0-r0", FetchOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if hits != 1 || len(got) != 1 {
		t.Errorf("tampered cache entry: hits=%d files=%v", hits, got)
	}
	if data, _, ok := cache.Get(cA); !ok || !bytes.Equal(data, dataA) {
		t.Error("the cache still holds the tampered entry")
	}
}

// An APKINDEX smuggled into the signature member is not covered by the
// signature, so a genuine signature over the real index must not carry it.
func TestIndexFromTarballRefusesAnIndexInTheSignatureMember(t *testing.T) {
	key := testKey(t)
	keys := map[string]*rsa.PublicKey{testKeyName: &key.PublicKey}
	genuine := indexText(IndexPkg{Name: "alpha", Version: "1.0-r0", Checksum: "Q1real"})
	forged := indexText(IndexPkg{Name: "alpha", Version: "1.0-r0", Checksum: "Q1forged"})
	signed := gzipMember(t, buildTar(tarEntry("APKINDEX", []byte(genuine))))
	sig := signSHA1(t, key, signed)
	for name, first := range map[string][]byte{
		"index before the signature": buildTar(tarEntry("APKINDEX", []byte(forged)), tarEntry(".SIGN.RSA."+testKeyName, sig)),
		"index after the signature":  buildTar(tarEntry(".SIGN.RSA."+testKeyName, sig), tarEntry("APKINDEX", []byte(forged))),
	} {
		tarball := append(gzipMember(t, first), signed...)
		if ix, err := IndexFromTarball(tarball, keys); err == nil {
			p, _ := ix.Lookup("alpha", "")
			t.Errorf("%s: accepted, alpha's checksum %q", name, p.Checksum)
		}
	}
	// The same signature member alone still verifies the real index.
	tarball := append(gzipMember(t, buildTar(tarEntry(".SIGN.RSA."+testKeyName, sig))), signed...)
	ix, err := IndexFromTarball(tarball, keys)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := ix.Lookup("alpha", ""); p.Checksum != "Q1real" {
		t.Errorf("checksum = %q, want the signed one", p.Checksum)
	}
}

// Alpine's index writes a PAX header record before the signature entry;
// that is the one thing allowed beside it.
func TestIndexFromTarballAcceptsAPaxHeaderBeforeTheSignature(t *testing.T) {
	key := testKey(t)
	signed := gzipMember(t, buildTar(tarEntry("APKINDEX", []byte(indexText(IndexPkg{Name: "alpha", Version: "1.0-r0", Checksum: "Q1x"})))))
	pax := tarEntry("./PaxHeaders/.SIGN.RSA."+testKeyName, []byte("30 mtime=1700000000.000000000\n"))
	pax[156] = 'x'
	first := buildTar(pax, tarEntry(".SIGN.RSA."+testKeyName, signSHA1(t, key, signed)))
	if _, err := IndexFromTarball(append(gzipMember(t, first), signed...), map[string]*rsa.PublicKey{testKeyName: &key.PublicKey}); err != nil {
		t.Fatalf("Alpine's layout was refused: %v", err)
	}
}

// TestIndexesTryTheRepositoriesInOrder: a name two repositories both carry
// comes from the first one that has it, so adding a repository cannot
// change what a pick that already worked installs (ADR-0027).
func TestIndexesTryTheRepositoriesInOrder(t *testing.T) {
	_, cMain := apkFixture(t, "shared", "9.0-r0")
	_, cComm := apkFixture(t, "shared", "1.0-r0")
	ixs, err := NewIndexes(
		RepoIndex{Name: "main", Index: mustIndex(t, indexText(IndexPkg{Name: "shared", Version: "9.0-r0", Checksum: cMain}))},
		RepoIndex{Name: "community", Index: mustIndex(t, indexText(IndexPkg{Name: "shared", Version: "1.0-r0", Checksum: cComm}))},
	)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := ixs.Lookup("shared", "")
	if !ok || p.Version != "9.0-r0" || p.Repo != "main" {
		t.Errorf("lookup = %+v %v, want main's 9.0-r0", p, ok)
	}
	// The repository a package came from travels with it, which is what
	// makes its fetch URL right.
	if p, ok := ixs.Lookup("shared", "1.0-r0"); !ok || p.Repo != "community" {
		t.Errorf("pinned lookup = %+v %v, want community's 1.0-r0", p, ok)
	}
	if got := ixs.Repos(); !slices.Equal(got, []string{"main", "community"}) {
		t.Errorf("Repos() = %v, want the order they were given", got)
	}
}

// TestIndexesCrossRepositoryClosure: community's go needs main's binutils,
// so the closure reaches into another repository and every package keeps
// the repository its own index named.
func TestIndexesCrossRepositoryClosure(t *testing.T) {
	_, cGo := apkFixture(t, "go", "1.26-r0")
	_, cBin := apkFixture(t, "binutils", "2.45-r1")
	ixs, err := NewIndexes(
		RepoIndex{Name: "main", Index: mustIndex(t, indexText(IndexPkg{Name: "binutils", Version: "2.45-r1", Checksum: cBin}))},
		RepoIndex{Name: "community", Index: mustIndex(t, indexText(
			IndexPkg{Name: "go", Version: "1.26-r0", Checksum: cGo, Deps: []string{"binutils"}}))},
	)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ixs.Closure("go", "1.26-r0", nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]string{}
	for _, p := range got {
		byName[p.Name] = p.Repo
	}
	if byName["go"] != "community" || byName["binutils"] != "main" {
		t.Errorf("closure = %v, want go from community and binutils from main", byName)
	}
	// A dependency no repository carries is still an error, whichever
	// repository the package naming it came from.
	empty, err := NewIndexes(RepoIndex{Name: "main", Index: mustIndex(t, indexText(
		IndexPkg{Name: "solo", Version: "1.0-r0", Checksum: "Q1x", Deps: []string{"nosuch"}}))})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := empty.Closure("solo", "1.0-r0", nil); err == nil {
		t.Error("a dependency no repository carries was accepted")
	}
}

// TestDependencyThatIsNotAPackage pins what the closure walks past. An
// apk dependency line names more than packages: "so:", "cmd:" and "pc:"
// are pseudo-dependencies, and a dependency written as a path ("/bin/sh")
// is a file the package needs from the image's own base system. None of
// them can be asked of a mirror, so each is skipped rather than refused.
//
// The path case matters on its own: Alpine writes it often - nodejs, and
// most packages carrying a maintainer script, depend on /bin/sh - so
// reading it as a package name made every one of them uninstallsable with
// "dependency /bin/sh ... is not offered by this mirror".
func TestDependencyThatIsNotAPackage(t *testing.T) {
	_, cNode := apkFixture(t, "nodejs", "24.22.3-r0")
	ixs, err := NewIndexes(RepoIndex{Name: "main", Index: mustIndex(t, indexText(
		IndexPkg{Name: "nodejs", Version: "24.22.3-r0", Checksum: cNode, Deps: []string{
			"/bin/sh", "so:libc.musl-x86_64.so.1", "cmd:node", "pc:openssl",
		}}))})
	if err != nil {
		t.Fatal(err)
	}
	got, err := ixs.Closure("nodejs", "24.22.3-r0", nil)
	if err != nil {
		t.Fatalf("Closure = %v, want the pseudo-dependencies skipped", err)
	}
	if len(got) != 1 || got[0].Name != "nodejs" {
		t.Errorf("closure = %v, want nodejs alone", got)
	}
}

// TestIndexesNamesUnionsTheRepositories: the picker suggests names from
// every repository, once each, sorted and bounded like a single index's.
func TestIndexesNamesUnionsTheRepositories(t *testing.T) {
	ixs, err := NewIndexes(
		RepoIndex{Name: "main", Index: mustIndex(t, indexText(
			IndexPkg{Name: "git", Version: "2.54-r0", Checksum: "Q1a"},
			IndexPkg{Name: "shared", Version: "9.0-r0", Checksum: "Q1b"}))},
		RepoIndex{Name: "community", Index: mustIndex(t, indexText(
			IndexPkg{Name: "shared", Version: "1.0-r0", Checksum: "Q1c"},
			IndexPkg{Name: "npm", Version: "11.12-r0", Checksum: "Q1d"}))},
	)
	if err != nil {
		t.Fatal(err)
	}
	if got := ixs.Names("", 10); !slices.Equal(got, []string{"git", "npm", "shared"}) {
		t.Errorf("Names(\"\") = %v, want the union, deduplicated and sorted", got)
	}
	if got := ixs.Names("n", 10); !slices.Equal(got, []string{"npm"}) {
		t.Errorf("Names(\"n\") = %v, want npm", got)
	}
	if got := ixs.Names("", 2); !slices.Equal(got, []string{"git", "npm"}) {
		t.Errorf("Names with a limit of 2 = %v, want the first two", got)
	}
}

// TestNewIndexesRefusesWhatItMust: a repository name that is not a plain
// directory name could carry a path into a fetch URL, and a set with no
// repository in it would fetch nothing at all.
func TestNewIndexesRefusesWhatItMust(t *testing.T) {
	ix := mustIndex(t, indexText(IndexPkg{Name: "alpha", Version: "1.0-r0", Checksum: "Q1x"}))
	for name, want := range map[string]bool{
		"main": true, "community": true, "my-repo_2": true,
		"": false, "../etc": false, "Main": false, "main/../x": false, "1main": false,
	} {
		_, err := NewIndexes(RepoIndex{Name: name, Index: ix})
		if (err == nil) != want {
			t.Errorf("repository %q: err = %v, want refused=%v", name, err, want)
		}
	}
	if _, err := NewIndexes(); err == nil {
		t.Error("a set with no repository was accepted")
	}
	_, cA := apkFixture(t, "alpha", "1.0-r0")
	dup := mustIndex(t, indexText(IndexPkg{Name: "alpha", Version: "1.0-r0", Checksum: cA}))
	if _, err := NewIndexes(
		RepoIndex{Name: "main", Index: dup}, RepoIndex{Name: "main", Index: dup},
	); err == nil {
		t.Error("a repository listed twice was accepted")
	}
	if _, err := NewIndexes(RepoIndex{Name: "main"}); err == nil {
		t.Error("a repository with no index was accepted")
	}
	empty := &Index{}
	if _, err := NewIndexes(RepoIndex{Name: "main", Index: empty}); err == nil {
		t.Error("a repository with an empty index was accepted")
	}
}

// TestSourceRepoMirror: one host is pinned once for every repository, so a
// second repository cannot move the fetch to another host (ADR-0027).
func TestSourceRepoMirror(t *testing.T) {
	src := Source{Mirror: "https://mirror.example/alpine/v3.24/", Repos: []string{"main", "community"}, Keys: t.TempDir()}
	m, err := src.RepoMirror("community")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Base; got != "https://mirror.example/alpine/v3.24/community/"+DefaultArch {
		t.Errorf("RepoMirror = %q", got)
	}
	// An architecture the runner will not fetch from is refused rather than
	// joined into a URL.
	if _, err := (Source{Mirror: "https://mirror.example/a", Repos: []string{"main"}, Arch: "../../etc"}).RepoMirror("main"); err == nil {
		t.Error("an architecture that is not a directory name was accepted")
	}
	if _, err := (Source{Mirror: "", Repos: []string{"main"}}).RepoMirror("main"); err == nil {
		t.Error("a repository without a mirror was accepted")
	}
	if _, err := (Source{Mirror: "https://mirror.example/a", Repos: []string{"main"}}).RepoMirror("../main"); err == nil {
		t.Error("a repository that is not a directory name was accepted")
	}
}
