package control

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/activity"
)

// activityMiddleware records one event per Control Center API request (ADR-0034).
// It wraps the whole handler chain, so it reads r.Pattern only after the mux has
// dispatched and filled it. It logs only the API (static assets would be pure
// noise), and only the method, the route PATTERN, the status, the duration and
// who - never the body, header, query or cookie, so nothing a request carried can
// leak into the log.
func (s *Server) activityMiddleware(next http.Handler) http.Handler {
	if s.activity == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		ww := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(ww, r)

		pattern := r.Pattern
		if pattern == "" {
			pattern = "unknown route" // an unmatched path is never logged raw
		}
		method := activity.Method(r.Method)
		route := activity.Route(pattern)
		// A successful poll of a known poll route is hidden noise.
		poll := activity.IsCCPoll(route) && ww.status < 400
		s.activity.Add(activity.RequestEvent(method, route, ww.status, time.Since(start), "owner", poll))
	})
}

// statusWriter captures the response status and keeps the response writer's
// streaming ability: it forwards Flush and exposes Unwrap, so http.Flusher and
// http.NewResponseController keep working through it (a live stream must not
// break just because we are watching).
type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.status = http.StatusOK
		w.wrote = true
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() { _ = http.NewResponseController(w.ResponseWriter).Flush() }

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// activityFeed answers GET /api/activity: the events after ?after=<seq>, plus the
// writer's health so the page can say when the log is not being written. Owner
// only - it is registered on the loopback mux and never on the remote one, so a
// paired device gets 403.
func (s *Server) activityFeed(w http.ResponseWriter, r *http.Request) {
	if s.activity == nil {
		writeError(w, http.StatusServiceUnavailable, errString("activity stream unavailable"))
		return
	}
	after, _ := strconv.ParseUint(r.URL.Query().Get("after"), 10, 64)
	withPoll := r.URL.Query().Get("poll") == "1"
	limit := 500
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= 10000 {
		limit = n
	}
	evs := s.activity.Snapshot(after, withPoll, limit)
	if evs == nil {
		evs = []activity.Event{}
	}
	var last uint64
	if n := len(evs); n > 0 {
		last = evs[n-1].Seq
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events":  evs,
		"status":  s.activity.Status(),
		"lastSeq": last,
	})
}

// record adds an event when a stream exists. It is a no-op for a bare test
// server, so callers never guard for nil.
func (s *Server) record(ev activity.Event) {
	if s.activity != nil {
		s.activity.Add(ev)
	}
}

// recordSignIn logs a sign-in by outcome only.
func (s *Server) recordSignIn(ok bool) { s.record(activity.SignInEvent(ok)) }

// recordPairing logs a device pairing/unpairing (the name is neutralised inside).
func (s *Server) recordPairing(name string, paired bool) {
	s.record(activity.PairingEvent(name, paired))
}

// recordSettings logs a settings change. The closed set lives here: an unknown
// keyword records nothing, and no value the owner typed is ever carried (the
// keyword is a Control Center-authored constant, not user input).
func (s *Server) recordSettings(what string) {
	var set activity.Setting
	switch what {
	case "password":
		set = activity.SettingPassword
	case "preferences":
		set = activity.SettingPreferences
	case "providers":
		set = activity.SettingProviders
	case "policies":
		set = activity.SettingPolicies
	case "remote":
		set = activity.SettingRemote
	case "account":
		set = activity.SettingAccount
	case "runner-settings":
		set = activity.SettingRunnerSettings
	default:
		return
	}
	s.record(activity.SettingsEvent(set))
}
