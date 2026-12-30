// Package runner executes harnesses in sandboxes: it queues jobs in
// submission order, enforces a concurrency limit, tracks each job through
// its state machine, and offers a per-job cancel and a global kill switch.
//
// It boots the harness's image and treats a clean guest shutdown as
// success. Network access and credentials go through a per-job egress
// proxy (Config.Egress); tools come from the image's catalog
// (Config.Tools). Harnesses that need something the runner cannot
// enforce are rejected (fail closed) rather than run with different
// behaviour than the user approved.
package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
	"github.com/first-it-consulting/harness-control-center/internal/egress"
	"github.com/first-it-consulting/harness-control-center/internal/policy"
	"github.com/first-it-consulting/harness-control-center/internal/results"
	"github.com/first-it-consulting/harness-control-center/internal/safetext"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
	"github.com/first-it-consulting/harness-control-center/internal/tools"
)

// Errors returned by the runner.
var (
	ErrKilled   = errors.New("runner: kill switch is engaged; resume the runner to accept jobs again")
	ErrClosed   = errors.New("runner: shut down")
	ErrNotFound = errors.New("runner: no such job")
	// ErrTriggered: a harness with a schedule or loop is added as a
	// schedule (AddSchedule), not run directly.
	ErrTriggered = errors.New("runner: this harness has a trigger (schedule or loop): add it as a schedule")
)

// Config configures a Runner.
type Config struct {
	Provider sandbox.Provider
	// Target is this runner's own target name as used in spec.target:
	// "local" (default) or "server:<name>". Harnesses addressed to any
	// other target are rejected.
	Target string
	// Arch is the architecture the runner runs on; the Control Center
	// fetches the platform package the images build from, and the platform
	// package follows the architecture. Empty means the host's.
	Arch string
	// Images are the spec.sandbox.image names the provider can boot.
	// Unknown names are rejected.
	Images []string
	// Tools are the tool catalogs by image name (ADR-0010). A harness may
	// only install tools its image's catalog offers.
	Tools map[string]*tools.Catalog
	// Harnesses are the harnesses (name + version) each image carries,
	// read from the image's harnesses.json manifest at start (catalogue
	// phase 1). An image without a manifest has no entry.
	Harnesses map[string][]HarnessVersion
	// HarnessRead reads one image's manifest from disk again, with a stamp
	// that changes when the file is another one. An update over ssh swaps
	// the image's directory without telling the runner, so what was read at
	// start goes stale; the runner asks before it reports or records a
	// version. It answers false for an image that is not there (the middle
	// of a swap). nil means the start's reading stands.
	HarnessRead func(image string) (entries []HarnessVersion, stamp string, ok bool)
	// HarnessBuilder builds an image at a version into a staging
	// directory; HarnessSwap puts the staged image in place. Both are
	// wired only on runners that can update over their API (vz today);
	// without them the update door answers 501.
	HarnessBuilder HarnessBuilder
	HarnessSwap    HarnessSwap
	// HarnessAdd takes a built image the runner did not have into service:
	// it writes it into the runner's configuration, tells the provider, and
	// returns the image's tool catalog. nil means a runner whose images are
	// fixed (ADR-0035).
	HarnessAdd func(image string) (*tools.Catalog, error)
	// HarnessRemove undoes HarnessAdd: out of the configuration, out of the
	// provider, off the disk. It returns the bytes it freed.
	HarnessRemove func(image string) (int64, error)
	// HarnessPrev reports, for one image, the version the previous image
	// kept beside it carries, and whether there is one. Every runner that
	// keeps images on disk answers it, vz and Firecracker alike: both keep
	// <image>.prev after a swap.
	HarnessPrev func(image string) (string, bool)
	// HarnessKept lists the images a runner keeps on disk for one harness
	// (the live one and the previous one); HarnessDeleteKept removes the
	// kept image a version names and returns the bytes it freed. Both are
	// wired only where images live on disk; without them the kept door
	// answers 501, like the update door.
	HarnessKept       func(image string) ([]KeptImage, error)
	HarnessDeleteKept func(image, version string) (int64, error)
	// HarnessUpdateEvents receives every state change of every update:
	// tests read the states off it instead of polling the status.
	HarnessUpdateEvents chan HarnessUpdate
	// UpdateEventsFile is where the finished updates are kept between
	// restarts: append-only JSON lines, the last maxUpdateEvents of them.
	// Empty keeps the log in memory alone.
	UpdateEventsFile string
	// ToolSources are the on-demand sources by image name (ADR-0026):
	// the https mirror and the pinned keys a package not in the catalog
	// is fetched and verified from. ToolCache is where fetched packages
	// live between jobs.
	ToolSources map[string]tools.Source
	ToolCache   *tools.Cache
	// MaxConcurrent bounds running jobs (default 1).
	MaxConcurrent int
	// Console returns where a job's console output goes (default:
	// discard). If the writer is also an io.Closer, it is closed when the
	// job ends.
	Console func(jobID string) io.Writer
	// Egress returns the egress proxy for a job whose harness grants
	// network access (or subagents, whose API the proxy serves). Without
	// it, such harnesses are rejected.
	Egress func(EgressJob) (sandbox.Proxy, error)
	// Secrets returns the values of the secrets a harness hands to its
	// agent (spec.permissions.secrets, ADR-0020), by name. Without it,
	// such harnesses are rejected.
	Secrets func(*spec.Harness) (map[string]string, error)
	// MCP runs the mcp-server plugins that harnesses name in spec.mcp.
	// Without it, such harnesses are rejected.
	MCP MCPPlugins
	// ReadResults opens a finished job's stored results archive, for its
	// parent agent (subagents). Without it, parents cannot fetch them.
	ReadResults func(jobID string) (io.ReadCloser, error)
	// ApprovalTimeout bounds how long a gated request waits for a
	// decision (default DefaultApprovalTimeout).
	ApprovalTimeout time.Duration
	// ProbeTimeout bounds one MCP server test (default
	// DefaultProbeTimeout): a server that never answers costs the caller
	// this long, not forever.
	ProbeTimeout time.Duration
	// sessionIdle overrides a live session's idle timeout. Tests use it to
	// watch a session time out without waiting for a real one; production
	// leaves it 0 and the harness's spec.session.idleTimeout applies.
	sessionIdle time.Duration
	// Pricing gives models a price (USD per million tokens), so that
	// budget.maxCostUSD can be enforced for them; unpriced models are
	// limited by tokens only.
	Pricing map[string]budget.Price
	// Results stores what a job hands back: the raw contents of its disk
	// (spec.sandbox.diskMiB), read after the guest shut itself down. They
	// are hostile input (see internal/results); at most maxBytes of files
	// may be kept. Without it, jobs get no disk.
	Results func(jobID string, disk io.Reader, maxBytes int64) (results.Summary, error)
	// MaxDiskMiB bounds spec.sandbox.diskMiB (default DefaultMaxDiskMiB).
	MaxDiskMiB int
	// Store, if set, persists every job (on each state change), so the
	// history survives a restart. Jobs that were not finished when the
	// runner stopped are marked failed on load.
	Store Store
	// SessionStore, if set, keeps the conversations of live sessions, so
	// they can be read after a restart (ADR-0022). Without it they are
	// lost with the process.
	SessionStore SessionStore
	// Recover, if set, is called once with those unfinished jobs' IDs, to
	// clean up whatever their sandboxes left behind.
	Recover func(ctx context.Context, ids []string) error
	// Log receives problems that do not belong to a single caller, such
	// as a job that could not be saved (default: discarded).
	Log *slog.Logger
	// ScheduleStore, if set, persists schedules.
	ScheduleStore ScheduleStore
	// MinScheduleInterval bounds how often a cron schedule may fire
	// (default DefaultMinScheduleInterval).
	MinScheduleInterval time.Duration
	// ContactTimeout pauses every schedule when nobody contacted the
	// runner for that long (see Contact; 0: never).
	ContactTimeout time.Duration
	// LastContact is when the runner was last contacted before it
	// started (zero: now); SaveContact, if set, persists later contacts.
	LastContact time.Time
	SaveContact func(time.Time) error
	// ToolsDenyFile is the file the admin's tool deny list is read from
	// (empty: DefaultToolsDenyFile). It is read again for every job, so
	// changing it needs no restart.
	ToolsDenyFile string
	// Now and NewID are injectable for tests.
	Now   func() time.Time
	NewID func() string
}

// DefaultToolsDenyFile is where the admin's tool deny list lives when the
// configuration does not name one.
const DefaultToolsDenyFile = "/etc/hcc/tools-deny"

// EgressJob is what an egress proxy is built for.
type EgressJob struct {
	Harness *spec.Harness
	JobID   string
	// Meter is the job's budget: the proxy enforces it on the model
	// traffic it brokers. Subagents share their parent's.
	Meter *budget.Meter
	// Approve decides the requests the job's approval gates hold.
	Approve Approver
	// Local, if set, is the job's own API the proxy serves to the guest
	// under /hcc/v1/: subagents (ADR-0011), MCP servers run as plugins
	// (ADR-0014).
	Local http.Handler
	// Activity, if set, receives every egress decision of the job for
	// the activity ring (ADR-0034 phase 2).
	Activity func(host string, port int, allowed bool, rule string)
}

