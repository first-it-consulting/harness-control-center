# Live Sessions Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A person can watch a running `claude-code` agent's conversation live in the Control Center and send it messages; the agent waits for input between turns until an idle timeout.

**Architecture:** A harness opts in with `spec.session`. In the VM, `hcc-guest session` runs Claude Code in stream-json mode, pushes its output lines to the job's egress proxy (`POST /hcc/v1/session/events`) and long-polls it for messages (`GET /hcc/v1/session/inbox`). The runner parses the lines into session events, keeps them per job, moves the job between `running` and the new state `waiting`, and ends an idle session cleanly. The runner socket API, the Control Center API and a new web view expose events and accept messages.

**Tech Stack:** Go (stdlib `net/http`, `encoding/json`), POSIX sh (`init`), plain ES modules (web, no build step).

**Spec:** `docs/superpowers/specs/2026-12-01-live-agents-and-supervisors-design.md` (step 1 only; steps 2 and 3 get their own plans).

## Global Constraints

- Deny by default: no `spec.session` -> behaviour exactly as today.
- Every new capability appears in `hcc explain` (`internal/policy/explain.go`).
- Agent-written text never reaches the browser as HTML: web code builds DOM with `h()` only; `TestWebNeverParsesHTML` must stay green. The Control Center passes agent text through `safetext.String`.
- Secrets listed in `permissions.secrets` are masked in session events exactly as in the console (ADR-0020).
- Security-relevant parsing gets a fuzz target, added to `make fuzz`.
- Tests run on Linux, macOS and Windows: anything Linux-only skips explicitly.
- Git: work on branch `feat/live-sessions` off current `main`. The user approves commits and pushes (global rule); the lead asks once for "commit on this branch" before Task 1. Conventional commits, no emoji, max 72-char subject, with the attribution trailer from the session. Never push to `main`.
- A change to `deploy/images/claude-code/init` takes effect only after `make deploy-runner`; real-VM verification runs on `hcc-dev` from the branch before the pull request is merged.

## Review Focus

1. **Secrets in session events.** A secret value the agent prints must show as `***` in session events, as it does in the console. (Task 3)
2. **An agent that floods output.** Huge lines or millions of events must not grow runner memory without bound: cap the stored bytes, then record one `notice` event "output truncated" and drop the rest. (Task 3)
3. **A message to a job that is not a live session** (finished, not a session, unknown) gets a clear 409/404, and the UI shows it instead of silently losing the text. (Tasks 4, 5, 6)
4. **Cancel, kill switch, budget or time limit while `waiting`.** The VM stops, the job reaches the right terminal state, and the idle timer is stopped (no leaked goroutine or timer). (Task 4)
5. **A message sent while the agent is mid-turn** is queued and delivered at the next inbox poll, in order, not dropped. (Task 4)

---

### Task 1: Harness field `spec.session`, defaults, validation, explanation

**Files:**
- Modify: `internal/spec/spec.go` (add field and type)
- Modify: `internal/spec/defaults.go` (constants, default)
- Modify: `internal/spec/validate.go` (validation)
- Modify: `internal/policy/explain.go` (`Explain`)
- Create: `examples/session.yaml`
- Test: `internal/spec/session_test.go`, `internal/policy/policy_test.go`

**Interfaces:**
- Produces: `spec.Spec.Session *spec.Session`; `type Session struct { IdleTimeout Duration \`yaml:"idleTimeout,omitempty"\` }`; constants `DefaultSessionIdle = 30 * time.Minute`, `MinSessionIdle = time.Minute`, `MaxSessionIdle = 24 * time.Hour`.

- [ ] **Step 1: Write failing tests** in `internal/spec/session_test.go`:
  - `TestSessionDefaults`: harness with `session: {}` parses; `Session.IdleTimeout.Duration == 30*time.Minute`.
  - `TestSessionAbsent`: harness without `session` -> `Session == nil`.
  - `TestSessionInvalid` table, each error must contain the given text:
    - `idleTimeout: 30s` -> `spec.session.idleTimeout`
    - `idleTimeout: 25h` -> `spec.session.idleTimeout`
    - session plus `trigger.loop` -> `cannot be combined with trigger.loop`
    - session with a runtime other than `claude-code` -> `needs runtime claude-code`
    - session without `model` -> `needs a model`
    - unknown key `session: {idle: 5m}` -> `field idle not found`
