package control

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/activity"
	"github.com/first-it-consulting/harness-control-center/internal/policy"
	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
	"github.com/first-it-consulting/harness-control-center/internal/safetext"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/version"
)

//go:embed web
var webFS embed.FS

// Go's mime table does not know the web manifest extension, so the file
// server would hand the manifest over as text/plain; the type the
// manifest asks for is what a browser reads its name and icon from.
func init() {
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

// API routes (JSON unless noted; all need a session, see auth):
//
//	GET    /api/session                          whether the session is valid
//	POST   /api/logout
//	GET    /api/runners                          configured runners and their status (?status=false: the list only)
//	GET    /api/runners/{runner}                 one runner and its status
//	POST   /api/runners                          add a runner
//	GET    /api/ssh-hosts                        host aliases from ~/.ssh/config, to suggest
//	PUT    /api/runners/{runner}                 change how a runner is reached, or rename it
//	DELETE /api/runners/{runner}                 remove a runner (from this list only)
//	POST   /api/runners/{runner}/kill            kill switch on one runner
//	GET    /api/runners/{runner}/images/{image}/kept  the images the runner keeps for one harness
//	DELETE /api/runners/{runner}/images/{image}/kept/{version}  free one kept image
//	DELETE /api/runners/{runner}/images/{image}  remove a base that was added
//	POST   /api/runners/{runner}/resume
//	GET    /api/runners/{runner}/install         installation progress
//	POST   /api/runners/{runner}/install         install or update the runner over ssh
//	GET    /api/runner-version                   the version an install or update would put on a server
//	POST   /api/kill                             kill switch on every runner
//	POST   /api/resume                           resume on every runner (?schedules=false: runners only)
//	GET    /api/jobs                             jobs of every runner
//	GET    /api/runners/{runner}/jobs/{id}
//	POST   /api/runners/{runner}/jobs/{id}/cancel
//	POST   /api/runners/{runner}/jobs/{id}/revoke-approve  take approving away from a supervisor
//	GET    /api/runners/{runner}/jobs/{id}/console   console, control characters made visible
//	POST   /api/runners/{runner}/jobs/{id}/download  a ticket for GET /download/{ticket}: the results archive
//	GET    /api/schedules                        schedules of every runner
//	POST   /api/runners/{runner}/schedules/{id}/{action}   pause or resume
//	DELETE /api/runners/{runner}/schedules/{id}
//	GET    /api/approvals                        requests waiting for a decision, on every runner
//	POST   /api/runners/{runner}/approvals/{id}  decide: {"approve": true|false}
//	POST   /api/check                            validate and explain a harness
//	POST   /api/runs                             start a harness, or add it as a schedule if it has a trigger
//	GET    /api/harnesses                        the library
//	GET    /api/harnesses/{name}
//	PUT    /api/harnesses                        save (named by its metadata.name)
//	DELETE /api/harnesses/{name}
//	POST   /api/harness-catalog/{name}/update    update one runner's image to the newest release, roll it back, or rebuild the version it carries: {"runner": name, "action": "update"|"rollback"|"rebuild"}
//	GET    /api/runners/{runner}/credentials     the credentials it can broker, without secrets
//	PUT    /api/runners/{runner}/credentials/{name}   add or change one (the secret is write-only)
//	DELETE /api/runners/{runner}/credentials/{name}
//	GET    /api/credentials                      the Control Center's credentials (never their secrets) and which runners have them
//	PUT    /api/credentials/{name}               add or change one (the secret is write-only)
//	DELETE /api/credentials/{name}
//	POST   /api/credentials/{name}/copy          copy it to a runner now
//	POST   /api/harness/decode                   a harness's YAML as the form's data
//	POST   /api/harness/encode                   the form's data as YAML, checked
//	POST   /api/harness/defaults                 the YAML with every default filled in, line by line
//	GET    /api/harness/limits                   the bounds and defaults the form shows
//	GET    /api/variables                        the variables (not secret) harnesses can be given
//	PUT    /api/variables/{name}                 add or change one
//	DELETE /api/variables/{name}
//	GET    /api/sets                             sets of secrets and variables, a picking aid for harnesses
//	PUT    /api/sets/{name}                      add or change one
//	DELETE /api/sets/{name}
//	GET    /api/policies                         the network policies and which harnesses have each
//	PUT    /api/policies                         replace them (hosts checked like a harness's egress rules)
//	GET    /api/providers                        the model providers and which harnesses use each
//	PUT    /api/providers                        replace them (validated like a harness's spec.model)
//	POST   /api/providers/{name}/models          ask a provider for its models
//	POST   /api/providers/test                   check a connection being edited (its key goes only to its URL)
//	GET    /api/runners/{runner}/settings        its settings and the bounds the UI may set them within
//	PUT    /api/runners/{runner}/settings        change them (written as the file's owner) and restart it
//	GET    /api/local                            the runner on this Mac: what is set up, and the setup's progress
//	POST   /api/local/register                   list the runner that answers on this Mac here, and change nothing else
//	POST   /api/local/setup                      set it up (in the background) and add it here
//	POST   /api/local/stop                       stop its background service
//	GET    /api/preferences                      the owner's display preferences, every field filled, with their rev
//	PUT    /api/preferences                      store them (the rev must be the one the last read answered; 409 when it is not)

// Timeouts for calls to runners.
const (
	runnerTimeout   = 15 * time.Second
	submitTimeout   = 5 * time.Minute // its tools may have to be fetched first
	transferTimeout = 10 * time.Minute
	maxJSONBody     = 2 << 20
)

// Server is the Control Center.
type Server struct {
	cfgPath string
	lib     *Library
	auth    *auth
	pwds    *passwordStore
	log     *slog.Logger
	handler http.Handler
	// activity is the owner-only activity stream (ADR-0034). It records the
	// Control Center's own requests, its sign-ins and settings changes, and its
	// calls to runners. It is nil only in tests that build a bare Server.
	activity *activity.Stream
	// activityRunners watches the runners' own activity streams
	// (ADR-0034 phase 2); nil only when the runner log cannot open.
	activityRunners *runnerEvents
	// anon caps the "not signed in" activity lines (see anonLimiter).
	anon *anonLimiter
	// sshConfig is the user's ssh configuration, read for host suggestions.
	sshConfig string

	// local is the runner on this Mac, which the Control Center can set up.
	local *localRunner
	// installs are remote runner installations started from the UI.
	installs *runnerInstaller

	// dir is the Control Center's own directory: config, library, log.
	dir string
	// stayUp is the "start this Mac with it" agent, on systems where hcc
	// can install one (stayUpOK) and it is reachable (stayUp).
	stayUpOK bool
	stayUp   stayUpService

	mu      sync.Mutex
	cfg     *Config
	clients map[RunnerRef]*runnerd.Client
	// reach remembers whether each runner answered its last call, so the
	// activity log marks a runner down or reachable again once per change
	// instead of once per call (ADR-0034).
	reach map[string]bool

	// started guards the one-time load of the sign-in stores.
	startMu sync.Mutex
	started bool

	// seenMu guards seen: when each runner last answered a status call,
	// in memory only, so a runner that is down now still says when it was
	// last heard from. A restart forgets; nothing on disk carries it.
	seenMu sync.Mutex
	seen   map[string]time.Time

	// pendingMu guards pendingResume: runners a Resume-all could not
	// reach, mapped to whether its Stop-all-paused schedules come back
	// with it. The next time the Control Center talks to one, it accepts
	// jobs again on its own ("they resume when they answer"). In memory
	// only, like the seen map: a restart forgets, and the Runners page
	// still shows what is stopped.
	pendingMu     sync.Mutex
	pendingResume map[string]bool

	// modelsMu serializes the model catalog's reads and writes.
	modelsMu sync.Mutex
	// harnessMu serializes the harness catalogue's load-modify-saves, so
	// two tabs saving different harness budgets cannot lose one another's.
	harnessMu sync.Mutex
	// priceMu guards priceCache: what each provider last listed and the
	// prices it reported with them (ADR-0030). In memory only, like the
	// seen map: a restart forgets and the next listing fills it again.
	priceMu    sync.Mutex
	priceCache map[string]priceCache
	// pushMu keeps one price push running at a time: a save and the
	// heartbeat can ask together, and the second skips itself.
	pushMu sync.Mutex
	// credMu serializes the credential store and copying from it.
	credMu sync.Mutex
	// prefsMu serializes the read-modify-write of preferences.yaml: the
	// revision check and the write happen under it, so two tabs holding
	// different copies cannot store over each other's change.
	prefsMu sync.Mutex
	// mcpMu serializes the MCP catalogue's load-modify-saves. The import
	// takes credMu under it, and nothing takes mcpMu under credMu.
	mcpMu sync.Mutex
	// providerClient asks model providers for their models.
	providerClient *http.Client

	// hub is the remote listener's pairing and device bookkeeping
	// (ADR-0024); remoteMu guards the running listener's state.
	hub *remoteHub
	// cfgMu serializes every read-modify-write of control.yaml. It is
	// a leaf: nothing under it takes the hub's or the server's lock.
	cfgMu       sync.Mutex
	remoteMu    sync.Mutex
	remoteSrv   *http.Server
	remoteAnon  *anonLimiter // its budget of lines nobody signed in to
	remoteAddr  string       // what the listener actually bound
	remoteFP    string       // our CA's fingerprint, "" with the user's certificate
	remoteCAPEM []byte
	remoteHosts []string
}

// NewServer returns a Control Center using the config file at cfgPath and
// the harness library in libDir.
func NewServer(cfgPath, libDir string, log *slog.Logger) (*Server, error) {
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		return nil, err
	}
	s := &Server{cfgPath: cfgPath, dir: filepath.Dir(cfgPath), lib: NewLibrary(libDir), auth: newAuth(), log: log, cfg: cfg, clients: map[RunnerRef]*runnerd.Client{}, reach: map[string]bool{}, local: newLocalRunner(), installs: newRunnerInstaller(), providerClient: newProviderClient()}
	s.pwds = newPasswordStore(s.dir, log)
	// A session change is worth a disk write only when it signs someone
	// in or out; the 30-day slide needs none.
	s.auth.save = s.saveSessions
	s.installs.activeJobs = s.activeJobs
	s.installs.holdImage = s.holdImage
	s.installs.imageHold = s.imageHold
	s.installs.releaseImage = s.releaseImage
	// The library parses through the MCP catalogue: an agent names a
	// server, and what is saved and listed is the document as written,
	// checked as the resolved one.
	s.lib.resolve = s.resolveMCP
	s.hub = newRemoteHub(time.Now, log, s.saveRemoteDevices, s.pairBase)
	s.hub.load(cfg.Remote.Devices)
	if home, err := os.UserHomeDir(); err == nil {
		s.sshConfig = filepath.Join(home, ".ssh", "config")
	}
	s.stayUpOK = SupportsService()
	if s.stayUpOK {
		if svc, err := DefaultService(); err == nil {
			s.stayUp = svc
		}
	}
	// The activity stream lives in the Control Center's own directory. If it
	// cannot start, the Control Center runs without it (never fails a start).
	s.anon = newAnonLimiter()
	if as, err := activity.New(activity.Config{Dir: s.dir}); err != nil {
		log.Warn("activity stream disabled", "err", err)
	} else {
		s.activity = as
		s.activityRunners = newRunnerEvents(s)
	}
	mux := http.NewServeMux()
	static, err := fs.Sub(webFS, "web")
	if err != nil {
		return nil, err
	}
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /api/activity", s.activityFeed)
	mux.HandleFunc("GET /login", s.linkLogin)
	mux.HandleFunc("GET /api/session", s.session)
	mux.HandleFunc("POST /api/logout", s.logout)
	// Password sign-in. The sign-in page's two routes (/api/signin,
	// /api/signin/state) live OUTSIDE the guard - a page without a
	// session must reach them - and are composed in below. The rest of
	// the sign-in API needs a session, as every call does.
	mux.HandleFunc("POST /api/signout", s.signout)
	mux.HandleFunc("POST /api/signout-all", s.signoutAll)
	mux.HandleFunc("GET /api/sessions", s.sessionsList)
	mux.HandleFunc("DELETE /api/sessions/{id}", s.sessionsDelete)
	mux.HandleFunc("POST /api/password", s.setPassword)
	mux.HandleFunc("GET /api/runners", s.runners)
	mux.HandleFunc("POST /api/runners", s.addRunner)
	mux.HandleFunc("GET /api/runners/{runner}", s.oneRunner)
	mux.HandleFunc("PUT /api/runners/{runner}", s.updateRunner)
	mux.HandleFunc("GET /api/ssh-hosts", s.sshHosts)
	mux.HandleFunc("DELETE /api/runners/{runner}", s.removeRunner)
	mux.HandleFunc("POST /api/runners/{runner}/kill", s.killRunner)
	mux.HandleFunc("POST /api/runners/{runner}/resume", s.resumeRunner)
	mux.HandleFunc("GET /api/runners/{runner}/install", s.runnerInstallState)
	mux.HandleFunc("POST /api/runners/{runner}/install", s.startRunnerInstall)
	mux.HandleFunc("GET /api/runner-version", s.runnerVersion)
	mux.HandleFunc("GET /api/version", s.version)
	mux.HandleFunc("GET /api/account", s.accountGet)
	mux.HandleFunc("PUT /api/account", s.accountSet)
	mux.HandleFunc("GET /api/preferences", s.preferencesGet)
	mux.HandleFunc("PUT /api/preferences", s.preferencesSet)
	mux.HandleFunc("POST /api/kill", s.killAll)
	mux.HandleFunc("POST /api/resume", s.resumeAll)
	mux.HandleFunc("GET /api/jobs", s.jobs)
	mux.HandleFunc("GET /api/agents", s.agents)
	mux.HandleFunc("GET /api/runners/{runner}/jobs/{id}", s.job)
	mux.HandleFunc("POST /api/runners/{runner}/jobs/{id}/cancel", s.cancel)
	mux.HandleFunc("POST /api/runners/{runner}/jobs/{id}/revoke-approve", s.revokeApprove)
	mux.HandleFunc("GET /api/runners/{runner}/jobs/{id}/console", s.console)
	mux.HandleFunc("POST /api/runners/{runner}/jobs/{id}/download", s.download)
	mux.HandleFunc("GET /api/runners/{runner}/jobs/{id}/session", s.sessionEvents)
	mux.HandleFunc("POST /api/runners/{runner}/jobs/{id}/messages", s.sendMessage)
	mux.HandleFunc("POST /api/runners/{runner}/jobs/{id}/end", s.endSession)
	mux.HandleFunc("GET /download/{ticket}", s.results)
	mux.HandleFunc("GET /api/schedules", s.schedules)
	mux.HandleFunc("POST /api/runners/{runner}/schedules/{id}/{action}", s.scheduleAction)
	mux.HandleFunc("DELETE /api/runners/{runner}/schedules/{id}", s.scheduleAction)
	mux.HandleFunc("GET /api/approvals", s.approvals)
	mux.HandleFunc("GET /api/approvals/decisions", s.decisions)
	mux.HandleFunc("POST /api/runners/{runner}/approvals/{id}", s.decide)
	mux.HandleFunc("POST /api/check", s.check)
	mux.HandleFunc("POST /api/runs", s.run)
	mux.HandleFunc("GET /api/harnesses", s.harnesses)
	mux.HandleFunc("GET /api/harnesses/{name}", s.harness)
	mux.HandleFunc("PUT /api/harnesses", s.saveHarness)
	mux.HandleFunc("DELETE /api/harnesses/{name}", s.deleteHarness)
	// The npm registry's newest release of a harness runtime, cached for a
	// quarter of an hour: the Versions tab's "newest release" line.
	mux.HandleFunc("GET /api/harness-registry/{name}", s.harnessRegistry)
	// The harness catalogue (harnesses.yaml): per-harness defaults such as
	// the thinking budget. Distinct from /api/harnesses, the agent library.
	mux.HandleFunc("GET /api/harness-catalog", s.harnessCatalogGet)
	mux.HandleFunc("PUT /api/harness-catalog/{name}", s.harnessCatalogPut)
	mux.HandleFunc("POST /api/harness-catalog/{name}/update", s.harnessCatalogUpdate)
	mux.HandleFunc("GET /api/runners/{runner}/images/{image}/kept", s.runnerKeptImages)
	mux.HandleFunc("DELETE /api/runners/{runner}/images/{image}/kept/{version}", s.runnerDeleteKeptImage)
	mux.HandleFunc("DELETE /api/runners/{runner}/images/{image}", s.runnerRemoveImage)
	mux.HandleFunc("GET /api/runners/{runner}/credentials", s.credentialList)
	mux.HandleFunc("GET /api/runners/{runner}/tools/available", s.toolsAvailable)
	mux.HandleFunc("PUT /api/runners/{runner}/credentials/{name}", s.credentialSet)
	mux.HandleFunc("DELETE /api/runners/{runner}/credentials/{name}", s.credentialRemove)
	mux.HandleFunc("GET /api/credentials", s.credentialsList)
	mux.HandleFunc("PUT /api/credentials/{name}", s.credentialStore)
	mux.HandleFunc("DELETE /api/credentials/{name}", s.credentialDelete)
	mux.HandleFunc("POST /api/credentials/{name}/copy", s.credentialCopy)
	mux.HandleFunc("GET /api/mcp-servers", s.mcpServersList)
	mux.HandleFunc("GET /api/mcp-servers/{name}", s.mcpServerGet)
	mux.HandleFunc("PUT /api/mcp-servers/{name}", s.mcpServerPut)
	mux.HandleFunc("DELETE /api/mcp-servers/{name}", s.mcpServerDelete)
	mux.HandleFunc("POST /api/mcp-servers/import", s.mcpServersImport)
	mux.HandleFunc("POST /api/mcp-servers/{name}/test", s.mcpServerTest)
	mux.HandleFunc("POST /api/harness/decode", s.harnessDecode)
	mux.HandleFunc("POST /api/harness/encode", s.harnessEncode)
	mux.HandleFunc("POST /api/harness/defaults", s.harnessDefaults)
	mux.HandleFunc("GET /api/harness/limits", s.harnessLimits)
	mux.HandleFunc("GET /api/variables", s.variablesGet)
	mux.HandleFunc("PUT /api/variables/{name}", s.variablePut)
	mux.HandleFunc("DELETE /api/variables/{name}", s.variableDelete)
	mux.HandleFunc("GET /api/sets", s.setsGet)
	mux.HandleFunc("PUT /api/sets/{name}", s.setPut)
	mux.HandleFunc("DELETE /api/sets/{name}", s.setDelete)
	mux.HandleFunc("GET /api/policies", s.policiesGet)
	mux.HandleFunc("PUT /api/policies", s.policiesPut)
	mux.HandleFunc("GET /api/providers", s.providersGet)
	mux.HandleFunc("PUT /api/providers", s.providersPut)
	mux.HandleFunc("POST /api/providers/{name}/models", s.providerModels)
	mux.HandleFunc("POST /api/providers/test", s.providerTest)
	mux.HandleFunc("GET /api/runners/{runner}/settings", s.settingsGet)
	mux.HandleFunc("PUT /api/runners/{runner}/settings", s.settingsSet)
	mux.HandleFunc("GET /api/local", s.localState)
	mux.HandleFunc("GET /api/service", s.serviceState)
	mux.HandleFunc("POST /api/service", s.serviceSet)
	mux.HandleFunc("GET /api/remote", s.remoteGet)
	mux.HandleFunc("PUT /api/remote", s.remotePut)
	mux.HandleFunc("POST /api/remote/paircode", s.paircode)
	mux.HandleFunc("GET /api/remote/ca.pem", s.remoteCA)
	mux.HandleFunc("GET /api/devices", s.devicesGet)
	mux.HandleFunc("DELETE /api/devices/{name}", s.deviceDelete)
	mux.HandleFunc("POST /api/local/register", s.localRegister)
	mux.HandleFunc("POST /api/local/setup", s.localSetup)
	mux.HandleFunc("POST /api/local/stop", s.localStop)
	// The sign-in page's two routes live outside the guard; everything
	// else behind it. The activity middleware wraps the whole thing so it
	// sees every request that reached a route (and reads r.Pattern, which
	// the mux fills during dispatch, once the handler is done).
	s.handler = s.activityMiddleware(s.auth.route(mux, map[string]http.Handler{
		"POST /api/signin":      s.auth.public(s.signin),
		"GET /api/signin/state": s.auth.public(s.signinState),
	}))
	return s, nil
}

