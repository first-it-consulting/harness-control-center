# Activity log phase 2: the runner's own events — Implementation Plan

> For agentic workers: implement task by task. TDD per task, one commit per task,
> the touched packages' tests green before every commit, SHA to the lead after each.

**Goal:** the runner reports its own doings (job state changes, update states, tool fetches, egress and gate decisions, budget events) over the connection the Control Center already opens, and the Control Center turns them into activity events with its own sentences.

**Architecture:** the runner keeps a memory ring of typed events and streams them as NDJSON on `GET /v1/activity` (cursor over the ring, like `GET /v1/events` but reading the ring instead of a channel). The Control Center reads each runner with a reconnecting watcher, validates every field (the runner is a remote side), builds the sentence itself, and keeps runner events in rings and files of their own so its own events are untouched.

**Spec:** docs/adr/0034-activity-log.md. Phase 2 is its phase (2); the run page tab and Export stay phase 3 (f). The ADR's status is not touched.

## Global constraints

- No file on the runner; ring only. No new listener: only the existing owner-only Unix socket mux (internal/runnerd/server.go).
- The runner's wire format carries NO sentence, NO source, NO runner name — the Control Center stamps `source: runner:<name it knows>` and writes the sentence.
- Every text that came from an agent or a remote system goes through `safetext.Line` (not `LogField` — it keeps escapes) before it is stored or shown; the wire parser gets a fuzz target.
- Worktree `tmp/wt-actrun`, branch `feat/activity-runner`. No push, no PR, no model runs. Never edit `internal/control/web`.
- "my choice" marks a number or rule that is the plan author's own decision, not the lead's or the user's.

## Decisions

1. **Runner ring: 2,000 events (my choice).** New file `internal/runner/activity.go`:
   - `type ActivityEvent struct { Seq uint64; Time time.Time; Kind, Level, Job, Image, Version, State, Phase, Pkg, Host, Target string; Port int; Verdict, Rule, From, To string; Count int }` with json tags; `Kind` ∈ `job-state | update | tool | egress | gate | budget`; `Level` ∈ `info | warn | error`; `Verdict` ∈ `allowed | denied | failed`; `Target` ∈ `host | address | invalid | secret`; no other values exist. `Count` is only ever set on a roll-up event, never bumped in place (a reader that already has a Seq never hears of it again, and `after` skips it).
   - `func (r *Runner) activityAdd(ev ActivityEvent)` — stamps Seq (monotone from 1) and Time (the runner's own clock); takes its own mutex only, never another lock (it is called from under `r.mu` and `updateMu`), does no I/O.
   - **Folding exists for egress only** (job-state, update, tool events never fold — queued → starting → running must stay three events, two packages stay two). The first egress event of a key (Kind+Job+Target+Host+Port+Verdict+Rule) is an event at once and the key stays seen until it is quiet for a whole minute. Repeats count up: denied and failed roll once a minute into ONE new event with its own Seq ("again N times" — the CC words it); ALLOWED keys write no minute roll at all — first at once, total at the job's end (a quiet minute flushes it instead, so the total is never lost and a finished job leaves nothing behind). Only NEW lines spend the 30-per-job-per-minute cap (my choice), allowed and denied/failed capped apart; over-cap counts roll up as events naming their verdict (allowed, denied, failed apart; no host, no target). The roll runs from a timer started with the runner and also when a job ends (a summary that waits for the next event was phase 1's bug). A request inside an inspected connection that a gate answers is covered by the gate event, not by egress — the allowance was already recorded when the connection went; nobody counts it twice.
   - `func (r *Runner) SubscribeActivity(after uint64) (history []ActivityEvent, notify <-chan struct{}, stop func())` — NO data channel, nothing is dropped: the handler keeps a cursor, reads at most 500 after it from the ring, waits for `notify` (a signal closed, coalesced), goes on. A slow reader only loses what left the ring. `r.activityBoot` — 16 hex chars from crypto/rand at process start, sent once per stream so the Control Center notices a restart.
   - Typed constructors only: `ActivityJobState(job string, from, to State)`, `ActivityUpdateState(image, version, state string)`, `ActivityUpdatePhase(image, version string, phase string)` (closed mapping only, see 2), `ActivityToolFetch(job, image, pkg string)`, `ActivityEgress(job string, host, target string, port int, verdict, rule string)`, `ActivityGate(job, verdict string)`, `ActivityBudget(job string, warn bool)`.

