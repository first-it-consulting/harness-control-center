package control

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
)

// AgentView is one harness in the library together with what it is doing
// right now: what the sidebar and the All agents page show without asking
// every runner again in the browser.
//
// Status is the one word a person needs first:
//
//	needs_you  a run of it waits for a person (a session's turn, or an
//	           approval nobody decided)
//	running    queued, starting up or running
//	failed     its newest run went wrong (failed, out of time or out of budget)
//	scheduled  nothing is running; an active schedule will start one
//	idle       nothing running, nothing due, and every runner answered
//	unknown    a runner did not answer, so what is not running cannot be claimed
//
// Unknown is a status on purpose, and it is the answer whenever a runner is
// silent and nothing was positively seen: one finished run on the runner
// that did answer is not evidence that nothing is running on the one that
// did not. Positive things - a run that waits for a person, a run in
// progress, a run that failed - stay said, because they were seen.
type AgentView struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Risk        string `json:"risk,omitempty"`
	// RiskWhy are the reasons behind Risk, in the engine's own words: the
	// list shows them in the tooltip so the word is never bare (ADR-0028).
	RiskWhy []string `json:"riskWhy,omitempty"`
	// Model is the model the agent runs, from its harness: the list shows it
	// because "which model is this?" is one of the first questions asked.
	Model  string `json:"model,omitempty"`
	Target string `json:"target,omitempty"`
	// Image is the sandbox image the agent runs, from its harness: the page
	// says which harness version the image carries beside the agent.
	Image string `json:"image,omitempty"`
	// Tools are the packages the agent asks the runner to install
	// (spec.permissions.tools.install), from its harness: the Tools page
	// says per agent what it asks for and whether its runner blocks any.
	Tools []string `json:"tools,omitempty"`
	// Error says the file in the library is not a valid harness. The agent
	// stays listed: hiding it would hide the problem.
	Error  string `json:"error,omitempty"`
	Status string `json:"status"`
	// The newest run, so a row can link straight to it and date itself.
	Runner   string `json:"runner,omitempty"`
	Job      string `json:"job,omitempty"`
	JobState string `json:"jobState,omitempty"`
	// Supervisor names the harness watching this agent and Agents the ones
	// a supervisor holds, both from the newest run: the sidebar groups
	// agents under their supervisor from these, and nothing else.
	Supervisor string    `json:"supervisor,omitempty"`
	Agents     []string  `json:"agents,omitempty"`
	LastEvent  time.Time `json:"lastEvent,omitzero"`
	Finished   time.Time `json:"finished,omitzero"`
	// NextRun is when an active schedule starts the next run, if any.
	NextRun time.Time `json:"nextRun,omitzero"`
	// RunnerOffline says the runner this agent is meant for did not answer,
	// so the name shown is where it should be rather than where it was seen.
	RunnerOffline bool `json:"runnerOffline,omitempty"`
	// Waiting counts the runs of this agent that wait for a person;
	// Approvals counts the requests of its runs that wait for a decision.
	// They say how much there is to do ("2 approvals"), not just that
	// there is something.
	Waiting   int `json:"waiting,omitempty"`
	Approvals int `json:"approvals,omitempty"`
}

// TodaySpend is what today's runs cost, for the Home page's card. Known is
// false when any of today's runs used a model the runner has no price for:
// showing only the priced part would read as the whole bill, so the card is
// hidden instead. Tokens are counted either way.
type TodaySpend struct {
	CostUSD float64 `json:"costUSD"`
	Tokens  int64   `json:"tokens"`
	Known   bool    `json:"known"`
}

// todaySpend adds up the runs that started today, where "today" is the day
// of the machine the Control Center runs on, because that is the day the
// person reading the card is in. A helper run's usage is already inside its
// parent's, so helpers are left out rather than counted twice.
func todaySpend(jobs []JobView, now time.Time) TodaySpend {
	today := now.Local().Format("2006-01-02")
	out := TodaySpend{Known: true}
	for _, j := range jobs {
		if j.Parent != "" || j.Usage == nil {
			continue
		}
		if j.Created.Local().Format("2006-01-02") != today {
			continue
		}
		out.Tokens += j.Usage.InputTokens + j.Usage.OutputTokens
		if !j.Usage.CostKnown {
			out.Known = false
			continue
		}
		out.CostUSD += j.Usage.CostUSD
	}
	return out
}

