package runnerd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
	"github.com/first-it-consulting/harness-control-center/internal/plugins"
	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/safetext"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/version"
)

// API routes (all under the Unix socket; there is no TCP listener).
//
//	GET  /v1/info               the runner's target, images, limits and load
//	POST /v1/jobs               submit a harness (YAML body)
//	GET  /v1/jobs               list jobs
//	GET  /v1/jobs/{id}          one job
//	POST /v1/jobs/{id}/cancel   cancel one job
//	GET  /v1/jobs/{id}/console  console log
//	GET  /v1/jobs/{id}/results  the job's results (a sanitized tar archive)
//	GET  /v1/jobs/{id}/session[?after=N]  a live session's events (ADR-0022)
//	POST /v1/jobs/{id}/messages {"text": "..."} to a live session
//	POST /v1/jobs/{id}/end      end a live session with its results
//	POST /v1/schedules          add a harness with a trigger (YAML body)
//	GET  /v1/schedules          list schedules
//	GET  /v1/schedules/{id}     one schedule
//	POST /v1/schedules/{id}/pause
//	POST /v1/schedules/{id}/resume
//	DELETE /v1/schedules/{id}
//	GET  /v1/approvals          requests waiting for a human's decision
//	POST /v1/approvals/{id}     decide: {"approve": true|false}
//	GET  /v1/events[?job=ID]    NDJSON event stream
//	GET  /v1/activity[?after=N&boot=ID]  the runner's own events (ADR-0034)
//	POST /v1/kill               kill switch
//	POST /v1/resume             accept jobs again
//	GET  /v1/plugins            installed plugins and their activity
//	POST /v1/plugins[?confirm=SHA256]  preview a plugin bundle (tar), or install it
//	DELETE /v1/plugins/{name}
//	GET  /v1/plugins/{name}/log the plugin's last run's console
//	GET  /v1/credentials        the credentials it can broker, without secrets
//	POST /v1/mcp/probe          test one MCP server definition (no job)
//	GET  /v1/tools/available    the tool names it can offer (ADR-0026)
//
// Every request counts as contact (runner.Runner.Contact).

// Server serves a runner over a Unix socket.
type Server struct {
	r        *runner.Runner
	stateDir string
	log      *slog.Logger
	http     *http.Server
	mux      *http.ServeMux
	plugins  *plugins.Store
	manager  *plugins.Manager
	// livePricing is the price table the runner wears now (ADR-0030): a
	// pushed table is swapped in whole, without a restart. The file is not
	// the daemon's to write - the privileged side does that - so this is
	// the only place a pushed table lives until the next start reads it
	// back. pricingMu guards livePricing; the settings view reads it.
	livePricing map[string]budget.Price
	pricingMu   sync.Mutex
}