2. **Producers, exact places:**
   - job state changes: `internal/runner/runner.go:1091 transitionLocked` (every transition passes).
   - update states: the five states `HarnessUpdateBuilding/Waiting/Ready/Failed/Deleted` (internal/runner/harnessupdate.go:62-70) are recorded at the places where they are set, with image AND version. `RecordUpdatePhase` (runner.go:1354) carries build-script text, which is not a closed set: phases enter only through a closed mapping in activity.go (a small `map[string]string` of known phase words); unknown phases are left out.
   - tool fetches: inside `resolveToolSet` (`internal/runner/runner.go:616`) where a package lands in `fetched` — one event per package.
   - egress denials: ONE point — `Proxy.refuse` (internal/egress/egress.go:411), which all 17 refusal callers pass (allowlist, resolved-IP re-check, blocked addresses, no-CA, plain-HTTP, MITM, DNS and connect failures). `refuse` gains a typed `Rule` argument, a closed set with one value per kind of caller, decided at each call site. `d.Reason` and `err` are text and never enter an event. A refusal whose reason is "cannot connect"/"cannot resolve" is not a denial: verdict `failed`.
   - egress allow: ONE point — right after `resolveChecked` succeeded (egress.go:222-225), before the split into brokered/inspected/plain and before the model-server case; recording "where the pipe opens" would miss every brokered or inspected connection.
   - host handling before the ring: `spec.ValidateHostName` (validate.go:654 — `NormalizeHost` validates nothing, it only trims and lowercases). What fails it gets no host and `Target` `address` (IP literal) or `invalid`. Then the host runs through the job's own console masker (internal/runner/mask.go) compared case-insensitively (a host is lower case, a secret may not be): if masking changes it, the host is dropped and `Target` becomes `secret`. What is NOT caught, stated honestly: a secret that was transformed or hashed before use, and a secret split into labels at a different cut than the masker looks for (secret `abc123` used as `ab.c123.example.com`).
   - gate decisions: `internal/runner/approval.go` Decide path (verdict `allowed`/`denied`), plus the gate's own expiry path in `internal/egress/gate.go` (verdict `denied`, rule `timed out`).
   - budget: warnings at 80% and 95% of the budget (my choice) at the charge point in `internal/egress/usage.go`, once each per job; the stop at the exhaustion check `internal/egress/gate.go:62`, once per job.

3. **`GET /v1/activity` :** registered beside `GET /v1/events` (runnerd/server.go:107). Query `after=<seq>`; NDJSON: first line `{"boot":"<hex>","newest":<seq>}`, then batches of at most 500 read from the ring by cursor; a per-batch write deadline (10 s, my choice) so a stuck reader ends. The stream calls `Contact` once at the start (server.go:121 would renew the lease on every request; the heartbeat goes on by itself).

4. **Control Center side:** new file `internal/control/activity_runners.go`.
   - One watcher goroutine per runner; started when serving and when a runner is added; ended when a runner is removed or renamed. New client method `func (c *Client) FollowActivity(ctx context.Context, after uint64, fn func(runner.ActivityEvent) bool) (boot string, err error)` (pattern of `Follow`, client.go:545; route constant `routeActivity = "/v1/activity"` — the AST route test will demand it). It does not report through the call observer: it is a long-lived read, reachability is edge-triggered already.
   - **Connection cost:** a backoff of 1 s to 30 s would hammer ssh (2,880 attempts/day against an off runner). Backoff goes to 5 minutes (my choice) after repeated failures, and the watcher connects at once when a runner is reached again by any other call — the hook is where `s.reach` turns true in `reportRunnerCall`. A 404 (older runner) is retried on that same up-edge, so an updated runner is found without restarting the Control Center.
   - **No double counting:** the pair `(boot, seq)` identifies an event; `lastSeq` per runner lives in memory AND in a small 0600 checkpoint file (`activity-runners.seq`) in the data dir, written after each batch of events is flushed and on Close. A crash between the event-file flush and the checkpoint write costs at most the last batch written twice (the checkpoint lags, never leads). A stream whose `boot` differs resets `lastSeq` for that runner. A gap (`ev.Seq > lastSeq+1`) folds into one "M events were missed on <runner>." per reconnect.
   - CC restart: the checkpoint file is read at start, so the runner's ring is not written a second time after a Control Center restart.

5. **Trust:** `parseRunnerEvent(raw []byte) (runner.ActivityEvent, bool)` + `func (s *Server) runnerEvent(runnerName string, ev runner.ActivityEvent)`:
   - closed sets: Kind, Level, Verdict, Target, Rule, State, Phase; From/To must be real `runner.State` names; `Job` must match `jobIDRe`; `Host` must pass `spec.ValidateHostName` again and be ≤253; `Pkg` ≤64; `Image`/`Version` ≤80; everything through `safetext.Line`; `Port` 1..65535; `Count` 1..1e6; `Time` is the runner's own but is clamped to never be later than now; ordering is by `Seq`, never by time.
   - sentences: six new constructors in `internal/activity` (`RunnerJobStateEvent`, `RunnerUpdateEvent`, `RunnerToolEvent`, `RunnerEgressEvent`, `RunnerGateEvent`, `RunnerBudgetEvent`) building words from validated fields only (words.go gains the lists, e.g. "Egress denied: api.example.com:443 — not in the allowlist." and the roll-up "... again 14 times."); the payload can never supply a sentence.
   - **storage isolation:** runner events go to a ring of 1,000 of their own for each runner (my choice) and a file set of their own (`activity-runners.jsonl`, same 10 MiB x 5 rotation). The Control Center's own ring and file see none of them. `Snapshot` merges. `Seq` stays one sequence over everything. A flooding runner can therefore churn only its own ring; a 120-events-per-minute cap per runner (my choice) with a counted "runner X reported N more events this minute." keeps even that ring useful.
   - 20 malformed events in a minute close the stream and write one line "runner X sends events we cannot read." (once per boot).
   - a payload naming another runner or "control" is impossible by schema (no such fields); source is stamped from the connection.