// version answers GET /api/version with the Control Center's own build
// version, so the badge beside the brand says what is running without a
// build having to remember to update it. A build number is not a secret.
func (s *Server) version(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"version": version.Version})
}

// ListenLoopback listens on addr, which must be a loopback IP and port:
// the Control Center is never reachable from the network (use ssh -L to
// reach it from elsewhere).
func ListenLoopback(addr string) (net.Listener, error) {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return nil, fmt.Errorf("listen address %q must be an IP and port, e.g. 127.0.0.1:7878", addr)
	}
	if !ap.Addr().IsLoopback() {
		return nil, fmt.Errorf("listen address %s is not a loopback address; the Control Center only listens locally", addr)
	}
	return net.Listen("tcp", addr)
}

// LoginURL is the URL that opens a session; it carries the secret login
// token, so it is shown only to the user who started the server.
func (s *Server) LoginURL(l net.Listener) string {
	return "http://" + l.Addr().String() + "/login?token=" + s.auth.loginToken
}

// Serve serves on l (from ListenLoopback) until ctx ends.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	ap, err := netip.ParseAddrPort(l.Addr().String())
	if err != nil {
		return err
	}
	port := strconv.Itoa(int(ap.Port()))
	hosts := []string{l.Addr().String(), "localhost:" + port}
	s.auth.setHosts(hosts)
	s.startOnce()
	if s.activityRunners != nil {
		// The watchers start serving, not building: a Server that never
		// serves opens no connections to any runner.
		s.activityRunners.start()
	}
	srv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		// No WriteTimeout: results downloads can be large.
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(l) }()
	go s.heartbeat(ctx)
	go s.rollAnon(ctx)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = srv.Shutdown(sctx)
	s.remoteStop() // the remote face goes with the rest of it
	if s.activity != nil {
		if s.activityRunners != nil {
			s.activityRunners.Close() // end the watchers, flush their log and cursors
		}
		_ = s.activity.Close() // flush the activity log before we go
	}
	return err
}