// NewServer returns a server for r. Console logs are read from stateDir
// (see ConsoleFunc).
func NewServer(r *runner.Runner, stateDir string, log *slog.Logger) *Server {
	mux := http.NewServeMux()
	s := &Server{r: r, stateDir: stateDir, log: log, mux: mux}
	mux.HandleFunc("GET /v1/info", s.info)
	mux.HandleFunc("POST /v1/jobs", s.submit)
	mux.HandleFunc("GET /v1/jobs", s.list)
	mux.HandleFunc("GET /v1/jobs/{id}", s.get)
	mux.HandleFunc("POST /v1/jobs/{id}/cancel", s.cancel)
	mux.HandleFunc("GET /v1/jobs/{id}/console", s.console)
	mux.HandleFunc("GET /v1/jobs/{id}/session", s.session)
	mux.HandleFunc("POST /v1/jobs/{id}/messages", s.sendMessage)
	mux.HandleFunc("POST /v1/jobs/{id}/end", s.endSession)
	mux.HandleFunc("POST /v1/jobs/{id}/revoke-approve", s.revokeApprove)
	mux.HandleFunc("GET /v1/jobs/{id}/results", s.results)
	mux.HandleFunc("POST /v1/schedules", s.addSchedule)
	mux.HandleFunc("GET /v1/schedules", s.schedules)
	mux.HandleFunc("GET /v1/schedules/{id}", s.schedule)
	mux.HandleFunc("POST /v1/schedules/{id}/pause", s.scheduleAction)
	mux.HandleFunc("POST /v1/schedules/{id}/resume", s.scheduleAction)
	mux.HandleFunc("DELETE /v1/schedules/{id}", s.scheduleAction)
	mux.HandleFunc("GET /v1/approvals", s.approvals)
	mux.HandleFunc("GET /v1/approvals/decisions", s.approvalDecisions)
	mux.HandleFunc("POST /v1/approvals/{id}", s.decide)
	mux.HandleFunc("GET /v1/tools/available", s.toolsAvailable)
	mux.HandleFunc("POST /v1/mcp/probe", s.mcpProbe)
	mux.HandleFunc("GET /v1/events", s.events)
	mux.HandleFunc("GET /v1/activity", s.activity)
	mux.HandleFunc("POST /v1/harness-update", s.harnessUpdate)
	mux.HandleFunc("GET /v1/images/{image}/kept", s.keptImages)
	mux.HandleFunc("DELETE /v1/images/{image}", s.removeImage)
	mux.HandleFunc("GET /v1/images/{image}/hold", s.imageHold)
	mux.HandleFunc("POST /v1/images/{image}/hold", s.holdImage)
	mux.HandleFunc("DELETE /v1/images/{image}/hold", s.releaseImage)
	mux.HandleFunc("DELETE /v1/images/{image}/kept/{version}", s.deleteKeptImage)
	mux.HandleFunc("POST /v1/kill", s.kill)
	mux.HandleFunc("POST /v1/resume", s.resume)
	s.http = &http.Server{
		// Every request is contact: only people (the hcc CLI, the Control
		// Center) can reach this socket.
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			r.Contact()
			mux.ServeHTTP(w, req)
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		// No WriteTimeout: /v1/events streams for as long as a job runs.
	}
	return s
}

// ConsoleFunc returns a runner.Config.Console that writes size-capped
// logs below stateDir.
func ConsoleFunc(stateDir string, log *slog.Logger) func(string) io.Writer {
	return func(id string) io.Writer {
		c, err := openConsoleLog(stateDir, id)
		if err != nil {
			log.Error("console log unavailable", "job", id, "err", err)
			return io.Discard
		}
		return c
	}
}

// Listen creates the socket so that only this user can connect: its
// directory is 0700 and the socket itself 0600. With group set, members
// of that group may connect as well (0750 and 0660). A stale socket is
// replaced; any other file at that path is an error.
func Listen(path, group string) (net.Listener, error) {
	dirMode, sockMode, gid := os.FileMode(0o700), os.FileMode(0o600), -1
	if group != "" {
		g, err := user.LookupGroup(group)
		if err != nil {
			return nil, fmt.Errorf("runnerd: socket group: %w", err)
		}
		if gid, err = strconv.Atoi(g.Gid); err != nil || gid == 0 {
			return nil, fmt.Errorf("runnerd: socket group %q must be a non-root group", group)
		}
		dirMode, sockMode = 0o750, 0o660
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, err
	}
	if err := setMode(dir, dirMode, gid); err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("runnerd: %s exists and is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := setMode(path, sockMode, gid); err != nil {
		_ = l.Close()
		return nil, err
	}
	return l, nil
}

func setMode(path string, mode os.FileMode, gid int) error {
	if gid >= 0 {
		if err := os.Chown(path, -1, gid); err != nil {
			return fmt.Errorf("runnerd: %w (is the runner user in the socket group?)", err)
		}
	}
	return os.Chmod(path, mode)
}