- [ ] **Step 2:** `go test ./internal/spec -run TestSession -v` -> FAIL (field unknown).
- [ ] **Step 3:** Add the field after `Approvals` in `Spec`, the constants in `defaults.go`, set the default where other defaults are applied, and add `validateSession(s *Spec, add addFunc)` called next to `validateTrigger`, with the exact messages above (`"must be between 1m and 24h"` for the bounds).
- [ ] **Step 4:** `go test ./internal/spec -v` -> PASS.
- [ ] **Step 5: Explanation test** in `internal/policy/policy_test.go`: `TestExplainSession` — with `session: {idleTimeout: 45m}`, `Explain()` contains exactly
  `Live session: people using this runner or the Control Center can send the agent messages while it runs. After each turn it waits up to 45m for a message, keeping its sandbox; the sandbox timeout still ends it.`
  and without `session` no line starts with `Live session`. `Risk()` is unchanged by `session` (it adds no reach: only people can write, and time stays bounded by `sandbox.timeout`).
- [ ] **Step 6:** Implement in `Explain`, run `go test ./internal/policy -v` -> PASS.
- [ ] **Step 7:** `examples/session.yaml`: copy `examples/claude-code-anthropic.yaml`, rename to `session-demo`, add `session: {idleTimeout: 15m}` and `sandbox.timeout: 2h`. Run the examples test (`go test ./... -run Example`) -> PASS.
- [ ] **Step 8: Commit** `feat(spec): add spec.session for live agent sessions`.

### Task 2: Job state `waiting`

**Files:**
- Modify: `internal/runner/job.go`
- Modify: `internal/control/web/dashboard.js:21` (active states list)
- Test: `internal/runner/runner_test.go` (or a new `job_test.go` if transitions are tested there)

**Interfaces:**
- Produces: `runner.StateWaiting State = "waiting"`; transitions `running -> waiting`, `waiting -> running|succeeded|failed|timed_out|cancelled|over_budget`. `runner.Job` gains `Session bool \`json:"session,omitempty"\``.

- [ ] **Step 1: Failing test** `TestWaitingTransitions`: `canTransition(StateRunning, StateWaiting)`, `canTransition(StateWaiting, StateRunning)`, `canTransition(StateWaiting, StateCancelled)` are true; `canTransition(StateWaiting, StateAwaitingApproval)` and `canTransition(StateQueued, StateWaiting)` are false; `StateWaiting.Terminal()` is false.
- [ ] **Step 2:** run -> FAIL. **Step 3:** add the state with doc comment "running, its turn finished, waiting for a message (live sessions)" and the transitions; set `Job.Session` from `h.Spec.Session != nil` where the job snapshot is built. Add `"waiting"` to the dashboard's active states.
- [ ] **Step 4:** `go test ./internal/runner -v` -> PASS. **Step 5: Commit** `feat(runner): add the waiting job state`.

### Task 3: Session log and the Claude stream parser

**Files:**
- Create: `internal/runner/session.go` (log type)
- Create: `internal/runner/claudestream.go` (parser)
- Test: `internal/runner/claudestream_test.go`, `internal/runner/session_test.go`
- Modify: `Makefile` (fuzz target)

**Interfaces:**
- Produces:
  ```go
  type SessionEvent struct {
      Seq    int64     `json:"seq"`
      At     time.Time `json:"at"`
      Kind   string    `json:"kind"`   // "text", "tool", "tool_result", "turn_end", "message", "notice"
      Author string    `json:"author"` // "agent", "user", "system"
      Text   string    `json:"text"`
  }
  const (
      MaxSessionBytes = 10 << 20 // stored event text per job
      MaxMessageBytes = 16 << 10 // one message from a person
      maxToolText     = 2 << 10  // tool input / tool result shown per event
  )
  func ParseClaudeLine(line []byte) ([]SessionEvent, error)
  type sessionLog struct { /* mu, events, size, next seq, truncated, mask func([]byte) []byte */ }
  func newSessionLog(secrets []string) *sessionLog
  func (l *sessionLog) append(evs ...SessionEvent)          // assigns Seq and At, masks Text, enforces the cap
  func (l *sessionLog) since(after int64) []SessionEvent    // copies
  ```
- `ParseClaudeLine` maps one line of `claude --output-format stream-json --verbose`:
  - `{"type":"assistant","message":{"content":[...]}}`: each `{"type":"text"}` -> `text`/`agent`; each `{"type":"tool_use","name":N,"input":I}` -> `tool`/`agent` with Text `N: <compact JSON of I, cut to maxToolText>`.
  - `{"type":"user","message":{"content":[{"type":"tool_result","content":C}]}}` -> `tool_result`/`agent`, Text = C as text (string, or the text parts joined), cut to maxToolText.
  - `{"type":"result","subtype":S}` -> `turn_end`/`system`, Text = S.
  - any other `type` (e.g. `system`) -> `nil, nil`. Not JSON / no `type` -> error. Never panics.

