package local

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// fetchTest drives hack/vz/inputs.sh's fetch, which only speaks https, so the
// fake registry is a TLS server whose certificate curl is pointed at.
func fetchTest(t *testing.T) func(f *fakeSrc) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("inputs.sh needs bash, which Windows CI does not have")
	}
	for _, tool := range []string{"bash", "curl", "openssl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	return func(f *fakeSrc) string {
		t.Helper()
		srv := httptest.NewTLSServer(f)
		t.Cleanup(srv.Close)
		ca := filepath.Join(t.TempDir(), "ca.pem")
		caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
		if err := os.WriteFile(ca, caPEM, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SSL_CERT_FILE", ca)
		return srv.URL + "/f"
	}
}

// fakeSrc serves a payload with an ETag and honours Range, so fetch's resume
// can be driven end to end: it truncates the first response, can serve changed
// bytes after it, and can move the ETag.
type fakeSrc struct {
	payload  []byte
	etag     string
	cutAt    int
	changed  bool
	mu       sync.Mutex
	reqs     int
	sawRange bool
	log      []string
}

// logReq keeps one line per request, so a test that fails can say what the
// server actually saw rather than only that it did not see what it wanted.
func (f *fakeSrc) logReq(r *http.Request, status, written int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, fmt.Sprintf("%s %s range=%q status=%d bytes=%d",
		r.Method, r.URL.Path, r.Header.Get("Range"), status, written))
}

// requestLog is the recorded requests, for a failure message.
func (f *fakeSrc) requestLog() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.log, "\n")
}

// recWriter records the status and the bytes of one response.
type recWriter struct {
	http.ResponseWriter
	status  int
	written int
}

func (w *recWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *recWriter) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	w.written += n
	return n, err
}

// Flush passes through: the truncated response must reach curl before the
// handler dies, or there is no partial to resume.
func (w *recWriter) Flush() {
	if fl, ok := w.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (f *fakeSrc) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.reqs++
	n := f.reqs
	f.mu.Unlock()
	rw := &recWriter{ResponseWriter: w, status: http.StatusOK}
	defer func() { f.logReq(r, rw.status, rw.written) }()
	body := f.payload
	if f.changed && n > 1 {
		body = append([]byte(nil), f.payload...)
		for i := range body {
			body[i] ^= 0xff
		}
	}
	if r.Method == http.MethodHead {
		rw.Header().Set("Etag", f.etag)
		rw.WriteHeader(http.StatusOK)
		return
	}
	// The first response truncates mid-body: the connection dies with a
	// partial file on disk, exactly like a dropped line.
	if n == 1 && f.cutAt > 0 {
		rw.Header().Set("Etag", f.etag)
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write(body[:f.cutAt])
		// Flush before dying, or the buffered bytes never reach the client
		// and there is nothing to resume.
		rw.Flush()
		panic(http.ErrAbortHandler)
	}
	if rg := r.Header.Get("Range"); rg != "" {
		f.mu.Lock()
		f.sawRange = true
		f.mu.Unlock()
		var start int
		if _, err := fmt.Sscanf(rg, "bytes=%d-", &start); err == nil && start <= len(body) {
			rw.Header().Set("Etag", f.etag)
			rw.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(body)-1, len(body)))
			rw.WriteHeader(http.StatusPartialContent)
			_, _ = rw.Write(body[start:])
			return
		}
	}
	rw.Header().Set("Etag", f.etag)
	rw.WriteHeader(http.StatusOK)
	_, _ = rw.Write(body)
}

