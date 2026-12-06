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
	got, err := Fetch(context.Background(), mirror, ix, cache, "alpha", "1.0-r0", nil, FetchOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || hits["/alpha-1.0-r0.apk"] != 1 || hits["/beta-2.0-r0.apk"] != 1 {
		t.Errorf("fetch: %v hits=%v", got, hits)
	}
	// The second fetch is a cache hit: the mirror is not asked again.
	got2, err := Fetch(context.Background(), mirror, ix, cache, "alpha", "1.0-r0", nil, FetchOpts{})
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
	if _, err := Fetch(context.Background(), mirror2, ixBad, cache2, "beta", "2.0-r0", nil, FetchOpts{}); err == nil {
		t.Error("a tampered package was fetched")
	}
	if n, _, _ := cache2.Stats(); n != 0 {
		t.Error("a tampered package was cached")
	}
	// The caps: a file over PerFile, a job over PerJob, a cache over
	// TotalCache, each refused.
	if _, err := Fetch(context.Background(), mirror, ix, cache2, "alpha", "1.0-r0", nil, FetchOpts{PerFile: 10}); err == nil {
		t.Error("a file over the per-file cap was accepted")
	}
	if _, err := Fetch(context.Background(), mirror, ix, cache2, "alpha", "1.0-r0", nil, FetchOpts{PerJob: 10}); err == nil {
		t.Error("a job over the per-job cap was accepted")
	}
	if _, err := Fetch(context.Background(), mirror, ix, cache2, "alpha", "1.0-r0", nil, FetchOpts{TotalCache: 10}); err == nil {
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
	if _, err := Fetch(context.Background(), mirror, ix, cache, "alpha", "1.0-r0", nil, FetchOpts{}); err == nil {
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
	got, err := Fetch(context.Background(), mirror2, ix, cache, "alpha", "1.0-r0", nil, FetchOpts{})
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
