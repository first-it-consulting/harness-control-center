package runner

import (
	"fmt"
	"slices"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
	"github.com/first-it-consulting/harness-control-center/internal/egress"
	"github.com/first-it-consulting/harness-control-center/internal/results"
)

// State is a job's lifecycle state.
type State string

// Job states. A job only ever moves forward, along the transitions below.
const (
	StateQueued       State = "queued"
	StateProvisioning State = "provisioning"
	StateRunning      State = "running"
	StateSucceeded    State = "succeeded"
	StateFailed       State = "failed"
	StateTimedOut     State = "timed_out"
	StateCancelled    State = "cancelled"
	// StateOverBudget: stopped because its model usage reached the
	// harness's budget.
	StateOverBudget State = "over_budget"
	// StateAwaitingApproval: running, with a request held by an approval
	// gate until a human decides.
	StateAwaitingApproval State = "awaiting_approval"
	// StateWaiting: running, its turn finished, waiting for a message
	// (live sessions). The VM and its runner slot stay in place.
	StateWaiting State = "waiting"
)

var transitions = map[State][]State{
	StateQueued:           {StateProvisioning, StateCancelled},
	StateProvisioning:     {StateRunning, StateFailed, StateCancelled},
	StateRunning:          {StateSucceeded, StateFailed, StateTimedOut, StateCancelled, StateOverBudget, StateAwaitingApproval, StateWaiting},
	StateWaiting:          {StateRunning, StateSucceeded, StateFailed, StateTimedOut, StateCancelled, StateOverBudget},
	StateAwaitingApproval: {StateRunning, StateSucceeded, StateFailed, StateTimedOut, StateCancelled, StateOverBudget},
}

// Terminal reports whether no further transition is possible.
func (s State) Terminal() bool { return len(transitions[s]) == 0 }

func canTransition(from, to State) bool {
	return slices.Contains(transitions[from], to)
}

// Job is a snapshot of one harness run.
type Job struct {
	ID      string `json:"id"`
	Harness string `json:"harness"`
	// Model is the model the job's agent uses, if any.
	Model string `json:"model,omitempty"`
	State State  `json:"state"`
	Error string `json:"error,omitempty"`
	// Limit is the kind of limit a job that stopped at one hit: "turns"
	// for spec.budget.maxTurns, "budget" for the money and token caps. The
	// UI says which from this and never from the reason's words, so the
	// two stops do not have to share a sentence. A job that stopped
	// another way, and one from a runner that has no such field, carry
	// none.
	Limit    string    `json:"limit,omitempty"`
	Created  time.Time `json:"created"`
	Started  time.Time `json:"started,omitzero"`  // zero until running
	Finished time.Time `json:"finished,omitzero"` // zero until terminal
	// Usage is the job's metered model usage (jobs with network access).
	Usage *budget.Usage `json:"usage,omitempty"`
	// Thinking is what a running turn's model is doing between words: the
	// latest reasoning-token estimate the runtime reported and when it last
	// moved. A turn that only thinks wears it, so a person sees a busy model
	// and not a dead conversation. Absent until the runtime reports reasoning.
	Thinking *Thinking `json:"thinking,omitempty"`
	// HostErrors are the hosts the run's egress is having trouble with right
	// now: a model server answering 503, or rejecting the key, while the
	// agent retries. Live while the job runs (read from the proxy), and
	// frozen to the last streak when the job ends, so the finished record
	// shows what was wrong. Absent when nothing is. The UI says which host
	// and how many times from this, never from the console's words.
	HostErrors []egress.HostError `json:"hostErrors,omitempty"`
	// Results is what the job handed back, once collected.
	Results *Results `json:"results,omitempty"`
	// Schedule is the schedule that started this job, if any.
	Schedule string `json:"schedule,omitempty"`
	// LoopDone: the run reported that its loop's task is complete.
	LoopDone bool `json:"loopDone,omitempty"`
	// Parent is the job whose agent started this one (a subagent). Its
	// Usage is the whole tree's: they share one budget.
	Parent string `json:"parent,omitempty"`
	// Session marks a live session (ADR-0022): its conversation can be
	// watched and written to while it runs.
	Session bool `json:"session,omitempty"`
	// Supervisor is the harness named by spec.supervisor when this job
	// started: the UI says "Supervised by" from the job, not from a harness
	// that may have been edited since.
	Supervisor string `json:"supervisor,omitempty"`
	// Prompt is the prompt this job ran with, as the harness held it at
	// submit: the record view of a finished run shows the words that were
	// actually sent, not whatever the harness says after an edit. The same
	// reason Supervisor is here: the record must not lie about history. A
	// job stored before this field exists has no prompt and shows none.
	Prompt string `json:"prompt,omitempty"`
	// Tools are the packages this job's agent installs, as
	// name@version, resolved when the job was built.
	Tools []string `json:"tools,omitempty"`
	// RuntimeVersion is the harness version this job ran with, as its
	// image's harnesses.json manifest reported it when the job was
	// submitted (catalogue phase 1). A job whose image has no manifest, or
	// whose runtime the manifest does not list, has none: no version is
	// ever guessed. A restored job keeps the version it ran with, not
	// whatever the images carry after an update.
	RuntimeVersion *HarnessVersion `json:"runtime,omitempty"`
	// LastEvent is when a live session last said anything, so a list of
	// sessions can be ordered and dated without reading every conversation.
	LastEvent time.Time `json:"lastEvent,omitzero"`
	// Supervise is a supervisor job's own state, and is absent on every job
	// that does not supervise. It is here rather than in memory because a
	// restart must not hand a supervisor back approvals it already spent, or
	// approving a person took away.
	Supervise *SuperviseState `json:"supervise,omitempty"`
}

