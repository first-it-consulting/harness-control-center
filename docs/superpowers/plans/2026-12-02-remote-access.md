# Step 3: the Control Center on the phone — design and plan

Status: done in #59 (e677cff), #61 (8bf6e7a), #62 (d46c550) and #73 (f2241af).

> For agentic workers: superpowers:executing-plans. Three PRs, each merged on green after the lead's review.

**User's words (2026-12-02):** "yes, from my phone and other machines too" (2026-12-01) and "Mach das Handy Design wie bei Claude. Die Details überlasse ich dir." All calls below are the lead's.

## Goal

Watch and steer agents from a phone or another machine: the same Control Center, reachable over the user's own network or VPN, with a phone layout like Claude's mobile app.

## Calls (lead)

1. **Never public by default.** A second listener, off by default, turned on in Settings ("Reach from other devices") or with `hcc control serve --remote <ip:port>`. It is meant for the LAN or a VPN (the user has WireGuard); docs say plainly: do not port-forward it to the internet. Loopback listener and its link-token login stay exactly as today.
2. **TLS only on the remote listener.** If the user gives a certificate and key (Settings: two paths, e.g. from their own CA or cert-manager), use them. Otherwise the CC creates its own small CA and server cert in its config dir (ECDSA P-256, server cert 397 days, SANs = the listen IP plus host names the user lists), shows the CA fingerprint, and offers the CA certificate for download on the pairing page so the phone can trust it once.
3. **Devices are paired, not logged in with a password.** On the desktop (loopback session) "Add a device" shows a QR code and a short code; the code is single-use, expires in 5 minutes. The phone opens `https://<host>:<port>/pair`, scans or types the code, names the device, and gets a device token. No passwords, nothing to phish over and over.
4. **Device token like the session today:** kept in the remote origin's localStorage, sent in the existing session header (never a cookie, so no CSRF), 30 days sliding, stored hashed (SHA-256) in the CC config with name, created, last seen, last IP. Settings lists devices with "Remove" (takes effect at once). Max 20 devices.
5. **Guards on the remote listener:** Host header must be one of the configured names/IP; pairing and API calls with a bad token are rate limited per IP (5 failures -> 15 min block); every pairing and removal is in the CC log; the remote listener never serves the link-token login.
6. **Kill switch on the phone:** always visible in the phone top bar, with confirm.
7. **Phone layout like Claude's app** (container width < 700px):
   - top bar: menu button (opens the sidebar as a drawer), page title, a small red stop button;
   - agent page: conversation full screen, the reply box sticky at the bottom with safe-area insets, the right panel becomes a "Details" bottom sheet;
   - approvals as full-width cards with large Approve / Deny buttons and the reason line;
   - Home: the question box full width, choices stacked, Create agent full width;
   - lists (All agents, sessions): one card per row, no table.
   - installable: a web app manifest (name, icons, dark theme colour, display standalone) so "Add to Home Screen" gives an app icon. No service worker, no offline mode.
8. **Always on:** `hcc control install` / Settings "Start the Control Center with this Mac" adds a LaunchAgent like the local runner's (KeepAlive), so the phone finds it after a reboot. Docs say the Mac must not sleep for this, or run the CC on an always-on machine.

## Global constraints

Deny by default; no new dependencies (QR code: a small stdlib-only encoder in `internal/control/qr`, byte mode, error correction M, with tests against known vectors; if that is unreasonable, ask the lead before adding a module); `TestWebNeverParsesHTML` and the CSP stay; ADR-0024 "Remote access" and threat-model rows (remote listener, pairing, device tokens, self-made CA); `make check` after `golangci-lint cache clean`; squash merges with conventional subjects read back from git; author noreply.

## Review Focus

1. The remote listener refuses plain HTTP and the link-token login.
2. A removed device's next request is 401 immediately, and the page goes to the pair screen.
3. A reused or expired pairing code is refused; 5 wrong codes block that IP.
4. A wrong Host header on the remote listener is refused (DNS rebinding).
5. The kill switch works from a 390px-wide page.

## PR 1: remote listener, TLS, pairing, devices

- `ListenRemote(addr, tlsConfig)`; config fields `remote.listen`, `remote.hosts`, `remote.certFile`, `remote.keyFile`; own CA creation and reuse; device store with hashed tokens; `/pair` page and `POST /api/pair`; `GET/DELETE /api/devices`; rate limiter; Settings section "Reach from other devices" (on/off, address, host names, certificate, CA download, Add a device with QR, device list).
- Tests for every Review Focus item; fuzz target for the pairing request parser.
- PR "feat(control): reach the Control Center from your other devices".

## PR 2: phone layout and installable app

- Container-query based phone layout as in call 7, manifest + icons, top bar with stop button, Details bottom sheet, approval cards.
- Screenshots at 390x844 and 768x1024 for Home, All agents, an agent page with a live session and a pending approval, Settings > devices; node tests for the drawer, the sheet and the stop button.
- PR "feat(web): a phone layout like a chat app".

## PR 3: always on, ADR, docs, real check

- `hcc control install|uninstall` (LaunchAgent, macOS; other OSes print how to run it as a service) and the Settings toggle.
- ADR-0024, threat model, README section "Use it from your phone".
- Real check with the user's phone: pair over the LAN/WireGuard, open a live session, send a message, press the stop button on a test job. The user does the phone part; the worker prepares it and records the result.
- PR "feat: the Control Center stays up for your phone".