type job struct {
	Job
	ctx     context.Context
	cancel  context.CancelFunc
	harness *spec.Harness // checked; nil for jobs loaded from the store
	spec    sandbox.Spec
	history []Event // every event of this job, oldest first (at most one per state)
	meter   *budget.Meter
	// reporter reads the job's egress proxy for its host trouble streaks
	// (a model server answering 503, or rejecting the key) while the run
	// works. nil for a job with no network, or a runner with no reporter
	// proxy. Read under r.mu; the proxy keeps its own lock.
	reporter egress.HostErrorReporter
	// overBudget is why the meter stopped the job, if it did.
	overBudget string
	// stopAll: the kill switch stopped it, not somebody who meant this job.
	// Guarded by r.mu.
	stopAll bool
	// watch reads the guest console (exit status, loop marker, output).
	watch *resultWatcher
	// masked are the secret values its console never shows.
	masked []string
	// decidedGates are the approval gates answered while this job lived.
	// The shared answered-ring is kept "for whoever is watching" and the
	// chattiest traffic evicts from it; the fact that one job's gate was
	// answered must not be evictable by another job, or a second decider
	// hears "no such gate" where "already decided" is the truth. It
	// lives and dies with the job (and with the store entry), which is
	// exactly the window a retry can reach. Guarded by r.mu.
	decidedGates map[string]bool
	// session is a live session's conversation (ADR-0022); nil unless the
	// harness opted in. Everything below it is guarded by r.mu.
	session *sessionLog
	// stored marks a session of an earlier runner process: it is over, and
	// its conversation is read from the SessionStore when somebody asks.
	stored bool
	// inbox holds messages written while the agent works, until the guest
	// picks them up; notify wakes a long-poll.
	inbox  []string
	notify chan struct{}
	// sessEnd tells the guest to close the session at its next poll.
	sessEnd bool
	// idleTimer ends a session nobody writes to after a turn.
	idleTimer *time.Timer
	// parent started this job (subagents); children are the jobs it
	// started, and spawned counts every subagent started in its subtree.
	parent   *job
	children []*job
	spawned  int
	// catalog holds the agents a supervisor job was submitted with, by
	// harness name (ADR-0023). It is the snapshot a person approved at submit
	// time, so an edit to the library afterwards cannot add an agent to a
	// running supervisor. Guarded by r.mu, and nil for every other job.
	catalog map[string]*spec.Harness
	// starts counts the runs this supervisor job has already begun, so its
	// maxStarts holds against two requests asking at once. It is the job's own
	// count: a supervisor's allowance travels with it, not with the runner.
	starts int
}

// Runner runs jobs. It is safe for concurrent use.
type Runner struct {
	cfg Config
	// priceMu guards pricing: the price table this runner wears now,
	// which the Control Center may replace without a restart (ADR-0030).
	// cfg.Pricing is the table the runner started with; pricing is the
	// table it wears, cloned from it and swapped in whole.
	pricing map[string]budget.Price
	priceMu sync.RWMutex
	wg      sync.WaitGroup // one per job not yet terminal
	// sessions stores conversations; nil without a SessionStore.
	sessions *sessionWriter
	// indexes holds the mirror indexes this runner has verified, so a job
	// and a search do not each pull the mirror's whole package list.
	indexes *toolIndexes
	// harnessMu guards the manifest table an update swaps in whole; the
	// jobs already running keep the version they were submitted with.
	harnessMu sync.RWMutex
	// imagesMu guards cfg.Images and cfg.Tools (images.go).
	imagesMu sync.RWMutex
	// updateMu guards the update states, the updates map and the event log
	// of finished updates; swapMu the images' hold leases, which hold new
	// jobs. Both are in memory: a restart clears the holds with everything
	// else, and an update that was mid-flight is gone with the process.
	updateMu     sync.RWMutex
	updates      map[string]HarnessUpdate
	updateEvents []HarnessUpdateEvent
	// harnessStamps is the manifest file each image's version was read
	// from (HarnessRead); updateMu guards it.
	harnessStamps map[string]string
	// deleting names the images a kept-image delete is removing right now,
	// so an update cannot start under it: a build rotates the previous image
	// while the delete removes the directory. updateMu guards it, like the
	// states above.
	deleting map[string]bool
	swapMu   sync.Mutex
	holds    map[string]holdLease

	mu      sync.Mutex
	jobs    map[string]*job
	queue   []*job // queued jobs, oldest first
	running int
	subs    map[chan Event]struct{}
	killed  bool
	closed  bool
	// root is cancelled by KillAll and Shutdown; every job derives from
	// the root that was current when it was submitted.
	root       context.Context
	cancelRoot context.CancelFunc

	approvals map[string]*pendingApproval
	// decided holds the answered gates, newest last, so the Approvals page can
	// say who decided what. In memory: a restart ends the live jobs anyway, and
	// the agent's own conversation keeps the line that matters.
	decided       []ApprovalDecision
	firing        int // schedule runs being started
	onKill        []func()
	lastContact   time.Time
	savedContact  time.Time
	contactLapsed bool // schedules were paused for it; reset by Contact
	schedules     map[string]*schedule
	wake          chan struct{}
	stopScheduler chan struct{}
	schedulerDone chan struct{}
	stopOnce      sync.Once

	// The runner's own activity ring (ADR-0034 phase 2, activity.go):
	// activityMu guards the sequence and the ring alone - producers call
	// activityAdd from under mu or updateMu, and it takes nothing else and
	// does no I/O. activityBoot tells the Control Center when the numbers
	// started over; activityWake wakes the readers of /v1/activity.
	activityMu       sync.Mutex
	activitySeq      uint64
	activityRingBuf  []ActivityEvent // fixed length; head is the oldest once full
	activityHead     int
	activityCount    int
	activityWake     chan struct{} // closed and replaced on every event
	activityBoot     string
	activityStates   map[string]string // per image: the last state recorded
	activityPhases   map[string]string // per image: the last phase word recorded
	activityFold     map[string]*foldEntry
	activityJobs     map[string]*minuteCount
	activityRollStop chan struct{} // ends the minute roll's timer
}

// New returns a Runner.
func New(cfg Config) (*Runner, error) {
	if cfg.Provider == nil {
		return nil, errors.New("runner: Provider is required")
	}
	if cfg.Target == "" {
		cfg.Target = spec.DefaultTarget
	}
	if cfg.Arch == "" {
		cfg.Arch = runtime.GOARCH
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 1
	}
	if cfg.MaxDiskMiB <= 0 {
		cfg.MaxDiskMiB = DefaultMaxDiskMiB
	}
	if cfg.Console == nil {
		cfg.Console = func(string) io.Writer { return io.Discard }
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.NewID == nil {
		cfg.NewID = randomID
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.ApprovalTimeout <= 0 {
		cfg.ApprovalTimeout = DefaultApprovalTimeout
	}
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = DefaultProbeTimeout
	}
	if cfg.MinScheduleInterval <= 0 {
		cfg.MinScheduleInterval = DefaultMinScheduleInterval
	}
	r := &Runner{cfg: cfg, jobs: map[string]*job{}, subs: map[chan Event]struct{}{},
		schedules: map[string]*schedule{}, wake: make(chan struct{}, 1), approvals: map[string]*pendingApproval{},
		updates:       map[string]HarnessUpdate{},
		deleting:      map[string]bool{},
		holds:         map[string]holdLease{},
		stopScheduler: make(chan struct{}), schedulerDone: make(chan struct{})}
	r.initActivity()
	r.pricing = maps.Clone(cfg.Pricing)
	if r.pricing == nil {
		r.pricing = map[string]budget.Price{}
	}
	r.root, r.cancelRoot = context.WithCancel(context.Background())
	go r.activityRollLoop()
	r.indexes = newToolIndexes(toolIndexTTL, cfg.Now)
	r.lastContact = cfg.LastContact
	if r.lastContact.IsZero() || r.lastContact.After(cfg.Now()) {
		r.lastContact = cfg.Now()
	}
	r.savedContact = cfg.LastContact // none stored: save the first contact at once
	if cfg.Store != nil {
		if err := r.load(); err != nil {
			return nil, err
		}
	}
	if cfg.ScheduleStore != nil {
		if err := r.loadSchedules(); err != nil {
			return nil, err
		}
	}
	if cfg.UpdateEventsFile != "" {
		r.updateEvents = loadUpdateEvents(cfg.UpdateEventsFile)
	}
	r.readHarnessStamps()
	if cfg.SessionStore != nil {
		r.sessions = newSessionWriter(cfg.SessionStore, cfg.Log)
	}
	go r.scheduler()
	return r, nil
}

// load restores the stored jobs. A job that was not finished cannot be
// resumed (its sandbox died with the previous process, or must be
// stopped now): it is marked failed, and Recover cleans up after it.
func (r *Runner) load() error {
	jobs, err := r.cfg.Store.Load()
	if err != nil {
		return fmt.Errorf("runner: load jobs: %w", err)
	}
	var unfinished []string
	st := r.cfg.SessionStore
	for _, sj := range jobs {
		if sandbox.ValidateID(sj.ID) != nil || r.jobs[sj.ID] != nil {
			continue
		}
		// Only a conversation that was stored can be read again. Without
		// one (a job from before they were stored, or an agent that never
		// spoke) the job is no longer a session, and the wire must not
		// advertise one - or the page would open a session view and fetch
		// a conversation that answers 404. It reads the console instead.
		stored := sj.Session && st != nil && st.HasSession(sj.ID)
		if !sj.State.Terminal() {
			if stored {
				if err := closeStoredSession(st, sj.ID, r.cfg.Now()); err != nil {
					r.cfg.Log.Error("session conversation not closed", "job", sj.ID, "err", err)
				}
			}
			unfinished = append(unfinished, sj.ID)
			sj.Error = fmt.Sprintf("the runner stopped while the job was %s", sj.State)
			sj.State = StateFailed
			sj.Finished = r.cfg.Now()
			r.save(sj)
		}
		sj.Session = stored
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		j := &job{Job: sj, ctx: ctx, cancel: cancel, stored: stored}
		// The detailed event history is not kept: one event stands for it.
		j.history = []Event{{JobID: sj.ID, Harness: sj.Harness, To: sj.State, At: sj.Finished, Message: sj.Error}}
		r.jobs[sj.ID] = j
	}
	if len(unfinished) > 0 && r.cfg.Recover != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := r.cfg.Recover(ctx, unfinished); err != nil {
			r.cfg.Log.Error("cleaning up after unfinished jobs failed", "jobs", unfinished, "err", err)
		} else {
			r.cfg.Log.Warn("cleaned up after jobs that were unfinished when the runner stopped", "jobs", unfinished)
		}
	}
	return nil
}

