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
// grammar - so the constructors only choose words. The runner name is
// remote text and goes through safetext like every other runner name.
//
// One act is one line, in words a person reads: the machine's own steps
// (queued, provisioning, an over_budget transition the budget line
// already tells) return ok=false and never surface.

// JobStateWords turns one job state into a sentence. ok is false for
// the states only the machine cares about; the start chain
// (queued-provisioning-running) is ONE line, spoken at running.
func JobStateWords(runner, job, state string) (Event, bool) {
	name := safeRunner(runner)
	who := job + " on " + name
	switch state {
	case "running":
		return runnerEvent(runner, "job-state", Info, job, who+" started."), true
	case "awaiting_approval":
		return runnerEvent(runner, "job-state", Warn, job, who+" waits for an answer at a gate."), true
	case "waiting":
		return runnerEvent(runner, "job-state", Info, job, who+" waits for the next message."), true
	case "succeeded":
		return runnerEvent(runner, "job-state", Info, job, who+" finished."), true
	case "failed":
		return runnerEvent(runner, "job-state", Warn, job, who+" failed."), true
	case "cancelled":
		return runnerEvent(runner, "job-state", Info, job, who+" was cancelled."), true
	case "timed_out":
		return runnerEvent(runner, "job-state", Warn, job, who+" ran out of its time."), true
	}
	return Event{}, false // queued, provisioning, over_budget: the machine's steps, told elsewhere
}

// UpdateWords turns one harness-update state into a sentence. waiting
// is a queue position, not news: it goes to the poll ring.
func UpdateWords(runner, image, version, state string) (Event, bool) {
	name := safeRunner(runner)
	img := image
	if version != "" {
		img += " " + version
	}
	switch state {
	case "building":
		return runnerEvent(runner, "update", Info, "", name+" builds "+img+"."), true
	case "waiting":
		// The image is built; it waits because a job still runs on the
		// old one. That is exactly what a person looks for when an
		// update seems stuck, so it is a real line, not a poll.
		return runnerEvent(runner, "update", Info, "",
			img+" is built on "+name+" and waits for running jobs to end."), true
	case "ready":
		return runnerEvent(runner, "update", Info, "", name+" has "+img+" now."), true
	case "failed":
		return runnerEvent(runner, "update", Warn, "", name+" could not build "+image+"."), true
	case "deleted":
		return runnerEvent(runner, "update", Info, "", name+" dropped "+image+"."), true
	}
	return Event{}, false
}

// PhaseWords turns one build phase word into a quiet progress line;
// they live in the poll ring so a build does not wash the file.
func PhaseWords(runner, image, phase string) Event {
	e := runnerEvent(runner, "update", Info, "", safeRunner(runner)+" is preparing "+image+": "+phase+".")
	e.Poll = true
	return e
}

// ToolWords reports one package a runner fetched for its tool catalogue.
func ToolWords(runner, pkg string) Event {
	return runnerEvent(runner, "tool", Info, "", safeRunner(runner)+" got "+pkg+" for its tools.")
}

// EgressWords turns one egress decision into a sentence. host is empty
// unless target is "host"; count is the folded repeats, 0 for the first.
func EgressWords(runner, job, host, target string, port int, verdict, rule string, count int) Event {
	name := safeRunner(runner)
	at := host + ":" + strconv.Itoa(port) + " on " + name
	times := ""
	if count > 0 {
		times = ", " + strconv.Itoa(count) + " times"
	}
	switch verdict {
	case "allowed":
		sent := at + " was let out" + times + "."
		return runnerEvent(runner, "egress", Info, job, sent)
	case "failed":
		return runnerEvent(runner, "egress", Warn, job, "Could not reach "+at+": "+ruleWords(rule, target)+".")
	}
	// denied
	switch target {
	case "address":
		return runnerEvent(runner, "egress", Warn, job, "Refused: an address on "+name+", the list holds names, not addresses"+times+".")
	case "invalid":
		return runnerEvent(runner, "egress", Warn, job, "Refused: a name that is not one, on "+name+times+".")
	case "secret":
		return runnerEvent(runner, "egress", Warn, job, "Refused: a name carrying one of the job's secrets, on "+name+times+".")
	}
	return runnerEvent(runner, "egress", Warn, job, "Refused: "+at+", "+ruleWords(rule, target)+times+".")
}

// OverCapWords reports that a job wrote more than its share of egress
// lines in a minute; the individual decisions were left out.
func OverCapWords(runner, job, verdict string, count int) Event {
	what := map[string]string{"allowed": "allowances", "failed": "failures"}[verdict]
	if what == "" {
		what = "refusals"
	}
	return runnerEvent(runner, "egress", Warn, job,
		safeRunner(runner)+" wrote more than its share for "+job+" in a minute: "+strconv.Itoa(count)+" "+what+".")
}

// GateWords turns one answered gate into a sentence. Who answered is
// the Control Center's own story; from the runner comes only the
// verdict.
func GateWords(runner, job, verdict, rule string) Event {
	name := safeRunner(runner)
	switch {
	case verdict == "allowed":
		return runnerEvent(runner, "gate", Info, job, "A gate for "+job+" on "+name+" was approved.")
	case rule == "timed-out":
		return runnerEvent(runner, "gate", Warn, job, "Nobody answered the gate for "+job+" on "+name+" in time.")
	}
	return runnerEvent(runner, "gate", Warn, job, "A gate for "+job+" on "+name+" was refused.")
}

// BudgetWords turns one budget warning (pct 80 or 95) or the stop.
func BudgetWords(runner, job string, warn bool, pct int) Event {
	name := safeRunner(runner)
	if warn {
		return runnerEvent(runner, "budget", Warn, job,
			job+" on "+name+" has used "+strconv.Itoa(pct)+"% of its budget.")
	}
	return runnerEvent(runner, "budget", Error, job, job+" on "+name+" stopped: its budget ran out.")
}

// MissedWords reports events lost between the runner's ring and the
// Control Center (a gap the cursor found). One line per reconnect.
func MissedWords(runner string, n uint64) Event {
	return runnerEvent(runner, "runner-gap", Warn, "",
		strconv.FormatUint(n, 10)+" events were missed on "+safeRunner(runner)+".")
}

func runnerEvent(runner, kind string, lvl Level, job, sentence string) Event {
	e := Event{
		Source:   RunnerSource(runner),
		Kind:     kind,
		Level:    lvl,
		Runner:   safeRunner(runner),
		Job:      job,
		Sentence: sentence,
	}
	return e
}

// ruleWords is the closed rule word of the refusing point, in words.
func ruleWords(rule, target string) string {
	if target != "host" && rule == "" {
		return "not a usable target"
	}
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