- [ ] **Step 1: Failing parser tests** `TestParseClaudeLine` table with one real-shaped line per mapping above (assert Kind, Author, Text), plus: a 5 KiB tool result is cut to 2 KiB plus `…`; `{"type":"system","subtype":"init"}` -> no events, no error; `not json` -> error; `{}` -> error.
- [ ] **Step 2: Failing log tests** `TestSessionLogMasks` (secret `s3cr3t` in Text -> stored as `***`, reuse the masking used by `newMaskWriter` in `mask.go`), `TestSessionLogSince` (seq increases from 1; `since(2)` returns seq 3..n), `TestSessionLogCap` (appending more than `MaxSessionBytes` stores at most that, then exactly one `notice`/`system` event `output truncated: the session log is full`, later appends are dropped).
- [ ] **Step 3:** run both -> FAIL. **Step 4:** implement. Extract the masking from `maskWriter.mask` into a shared `func maskBytes(b []byte, values []string) []byte` if needed rather than duplicating it.
- [ ] **Step 5:** `go test ./internal/runner -run 'ParseClaude|SessionLog' -v` -> PASS.
- [ ] **Step 6: Fuzz target** `FuzzParseClaudeLine` (seed with the table's lines; property: no panic, every event's Kind is one of the six values) and add `$(GO) test ./internal/runner -run='^$$' -fuzz=FuzzParseClaudeLine -fuzztime=$(FUZZTIME)` to `make fuzz`. Run it for 30s -> no failures.
- [ ] **Step 7: Commit** `feat(runner): parse Claude Code stream events into a session log`.

### Task 4: Session API on the job's proxy, state changes, idle end

**Files:**
- Create: `internal/runner/sessionapi.go`
- Modify: `internal/runner/runner.go` (job gets `session *sessionLog`, inbox, idle timer; wiring in the `needsNet` block near line 450; `Task` gets `Session bool \`json:"session,omitempty"\``; public methods)
- Test: `internal/runner/sessionapi_test.go`

**Interfaces:**
- Consumes: Task 2 states, Task 3 `sessionLog`, `ParseClaudeLine`.
- Produces (guest side, served under the proxy's `/hcc/v1/`, only to the job's own guest, like `agentAPI`):
  - `POST /hcc/v1/session/events`: body = newline-separated stream-json lines, at most 1 MiB (413 above). Each line goes through `ParseClaudeLine` (bad lines are skipped and counted in one `notice`); a `turn_end` event moves the job `running -> waiting` and starts the idle timer.
  - `GET /hcc/v1/session/inbox?wait=<seconds, 1..60>`: returns `200 {"messages":["..."]}` (and moves `waiting -> running`, stops the idle timer), or `200 {"end":true}` once the session should end, or `204` when the wait ran out.
- Produces (runner side, used by Task 5):
  ```go
  var (
      ErrNotSession = errors.New("runner: the job is not a live session")
      ErrNotLive    = errors.New("runner: the job has ended")
  )
  func (r *Runner) SessionEvents(id string, after int64) ([]SessionEvent, error) // works after the job ended too
  func (r *Runner) SendMessage(id, author, text string) error  // appends a "message" event at once, queues text for the inbox; > MaxMessageBytes -> error mentioning the limit
  func (r *Runner) EndSession(id string) error                 // sets end; the next inbox poll returns {"end":true}
  ```
- The idle timer fires `h.Spec.Session.IdleTimeout` after a `turn_end` with no message delivered and has the same effect as `EndSession`. Any terminal transition stops it.

