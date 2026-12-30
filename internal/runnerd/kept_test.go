package runnerd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
)

// startKeptDaemon starts a daemon whose runner carries the kept-image
// callbacks the test gives it: the door answers what the runner's disk
// answers, and refuses what it does not keep.
func startKeptDaemon(t *testing.T, cfg runner.Config) *testDaemon {
	t.Helper()
	dir := shortTempDir(t)
	state := filepath.Join(dir, "state")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg.Provider = testProvider{}
	cfg.Images = []string{"base", "claude-code"}
	r, err := runner.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "run", "runner.sock")
	l, err := Listen(sock, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &testDaemon{socket: sock, client: NewUnixClient(sock), cancel: cancel, done: make(chan error, 1), state: state}
	srv := NewServer(r, state, log)
	go func() { d.done <- srv.Serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-d.done:
			if err != nil {
				t.Errorf("Serve: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("daemon did not shut down")
		}
	})
	return d
}

// The list door answers what the runner keeps: the live image and the
// previous one. An image the runner does not carry is a 404, a name that is
// not a name a 400, and a runner that keeps no images over its API a 501.
func TestKeptImagesDoor(t *testing.T) {
	d := startKeptDaemon(t, runner.Config{
		HarnessKept: func(_ string) ([]runner.KeptImage, error) {
			return []runner.KeptImage{
				{Version: "2.1.355", Current: true, Size: 10},
				{Version: "2.1.353", Size: 20},
			}, nil
		},
	})
	ctx := context.Background()
	var kept []runner.KeptImage
	if err := d.client.do(ctx, "GET", routeKeptImages, "/v1/images/claude-code/kept", nil, &kept); err != nil {
		t.Fatal(err)
	}
	if len(kept) != 2 || !kept[0].Current || kept[1].Version != "2.1.353" {
		t.Fatalf("the door answered %+v", kept)
	}

	var apiErr *APIError
	err := d.client.do(ctx, "GET", routeKeptImages, "/v1/images/nope/kept", nil, &kept)
	if !errors.As(err, &apiErr) || apiErr.Status != 404 {
		t.Fatalf("an image the runner does not carry is answered with %v", err)
	}
	for _, image := range []string{"CLAUDE-CODE", "claude code", "claude-code;rm"} {
		err := d.client.do(ctx, "GET", routeKeptImages, "/v1/images/"+image+"/kept", nil, &kept)
		if !errors.As(err, &apiErr) || apiErr.Status != 400 {
			t.Fatalf("%q is answered with %v, not 400", image, err)
		}
	}

	plain := startKeptDaemon(t, runner.Config{})
	err = plain.client.do(ctx, "GET", routeKeptImages, "/v1/images/claude-code/kept", nil, &kept)
	if !errors.As(err, &apiErr) || apiErr.Status != 501 {
		t.Fatalf("a runner with no kept door is answered with %v, not 501", err)
	}
}

// The delete door removes one kept image and says what it freed. The live
// image, a version nothing carries, a version that is not a version and a
// delete while a build is in flight are all refused.
func TestDeleteKeptImageDoor(t *testing.T) {
	gate := make(chan updateResult, 1)
	started := make(chan struct{})
	d := startKeptDaemon(t, runner.Config{
		HarnessBuilder: func(string, string, string, bool) ([]runner.HarnessVersion, string, error) {
			close(started)
			res := <-gate
			return res.Entries, "staging", res.Err
		},
		HarnessSwap: func(string, string) error { return nil },
		HarnessDeleteKept: func(_ string, version string) (int64, error) {
			if version == "2.1.355" {
				return 0, errors.New("local: the live image is in use")
			}
			if version != "2.1.353" {
				return 0, errors.New("local: no kept image at " + version)
			}
			return 1200, nil
		},
	})
	ctx := context.Background()

	var out struct{ Freed int64 }
	if err := d.client.do(ctx, "DELETE", routeKeptImage, "/v1/images/claude-code/kept/2.1.353?by=owner", nil, &out); err != nil {
		t.Fatal(err)
	}
	if out.Freed != 1200 {
		t.Fatalf("the delete freed %d bytes", out.Freed)
	}

	var apiErr *APIError
	for _, path := range []string{
		"/v1/images/claude-code/kept/2.1.355",
		"/v1/images/claude-code/kept/2.1.354",
		"/v1/images/claude-code/kept/2.1.353;rm",
	} {
		err := d.client.do(ctx, "DELETE", routeKeptImage, path, nil, &out)
		if !errors.As(err, &apiErr) || apiErr.Status != 400 {
			t.Fatalf("%s is answered with %v, not 400", path, err)
		}
	}
	// A traversal in the URL never reaches the door: the path is cleaned
	// away and the route is not there.
	if err := d.client.do(ctx, "DELETE", routeKeptImage, "/v1/images/claude-code/kept/2.1.353/../../etc", nil, &out); !errors.As(err, &apiErr) || apiErr.Status != 404 {
		t.Fatalf("a traversing delete is answered with %v, not 404", err)
	}

	// While a build runs the door refuses: the build rotates the previous
	// image, so a delete under it pulls the directory out from under the
	// swap.
	if err := d.client.do(ctx, "POST", routeHarnessUpdate, "/v1/harness-update",
		strings.NewReader(`{"image":"claude-code","version":"2.1.353","integrity":"`+sum+`","action":"update"}`), nil); err != nil {
		t.Fatal(err)
	}
	<-started
	err := d.client.do(ctx, "DELETE", routeKeptImage, "/v1/images/claude-code/kept/2.1.353", nil, &out)
	if !errors.As(err, &apiErr) || apiErr.Status != 409 {
		t.Fatalf("the delete while a build runs is answered with %v, not 409", err)
	}
	gate <- updateResult{}
}
