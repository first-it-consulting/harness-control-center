package activity

import (
	"strconv"

	"github.com/first-it-consulting/harness-control-center/internal/safetext"
)

// safeRunner neutralises the one remote string these lines carry.
func safeRunner(name string) string { return safetext.Line(name) }

// Events a runner reported about its own work (ADR-0034 phase 2). The
// Control Center validated every field before calling these - kinds,
// verdicts and states are closed words, hosts and ids match their
// grammar, the agent name passed the name grammar - so the constructors
// only choose words. The runner name is remote text and goes through
// safetext like every other runner name; the agent name is the harness
// name, already grammar-checked on both sides.
//
// One act is one line, in words a person reads. The machine's own steps
// (queued, provisioning, an over_budget transition the budget line
// already tells) return ok=false and never surface. The job id is not
// in any sentence: it belongs to Event.Job, for the link.

// JobStateWords turns one job transition into a sentence. ok is false
// for the states only the machine cares about. "started" belongs to the
// start chain only: a run resumed after an approval or a session
// message is not a new one.
func JobStateWords(runner, agent, from, to string) (Event, bool) {
	name := safeRunner(runner)
	switch to {
	case "running":
		if from != "queued" && from != "provisioning" {
			return Event{}, false // resumed after a gate or a message: no new start
		}
		return runnerEvent(runner, agent, "job-state", Info, agent+" started on "+name+"."), true
	case "awaiting_approval":
		return runnerEvent(runner, agent, "job-state", Warn,
			agent+" waits for an answer at a gate on "+name+"."), true
	case "waiting":
		return runnerEvent(runner, agent, "job-state", Info,
			agent+" waits for the next message on "+name+"."), true
	case "succeeded":
		return runnerEvent(runner, agent, "job-state", Info, agent+" finished on "+name+"."), true
	case "failed":
		return runnerEvent(runner, agent, "job-state", Warn, agent+" failed on "+name+"."), true
	case "cancelled":
		return runnerEvent(runner, agent, "job-state", Info, agent+" was cancelled on "+name+"."), true
	case "timed_out":
		return runnerEvent(runner, agent, "job-state", Warn, agent+" ran out of its time on "+name+"."), true
	}
	return Event{}, false // queued, provisioning, over_budget: the machine's steps, told elsewhere
}

// UpdateWords turns one harness-update state into a sentence.
func UpdateWords(runner, image, version, state string) (Event, bool) {
	name := safeRunner(runner)
	img := image
	if version != "" {
		img += " " + version
	}
	switch state {
	case "building":
		return runnerEvent(runner, "", "update", Info, name+" builds "+img+"."), true
	case "waiting":
		// The image is built; it waits because a job still runs on the
		// old one. That is exactly what a person looks for when an
		// update seems stuck, so it is a real line, not a poll.
		return runnerEvent(runner, "", "update", Info,
			img+" is built on "+name+" and waits for running jobs to end."), true
	case "ready":
		return runnerEvent(runner, "", "update", Info, name+" has "+img+" now."), true
	case "failed":
		return runnerEvent(runner, "", "update", Warn, name+" could not build "+image+"."), true
	case "deleted":
		return runnerEvent(runner, "", "update", Info, name+" dropped "+image+"."), true
	}
	return Event{}, false
}

// PhaseWords turns one build phase word into a quiet progress line;
// they live in the poll ring so a build does not wash the file.
func PhaseWords(runner, image, phase string) Event {
	e := runnerEvent(runner, "", "update", Info, safeRunner(runner)+" is preparing "+image+": "+phase+".")
	e.Poll = true
	return e
}

// ToolWords reports one package a runner fetched for its tool catalogue.
func ToolWords(runner, pkg string) Event {
	return runnerEvent(runner, "", "tool", Info, safeRunner(runner)+" got "+pkg+" for its tools.")
}

// EgressWords turns one egress decision into a sentence. host is empty
// unless target is "host"; count is the folded repeats, 0 for the first.
func EgressWords(runner, agent, host, target string, port int, verdict, rule string, count int) Event {
	name := safeRunner(runner)
	who := agent + " on " + name
	at := host + ":" + strconv.Itoa(port)
	times := ""
	if count == 1 {
		times = " once."
	} else if count > 1 {
		times = " " + strconv.Itoa(count) + " times."
	}
	switch verdict {
	case "allowed":
		if count > 0 {
			// The job's end total: routine bookkeeping, not news - the
			// first "may reach" keeps the visible spot.
			return runnerEvent(runner, agent, "egress", Info,
				who+" reached "+at+" "+moreTimes(count))
		}
		return runnerEvent(runner, agent, "egress", Info, who+" may reach "+at+".")
	case "failed":
		return runnerEvent(runner, agent, "egress", Warn,
			who+" could not reach "+at+": "+ruleWords(rule)+"."+times)
	}
	// denied
	switch target {
	case "address":
		return runnerEvent(runner, agent, "egress", Warn,
			who+" was refused an address: the list holds names, not addresses."+times)
	case "invalid":
		return runnerEvent(runner, agent, "egress", Warn,
			who+" was refused a name that is not one."+times)
	case "secret":
		return runnerEvent(runner, agent, "egress", Warn,
			who+" was refused a name carrying one of its secrets."+times)
	}
	return runnerEvent(runner, agent, "egress", Warn,
		who+" was refused "+at+": "+ruleWords(rule)+"."+times)
}