// save persists a job. Failing to save does not stop the job; it is
// logged, and the next state change tries again.
func (r *Runner) save(j Job) {
	if r.cfg.Store == nil {
		return
	}
	if err := r.cfg.Store.Save(j); err != nil {
		r.cfg.Log.Error("job not saved", "job", j.ID, "err", err)
	}
}

// Submit validates h against what this runner can enforce, queues it and
// returns the job ID.
func (r *Runner) Submit(h *spec.Harness) (string, error) {
	if h != nil && h.Spec.Supervise != nil {
		// A supervisor without its agents would run with nothing to watch and
		// no way to get any, which is a different thing from what its harness
		// promises. It has to come through SubmitBundle, with its catalog.
		// The network entry points never bring a lone supervisor here: the
		// runner API routes every supervising document - even a lone one -
		// to SubmitBundle, and a schedule enqueues a stored supervisor with
		// its catalog as it was saved. This guard therefore protects the
		// in-process callers, and stays because "Submit a supervisor" must
		// never be a way to start one blind, whoever calls it.
		return "", errors.New("runner: a supervisor is started with the agents it watches: submit the whole bundle")
	}
	if err := r.check(h); err != nil {
		return "", err
	}
	if triggered(h) {
		return "", ErrTriggered
	}
	return r.enqueue(h, enqueueOpts{})
}

func triggered(h *spec.Harness) bool {
	return h.Spec.Trigger.Schedule != "" || h.Spec.Trigger.Loop != nil
}

// check validates h against what this runner can enforce.
func (r *Runner) check(h *spec.Harness) error {
	if h == nil {
		return errors.New("runner: nil harness")
	}
	if err := h.Validate(); err != nil {
		return fmt.Errorf("runner: invalid harness: %w", err)
	}
	if h.Spec.Target != r.cfg.Target {
		return fmt.Errorf("runner: harness targets %q, this runner is %q", h.Spec.Target, r.cfg.Target)
	}
	// Credentials only ever travel through the egress proxy, so they need
	// it too (and the factory checks their hosts against the allowlist).
	if len(h.Spec.Permissions.Secrets) > 0 && r.cfg.Secrets == nil {
		return errors.New("runner: this runner keeps no secrets (credentials: in its runner.yaml)")
	}
	if needsNetwork(h) && r.cfg.Egress == nil {
		return errors.New("runner: network access is not configured on this runner")
	}
	if err := checkSupported(h); err != nil {
		return err
	}
	if image := h.Spec.Sandbox.ImageName(); !r.hasImage(image) {
		if b := h.Spec.Sandbox.Base; image != h.Spec.Sandbox.Image && r.hasImage(h.Spec.Sandbox.Image) {
			return fmt.Errorf("runner: this runner has the %s image on its default base only, not on %s (%s)", h.Spec.Sandbox.Image, b, spec.BaseWords(b))
		}
		return fmt.Errorf("runner: unknown image %q", image)
	}
	if _, _, _, _, err := r.resolveTools(h); err != nil {
		return err
	}
	if err := r.checkMCP(h); err != nil {
		return err
	}
	if r.cfg.Results != nil && h.Spec.Sandbox.DiskMiB > r.cfg.MaxDiskMiB {
		return fmt.Errorf("runner: spec.sandbox.diskMiB %d exceeds this runner's limit of %d", h.Spec.Sandbox.DiskMiB, r.cfg.MaxDiskMiB)
	}
	return nil
}

// resolveTools returns the packages h installs and their files.
//
// denyList is the admin's brake: the names in HCC_TOOLS_DENY, or in the
// deny file (cfg.ToolsDenyFile, /etc/hcc/tools-deny by default) when the
// environment does not carry it, are refused even when a harness asks for
// them. It is empty unless an admin fills it in.
//
// It used to read HCC_TOOLS, else /etc/hcc/tools. That file is not a deny
// list: install-runner.sh writes the image's tool catalog to it, so every
// tool the image offered was also refused and no harness could ask for
// one. The brake now has a file and a variable of its own.
//
// The file is read again for every job, so a change to it takes effect
// without a restart.
func (r *Runner) denyList() map[string]bool {
	src := os.Getenv("HCC_TOOLS_DENY")
	if src == "" {
		file := r.cfg.ToolsDenyFile
		if file == "" {
			file = DefaultToolsDenyFile
		}
		//nolint:gosec // the runner's own configuration names the file
		if b, err := os.ReadFile(file); err == nil {
			src = string(b)
		}
	}
	// An entry denies by name whatever its version: "jq@1.8.2-r0" refuses
	// every grant of jq, pinned to that version or not. A brake must not be
	// dodged by writing the version down, and resolveTools compares names,
	// so keeping the version here would only ever weaken it.
	out := map[string]bool{}
	for _, f := range strings.Fields(src) {
		name, _, _ := strings.Cut(f, "@")
		if name != "" {
			out[name] = true
		}
	}
	return out
}

func (r *Runner) resolveTools(h *spec.Harness) (pkgs, files, resolved, fetched []string, err error) {
	grants := h.Spec.Permissions.Tools.Install
	if len(grants) == 0 {
		return nil, nil, nil, nil, nil
	}
	deny := r.denyList()
	for _, g := range grants {
		name, _, _ := strings.Cut(g, "@")
		if deny[name] {
			return nil, nil, nil, nil, fmt.Errorf("tool %q is blocked on this runner (%s)", name, r.blockedWhere())
		}
	}
	cat := r.catalogOf(h.Spec.Sandbox.ImageName())
	if pkgs, files, resolved, fetched, err = r.resolveToolSet(h.Spec.Sandbox.ImageName(), cat, grants); err != nil {
		return nil, nil, nil, nil, err
	}
	return pkgs, files, resolved, fetched, nil
}

// blockedWhere names the place the brake is worn, so the error points a
// person at the page that shows it: the runner's own page, Blocked tools
// tab. The runner process knows its target ("local" or "server:<name>"),
// and the name part of that target is the runner's name in the UI.
func (r *Runner) blockedWhere() string {
	if r.cfg.Target == "" {
		return "this runner's page, Blocked tools tab"
	}
	return "Runners > " + strings.TrimPrefix(r.cfg.Target, "server:") + " > Blocked tools"
}

// resolveToolSet resolves the grants against the image's catalog and, for
// what the catalog does not offer, against the mirror - fetched into the
// cache and verified, so the files are there when the job starts.
//
// One grant from the mirror moves the whole job there, resolving the
// catalog's own tools against the mirror too. The reason is the drive: a
// job that fetches anything stages its own tool drive, and the image's
// catalog drive is not attached then - the guest installs every file the
// task names from the one drive it is given (ADR-0026). A file the task
// names that the staged drive does not carry is a file the guest cannot
// open, which is how a [curl, jq] job died on "zlib … (no such package)":
// curl resolved from the catalog, only jq was fetched, and curl's chain
// named files the staged drive never held. A job the catalog can serve
// whole still rides the image's drive and asks the mirror for nothing, so
// an offline runner keeps working.
func (r *Runner) resolveToolSet(image string, cat *tools.Catalog, grants []string) (pkgs, files, resolved, fetched []string, err error) {
	// Which grant first needs the mirror, if any: one does, all do.
	onMirror := ""
	if cat == nil {
		if len(grants) > 0 {
			onMirror = grants[0]
		}
	} else {
		for _, g := range grants {
			if _, _, err := cat.Resolve([]string{g}); err != nil {
				onMirror = g
				break
			}
		}
	}
	if onMirror == "" {
		for _, g := range grants {
			p2, f2, err := cat.Resolve([]string{g})
			if err != nil {
				return nil, nil, nil, nil, err
			}
			rv, err := cat.Resolved([]string{g})
			if err != nil {
				return nil, nil, nil, nil, err
			}
			pkgs = append(pkgs, p2...)
			files = append(files, f2...)
			resolved = append(resolved, rv...)
		}
		slices.Sort(pkgs)
		pkgs = slices.Compact(pkgs)
		slices.Sort(files)
		files = slices.Compact(files)
		return pkgs, files, resolved, nil, nil
	}
	src := r.cfg.ToolSources[image]
	if src.Mirror == "" || len(src.Repos) == 0 {
		name, _, _ := strings.Cut(onMirror, "@")
		return nil, nil, nil, nil, fmt.Errorf("runner: tool %q is not offered by this runner's image and no mirror is configured", name)
	}
	// Every repository's index is verified on its own and kept on its
	// own, so a repository that is down does not decide the fate of a
	// pick another repository carries (ADR-0027).
	ixs, err := r.repoIndexes(context.Background(), image)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if ixs == nil {
		name, _, _ := strings.Cut(onMirror, "@")
		return nil, nil, nil, nil, fmt.Errorf("runner: tool %q is not offered by this runner's mirror: none of its repositories answered", name)
	}
	for _, g := range grants {
		// A pinned grant keeps its version: the mirror must carry that
		// exact one, and a silent upgrade of a pinned pick is refused -
		// the same promise the catalog path gives (ADR-0026).
		name, ver, pinned := strings.Cut(g, "@")
		p, ok := ixs.Lookup(name, ver)
		if !ok {
			if pinned {
				return nil, nil, nil, nil, fmt.Errorf("runner: tool %s is not offered by this runner's mirror at version %s", name, ver)
			}
			return nil, nil, nil, nil, fmt.Errorf("runner: tool %q is not offered by this runner's mirror", name)
		}
		f2, err := ixs.Fetch(context.Background(), r.cfg.ToolCache, name, p.Version, nil, tools.FetchOpts{})
		if err != nil {
			return nil, nil, nil, nil, err
		}
		// The pick is named; the files it needs are the closure Fetch
		// returned, dependencies included, and apk resolves those. They
		// are all fetched, so the staged drive carries every one.
		pkgs = append(pkgs, p.Name)
		files = append(files, f2...)
		fetched = append(fetched, f2...)
		r.activityAdd(ActivityToolFetch("", "", image, p.Name))
		resolved = append(resolved, p.Name+"@"+p.Version)
	}
	// The catalog's own order was sorted and deduplicated; keep it, so
	// the task and its record read the same way whoever resolved them.
	slices.Sort(pkgs)
	pkgs = slices.Compact(pkgs)
	slices.Sort(files)
	files = slices.Compact(files)
	return pkgs, files, resolved, fetched, nil
}

