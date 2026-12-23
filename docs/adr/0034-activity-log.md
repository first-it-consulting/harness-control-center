# ADR-0034: An Activity page shows what the Control Center and its runners are doing

- Status: proposed
- Date: 2026-12-22

## Context

When something takes long or fails, a person has no way to see what hcc is
doing at that moment. Is the Control Center waiting for a runner over ssh?
Is the runner building an image, fetching a tool, waiting for a model's
first token, blocking an egress request? Today the answers are spread over
places a newcomer never finds:

- the Control Center's own log on stderr (`slog`), visible only in the
  terminal that started it;
- the runner's JSON log file on the runner host;
- the runner's job event stream (`GET /v1/events`, job state changes only);
- the harness update log (ADR-0032) and each run's console.

The person needs one place that answers "what is happening right now, and
what just happened", in plain words, live. The same place is where a
person checks after the fact what an agent's runner did on the network.

The danger is the content. A log of API calls is a log of hosts, paths,
names and, if done carelessly, headers and bodies with tokens, passwords,
prompts and agent output. A log that leaks a secret is worse than no log.

## Decision

- **One activity stream, built from structured events.** The Control
  Center keeps one stream of activity events. Each event has a time, a
  source (`control`, `runner:<name>`), a kind, a level (`info`, `warn`,
  `error`), an optional runner, job and agent, a short plain-language
  sentence and a small set of named fields. Events are produced on purpose
  at the places that matter; the stream is not a copy of debug logging.
- **What goes in.**
  - Control Center: its own API requests (method, route pattern, status,
    duration, who: owner, a paired device or the MCP server), sign-in
    attempts, pairing, settings changes, and every call it makes to a
    runner (which runner, which route, status, duration, and ssh connect
    or failure).
  - Runner: job state changes (from the existing `/v1/events`), image
    builds and harness updates with their phases, tool fetches, egress
    decisions (host, port, allowed or denied, which rule; never the
    content), approval gate decisions, budget warnings and stops. The
    runner exposes these through a new route, `GET /v1/activity`, an
    NDJSON stream with a short history, read by the Control Center over
    the connection it already initiates. The runner opens nothing new.
- **Secrets never enter the stream.** Redaction is not a filter at the
  end; events are built from an allowlist of fields. Request and response
  bodies, headers, query strings, cookies, credentials, secret values,
  prompts and agent output are never fields. A path is logged as its route
  pattern (`/api/runners/{name}/jobs/{id}`), not as the raw URL. Text that
  came from an agent or a remote system (an error message, a host name) is
  passed through `internal/safetext` before it is stored or shown. A test
  feeds known secret values through every producer and fails if any of
  them appears in the stream, the file or the UI.
- **Bounded storage.** The Control Center keeps the last 10,000 events in
  memory for the live view, and writes them to a rotating JSONL file in
  its data directory (10 MiB per file, 5 files, owner-only permissions).
  The person can set the retention on the page. Nothing is sent anywhere.
- **An "Activity" page under Observability.** A live list, newest first,
  that follows new events until the person scrolls; filters for source,
  runner, agent, job, kind and level; a search box; a pause button; and
  "Export" (the filtered events as JSONL). Each row is one sentence ("CC →
  runner hcc-dev: GET /v1/info, 200 in 84 ms", "Egress denied: api.example.com:443,
  not in the allowlist", "Image build: fetching nodejs, 3 min"). A row
  opens to show its named fields. Job and agent names link to their pages.
  Error rows are red, warnings yellow, info plain. The run page gains an
  "Activity" tab with the same list filtered to that job.
- **Only the owner sees it.** The activity stream shows hosts, routes and
  names across all agents. Paired devices (ADR-0024) and the MCP server do
  not get the page or the API; a paired device's own actions still appear
  in the owner's view, marked with the device's name.
- **No new risk for agents.** The stream is read-only, never reaches a
  sandbox, and changes nothing an agent may do, so it adds nothing to
  `hcc explain` or the risk rating.

## Alternatives considered

- **Show the raw Control Center and runner logs in the browser.** Quick,
  but raw logs are written for developers, mix debug noise with what
  matters, and any careless log line would leak to the page. Refused in
  favour of events built on purpose from allowed fields.
- **An external log stack (Loki, Elasticsearch).** Good for operators,
  far too much for a newcomer's first install. Export as JSONL keeps the
  door open; a later ADR can add an OpenTelemetry or syslog export.
- **Per-runner pages only.** The question "what is hcc doing" crosses the
  Control Center and every runner; one stream with filters answers it in
  one place.

## Consequences

- One place answers "why is this slow" and "what did my agent's runner
  reach", in plain sentences, live.
- Every new feature that does something slow or security-relevant adds
  its events. The allowlist test keeps secrets out as producers are added.
- The runner gains one read-only route; older runners without it still
  show their job state changes from `/v1/events`, marked "this runner
  reports job changes only".
- Memory and disk use are bounded by the ring buffer and the rotation.
- Phases: (1) the stream, the Control Center's own events, the runner
  calls and the page; (2) `GET /v1/activity` with the runner's egress,
  build and gate events; (3) the run page tab and export.

## Phase 1, as built (2026-12-23)

Looking at the first version with a runner that went down changed three things:

- **What only reads is routine.** The pages read on timers, every few seconds,
  and buried everything else. A read that goes well is hidden unless asked for,
  kept in a ring of 500 of its own and never written to the file. A read that
  fails is an event, once a minute for the same failure.
- **A runner that is down is one line down and one line up.** In between only
  calls that would change something are written.
- **Every changing route has words** ("Started a run: demo on mac"), the method
  and the address stand in the opened row. A test fails for a route without
  words. Names in a sentence are those the Control Center used; a refused
  request's address is client text and stays out.

Who is not signed in cannot wash the log: such requests have a budget of their
own and are counted beyond it.

## Phase 2, as built (2026-12-23)

- **The runner sends fields, never sentences.** `GET /v1/activity` carries
  typed events; the Control Center checks each field again, writes the
  sentence and stamps the source. A runner cannot speak as another one.
- **One stream per runner stays open** over the connection the Control Center
  makes. A boot id tells a restarted runner from a gap; the place reached is
  kept in a small file, so a restart of either side repeats nothing.
- **What an agent can repeat is counted, not listed.** The first refusal of a
  host shows at once, more of them once a minute and at the end. A name that
  carries one of the job's secrets is shown as "a name carrying one of its
  secrets"; a secret that was changed or cut into labels is not recognised.
- **A runner's events have a ring and a file of their own,** with a budget for
  each minute, so they cannot push out what was done here.
- An older runner without the route is left alone and asked again every five
  minutes.

## Phase 3, as built (2026-12-23)

- **The agent page has an Activity tab.** It is the same list, narrowed to the
  run the page shows, and it is asked only while the tab is open and the run
  can still say something. The run filter is applied before the limit, so a
  busy runner cannot hide a quiet run.
- **What is gone is said.** When the rings begin after the run did, the tab
  says that earlier activity is no longer kept.
- **Export is on the Activity page only.** It saves the events the current
  search and filters leave on the list, at most 2,000, oldest first, as they
  came from the API. It asks the server for nothing more.