- [ ] **Step 1: Failing tests** (use the existing fake-sandbox helpers in `runner_test.go`; drive the handler with `httptest`):
  - `TestSessionTurnAndMessage`: post a `result` line -> job `waiting`; `SendMessage(id,"user","hi")` -> `SessionEvents` shows `message`/`user`/`hi`; inbox returns `{"messages":["hi"]}` and the job is `running`.
  - `TestSessionMessageWhileRunning` (Review Focus 5): two messages sent while `running` come back from one inbox poll in order.
  - `TestSessionIdleEnds`: with a 50ms idle timeout (set via a test hook, not the spec minimum), after `turn_end` the inbox returns `{"end":true}`.
  - `TestSessionEndSession`: `EndSession` -> inbox `{"end":true}`.
  - `TestSessionCancelWhileWaiting` (Review Focus 4): cancel a `waiting` job -> `cancelled`, idle timer stopped (assert via a test hook that the timer was stopped), no goroutine left (`runtime.NumGoroutine` before/after with a short settle, or the repo's leak helper if it has one).
  - `TestSessionErrors` (Review Focus 3): `SendMessage` to a non-session job -> `ErrNotSession`; to a finished job -> `ErrNotLive`; 17 KiB message -> error containing `16 KiB`.
  - `TestSessionEventsTooLarge`: 2 MiB body -> 413.
  - `TestNoSessionNoAPI`: a harness without `session` -> `/hcc/v1/session/inbox` is 404.
- [ ] **Step 2:** run -> FAIL. **Step 3:** implement `sessionAPI` (same shape as `agentAPI`: holds `r` and the job, refuses with 503 before the job is ready), mount it in the `needsNet` block when `h.Spec.Session != nil` (`local.Handle("/hcc/v1/session/", ...)` and include it in the `ej.Local = local` condition), set `Task.Session`. Long poll: wait on a per-job notify channel or `ctx` up to `wait`.
- [ ] **Step 4:** `go test -race ./internal/runner -v` -> PASS.
- [ ] **Step 5: Commit** `feat(runner): serve live session events and messages to the guest`.

### Task 5: Runner socket API and client

**Files:**
- Modify: `internal/runnerd/server.go` (routes next to `console`, line ~75)
- Modify: `internal/runnerd/client.go`
- Test: `internal/runnerd/server_test.go` (or the file where `console` is tested)

**Interfaces:**
- Consumes: Task 4 runner methods.
- Produces:
  - `GET /v1/jobs/{id}/session?after=N` -> `{"events":[SessionEvent...]}`
  - `POST /v1/jobs/{id}/messages` body `{"text":"..."}` -> 204; author is `"user"`. `ErrNotSession` -> 404, `ErrNotLive` -> 409, too long -> 400.
  - `POST /v1/jobs/{id}/end` -> 204 (same error mapping).
  - Client: `func (c *Client) Session(ctx context.Context, id string, after int64) ([]runner.SessionEvent, error)`, `func (c *Client) SendMessage(ctx context.Context, id, text string) error`, `func (c *Client) EndSession(ctx context.Context, id string) error`.
- [ ] **Step 1:** failing round-trip tests through the real server + client for each route and each error status above. **Step 2:** FAIL. **Step 3:** implement. **Step 4:** `go test -race ./internal/runnerd -v` -> PASS. **Step 5: Commit** `feat(runnerd): expose live sessions on the runner socket`.

### Task 6: Control Center API and the session view

**Files:**
- Modify: `internal/control/server.go` (routes next to `console`, line ~161; handlers next to `func (s *Server) console`)
- Create: `internal/control/web/session.js`
- Modify: `internal/control/web/app.js` (job page: show the session view when `job.session`), `internal/control/web/style.css`
- Test: `internal/control/control_test.go`

**Interfaces:**
- Consumes: Task 5 client methods.
- Produces:
  - `GET /api/runners/{runner}/jobs/{id}/session?after=N` -> `{"events":[...]}` with every `Text` passed through `safetext.String`.
  - `POST /api/runners/{runner}/jobs/{id}/messages` `{"text":"..."}`, `POST /api/runners/{runner}/jobs/{id}/end`; runner errors mapped to the same statuses with the runner's message.
  - Web: `export function sessionView(h, api, jobPath, job)` returning an element: the conversation (polls `session?after=<last seq>` every 1s while the job is not terminal; one row per event, author label "agent"/"you"/"system", `tool` and `tool_result` rows collapsed to one line that expands on click), an input (textarea + "Send", Enter sends, Shift+Enter new line, disabled with the reason when the job is terminal), an "End session" button with a confirm, and a side panel with runner, model, state, usage. Errors from send are shown under the input, the typed text is kept.
  - Web: a **Sessions** page in the main navigation (`#/sessions`): a left list of every session job across all runners (from the existing `GET /api/jobs`, filtered on `job.session`), live ones first, each row with harness name, runner, state (`running` / `waiting` / ended) and time of the last event; clicking a row opens that session's view on the right (the `sessionView` above), and the selection is kept in the URL (`#/sessions/<runner>/<id>`) so it can be bookmarked and survives a reload. The list refreshes every 5s. In step 2 the same list groups sessions under their supervisor.
- [ ] **Step 1:** failing Go tests: `GET /api/jobs` includes `session: true` for session jobs (the list needs it); events pass through `safetext` (a text with `\x1b[31m` comes back neutralized); message and end routes reach a fake runner client and map 404/409/400.
- [ ] **Step 2:** FAIL. **Step 3:** implement the routes, then `session.js` with `h()` only. **Step 4:** `go test -race ./internal/control -v` -> PASS, including `TestWebNeverParsesHTML`.
- [ ] **Step 5:** `make build`, then the user restarts the Control Center in iTerm (a Control Center started by Claude has no LAN access); check the view against a fake or real session in the browser in Task 8.
- [ ] **Step 6: Commit** `feat(web): add the live session view`.

### Task 7: Guest relay `hcc-guest session` and `init`

**Files:**
- Create: `cmd/hcc-guest/session.go`, `cmd/hcc-guest/session_test.go`
- Modify: `cmd/hcc-guest/main.go` (`case "session":`)
- Modify: `deploy/images/claude-code/init` (around line 191)

**Interfaces:**
- Consumes: Task 4 guest endpoints at `http://$HCC_PROXY`.
- Produces: `hcc-guest session -- <command> [args...]`, reading the first prompt from stdin. Behaviour:
  1. Starts the command with pipes. Writes the prompt to its stdin as one line `{"type":"user","message":{"role":"user","content":[{"type":"text","text":<prompt>}]}}`.
  2. Copies each stdout line to its own stdout (the console keeps a record) and batches lines to `POST /hcc/v1/session/events` (flush at 64 lines or 200ms).
  3. Loops `GET /hcc/v1/session/inbox?wait=25`: each message -> one user line as in 1; `{"end":true}` -> closes the command's stdin.
  4. Exits with the command's exit code after it exits and the last batch is sent. Proxy errors are retried with backoff up to 30s, then logged to stderr; they never kill the agent.
- `init`: when `.session` in the task is true, replace the agent line with
  `su -s /bin/sh agent -c "cd /tmp/workspace && hcc-guest session -- /usr/local/bin/claude -p --input-format stream-json --output-format stream-json --verbose --dangerously-skip-permissions $MCP_ARGS </tmp/prompt.txt" 2>&1`, with `NO_PROXY` covering the proxy address as for MCP. Everything after (results, markers) stays unchanged.
- [ ] **Step 1:** failing tests using the helper-process pattern (`os.Args[0]` re-executed as a fake `claude` via `-test.run=TestHelperClaude` and an env var), against an `httptest` server standing in for the proxy: prompt arrives as the first stdin line in the exact JSON above; stdout lines are posted; an inbox message reaches the fake's stdin; `{"end":true}` closes stdin and the fake exits 0 -> relay exits 0; fake exits 3 -> relay exits 3; proxy down for 1s then up -> lines still arrive.
- [ ] **Step 2:** FAIL. **Step 3:** implement (portable Go; no Linux-only calls). **Step 4:** `go test -race ./cmd/hcc-guest -v` -> PASS. **Step 5:** edit `init`. **Step 6: Commit** `feat(guest): relay live sessions between Claude Code and the runner`.

### Task 8: ADR, threat model, docs, real-VM check

**Files:**
- Create: `docs/adr/0022-live-sessions.md`
- Modify: `docs/threat-model.md`, `docs/architecture.md`, `docs/superpowers/specs/2026-12-01-live-agents-and-supervisors-design.md` (status: step 1 implemented)

- [ ] **Step 1:** ADR-0022 "Live sessions: people message a running agent through its runner" in the format of ADR-0011: context (user's use cases), decision (opt-in field, channel through the proxy, `waiting` state, idle end = succeeded, masking and caps), consequences (VM and slot held while waiting; session log in runner memory, lost when the runner restarts; only `claude-code`).
- [ ] **Step 2:** Threat-model rows: "Messages into a running agent" (only people on the runner socket / Control Center can write; the agent cannot reach the runner API; every message is stored with author and time) and "Agent output flooding or carrying secrets/escape codes" (caps, masking, safetext, `h()`), status "done (tested)". Architecture table: mention sessions under `internal/runner`.
- [ ] **Step 3:** `make check` -> lint, test, vuln all pass (golangci-lint is not installed on the Mac: CI is the lint gate; say so in the evidence). `make fuzz FUZZTIME=30s` for the new target -> pass.
- [ ] **Step 4: Real VM on hcc-dev** from the branch: `make deploy-runner HOST=hcc-dev TARGET=server:hcc-dev`, run `examples/session.yaml` (with a working model connection) via the Control Center: see the agent's first turn live, send a message, see the answer, wait for the idle end (use `idleTimeout: 1m` for the test) -> job `succeeded` with results. Also: cancel a `waiting` session -> `cancelled`. Record job ids and states in the bean.
- [ ] **Step 5: Commit** `docs: ADR-0022 live sessions, threat model`. Then report to the lead "ready for review"; push and the pull request wait for the user's OK.
