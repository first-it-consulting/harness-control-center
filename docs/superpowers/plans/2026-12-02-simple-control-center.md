# Simple Control Center Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans (or subagent-driven-development). Steps use checkbox (`- [ ]`) syntax.

**Goal:** Turn the Control Center web UI into the Claude-like layout of the approved mockup: left sidebar, one main area, right context panel; three main screens (Home, All agents, One agent); advanced pages under Settings; descriptions and hovers everywhere.

**Architecture:** Plain ES modules and CSS in `internal/control/web` (no build step, no dependencies, CSP without inline script/style, DOM only through `h()`). A new shell (`index.html` + `shell.js`) owns sidebar, main and panel; existing views render into `#view` unchanged at first and move under Settings. Small backend additions only where a screen needs data that does not exist (listed per PR).

**Tech Stack:** Go 1.x (`internal/control`), plain JS modules, CSS, node (only for `webview_test.go`), headless Chrome screenshots via `hack/ui-snap.mjs`.

**Spec:** `docs/superpowers/specs/2026-12-02-simple-control-center-design.md`, mockup `docs/superpowers/specs/2026-12-02-simple-control-center-mockup.html` (open in a browser; it is the visual reference).

## Global Constraints

- Five pull requests, in this order, each merged only with green CI before the next starts: (1) shell + sidebar, (2) agent page, (3) All agents + sidebar sections, (4) Home, (5) descriptions and hovers.
- `make check` (lint, race tests, govulncheck) clean before every push. `TestWebNeverParsesHTML` stays green.
- **Stop everything** is visible at every width on every page.
- Every PR: screenshots at 1770, 976 and 400 px wide with `hack/ui-snap.mjs` (committed in PR 1), no horizontal page scroll at any of them; the screenshots are attached to the bean as evidence and the lead looks at them before merge.
- Dark theme matching the mockup (background ~#1a1a1a, sidebar ~#151515, text ~#e8e6e3, muted ~#8a8783, status dots green/yellow/red/grey). Keep a light theme only if one exists today via `prefers-color-scheme`; otherwise dark only.
- "Agent" in the UI means a harness and its runs. Code keeps its names (harness, job, session).
- Commits authored `HW <712975+first-it-consulting@users.noreply.github.com>`, conventional commits, branch per PR off current `main`, squash merge.
- No change to safety: deny by default, `hcc explain` stays the source of what an agent may do.

## Review Focus

1. **Narrow screens (400 px):** sidebar folds into a menu button; the kill switch stays reachable without opening the menu.
2. **Deep links still work:** every existing hash route (`#/job/<runner>/<id>`, `#/sessions/...`, `#/runner/<name>`, `#/harness/<name>`, `#/schedules`, ...) still opens the right thing after the move (redirect where a route was renamed).
3. **Agent text stays text:** names, messages, errors from agents shown in the sidebar, lists and hovers go through `h()` text nodes (and `safetext` server-side), never attributes built from HTML.
4. **Many agents:** with 40 harnesses the sidebar stays within one screen (Needs you, Running, Recent max 8, All agents link).
5. **No runner reachable / Control Center restarted:** sidebar and Home render with an empty state and a plain sentence, not an error wall.

---

### PR 1: Shell with left sidebar

**Files:** `internal/control/web/index.html`, create `internal/control/web/shell.js`, `internal/control/web/app.js` (routing hooks), `internal/control/web/style.css`, create `hack/ui-snap.mjs` (from `/tmp/hcc-shots/snap.mjs`), tests in `internal/control/control_test.go` / `webview_test.go`.

- [ ] Branch `feat/ui-shell`. Bean "UI: move the navigation into a left sidebar" in-progress.
- [ ] Failing node view test `TestShellSidebar`: the shell renders a sidebar with items New agent, Search, Schedules, Settings, the section placeholder for agents, and `#stop-all` inside the sidebar; at a container width under 56rem the sidebar is hidden behind a button with `aria-expanded` and `#stop-all` is still in the visible header.
- [ ] Layout: CSS grid `sidebar | main` (the right panel belongs to pages that have one). Sidebar 240px, sticky, own scroll. Brand at top, then the four items, then an "Agents" area (PR 3 fills it; PR 1 shows "Recent" from the existing jobs list, max 8), then **Stop everything** pinned at the bottom.
- [ ] Settings page `#/settings` with a list of cards: Runners, Connections (models), Network, Secrets & variables, Harness files (the current Harnesses page), each with one sentence of what it is for; the old routes keep working (`#/runners` etc. still open their page, the sidebar highlights Settings).
- [ ] Remove the top navigation bar. Approvals banner and notice stay above the main area.
- [ ] Commit `hack/ui-snap.mjs` (usage comment at top: start CC, pass login URL, widths) and add `make ui-snap` that prints how to run it (no CI use).
- [ ] Screenshots 1770/976/400 of Dashboard and Settings into the bean. `make check`. PR "feat(web): move the navigation into a left sidebar". Merge when green and approved by the lead.

### PR 2: The agent page

**Files:** `internal/control/web/session.js` (becomes the conversation part), create `internal/control/web/agent.js`, `app.js`, `style.css`; Go: `internal/control/server.go` only if a harness-level view needs data.

- [ ] Bean "UI: agent page" in-progress. Branch `feat/ui-agent-page`.
- [ ] Route `#/agent/<harness>` (and `#/agent/<harness>/<runner>/<job>` for one run). It shows the newest run of that harness: if it is a live session, the conversation; otherwise the console/result of that run in the same frame.
- [ ] Layout as mockup screen 3: top bar with name and state ("waits for you", "running", "finished", "failed"); conversation full width between sidebar and right panel (agent rows left, "you" rows right, tool rows one line collapsed); pending approvals of that job shown inline as cards with Approve / Deny (reuse existing approval API); one input at the bottom for sessions.
- [ ] Right panel (280px, stacks under the conversation below ~75rem container width): Environment (runner, model), May reach (egress hosts from `hcc explain`/check data, each with a hover from the explanation line), Budget (usage / limit), Runs (last 10 jobs of this harness, link each to `#/agent/<harness>/<runner>/<job>`), Schedule if any, actions: Run now, Edit (opens the harness form), Stop.
- [ ] `#/sessions/<runner>/<id>` and `#/job/<runner>/<id>` redirect to the agent page of that job's harness and job.
- [ ] Tests: node view test for the layout states (session waiting, running job, finished job, failed job, pending approval card), Go test for any new endpoint. Screenshots. PR "feat(web): one page per agent". Merge when green and approved.

### PR 3: All agents and the sidebar sections

**Files:** create `internal/control/web/agents.js`, `shell.js`, `style.css`; Go: `internal/control/server.go` + test.

- [ ] Bean "UI: All agents page and sidebar sections". Branch `feat/ui-all-agents`.
- [ ] Backend: `GET /api/agents` returns one row per harness in the library: name, description, risk, runner (target), status (`needs_you` if a job of it is `waiting` or `awaiting_approval`; `running` if `queued|provisioning|running`; `failed` if the newest job failed; `scheduled` if it has an active schedule; else `idle`), newest job (runner, id, state, lastEvent/finished), next scheduled run. Built from the existing harness library, jobs and schedules the CC already fetches; unreachable runners leave their fields empty, never fail the request. Go test with a fake runner list including an unreachable runner.
- [ ] Sidebar: sections **Needs you** (with count and per-agent hint like "3 drafts"/"1 approval"), **Running**, **Recent** (max 8), **All agents (n)**; polls `/api/agents` every 5s; status dots yellow/green/grey/red; each row links to `#/agent/<harness>`.
- [ ] Page `#/agents`: search box (client-side filter on name/description), filter chips (All, Needs you, Running, Scheduled, Failed, Runner ▾), table: Agent (dot + name + description muted), Status, Runner, Next / last run. Row click opens the agent page. Empty state: "No agents yet. Create one on Home."
- [ ] Old `#/dashboard`, `#/jobs`, `#/sessions` routes redirect to `#/agents` (keep `#/jobs` reachable from Settings as "All runs" for debugging).
- [ ] Tests + screenshots with 40 fake harnesses (sidebar must fit one screen). PR "feat(web): All agents and a sidebar that stays short". Merge when green and approved.

### PR 4: Home

**Files:** create `internal/control/web/home.js`, `harness-form.js` (reuse), `style.css`; Go only if a template endpoint is needed.

- [ ] Bean "UI: Home". Branch `feat/ui-home`.
- [ ] Route `#/` and `#/home` = Home: heading "What should an agent do?", one large text box, chips under it: Runs on (runner select), Model (connection select), When (Once now / Every morning / Every hour / Custom cron), and a primary button "Create agent".
- [ ] "Create agent" builds a harness from a safe template (runtime claude-code, the chosen model connection, session on, no egress beyond the model, no credentials, sandbox defaults, name derived from the first words, editable), runs the existing check endpoint, and shows the explanation and risk in a confirm dialog with "Start" and "Edit details" (opens the existing harness form prefilled). Start saves the harness and starts it (or adds the schedule) and opens its agent page.
- [ ] Two summary cards under the box: "N agents wait for you" (link to the first one) and "Spent today $x" (sum of today's usage from `/api/agents` jobs; hide if unknown).
- [ ] Tests: node test for the template content (must contain no egress except the model host and no credentials) and for the confirm dialog showing the explanation; Go test if a new endpoint. Screenshots. PR "feat(web): a Home page that starts an agent from one sentence". Merge when green and approved.

### PR 5: Descriptions and hovers

**Files:** all views in `internal/control/web`, `style.css`.

- [ ] Bean "UI: descriptions and hovers on every page". Branch `feat/ui-help`.
- [ ] Every page has a one-sentence subtitle under its title saying what it is for, in plain words for a newcomer.
- [ ] A small tooltip helper in `shell.js`: `tip(el, text)` sets `title` and an accessible custom tooltip (CSS only positioning, text through `h()`), shown on hover and focus; used for status badges, risk badges, permissions/egress hosts (text from the explanation), runner states, budget, every non-obvious form field in the harness form and settings pages.
- [ ] Buttons with icons get `aria-label` and a tooltip.
- [ ] Test: a node test that walks each view and fails if a `.badge`, `.dot` or `button` without visible text has no tooltip/aria-label. Screenshots. PR "feat(web): explain every page and control". Merge when green and approved.

### After PR 5

- [ ] Redeploy is not needed for UI-only PRs (the UI is in the Control Center binary). The lead builds `bin/hcc` from `main`, starts the Control Center and opens it for the user.