// HeartbeatInterval is how often a running Control Center contacts every
// runner, so runners keep their schedules active (runner.Contact).
const HeartbeatInterval = 5 * time.Minute

// heartbeat contacts every runner now and then every HeartbeatInterval
// until ctx ends. A runner it cannot reach is logged, nothing else.
func (s *Server) heartbeat(ctx context.Context) {
	tick := time.NewTicker(HeartbeatInterval)
	defer tick.Stop()
	for {
		for _, v := range s.eachRunner(ctx, func(ctx context.Context, c *runnerd.Client, _ RunnerRef) error {
			_, err := c.Info(ctx)
			return err
		}) {
			if v.Error != "" {
				s.log.Warn("runner not reached", "runner", v.Name, "err", v.Error)
			}
		}
		// The beat is also where a runner meets the price table again:
		// one that was busy or off when it last changed wears it now
		// (ADR-0030). Runners that already wear it are skipped.
		s.pushPrices(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// ServeHTTP implements http.Handler (for tests).
// ServeHTTP answers one request. The first one loads what the last
// start left on disk (the password and the sessions), so a restart
// keeps everyone signed in - and a server that is only built in a test
// and served through this stays honest about the disk state too.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.startOnce()
	s.handler.ServeHTTP(w, r)
}

// startOnce loads the sign-in stores exactly once.
func (s *Server) startOnce() {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.started {
		return
	}
	s.started = true
	if err := s.pwds.load(); err != nil {
		s.log.Error("the sign-in store could not be read: fix or remove it", "error", err)
	}
	if err := s.loadSessions(); err != nil {
		s.log.Error("the session store could not be read: fix or remove it", "error", err)
	}
}

// linkLogin is the escape hatch: the printed link signs in without a
// password. The session it makes is marked as coming from the link, so
// it can set a first (or forgotten) password without the old one. It
// leaves the other browsers' sessions alone - a link open is a plain
// navigation, and "sign out everywhere" is the explicit tool.
func (s *Server) linkLogin(w http.ResponseWriter, r *http.Request) {
	id, ok := s.auth.login(r.URL.Query().Get("token"))
	if !ok {
		http.Error(w, "invalid login link: use the one \"hcc control serve\" printed", http.StatusForbidden)
		return
	}
	// Away from the URL with the login token in it. The session goes in
	// the fragment: the page takes it from there, and fragments are never
	// sent to a server.
	http.Redirect(w, r, "/#session="+id, http.StatusSeeOther)
}

// session answers the page: the guard checked the session, and
// viaLink says whether it came from the login link - the page asks a
// link session to choose a first password when none is set yet.
func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"valid": true, "viaLink": s.auth.sessionFromLink(r)})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.auth.logout(r)
	writeJSON(w, http.StatusOK, map[string]string{})
}

// --- runners ---

func (s *Server) config() *Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := *s.cfg
	c.Runners = append([]RunnerRef(nil), s.cfg.Runners...)
	return &c
}

// client returns the (cached) client for a configured runner.
func (s *Server) client(name string) (*runnerd.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ref, ok := s.cfg.Runner(name)
	if !ok {
		return nil, errNotFound("no runner called " + name)
	}
	if c, ok := s.clients[ref]; ok {
		return c, nil
	}
	c, err := ref.client()
	if err != nil {
		return nil, err
	}
	// Every call this client makes lands in the activity log, named by the
	// runner's configured name (ADR-0034).
	c.SetObserver(ref.Name, s.reportRunnerCall)
	s.clients[ref] = c
	return c, nil
}

type notFound string

func (e notFound) Error() string { return string(e) }

func errNotFound(msg string) error { return notFound(msg) }

// RunnerView is a runner as the UI shows it.
type RunnerView struct {
	RunnerRef
	Status  *runner.Status       `json:"status,omitempty"`
	Plugins []runnerd.PluginView `json:"plugins,omitempty"`
	Error   string               `json:"error,omitempty"`
	// Installing is set while this Control Center installs or updates
	// the runner (its card says so and shows the progress).
	Installing *installProgress `json:"installing,omitempty"`
	// LocalUpdate is set on the Mac's own runner when it runs another
	// version than this Control Center: the version an update brings.
	LocalUpdate string `json:"localUpdate,omitempty"`
	// LastContact is when this runner last answered a status call, kept
	// in memory so a runner that is down now still says when it was last
	// heard from; nil for one this Control Center has never heard from.
	// In memory only: a restart forgets, and no file carries it.
	LastContact *time.Time `json:"lastContact,omitempty"`
}

// markSeen remembers that a runner answered its status just now. The
// memory is in memory only: a restart forgets, and that is the point -
// nothing on disk carries a runner's last word.
func (s *Server) markSeen(name string) {
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	if s.seen == nil {
		s.seen = map[string]time.Time{}
	}
	s.seen[name] = time.Now()
}

// lastSeen is when a runner last answered a status call, or nil for one
// this Control Center has never heard from since it started.
func (s *Server) lastSeen(name string) *time.Time {
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	if t, ok := s.seen[name]; ok {
		return &t
	}
	return nil
}