6. **Not in it (f):** the run page tab and Export stay phase 3; no page code changes in this phase.

## Tasks

### Task 1: runner ring + job-state, update and tool producers
- Create `internal/runner/activity.go` (types, ring 2,000, boot, constructors, cursor `SubscribeActivity`, the phase closed mapping); produce at `transitionLocked` (runner.go:1091), at the update-state set sites (harnessupdate.go) and in `resolveToolSet` (runner.go:616). No folding yet (egress-only, task 2).
- Tests (`internal/runner/activity_test.go`): ring bounds; boot differs per process; `SubscribeActivity(after)` replays only newer and the cursor sees later Adds; queued → starting → running stays three events; a known sentinel secret through all three producers never appears in the ring's JSON; `activityAdd` called from under `r.mu` does not deadlock.

### Task 2: egress, gate and budget producers + folding
- Modify `internal/egress/egress.go` (`refuse` gains the typed Rule; single allow point after `resolveChecked`), the 17 refuse call sites, `internal/egress/gate.go` (timeout, exhaustion stop once per job), `internal/egress/usage.go` (80/95 warnings), `internal/runner/approval.go` (Decide); the runner wires the hook and the job masker; the minute roll with its timer and the job-end roll.
- Tests: every refuse caller carries its rule; connect/resolve failures say `failed` not `denied`; ValidateHostName failures get Target `address`/`invalid`; a mixed-case secret host and a two-label secret host both become Target `secret` (and the plan's "not caught" cases stay uncaught, documented in a test comment); 1,000 CONNECTs to one host → first at once + one roll-up "again N times"; the 30-per-job cap rolls into the same mechanism; job end flushes the roll; sentinel through host/rule lands nowhere.

### Task 3: `GET /v1/activity` + client reader
- Modify `internal/runnerd/server.go` (handler: boot line, cursor batches ≤500, notify wait, per-batch write deadline, Contact once), `internal/runnerd/client.go` (`routeActivity`, `FollowActivity`).
- Tests: boot line first; `after` skips; a reader that stops reading only loses what leaves the ring and never blocks `Submit`/`transition`; client parses and stops on `fn` false; 404 → typed APIError.

### Task 4: Control Center watcher, validation, sentences, isolation
- Create `internal/control/activity_runners.go` (watchers, parse+validate, per-runner rings/files, checkpoint file, gap line, backoff to 5 min, connect on the reach up-edge, 404 retry on the edge, watcher end on remove/rename); add the constructors + word lists to `internal/activity`; per-runner rings + `activity-runners.jsonl` in `internal/activity`; wire start/stop in `internal/control/server.go`.
- Tests: hostile runner (crafted lines: sentence/source fields ignored, bad kind, oversized host, IP-literal host, junk job id → dropped and counted); flood (own events and file survive; runner's ring churns alone); restart of the runner (boot B1→B2, no doubles); restart of the Control Center (checkpoint survives, nothing doubles); gap → one "missed" line; watcher ends on rename.

### Task 5: fuzz + docs + gates
- `FuzzActivityWire` (one raw line through `parseRunnerEvent` + the validator, must not panic) in `internal/control`, added to the `make fuzz` target list.
- `docs/threat-model.md` gains the runner-to-Control-Center activity flow in the watcher's commit (task 4) if not already; the ADR status stays.
- Gates once: `go test -race ./internal/runner ./internal/runnerd ./internal/control`, `GOOS=windows go vet ./...`, `golangci-lint run` on the touched packages, the new fuzz target.
- The handover WHERE entry: the lead writes the live step; nothing for me in hack/handover.

## Review Focus

- An agent picking host names (egress lines) — grammar, masking, folding, per-job cap, and what masking cannot catch.
- A runner process that is the enemy — schema has no sentence/source; everything re-validated.
- A restarted runner or Control Center — boot and checkpoint, nothing doubles.
- A slow or dead reader of /v1/activity — the job must not notice.
- A flooding runner — the Control Center's own ring and file stay clean.
