package activity

import (
	"strings"
	"testing"
)

func TestRequestSentence(t *testing.T) {
	for _, tt := range []struct {
		method string
		route  Route
		status int
		about  About
		want   string
	}{
		{"POST", "POST /api/runs", 201, About{Agent: "demo", Runner: "mac"}, "Started a run: demo on mac."},
		{"POST", "/api/runs", 409, About{}, "Could not start a run (refused as things stand)."},
		{"DELETE", "DELETE /api/devices/{name}", 200, About{Thing: "phone"}, "Removed a device: phone."},
		{"POST", "POST /api/runners/{runner}/kill", 502, About{}, "Could not stop everything on a runner (the other side did not answer)."},
		{"GET", "GET /api/jobs", 200, About{}, "Read /api/jobs."},
		{"GET", "GET /api/jobs", 500, About{}, "Could not read /api/jobs (an error in the Control Center)."},
		{"POST", "POST /api/providers/{name}/models", 502, About{}, "Could not list the models of a connection (the other side did not answer)."},
		{"GET", "unknown route", 404, About{}, "Refused a request (not found)."},
		{"OTHER", "unknown route", 401, About{}, "Refused a request (not signed in)."},
	} {
		if got := RequestEvent(tt.method, tt.route, tt.status, 0, "owner", tt.about, false).Sentence; got != tt.want {
			t.Errorf("%s %s %d: %q, want %q", tt.method, tt.route, tt.status, got, tt.want)
		}
	}
}

// No answer is not a no: a change that got none may have happened, and a read
// simply failed.
func TestNoAnswerToAChangeIsUnknown(t *testing.T) {
	for _, kind := range []ErrKind{Timeout, Unreachable} {
		if got := RunnerCallEvent("mac", "POST", "/v1/jobs", 0, 0, kind, false).Sentence; !strings.Contains(got, "may still have done it") || strings.Contains(got, "failed") {
			t.Errorf("a change with %s says %q", kind, got)
		}
		if got := RunnerCallEvent("mac", "GET", "/v1/jobs", 0, 0, kind, false).Sentence; !strings.Contains(got, "failed") {
			t.Errorf("a read with %s says %q", kind, got)
		}
	}
	if got := RunnerCallEvent("mac", "POST", "/v1/jobs", 409, 0, Refused, false).Sentence; !strings.Contains(got, "failed, it refused") {
		t.Errorf("a refused change says %q", got)
	}
}

// Names go through the same filter as everywhere else, whoever set them.
func TestAboutIsNeutralised(t *testing.T) {
	bad := "a\x1b[31m\nb"
	e := RequestEvent("POST", "/api/runs", 201, 0, "owner", About{Runner: bad, Job: bad, Agent: bad}, false)
	if s := e.Sentence + e.Runner + e.Job + e.Agent; strings.ContainsAny(s, "\x1b\n") {
		t.Errorf("control characters got through: %q", s)
	}
}
