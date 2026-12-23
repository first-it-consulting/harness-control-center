package runnerd

import (
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
)

func TestFileStoreSession(t *testing.T) {
	dir := t.TempDir()
	s := NewFileStore(dir, slog.New(slog.DiscardHandler))
	if err := s.AppendSession("job-a", []byte("x\n")); err == nil {
		t.Error("a conversation was stored for a job that has no directory")
	}
	if err := s.Save(runner.Job{ID: "job-a"}); err != nil {
		t.Fatal(err)
	}
	if s.HasSession("job-a") {
		t.Error("HasSession before anything was stored")
	}
	for _, l := range []string{"one\n", "torn", "two\n"} {
		if err := s.AppendSession("job-a", []byte(l)); err != nil {
			t.Fatal(err)
		}
	}
	// The torn line is ended before the next one is written.
	got, err := s.ReadSession("job-a")
	if err != nil || string(got) != "one\ntorn\ntwo\n" || !s.HasSession("job-a") {
		t.Errorf("ReadSession = %q, %v", got, err)
	}
	p := filepath.Join(dir, "jobs", "job-a", "session.jsonl")
	if fi, err := os.Stat(p); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v; want 0600", fi, err)
	}
	if err := s.Delete("job-a"); err != nil {
		t.Fatal(err)
	}
	if s.HasSession("job-a") {
		t.Error("the conversation outlived its job")
	}
	for _, id := range []string{"../x", ""} {
		if s.AppendSession(id, nil) == nil || s.HasSession(id) {
			t.Errorf("id %q accepted", id)
		}
		if _, err := s.ReadSession(id); err == nil {
			t.Errorf("ReadSession(%q) accepted", id)
		}
	}
}