// Thinking is the live reasoning estimate of a running turn, carried on the
// job from the runtime's system/thinking_tokens lines so the page can show a
// model that is thinking instead of a conversation that says nothing. It is
// a figure on the job, never a session event: a turn thinks in thousands of
// lines and the conversation is not the place they go.
type Thinking struct {
	// Tokens is the latest estimated reasoning tokens.
	Tokens int `json:"tokens"`
	// At is when that estimate last arrived.
	At time.Time `json:"at"`
	// Since is when this turn's reasoning began: a turn that thinks for two
	// minutes without a word may be stuck in it, and the page says so.
	Since time.Time `json:"since"`
}

// SuperviseState is what a supervisor job has to remember about itself.
type SuperviseState struct {
	// ApprovalsAt are the times of the approval decisions that counted
	// against this supervisor's daily limit. Denials are not listed: a
	// supervisor that refuses an action costs itself nothing, so it is never
	// pushed to approve to save its allowance.
	ApprovalsAt []time.Time `json:"approvalsAt,omitempty"`
	// ApproveRevoked: a person took approving away from this job, and it
	// stays away while the job lives.
	ApproveRevoked bool `json:"approveRevoked,omitempty"`
	// MaxPerDay is the job's own daily limit, written when it started, so
	// "approved today: n / N" reads the job and not a harness edited since.
	// Zero: approving is not enabled for this job.
	MaxPerDay int `json:"maxPerDay,omitempty"`
	// Agents are the harness names this supervisor was started with, in
	// order: the UI groups agents under their supervisor from the job, and
	// a bundle's catalog is not re-read from anywhere after a restart.
	Agents []string `json:"agents,omitempty"`
}

