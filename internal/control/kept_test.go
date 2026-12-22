//go:build unix

package control

import (
	"encoding/json"
	"io"
	stdlog "log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
)

// keptFakeRunner answers the two kept-image doors of one runner: the list
// and the delete. The delete refuses the live version with a 409, as the
// runner does while a build is in flight, so the test can watch the Control
// Center wear the refusal as it came.
func keptFakeRunner(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hcct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "k.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	send := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if err := json.NewEncoder(w).Encode(v); err != nil {
			t.Error(err)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/images/{image}/kept", func(w http.ResponseWriter, _ *http.Request) {
		send(w, http.StatusOK, []runner.KeptImage{
			{Version: "2.1.355", Current: true, Size: 10},
			{Version: "2.1.353", Size: 20},
		})
	})
	mux.HandleFunc("DELETE /v1/images/{image}/kept/{version}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("version") == "2.1.355" {
			send(w, http.StatusConflict, map[string]string{"error": "runner: an update is already building"})
			return
		}
		send(w, http.StatusOK, map[string]any{"freed": 20, "version": r.PathValue("version")})
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ErrorLog: stdlog.New(io.Discard, "", 0)}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

// The Versions page reads the kept images through the Control Center and
// deletes one through it: the runner's refusal is worn as it came, and a
// name or a version that is not one never reaches the runner.
func TestRunnerKeptImageDoors(t *testing.T) {
	ts := newTestServer(t)
	ts.addRunner(t, "mac", keptFakeRunner(t))

	var kept []runner.KeptImage
	if code := ts.do(http.MethodGet, "/api/runners/mac/images/claude-code/kept", nil, &kept); code != http.StatusOK {
		t.Fatalf("the list answered %d", code)
	}
	if len(kept) != 2 || !kept[0].Current || kept[1].Version != "2.1.353" {
		t.Fatalf("the list is wrong: %+v", kept)
	}
	if code := ts.do(http.MethodGet, "/api/runners/nope/images/claude-code/kept", nil, nil); code != http.StatusNotFound {
		t.Fatalf("an unknown runner answered %d", code)
	}
	if code := ts.do(http.MethodGet, "/api/runners/mac/images/CLAUDE-CODE/kept", nil, nil); code != http.StatusBadRequest {
		t.Fatalf("a name that is not an image answered %d", code)
	}

	var out struct{ Freed int64 }
	if code := ts.do(http.MethodDelete, "/api/runners/mac/images/claude-code/kept/2.1.353", nil, &out); code != http.StatusOK {
		t.Fatalf("the delete answered %d", code)
	}
	if out.Freed != 20 {
		t.Fatalf("the delete freed %d bytes", out.Freed)
	}
	// The live image is refused by the runner while a build runs: the
	// Control Center wears the 409 as it came.
	if code := ts.do(http.MethodDelete, "/api/runners/mac/images/claude-code/kept/2.1.355", nil, nil); code != http.StatusConflict {
		t.Fatalf("the refused delete answered %d", code)
	}
	if code := ts.do(http.MethodDelete, "/api/runners/mac/images/claude-code/kept/not-a-version", nil, nil); code != http.StatusBadRequest {
		t.Fatalf("a version that is not one answered %d", code)
	}
}
