# ADR-0024: Remote access: your phone watches and steers, your computer decides

- Status: accepted
- Date: 2026-12-03

## Context

Agents run unattended for minutes or hours. The person who owns them is
not always at the keyboard: an approval waits, a session asks a question,
a run goes sideways - and the only screen nearby is a phone. Step 2
(ADR-0022) made live sessions worth visiting from another room.

A phone is also the least trustworthy screen the system will ever talk
to: it leaves the house, it runs a browser shared with half the internet,
and it can be lost. So remote access is designed from what a lost phone
must not be able to do, and every answer it may read is an answer the
Control Center chooses, not whatever the desktop API happens to return.

Three pieces make it up: the remote listener with pairing and device
tokens (PR 1), the remote face - the explicit list of what a paired
device may do, and the phone layout that shows exactly that (PR 2), and
keeping the Control Center up so the phone finds it (PR 3).

## Decision

### The listener

Remote access is **off until you turn it on** in Settings > Reach from
other devices. It then serves TLS only, on an address you name, answering
only the host names you configured - a wrong Host (DNS rebinding) gets
refused. Without your own certificate the Control Center makes a small
CA once and a 397-day server certificate under it, kept owner-only in
the config dir; the CA fingerprint is shown so the phone can check it
before trusting it. The listener is meant for your own network or VPN;
the docs say plainly not to port-forward it. It never serves the
link-token login, so the loopback secret cannot be spent there.

### Pairing and device tokens

A device pairs with a code the desktop shows after the loopback session:
single-use, five minutes, QR alongside. Five failures from one address
block it for fifteen minutes. A device token is 32 random bytes, stored
only as SHA-256, travelling in the same header as the desktop session
and never as a cookie; at most 20 devices, a 30-day sliding window, and
removal takes effect at the next request. Pairings and removals are
logged. A device sees its own name and the other devices' names and
times - never hashes, never addresses - and may unpair **itself**, by
token identity, not by name.

### The remote face: an allowlist, not a filter

The remote listener serves its own route table. What it does not name,
it refuses with 403 "that is a job for your computer" - so a new desktop
route is closed to phones by default, and staying open is the thing that
has to be deliberate. What a paired device may do:

| Method | Route | Why |
|---|---|---|
| GET | `/api/me` | who am I (my device name) |
| GET | `/api/session`, `/api/agents`, `/api/jobs` | the views |
| GET | `/api/runners`, `/api/runners/{r}` | which machines, what state |
| GET | `/api/runners/{r}/jobs/{id}` + `/console` + `/session` | one run, its console, its conversation |
| GET | `/api/schedules`, `/api/approvals`, `/api/approvals/decisions` | what is planned, what waits, what was decided |
| GET | `/api/harnesses`, `/api/harnesses/{name}` | the list; **the check only** - see below |
| GET | `/api/local` | the local runner's state |
| POST | `/api/runs` `{"name",…}` | start a **saved** harness by name |
| POST | `/api/runners/{r}/jobs/{id}/messages` | talk to a live session |
| POST | `/api/runners/{r}/jobs/{id}/end` / `/cancel` | end this session, cancel this run |
| POST | `/api/runners/{r}/jobs/{id}/revoke-approve` | take approving back from the supervisor |
| POST | `/api/runners/{r}/jobs/{id}/download` | results, through the one-minute ticket |
| POST | `/api/runners/{r}/approvals/{id}` | answer one approval |
| POST | `/api/runners/{r}/schedules/{id}/pause` / `/resume` | hold a schedule, release it |
| POST | `/api/kill`, `/api/runners/{r}/kill`, `/api/runners/{r}/resume` | the kill switch, and its undo |
| GET | `/api/devices` | names and times, this device marked |
| DELETE | `/api/devices/{name}` | remove **this** device (by token hash, name is decoration) |

Before this table there is one preamble: what an *unpaired* phone can
reach is the pairing bootstrap and nothing else - the `/pair` page and
its two files, the pairing call, and the CA download - each with its own
tests. The table itself is what a *paired* device may do.

Everything else stays on the computer, each with a deny-test of its own:
harness create/update/delete, `POST /api/check` (it parses any document
you hand it - no phone page needs it), credentials, variables, policies,
providers, runner management and installs, the Control Center's own
settings including remote access and the stay-up switch (`/api/service`),
pairing, ssh hosts, removing *other* devices, and the local runner
setup.

The refusals are not a UI courtesy; they hold at the server:

- Starting takes a harness **name**; the stored file is loaded from the
  library by the Control Center itself. A YAML body is refused by the
  strict shape check before anything runs.
- Run-now from a phone refuses a harness with a trigger (it would start
  an unattended schedule you can only manage on the computer) and a
  supervisor (it starts a whole agent list whose confirmation belongs on
  the big screen).
- `GET /api/harnesses/{name}` answers a device with the **check** -
  valid, risk, reach, budget, explanation - and no YAML: the document
  carries the prompt, the model and the names of the secrets, and none
  of that belongs on a device that can be left on a train. The desktop
  keeps the YAML; the two answers are tested apart.
- The phone layout mirrors exactly this: what it cannot do, it does not
  offer a button for.

### Keeping it up

`hcc control install` writes a per-user launchd agent (start at login,
restart when it crashes, as the user, never as root) and Settings gets
an "Always within reach" switch for the same thing; `hcc control
uninstall` undoes it. Where hcc cannot install a service, it prints the
real instructions instead of pretending. The installed agent and a
terminal `hcc control serve` will meet on the port: whoever holds it
serves, the other stands down with a clean exit, which launchd does not
restart - no crash-loop between the two. The login link goes to one 0600
file in the config dir and to no stream a service manager could log -
`hcc control open` reads it back and opens the browser, `--print` for
the link itself.

## Consequences

- A lost phone shows conversations, consoles and spends, and can answer
  approvals and stop things - which is exactly why approvals from a
  phone stay one-decision-at-a-time with the reason shown, and why the
  kill switch is right there. What it cannot do is widen what anything
  may do: no harness edits, no settings, no new devices.
- The self-made CA means phones show "not trusted" until the downloaded
  certificate is installed; the fingerprint check is the human pin, and
  the pairing page says so.
- The remote face is a second route table to keep honest. Every new
  desktop route must stay denied to phones by test, and every route
  opened to phones must earn its row in the table above.
- Staying up means the Mac must stay awake and on the network; the
  install message and this document say so instead of promising magic.

## Note: the CodeQL log-injection alert (#42)

CodeQL flagged the paired-device log line (`log.Info("device paired",
"name", name)`) as log injection. Dismissed as a false positive, with
the evidence kept here: line breaks cannot reach the line at all -
pairing refuses device names with control characters before they are
stored, so CR/LF forgery is impossible at the source. The real gap the
alert pointed at was invisible and display-tricks characters (zero
width, bidi override: a name that renders as someone else's), which the
log *and* the UI would carry; those are refused too now
(`unicode.IsPrint` over the whole name, `TestPairRefusesUnreadableNames`),
and device names reach the screen only through text nodes - the UI test
forbids HTML parsing, so no name can render as anything but text.