// Status describes a runner.
type Status struct {
	Target string `json:"target"`
	// Arch is the architecture the runner runs on: the Control Center
	// fetches the platform package the images build from, and the platform
	// package follows the architecture.
	Arch          string   `json:"arch,omitempty"`
	Images        []string `json:"images"`
	MaxConcurrent int      `json:"maxConcurrent"`
	MaxDiskMiB    int      `json:"maxDiskMiB"`
	Running       int      `json:"running"`
	Queued        int      `json:"queued"`
	// Waiting counts the jobs that hold a slot while they wait for a
	// person: a question asked or an approval held. They are inside
	// Running already - their VM stays up until the session ends - so
	// the count here says which of the running jobs are those, and a
	// full runner does not read as busy work when it is two questions
	// waiting on you.
	Waiting int `json:"waiting"`
	// Killed: the kill switch is engaged and new jobs are refused.
	Killed    bool   `json:"killed"`
	Schedules int    `json:"schedules"`
	Version   string `json:"version,omitempty"`
	// Tools are the tools each image offers ("name@version"), for images
	// with a tool catalog.
	Tools map[string][]string `json:"tools,omitempty"`
	// Harnesses are the harnesses (name + version) each image carries, as
	// its harnesses.json manifest reports them (catalogue phase 1). An
	// image without a manifest has no entry: no version is ever guessed.
	Harnesses map[string][]HarnessVersion `json:"harnesses,omitempty"`
	// HarnessUpdates are the image updates in flight or their last
	// result, by image: what the versions tab shows while an update runs.
	HarnessUpdates map[string]HarnessUpdate `json:"harnessUpdates,omitempty"`
	// HarnessUpdateEvents are the finished updates this runner remembers,
	// oldest first: who started each, when, from which version to which,
	// and the result. At most maxUpdateEvents of them.
	HarnessUpdateEvents []HarnessUpdateEvent `json:"harnessUpdateEvents,omitempty"`
	// ImageHolds are the images held for an update right now, with their
	// lease: a job queued behind one can say why it waits.
	ImageHolds map[string]ImageHold `json:"imageHolds,omitempty"`
	// HarnessPrev names, by image, the version the previous image carries
	// when one is kept beside it: the menu offers a roll back only where
	// there is something to roll back to.
	HarnessPrev map[string]string `json:"harnessPrev,omitempty"`
	// AddableImages are the images this runner does not have and could
	// build: other bases of the programs it runs (ADR-0035).
	AddableImages []string `json:"addableImages,omitempty"`
	// RemovableImages are the bases that were added and can be removed.
	RemovableImages []string `json:"removableImages,omitempty"`
	// ToolCache is what the runner has fetched from its mirror and keeps
	// between jobs (ADR-0026). Nil when the runner has no cache.
	ToolCache *ToolCache `json:"toolCache,omitempty"`
	// LastContact is when a person last reached the runner; after
	// ContactTimeout ("" if never) without, its schedules are paused.
	LastContact    time.Time `json:"lastContact"`
	ContactTimeout string    `json:"contactTimeout,omitempty"`
}

// HarnessVersion is one harness an image carries: the agent program inside
// the image (today always Claude Code) and its version, exactly as the
// image's harnesses.json manifest reports them. No version is ever guessed:
// an image built before manifests existed is reported with no version and
// Manifest false, and the UI says so instead of inventing one.
type HarnessVersion struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	// Manifest is false when the entry did not come from a manifest: the
	// runner knows the image carries this harness by its name alone, which
	// is how an image built before phase 1 still gets an update offered.
	Manifest bool `json:"manifest"`
}

// Store persists jobs. Save is called with the runner's lock held, so it
// must not call back into the runner.
type Store interface {
	Save(Job) error
	Load() ([]Job, error)
	// Delete removes a job and everything stored with it.
	Delete(id string) error
}

// DefaultMaxDiskMiB is the default for Config.MaxDiskMiB.
const DefaultMaxDiskMiB = 8192

// Results describes what a job handed back: the files of its disk
// archive that passed sanitizing.
type Results struct {
	results.Summary
	// Error says why the results are missing or incomplete.
	Error string `json:"error,omitempty"`
}

// Event reports a state change. Events are the runner's observability
// stream: every transition of every job produces exactly one.
type Event struct {
	JobID   string    `json:"jobId"`
	Harness string    `json:"harness"`
	From    State     `json:"from,omitempty"`
	To      State     `json:"to"`
	At      time.Time `json:"at"`
	Message string    `json:"message,omitempty"`
}

func (e Event) String() string {
	s := fmt.Sprintf("%s %s %s → %s", e.At.Format(time.RFC3339), e.JobID, e.From, e.To)
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}
