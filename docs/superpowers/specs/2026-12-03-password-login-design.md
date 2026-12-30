# Sign in with a password

Status: implemented in #71 (3965abb).

- Date: 2026-12-03
- Status: approved by the user (option "2")
- Changes the loopback login of ADR-0007 / `internal/control/auth.go`

## Why

User: "Zur zeit wird ein token beim starten des hcc mitgegeben. Das ist
irgendwie nicht praktikabel. Besser wäre es, das wir eine anmelde maske
haben. so wie bei omlx vielleicht?" (screenshots: oMLX sign-in card with one
field, "Stay signed in for 30 days", a Logout button in the app's top bar).

Today the login token is random per process, the session lives in
`sessionStorage` (gone with the tab), sessions are in memory (gone with a
restart) and last 12 h. So the user needs `hcc control open` again and again.

## Approaches

1. Keep the link, make sessions last 30 days and survive restarts: no
   sign-in page; rejected by the user's wish for a sign-in page.
2. **Password sign-in page (picked).** Set once, sessions persisted.
3. A generated API key instead of a password: same mechanics, but a long
   key to keep; not picked.

## Design

- **First password only through the link.** With no password set, `/`
  shows "Open the Control Center with `hcc control open` to set a
  password" and nothing else. Opening the login link (token as today)
  leads to "Choose a password" (twice, at least 12 characters, no other
  rule). Reason: otherwise any local program could claim the Control Center
  first. Settings > "Sign-in" lets a signed-in user change it (needs the
  current one).
- **Stored** in the CC config dir, file 0600: PBKDF2-HMAC-SHA256 from the
  Go standard library (`crypto/pbkdf2`), 600,000 iterations, 16-byte
  random salt, constant-time compare. No new dependency.
- **Sign-in page** at `/` when there is no valid session: card like the
  mockup (product name, one password field, "Stay signed in for 30 days",
  Sign in). Built with `h()`, no inline script/style.
  - With the box: session 30 days sliding, kept in `localStorage`.
  - Without: 12 h, kept in `sessionStorage` (as today).
  - Sessions are stored hashed (SHA-256) on disk like device tokens, so a
    restart keeps everyone signed in. Max 64 sessions; oldest drops.
- **Logout** in the sidebar footer (above Stop everything) and in the
  phone top-bar menu: deletes the session on the server and in storage.
  "Sign out everywhere" in Settings > Sign-in drops all browser sessions
  (not paired devices).
- **Guards:** POST `/api/signin` needs the same-origin Origin header and
  the Host check (as today); 5 wrong passwords block sign-in for 15
  minutes for everyone on loopback (one user, one machine; logged); the
  answer never says whether a password is set beyond what the page shows.
- **Remote listener:** unchanged. No password sign-in over the network;
  phones pair (ADR-0024). `/api/signin` answers 403 there.
- **Escape hatch:** `hcc control open` keeps working: the link signs in
  without the password and, if the user forgot it, Settings > Sign-in lets
  them set a new one without the old one only in a session that came from
  the link (marked as such).
- **Docs:** ADR-0025 "Password sign-in", threat-model rows (local program
  guesses the password: rate limit and 12+ chars; stolen session from
  localStorage: 30-day sliding, sign out everywhere), README "Sign in".

## Left to the builder

Exact copy, file name of the password store, how the link-session marker
is kept.