// fillLocal sets what only the Mac's own runner's card shows.
func (s *Server) fillLocal(v *RunnerView) {
	l := s.local
	if l == nil || l.socket == "" || v.Socket != l.socket {
		return
	}
	if p := l.localProgress(); p != nil {
		v.Installing = p
	}
	if v.Status != nil && versioned(l.version) && v.Status.Version != l.version {
		v.LocalUpdate = l.version
	}
}

// eachRunner calls fn for every configured runner concurrently.
func (s *Server) eachRunner(ctx context.Context, fn func(ctx context.Context, c *runnerd.Client, ref RunnerRef) error) []RunnerView {
	cfg := s.config()
	out := make([]RunnerView, len(cfg.Runners))
	var wg sync.WaitGroup
	for i, ref := range cfg.Runners {
		out[i].RunnerRef = ref
		wg.Go(func() {
			c, err := s.client(ref.Name)
			if err == nil {
				rctx, cancel := context.WithTimeout(ctx, runnerTimeout)
				err = fn(rctx, c, ref)
				cancel()
			}
			if err == nil {
				// A runner a Resume-all could not reach accepts jobs
				// again now that it answers. Its own deadline: the
				// request's may already be spent, and the retry is
				// worth finishing.
				pctx, pcancel := context.WithTimeout(context.WithoutCancel(ctx), runnerTimeout)
				s.retryPendingResume(pctx, c, ref)
				pcancel()
			}
			if err != nil {
				out[i].Error = safetext.String(err.Error())
			}
		})
	}
	wg.Wait()
	return out
}

// runners lists the runners with their status; with ?status=false only
// the list, without asking any runner.
func (s *Server) runners(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("status") == "false" {
		cfg := s.config()
		views := make([]RunnerView, len(cfg.Runners))
		for i, ref := range cfg.Runners {
			views[i].RunnerRef = ref
			views[i].LastContact = s.lastSeen(ref.Name)
			// The Control Center's own knowledge, no runner is asked: a page
			// opened during an update has to know that one is going on.
			views[i].Installing = s.installing(ref.Name)
		}
		writeJSON(w, http.StatusOK, views)
		return
	}
	var mu sync.Mutex
	got := map[string]RunnerView{}
	views := s.eachRunner(r.Context(), func(ctx context.Context, c *runnerd.Client, ref RunnerRef) error {
		v, err := runnerStatus(ctx, c)
		if err == nil {
			s.markSeen(ref.Name)
		}
		mu.Lock()
		got[ref.Name] = v
		mu.Unlock()
		return err
	})
	for i := range views {
		views[i].Status, views[i].Plugins = got[views[i].Name].Status, got[views[i].Name].Plugins
		views[i].Installing = s.installing(views[i].Name)
		s.fillUpdate(&views[i])
		views[i].LastContact = s.lastSeen(views[i].Name)
		s.fillLocal(&views[i])
	}
	writeJSON(w, http.StatusOK, views)
}

// oneRunner is one runner with its status, so a page can show each
// runner as soon as it answers.
func (s *Server) oneRunner(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("runner")
	ref, ok := s.config().Runner(name)
	if !ok {
		writeError(w, http.StatusNotFound, errNotFound("no runner called "+name))
		return
	}
	v := RunnerView{RunnerRef: ref, Installing: s.installing(name)}
	c, err := s.client(name)
	if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), runnerTimeout)
		defer cancel()
		var st RunnerView
		st, err = runnerStatus(ctx, c)
		if err == nil {
			s.markSeen(name)
		}
		v.Status, v.Plugins = st.Status, st.Plugins
	}
	if err != nil {
		v.Error = safetext.String(err.Error())
	}
	v.LastContact = s.lastSeen(name)
	s.fillUpdate(&v)
	s.fillLocal(&v)
	writeJSON(w, http.StatusOK, v)
}

// runnerStatus asks a runner for its status and plugins.
func runnerStatus(ctx context.Context, c *runnerd.Client) (RunnerView, error) {
	st, err := c.Info(ctx)
	if err != nil {
		return RunnerView{}, err
	}
	pl, perr := c.Plugins(ctx) // an older runner has none
	if perr != nil {
		pl = nil
	}
	return RunnerView{Status: &st, Plugins: pl}, nil
}

// runnerConfig is the config a runner change writes: the runners it was
// given, and everything else exactly as the file holds it. The remote
// listener's address and the device list live in this same file, and the
// device list is written by the hub behind this server's back, so the file
// - not the copy in memory - is what a runner save must keep. A runner
// joining, changing or leaving must not take a paired phone with it.
func (s *Server) runnerConfig(runners []RunnerRef) *Config {
	next := &Config{Runners: runners}
	if onDisk, err := LoadConfig(s.cfgPath); err == nil {
		next.Remote = onDisk.Remote
	} else {
		next.Remote = s.cfg.Remote
	}
	return next
}

func (s *Server) addRunner(w http.ResponseWriter, r *http.Request) {
	var ref RunnerRef
	if !readJSON(w, r, &ref) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.cfg.Runner(ref.Name); exists {
		writeError(w, http.StatusConflict, fmt.Errorf("a runner called %s exists already", ref.Name))
		return
	}
	next := s.runnerConfig(append(append([]RunnerRef(nil), s.cfg.Runners...), ref))
	if err := SaveConfig(s.cfgPath, next); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.cfg = next
	s.log.Info("runner added", "runner", ref.Name, "ssh", ref.SSH, "socket", ref.Socket)
	// A runner that joins wears the price table from its first contact
	// (ADR-0030), in the background: adding answers before it does.
	s.pushPricesLater()
	writeJSON(w, http.StatusCreated, ref)
}

func (s *Server) sshHosts(w http.ResponseWriter, _ *http.Request) {
	hosts := []string{}
	if s.sshConfig != "" {
		hosts = append(hosts, SSHHosts(s.sshConfig)...)
	}
	writeJSON(w, http.StatusOK, map[string][]string{"hosts": hosts})
}

// updateRunner replaces a runner's entry, keeping its place in the list.
// It only changes how this Control Center reaches the runner (and what it
// calls it here); the runner itself and its target name are unchanged.
func (s *Server) updateRunner(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("runner")
	var ref RunnerRef
	if !readJSON(w, r, &ref) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.cfg.Runners, func(r RunnerRef) bool { return r.Name == name })
	if i < 0 {
		writeError(w, http.StatusNotFound, errNotFound("no runner called "+name))
		return
	}
	if _, exists := s.cfg.Runner(ref.Name); exists && ref.Name != name {
		writeError(w, http.StatusConflict, fmt.Errorf("a runner called %s exists already", ref.Name))
		return
	}
	next := s.runnerConfig(append([]RunnerRef(nil), s.cfg.Runners...))
	next.Runners[i] = ref
	if err := SaveConfig(s.cfgPath, next); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.cfg = next
	s.log.Info("runner changed", "runner", name, "name", ref.Name, "ssh", ref.SSH, "socket", ref.Socket)
	writeJSON(w, http.StatusOK, ref)
}

func (s *Server) removeRunner(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("runner")
	s.mu.Lock()
	defer s.mu.Unlock()
	var kept []RunnerRef
	for _, ref := range s.cfg.Runners {
		if ref.Name != name {
			kept = append(kept, ref)
		}
	}
	next := s.runnerConfig(kept)
	if len(next.Runners) == len(s.cfg.Runners) {
		writeError(w, http.StatusNotFound, errNotFound("no runner called "+name))
		return
	}
	if err := SaveConfig(s.cfgPath, next); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.cfg = next
	s.log.Info("runner removed", "runner", name)
	writeJSON(w, http.StatusOK, map[string]string{})
}

func (s *Server) killRunner(w http.ResponseWriter, r *http.Request) {
	s.withRunner(w, r, func(ctx context.Context, c *runnerd.Client) (any, error) {
		s.log.Warn("kill switch", "runner", r.PathValue("runner"))
		return map[string]string{}, c.KillAll(ctx)
	})
}

func (s *Server) resumeRunner(w http.ResponseWriter, r *http.Request) {
	s.withRunner(w, r, func(ctx context.Context, c *runnerd.Client) (any, error) {
		s.log.Info("resume", "runner", r.PathValue("runner"))
		return map[string]string{}, c.Resume(ctx)
	})
}

// killAll engages every runner's kill switch at once and reports which
// could not be reached: those are still running.
func (s *Server) killAll(w http.ResponseWriter, r *http.Request) {
	s.log.Warn("kill switch on every runner")
	views := s.eachRunner(r.Context(), func(ctx context.Context, c *runnerd.Client, _ RunnerRef) error {
		return c.KillAll(ctx)
	})
	writeJSON(w, http.StatusOK, views)
}

// resumeAllView is one runner's answer to a Resume-all.
type resumeAllView struct {
	Runner string `json:"runner"`
	// Schedules is how many schedules Stop all had paused on this runner
	// were brought back (0 when the runner was not asked to, or had none).
	Schedules int `json:"schedules"`
	// Error is why this runner could not be reached or resumed; the
	// Control Center remembers it and resumes it the next time it answers.
	Error string `json:"error,omitempty"`
}

