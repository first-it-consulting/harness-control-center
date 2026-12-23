# Activity log — Phase 1 plan (ADR-0034)

**Goal.** One owner-only Activity stream: the Control Center's own API
requests, its sign-in/pairing/settings events, every call it makes to a
runner, and a live Activity page. ADR-0034 phase 1 only.

**In:** stream + ring buffer + rotating file; CC request middleware; sign-in /
pairing / settings events; runner-call events; the Activity page (list,
filters, search, pause, follow-until-scroll, states).
**Out (phases 2–3):** `GET /v1/activity` on the runner, the run-page Activity
tab, Export. The ADR stays `proposed`; its decisions are not changed here.

## Files

- **New `internal/activity/`** — `Event{Time, Source, Kind, Level, Runner, Job,
  Agent, Sentence, Fields []Field}`, `Field{Name, Value}`, `Level{info,warn,error}`.
  `Stream`: 10,000-event ring + best-effort rotating JSONL + a `Since(seq)` read
  for the page. Events are built ONLY by per-kind constructors
  (`RequestEvent`, `RunnerCallEvent`, `SignInEvent`, `SettingsEvent`, …) — never a
  map. `rotate.go`: the file writer. `activity_test.go` + `redact_test.go`.
- **`internal/control/server.go`** — create the `Stream` in `NewServer` (data
  dir); register `GET /api/activity` (owner, loopback); wrap `s.handler` with a
  request-event middleware; add `Add` calls at the sign-in, pairing and settings
  handlers.
- **`internal/control/auth.go`** — put the session view (a `who` label +
  Browser) on the request context in `guard` (new plumbing; nothing carries
  identity to handlers today).
- **`internal/runnerd/client.go`** — give `Client` its runner name and an
  injected `Emit func(RunnerCall)`; emit one event per `Client.do` (method,
  **route pattern**, status, duration) and a "could not be reached" event on the
  transport-error branch. Each of the ~12 `do` call sites passes a route-pattern
  constant (so a runner path is never logged with a raw id).
- **`internal/control/mcp.go`** — `callTool` records its own event
  (`who="mcp"`); this is read-only recording and does **not** add an activity
  tool, so MCP still cannot read the stream.
- **Web:** new `internal/control/web/activity.js` (`activityView(deps)`), built
  with `listTable`/`filterChip` (like the Runs page) and the empty-list `none:`
  text; times through `format.js`; a route + `CRUMB` entry in `router.js`; an
  "Activity" entry in the `Observability` group in `shell.js`; the module in
  `appFiles` in `remote_serve.go`; an address for the new route in `WHERE` in
  `hack/handover/handover.mjs`.
- **`docs/threat-model.md`** — a row in the same commit as the server part: what
  is logged, what never is (bodies, headers, query, cookies, secrets, prompts,
  agent output, free text from a remote side), and that only the owner sees it.

## The points the lead asked about

- **(a) Allowlist, no free map.** Producers call typed constructors; `Fields` is
  a fixed set per kind. The request middleware reads only method, `r.Pattern`
  (a **field**, not a method; set once the mux has dispatched — read it *after*
  `next.ServeHTTP`; empty on an unmatched route → log the literal
  `"unknown route"`, never the raw path), status and duration — never body,
  header, query or cookie. Runner paths come from `route`-typed constants (a
  distinct string type so a raw path does not fit; a test asserts every call
  site passes a constant with `{id}`, not an id). **No free text from a remote
  side, safetext or not** (it can hold a secret): a runner failure is stored as a
  status code plus an error **kind** (`unreachable`, `timeout`, `refused`,
  `http-5xx`); a sign-in is stored as an **outcome** only, never the name or
  password typed. Only CC-generated sentences and allowlisted names go in.
- **(b) Secrets test.** `redact_test.go` pushes known secret values through every
  producer — a request whose URL/query/body/header carry a secret, a failed
  sign-in with the wrong password, a settings save carrying a secret, a runner
  error carrying one — then asserts none of the values appear in the ring, the
  JSONL file, or the `GET /api/activity` answer.
- **(c) Device / MCP are shut out.** `GET /api/activity` is registered on the
  loopback mux only; the remote mux's catch-all gives a paired device **403**
  (add it to `TestRemoteDeniesTheDesktopOnlyRoutes`, remote_app_test.go:170).
  MCP has no activity tool → `callTool` rejects it (`errUnknownTool`, mcp.go:176).
  The page entry lives in the `Observability` group, hidden by
  `setDeviceMode` — a webview test asserts the Activity row is `hidden` for a
  device (extend `TestShellGroupsAndAccountMenu`, webview_test.go:15283).
- **(d) Bounded file.** JSONL in the data dir, mode **0600** (`O_CREATE|O_APPEND`
  + `Chmod`, skipped on Windows like sessions.go:96); rotation **5 × 10 MiB**
  (fixed for phase 1; the on-page **retention setting is phase 3**), Windows-safe:
  on size, **close** the handle, delete the oldest, shift `.4→.5 … .1→.2`, rename
  base→`.1`, reopen (close-first avoids renaming an open file, which Windows
  forbids). Writes happen on **one goroutine fed by a bounded queue** so a slow
  disk never holds up a request; flush at shutdown; at start, load the file's
  tail into the ring, skipping broken lines. A full disk or unwritable file is
  swallowed — the ring keeps working and the request path never returns the error.
- **(e) Polling noise.** Both sides poll: the middleware tags 2xx events on the
  known CC poll routes (`/api/activity`, `/api/jobs`, `/api/runners`,
  `/api/approvals`, `/api/me`, `/api/providers`) and the runner reporter tags 2xx
  status/jobs/approvals calls as `poll`. **Choice for (3): successful polls go to
  their own small ring (500) and are never written to the file**, so they neither
  fill the file nor push real events out of the 10,000 ring. The page hides poll
  events by default with a "show everything" toggle. A poll that *fails* is a
  real event; a persistently unreachable runner is edge-triggered — one line when
  it goes unreachable, one when it recovers, not one every few seconds. The page's
  own `/api/activity` polls are always excluded so it cannot flood itself.
- **(e2) Streaming routes.** The events/console-follow routes end late, so the
  middleware does not report a 40-minute "duration" as slow — it emits at start
  (or skips) for the known streaming routes. The `ResponseWriter` wrapper must
  keep `http.Flusher` (via `http.ResponseController`/`Unwrap`) or live streams
  break — tested.
- **(f) Readable list.** Newest-first, follows new events until the person
  scrolls up (then a "N new" affordance to resume), a pause button, and distinct
  empty / loading / error sentences. Rows carry the level colour, expand to show
  named fields, and job/agent names link to their pages. (Export is phase 3.)
- **(g) Wiring checklist.** New module → `appFiles` in remote_serve.go (and the
  appFiles-parity grep at webview_test.go:9922 will fail if missed); new route →
  `WHERE` in handover.mjs (the route-coverage check at handover.mjs:425 fails if
  missed).

## Tests

`internal/activity`: ring/rotation (incl. the Windows close-first path),
allowlist (no map), and `redact_test.go` (b). `internal/control`: `GET
/api/activity` returns owner events; device 403 (c). `webview`: page states and
the hidden device menu entry (c, f). Unit + webview only for now — no model run,
not port 7898, not `/tmp/hcc-p2` — until the lead's qa-p2 check is over.

## Before done

Click it in the real app (owner browser) and report exactly what was typed and
seen: a bad/normal action produces the expected rows, a device sees no entry and
403s, and a known secret value is absent from the page.