// Serve serves on l until ctx ends, then stops accepting requests and
// shuts the runner down (stopping every job).
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	errc := make(chan error, 1)
	go func() { errc <- s.http.Serve(l) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Stop the runner first so streaming requests see their jobs end.
	rerr := s.r.Shutdown(sctx)
	herr := s.http.Shutdown(sctx)
	return errors.Join(rerr, herr)
}

func (s *Server) submit(w http.ResponseWriter, req *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, req.Body, spec.MaxDocumentBytes))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, err)
		return
	}
	// A supervisor arrives with the agents it watches; anything else is one
	// harness as before.
	h, agents, err := runner.ParseSubmission(data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var id string
	if h.Spec.Supervise != nil {
		id, err = s.r.SubmitBundle(h, agents)
	} else {
		id, err = s.r.Submit(h)
	}
	switch {
	case errors.Is(err, runner.ErrKilled):
		writeKilled(w, err)
	case errors.Is(err, runner.ErrClosed):
		writeError(w, http.StatusServiceUnavailable, err)
	case err != nil:
		writeError(w, http.StatusBadRequest, err)
	default:
		s.log.Info("job submitted", "job", id, "harness", h.Metadata.Name)
		writeJSON(w, http.StatusCreated, map[string]string{"id": id})
	}
}

func (s *Server) info(w http.ResponseWriter, _ *http.Request) {
	st := s.r.Status()
	st.Version = version.Version
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) addSchedule(w http.ResponseWriter, req *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, req.Body, spec.MaxDocumentBytes))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, err)
		return
	}
	sc, err := s.r.AddSchedule(data)
	switch {
	case errors.Is(err, runner.ErrKilled):
		writeKilled(w, err)
	case errors.Is(err, runner.ErrClosed):
		writeError(w, http.StatusServiceUnavailable, err)
	case err != nil:
		writeError(w, http.StatusBadRequest, err)
	default:
		s.log.Info("schedule added", "schedule", sc.ID, "harness", sc.Harness, "cron", sc.Cron, "maxRuns", sc.MaxRuns)
		writeJSON(w, http.StatusCreated, sc)
	}
}

func (s *Server) schedules(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.r.Schedules())
}

func (s *Server) schedule(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	if err := sandbox.ValidateID(id); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	sc, ok := s.r.GetSchedule(id)
	if !ok {
		writeError(w, http.StatusNotFound, runner.ErrNoSchedule)
		return
	}
	writeJSON(w, http.StatusOK, sc)
}

func (s *Server) scheduleAction(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	if err := sandbox.ValidateID(id); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var err error
	action := "delete"
	switch {
	case req.Method == http.MethodDelete:
		err = s.r.DeleteSchedule(id)
	case strings.HasSuffix(req.URL.Path, "/pause"):
		action, err = "pause", s.r.PauseSchedule(id)
	default:
		action, err = "resume", s.r.ResumeSchedule(id)
	}
	switch {
	case errors.Is(err, runner.ErrNoSchedule):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, runner.ErrKilled):
		writeKilled(w, err)
	case err != nil:
		writeError(w, http.StatusBadRequest, err)
	default:
		s.log.Info("schedule "+action, "schedule", id)
		writeJSON(w, http.StatusOK, map[string]string{"id": id})
	}
}

func (s *Server) approvals(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.r.Approvals())
}

// approvalDecisions answers "who decided this, and what did they say for it".
// It is its own endpoint because GET /v1/approvals means "what is waiting", and
// mixing answered gates into that would make the list mean two things.
func (s *Server) approvalDecisions(w http.ResponseWriter, req *http.Request) {
	job := req.URL.Query().Get("job")
	if job != "" {
		if err := sandbox.ValidateID(job); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, s.r.ApprovalDecisions(job))
}

// revokeApprove takes approving away from a supervisor job, at once and for as
// long as it lives. The gates themselves are untouched: a person can still
// answer them, which is the point of taking it away.
func (s *Server) revokeApprove(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	if err := sandbox.ValidateID(id); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.r.RevokeApprove(id); err != nil {
		if errors.Is(err, runner.ErrNotFound) {
			writeError(w, http.StatusNotFound, err)
			return
		}
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.log.Warn("approving taken away", "job", id)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "approveRevoked": true})
}