func needsNetwork(h *spec.Harness) bool {
	p := h.Spec.Permissions
	return len(p.Network.Egress) > 0 || len(p.Credentials) > 0 || p.Subagents.Max > 0 || len(h.Spec.MCP.Servers) > 0 || len(h.Spec.A2A.Agents) > 0
}

// enqueueOpts: scheduleID and loop are set for runs started by a
// schedule, parent for subagents.
type enqueueOpts struct {
	scheduleID string
	loop       *TaskLoop
	parent     *job
	// catalog is the supervisor's own: the agents it may watch, set when the
	// job is built so a supervisor that acts in its first second already sees
	// them.
	catalog map[string]*spec.Harness
}

// runtimeVersion returns the version the image carries for h's runtime, as
// the image's harnesses.json manifest reported it at start (catalogue phase
// 1), or nil: an image without a manifest, or one that does not list h's
// runtime, records no version. Nothing is ever guessed, and the returned
// entry is a copy: the job keeps the version it was submitted with even
// after an update replaces what the images carry.
func (r *Runner) runtimeVersion(h *spec.Harness) *HarnessVersion {
	r.harnessMu.RLock()
	defer r.harnessMu.RUnlock()
	for _, e := range r.cfg.Harnesses[h.Spec.Sandbox.ImageName()] {
		if e.Name == h.Spec.Runtime {
			return &e
		}
	}
	return nil
}

// enqueue queues a checked harness as a job.
func (r *Runner) enqueue(h *spec.Harness, o enqueueOpts) (string, error) {
	needsNet := needsNetwork(h)
	if needsNet && r.cfg.Egress == nil { // check does this too; never call a missing factory
		return "", errors.New("runner: network access is not configured on this runner")
	}
	if h.Spec.Supervise != nil && !needsNet {
		// The supervise API is mounted behind the egress proxy's local
		// handler; without network there is no door to mount it behind,
		// and the supervisor would run with a power it cannot use.
		// Validation makes this unreachable today (a supervisor is a live
		// session, so it names a model, and policy pins its egress to that
		// model's host) - an invariant spread over three packages. This
		// guard keeps it true where it is actually needed, at the place
		// that depends on it.
		return "", errors.New("runner: a supervisor needs its model egress to reach its supervise API")
	}
	diskMiB := 0
	if r.cfg.Results != nil {
		diskMiB = h.Spec.Sandbox.DiskMiB
	}
	pkgs, files, resolved, fetched, err := r.resolveTools(h)
	if err != nil {
		return "", err
	}
	// The fetched packages travel with the job: the provider builds them
	// into the staging directory as tools.ext4, and the helper links that
	// into the jail (ADR-0026).
	var toolPackages []sandbox.ToolPackage
	for _, name := range fetched {
		data, ok := r.cfg.ToolCache.GetByName(name)
		if !ok {
			return "", fmt.Errorf("runner: fetched tool %q is no longer in the cache", name)
		}
		toolPackages = append(toolPackages, sandbox.ToolPackage{Name: name, Data: data})
	}
	var taskTools *TaskTools
	if len(files) > 0 {
		taskTools = &TaskTools{Packages: pkgs, Files: files}
		for _, g := range h.Spec.Permissions.Tools.Install {
			if strings.Contains(g, "@") {
				taskTools.Pinned = append(taskTools.Pinned, g)
			}
		}
	}
	// The secrets go into this job's task, and nowhere else: not into the
	// job's record, and its console shows them masked.
	var secrets []TaskSecret
	var masked []string
	if len(h.Spec.Permissions.Secrets) > 0 {
		if r.cfg.Secrets == nil { // check does this too
			return "", errors.New("runner: this runner keeps no secrets")
		}
		values, err := r.cfg.Secrets(h)
		if err != nil {
			return "", err
		}
		for _, s := range h.Spec.Permissions.Secrets {
			secrets = append(secrets, TaskSecret{Name: s.Name, Env: s.Env, File: s.File, Value: values[s.Name]})
			masked = append(masked, values[s.Name])
		}
	}
	task, err := taskFor(h, o.loop, taskTools, secrets, o.catalog)
	if err != nil {
		return "", err
	}

	r.mu.Lock()
	switch {
	case r.closed:
		r.mu.Unlock()
		return "", ErrClosed
	case r.killed:
		r.mu.Unlock()
		return "", ErrKilled
	}
	if p := o.parent; p != nil {
		if err := r.reserveSubagentLocked(p); err != nil {
			r.mu.Unlock()
			return "", err
		}
	}
	id := r.cfg.NewID()
	for r.jobs[id] != nil { // a stored job may hold it
		id = r.cfg.NewID()
	}
	var (
		network *sandbox.Network
		hostRep egress.HostErrorReporter
		meter   *budget.Meter
		j       *job
		api     *agentAPI
		mcpAPIs *mcpAPI
		sessAPI *sessionAPI
		supAPI  *superviseAPI
	)
	if needsNet {
		if o.parent != nil {
			meter = o.parent.meter // one budget for the whole tree
		} else {
			meter = budget.New(budget.Limits{MaxTokens: h.Spec.Budget.MaxTokens, MaxCostUSD: h.Spec.Budget.MaxCostUSD},
				r.price(h), func(reason string) { r.stopOverBudget(j, reason) })
			// The budget warns before it stops (ADR-0034 phase 2).
			meter.OnWarn(func(pct int) { r.activityAdd(ActivityBudget(activityJobID(id), h.Metadata.Name, true, pct)) })
		}
		ej := EgressJob{Harness: h, JobID: id, Meter: meter,
			Approve:  func(ctx context.Context, req ApprovalRequest) error { return r.awaitApproval(ctx, j, req) },
			Activity: r.egressActivity(id, h.Metadata.Name, masked)}
		local := http.NewServeMux()
		if h.Spec.Permissions.Subagents.Max > 0 {
			api = &agentAPI{r: r}
			local.Handle("/hcc/v1/agents", api)
			local.Handle("/hcc/v1/agents/", api)
		}
		if servers := pluginServers(h); len(servers) > 0 {
			mcpAPIs = &mcpAPI{r: r, servers: servers}
			local.Handle("/hcc/v1/mcp/", mcpAPIs)
		}
		if h.Spec.Session != nil {
			sessAPI = &sessionAPI{r: r}
			local.Handle("/hcc/v1/session/", sessAPI)
		}
		if h.Spec.Supervise != nil {
			supAPI = &superviseAPI{r: r}
			local.Handle("/hcc/v1/supervise/", supAPI)
		}
		if api != nil || mcpAPIs != nil || sessAPI != nil || supAPI != nil {
			ej.Local = local
		}
		proxy, err := r.cfg.Egress(ej)
		if err != nil {
			r.releaseSubagentLocked(o.parent)
			r.mu.Unlock()
			return "", fmt.Errorf("runner: egress proxy: %w", err)
		}
		network = &sandbox.Network{Proxy: proxy}
		if rep, ok := proxy.(egress.HostErrorReporter); ok {
			hostRep = rep
		}
	}
	// A subagent ends with its parent: its context is the parent's.
	base := r.root
	if o.parent != nil {
		base = o.parent.ctx
	}
	ctx, cancel := context.WithCancel(base)
	j = &job{
		Job: Job{ID: id, Harness: h.Metadata.Name, Model: modelName(h), State: StateQueued,
			Created: r.cfg.Now(), Schedule: o.scheduleID, Session: h.Spec.Session != nil,
			Supervisor: h.Spec.Supervisor, Supervise: initialSupervise(h, o.catalog),
			Tools: resolved, Prompt: h.Spec.Prompt},
		ctx:     ctx,
		cancel:  cancel,
		harness: h,
		parent:  o.parent,
		catalog: o.catalog,
		spec: sandbox.Spec{
			ID:           id,
			ToolPackages: toolPackages,
			Image:        h.Spec.Sandbox.ImageName(),
			Task:         task,
			CPUs:         h.Spec.Sandbox.CPUs,
			MemoryMiB:    h.Spec.Sandbox.MemoryMiB,
			Timeout:      h.Spec.Sandbox.Timeout.Duration,
			Network:      network,
			DiskMiB:      diskMiB,
			Tools:        taskTools != nil,
		},
		meter:    meter,
		masked:   masked,
		reporter: hostRep,
	}
	if h.Spec.Session != nil {
		// The session masks exactly what the console masks (ADR-0020).
		j.session = newSessionLog(masked)
		if w := r.sessions; w != nil {
			j.session.sink = func(line []byte) { w.add(id, line) }
		}
		j.notify = make(chan struct{}, 1)
	}
	if diskMiB > 0 {
		j.spec.Collect = func(disk io.Reader) error { return r.collect(j, disk) }
	}
	if api != nil {
		api.parent = j // before the guest exists, under r.mu
	}
	if mcpAPIs != nil {
		mcpAPIs.job = j
	}
	if sessAPI != nil {
		sessAPI.j = j // before the guest exists, under r.mu
	}
	if supAPI != nil {
		supAPI.job = j // its catalog is the job's, so it is set with the job
	}
	r.jobs[id] = j
	if p := o.parent; p != nil {
		j.Parent = p.ID
		p.children = append(p.children, j)
		// Ahead of jobs that are not subagents: a parent holds a slot
		// while it waits for its helpers.
		i := slices.IndexFunc(r.queue, func(q *job) bool { return q.parent == nil })
		if i < 0 {
			i = len(r.queue)
		}
		r.queue = slices.Insert(r.queue, i, j)
	} else {
		r.queue = append(r.queue, j)
	}
	r.wg.Add(1)
	r.emitLocked(j, Event{JobID: id, Harness: j.Harness, To: StateQueued, At: j.Created})
	r.save(j.snapshot())
	r.mu.Unlock()

	r.dispatch()
	return id, nil
}

