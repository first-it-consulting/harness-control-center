package control

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// packument is a small npm packument: one release, named by the latest
// tag, with the moment it landed and the checksum for exactly it.
const packument = `{"dist-tags":{"latest":"2.1.353"},"time":{"2.1.353":"2026-12-19T10:00:00.000Z"},"versions":{"2.1.353":{"dist":{"integrity":"sha512-abc"}}}}`

// pointRegistry answers the stub at url for the test and forgets the cache
// and the old address afterwards, so one test's registry is never another's.
func pointRegistry(t *testing.T, url string) {
	t.Helper()
	old := registryURL
	registryURL = url
	registryMu.Lock()
	registryCache = map[string]registryCacheEntry{}
	registryMu.Unlock()
	t.Cleanup(func() {
		registryURL = old
		registryMu.Lock()
		registryCache = map[string]registryCacheEntry{}
		registryMu.Unlock()
	})
}

func TestParseRegistryPackument(t *testing.T) {
	rel, err := parseRegistryPackument([]byte(packument))
	if err != nil {
		t.Fatal(err)
	}
	if rel.Version != "2.1.353" || rel.Checksum != "sha512-abc" {
		t.Errorf("release: %+v", rel)
	}
	if rel.Released == "" {
		t.Error("the release carries no moment")
	}
	// A packument without a latest tag, without a checksum for the version
	// it names, or not a packument at all: an error, never a half answer.
	for _, bad := range []string{
		`{"versions":{}}`,
		`{"dist-tags":{"latest":"1"},"time":{"1":"x"},"versions":{"1":{}}}`,
		`{"dist-tags":{"latest":"1"},"time":null,"versions":null}`,
		`not json`,
	} {
		if _, err := parseRegistryPackument([]byte(bad)); err == nil {
			t.Errorf("packument %q parsed to a release", bad)
		}
	}
}

func TestHarnessRegistryEndpoint(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = io.WriteString(w, packument)
	}))
	defer srv.Close()
	pointRegistry(t, srv.URL+"/")

	ts := newTestServer(t)
	var rel registryRelease
	if code := ts.do(http.MethodGet, "/api/harness-registry/claude-code", nil, &rel); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if rel.Version != "2.1.353" || rel.Checksum != "sha512-abc" {
		t.Errorf("release: %+v", rel)
	}
	// The second visit answers from the cache: the registry is asked once.
	if code := ts.do(http.MethodGet, "/api/harness-registry/claude-code", nil, &rel); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Errorf("the registry was asked %d times, want 1", n)
	}
	// A runtime with no registry entry is a 404, not a guessed package.
	if code := ts.do(http.MethodGet, "/api/harness-registry/nope", nil, &rel); code != http.StatusNotFound {
		t.Errorf("unknown runtime: %d", code)
	}
}

func TestHarnessRegistryUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	pointRegistry(t, srv.URL+"/")

	ts := newTestServer(t)
	var body map[string]string
	if code := ts.do(http.MethodGet, "/api/harness-registry/claude-code", nil, &body); code != http.StatusBadGateway {
		t.Fatalf("status %d", code)
	}
	if body["error"] == "" {
		t.Error("the failure carries no reason")
	}
}