// resumeAll releases the kill switch on every runner and, unless asked
// not to (?schedules=false), brings back the schedules Stop all paused:
// exactly the ones the runner marked, never a hand pause. A runner that
// could not be reached is remembered and accepts jobs the next time the
// Control Center talks to it. One click, every runner in parallel.
func (s *Server) resumeAll(w http.ResponseWriter, r *http.Request) {
	withSchedules := r.URL.Query().Get("schedules") != "false"
	s.log.Info("resume on every runner", "schedules", withSchedules)
	var mu sync.Mutex
	counts := map[string]int{}
	views := s.eachRunner(r.Context(), func(ctx context.Context, c *runnerd.Client, ref RunnerRef) error {
		n, err := resumeOne(ctx, c, withSchedules)
		mu.Lock()
		counts[ref.Name] = n
		mu.Unlock()
		return err
	})
	out := make([]resumeAllView, len(views))
	for i, v := range views {
		out[i] = resumeAllView{Runner: v.Name, Schedules: counts[v.Name], Error: v.Error}
		if v.Error != "" {
			s.rememberPendingResume(v.Name, withSchedules)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// resumeOne releases one runner's kill switch and, when withSchedules,
// resumes the schedules Stop all paused on it. The runner comes first:
// the runner refuses a schedule resume while its kill switch is engaged.
// It returns how many schedules it brought back.
func resumeOne(ctx context.Context, c *runnerd.Client, withSchedules bool) (int, error) {
	if err := c.Resume(ctx); err != nil {
		return 0, err
	}
	if !withSchedules {
		return 0, nil
	}
	scheds, err := c.Schedules(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, sc := range scheds {
		if sc.PausedBy == runner.PausedByStopAll && sc.State == runner.SchedulePaused {
			if err := c.ScheduleAction(ctx, sc.ID, "resume"); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

// rememberPendingResume marks a runner a Resume-all could not reach: it
// accepts jobs again the next time the Control Center talks to it.
func (s *Server) rememberPendingResume(name string, withSchedules bool) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	if s.pendingResume == nil {
		s.pendingResume = map[string]bool{}
	}
	s.pendingResume[name] = withSchedules
}

// retryPendingResume brings back a runner a Resume-all could not reach,
// the next time it answers ("they resume when they answer"). It runs
// inside eachRunner after a call to the runner succeeded. A failure here
// keeps it pending: the next answer tries again.
func (s *Server) retryPendingResume(ctx context.Context, c *runnerd.Client, ref RunnerRef) {
	s.pendingMu.Lock()
	withSchedules, ok := s.pendingResume[ref.Name]
	s.pendingMu.Unlock()
	if !ok {
		return
	}
	if _, err := resumeOne(ctx, c, withSchedules); err != nil {
		s.log.Warn("a pending resume did not take", "runner", ref.Name, "err", err)
		return
	}
	s.pendingMu.Lock()
	delete(s.pendingResume, ref.Name)
	s.pendingMu.Unlock()
	s.log.Info("a runner Resume-all could not reach accepted jobs again", "runner", ref.Name)
}

// withRunner runs fn against the request's runner and writes its result.
func (s *Server) withRunner(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, c *runnerd.Client) (any, error)) {
	c, err := s.client(r.PathValue("runner"))
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), runnerTimeout)
	defer cancel()
	v, err := fn(ctx, c)
	if err != nil {
		writeError(w, statusFor(err), userErr(err, r.PathValue("runner")))
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// --- jobs ---

// JobView is a job and the runner it belongs to.
type JobView struct {
	Runner string `json:"runner"`
	runner.Job
}

func (s *Server) jobs(w http.ResponseWriter, r *http.Request) {
	var mu sync.Mutex
	var jobs []JobView
	views := s.eachRunner(r.Context(), func(ctx context.Context, c *runnerd.Client, ref RunnerRef) error {
		list, err := c.List(ctx)
		mu.Lock()
		for _, j := range list {
			jobs = append(jobs, JobView{Runner: ref.Name, Job: j})
		}
		mu.Unlock()
		return err
	})
	errs := map[string]string{}
	for _, v := range views {
		if v.Error != "" {
			errs[v.Name] = v.Error
		}
	}
	// Newest first.
	sortJobs(jobs)
	if jobs == nil {
		jobs = []JobView{}
	}
	// The lists wear every job but its prompt: a prompt can be 256 KB
	// (spec.MaxPromptBytes) and every open page polls the job lists every
	// second. The record view reads the prompt from the single-job GET,
	// where it belongs; the runner's stored job.json keeps it either way.
	for i := range jobs {
		jobs[i].Prompt = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs, "errors": errs})
}

func jobID(r *http.Request) (string, error) {
	id := r.PathValue("id")
	return id, sandbox.ValidateID(id)
}

func (s *Server) job(w http.ResponseWriter, r *http.Request) {
	s.withRunner(w, r, func(ctx context.Context, c *runnerd.Client) (any, error) {
		id, err := jobID(r)
		if err != nil {
			return nil, err
		}
		j, err := c.Get(ctx, id)
		return JobView{Runner: r.PathValue("runner"), Job: j}, err
	})
}

func (s *Server) cancel(w http.ResponseWriter, r *http.Request) {
	s.withRunner(w, r, func(ctx context.Context, c *runnerd.Client) (any, error) {
		id, err := jobID(r)
		if err != nil {
			return nil, err
		}
		s.log.Info("cancel", "runner", r.PathValue("runner"), "job", id)
		return map[string]string{}, c.Cancel(ctx, id)
	})
}

// revokeApprove takes approving away from a supervisor job, for as long as
// that job lives; the gate itself stays, because a person can still answer
// it. That is the point of taking it away.
func (s *Server) revokeApprove(w http.ResponseWriter, r *http.Request) {
	s.withRunner(w, r, func(ctx context.Context, c *runnerd.Client) (any, error) {
		id, err := jobID(r)
		if err != nil {
			return nil, err
		}
		s.log.Info("approve revoked", "runner", r.PathValue("runner"), "job", id)
		return map[string]string{}, c.RevokeApprove(ctx, id)
	})
}

// console returns the console log with control characters made visible:
// it is the agent's output.
func (s *Server) console(w http.ResponseWriter, r *http.Request) {
	s.withRunner(w, r, func(ctx context.Context, c *runnerd.Client) (any, error) {
		id, err := jobID(r)
		if err != nil {
			return nil, err
		}
		var b strings.Builder
		if err := c.Console(ctx, id, &b); err != nil {
			return nil, err
		}
		return map[string]string{"text": safetext.String(b.String())}, nil
	})
}

// sessionEvents returns a live session's conversation (ADR-0022), the
// events after ?after=<seq> so a viewer can poll for what is new. The text
// is written by an agent and by whoever sent a message, so every line goes
// through safetext before it reaches the browser. It keeps working after
// the job ended: that is when people come back to read what happened.
func (s *Server) sessionEvents(w http.ResponseWriter, r *http.Request) {
	s.withRunner(w, r, func(ctx context.Context, c *runnerd.Client) (any, error) {
		id, err := jobID(r)
		if err != nil {
			return nil, err
		}
		var after int64
		if v := r.URL.Query().Get("after"); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 0 {
				return nil, errString("after must be a sequence number")
			}
			after = n
		}
		evs, err := c.Session(ctx, id, after)
		if err != nil {
			return nil, err
		}
		for i := range evs {
			evs[i].Text = safetext.String(evs[i].Text)
		}
		if evs == nil {
			evs = []runner.SessionEvent{} // always a list, for the web view
		}
		return map[string][]runner.SessionEvent{"events": evs}, nil
	})
}

// sendMessage passes a message from the person using the Control Center on
// to a live session. The runner's own answer is passed through, so a job
// that is not a session says 404, one that has ended 409, and an empty or
// over-long message 400 - the UI can then say why nothing was sent.
func (s *Server) sendMessage(w http.ResponseWriter, r *http.Request) {
	var in struct{ Text string }
	if !readJSON(w, r, &in) {
		return
	}
	s.sessionAction(w, r, func(ctx context.Context, c *runnerd.Client, id string) error {
		s.log.Info("session message", "runner", r.PathValue("runner"), "job", id, "bytes", len(in.Text))
		return c.SendMessage(ctx, id, in.Text)
	})
}

// endSession ends a live session: the agent is closed and the job finishes
// with its results.
func (s *Server) endSession(w http.ResponseWriter, r *http.Request) {
	s.sessionAction(w, r, func(ctx context.Context, c *runnerd.Client, id string) error {
		s.log.Info("session end requested", "runner", r.PathValue("runner"), "job", id)
		return c.EndSession(ctx, id)
	})
}

// sessionAction runs a call that changes a live session and answers 204,
// because the caller reads the result from the session view anyway.
func (s *Server) sessionAction(w http.ResponseWriter, r *http.Request, fn func(context.Context, *runnerd.Client, string) error) {
	c, err := s.client(r.PathValue("runner"))
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	id, err := jobID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), runnerTimeout)
	defer cancel()
	if err := fn(ctx, c, id); err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// download hands out a ticket for a job's results: a link cannot carry
// the session header.
func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	if _, err := s.client(r.PathValue("runner")); err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	if _, err := jobID(r); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	t := s.auth.newTicket(r.PathValue("runner") + "/" + r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]string{"url": "/download/" + t})
}