// dispatch starts queued jobs, oldest first, while slots are free.
func (r *Runner) dispatch() {
	r.mu.Lock()
	var start []*job
	for r.running < r.cfg.MaxConcurrent && len(r.queue) > 0 {
		j := r.queue[0]
		if r.imageHeld(j.spec.Image) {
			break // held for an update: it starts the moment the hold is off
		}
		r.queue = r.queue[1:]
		r.running++
		start = append(start, j)
	}
	r.mu.Unlock()
	for _, j := range start {
		go r.execute(j)
	}
}

func (r *Runner) execute(j *job) {
	defer func() {
		j.cancel()
		r.mu.Lock()
		r.running--
		r.mu.Unlock()
		r.wg.Done()
		r.dispatch()
	}()

	r.transition(j, StateProvisioning, "")
	// The version is read when the VM boots, not when the job was
	// submitted: a job held across a swap starts on the version the swap
	// left, and so does one the queue held for concurrency.
	r.refreshHarness(j.spec.Image)
	r.mu.Lock()
	j.RuntimeVersion = r.runtimeVersion(j.harness)
	r.mu.Unlock()
	if j.ctx.Err() != nil {
		msg := "cancelled before start"
		if parentEnded(j) {
			msg = "cancelled: its parent agent ended"
		}
		if r.stoppedByAll(j) {
			msg = stoppedByAll
		}
		r.transition(j, StateCancelled, msg)
		return
	}
	r.transition(j, StateRunning, "")

	result := &resultWatcher{}
	r.mu.Lock()
	j.watch = result
	r.mu.Unlock()
	console := r.cfg.Console(j.ID)
	masked := newMaskWriter(io.MultiWriter(console, result), j.masked)
	out := newStreamWriter(masked, j.masked)
	res, err := r.cfg.Provider.Run(j.ctx, j.spec, out)
	if cerr := errors.Join(out.Close(), masked.Close()); cerr != nil && err == nil {
		err = fmt.Errorf("console: %w", cerr)
	}
	// The task held the secrets; the job no longer needs them.
	r.mu.Lock()
	j.spec.Task, j.masked = nil, nil
	r.mu.Unlock()
	if c, ok := console.(io.Closer); ok {
		if cerr := c.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("console: %w", cerr)
		}
	}
	r.mu.Lock()
	j.LoopDone = result.loopDone()
	j.Tools = result.withKept(j.Tools)
	r.mu.Unlock()
	switch {
	case err != nil:
		r.transition(j, StateFailed, err.Error())
	case res.Outcome == sandbox.OutcomeExited && result.exitCode() > 0:
		// A turn limit the agent reached is a budget it ran out of, not a
		// crash, so it ends the job the way a budget stop does. Claude
		// Code prints the line on its own stdout between the markers, so
		// it is read from the console rather than guessed - and only when
		// the harness set a limit, because then it is this agent's limit
		// to speak of.
		if n, ok := result.turnLimit(); ok && j.harness != nil && j.harness.Spec.Budget.MaxTurns > 0 {
			if n == 0 { // the stream says that it is the limit, not which
				n = j.harness.Spec.Budget.MaxTurns
			}
			turns := fmt.Sprintf("%d agent turns", n)
			if n == 1 {
				turns = "1 agent turn"
			}
			r.setLimit(j, "turns")
			r.transition(j, StateOverBudget, "stopped after "+turns+
				", the limit this agent has (each tool call is a turn). Raise Max turns in Settings if it needs more.")
			return
		}
		// The agent's stdout is the answer; when it printed nothing and
		// the run failed, the error (the agent's stderr, kept out of the
		// answer) is what the person needs, so it goes into the message.
		// The stderr is agent text: masked on the way in (the console's
		// maskWriter) and safetext'd here - safetext.Line, the job-error
		// path, the same Write core the answer's console text goes
		// through (control/server.go's safetext.String). Tools that
		// would not install say so instead: the agent never started.
		r.transition(j, StateFailed, exitFailMessage(result.exitCode(),
			result.toolsError(), result.agentOutput(), result.stderrTail()))
	case res.Outcome == sandbox.OutcomeExited:
		r.transition(j, StateSucceeded, "")
	case res.Outcome == sandbox.OutcomeTimedOut:
		r.transition(j, StateTimedOut, fmt.Sprintf("stopped after %s", j.spec.Timeout))
	case res.Outcome == sandbox.OutcomeKilled && r.overBudgetReason(j) != "":
		r.setLimit(j, "budget")
		r.transition(j, StateOverBudget, "budget exceeded: "+r.overBudgetReason(j))
	case res.Outcome == sandbox.OutcomeKilled && r.stoppedByAll(j):
		r.transition(j, StateCancelled, stoppedByAll)
	case res.Outcome == sandbox.OutcomeKilled && parentEnded(j):
		r.transition(j, StateCancelled, "stopped: its parent agent ended")
	case res.Outcome == sandbox.OutcomeKilled:
		r.transition(j, StateCancelled, "stopped")
	default:
		r.transition(j, StateFailed, "sandbox reported "+res.Outcome.String())
	}
}

// stoppedByAll is why a job ended that Stop all took down with the rest.
const stoppedByAll = "Stop all stopped every job on this runner"

func (r *Runner) stoppedByAll(j *job) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return j.stopAll
}

// setLimit says which kind of limit a job hit, before it moves to the state
// that says it stopped. Under the lock, like every other write to a job.
func (r *Runner) setLimit(j *job, limit string) {
	r.mu.Lock()
	j.Limit = limit
	r.mu.Unlock()
}

func (r *Runner) transition(j *job, to State, msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.transitionLocked(j, to, msg)
}

// transitionLocked moves j to state if allowed (otherwise it is a no-op)
// and emits the event. Emitting under the lock keeps every job's events
// in order.
func (r *Runner) transitionLocked(j *job, to State, msg string) {
	from := j.State
	if !canTransition(from, to) {
		return
	}
	now := r.cfg.Now()
	j.State = to
	// A supervisor hears about its agents from here, the one place a state
	// changes, so no path can move a job without the notice going too.
	r.noticeSupervisorLocked(j, to, msg)
	if to == StateRunning && j.Started.IsZero() { // not again after an approval
		j.Started = now
	}
	if to.Terminal() {
		j.Finished = now
		if to != StateSucceeded {
			j.Error = msg
		}
		// Freeze the last host streak onto the job before it is saved, so
		// the finished record still shows what the model server was doing
		// (a 503 that never cleared, or a rejected key) after the proxy is
		// gone. An empty streak saves nothing.
		if j.reporter != nil {
			if he := j.reporter.HostErrors(); len(he) > 0 {
				j.HostErrors = he
			}
		}
		// A session that ended has nothing left to wait for: its idle
		// timer must not fire afterwards.
		r.stopIdleLocked(j)
	}
	r.emitLocked(j, Event{JobID: j.ID, Harness: j.Harness, From: from, To: to, At: now, Message: msg})
	if to.Terminal() {
		// The job's pending egress counts roll first, so the state that
		// ends the run is the last word a person reads about it.
		r.rollActivityJob(j.ID)
	}
	r.activityAdd(ActivityJobState(j.ID, j.Harness, from, to))
	r.save(j.snapshot())
	if to.Terminal() && j.Schedule != "" {
		r.runEndedLocked(j)
	}
	if to.Terminal() && len(j.children) > 0 {
		r.endChildrenLocked(j)
	}
}

// endChildrenLocked stops a finished job's subagents: queued ones never
// start, running ones are stopped (their contexts derive from the
// parent's, cancelled here at the latest).
func (r *Runner) endChildrenLocked(j *job) {
	j.cancel()
	// Queued jobs have no children, so this does not recurse into
	// cancelQueuedLocked while it walks the queue.
	r.cancelQueuedLocked(func(q *job) bool { return q.parent == j }, "cancelled: its parent agent ended")
}

// parentEnded reports whether j is a subagent whose parent ended (or is
// ending: its context is cancelled before its state changes).
func parentEnded(j *job) bool {
	return j.parent != nil && j.parent.ctx.Err() != nil
}

// Prune forgets finished jobs, oldest first, that finished more than
// maxAge ago or exceed maxJobs (0: no limit), deleting them from the
// Store. Unfinished jobs are never pruned. It returns the pruned IDs.
func (r *Runner) Prune(maxJobs int, maxAge time.Duration) []string {
	r.mu.Lock()
	var done []*job
	for _, j := range r.jobs {
		if j.State.Terminal() {
			done = append(done, j)
		}
	}
	slices.SortFunc(done, func(a, b *job) int { return a.Created.Compare(b.Created) })
	now := r.cfg.Now()
	var pruned []string
	for i, j := range done {
		tooMany := maxJobs > 0 && len(done)-i > maxJobs
		tooOld := maxAge > 0 && now.Sub(j.Finished) > maxAge
		if tooMany || tooOld {
			delete(r.jobs, j.ID)
			pruned = append(pruned, j.ID)
		}
	}
	r.mu.Unlock()
	if r.sessions != nil {
		r.sessions.forget(pruned) // no line may land in a directory being removed
	}
	if r.cfg.Store != nil {
		for _, id := range pruned {
			if err := r.cfg.Store.Delete(id); err != nil {
				r.cfg.Log.Error("pruned job not deleted", "job", id, "err", err)
			}
		}
	}
	return pruned
}

// cancelQueuedLocked removes the queued jobs for which match returns true
// and cancels them. They never reach the provider.
func (r *Runner) cancelQueuedLocked(match func(*job) bool, msg string) {
	remaining := r.queue[:0]
	for _, j := range r.queue {
		if !match(j) {
			remaining = append(remaining, j)
			continue
		}
		j.cancel()
		r.transitionLocked(j, StateCancelled, msg)
		r.wg.Done()
	}
	r.queue = remaining
}

// Cancel stops one job, queued or running.
func (r *Runner) Cancel(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, ok := r.jobs[id]
	if !ok {
		return ErrNotFound
	}
	// Always cancel the context: a job dispatch already took off the queue
	// still reads "queued" until execute moves it on, and execute checks
	// the context before starting the sandbox.
	j.cancel()
	r.cancelQueuedLocked(func(q *job) bool { return q == j }, "cancelled while queued")
	return nil
}

