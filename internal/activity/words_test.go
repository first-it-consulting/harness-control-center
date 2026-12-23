package activity

import "testing"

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
		{"GET", "unknown route", 404, About{}, "Could not read unknown route (not found)."},
		{"OTHER", "unknown route", 401, About{}, "Could not OTHER unknown route (not signed in)."},
	} {
		if got := RequestEvent(tt.method, tt.route, tt.status, 0, "owner", tt.about, false).Sentence; got != tt.want {
			t.Errorf("%s %s %d: %q, want %q", tt.method, tt.route, tt.status, got, tt.want)
		}
	}
}
