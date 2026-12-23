# ADR-0022: Live sessions: people message a running agent through its runner

- Status: accepted
- Date: 2026-12-01 (amended 2026-12-23: the conversation is stored)

## Context

An unattended run is often the wrong shape. Someone watches an agent
start on a task they know, sees it take a wrong turn at the third step,
and cannot say so without cancelling and starting again - losing the work
already done. Or an agent finishes a turn with a question that would take
ten seconds to answer, and then sits at its time limit. Or a run is meant
to be a standing helper: a person wants to talk to it for an hour, not
submit a job per message.

A live session is that conversation: the agent keeps its sandbox, its
budget and its work between turns, and people can write to it while it
runs. This is step 1 of
[the live agents and supervisors design](../superpowers/specs/2026-12-01-live-agents-and-supervisors-design.md)
(step 2 lets several people supervise, step 3 reaches a runner from
elsewhere); nothing here assumes them.

Everything that already holds for a run must hold here too: the sandbox is
the boundary, the egress proxy is the VM's only way out, approval gates
hold before anything leaves, the budget and the time limit end the run,
and a new capability is denied unless the harness asks for it and says so
in `hcc explain`.

## Decision

- **Opt-in, and only for what can hold a conversation.** `spec.session`
  turns a harness into a live session; without it a job runs unattended
  exactly as before. Its `idleTimeout` (default 30 min, between 1 min and
  24 h) is how long the job stays up after a finished turn waiting for a
  message. It needs the `claude-code` runtime and a model - the message
  shapes are Claude Code's stream input and output - and it cannot be
  combined with `trigger.loop`, where nobody is expected to answer. The
  explanation names it and says what it means; it adds no risk of its own
  beyond what the harness already asks for.
- **The channel is the job's egress proxy.** The guest posts what the
  agent prints to `POST /hcc/v1/session/events` and long-polls
  `GET /hcc/v1/session/inbox` for what people wrote, on the proxy's own
  address - the same way subagents (ADR-0011) and plugin MCP servers
  (ADR-0014) are reached. No new device, no new port into the VM, the
  proxy stays its only peer, and the proxy only ever accepts its own
  guest; so the same mechanism works on Firecracker and on vz (ADR-0016),
  where there is no network device at all. The runner's own API for it is
  on the owner-only Unix socket, like everything else: a session is
  reachable from that machine and from the Control Center, and from
  nowhere else.
- **A relay in the guest, not a change to the agent.** `hcc-guest
  session` starts Claude Code with pipes: the task's prompt goes in as the
  first user line, every line the agent prints is copied to the console
  (so the console keeps the record it always had) and forwarded in
  batches, each message from a person arrives as a further user line, and
  the agent's input is closed when the session should end. init runs the
  agent through it only when the task says `session`; a harness without
  one takes the same command line it always took. A proxy that is briefly
  unreachable never kills the agent: output is retried, and a batch that
  still cannot be sent is named on stderr and dropped.
- **A turn that ends is a state, not the end.** The job goes
  `running -> waiting` when the agent's turn is over and back to `running`
  when a message arrives. `waiting` is not terminal: the sandbox, its
  files and its budget stay, and the sandbox time limit still ends the
  run. Cancelling a waiting session works like cancelling anything else.
- **An idle session ends cleanly, not with an error.** When nobody writes
  for `idleTimeout`, the guest is told at its next poll, closes the agent
  and the job finishes `succeeded` with its results - the same path the
  user's "End session" button takes. Ending is normal for a session; it is
  not a failure and not a timeout.
- **The conversation is stored like console output: capped, masked, and
  never trusted.** The runner keeps it in memory and beside the job's console
  log (see "Amendment" below), at most 10 MiB per
  session (the last line then says it was truncated), with the job's
  secret values masked out of every line before it is stored. Messages are
  stored with their author and time; a message over 16 KiB is refused, and
  an empty one is refused rather than waking the agent for nothing. The
  Control Center passes every line through `safetext` and the web UI
  builds each row with text nodes only, because both the agent's output
  and other people's messages are untrusted text.
- **What a message cannot do.** It goes to the agent, not to the runner:
  it starts nothing, approves nothing and changes nothing about the job's
  permissions. Anything the agent then does with it still leaves through
  the same proxy, so approval gates (ADR-0009), the allowlist, the budget
  and the time limit apply to a session exactly as to an unattended run.

## Consequences

- A waiting session holds its VM and one of the runner's `maxConcurrent`
  slots until it ends. That is the price of keeping its work; the idle
  timeout bounds it, and the sandbox timeout bounds it absolutely.
- The conversation outlives the runner process, the agent does not: after
  a restart a session can be read, not continued.
- A message is stored the moment it is accepted, so if the guest's relay
  is dead while its job is alive, the view can show a "you:" line the
  agent never read. Accepted for step 1: the runner cannot tell a slow
  relay from a dead one without a reply channel, and dropping the person's
  words silently would be worse than showing them a little early.
- Sessions are `claude-code` only for now; another runtime needs its own
  relay and its own message shapes.
- A session's console shows Claude Code's stream JSON rather than the
  plain text of an unattended run; the session view is where the
  conversation is read.
- One runner, one Control Center is the trust boundary for who may write.
  Step 2 (supervisors) adds named authors and their own approval rights;
  step 3 adds reaching a runner from elsewhere. Until then anyone with
  access to the runner socket or the Control Center can talk to a session,
  which is the same reach they already have over jobs.

## Amendment, 2026-12-23: the conversation is stored

At first the conversation lived in memory only and was lost with every
runner restart - and a runner update is a restart. What people came back to
read was gone, although the console file beside it had survived.

- **Where.** `jobs/<id>/session.jsonl` in the runner's state directory, one
  event per line, readable by the runner user only (0600), next to the
  console log that already holds the agent's side. It goes when the job
  goes: pruning removes the whole directory.
- **What.** Exactly what the log in memory holds: masked first, then
  stored. The 10 MiB cap now counts the stored lines, so events without
  text and text that grows when it is escaped count too.
- **How.** One goroutine writes, so a slow disk never holds the runner's
  lock. A shutdown waits up to 5 s for the last lines. Lines are not synced
  one by one: a power cut can cost the last ones, a crash of the runner
  only those still waiting to be written.
- **After a restart** the session is over. If it was open, its last line
  says that the runner stopped or restarted, and a job that was cut off is
  failed, as before. The conversation is read from the file when somebody
  opens it; it is not loaded at start.
- **Damaged files.** A line that cannot be read is skipped, and a notice at
  the end says that a part is missing; so do gaps in the numbering. A job
  without a file (from an older runner, or an agent that never spoke) is
  shown from its console, as before.
- **Cost.** People's messages are now on the runner's disk for as long as
  the job is kept. A person who types a secret into a session stores it:
  only the harness's own secrets are known and masked.
