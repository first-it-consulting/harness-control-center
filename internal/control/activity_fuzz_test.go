package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// FuzzActivityWire drives the watcher's validation of one runner wire
// event (ADR-0034 phase 2) with arbitrary bytes. The invariants are the
// promise the watcher makes to everything downstream:
//
//   - a sentence never carries control characters: one act, one line;
//   - a sentence stays short: the fields it can name are bounded;
//   - text that failed its own field check never appears in a sentence:
//     anything carrying the marker that did not pass the check for its
//     field (grammar or closed set) must have made the line bad, or be
//     ignored - never rendered. Printable marker: control characters
//     die in the JSON decoder and would test nothing past it.
func FuzzActivityWire(f *testing.F) {
	seeds := []string{
		`{"seq":1,"kind":"job-state","job":"job-0123456789abcdef","agent":"act-live","from":"queued","to":"running"}`,
		`{"seq":2,"kind":"update","image":"claude-code","version":"2.1.357","state":"building"}`,
		`{"seq":3,"kind":"update","image":"claude-code","phase":"kernel"}`,
		`{"seq":4,"kind":"tool","pkg":"ripgrep"}`,
		`{"seq":5,"kind":"egress","job":"job-0123456789abcdef","agent":"act-live","host":"a.example","target":"host","port":443,"verdict":"denied","rule":"allowlist","count":5}`,
		`{"seq":6,"kind":"egress","job":"job-0123456789abcdef","agent":"act-live","target":"secret","port":443,"verdict":"denied","rule":""}`,
		`{"seq":7,"kind":"egress","job":"job-0123456789abcdef","agent":"act-live","port":443,"verdict":"denied","rule":"over-cap","count":40}`,
		`{"seq":8,"kind":"gate","job":"job-0123456789abcdef","agent":"act-live","verdict":"denied","rule":"timed-out"}`,
		`{"seq":9,"kind":"budget","job":"job-0123456789abcdef","agent":"act-live","percent":95}`,
		`{"seq":10,"kind":"egress","job":"EVILjob","agent":"act-live","host":"a.example","target":"host","port":443,"verdict":"denied","rule":"allowlist"}`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		var w runner.ActivityEvent
		if json.Unmarshal(raw, &w) != nil {
			return
		}
		s := &runSession{name: "fuzz-runner"}
		ev, kind := s.validate(w)
		if kind == lineBad {
			return
		}
		sent := ev.Sentence
		if strings.ContainsAny(sent, "\x00\r\n\x1b\x07") {
			t.Fatalf("control characters in a sentence %q from %s", sent, raw)
		}
		if len(sent) > 512 {
			t.Fatalf("sentence of %d bytes from %s", len(sent), raw)
		}
		// A marker that failed its own field's check must not be shown.
		for _, fld := range []struct {
			name, value string
			ok          bool
		}{
			{"kind", w.Kind, wireKinds[w.Kind]},
			{"job", w.Job, w.Job == "" || jobIDRe.MatchString(w.Job)},
			{"agent", w.Agent, w.Agent == "" || spec.ValidName(w.Agent)},
			{"image", w.Image, imgRe.MatchString(w.Image)},
			{"version", w.Version, w.Version == "" || (len(w.Version) <= maxVersionLen && runner.SemverRe.MatchString(w.Version))},
			{"state", w.State, wireStates[w.State] || updateStats[w.State]},
			{"phase", w.Phase, w.Phase == "" || phaseRe.MatchString(w.Phase)},
			{"pkg", w.Pkg, pkgRe.MatchString(w.Pkg)},
			{"host", w.Host, w.Host == "" || spec.ValidateHostName(w.Host) == nil},
			{"target", w.Target, targets[w.Target] || (w.Target == "" && w.Rule == "over-cap")},
			{"verdict", w.Verdict, verdicts[w.Verdict]},
			{"rule", w.Rule, ruleWordsOK[w.Rule]},
			{"from", w.From, w.From == "" || wireStates[w.From]},
			{"to", w.To, w.To == "" || wireStates[w.To]},
		} {
			if !fld.ok && strings.Contains(strings.ToLower(fld.value), "evil") &&
				strings.Contains(strings.ToLower(sent), "evil") {
				t.Fatalf("unchecked text from field %s appears in sentence %q (line %s)", fld.name, sent, raw)
			}
		}
	})
}