// results streams a job's archive for a download ticket. It is the
// agent's content: served as an attachment of an opaque type, never
// rendered.
func (s *Server) results(w http.ResponseWriter, r *http.Request) {
	target, ok := s.auth.redeem(r.PathValue("ticket"))
	if !ok {
		http.Error(w, "this download link has expired; download again from the job page", http.StatusNotFound)
		return
	}
	runnerName, id, _ := strings.Cut(target, "/")
	c, err := s.client(runnerName)
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), transferTimeout)
	defer cancel()
	// Ask first, so an error can still be reported as JSON.
	j, err := c.Get(ctx, id)
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	if j.Results == nil || j.Results.Files == 0 {
		writeError(w, http.StatusNotFound, errNotFound("this job has no results"))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+id+`-results.tar"`)
	if err := c.Results(ctx, id, w); err != nil {
		s.log.Error("results download failed", "job", id, "err", err)
	}
}

// --- schedules ---

// ScheduleOff names the switched-off connection a schedule's own model
// sits at ("", off, or not a schedule I can read).
func (s *Server) scheduleOff(doc []byte) (string, bool) {
	if len(doc) == 0 {
		return "", false
	}
	h, err := spec.Parse(doc)
	if err != nil {
		return "", false
	}
	return s.offConnection(h.Spec.Model)
}

// ScheduleView is a schedule and the runner it belongs to. The harness
// document is left out of the list (it is a harness: prompt, model,
// secret names), but it is read here for the one thing its owner must
// see: a schedule whose model sits at a switched-off connection will
// fail when it fires, and the row says so.
type ScheduleView struct {
	Runner string `json:"runner"`
	runner.Schedule
	// OffConnection and OffWhy are set when the schedule's model sits at
	// a switched-off connection: the same sentence a start gets.
	OffConnection string `json:"offConnection,omitempty"`
	OffWhy        string `json:"offWhy,omitempty"`
}

