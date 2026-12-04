# ADR-0025: Password sign-in, with the login link kept as the escape hatch

- Status: accepted
- Date: 2026-12-04

## Context

Until now the only way into the Control Center was the login link
(ADR-0007): a URL with a 256-bit token that lives in one 0600 file and
is never printed where a log could keep it. That is a strong door for a
program, and a weak one for a person - every new tab, every restart of
the server, every closed laptop lid ends the 12-hour in-memory session,
and the answer is to hunt for `hcc control open` again.

A sign-in page needs a secret a person can type. The design questions
are: who is allowed to set the first one, what a lost or forgotten
password costs, and what a stolen browser session can do.

## Decision

### The first password only comes through the link

With no password set, `/` shows the card "Open the Control Center with
`hcc control open` to set a password" and nothing else - bare, no
sidebar, no kill switch, because signed out none of that works. Opening
the login link (the token as today) leads to "Choose a password": twice,
at least 12 characters, no other rule. Reason: otherwise any local
program could claim the Control Center before its owner does - the
loopback listener has no way to tell a person's browser from another
process on the same machine, and the file that holds the link is the
only thing a local program cannot read.

### The password

PBKDF2-HMAC-SHA256 from the Go standard library (`crypto/pbkdf2`),
600,000 iterations, a 16-byte random salt per password, compared in
constant time; stored in `signin.json` in the Control Center's config
dir, mode 0600 (a store another program made world-readable is refused
at load, not adopted). No new dependency. The password and the session
ids never enter a response, an error or the log.

### Sign-in and sessions

The card asks one password and offers "Stay signed in for 30 days".
With the box the session id goes to `localStorage` and lasts 30 days,
sliding on use; without it, 12 hours in `sessionStorage` (as today).
Sessions are persisted - like paired devices' tokens, only as SHA-256
hashes - in `sessions.json` (0600), so a restart signs nobody out; at
most 64, the one that ends first drops. A slide that moved the stored
end by more than a day is written back then: at most one write per
session per day. The session still travels in a header, never as a
cookie, and the sign-in POST obeys the same Host and same-origin rules
as every change.

Five wrong passwords from one address block sign-in for fifteen minutes
(one user, one machine; logged), and the block lands on the fifth try
itself, so the sixth - even a correct one - is refused. The same counter
guards changing the password: a stolen 30-day session must not turn the
"current password" field into a free guessing oracle.

### Logout, and the forgotten password

"Log out" sits in the sidebar footer above Stop everything (and in the
phone drawer): it ends this browser's session on the server and in
storage. "Sign out everywhere" in Settings > Sign-in drops every
browser session - not the paired devices, which are watched and unpaired
on the computer (ADR-0024).

The link stays the escape hatch. `hcc control open` keeps working
exactly as before: it adds one session marked as coming from the link
and signs nothing else out (a link open is a navigation; it cannot
carry a session header, and "sign out everywhere" is the explicit tool
for the others). A link session may set a password without the old one,
and only until it has: the right is spent the moment a password is set
through it, and after that the Settings form asks for the current
password like any other session. That is the whole forgot-it story: open
the link, choose a new password, every other browser lands on the
sign-in page only when you sign out everywhere.

### The remote listener stays out

Nothing about phones changes: no password sign-in over the network. The
remote listener's own route table answers 403 for `/api/signin`,
`/api/signin/state` and `/api/password` - the loopback door cannot be
tried from the network, and phones pair (ADR-0024).

## Consequences

- The sign-in page is bare on purpose: a control that answers 401 to
  everything, or a "Log out" on a page you are already logged out of,
  teaches people that the UI lies. The shell comes back with the
  session.
- Password files join the config dir's backup story (`signin.json`,
  `sessions.json` - both 0600; losing them means opening the link
  again, not losing anything else).
- The rate limit covers the machine, not a browser: on loopback there
  is one person per machine, and a local program guessing shares the
  block with its own victim, which is the point.
- A stolen browser profile holds a working session for up to 30 days of
  use; the answers are "Sign out everywhere", the 0600 session store,
  and the fact that the session travels in a header no other site can
  read or set. See the threat model.
