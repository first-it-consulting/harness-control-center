package plugins

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// shim plays hcc-guest plugin-shim with an echo server: it answers every
// request with a result naming the method.
func shim(t *testing.T, s *session, stop <-chan struct{}) {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			resp, err := http.Get(srv.URL + "/hcc/v1/plugin/in")
			if err != nil {
				return
			}
			if resp.StatusCode == http.StatusGone {
				_ = resp.Body.Close()
				return
			}
			sc := bufio.NewScanner(resp.Body)
			var out strings.Builder
			for sc.Scan() {
				line := sc.Text()
				if !strings.Contains(line, `"id"`) {
					continue // a notification
				}
				id := line[strings.Index(line, `"id":`)+5 : strings.Index(line, `,"method"`)]
				out.WriteString(`{"jsonrpc":"2.0","id":` + id + `,"result":{"echo":true}}` + "\n")
			}
			_ = resp.Body.Close()
			if out.Len() > 0 {
				r, err := http.Post(srv.URL+"/hcc/v1/plugin/out", "application/x-ndjson", strings.NewReader("garbage\n"+out.String()))
				if err == nil {
					_ = r.Body.Close()
				}
			}
		}
	}()
}

func TestSessionRelaysRequestsAndResponses(t *testing.T) {
	s := newSession()
	stop := make(chan struct{})
	defer close(stop)
	shim(t, s, stop)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.Send([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1", `"two"`} {
		resp, err := s.Call(ctx, id, []byte(`{"jsonrpc":"2.0","id":`+id+`,"method":"tools/list"}`))
		if err != nil || !strings.Contains(string(resp), `"id":`+id+`,"result"`) {
			t.Fatalf("Call(%s) = %s, %v", id, resp, err)
		}
	}
	// When the plugin stops, callers learn it.
	s.end(io.EOF)
	if _, err := s.Call(ctx, "3", []byte(`{"jsonrpc":"2.0","id":3,"method":"x"}`)); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Errorf("Call after the end = %v", err)
	}
}

func TestSessionPollTimesOutEmpty(t *testing.T) {
	s := newSession()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hcc/v1/plugin/in", nil).WithContext(ctx))
	if w.Body.Len() != 0 {
		t.Errorf("poll with nothing waiting returned %q", w.Body)
	}
	w = httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hcc/v1/agents", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("other path = %d", w.Code)
	}
}

// StartInline runs the synthetic plugin without a store lookup: the store
// stays empty, the guest still gets its bundle drive (an archive with no
// files, because an inline server has none), and the task carries the
// server's command.
func TestStartInlineRunsTheSyntheticPlugin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes")
	}
	store := NewStore(filepath.Join(t.TempDir(), "plugins"))
	cat, err := tools.Parse(strings.NewReader("python3 3.12.8-r1 python3-3.12.8-r1.apk\n"))
	if err != nil {
		t.Fatal(err)
	}
	prov := &recProvider{exit: "0"}
	m := NewManager(Config{Store: store, Provider: prov, Images: []string{"claude-code"}, Target: "server:r1",
		Tools:  map[string]*tools.Catalog{"claude-code": cat},
		Egress: func(runner.EgressJob) (sandbox.Proxy, error) { return nil, nil }})
	p, err := spec.InlinePlugin(spec.MCPServer{Name: "notes", Command: "python3", Args: []string{"server.py"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := m.StartInline(ctx, "job-1", p); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the inline server's sandbox", func() bool { return len(prov.runs()) == 1 })
	s := prov.runs()[0]
	if len(s.Bundle) == 0 {
		t.Error("the guest got no bundle drive")
	}
	for _, c := range s.Bundle {
		if c != 0 {
			t.Fatal("the bundle holds files; an inline server has none")
		}
	}
	var task pluginTask
	if err := json.Unmarshal(s.Task, &task); err != nil {
		t.Fatal(err)
	}
	if task.Runtime != "plugin" || task.Plugin.Name != "inline-notes" || task.Plugin.Type != "mcp-server" ||
		!slices.Equal(task.Plugin.Command, []string{"python3", "server.py"}) {
		t.Errorf("task = %+v", task)
	}
	if s.Network == nil || !s.Tools || s.MemoryMiB != spec.DefaultPluginMemoryMiB || !strings.HasPrefix(s.ID, "plg-") {
		t.Errorf("sandbox = %+v", s)
	}
}
