package runnerd

import (
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
)

// FuzzHarnessUpdateRequest checks the update door's parsing: whatever the
// bytes are, a request the parser accepts carries a version that is a
// version and an integrity that is an integrity, and a request carrying a
// URL is never accepted.
func FuzzHarnessUpdateRequest(f *testing.F) {
	f.Add([]byte(`{"image":"claude-code","version":"2.1.353","integrity":"sha512-` + repeat86("A") + `==","action":"update"}`))
	f.Add([]byte(`{"image":"claude-code","version":"2.1"}`))
	f.Add([]byte(`not json`))
	f.Add([]byte(`{"image":"claude-code","version":"2.1.353","url":"https://evil.example/x.tgz"}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		in, action, err := parseHarnessUpdate(data)
		if err != nil {
			return
		}
		if strings.Contains(string(data), `"url"`) {
			t.Fatalf("a request carrying a url was accepted")
		}
		if action != "update" && action != "rollback" {
			t.Fatalf("action %q is not the action", action)
		}
		if !runner.SemverRe.MatchString(in.Version) {
			t.Fatalf("version %q passed the door unvalidated", in.Version)
		}
		if !runner.IntegrityRe.MatchString(in.Integrity) {
			t.Fatalf("integrity %q passed the door unvalidated", in.Integrity)
		}
	})
}

func repeat86(c string) string {
	out := ""
	for len(out) < 86 {
		out += c
	}
	return out[:86]
}