// runFetch drives inputs.sh's fetch in a shell against the server, with the
// options its callers set. On a Mac it takes the system's bash 3.2, the one
// the runner gets from launchd's PATH: a newer one from Homebrew forgives
// what that one refuses, such as an empty array under "set -u".
func runFetch(t *testing.T, url, check, dest string) (string, error) {
	t.Helper()
	bash := "bash"
	if runtime.GOOS == "darwin" {
		bash = "/bin/bash"
	}
	cmd := exec.Command(bash, "-c", `set -euo pipefail; source "$1"; fetch "$2" "$3" "$4"`, "bash",
		filepath.Join("..", "..", "hack", "vz", "inputs.sh"), url, check, dest)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func payloadOf() []byte {
	b := make([]byte, 4096)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

func checkOf(t *testing.T, payload []byte) string {
	t.Helper()
	sum := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// mustPartial asserts the cut left something to resume, so a test cannot pass
// by never having downloaded anything.
func mustPartial(t *testing.T, dest string) {
	t.Helper()
	if _, err := os.Stat(dest + ".part"); err != nil {
		t.Fatalf("the truncated fetch left no partial to resume: %v", err)
	}
}

// A first download, with nothing to resume, is the ordinary case: every new
// version of a harness starts with it.
func TestFetchFresh(t *testing.T) {
	payload := payloadOf()
	src := &fakeSrc{payload: payload, etag: `"v1"`}
	url := fetchTest(t)(src)
	dest := filepath.Join(t.TempDir(), "f.bin")

	if out, err := runFetch(t, url, checkOf(t, payload), dest); err != nil {
		t.Fatalf("the first fetch failed: %v %s\nthe server saw:\n%s", err, out, src.requestLog())
	}
	got, _ := os.ReadFile(dest)
	if string(got) != string(payload) {
		t.Fatal("the fetched file is not the payload")
	}
	if src.sawRange {
		t.Fatal("a first fetch asked for a Range")
	}
}

// A download cut mid-way leaves a partial that the next fetch resumes, and
// the resumed file passes the checksum.
func TestFetchResumesAfterCut(t *testing.T) {
	payload := payloadOf()
	src := &fakeSrc{payload: payload, etag: `"v1"`, cutAt: 1024}
	url := fetchTest(t)(src)
	dest := filepath.Join(t.TempDir(), "f.bin")
	check := checkOf(t, payload)

	if _, err := runFetch(t, url, check, dest); err == nil {
		t.Fatal("the truncated first fetch should fail")
	}
	mustPartial(t, dest)
	out, err := runFetch(t, url, check, dest)
	if err != nil {
		t.Fatalf("the resumed fetch failed: %v %s\nthe server saw:\n%s", err, out, src.requestLog())
	}
	got, _ := os.ReadFile(dest)
	if string(got) != string(payload) {
		t.Fatalf("the resumed file is not the payload: %s\nthe server saw:\n%s", out, src.requestLog())
	}
	if !src.sawRange {
		t.Fatalf("the second fetch did not resume with a Range: %s\nthe server saw:\n%s", out, src.requestLog())
	}
}

// A resume that serves changed bytes fails the checksum, deletes the partial
// and says so; the wrong file never becomes the input.
func TestFetchChangedBytesFailChecksum(t *testing.T) {
	payload := payloadOf()
	src := &fakeSrc{payload: payload, etag: `"v1"`, cutAt: 1024, changed: true}
	url := fetchTest(t)(src)
	dest := filepath.Join(t.TempDir(), "f.bin")
	check := checkOf(t, payload)

	if _, err := runFetch(t, url, check, dest); err == nil {
		t.Fatal("the truncated first fetch should fail")
	}
	mustPartial(t, dest)
	out, err := runFetch(t, url, check, dest)
	if err == nil {
		t.Fatal("the changed resume should fail the checksum")
	}
	if !strings.Contains(out, "CHECKSUM MISMATCH") {
		t.Fatalf("the failure does not say so: %s", out)
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Fatalf("the wrong partial survived: %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("the wrong file became the input")
	}
}

// A partial whose ETag no longer matches the server is discarded and the
// download starts over from the beginning.
func TestFetchDiscardsStaleETag(t *testing.T) {
	payload := payloadOf()
	src := &fakeSrc{payload: payload, etag: `"v1"`, cutAt: 1024}
	url := fetchTest(t)(src)
	dest := filepath.Join(t.TempDir(), "f.bin")
	check := checkOf(t, payload)

	if _, err := runFetch(t, url, check, dest); err == nil {
		t.Fatal("the truncated first fetch should fail")
	}
	mustPartial(t, dest)
	src.mu.Lock()
	src.etag = `"v2"`
	src.cutAt = 0
	src.sawRange = false
	src.mu.Unlock()

	if out, err := runFetch(t, url, check, dest); err != nil {
		t.Fatalf("the fresh fetch failed: %v %s", err, out)
	}
	got, _ := os.ReadFile(dest)
	if string(got) != string(payload) {
		t.Fatal("the fresh file is not the payload")
	}
	if src.sawRange {
		t.Fatal("a stale partial was resumed instead of discarded")
	}
}
