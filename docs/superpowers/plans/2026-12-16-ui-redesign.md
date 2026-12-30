# Web UI Redesign Implementation Plan

Status: done in #90 (daf5aa9).

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the Settings-hub UI with a grouped-sidebar shell, a Graphite/Light visual system on CSS variables, a shared list/detail component layer, and one migrated page per task — without a build step, a framework, a dependency, or any weakening of the CSP / no-innerHTML rules.

**Architecture:** A new `shell.js` (grouped sidebar + top bar + account menu + theme toggle + ⌘K trigger), a new `icons.js` (SVG built with `createElementNS` from fixed path data), a new `components.js` (page header, stat row, tabs, cards, pills, dots, list table with search/filter/sort/paging, sticky save bar), and a `style.css` rewritten on CSS variables with two themes. Existing page modules move onto these one at a time; `router.js` keeps old `#/settings*` hashes working via redirects.

**Tech Stack:** Plain ES modules (no build, no deps), `h()` DOM builder, `go:embed`, view tests in `internal/control/webview_test.go` (node + domStub), headless screenshots via the browser-automation skill.

**Spec:** `docs/superpowers/specs/2026-12-16-ui-redesign-design.md`

## Global Constraints

- Plain ES modules only: no build step, no npm deps, no CSS framework, no icon font (spec Anti-goals).
- `h()` only; never `innerHTML`/`insertAdjacentHTML` (`TestWebNeverParsesHTML` must stay green). Agent-written text enters the DOM only as text.
- Strict CSP: no inline script/style in served HTML; SVG icons are files or `createElementNS` from fixed path data, never parsed from strings.
- `remote_serve.go` `appFiles` lists every new module/asset (`TestRemoteServesEveryImportedModule`).
- Names are never truncated with ellipsis; they wrap (`word-break: break-all` where needed).
- Kill switch ("Stop all") always visible, including narrow screens and outside any menu.
- Paired devices (`deviceName`/`deviceMode`) keep the reduced page set; the sidebar shows only what the device may use.
- Themes: **Graphite** (dark) default, **Light** alternative; moon button switches; remembered per browser (`localStorage`).
- Every setting reachable today stays reachable in the web UI (UI-first).
- No secrets in logs/errors; web credentials never enter a sandbox.
- One commit per component/page, each with view tests; `make check` + `GOOS=windows go vet ./...` per commit (lint cache clean before the first).
- Headless screenshots after each page/component in BOTH themes at desktop width, plus one narrow/phone width for the shell; read them and compare with the mockups; store under `tmp/shots-redesign/<step>/`.
- Do not commit the mockups (they contain the owner's host names).
- Backend: no new endpoints are needed. Every figure row, tab count and list is counted client-side from responses the API already returns (`/api/agents`, `/api/runners`, `/api/models`, `/api/runs`, `/api/usage`). If a page later needs one, it is a small read endpoint and must be called out here before it is added.

## Review Focus

- **Agent-written names/hostnames in lists and tables** (never truncated, never markup): a row with a 120-char agent name and a `<script>`-looking model name must wrap and render as text. Pinned by the list-table and page tests (Task 5, 8).
- **A runner that does not answer** on a list/detail page must read as "not answering", not "empty"/"idle". Pinned by runner-list and runner-detail tests (Task 10, 11).
- **Narrow screen**: sidebar folds behind a menu button but Stop all stays on the bar; the account menu and theme toggle remain reachable. Pinned by shell tests (Task 3).
- **Device mode**: a paired phone sees only its reduced pages and no "Log out" lie; the sidebar omits pages it may not use. Pinned by shell + devices tests (Task 3, 19).
- **Old bookmarks**: `#/settings`, `#/settings/...`, `#/jobs`, `#/usage`, `#/harnesses` still land on a real page via redirect, not a blank. Pinned by router tests (Task 3).
- **Theme persistence**: the chosen theme survives a reload and is applied before first paint (no flash of the wrong theme). Pinned by theme test (Task 1).

---

### Task 1: Visual system — CSS variables and the two themes

**Files:**
- Modify: `internal/control/web/style.css` (rewrite the token layer; keep existing class names working where pages still use them)
- Create: `internal/control/web/theme.js`
- Test: `internal/control/webview_test.go`

**Interfaces:**
- Produces (theme.js): `export function initTheme(h)` -> `{ set(name), get(), toggle() }`; sets `document.documentElement.dataset.theme` to `"graphite"` (default) or `"light"`; persists in `localStorage["hcc-theme"]`; applies the stored value synchronously at import so there is no flash.
- Produces (style.css): CSS custom properties on `:root` / `[data-theme=...]`: `--bg, --panel, --panel-2, --border, --text, --muted, --accent, --accent-2, --ok, --warn, --bad, --mono`. Every later task styles against these, never hard-coded colours.

- [ ] **Step 1: Write the failing test** `TestThemeSwitchesAndPersists` — `initTheme` defaults to graphite, `toggle()` -> light and back, `set("light")` persists to the stubbed localStorage and sets `data-theme`.
- [ ] **Step 2: Run it, verify FAIL.**
- [ ] **Step 3: Implement theme.js** and the variable layer in style.css (graphite values from the mockups; light a clean inverse). Keep all existing selectors resolving so untouched pages do not break mid-migration.
- [ ] **Step 4: Run it, verify PASS.**
- [ ] **Step 5: Commit** `feat(web): the visual system lives on CSS variables with Graphite and Light themes`.

### Task 2: Icons and the new logo

**Files:**
- Create: `internal/control/web/icons.js`
- Modify: `internal/control/web/icon.svg`, `icon-192.png`, `icon-512.png` (regenerated from the new mark), `index.html` (brand line)
- Test: `internal/control/webview_test.go`

**Interfaces:**
- Produces (icons.js): `export function icon(name, cls)` -> an `<svg>` built with `createElementNS` from a fixed `PATHS` map (24px stroke, `currentColor`); `export const ICON_NAMES`. Names: home, agents, schedules, runs, runners, models, network, secrets, tools, dashboard, devices, signin, search, moon, sun, stop, plus, chevron-down, dots, external, check, x, alert.
- Produces: a new simple SVG mark (the "+"-square restyled as a clean glyph) used for `icon.svg` and the PWA icons; the brand reads "Harness Control Center" on one line, "HCC" only when the sidebar is collapsed.

- [ ] **Step 1: Write the failing test** `TestIconsAreBuiltNotParsed` — `icon("home")` returns an element with an `<svg>` and a `<path>`, and the module source contains no `innerHTML`/string-parsed SVG.
- [ ] **Step 2: Run it, verify FAIL.**
- [ ] **Step 3: Implement icons.js** and the new mark; regenerate the PNGs (a small script or hand-authored SVG rasterised once; the PNGs are committed assets, not generated at build).
- [ ] **Step 4: Run it, verify PASS.**
- [ ] **Step 5: Commit** `feat(web): drawn icons and a new logo that reads on one line in both themes`.

### Task 3: Shell — grouped sidebar, top bar, account menu, redirects

**Files:**
- Modify: `internal/control/web/shell.js` (rewrite the layout), `internal/control/web/router.js` (redirects), `internal/control/web/app.js` (wire theme, palette trigger, device mode), `internal/control/web/index.html`
- Test: `internal/control/webview_test.go`

**Interfaces:**
- Consumes: `icon()` (Task 2), `initTheme()` (Task 1).
- Produces (shell.js `mountShell`): same handles as today (`view, setActiveNav, refreshAgents, setOpen, sidebar, subscribeAgents, agentsNow, setBare, setAccountLabel`) plus `setBreadcrumb(crumbs)`, `setPalette(fn)`, and a `setDeviceMode(bool)` that trims the sidebar to the reduced set.
- Sidebar groups (spec): AGENTS (Home · Agents[folds: needs-you, running, last-5, "All agents (N) →"] · Schedules · Runs), SETUP (Runners · Models · Network · Secrets & variables · Tools), OBSERVABILITY (Dashboard); account at the bottom (avatar + name -> menu: Devices · Sign-in · Log out). Group names small grey caps; current item highlighted with an accent bar; icons in front of every item.
- Top bar: breadcrumb, "Search or jump to… ⌘K", theme moon/sun toggle, Stop all (always visible, also on the narrow bar).
- Redirects (router.js): `settings` and its sub-routes -> their new home (`#/runners`, `#/models`, `#/network`, `#/credentials`, `#/tools`); keep `jobs`->`agents`, `usage`->`dashboard`, `harnesses`->`agents`.

- [ ] **Step 1: Write failing tests** `TestShellGroupsAndAccountMenu` (groups, caps, accent bar, account menu items, device mode trims), `TestShellTopBarKeepsStopAll` (Stop all on the bar at narrow width), `TestRouterRedirectsOldSettings` (each old hash lands on a real view).
- [ ] **Step 2: Run them, verify FAIL.**
- [ ] **Step 3: Implement** the new shell + router redirects + app.js wiring.
- [ ] **Step 4: Run them, verify PASS.**
- [ ] **Step 5: Screenshot** the shell in both themes + one narrow width -> `tmp/shots-redesign/shell/`.
- [ ] **Step 6: Commit** `feat(web): grouped sidebar, top bar and account menu replace the Settings hub`.

### Task 4: Shared components — header, stats, tabs, cards, pills, dots

**Files:**
- Create: `internal/control/web/components.js`
- Test: `internal/control/webview_test.go`

**Interfaces (all take `h` first, return elements, text-only):**
- `pageHeader(h, title, blurb)`
- `statRow(h, stats)` — `stats: [{label, value, sub}]`
- `tabs(h, items, active, onPick)` — `items: [{id, label}]`
- `card(h, title, ...body)` and `cardGrid(h, ...cards)`
- `pill(h, text, kind)` — kind: `ok|warn|bad|info|mute`
- `dot(h, kind)` — kind: `g|r|y|n` (same mapping as `agentDot` in shell.js)
- `emptyState(h, text)`

- [ ] **Step 1: Write failing tests** `TestComponentsRenderTextOnly` (a `<`-containing string lands as text, not markup) and `TestComponentsShapes` (statRow/tabs/card/pill/dot produce the expected classes and text).
- [ ] **Step 2: Run, verify FAIL.**
- [ ] **Step 3: Implement components.js** styling against the Task-1 variables.
- [ ] **Step 4: Run, verify PASS.**
- [ ] **Step 5: Screenshot** a component demo page both themes -> `tmp/shots-redesign/components/`.
- [ ] **Step 6: Commit** `feat(web): shared header, stat, tab, card, pill and dot components`.

### Task 5: Shared component — the list table

**Files:**
- Modify: `internal/control/web/components.js`
- Test: `internal/control/webview_test.go`

**Interface:** `listTable(h, opts)` — `opts = { columns:[{key,label,sortable,render(row)}], rows, search, filters:[{id,label,options,value,onPick}], page, pageSize=25, sort:{key,dir}, onSort, onRow, empty }`. Client-side search (case-insensitive substring over the row's searchable text), filters, sortable columns, pages of 25, "problems first" ordering helper `byProblem(rows)` exported for pages. Footer shows "Rows per page" and "Showing a–b of N" with page buttons. A long name wraps, never ellipses.

- [ ] **Step 1: Write failing test** `TestListTableSearchFilterSortPage` — typing narrows, a filter narrows, clicking a sortable header re-orders, paging shows 25 and the footer count; a 120-char name wraps (assert no `text-overflow` class and the full text is present).
- [ ] **Step 2: Run, verify FAIL.**
- [ ] **Step 3: Implement** in components.js.
- [ ] **Step 4: Run, verify PASS.**
- [ ] **Step 5: Commit** `feat(web): a list table with search, filters, sort and pages of 25`.

### Task 6: Shared component — sticky save bar

**Files:**
- Modify: `internal/control/web/components.js`
- Test: `internal/control/webview_test.go`

**Interface:** `saveBar(h, { onSave, dirty })` — a bottom bar with a primary Save that is enabled while `dirty`; it sticks to the viewport bottom on long forms. Pages call `onSave` and show the result via the existing toast (`notice.js`).

- [ ] **Step 1: Write failing test** `TestSaveBarSticksAndSays` — the bar is present, Save disabled until dirty, pressing Save calls onSave once.
- [ ] **Step 2–4:** verify FAIL, implement, verify PASS.
- [ ] **Step 5: Commit** `feat(web): a sticky save bar for long forms`.

### Task 7: Home page

**Files:** Modify `internal/control/web/home.js`; Test `webview_test.go`.
**Consumes:** Task 4 + 5 components.
**Layout (spec):** big "What should an agent do?" box; chips for Runs on / Model (full name + host) / Tools that wrap; Edit details + Start; example tasks; three cards (Waiting for you with inline Allow/Deny, Today: runs + spend + small curve, Runners: answering/busy); Recent activity.

- [ ] **Step 1: failing test** `TestHomeShowsTheNewLayout` (prompt box, chips, three cards, recent activity; a long model name is not truncated).
- [ ] **Step 2–4:** FAIL, implement, PASS.
- [ ] **Step 5: Screenshot** both themes -> `tmp/shots-redesign/home/`.
- [ ] **Step 6: Commit** `feat(web): Home leads with the prompt and three status cards`.

### Task 8: Agents list page

**Files:** Modify `internal/control/web/agents.js`; Test `webview_test.go`.
**Layout:** heading + one sentence + stat row (running, needs you, runs today, tokens today) + tabs (All/Running/Needs you/Scheduled) + search + filters (runner, status) + `listTable` problems-first + row click opens the agent.

- [ ] **Step 1: failing test** `TestAgentsListUsesTheTable` (tabs, filters, paging, problems-first, row opens agent).
- [ ] **Step 2–4:** FAIL, implement, PASS.
- [ ] **Step 5: Screenshot** both themes -> `tmp/shots-redesign/agents/`.
- [ ] **Step 6: Commit** `feat(web): the Agents list is a searchable, sortable table`.

### Task 9: Agent page

**Files:** Modify `internal/control/web/agent.js`, `session.js`; Test `webview_test.go`.
**Layout:** header (name, status pill, Edit / ⋯ / Run now, one-line meta) + tabs Conversation · Runs · What it may do · Definition (YAML moves here) + left conversation (your messages right-aligned, tool calls as compact grey lines, input with Send/End) + right cards (This session, Budget with bar, May reach, Tools in the sandbox).

- [ ] **Step 1: failing test** `TestAgentPageTabsAndRightColumn` (tabs switch; Definition holds the YAML; right column cards present).
- [ ] **Step 2–4:** FAIL, implement, PASS.
- [ ] **Step 5: Screenshot** both themes -> `tmp/shots-redesign/agent/`.
- [ ] **Step 6: Commit** `feat(web): the agent page is tabs with a right-hand status column`.

### Task 10: Runners list page

**Files:** Create `internal/control/web/runners.js` (move `runnersView` out of app.js); Modify `app.js`; Test `webview_test.go`.
**Layout:** heading + sentence + figures (runners, not answering, jobs running of slots, need an update) + search + filters (status, kind, version) + table problems-first with an "update" tag.

- [ ] **Step 1: failing test** `TestRunnersListFiguresAndTable` (figures, filters, problems-first, update tag).
- [ ] **Step 2–4:** FAIL, implement, PASS.
- [ ] **Step 5: Screenshot** both themes -> `tmp/shots-redesign/runners/`.
- [ ] **Step 6: Commit** `feat(web): the Runners list shows figures and problems first`.

### Task 11: Runner detail page

**Files:** Modify `runners.js` (move `runnerView`), `settings.js`; Test `webview_test.go`.
**Layout:** tabs Overview · Settings · Blocked tools · Images & tools · Runs. Settings grouped into cards (Capacity, Waiting for people, Model prices, Blocked tools), each field with its explanation under the label, sticky save bar (Task 6), right column with Status + Recent runs. A runner that does not answer reads as "not answering".

- [ ] **Step 1: failing test** `TestRunnerDetailTabsAndSaveBar` (tabs, grouped cards, save bar, down-runner wording).
- [ ] **Step 2–4:** FAIL, implement, PASS.
- [ ] **Step 5: Screenshot** both themes -> `tmp/shots-redesign/runner/`.
- [ ] **Step 6: Commit** `feat(web): the runner detail is tabs with grouped setting cards and a save bar`.

### Task 12: Models page

**Files:** Modify `models.js`; Test `webview_test.go`.
**Layout:** one sentence (connection vs model) + figures (connections, models+agents using them, unencrypted, spent today) + tabs Models · Connections · Prices. Table grouped by connection; group row shows type, address, "your network", "unencrypted" tag; model rows show full name, price per 1M in/out, "used by N agents", status; switched-off connections greyed; "+ Add connection".

- [ ] **Step 1: failing test** `TestModelsGroupsByConnection` (group rows, tags, greyed-off, figures).
- [ ] **Step 2–4:** FAIL, implement, PASS.
- [ ] **Step 5: Screenshot** both themes -> `tmp/shots-redesign/models/`.
- [ ] **Step 6: Commit** `feat(web): Models groups its table by connection`.

### Task 13–19: remaining pages (same pattern)

Apply the visual system + list/detail pattern to, one commit each with tests and both-theme screenshots:
- **Task 13 Network** (`network.js`) -> `tmp/shots-redesign/network/`
- **Task 14 Secrets & variables** (`credentials.js`)
- **Task 15 Tools** (gather tool sets, mirror status, per-runner cache from `toolcache.js`, blocked tools per runner as links)
- **Task 16 Schedules** (`schedules.js`)
- **Task 17 Runs** (`runs.js`)
- **Task 18 Dashboard** (`dashboard.js`)
- **Task 19 Devices + Sign-in** (`devices.js`, `signin.js`; keep device-mode reduced set and the no-"Log out"-while-signed-out rule)

Each: failing view test -> FAIL -> implement -> PASS -> screenshots both themes -> commit `feat(web): <page> on the new shell`.

### Task 20: Command palette (⌘K)

**Files:** Create `internal/control/web/command.js`; Modify `shell.js`, `app.js`; Test `webview_test.go`.
**Interface:** `commandPalette(h, { items, onPick })` — a dialog searching pages, agents and runners by name with keyboard navigation (up/down/Enter/Escape), client-side over data the UI already loads. The top-bar "Search or jump to… ⌘K" opens it.

- [ ] **Step 1: failing test** `TestPaletteSearchesAndNavigates` (typing filters, Enter picks, Escape closes).
- [ ] **Step 2–4:** FAIL, implement, PASS.
- [ ] **Step 5: Screenshot** both themes -> `tmp/shots-redesign/palette/`.
- [ ] **Step 6: Commit** `feat(web): a command palette finds any page, agent or runner`.

### Task 21: Serve list, device sweep, final gate

**Files:** Modify `internal/control/remote_serve.go` (`appFiles`: add icons.js, components.js, theme.js, command.js, runners.js and any asset); Test `webview_test.go`.

- [ ] **Step 1:** Confirm `TestRemoteServesEveryImportedModule` passes (it fails if a new module is missing from `appFiles`).
- [ ] **Step 2:** `golangci-lint cache clean`, `make check`, `GOOS=windows go vet ./...` — all green.
- [ ] **Step 3: Commit** `chore(web): serve the new modules and assets`.