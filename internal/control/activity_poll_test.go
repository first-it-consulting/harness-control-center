package control

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// Every GET route the web UI calls must be known to the activity log, so a new
// timer cannot quietly flood the page: a new api("GET", …) endpoint shows up here
// as an unclassified path and fails until it is added to the golden set (and, if
// it runs on a timer, to activity's poll routes). This reads the real embedded
// web, so it tracks the code, not a guess.
func TestNoUnclassifiedGETRoute(t *testing.T) {
	call := regexp.MustCompile(`api\("GET",\s*"([^"]*)"`)
	got := map[string]bool{}
	err := fs.WalkDir(webFS, "web", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".js") {
			return err
		}
		b, err := fs.ReadFile(webFS, p)
		if err != nil {
			return err
		}
		for _, m := range call.FindAllStringSubmatch(string(b), -1) {
			path := m[1]
			if i := strings.IndexByte(path, '?'); i >= 0 { // query is not part of the route
				path = path[:i]
			}
			got[path] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The set of first-path literals the UI fetches. A new one is a new route:
	// add it here (and to the poll routes if a timer re-fetches it).
	golden := map[string]bool{
		"/api/account": true, "/api/agents": true, "/api/approvals": true,
		"/api/approvals/decisions": true, "/api/credentials": true, "/api/devices": true,
		"/api/harness-catalog": true, "/api/harness-registry/": true, "/api/harness/limits": true,
		"/api/harnesses": true, "/api/harnesses/": true, "/api/jobs": true, "/api/local": true,
		"/api/mcp-servers": true, "/api/mcp-servers/": true, "/api/me": true, "/api/policies": true,
		"/api/preferences": true, "/api/providers": true, "/api/remote": true, "/api/runner-version": true,
		"/api/runners": true, "/api/runners/": true, "/api/schedules": true, "/api/service": true,
		"/api/session": true, "/api/sessions": true, "/api/sets": true, "/api/signin/state": true,
		"/api/ssh-hosts": true, "/api/variables": true, "/api/version": true,
		// Added with the Activity page:
		"/api/activity": true,
	}
	for path := range got {
		if !golden[path] {
			t.Errorf("web fetches GET %q, which the activity log does not classify; add it to the golden set (and to the poll routes if it is polled)", path)
		}
	}
}