// KillAll is the kill switch: it stops every queued and running job and
// refuses new ones until Resume is called.
func (r *Runner) KillAll() {
	r.mu.Lock()
	r.killed = true
	r.pauseAllLocked("paused by the kill switch", PausedByStopAll)
	r.cancelQueuedLocked(func(*job) bool { return true }, stoppedByAll)
	for _, j := range r.jobs {
		j.stopAll = j.stopAll || !j.State.Terminal()
	}
	cancel := r.cancelRoot
	r.root, r.cancelRoot = context.WithCancel(context.Background())
	hooks := slices.Clone(r.onKill)
	r.mu.Unlock()
	cancel()
	for _, fn := range hooks {
		fn()
	}
}

// OnKill registers fn to be called by every KillAll, so that what runs
// besides jobs (plugins) stops too.
func (r *Runner) OnKill(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onKill = append(r.onKill, fn)
}

// Resume accepts new jobs again after KillAll.
func (r *Runner) Resume() {
	r.mu.Lock()
	r.killed = false
	r.mu.Unlock()
}

// sessionCloseWait bounds how long a shutdown waits for the last lines of
// the conversations to reach the disk.
const sessionCloseWait = 5 * time.Second

// Shutdown stops all jobs, refuses new ones and waits for every job to
// finish (or ctx to end).
func (r *Runner) Shutdown(ctx context.Context) error {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.stopOnce.Do(func() {
		close(r.stopScheduler)
		close(r.activityRollStop)
	})
	<-r.schedulerDone
	// Not KillAll: shutting down must not pause the schedules, which
	// continue when the runner starts again.
	r.mu.Lock()
	r.killed = true
	for _, j := range r.jobs {
		if j.session != nil && !j.State.Terminal() {
			j.session.closing(stoppedNotice)
		}
	}
	r.cancelQueuedLocked(func(*job) bool { return true }, "cancelled: the runner is shutting down")
	cancel := r.cancelRoot
	r.root, r.cancelRoot = context.WithCancel(context.Background())
	r.mu.Unlock()
	cancel()
	done := make(chan struct{})
	go func() { r.wg.Wait(); close(done) }()
	if r.sessions != nil {
		defer r.sessions.close()
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("runner: shutdown: %w", ctx.Err())
	}
}

// Status reports the runner's configuration and load.
func (r *Runner) Status() Status {
	for _, image := range r.imageNames() {
		r.refreshHarness(image)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	images := r.imageNames()
	slices.Sort(images)
	var offered map[string][]string
	for _, name := range images {
		if cat := r.catalogOf(name); cat != nil {
			if offered == nil {
				offered = map[string][]string{}
			}
			offered[name] = cat.Packages()
		}
	}
	// The harness manifests are copied, never aliased: Status is a snapshot
	// the caller may keep while the runner goes on.
	var harnesses map[string][]HarnessVersion
	r.harnessMu.RLock()
	for name, entries := range r.cfg.Harnesses {
		if len(entries) == 0 {
			continue
		}
		if harnesses == nil {
			harnesses = map[string][]HarnessVersion{}
		}
		cp := make([]HarnessVersion, len(entries))
		copy(cp, entries)
		harnesses[name] = cp
	}
	r.harnessMu.RUnlock()
	// A waiting session is inside Running already; counting it apart is
	// what lets the UI say "2 of 2 · 2 sessions waiting for you" instead
	// of a full runner with no explanation.
	waiting := 0
	for _, j := range r.jobs {
		if j.State == StateWaiting || j.State == StateAwaitingApproval {
			waiting++
		}
	}
	// The previous images are the runner's own files; asking is a stat and
	// a read of one small file, and the menu offers a roll back only where
	// there is something to roll back to.
	var prev map[string]string
	if r.cfg.HarnessPrev != nil {
		for _, image := range images {
			if v, ok := r.cfg.HarnessPrev(image); ok {
				if prev == nil {
					prev = map[string]string{}
				}
				prev[image] = v
			}
		}
	}
	st := Status{
		Target: r.cfg.Target, Arch: r.cfg.Arch, Images: images, MaxConcurrent: r.cfg.MaxConcurrent, MaxDiskMiB: r.cfg.MaxDiskMiB,
		Running: r.running, Queued: len(r.queue), Waiting: waiting,
		Killed: r.killed, Schedules: len(r.schedules), Tools: offered, Harnesses: harnesses,
		HarnessUpdates:      r.harnessUpdates(),
		HarnessUpdateEvents: r.harnessUpdateEvents(),
		ImageHolds:          r.imageHolds(),
		HarnessPrev:         prev,
		AddableImages:       r.addableImages(),
		RemovableImages:     r.removableImages(),
		LastContact:         r.lastContact, ContactTimeout: contactTimeout(r.cfg.ContactTimeout),
	}
	if r.cfg.ToolCache != nil {
		tc := r.toolCacheStatus()
		st.ToolCache = &tc
	}
	return st
}

// RecordUpdatePhase wears the phase a running build reports, so the state
// says where the build is while it runs. A phase for an update that is not
// building is dropped: the log and the readers wear the states, not phases.
func (r *Runner) RecordUpdatePhase(image, phase string) {
	r.updateMu.Lock()
	defer r.updateMu.Unlock()
	st, ok := r.updates[image]
	if !ok || st.State != HarnessUpdateBuilding || st.Phase == phase {
		return
	}
	st.Phase = phase
	// The cache line is kept past the build: a failed update wears it, so
	// the page says how much a retry would skip.
	if strings.HasPrefix(phase, cachePhasePrefix) {
		st.Cached = phase
	}
	r.updates[image] = st
	// The phase text is the build script's own; only the closed mapping's
	// words reach the ring, and only when the word changes.
	r.activityUpdatePhase(image, "", phase)
}

// Get returns a snapshot of one job.
func (r *Runner) Get(id string) (Job, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, ok := r.jobs[id]
	if !ok {
		return Job{}, false
	}
	return j.snapshot(), true
}

func (j *job) snapshot() Job {
	s := j.Job
	if j.meter != nil {
		u := j.meter.Usage()
		s.Usage = &u
	}
	// While the job runs, read the live host streaks from its proxy; once
	// it is terminal the streak was frozen onto j.HostErrors at the
	// transition and persists, so the record keeps showing it.
	if j.reporter != nil && !j.State.Terminal() {
		s.HostErrors = j.reporter.HostErrors()
	}
	return s
}

// collect stores a job's results. A problem with them is reported on the
// job, not as a failed run: the agent did finish.
func (r *Runner) collect(j *job, disk io.Reader) error {
	sum, err := r.cfg.Results(j.ID, disk, int64(j.spec.DiskMiB)<<20)
	res := &Results{Summary: sum}
	if err != nil {
		res.Error = err.Error()
	}
	r.mu.Lock()
	j.Results = res
	r.mu.Unlock()
	return nil
}

// price is the price of h's model, if the runner knows it.
func (r *Runner) price(h *spec.Harness) *budget.Price {
	if h.Spec.Model == nil {
		return nil
	}
	r.priceMu.RLock()
	defer r.priceMu.RUnlock()
	if p, ok := r.pricing[h.Spec.Model.Name]; ok {
		return &p
	}
	return nil
}

// SetPricing wears a new price table without a restart (ADR-0030): the
// jobs already running keep the price they started with, because a job's
// meter holds its own price, and every job the runner starts next wears
// the new table.
func (r *Runner) SetPricing(table map[string]budget.Price) {
	r.priceMu.Lock()
	defer r.priceMu.Unlock()
	r.pricing = maps.Clone(table)
	if r.pricing == nil {
		r.pricing = map[string]budget.Price{}
	}
}

// stopOverBudget stops a job whose budget is exhausted.
func (r *Runner) stopOverBudget(j *job, reason string) {
	if j == nil {
		return
	}
	r.mu.Lock()
	if j.overBudget == "" {
		j.overBudget = reason
		r.activityAdd(ActivityBudget(activityJobID(j.ID), j.Harness, false, 0))
	}
	r.mu.Unlock()
	j.cancel()
}

func (r *Runner) overBudgetReason(j *job) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return j.overBudget
}

// List returns snapshots of all jobs, oldest first.
func (r *Runner) List() []Job {
	r.mu.Lock()
	out := make([]Job, 0, len(r.jobs))
	for _, j := range r.jobs {
		out = append(out, j.snapshot())
	}
	r.mu.Unlock()
	slices.SortStableFunc(out, func(a, b Job) int { return a.Created.Compare(b.Created) })
	return out
}

// Subscribe returns a stream of events and a function to stop it.
// Delivery never blocks the runner: a subscriber that falls more than
// buffer events behind loses events.
func (r *Runner) Subscribe(buffer int) (<-chan Event, func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.subscribeLocked(buffer)
}

func (r *Runner) subscribeLocked(buffer int) (<-chan Event, func()) {
	ch := make(chan Event, max(buffer, 1))
	r.subs[ch] = struct{}{}
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			r.mu.Lock()
			delete(r.subs, ch)
			r.mu.Unlock()
			close(ch)
		})
	}
}

// Watch returns job id's events so far and, atomically with that, a
// subscription to all later events (of every job; filter by JobID). A
// caller therefore sees each of the job's events exactly once, however
// late it starts watching.
func (r *Runner) Watch(id string, buffer int) (history []Event, events <-chan Event, stop func(), err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, ok := r.jobs[id]
	if !ok {
		return nil, nil, nil, ErrNotFound
	}
	ch, stop := r.subscribeLocked(buffer)
	return slices.Clone(j.history), ch, stop, nil
}

func (r *Runner) emitLocked(j *job, e Event) {
	j.history = append(j.history, e)
	for ch := range r.subs {
		select {
		case ch <- e:
		default:
		}
	}
}

// checkSupported rejects harnesses that grant something this runner
// cannot enforce yet. Running them anyway would mean running something
// other than what the user approved.
func checkSupported(h *spec.Harness) error {
	if err := policy.CheckApprovalPatterns(&h.Spec); err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	return nil
}

