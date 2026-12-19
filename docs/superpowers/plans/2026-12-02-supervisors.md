# Supervisors (step 2) Implementation Plan

Status: done in #56 (cbab9b7), #57 (c650ad7), #58 (2f0c76e) and #63 (1c050ff).

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:executing-plans (or subagent-driven-development). Steps use `- [ ]`.

**Goal:** A supervisor is a live session agent that watches, messages, starts and stops the agents that name it, on the same runner, and, only when its harness allows it, decides their approval gates by the rules written in its own prompt.

**Architecture:** An agent harness names its supervisor (`spec.supervisor`). A supervisor harness opts in with `spec.supervise`. When the Control Center submits or schedules a supervisor, it sends the supervisor's harness plus every library harness that names it as one multi-document YAML; the runner re-validates them and keeps them as that supervisor job's catalog. The supervisor's VM reaches a new API on its own proxy (`/hcc/v1/supervise/...`, like ADR-0011's agents API). The runner pushes short notices into the supervisor's session inbox when one of its agents ends a turn, waits for an approval or finishes.

**Tech Stack:** Go, POSIX sh (`init`), plain ES modules.

**Spec:** `docs/superpowers/specs/2026-12-01-live-agents-and-supervisors-design.md`, section "Step 2: supervisors" (user decisions: option A, same runner; lead's calls listed there). This plan adds the lead's calls below.

## Lead's calls added by this plan

- **Opt-in on both sides.** Agent: `spec.supervisor: <harness name>`. Supervisor: `spec.supervise: {maxStarts: N, approve: {enabled, maxPerDay}}` (maxStarts 1..50, default 5) and it must also have `spec.session`.
- **A supervisor is locked down by validation, not by convention:** a harness with `spec.supervise` is refused if it has credentials other than its model's, secrets, MCP servers, A2A agents, tools, subagents, or any egress besides its model host. Reason: it reads untrusted text (what its agents read and wrote).
- **Catalog travels with the supervisor.** `POST /v1/jobs` and schedules accept a multi-document YAML: document 1 is the supervisor, the rest its agents. Each agent document must name this supervisor and match this runner's target, else the submission is refused. The catalog is fixed for the run (a schedule keeps the catalog it was created with; re-saving updates it).
- **What a supervisor sees and steers:** every live job on this runner whose harness `metadata.name` is in its catalog, whoever started it.
- **Messages from a supervisor** are stored with author `supervisor` and shown as such; they go into the agent's inbox exactly like a person's.
- **Notices:** one line into the supervisor's inbox, author `system`, e.g. `notice: gmail-triage (job-123) is waiting for a message` / `... is waiting for an approval: <action>` / `... finished: succeeded`. Only if a live job of that supervisor exists on this runner; otherwise dropped. Rate: at most one notice per agent job per state change.
- **Approvals by the supervisor (user decision 2026-12-02, replaces option A for v1):** what the supervisor may approve is defined only in its prompt (free text, e.g. "approve PR comments, never mails to recruiters"); no per-action list in config. Two hard guard rails outside the prompt: (1) `spec.supervise.approve: {enabled: true, maxPerDay: N}` (default off; N 1..500, default 50); off means the approve endpoint does not exist for it. (2) Every decision by a supervisor is stored with author `supervisor`, the approval's action and a required one-line reason, shown in the agent's conversation and on the Approvals page; after maxPerDay decisions in 24h further ones are refused and go to the user; the Control Center has a "Take away approving" button per live supervisor job (runner flag, takes effect at once, survives until the job ends). Deny decisions are always allowed and do not count against the limit.
- **Risk and explanation:** supervisor: +1 "controls other agents"; with approve enabled: risk high, reason "decides approvals for other agents by its prompt"; explain lists the agents by name, the start limit, and either "cannot approve anything" or "may approve or deny its agents' approval requests by the rules in its prompt, at most N per day; you can take this away at any time". Agent: explain line "Supervised by <name>: it may read this agent's conversation, send it messages, start and stop it" plus ", and decide its approval requests" when that supervisor may approve.

## Global Constraints

- Deny by default; every capability in `hcc explain` and the risk rating as above; fuzz target for the multi-document parse; `make check` clean (run `golangci-lint cache clean` first); tests on Linux/macOS/Windows.
- One PR per task group below, squash-merged with conventional subject, author `HW <712975+first-it-consulting@users.noreply.github.com>`, verify `git log -1 --format=%s` after merge.
- ADR-0023 "Supervisors" and threat-model rows in the last PR.
- Real-VM check on hcc-dev before the last merge: a supervisor and one agent, the supervisor reads the agent's turn, sends a correction, the agent answers, and with approve off the supervisor's attempt to approve is refused (404), with approve on it approves one gated action and the reason shows in the agent's conversation; then "Take away approving" makes the next attempt fail (403).

## Review Focus

1. A harness that does not name the supervisor smuggled into the catalog: refused at submit.
2. A supervisor started with an empty catalog: runs, its API lists no agents, explain says so.
3. Supervisor tries to start an agent after the kill switch or while the contact lease has paused schedules: refused with a clear error.
4. Agent ends while the supervisor is reading it: the API returns the stored conversation, messages get 409.
5. Notice flood: an agent that turns 100 times produces at most 100 notices and the supervisor's session log cap still holds.

---

### PR A: spec, policy, multi-document submission

- [ ] `spec.Spec.Supervisor string` and `spec.Spec.Supervise *Supervise{MaxStarts int}`; defaults and validation (name format as metadata.name; supervise needs session; the lockdown rule above, each refusal with its own plain-word message via the parse-error machinery from #53).
- [ ] `spec.ParseBundle(data []byte) (*Harness, []*Harness, error)`: strict multi-document parse, max 32 agents, each agent must set `spec.supervisor` to document 1's `metadata.name`, unique names; fuzz target `FuzzParseBundle` in `make fuzz`.
- [ ] Policy: risk and explanation lines exactly as in the calls above; tests.
- [ ] PR "feat(spec): agents can name a supervisor".

### PR B: runner catalog, supervise API, notices

- [ ] Runner: submissions and schedules accept a bundle; a supervisor job keeps `catalog map[string]*spec.Harness`; validation that each agent's target matches this runner.
- [ ] `superviseAPI` mounted on the supervisor job's proxy under `/hcc/v1/supervise/` (only for harnesses with `Supervise`): `GET agents` (catalog names, descriptions, their live jobs with state), `GET jobs/{id}/session?after=N`, `POST jobs/{id}/messages` (author supervisor), `POST agents/{name}/start` (counts against maxStarts, obeys kill switch and contact lease, starts with the agent's own harness and budget), `POST jobs/{id}/stop`. A job id outside the catalog is 404. With `approve.enabled`: `GET approvals` (pending approvals of its agents' jobs) and `POST approvals/{id}` `{"approve": bool, "reason": "..."}` (reason required, max 500 chars; limit and revoke flag enforced; 403 with a clear message otherwise). Without it these routes do not exist (404).
- [ ] Notices into the supervisor's inbox on the agent job transitions running->waiting, ->awaiting_approval, ->terminal.
- [ ] Tests for every route, Review Focus 1-5, and goroutine/timer hygiene like ADR-0022.
- [ ] Runner API for the Control Center: `POST /v1/jobs/{id}/revoke-approve` (sets the flag), and approvals list entries carry `decidedBy` ("user"/"supervisor") and `reason`.
- [ ] PR "feat(runner): supervisors read and steer their agents".

### PR C: guest command, Control Center, UI

- [ ] `hcc-guest supervise` subcommand (list, read, say, start, stop) talking to `$HCC_SUPERVISE_API` (exported by init like `HCC_SESSION_API`); init tells the agent what it is for in two lines appended to the prompt.
- [ ] Control Center: when running or scheduling a harness with `supervise`, build the bundle from the library (harnesses whose `spec.supervisor` equals its name and whose target fits); show in the confirm dialog which agents it will supervise.
- [ ] UI: "Take away approving" button on a live supervisor's agent page (with confirm), decisions by a supervisor shown with its reason in the conversation and on the Approvals page; counter "approved today: n / N".
- [ ] UI: sidebar groups agents under their supervisor (collapsible); agent page panel "Supervised by"; session rows by author `supervisor` labelled and coloured differently from "you"; harness form fields for both settings with hovers.
- [ ] ADR-0023, threat-model rows (supervisor reads untrusted text; lockdown; no approvals; same-runner limit), README mention.
- [ ] Real-VM check on hcc-dev as in the Global Constraints, evidence in the bean.
- [ ] PR "feat: supervisors (step 2)".