// OverCapWords reports that a job wrote more than its share of egress
// lines in a minute; the individual decisions were left out.
func OverCapWords(runner, agent, verdict string, count int) Event {
	what := map[string]string{"allowed": "allowances", "failed": "failures"}[verdict]
	if what == "" {
		what = "refusals"
	}
	return runnerEvent(runner, agent, "egress", Warn,
		agent+" on "+safeRunner(runner)+" wrote more than its share in a minute: "+
			strconv.Itoa(count)+" "+what+".")
}

// GateWords turns one answered gate into a sentence. Who answered is
// the Control Center's own story; from the runner comes only the
// verdict.
func GateWords(runner, agent, verdict, rule string) Event {
	name := safeRunner(runner)
	switch {
	case verdict == "allowed":
		return runnerEvent(runner, agent, "gate", Info, "A gate for "+agent+" on "+name+" was approved.")
	case rule == "timed-out":
		return runnerEvent(runner, agent, "gate", Warn,
			"Nobody answered the gate for "+agent+" on "+name+" in time.")
	}
	return runnerEvent(runner, agent, "gate", Warn, "A gate for "+agent+" on "+name+" was refused.")
}

// BudgetWords turns one budget warning (pct 80 or 95) or the stop.
func BudgetWords(runner, agent string, warn bool, pct int) Event {
	name := safeRunner(runner)
	if warn {
		return runnerEvent(runner, agent, "budget", Warn,
			agent+" on "+name+" has used "+strconv.Itoa(pct)+"% of its budget.")
	}
	return runnerEvent(runner, agent, "budget", Error,
		agent+" on "+name+" stopped: its budget ran out.")
}

// MissedWords reports events lost between the runner's ring and the
// Control Center (a gap the cursor found). One line per reconnect.
func MissedWords(runner string, n uint64) Event {
	what, were := "events", "were"
	if n == 1 {
		what, were = "event", "was"
	}
	return runnerEvent(runner, "", "runner-gap", Warn,
		strconv.FormatUint(n, 10)+" "+what+" "+were+" missed on "+safeRunner(runner)+".")
}

// BadLinesWords tells, once a runner and minute, that lines arrived it
// could not read. Without this line a silent format drift would stay
// invisible until someone missed the events.
func BadLinesWords(runner string, n int) Event {
	what := "lines"
	if n == 1 {
		what = "line"
	}
	return runnerEvent(runner, "", "runner-wire", Warn,
		strconv.Itoa(n)+" "+what+" from "+safeRunner(runner)+" could not be read.")
}

// EventBudgetWords tells that a runner wrote more events in a minute
// than its share of the shared file; the rest were left out and only
// counted.
func EventBudgetWords(runner string, n int) Event {
	return runnerEvent(runner, "", "runner-wire", Warn,
		safeRunner(runner)+" wrote more than its share of events in a minute: "+
			strconv.Itoa(n)+" left out.")
}

// runnerEvent builds the shape; the job id belongs to the caller who
// knows the wire event (it lands in Event.Job for the link, never in
// the sentence).
func runnerEvent(runner, agent, kind string, lvl Level, sentence string) Event {
	return Event{
		Source:   RunnerSource(runner),
		Kind:     kind,
		Level:    lvl,
		Runner:   safeRunner(runner),
		Agent:    agent,
		Sentence: sentence,
	}
}

// moreTimes phrases the job's end total: "3 more times." /
// "one more time."
func moreTimes(n int) string {
	if n == 1 {
		return "one more time."
	}
	return strconv.Itoa(n) + " more times."
}

// ruleWords is the closed rule word of the refusing point, in words.
func ruleWords(rule string) string {
	switch rule {
	case "allowlist":
		return "not on the agent's list"
	case "addresses":
		return "it leads to an address inside"
	case "method":
		return "plain HTTP is not let through"
	case "target":
		return "not a usable target"
	case "malformed":
		return "not a request"
	case "no-ca":
		return "the approval gate has no certificate"
	case "local":
		return "the job's own API refused"
	case "resolve":
		return "the name does not answer"
	case "connect":
		return "nothing answered there"
	case "checked":
		return "it changed while it was checked"
	}
	return "refused"
}