// resultMarker is printed by an image's init after its agent ends, e.g.
// "HCC-RESULT-END exit=0". The last one counts: init prints it after the
// agent (whose own output might contain the text) has exited.
const resultMarker = "HCC-RESULT-END exit="

// LoopDoneMarker is printed by an image's init, before the result marker,
// when a looping harness's agent reported that the whole task is done.
// Only a marker followed by a result marker counts, so the agent cannot
// fake it by printing it itself mid-run (init prints both after the
// agent exited).
const LoopDoneMarker = "HCC-LOOP-DONE"

// resultBegin is printed by an image's init right before the agent's
// own output.
const resultBegin = "HCC-RESULT-BEGIN"

// stderrPrefix marks the agent's stderr lines. An image's init streams the
// agent's stderr live between the result markers, every line prefixed with
// it, so the noise stays visible (the technical log) and out of the answer
// (the marker readers drop these lines, as they do every HCC- line). The
// runner keeps their end to explain a failed run whose agent printed
// nothing to stdout, so the error still reaches the person.
const stderrPrefix = "HCC-STDERR "

// isStderrLine says whether a console line is one of the agent's stderr
// lines: the prefix, or the bare marker (an empty stderr line trims to it).
func isStderrLine(line string) bool {
	if !strings.HasPrefix(line, stderrPrefix) {
		return line == strings.TrimSuffix(stderrPrefix, " ")
	}
	return true
}

// maxOutput bounds the agent output kept for a parent agent (the end of
// it, where the answer usually is).
const maxOutput = 64 << 10

// maxErrTail bounds the agent's stderr kept for a failed run's message
// (the end of it, where the error usually is).
const maxErrTail = 4 << 10

// maxLine bounds a console line the watcher keeps; a stream-json line, which
// holds a whole answer, may be as long as the console lets it.
const maxLine = 4096

// resultWatcher reads the agent's exit status from the console, and
// keeps the end of the agent's output (what follows resultBegin until
// init's next marker) for a parent agent. Memory stays bounded.
type resultWatcher struct {
	mu   sync.Mutex
	line []byte
	code int // valid once seen
	seen bool
	// doneLine: the previous line was LoopDoneMarker; done: it was
	// directly followed by the result marker.
	doneLine, done bool
	// inOutput: between resultBegin and the end of the agent's output.
	inOutput, outputEnded bool
	output                []byte
	// streamed: the agent prints stream-json. said is the last thing it
	// said, final what its result line gives as the answer, atTurnLimit
	// whether that line says it stopped at --max-turns.
	streamed, atTurnLimit bool
	said, final           string
	// stderr holds the end of the agent's stderr lines (the HCC-STDERR
	// ones, prefix stripped), for a failed run's message.
	stderr []byte
	// toolsErr is init's line about tools that would not install
	// (HCC-TOOLS-ERROR), prefix stripped: the agent never started, and
	// the person needs the apk's words, not "agent exited with status 1".
	toolsErr []byte
	// toolsKept are the packages init found in the image already and left
	// as they are (HCC-TOOLS-KEPT), as name@version. Only read before the
	// agent's output begins: later the line would be the agent's own.
	toolsKept []string
}

func (w *resultWatcher) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, b := range p {
		if b != '\n' {
			if len(w.line) < maxLine || (w.line[0] == '{' && len(w.line) < maxStreamLine+maxLine) {
				w.line = append(w.line, b)
			}
			continue
		}
		raw := strings.TrimRight(string(w.line), "\r")
		line := strings.TrimSpace(raw)
		if cap(w.line) > 64<<10 {
			w.line = nil
		}
		w.line = w.line[:0]
		w.captureLine(line, raw)
		if rest, ok := strings.CutPrefix(line, resultMarker); ok {
			if n, err := strconv.Atoi(rest); err == nil {
				w.code, w.seen = n, true
				w.done = w.doneLine
			}
		}
		w.doneLine = line == LoopDoneMarker
	}
	return len(p), nil
}

// captureLine keeps the agent's output lines (raw, cut at maxLine bytes).
// The agent could print a marker to end it early; that only shortens its
// own output. The stderr lines (init prefixes them HCC-STDERR and streams
// them live) are kept apart for a failed run's message, not the answer -
// wherever they appear, before the markers included: the base image's
// init reports "no agent runtime" that way and no agent ever began
// (hcc-g6l8). An agent printing such a line on its own stdout only
// touches its own failure text, which is agent text anyway.
func (w *resultWatcher) captureLine(line, raw string) {
	switch {
	case strings.HasPrefix(line, "HCC-TOOLS-ERROR"):
		w.toolsErr = append(w.toolsErr[:0], strings.TrimSpace(strings.TrimPrefix(line, "HCC-TOOLS-ERROR"))...)
	case !w.inOutput && !w.outputEnded && strings.HasPrefix(line, "HCC-TOOLS-KEPT "):
		w.toolsKept = strings.Fields(strings.TrimPrefix(line, "HCC-TOOLS-KEPT "))
	case w.outputEnded:
	case isStderrLine(line):
		content := strings.TrimPrefix(raw, stderrPrefix)
		w.stderr = append(w.stderr, content...)
		w.stderr = append(w.stderr, '\n')
		if over := len(w.stderr) - maxErrTail; over > 0 {
			w.stderr = append(w.stderr[:0], w.stderr[over:]...)
		}
	case !w.inOutput:
		w.inOutput = line == resultBegin
	case strings.HasPrefix(line, streamPrefix):
		// Before the markers: what a tool read may contain one, and inside
		// the stream it is text.
		w.captureStream(line)
	case strings.Contains(line, "HCC-RESULT") || strings.Contains(line, LoopDoneMarker):
		w.outputEnded = true
	default:
		w.output = append(w.output, raw...)
		w.output = append(w.output, '\n')
		if over := len(w.output) - maxOutput; over > 0 {
			w.output = append(w.output[:0], w.output[over:]...)
		}
	}
}

// captureStream reads one stream-json line: only the agent's words are its
// answer, not the steps that led there.
func (w *resultWatcher) captureStream(line string) {
	w.streamed = true
	if r, ok := parseStreamResult(line); ok {
		w.final, w.atTurnLimit = tail(r.Result, maxOutput), r.Subtype == turnLimitSubtype
		return
	}
	evs, err := ParseClaudeLine([]byte(line))
	if err != nil {
		return
	}
	for _, e := range evs {
		if e.Kind == EventText {
			w.said = tail(e.Text, maxOutput)
		}
	}
}

// tail is the last n bytes of s.
func tail(s string, n int) string {
	if len(s) > n {
		s = strings.ToValidUTF8(s[len(s)-n:], "")
	}
	return s
}

// agentOutput is the end of the agent's output so far. Of an agent that
// streams its steps it is the answer, or its last words before one.
func (w *resultWatcher) agentOutput() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case !w.streamed:
		return string(w.output)
	case w.final != "":
		return w.final + "\n"
	case w.said != "":
		return w.said + "\n"
	}
	return ""
}

// turnLimit says whether the agent stopped at its turn limit, and at which if
// it named one (0 if it did not).
func (w *resultWatcher) turnLimit() (int, bool) {
	w.mu.Lock()
	streamed, at := w.streamed, w.atTurnLimit
	w.mu.Unlock()
	if streamed {
		return 0, at
	}
	return maxTurnsReached(w.agentOutput())
}

// stderrTail is the end of the agent's stderr lines (the HCC-STDERR ones
// init streamed between the markers, prefix stripped), for a failed run's
// message. "" when the agent printed no stderr. The bytes are the
// console's, already masked.
func (w *resultWatcher) stderrTail() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.stderr)
}

// toolsError is init's line about tools that would not install, prefix
// stripped: "" when the tools installed (or none were asked for). The
// bytes are the console's, already masked.
func (w *resultWatcher) toolsError() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.toolsErr)
}

// withKept gives the job's tools the versions the image really had: a
// package init left alone was not installed in the resolved version. Only a
// tool the job already names can change, and only its version.
func (w *resultWatcher) withKept(resolved []string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := slices.Clone(resolved)
	for _, k := range w.toolsKept {
		name, _, ok := strings.Cut(k, "@")
		if !ok || !spec.ValidPackage(k) {
			continue
		}
		for i, t := range out {
			if n, _, _ := strings.Cut(t, "@"); n == name {
				out[i] = k
			}
		}
	}
	return out
}

// exitFailMessage says why a run whose agent exited nonzero failed. A
// tool that would not install is the whole story - the agent never
// started - so init's line replaces the exit status rather than joining
// it. Otherwise the status speaks, and the end of the agent's stderr
// joins it only when the agent printed no answer at all.
func exitFailMessage(code int, toolsErr, agentOut, stderrTail string) string {
	if strings.TrimSpace(toolsErr) != "" {
		return "the tools could not be installed: " + safetext.Line(strings.TrimSpace(toolsErr))
	}
	msg := fmt.Sprintf("agent exited with status %d", code)
	if strings.TrimSpace(agentOut) == "" {
		if se := withoutNotices(stderrTail); se != "" {
			msg += ": " + safetext.Line(se)
		}
	}
	return msg
}

// withoutNotices is the agent's stderr without the lines Claude Code writes
// for machines ("[claude-code:unrecognized_model] {…}"): they stand there on
// every run with a model of one's own and are never why it failed.
func withoutNotices(stderr string) string {
	var kept []string
	for _, l := range strings.Split(stderr, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "[claude-code:") {
			kept = append(kept, l)
		}
	}
	return strings.Join(kept, "\n")
}

// loopDone reports whether init said the loop's task is done.
func (w *resultWatcher) loopDone() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.done
}

// exitCode is the agent's status, or 0 if the image reported none.
func (w *resultWatcher) exitCode() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.seen {
		return 0
	}
	return w.code
}