// agents answers GET /api/agents. It reads the harness library and asks
// every runner once (jobs, schedules, approvals in the same pass), so one
// call is enough for the sidebar and the page. A runner that does not
// answer never fails the request: its part stays empty, it appears in
// errors, and agents nothing could be seen of come back unknown.
func (s *Server) agents(w http.ResponseWriter, r *http.Request) {
	var mu sync.Mutex
	var jobs []JobView
	var scheds []ScheduleView
	var approvals []runner.Approval
	views := s.eachRunner(r.Context(), func(ctx context.Context, c *runnerd.Client, ref RunnerRef) error {
		jl, e1 := c.List(ctx)
		sl, e2 := c.Schedules(ctx)
		al, e3 := c.Approvals(ctx)
		mu.Lock()
		for _, j := range jl {
			jobs = append(jobs, JobView{Runner: ref.Name, Job: j})
		}
		for _, sc := range sl {
			sc.Document = nil
			scheds = append(scheds, ScheduleView{Runner: ref.Name, Schedule: sc})
		}
		approvals = append(approvals, al...)
		mu.Unlock()
		return errors.Join(e1, e2, e3)
	})
	errs := map[string]string{}
	for _, v := range views {
		if v.Error != "" {
			errs[v.Name] = v.Error
		}
	}
	entries, err := s.agentEntries()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	sortJobs(jobs) // newest first, so each agent's newest run is its first row

	agents := make([]AgentView, 0, len(entries))
	for _, e := range entries {
		a := AgentView{
			Name:        e.Name,
			Description: e.Description,
			Risk:        e.Risk,
			RiskWhy:     e.RiskWhy,
			Model:       e.Model,
			Target:      e.Target,
			Image:       e.Image,
			Tools:       e.Tools,
			Error:       e.Error,
			Status:      "idle",
		}
		seen := false
		failed := false
		for _, j := range jobs {
			if j.Harness != e.Name {
				continue
			}
			if !seen { // the first is the newest
				seen = true
				a.Runner, a.Job, a.JobState = j.Runner, j.ID, string(j.State)
				a.Supervisor = j.Supervisor
				if j.Supervise != nil {
					a.Agents = j.Supervise.Agents
				}
				a.LastEvent, a.Finished = j.LastEvent, j.Finished
				failed = j.State == runner.StateFailed || j.State == runner.StateTimedOut ||
					j.State == runner.StateOverBudget
			}
			switch j.State {
			case runner.StateWaiting, runner.StateAwaitingApproval:
				a.Waiting++
			}
		}
		for _, ap := range approvals {
			if ap.Harness == e.Name {
				a.Approvals++
			}
		}
		for _, sc := range scheds {
			if sc.Harness != e.Name || sc.State != "active" {
				continue
			}
			if a.NextRun.IsZero() || sc.NextRun.Before(a.NextRun) {
				a.NextRun = sc.NextRun
			}
		}
		// Which runners could run this agent at all? Only they can say it is
		// not running: a silent runner on the other side of the house says
		// nothing about an agent that could never run there.
		cands := runnersFor(e.Target, views)
		answered := true
		var names []string
		for _, v := range cands {
			names = append(names, v.Name)
			if v.Error != "" {
				answered = false
			}
		}
		if a.Runner == "" && len(names) > 0 {
			// Nothing has run of it yet: name where it would run rather than
			// leaving a dash, and say if that runner is the silent one.
			a.Runner, a.RunnerOffline = strings.Join(names, ", "), !answered
		}
		switch {
		case a.Waiting > 0 || a.Approvals > 0:
			a.Status = "needs_you"
		case anyJobState(jobs, e.Name, runner.StateQueued, runner.StateProvisioning, runner.StateRunning):
			a.Status = "running"
		case failed:
			a.Status = "failed"
		case !answered:
			// Nothing positive was seen and a runner that could be running
			// this one stayed silent: the absence of a run is not something
			// anybody checked.
			a.Status = "unknown"
		case !a.NextRun.IsZero():
			a.Status = "scheduled"
		}
		_ = seen // seen is only here to keep the reading honest: nothing above claims an absence
		agents = append(agents, a)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"agents": agents,
		"errors": errs,
		"today":  todaySpend(jobs, time.Now()),
	})
}

// runnersFor lists the runners that could run a harness with this target.
// "local" means a runner on this machine; "server:<name>" means one runner,
// matched by its name or the ssh host it is reached at. A target nothing
// matches - or none at all - leaves every runner a candidate, because then
// any of them could still be the one.
func runnersFor(target string, views []RunnerView) []RunnerView {
	host, remote := strings.CutPrefix(target, "server:")
	var out []RunnerView
	for _, v := range views {
		switch {
		case remote && (v.Name == host || sshHost(v.SSH) == host):
			out = append(out, v)
		case !remote && target == "local" && v.SSH == "":
			out = append(out, v)
		case !remote && strings.HasPrefix(target, "local:") && v.SSH == "" && v.Name == strings.TrimPrefix(target, "local:"):
			out = append(out, v)
		}
	}
	if len(out) > 0 || target == "" {
		return out
	}
	// A target that names a kind of runner nobody has - a "local" agent with
	// no local runner, or "server:x" with no such runner - can run nowhere,
	// so no runner is a candidate and none can be blamed for what it does
	// not say.
	return nil
}

// sshHost is the host part of an ssh target ("user@host" or "host").
func sshHost(ssh string) string {
	_, host, found := strings.Cut(ssh, "@")
	if !found {
		return ssh
	}
	return host
}

// anyJobState says whether any run of the harness is in one of the states.
func anyJobState(jobs []JobView, harness string, states ...runner.State) bool {
	for _, j := range jobs {
		if j.Harness != harness {
			continue
		}
		for _, st := range states {
			if j.State == st {
				return true
			}
		}
	}
	return false
}
