# ADR-0023: Supervisors: one agent watches over others, under limits a person holds

- Status: accepted
- Date: 2026-12-02

## Context

Step 1 of
[the live agents and supervisors design](../superpowers/specs/2026-12-01-live-agents-and-supervisors-design.md)
(ADR-0022) let a person talk to a running agent. That does not scale past
a handful of runs: an agent works for an hour, takes a wrong turn at the
twelfth step, and nobody is watching until it spends the budget doing the
wrong thing. People already fill that gap by hand - watching a second
terminal, re-reading a console.

So the watching itself can be an agent: a **supervisor** reads what its
agents say and do, talks to them, starts and stops their runs, and - if a
person allows it - answers the approval gates they ask. This is exactly
the shape that worries a safety-first project: one agent acting on text
another agent wrote, with the power to let things through. The design
therefore starts from what the supervisor must not have, and every power
it does get is bounded, visible and revocable.

Everything from ADR-0022 holds: sessions, the proxy as the only channel,
gates, budgets, the kill switch.

## Decision

- **Two harnesses name each other.** The agent's harness says
  `spec.supervisor: boss`; the supervisor's says `spec.supervise`
  (`maxStarts`, and `approve {enabled, maxPerDay}`). A supervisor is a
  live session (without one there is nothing left watching after its
  first turn) and cannot be supervised itself: chains and cycles turn
  "who decides for this agent" into a question with no answer, and a
  supervisor that approves for itself is the one thing this is not for.
- **They start together, as one bundle.** The Control Center builds a
  multi-document YAML: the supervisor first, then every library harness
  that names it and fits the same runner. The runner re-checks every
  document before starting anything, and refuses the whole bundle if one
  agent is wrong - a supervisor running with half the catalog a person
  read would watch something else than what was approved. The confirm
  dialog names the agents it will take. The catalog is fixed at submit:
  later library edits do not reach a running supervisor, and the agent
  names are written on the job, so a restart does not change who it
  watches.
- **The supervisor reaches its agents through its own job's proxy**, at
  `/hcc/v1/supervise/*` (`hcc-guest supervise list | read | say | start |
  stop`), the way a session reaches its inbox (ADR-0022). It sees only
  the agents in its catalog; `start` counts against `maxStarts` for the
  whole life of the job and refuses while nobody has contacted the
  runner (the same lease that pauses schedules, ADR-0012) - a supervisor
  nobody watches starts nothing new.
- **Notices are the runner's own words.** When a supervised agent ends a
  turn, waits at a gate or finishes, the runner appends a line it wrote
  itself to the supervisor's session and inbox. The agent's own words
  reach the supervisor only through `read`, as untrusted text, exactly
  like an A2A answer.
- **A supervisor reads untrusted text, so it is locked down.** The spec
  refuses a supervisor that holds secrets, installed tools, subagents or
  MCP servers, and its egress is pinned to exactly the host and port of
  its own model, named, no wildcards: everything it can send out could
  go with text it only repeated. `allowPrivateNetworks` is allowed only
  in that pinned shape, because for most people the model server lives
  on their own network: the flag only lets an allowlisted name resolve
  to a private address, and with the model as the only name it opens
  exactly the model server and nothing else. What it keeps is its own
  gates, its own budget - each checked by the ordinary path, not by
  this one.
- **Approving for another agent is opt-in, counted, and taken away at a
  click.** `approve.enabled` lets it answer its agents' gates with a
  reason; refusals are always free, so it is never pushed to approve to
  save its allowance. Approvals are counted in a rolling 24 hours
  (`maxPerDay`); the check and the spend happen in one locked step, and
  the budget and a person's revocation live in the job's stored state -
  a restart returns neither. Every decision is recorded with decider and
  reason, shown in the agent's conversation and on the approvals views;
  the agent's page has a "Take away approving" button, and a revoked
  supervisor is told so in as many words: only a person can decide now.
  The gate itself is untouched - taking it away moves the decision back
  to a person, it never blocks the agent.
- **Explained and rated.** `hcc explain` names, on the agent, who
  supervises it and what that may do, and on the supervisor, what it may
  do to its agents. Approving for others raises the risk rating.

## Consequences

- A supervisor is one more reader of hostile text with a network on. The
  lockdown bounds what it can carry out; the budget bounds how often it
  can let something through; a person bounds the whole thing by reading
  the conversation and taking approving away. Injection into the
  supervisor itself is not solved - it is documented and bounded, as
  injection into any agent is.
- The lockdown leaves one deliberate door: a LAN or VPN model server
  may serve a supervisor, but only as the single pinned egress rule
  above, and `allowPrivateNetworks` still says in the explanation and
  the risk rating that it reaches the own network. The proxy re-checks
  every resolved address per connection as for any job.
- Supervisor and agents must run on one runner: the catalog travels with
  the job and the proxy answers only its own guest. Cross-runner
  supervision is out of scope (and would need a channel the threat model
  has not been drawn for).
- `decided` audit records are capped per runner (200): the newest
  decisions survive a restart, an arbitrarily old history does not.
- The web UI groups agents under their supervisor, shows the day's
  approvals as `n / N`, and shows decided gates with decider and reason,
  so "who let this through" is answerable without reading logs.