// Task is what the guest's runtime gets (as /dev/vdb). It never contains
// credentials: those are added by the egress proxy.
type Task struct {
	Runtime string     `json:"runtime"`
	Prompt  string     `json:"prompt"`
	Model   *TaskModel `json:"model,omitempty"`
	Loop    *TaskLoop  `json:"loop,omitempty"`
	Tools   *TaskTools `json:"tools,omitempty"`
	// Subagents tells the runtime it may start helper agents (ADR-0011).
	Subagents *TaskSubagents `json:"subagents,omitempty"`
	// MCP are the MCP servers the runtime configures (ADR-0014).
	MCP []TaskMCP `json:"mcp,omitempty"`
	// A2A are the A2A agents the runtime may talk to (ADR-0015).
	A2A []TaskA2A `json:"a2a,omitempty"`
	// Secrets are handed to the agent (ADR-0020).
	Secrets []TaskSecret `json:"secrets,omitempty"`
	// Env are the agent's variables that are not secret (spec.env).
	Env map[string]string `json:"env,omitempty"`
	// Forward lets programs without proxy support reach the allowed hosts
	// (ADR-0021): each host gets a loopback address in the guest, where
	// hcc-guest tcp-forward tunnels its ports through the egress proxy.
	Forward []TaskForward `json:"forward,omitempty"`
	// Session tells the guest to run the agent as a live session:
	// hcc-guest session relays its stream to the runner and its answers
	// back (ADR-0022).
	Session bool `json:"session,omitempty"`
	// Supervise marks a supervisor job and names the agents it watches
	// (ADR-0023): init gives that agent the hcc-guest supervise command and
	// two lines about what it is for. A supervisor given no agents still has
	// the section - it is a supervisor that watches nobody, not a job that
	// supervises nothing.
	Supervise *TaskSupervise `json:"supervise,omitempty"`
	// MaxTurns caps how many agent turns the job may take (spec.budget.
	// maxTurns). It caps the agent, not the model, so it is not under the
	// model; 0 is no limit and the guest adds no flag for it.
	MaxTurns int `json:"maxTurns,omitempty"`
}

// TaskSupervise is the supervisor's view of its bundle: the catalog names,
// in order, so the prompt line reads the same every time.
type TaskSupervise struct {
	Agents []string `json:"agents,omitempty"`
	// Approve: the supervisor may answer its agents' gates; init appends
	// the sentence about it to the prompt only then.
	Approve bool `json:"approve,omitempty"`
}

// TaskForward is one allowed host, its guest address and its ports.
type TaskForward struct {
	Host  string `json:"host"`
	Addr  string `json:"addr"`
	Ports []int  `json:"ports"`
}

// forwardsFor lists the exact hosts of h's egress allowlist with their
// ports (wildcards cannot be listed; proxy-aware programs reach those),
// each with its own address in 127.77.0.0/16.
func forwardsFor(h *spec.Harness) []TaskForward {
	var out []TaskForward
	index := map[string]int{}
	for _, r := range h.Spec.Permissions.Network.Egress {
		if strings.HasPrefix(r.Host, "*.") {
			continue
		}
		ports := r.Ports
		if len(ports) == 0 {
			ports = []int{spec.DefaultEgressPort}
		}
		i, ok := index[r.Host]
		if !ok {
			n := len(out)
			i = n
			index[r.Host] = n
			out = append(out, TaskForward{Host: r.Host, Addr: fmt.Sprintf("127.77.%d.%d", n/254, n%254+1)})
		}
		for _, p := range ports {
			if !slices.Contains(out[i].Ports, p) {
				out[i].Ports = append(out[i].Ports, p)
			}
		}
	}
	return out
}

// TaskSecret is a secret for the agent or a plugin: as the environment
// variable Env or the file File below its home.
type TaskSecret struct {
	Name  string `json:"name"`
	Env   string `json:"env,omitempty"`
	File  string `json:"file,omitempty"`
	Value string `json:"value"`
}

// TaskA2A is one A2A agent.
type TaskA2A struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// TaskMCP is one MCP server: remote (URL, configured by Type), or local -
// an installed plugin or an inline stdio server - served by the sandbox's
// proxy at /hcc/v1/mcp/<name> (Local).
type TaskMCP struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
	// Type is the server's transport ("stdio", "http", "sse" or "plugin"):
	// the guest configures a remote server as its Type says; a local one
	// is always reached over the relay, whatever the Type.
	Type string `json:"type,omitempty"`
	// Local says the relay serves this server, not the network.
	Local bool `json:"local,omitempty"`
}

// TaskSubagents tells the runtime how many helpers its whole subtree may
// start (Max).
type TaskSubagents struct {
	Max int `json:"max"`
}

// TaskTools tells the guest's init what to install from the tool
// catalog drive before the agent starts: Files, all of them from the
// catalog (it checks their names again).
type TaskTools struct {
	Packages []string `json:"packages"`
	Files    []string `json:"files"`
	// Pinned are the packages the harness names with a version
	// ("name@version"): the guest may fall back to the version the image
	// carries for the others, never for these.
	Pinned []string `json:"pinned,omitempty"`
}

// TaskLoop tells a looping harness's runtime where it is. The runtime
// reports that the whole task is done by printing LoopDoneMarker.
type TaskLoop struct {
	Iteration     int `json:"iteration"`
	MaxIterations int `json:"maxIterations"`
}

// TaskModel tells the runtime which model to ask, and where.
type TaskModel struct {
	Name          string `json:"name"`
	Endpoint      string `json:"endpoint"`
	ContextWindow int    `json:"contextWindow,omitempty"`
	// SmallModel, MaxOutputTokens and ThinkingTokens: see spec.Model.
	SmallModel      string `json:"smallModel,omitempty"`
	MaxOutputTokens int    `json:"maxOutputTokens,omitempty"`
	ThinkingTokens  int    `json:"thinkingTokens,omitempty"`
	// Effort: see spec.Model. It says how the model works, so it sits
	// under the model; empty means the runtime decides.
	Effort string `json:"effort,omitempty"`
}

// modelName is the model a harness uses, "" for none.
func modelName(h *spec.Harness) string {
	if h.Spec.Model == nil {
		return ""
	}
	return h.Spec.Model.Name
}

// initialSupervise writes a supervisor's own state on its job from the
// start: the approve limit, so the UI can show "approved today: n / N"
// before the first decision exists, and the agents it was given, so the
// grouping survives a restart (the in-memory catalog does not). A job that
// supervises nothing carries nothing.
func initialSupervise(h *spec.Harness, catalog map[string]*spec.Harness) *SuperviseState {
	su := h.Spec.Supervise
	if su == nil {
		return nil
	}
	st := &SuperviseState{}
	if su.Approve.Enabled {
		st.MaxPerDay = su.Approve.MaxPerDay
	}
	for name := range catalog {
		st.Agents = append(st.Agents, name)
	}
	slices.Sort(st.Agents)
	return st
}

func taskFor(h *spec.Harness, loop *TaskLoop, tools *TaskTools, secrets []TaskSecret, catalog map[string]*spec.Harness) ([]byte, error) {
	// A task that grants tools must name both halves: the packages the
	// guest checks afterwards, and the files it installs from. Either one
	// missing would boot the guest without a tool the harness asked for,
	// and the guest's own check reads the package list, so a task with
	// files but no packages would verify nothing. The guest refuses
	// loudly too; this refuses first.
	if tools != nil && (len(tools.Packages) == 0 || len(tools.Files) == 0) {
		return nil, errors.New("runner: tools granted without both package names and package files")
	}
	t := Task{Runtime: h.Spec.Runtime, Prompt: h.Spec.Prompt, Loop: loop, Tools: tools, Secrets: secrets, Forward: forwardsFor(h), Env: h.Spec.Env,
		Session: h.Spec.Session != nil, MaxTurns: h.Spec.Budget.MaxTurns}
	if h.Spec.Supervise != nil {
		names := make([]string, 0, len(catalog))
		for name := range catalog {
			names = append(names, name)
		}
		slices.Sort(names)
		t.Supervise = &TaskSupervise{Agents: names, Approve: h.Spec.Supervise.Approve.Enabled}
	}
	if n := h.Spec.Permissions.Subagents.Max; n > 0 {
		t.Subagents = &TaskSubagents{Max: n}
	}
	for _, s := range h.Spec.MCP.Servers {
		// An inline stdio server is local like an installed plugin: the
		// relay serves it at the proxy, and the guest reaches it there.
		t.MCP = append(t.MCP, TaskMCP{Name: s.Name, URL: s.URL, Type: s.Transport(),
			Local: s.Plugin != "" || s.Transport() == "stdio"})
	}
	for _, a := range h.Spec.A2A.Agents {
		t.A2A = append(t.A2A, TaskA2A{Name: a.Name, URL: a.URL})
	}
	if m := h.Spec.Model; m != nil {
		t.Model = &TaskModel{Name: m.Name, Endpoint: m.Endpoint, ContextWindow: m.ContextWindow,
			SmallModel: m.SmallModel, MaxOutputTokens: m.MaxOutputTokens, ThinkingTokens: m.ThinkingTokens,
			Effort: m.Effort}
	}
	b, err := json.Marshal(t)
	if err != nil {
		return nil, err
	}
	if len(b) > sandbox.MaxTaskBytes {
		return nil, fmt.Errorf("runner: task is %d bytes; the limit is %d", len(b), sandbox.MaxTaskBytes)
	}
	return b, nil
}

// maxTurnsRe is what Claude Code prints on its stdout when it stops at the
// --max-turns limit: "Error: Reached max turns (1)" in 2.1.353. The number
// is the agent's own text, so only up to nine digits are kept and the rest
// of the line is not taken from it.
var maxTurnsRe = regexp.MustCompile(`(?m)^\s*Error: Reached max turns \(([0-9]{1,9})\)\s*$`)

// maxTurnsReached is the limit Claude Code says it stopped at, from the
// agent's own output.
func maxTurnsReached(output string) (int, bool) {
	m := maxTurnsRe.FindStringSubmatch(output)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return n, true
}

func randomID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return "job-" + hex.EncodeToString(b)
}

func contactTimeout(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return d.String()
}