func (s *Server) decide(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	if err := sandbox.ValidateID(id); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var body struct {
		Approve *bool `json:"approve"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.Approve == nil {
		writeError(w, http.StatusBadRequest, errors.New(`expected {"approve": true} or {"approve": false}`))
		return
	}
	if err := s.r.Decide(id, *body.Approve); err != nil {
		// Someone answered this gate already. That is not "no such approval":
		// a person who is told the gate does not exist may go looking for a
		// gate that is in fact open, or believe they decided it.
		if errors.Is(err, runner.ErrAlreadyDecided) {
			writeError(w, http.StatusConflict, err)
			return
		}
		writeError(w, http.StatusNotFound, err)
		return
	}
	s.log.Warn("approval decided", "approval", id, "approved", *body.Approve)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "approved": *body.Approve})
}

func (s *Server) list(w http.ResponseWriter, _ *http.Request) {
	jobs := s.r.List()
	// The list wears every job but its prompt: a prompt can be 256 KB
	// (spec.MaxPromptBytes) and every open page polls the job lists every
	// second, so a list carrying one makes every poll megabytes. The
	// record view reads the prompt from the single-job GET, where it
	// belongs; the stored job.json keeps it either way. List answers
	// snapshots, so clearing the copy touches no live job.
	for i := range jobs {
		jobs[i].Prompt = ""
	}
	writeJSON(w, http.StatusOK, jobs)
}

func (s *Server) job(w http.ResponseWriter, req *http.Request) (runner.Job, bool) {
	id := req.PathValue("id")
	if err := sandbox.ValidateID(id); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return runner.Job{}, false
	}
	j, ok := s.r.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, runner.ErrNotFound)
	}
	return j, ok
}

func (s *Server) get(w http.ResponseWriter, req *http.Request) {
	if j, ok := s.job(w, req); ok {
		writeJSON(w, http.StatusOK, j)
	}
}

func (s *Server) cancel(w http.ResponseWriter, req *http.Request) {
	j, ok := s.job(w, req)
	if !ok {
		return
	}
	if err := s.r.Cancel(j.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.log.Info("job cancel requested", "job", j.ID)
	writeJSON(w, http.StatusAccepted, map[string]string{"id": j.ID})
}

func (s *Server) console(w http.ResponseWriter, req *http.Request) {
	j, ok := s.job(w, req)
	if !ok {
		return
	}
	p, err := consolePath(s.stateDir, j.ID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	f, err := os.Open(p) //nolint:gosec // path built from a validated id
	if errors.Is(err, os.ErrNotExist) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		return // not started yet: empty log
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, io.LimitReader(f, MaxConsoleBytes+int64(len(truncatedMarker))))
}

// session serves a live session's events, and the ones that came after
// ?after=<seq> (ADR-0022). It works after the job ended: the conversation
// is what people come back to read.
func (s *Server) session(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	if err := sandbox.ValidateID(id); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var after int64
	if v := req.URL.Query().Get("after"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, errors.New("after must be a sequence number"))
			return
		}
		after = n
	}
	evs, err := s.r.SessionEvents(id, after)
	switch {
	case errors.Is(err, runner.ErrNotSession), errors.Is(err, runner.ErrNotFound):
		writeError(w, http.StatusNotFound, err)
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if evs == nil {
		evs = []runner.SessionEvent{} // a list, never null, for the web view
	}
	writeJSON(w, http.StatusOK, map[string][]runner.SessionEvent{"events": evs})
}

// sendMessage passes a message from a person on to a live session. The
// author is the person using this runner; step 2 adds supervisors.
func (s *Server) sendMessage(w http.ResponseWriter, req *http.Request) {
	id, body, ok := s.sessionBody(w, req)
	if !ok {
		return
	}
	var in struct{ Text string }
	if err := json.Unmarshal(body, &in); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("body must be {\"text\": \"...\"}"))
		return
	}
	switch err := s.r.SendMessage(id, "user", in.Text); {
	case errors.Is(err, runner.ErrNotSession), errors.Is(err, runner.ErrNotFound):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, runner.ErrNotLive):
		writeError(w, http.StatusConflict, err)
	case err != nil: // too long, or nothing the caller can act on
		writeError(w, http.StatusBadRequest, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// endSession ends a live session cleanly: the guest closes the agent and
// the job finishes with its results.
func (s *Server) endSession(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	if err := sandbox.ValidateID(id); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// The body is not read: ending a session takes nothing, and reading
	// up to 1 MiB of it just to throw it away imposed a limit no caller
	// asked for. Whatever arrives goes unread.

	switch err := s.r.EndSession(id); {
	case errors.Is(err, runner.ErrNotSession), errors.Is(err, runner.ErrNotFound):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, runner.ErrNotLive):
		writeError(w, http.StatusConflict, err)
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// sessionBody validates the job id and reads a request body a message may
// carry (the end route needs no body).
func (s *Server) sessionBody(w http.ResponseWriter, req *http.Request) (string, []byte, bool) {
	id := req.PathValue("id")
	if err := sandbox.ValidateID(id); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return "", nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, errors.New("body too large (at most 1 MiB)"))
		return "", nil, false
	}
	return id, body, true
}

// results serves a job's stored results archive. It was re-packed from
// the guest's disk by internal/results, so it is a plain tar of regular
// files and directories; it is still the agent's content.
func (s *Server) results(w http.ResponseWriter, req *http.Request) {
	j, ok := s.job(w, req)
	if !ok {
		return
	}
	p, err := resultsPath(s.stateDir, j.ID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	f, err := os.Open(p) //nolint:gosec // path built from a validated id
	if errors.Is(err, os.ErrNotExist) {
		msg := "job has no results"
		if j.Results != nil && j.Results.Error != "" {
			msg += ": " + j.Results.Error
		} else if !j.State.Terminal() {
			msg += " yet"
		}
		writeError(w, http.StatusNotFound, errors.New(msg))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", `attachment; filename="`+j.ID+`.tar"`)
	_, _ = io.Copy(w, f)
}

// activityStreams counts the open /v1/activity handlers; a test uses it
// to prove a reader that goes away leaves nothing behind.
var activityStreams atomic.Int64

// activity streams the runner's own events as NDJSON (ADR-0034 phase
// 2). The first line names the lifetime {"boot","newest"}; events
// follow from ?after. A boot that differs from the runner's means the
// reader's cursor is from a past lifetime and the answer comes from the
// start; with the boot it knows, an after beyond the newest simply
// waits. Batches hold at most 500 events and the handler reads on until
// a batch comes back empty before waiting, so a full batch never stalls
// a quiet ring. Each batch gets its own write deadline; a reader that
// goes away ends the handler at once, and the stream never renews the
// contact lease beyond the one call every request already makes.
func (s *Server) activity(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	var after uint64
	if a := q.Get("after"); a != "" {
		var err error
		if after, err = strconv.ParseUint(a, 10, 64); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("after must be a number"))
			return
		}
	}
	boot := q.Get("boot")
	if boot != "" && !activityBootQuery.MatchString(boot) {
		writeError(w, http.StatusBadRequest, errors.New("boot must be a boot id"))
		return
	}
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	if err := rc.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return
	}
	if err := enc.Encode(map[string]any{"boot": s.r.ActivityBoot(), "newest": s.r.ActivityNewest()}); err != nil {
		return // the reader is gone
	}
	if err := rc.Flush(); err != nil {
		_ = rc.SetWriteDeadline(time.Time{})
		return // the bytes would not go out
	}
	_ = rc.SetWriteDeadline(time.Time{})
	if boot != "" && boot != s.r.ActivityBoot() {
		after = 0 // the cursor is from a past lifetime: from the start
	}
	activityStreams.Add(1)
	defer activityStreams.Add(-1)
	for {
		events, wake := s.r.ActivityAfter(after, 500)
		if len(events) > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
			var err error
			for _, e := range events {
				if err = enc.Encode(e); err != nil {
					_ = rc.SetWriteDeadline(time.Time{})
					return // the reader is gone
				}
			}
			// The flush is inside the deadline: Encode only fills the
			// server's buffer, so a reader that is connected but never
			// reads must be cut off here, not stand in front of the
			// handler forever - through Shutdown too.
			err = rc.Flush()
			_ = rc.SetWriteDeadline(time.Time{})
			if err != nil {
				return
			}
			after = events[len(events)-1].Seq
			if len(events) == 500 {
				continue // a full batch: read on until one comes back empty
			}
		}
		select {
		case <-req.Context().Done():
			return
		case <-s.r.ActivityStop():
			return
		case <-wake:
		}
	}
}

var activityBootQuery = regexp.MustCompile(`^[0-9a-f]{16}$`)

// events streams events as NDJSON. With ?job=ID it first replays that
// job's events so far, then streams the rest, and ends once the job is
// terminal: a client that connects late still sees every event once.
func (s *Server) events(w http.ResponseWriter, req *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return
	}
	jobID := req.URL.Query().Get("job")
	var (
		history []runner.Event
		ch      <-chan runner.Event
		stop    func()
	)
	if jobID != "" {
		if err := sandbox.ValidateID(jobID); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		var err error
		if history, ch, stop, err = s.r.Watch(jobID, 256); err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
	} else {
		ch, stop = s.r.Subscribe(256)
	}
	defer stop()

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	// send writes one event; it returns false when the stream should end.
	send := func(e runner.Event) bool {
		if err := enc.Encode(e); err != nil {
			return false
		}
		flusher.Flush()
		return jobID == "" || !e.To.Terminal()
	}
	for _, e := range history {
		if !send(e) {
			return
		}
	}
	for {
		select {
		case <-req.Context().Done():
			return
		case e, ok := <-ch:
			if !ok {
				return
			}
			if jobID != "" && e.JobID != jobID {
				continue
			}
			if !send(e) {
				return
			}
		}
	}
}

func (s *Server) kill(w http.ResponseWriter, _ *http.Request) {
	s.r.KillAll()
	s.log.Warn("kill switch engaged")
	writeJSON(w, http.StatusOK, map[string]string{"status": "killed"})
}

func (s *Server) resume(w http.ResponseWriter, _ *http.Request) {
	s.r.Resume()
	s.log.Info("runner resumed")
	writeJSON(w, http.StatusOK, map[string]string{"status": "accepting"})
}

// mcpProbe tests one MCP server definition: the Control Center's
// catalogue holds definitions; the runner is where servers run, so this
// is where they are tested. The server starts in its own sandbox, answers
// initialize and tools/list, and stops again; the answer is its tools and
// its idea of its own name and version.
func (s *Server) mcpProbe(w http.ResponseWriter, req *http.Request) {
	var in struct {
		Server spec.MCPServer `json:"server"`
	}
	dec := json.NewDecoder(io.LimitReader(req.Body, spec.MaxDocumentBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("expected a JSON object with the server definition"))
		return
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, errors.New("one server per probe"))
		return
	}
	ans, err := s.r.ProbeMCPServer(req.Context(), in.Server)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.log.Info("mcp server probed", "server", safetext.LogField(in.Server.Name), "tools", len(ans.Tools))
	writeJSON(w, http.StatusOK, ans)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

// writeKilled answers a request the kill switch refuses, with a code the
// Control Center recognises: the message alone says "resume the runner",
// which means nothing to a person at the Control Center, and the code is
// what turns it into "accept jobs again on the Runners page".
func writeKilled(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error(), "code": CodeKilled})
}
