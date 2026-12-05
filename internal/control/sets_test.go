package control

import (
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestSetsThroughTheUI(t *testing.T) {
	ts := newTestServer(t)
	var out struct{ Sets []Set }
	if code := ts.do(http.MethodGet, "/api/sets", nil, &out); code != http.StatusOK || out.Sets == nil || len(out.Sets) != 0 {
		t.Fatalf("empty: %d %+v", code, out)
	}
	body := map[string]any{"secrets": []string{"mlx-server", " vaultwarden-password ", "mlx-server", ""}, "variables": []string{"REGION"}}
	var got Set
	if code := ts.do(http.MethodPut, "/api/sets/homelab", body, &got); code != http.StatusOK {
		t.Fatalf("PUT: %d", code)
	}
	if !slices.Equal(got.Secrets, []string{"mlx-server", "vaultwarden-password"}) || !slices.Equal(got.Variables, []string{"REGION"}) || got.Updated.IsZero() {
		t.Errorf("stored %+v", got)
	}
	if code := ts.do(http.MethodPut, "/api/sets/cloud", map[string]any{"secrets": []string{"anth-key"}}, nil); code != http.StatusOK {
		t.Fatalf("PUT cloud: %d", code)
	}
	ts.do(http.MethodGet, "/api/sets", nil, &out)
	if len(out.Sets) != 2 || out.Sets[0].Name != "cloud" || out.Sets[0].Variables == nil {
		t.Errorf("list = %+v", out.Sets)
	}
	// File modes mean nothing on Windows; the file only has to exist there.
	if fi, err := os.Stat(ts.s.setsPath()); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0) {
		t.Errorf("sets file: %v %v", fi, err)
	}

	for name, b := range map[string]map[string]any{
		"Homelab":   {"secrets": []string{"a"}},
		"-x":        {"secrets": []string{"a"}},
		"empty":     {},
		"badsecret": {"secrets": []string{"Not_A_Name"}},
		"badvar":    {"variables": []string{"PATH"}},
		"toomany":   {"secrets": manyNames(MaxSetMembers + 1)},
	} {
		if code := ts.do(http.MethodPut, "/api/sets/"+name, b, nil); code != http.StatusBadRequest {
			t.Errorf("%s accepted: %d", name, code)
		}
	}
	if code := ts.do(http.MethodPut, "/api/sets/x", map[string]any{"secrets": []string{"a"}, "extra": 1}, nil); code != http.StatusBadRequest {
		t.Errorf("unknown field accepted: %d", code)
	}

	if code := ts.do(http.MethodDelete, "/api/sets/homelab", nil, nil); code != http.StatusOK {
		t.Errorf("DELETE: %d", code)
	}
	if code := ts.do(http.MethodDelete, "/api/sets/homelab", nil, nil); code != http.StatusNotFound {
		t.Errorf("DELETE again: %d", code)
	}
}

func manyNames(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "s" + strings.Repeat("a", i%50) + string(rune('a'+i%26))
	}
	return out
}