func (s *Server) schedules(w http.ResponseWriter, r *http.Request) {
	var mu sync.Mutex
	list := []ScheduleView{}
	views := s.eachRunner(r.Context(), func(ctx context.Context, c *runnerd.Client, ref RunnerRef) error {
		scheds, err := c.Schedules(ctx)
		mu.Lock()
		for _, sc := range scheds {
			v := ScheduleView{Runner: ref.Name, Schedule: sc}
			if conn, off := s.scheduleOff(sc.Document); off {
				v.OffConnection = conn
				v.OffWhy = offConnectionWhy(sc.Harness, conn)
			}
			v.Schedule = sc
			v.Document = nil // a harness document stays on the runner
			list = append(list, v)
		}
		mu.Unlock()
		return err
	})
	errs := map[string]string{}
	for _, v := range views {
		if v.Error != "" {
			errs[v.Name] = v.Error
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedules": list, "errors": errs})
}

func (s *Server) scheduleAction(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	if r.Method == http.MethodDelete {
		action = "delete"
	} else if action != "pause" && action != "resume" {
		writeError(w, http.StatusNotFound, errNotFound("unknown action "+action))
		return
	}
	s.withRunner(w, r, func(ctx context.Context, c *runnerd.Client) (any, error) {
		id, err := jobID(r)
		if err != nil {
			return nil, err
		}
		if action == "resume" {
			// A schedule at a switched-off connection would only fail
			// when it fires: resuming it is a start, refused like one.
			sc, err := c.GetSchedule(ctx, id)
			if err != nil {
				return nil, err
			}
			if conn, off := s.scheduleOff(sc.Document); off {
				return nil, &runnerd.APIError{Status: http.StatusConflict, Message: offConnectionWhy(sc.Harness, conn)}
			}
		}
		s.log.Info("schedule "+action, "runner", r.PathValue("runner"), "schedule", id)
		return map[string]string{}, c.ScheduleAction(ctx, id, action)
	})
}

// --- approvals ---

// ApprovalView is a pending approval and its runner. Path and details
// come from the agent; the UI shows them as text.
type ApprovalView struct {
	Runner string `json:"runner"`
	runner.Approval
}

func (s *Server) approvals(w http.ResponseWriter, r *http.Request) {
	var mu sync.Mutex
	list := []ApprovalView{}
	views := s.eachRunner(r.Context(), func(ctx context.Context, c *runnerd.Client, ref RunnerRef) error {
		pending, err := c.Approvals(ctx)
		mu.Lock()
		for _, a := range pending {
			list = append(list, ApprovalView{Runner: ref.Name, Approval: a})
		}
		mu.Unlock()
		return err
	})
	errs := map[string]string{}
	for _, v := range views {
		if v.Error != "" {
			errs[v.Name] = v.Error
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"approvals": list, "errors": errs})
}

// decisions lists the approval decisions every runner still remembers, so
// the Approvals page can show who decided what, and why.
func (s *Server) decisions(w http.ResponseWriter, r *http.Request) {
	var mu sync.Mutex
	list := []DecisionView{}
	views := s.eachRunner(r.Context(), func(ctx context.Context, c *runnerd.Client, ref RunnerRef) error {
		ds, err := c.Decisions(ctx, "")
		mu.Lock()
		for _, d := range ds {
			list = append(list, DecisionView{Runner: ref.Name, ApprovalDecision: d})
		}
		mu.Unlock()
		return err
	})
	errs := map[string]string{}
	for _, v := range views {
		if v.Error != "" {
			errs[v.Name] = v.Error
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"decisions": list, "errors": errs})
}

// DecisionView is one recorded approval decision, named by its runner.
type DecisionView struct {
	Runner string `json:"runner"`
	runner.ApprovalDecision
}

func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Approve *bool `json:"approve"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if body.Approve == nil {
		writeError(w, http.StatusBadRequest, errString(`expected {"approve": true} or {"approve": false}`))
		return
	}
	s.withRunner(w, r, func(ctx context.Context, c *runnerd.Client) (any, error) {
		id, err := jobID(r)
		if err != nil {
			return nil, err
		}
		s.log.Warn("approval decided", "runner", r.PathValue("runner"), "approval", id, "approved", *body.Approve)
		return map[string]bool{"approved": *body.Approve}, c.Decide(ctx, id, *body.Approve)
	})
}

// --- harnesses ---

// Check is what the UI shows before a harness may start.
type Check struct {
	Valid  bool     `json:"valid"`
	Errors []string `json:"errors,omitempty"`
	Name   string   `json:"name,omitempty"`
	Target string   `json:"target,omitempty"`
	// Model is the identifier of the model the harness runs, from its own
	// spec: the agent page names it before there is a run to report one, the
	// way the agents list already does. Empty when the harness names none.
	Model   string   `json:"model,omitempty"`
	Risk    string   `json:"risk,omitempty"`
	Reasons []string `json:"reasons,omitempty"`
	Explain []string `json:"explain,omitempty"`
	// Trigger is "schedule" or "loop" for harnesses that run
	// unattended: starting them adds a schedule.
	Trigger string `json:"trigger,omitempty"`
	// Reach is what the sandbox may ask to reach, from the engine that
	// decides every request: "what can this agent touch?" is the first
	// question about an agent, and the answer must not be prose to parse.
	Reach policy.Reach `json:"reach"`
	// MaxCostUSD and MaxTokens are what the run and its helpers may spend,
	// as written in the harness. Zero is no limit of that kind.
	MaxCostUSD float64 `json:"maxCostUSD,omitempty"`
	MaxTokens  int64   `json:"maxTokens,omitempty"`
	// Supervises are the agents a supervisor takes with it when it starts:
	// the library harnesses that name it and fit this runner. The confirm
	// dialog names them, because which agents a supervisor will watch is
	// part of what the person approves.
	Supervises []string `json:"supervises,omitempty"`
	// Supervising is true when this harness is a supervisor: the dialog
	// then sends the list it showed back with the run, so what starts is
	// what was read.
	Supervising bool `json:"supervising,omitempty"`
	// OffConnection is the first switched-off connection a start of this
	// harness would meet: its own model, or one of a supervisor's
	// members (the whole bundle is refused - the supervisor's prompt
	// names its agents). OffWhy says what it means in one sentence. Both
	// are set only when a start would be refused, so the UI can disable
	// its button and show the sentence instead of letting the person
	// confirm a run that cannot work.
	OffConnection string `json:"offConnection,omitempty"`
	OffWhy        string `json:"offWhy,omitempty"`
}

func checkHarness(yamlDoc string) (Check, *spec.Harness) {
	h, err := spec.Parse([]byte(yamlDoc))
	if err != nil {
		return Check{Errors: splitErrors(err)}, nil
	}
	e, err := policy.New(h)
	if err != nil {
		return Check{Errors: splitErrors(err)}, nil
	}
	risk, why := e.Risk()
	var model string
	if h.Spec.Model != nil {
		model = h.Spec.Model.Name
	}
	c := Check{Valid: true, Name: h.Metadata.Name, Target: h.Spec.Target, Model: model, Risk: risk.String(), Reasons: why,
		Explain: e.Explain(), Reach: e.Reach(), MaxCostUSD: h.Spec.Budget.MaxCostUSD, MaxTokens: h.Spec.Budget.MaxTokens}
	switch {
	case h.Spec.Trigger.Schedule != "":
		c.Trigger = "schedule"
	case h.Spec.Trigger.Loop != nil:
		c.Trigger = "loop"
	}
	return c, h
}

type yamlBody struct {
	YAML string `json:"yaml"`
}

func (s *Server) check(w http.ResponseWriter, r *http.Request) {
	var b yamlBody
	if !readJSON(w, r, &b) {
		return
	}
	writeJSON(w, http.StatusOK, s.checkDoc(b.YAML))
}

// checkDoc checks a harness document knowing the library: a supervisor's
// explanation names the agents it takes with it, and an agent's names the
// supervisor that may read, message and start it. A library that will not
// read, or a supervisor it does not hold, explains the harness alone - the
// runner re-checks everything at submit either way.
func (s *Server) checkDoc(yamlDoc string) Check {
	// The check must say what a run would do: catalogue references
	// resolved into their entries, so the explanation names the servers.
	resolved, err := s.resolveMCP([]byte(yamlDoc))
	if err != nil {
		return Check{Errors: []string{err.Error()}}
	}
	// The check must show the budget a run would use: the harness
	// catalogue's thinking default resolved in, as s.run resolves it.
	resolved = s.applyHarnessDefaults(resolved)
	// The errors name a server by its name, never by its raw spec path:
	// the person reads "MCP server svc-001", not "spec.mcp.servers[0]".
	names := mcpNames([]byte(yamlDoc))
	c, h := checkHarness(string(resolved))
	if h == nil {
		return mapMCPPaths(names, c)
	}
	if h.Spec.Supervise != nil {
		c.Supervising = true
		es, _ := s.supervisorMembers(h, "") // a library that will not read says nothing here; run refuses it
		for _, e := range es {
			c.Supervises = append(c.Supervises, e.name)
		}
		if len(es) > 0 {
			if eng, err := policy.New(h); err == nil {
				agents := make([]*spec.Harness, 0, len(es))
				for _, e := range es {
					agents = append(agents, e.h)
				}
				c.Explain = eng.WithSupervised(agents).Explain()
			}
		}
		// The bundle is refused as a whole, so the check names the first
		// member that would meet a switched-off connection - the run
		// refuses with the same member, in the same order.
		for _, e := range es {
			if conn, off := s.offConnection(e.h.Spec.Model); off {
				c.OffConnection = conn
				c.OffWhy = offConnectionWhy(e.name, conn)
				break
			}
		}
	} else if h.Spec.Supervisor != "" {
		if sup := s.libraryHarness(h.Spec.Supervisor); sup != nil &&
			sup.Spec.Supervise != nil && sup.Spec.Target == h.Spec.Target {
			if eng, err := policy.New(h); err == nil {
				c.Explain = eng.WithSupervisor(sup).Explain()
			}
		}
	}
	// A model at a switched-off connection cannot answer: the check says
	// it, so every page that shows a check can say it too, and a run is
	// refused before the person confirms rather than failing at the
	// model. A supervisor's own model counts too, before its members.
	if c.OffConnection == "" {
		if conn, off := s.offConnection(h.Spec.Model); off {
			c.OffConnection = conn
			c.OffWhy = offConnectionWhy(c.Name, conn)
		}
	}
	return mapMCPPaths(names, c)
}

// libraryParse reads a library entry as a harness: its document resolved
// (catalogue references inlined) and parsed. An entry that does not
// resolve is an error to its caller, as one that does not parse is.
func (s *Server) libraryParse(name string) (*spec.Harness, error) {
	data, err := s.lib.Get(name)
	if err != nil {
		return nil, err
	}
	resolved, err := s.resolveMCP(data)
	if err != nil {
		return nil, err
	}
	return spec.Parse(resolved)
}

// libraryHarness parses a library harness by name: nil when the library
// does not hold it or it stopped being valid.
func (s *Server) libraryHarness(name string) *spec.Harness {
	h, err := s.libraryParse(name)
	if err != nil {
		return nil
	}
	return h
}

// supervisee is one library harness that travels with a supervisor.
type supervisee struct {
	name string
	doc  string
	h    *spec.Harness
}

// supervisorMembers collects the agents of a supervisor from the library:
// the harnesses that name it and can run where it runs. runner is the local
// runner the supervisor runs on - at run, the one asked; at save and in the
// check behind the confirm dialog, "" while it is not known, and then the
// supervisor's own pin is all there is to go by.
//
// A member pinned to the supervisor's own runner belongs to it, and so does
// one that is not pinned at all: it runs wherever its supervisor runs. A
// member pinned to ANOTHER local runner is refused with the plain words,
// because leaving it out of the bundle would start a different run than the
// one a person confirmed. A member meant for another kind of runner (a
// server target) is left out: it is another runner's agent.
//
// A library entry that stopped being valid on disk is left out too: the
// runner would refuse it, and a stale file must not block a supervisor's
// run. The runner re-checks every member at submit; the Control Center only
// collects what a person can see in the confirm dialog before approving.
func (s *Server) supervisorMembers(sup *spec.Harness, runner string) ([]supervisee, error) {
	list, err := s.lib.List()
	if err != nil {
		return nil, err
	}
	supPin, supPinned := strings.CutPrefix(sup.Spec.Target, "local:")
	if !supPinned {
		supPin = runner
	}
	var out []supervisee
	for _, e := range list {
		if e.Name == sup.Metadata.Name {
			continue
		}
		data, err := s.lib.Get(e.Name)
		if err != nil {
			continue // it went away between the list and the read
		}
		// The pin is read from the document as it is on disk, before any
		// unwinding: the check has to see what the member says, not what
		// the runner is about to be handed.
		a, err := spec.Parse(data)
		if err != nil || a.Spec.Supervisor != sup.Metadata.Name {
			continue
		}
		if !memberRunsWhere(a.Spec.Target, sup.Spec.Target, supPin) {
			if name, pinned := strings.CutPrefix(a.Spec.Target, "local:"); pinned && name != supPin {
				return nil, fmt.Errorf("member %s is pinned to %s, but this supervisor runs on %s", e.Name, name, supPin)
			}
			continue
		}
		// The bundle the runner gets is resolved like any run's: a member
		// that does not resolve is left out, as one that does not parse is.
		resolved, err := s.resolveMCP(data)
		if err != nil {
			continue
		}
		m, err := spec.Parse(resolved)
		if err != nil {
			continue
		}
		out = append(out, supervisee{name: m.Metadata.Name, doc: string(resolved), h: m})
	}
	return out, nil
}

// memberRunsWhere says whether a member's target and its supervisor's name
// the same runner, where supPin is the local runner the supervisor runs on
// ("" while it is not known). A target that pins a local runner and the
// plain "local" are that runner there, so a pinned member and an unpinned
// one both belong to a supervisor pinned to it; two server targets have to
// be the same server.
func memberRunsWhere(member, sup, supPin string) bool {
	mPin, mPinned := strings.CutPrefix(member, "local:")
	sPin, sPinned := strings.CutPrefix(sup, "local:")
	if !mPinned && !sPinned {
		return member == sup
	}
	if strings.HasPrefix(member, "server:") || strings.HasPrefix(sup, "server:") {
		return false
	}
	m, s := supPin, supPin
	if mPinned {
		m = mPin
	}
	if sPinned {
		s = sPin
	}
	return m == s
}

type runRequest struct {
	Runner string `json:"runner"`
	YAML   string `json:"yaml"`
	// Confirmed must be true: the user saw the explanation of exactly
	// this document and chose to start it.
	Confirmed bool `json:"confirmed"`
	// SudoPassword is for copying credentials to a runner over ssh whose
	// sudo needs it.
	SudoPassword *string `json:"sudoPassword,omitempty"`
	// Supervises is the agent list the confirm dialog showed for a
	// supervisor, as the person read it. Sent, the run refuses when the
	// library no longer holds exactly those agents; nil (an older client)
	// keeps the runner's own re-check as the only gate.
	Supervises *[]string `json:"supervises,omitempty"`
}

func (s *Server) run(w http.ResponseWriter, r *http.Request) {
	var req runRequest
	if !readJSON(w, r, &req) {
		return
	}
	var pw []byte
	if req.SudoPassword != nil {
		pw = []byte(*req.SudoPassword)
		*req.SudoPassword = ""
		defer clear(pw)
	}
	if !req.Confirmed {
		writeError(w, http.StatusBadRequest, errString("confirm that you reviewed what this harness may do"))
		return
	}
	// The runner only ever sees inline definitions: references to the MCP
	// catalogue are resolved here, and the resolved document is what a
	// schedule stores and the runner is given.
	resolved, err := s.resolveMCP([]byte(req.YAML))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// The harness catalogue's thinking budget is resolved into the document
	// before it is checked, explained and handed to the runner, so all three
	// see the effective budget. The library file on disk is never rewritten.
	resolved = s.applyHarnessDefaults(resolved)
	chk, h := checkHarness(string(resolved))
	if !chk.Valid {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the harness is not valid", "check": chk})
		return
	}
	// A model at a switched-off connection cannot answer: refused here,
	// before the runner sees the document, so a run and a schedule being
	// added fail the same way and with the same sentence.
	if conn, off := s.offConnection(h.Spec.Model); off {
		writeError(w, http.StatusConflict, offConnectionErr(h.Metadata.Name, conn))
		return
	}
	c, err := s.client(req.Runner)
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), runnerTimeout)
	defer cancel()
	st, err := c.Info(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	// A target that pins a local runner ("local:<name>") is checked here,
	// where the runner is known: the runner keeps one comparison against
	// its own target, so the name is settled here and the document the
	// runner receives carries the plain "local".
	wantTarget := h.Spec.Target
	if name, ok := strings.CutPrefix(h.Spec.Target, "local:"); ok {
		if name != req.Runner {
			writeError(w, http.StatusBadRequest, fmt.Errorf("this agent is pinned to the local runner %q, but %s was asked: pick the pinned runner or change spec.target",
				name, req.Runner))
			return
		}
		wantTarget = "local"
	}
	if st.Target != wantTarget {
		writeError(w, http.StatusBadRequest, fmt.Errorf("this harness is meant for %q, but runner %s is %q: change spec.target or pick another runner",
			h.Spec.Target, req.Runner, st.Target))
		return
	}
	// The credentials it is granted go to the runner first (ADR-0019).
	names := slices.Clone(h.Spec.Permissions.Credentials)
	for _, s := range h.Spec.Permissions.Secrets {
		names = append(names, s.Name)
	}
	// The resolved servers grant names too: a server's credential and the
	// secrets its env references are copied with the harness's own.
	for _, srv := range h.Spec.MCP.Servers {
		if srv.Credential != "" {
			names = append(names, srv.Credential)
		}
		for _, ev := range srv.Env {
			if ev.Secret != "" {
				names = append(names, ev.Secret)
			}
		}
	}
	if len(names) > 0 {
		cctx, ccancel := context.WithTimeout(r.Context(), adminTimeout)
		err := s.copyCredentials(cctx, req.Runner, names, pw, false)
		ccancel()
		if err != nil {
			writeCopyResult(w, err, nil)
			return
		}
		// A fresh deadline: copying over ssh may have taken a while.
		var cancel2 context.CancelFunc
		ctx, cancel2 = context.WithTimeout(r.Context(), runnerTimeout)
		defer cancel2()
	}
	// A supervisor travels with the agents it was given: the exact
	// documents the confirm dialog showed, collected from the library.
	doc := string(resolved)
	// The pinned target is unwound here, on a copy: the name was settled
	// above and the runner compares against its own target alone, while the
	// member checks below still read the pin from the parsed harness.
	if pinned, ok := s.pinLocalDoc(h); ok {
		doc = string(pinned)
	}
	if h.Spec.Supervise != nil {
		// A member pinned to another local runner is refused here, before
		// the bundle is built: the supervisor would run without it, and a
		// silent omission is not a decision a person made.
		agents, err := s.supervisorMembers(h, req.Runner)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		actual := make([]string, 0, len(agents))
		for _, a := range agents {
			actual = append(actual, a.name)
		}
		slices.Sort(actual)
		// A member whose model sits at a switched-off connection stops
		// the whole bundle: the supervisor's prompt names its agents, so
		// quietly dropping one would start a different run than the one
		// the person confirmed.
		for _, a := range agents {
			if conn, off := s.offConnection(a.h.Spec.Model); off {
				writeError(w, http.StatusConflict, offConnectionErr(a.name, conn))
				return
			}
		}
		if req.Supervises != nil {
			shown := slices.Clone(*req.Supervises)
			slices.Sort(shown)
			if !slices.Equal(shown, actual) {
				writeJSON(w, http.StatusConflict, map[string]any{
					"error":      "the agents of this supervisor changed in the library since you confirmed: check it again",
					"supervises": actual,
				})
				return
			}
		}
		// Each member's document carries the catalogue's thinking budget too:
		// a member must run under a supervisor exactly as it would alone.
		doc = s.superviseeDocs(doc, agents)
	}
	if chk.Trigger != "" {
		sc, err := c.AddSchedule(ctx, []byte(doc))
		if err != nil {
			writeError(w, statusFor(err), userErr(err, req.Runner))
			return
		}
		setAbout(w, activity.About{Runner: req.Runner, Agent: h.Metadata.Name})
		s.log.Info("schedule added", "runner", req.Runner, "schedule", sc.ID, "harness", h.Metadata.Name, "risk", chk.Risk)
		writeJSON(w, http.StatusCreated, map[string]string{"runner": req.Runner, "schedule": sc.ID})
		return
	}
	// The runner starts the job whether or not the browser still waits: a page
	// that is loaded again meanwhile must not turn a run that began into
	// "could not start a run". The first job with a tool fetches it before the
	// runner answers, so this waits longer than a plain question does.
	sctx, scancel := context.WithTimeout(context.WithoutCancel(ctx), submitTimeout)
	defer scancel()
	id, err := c.Submit(sctx, []byte(doc))
	if err == nil {
		// This Control Center will write its own "Started a run:" for
		// this exact job: the runner's start line stays quiet for it.
		s.activityRunners.noteSubmitJob(id)
	}
	if err != nil {
		writeError(w, statusFor(err), userErr(err, req.Runner))
		return
	}
	setAbout(w, activity.About{Runner: req.Runner, Job: id, Agent: h.Metadata.Name})
	s.log.Info("job started", "runner", req.Runner, "job", id, "harness", h.Metadata.Name, "risk", chk.Risk)
	writeJSON(w, http.StatusCreated, map[string]string{"runner": req.Runner, "id": id})
}

func (s *Server) harnesses(w http.ResponseWriter, _ *http.Request) {
	list, err := s.agentEntries()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if list == nil {
		list = []Entry{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) harness(w http.ResponseWriter, r *http.Request) {
	data, err := s.lib.Get(r.PathValue("name"))
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	// The prompt travels with the job, not with the harness: the record
	// view opens a run with the prompt that run was submitted with, so a
	// harness edited since does not put words in its runs' mouths.
	writeJSON(w, http.StatusOK, map[string]any{"yaml": string(data), "check": s.checkDoc(string(data))})
}

// saveBody is a harness to save. Replaces, when sent, names the harness
// the editor opened ("" for a new one): saving under a different name that
// is taken is refused (409), so a copy or a new harness never silently
// replaces another one. Without it the save replaces as before.
type saveBody struct {
	YAML     string  `json:"yaml"`
	Replaces *string `json:"replaces,omitempty"`
}

func (s *Server) saveHarness(w http.ResponseWriter, r *http.Request) {
	var b saveBody
	if !readJSON(w, r, &b) {
		return
	}
	if b.Replaces != nil {
		if h, err := spec.Parse([]byte(b.YAML)); err == nil && h.Metadata.Name != *b.Replaces {
			if _, err := s.lib.Get(h.Metadata.Name); err == nil {
				writeJSON(w, http.StatusConflict, map[string]string{
					"error":  "a harness named " + h.Metadata.Name + " already exists",
					"exists": h.Metadata.Name,
				})
				return
			}
		}
	}
	// A supervisor whose member is pinned elsewhere is refused at save too:
	// the person should hear it now, not at the first run.
	if h, err := spec.Parse([]byte(b.YAML)); err == nil && h.Spec.Supervise != nil {
		if _, err := s.supervisorMembers(h, ""); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
	}
	name, err := s.lib.Put([]byte(b.YAML))
	if err != nil {
		chk, _ := checkHarness(b.YAML)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "check": chk})
		return
	}
	setAbout(w, activity.About{Agent: name})
	s.log.Info("harness saved", "harness", name)
	writeJSON(w, http.StatusOK, map[string]string{"name": name})
}

func (s *Server) deleteHarness(w http.ResponseWriter, r *http.Request) {
	if err := s.lib.Delete(r.PathValue("name")); err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	s.log.Info("harness deleted", "harness", r.PathValue("name"))
	writeJSON(w, http.StatusOK, map[string]string{})
}

// --- helpers ---

// userErr turns a runner's refusal into the sentence a person needs: the
// runner says "resume the runner", which means nothing outside the
// runner, and accepting jobs again happens on the Runners page.
func userErr(err error, name string) error {
	var api *runnerd.APIError
	if errors.As(err, &api) && api.Code == runnerd.CodeKilled {
		return fmt.Errorf("runner %s refuses new jobs after Stop all: accept jobs again on the Runners page", name)
	}
	return err
}

func statusFor(err error) int {
	var nf notFound
	var api *runnerd.APIError
	switch {
	case errors.As(err, &nf), errors.Is(err, ErrNoHarness):
		return http.StatusNotFound
	case errors.As(err, &api):
		if api.Status >= 400 && api.Status < 500 {
			return api.Status
		}
		return http.StatusBadGateway
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(err.Error(), "runner unreachable"):
		return http.StatusBadGateway
	default:
		return http.StatusBadRequest
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, errString("expected application/json"))
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request: %w", err))
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, errString("invalid request: trailing data"))
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

// splitErrors flattens errors.Join trees into one message each.
func splitErrors(err error) []string {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		var out []string
		for _, e := range joined.Unwrap() {
			out = append(out, splitErrors(e)...)
		}
		return out
	}
	return []string{err.Error()}
}

// ConfigPaths returns the config file and harness library in dir.
func ConfigPaths(dir string) (cfgPath, libDir string) {
	return filepath.Join(dir, "control.yaml"), filepath.Join(dir, "harnesses")
}
