# Live agents and supervisors

Status: supervisors implemented in #56, #57, #58 and #63 (head 1c050ff); live agents (sessions) in #95 (3fb9ac6).

- Date: 2026-12-01
- Status: step 1 (live sessions) implemented on branch `feat/live-sessions` (ADR-0022). Step 2 (supervisors) and step 3 (reaching a runner from elsewhere) are not started.
- Bean: none yet (one bean per step once approved)

## Why

The user runs recurring LLM jobs that act on their behalf: Gmail triage,
checking pull requests on their repos, answering job offers, reaching out on
social media. Today an HCC job runs once (`claude -p ... </tmp/prompt.txt`,
`deploy/images/claude-code/init:192`) and the user only sees the result. The
user wants to:

1. see what a running agent is doing, live, and correct its direction while it
   works (two-way, like Claude Code's Remote Control view);
2. have a **supervisor** agent do most of that reviewing and correcting, so the
   user only steps in when it matters;
3. do this from their phone and other machines, not only the Mac.

The user's own words: "a kind of supervisor in the middle who can control other
agents", "see the active output of them and correct the direction they are
going", "from my phone and other machines too".

## Goals

- A running agent is a **session**: its conversation streams live to the
  Control Center, and the user can type to it.
- A **supervisor** is a session that watches and steers a group of agent
  sessions. The user can define several supervisors, each with its own agents,
  and see every agent's conversation through its supervisor.
- The Control Center is usable from a phone and other machines.

## Non-goals (v1)

- **The supervisor never approves outgoing actions** (option A, user decision
  2026-12-01). Agents only draft; sending an email, a post or a PR comment
  stays the user's decision through the existing approval gates. Letting the
  supervisor approve within user rules (option B) is noted for later in bean
  hcc-dsao.
- No runtime other than `claude-code` gets live sessions in v1.
- No hosted service; everything runs on the user's runners and Control Center.

## Anti-goals (a failure even if it works)

- A new way into the sandbox that bypasses the proxy, the policy engine or
  `hcc explain`.
- A supervisor fooled by injected content (a crafted email an agent read) that
  can then do more than talk to its own agents.
- The user's Claude login or any web credential inside a VM.
- Agent-written text reaching the browser as HTML.

## Approaches considered

1. **Build it into HCC** (picked by the user). Sessions stream through the
   runner, the Control Center shows them, the supervisor is an HCC job.
   Keeps every HCC protection; the biggest build.
2. **Claude Code Remote Control inside each VM.** UI and phone app for free,
   but the user's Claude login sits in every VM, VMs need open egress to
   claude.ai, cross-session messaging works only on one machine (each agent
   is its own VM), and HCC loses visibility. Rejected: gives up the safety the
   project exists for.
3. A separate chat tool next to HCC. Rejected: two places to look, and HCC's
   protections would not cover the conversation.

## Order (user decision)

Three steps, each usable on its own, each its own pull request(s), ADR and
threat-model update:

1. Live sessions: talk to a running agent from the Control Center.
2. Supervisors.
3. Remote access to the Control Center.

## Step 1: live sessions

**Harness.** A new field, off by default: `session: {enabled: true,
idleTimeout: 30m}` (name to settle in the ADR). `hcc explain` says that the
user can message the agent while it runs and that the VM stays up while it
waits; the risk rating notes the longer lifetime.

**In the guest.** For a session harness, init runs Claude Code with
`--input-format stream-json --output-format stream-json` under a small relay,
`hcc-guest session`:

- it forwards each output event (assistant text, tool use, tool result,
  result) to the runner;
- it fetches messages for the agent and writes them to Claude Code's stdin as
  user messages.

**The channel goes through the proxy** (decision of the lead, open to the
builder's objection). The proxy already serves `/hcc/v1/` to its own guest only
(ADR-0011's helper API). Add `/hcc/v1/session/events` (POST, the guest pushes
events) and `/hcc/v1/session/inbox` (GET with long poll, the guest pulls
messages). Why: no new device or port into the VM, the same on Firecracker and
`vz` (where the proxy is already reached over vsock), and the proxy stays the
VM's only way out.

**In the runner.** A new state `waiting` (running, turn finished, waiting for
input) in the job state machine (`internal/runner/job.go`), with transitions
`running -> waiting -> running` and `waiting -> succeeded` (user ends it) or
`waiting -> cancelled/failed` (idle timeout, budget, time limit, kill switch).
The VM keeps its runner slot while waiting. Events are stored per job as JSON
lines next to the console log, capped like the console. The runner API gets
`GET /v1/jobs/{id}/session` (events so far plus a stream of new ones, like
`Watch`) and `POST /v1/jobs/{id}/messages` (author = the person or, in step 2,
the supervisor job). Every message is stored with its author and time.

**In the Control Center.** A session view as in the user's mockup: list of
sessions on the left, live conversation with an input box in the middle,
environment (runner, model, budget used, what it may reach) and pending
approvals on the right. Agent text is rendered as text only (`h()`, safetext);
tool calls are collapsed lines. An "End session" button.

```
+- Sessions ----------+- Gmail triage (live) ---------------+- Environment ------+
| Gmail triage  *     | agent: 14 new mails, 3 need a reply | runner: hcc-dev    |
| Job offers          | agent: drafting reply to recruiter  | budget: $0.42/2.00 |
| PR check      *     | you: shorter, less formal           | reaches: gmail api |
|                     | agent: shortened, draft ready       | Approvals (1)      |
|                     | > type to the agent...              |                    |
+---------------------+-------------------------------------+--------------------+
```

**Schedules.** A scheduled session starts like today and then waits for input
until its idle timeout; it works unattended if nobody writes.

**How a session ends (lead's call).** Reaching the idle timeout after a
finished turn is a normal end: the relay closes Claude Code's stdin, init
collects results as today, and the job ends `succeeded`. Loop runs
(`HCC-LOOP-DONE`) end the same way. Only the user's "End session" (succeeded),
cancel, budget, time limit and the kill switch end it otherwise, with today's
states.

## Step 2: supervisors

- **Same runner (user decision 2026-12-01).** A supervisor and its agents run
  on the same runner; the runner handles supervision on its own, so it keeps
  working while the Control Center is off. The runner keeps the agent harnesses
  a supervisor may start (sent with the supervisor's job or schedule, checked
  by name). Supervision across runners waits for step 3, when the Control
  Center may become an always-on service.
- **The agent's harness names its supervisor** (lead's call, e.g.
  `supervisor: mail-lead`), not the other way round. So "at most one
  supervisor per agent" is checked inside one spec, the agent's `hcc explain`
  says who may steer it, and nobody can take over a harness by writing a
  supervisor that claims it. Several supervisors can exist. The supervisor's
  view of its agents is derived from the harnesses that name it.
- **Which jobs.** A supervisor sees and steers every live job of the harnesses
  that name it, whoever started it (schedule, user or supervisor).
- **What wakes it** (lead's call). A supervisor is a session; it gets a turn
  when the user writes to it, and when one of its agents finishes a turn,
  hands over a draft or hits an approval gate. It then receives a short notice
  (agent, job, what happened), not the whole stream; it reads more through the
  agents API when it wants. This keeps cost and context bounded. While none of
  its agents run it waits, and its idle timeout ends it as usual.
- **Limits on starting agents** (lead's call). Starts count against a cap per
  supervisor run (like `subagents.max`), obey the kill switch and the contact
  lease (no starts while schedules are paused), and each started agent runs
  with its own harness's budget and limits.
- Through its own proxy (extending ADR-0011's `/hcc/v1/agents`) it can: list
  its agents, read their session events, send them messages, start them (as
  their harness defines, not as children with merged permissions), and stop
  them. Nothing else. It cannot answer approval gates.
- **Least privilege:** the supervisor reads untrusted content (what its agents
  read and wrote), so its harness defaults to no egress except its model, no
  credentials, no secrets, no tools beyond the agents API. `hcc explain` shows
  which agents it controls and what that means.
- Its messages appear in the agent's thread as "supervisor", so the user sees
  who said what. The user can talk to the supervisor and to any agent directly.
- In the UI the sidebar groups agents under their supervisor.

## Step 3: remote access

Today the Control Center refuses non-loopback addresses (`ListenLoopback`,
`internal/control/server.go:206`). How to reach it from a phone is decided in
step 3's own ADR, with the user. Candidates: over the user's VPN with a strong
login, or behind the homelab's Keycloak as an always-on service. Whatever is
picked needs TLS, a real login (not a link token), CSRF protection, a mobile
layout of the session view, and a threat-model entry. The kill switch must
work from the phone.

## What the user decided

- Build it into HCC (approach 1), in the order above.
- v1 = option A: agents draft, the supervisor reviews and corrects, the user
  approves every outgoing action.
- Remote access from phone and other machines is wanted.
- A supervisor and its agents run on the same runner for now.

## Calls made by the lead (the user can overrule)

- The session channel runs through the proxy, not a new vsock device.
- New job state `waiting`; sessions keep their runner slot while waiting.
- A supervisor starts its agents with their own harness, not as children with
  merged permissions, and gets no egress or credentials beyond its model.
- An agent has at most one supervisor, named in the agent's harness.
- A finished turn followed by the idle timeout ends the session as succeeded,
  with results.
- The supervisor wakes on user messages and on agent turn ends, drafts and
  approval gates, with short notices instead of the full stream.
- A supervisor's starts are capped and obey the kill switch and contact lease.

## Left to the builder

Field names, event JSON shape, storage caps, long poll vs. server-sent events
for the browser, UI details, and how the existing console view and the
session view coexist.
