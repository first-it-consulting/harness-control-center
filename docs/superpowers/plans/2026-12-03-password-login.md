# Password sign-in Implementation Plan

Status: done in #71 (3965abb).

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:executing-plans. Steps use `- [ ]`.

**Goal:** A sign-in page with a password and "Stay signed in for 30 days"; sessions survive restarts; Logout; the link stays as escape hatch.

**Architecture:** `internal/control/auth.go` gains a password store and a persistent session store (pattern of the device store of ADR-0024); new routes `/api/signin`, `/api/signout`, `/api/password`; web gets `signin.js` and a Settings card.

**Spec:** `docs/superpowers/specs/2026-12-03-password-login-design.md` (commit it in the PR).

## Global Constraints

- No new dependency (`crypto/pbkdf2`, `crypto/sha256`, `crypto/subtle`).
- CSP and `TestWebNeverParsesHTML` unchanged; DOM via `h()`.
- Files 0600 (skip mode checks on Windows explicitly).
- `make check` after `golangci-lint cache clean`; branch `feat/password-signin` off main after the MCP allowlist PR is merged; one PR "feat(control): sign in with a password", squash merge, author noreply.

## Review Focus

1. No password set: POST `/api/signin` or `/api/password` without a link session is refused; a local program cannot set the first password.
2. 6th wrong password within 15 min: refused even if correct, and logged; the 15-min block ends.
3. CC restart: a 30-day session still works, a 12-h one too until its end; a signed-out one does not.
4. Remote listener: `/api/signin` 403, pairing unchanged.
5. Changing the password needs the current one, except in a link session.

---

### Task 1: stores and API

**Files:** `internal/control/auth.go`, create `internal/control/password.go`, `internal/control/server.go`, tests.

- [ ] Password store: `setPassword(pw string) error` (>=12 chars), `checkPassword(pw string) bool`, PBKDF2-SHA256 600000 iter, 16-byte salt, file 0600 in the config dir. Tests incl. wrong password and file mode.
- [ ] Session store persisted (hashed ids, expiry, `long bool`, `fromLink bool`), loaded at start, max 64. Tests for restart and expiry (fake clock).
- [ ] Routes: POST `/api/signin {password, stay}` -> `{session, expiresAt}`; POST `/api/signout`; POST `/api/signout-all`; POST `/api/password {current, new}`; GET `/api/signin/state` -> `{passwordSet}`. Rate limit 5/15 min. Remote listener: 403. Tests for Review Focus 1-5.
- [ ] Commit "feat(control): passwords and sessions that survive a restart".

### Task 2: web

**Files:** create `internal/control/web/signin.js`, `app.js` (no session -> sign-in page; storage per `stay`), `shell.js` (Logout), `settings` card "Sign-in", `style.css`, `webview_test.go`.

- [ ] Sign-in card like the oMLX screenshot (name, password field, checkbox "Stay signed in for 30 days", Sign in); no-password-yet state with the `hcc control open` sentence; "Choose a password" after a link login when none is set.
- [ ] Logout in sidebar footer and phone menu; Settings card: change password, sign out everywhere.
- [ ] Node tests for the three page states and Logout; screenshots 1770/976/400.
- [ ] Commit "feat(web): a sign-in page".

### Task 3: docs

- [ ] ADR-0025, threat-model rows, README "Sign in", CLAUDE.md line about `hcc control serve` login if it changes.
- [ ] Commit "docs: password sign-in"; PR with BEGIN_COMMIT_OVERRIDE listing the three subjects.
