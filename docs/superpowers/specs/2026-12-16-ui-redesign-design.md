# Web UI redesign: navigation, look and list pages

Status: implemented in #90 (daf5aa9).

Date: 2026-12-16. Status: approved by the owner after reviewing mockups.

## Why

A newcomer cannot tell from today's UI what hcc does or where things are. Half the product hides behind one "Settings" hub of cards (runners, connections, network, secrets, agent files, all runs, devices, sign-in). Controls run together, and feedback sits off-screen. The owner wants the UI to feel like the LiteLLM admin UI: modern, calm, and friendly. That means a grouped sidebar with icons, clean separated cards, tabs inside pages, list pages that scale, and a better color scheme.

Success: someone who has never seen hcc can find runners, models and secrets from the sidebar without being told. Lists stay usable with 100+ entries. The UI looks clearly better than before in screenshots.

## Goals

- Replace the Settings hub with a grouped sidebar. Every page is reachable in one click from the sidebar or the account menu.
- A top bar on every page: breadcrumb, "Search or jump to… ⌘K", theme switch, Stop all.
- New visual system: Graphite (dark, default) and Light themes on CSS variables. Cards with borders and radius, clear spacing, tabs, pills and status dots.
- One list-page pattern for Agents, Runners, Models, Secrets & variables, Tools and Runs: heading, one explaining sentence, figures row, tabs where useful, search and filters, a sortable table with pages of 25, problems first. A click on a row opens the detail page.
- Detail pages (agent, runner, connection, …) use tabs and a right-hand column of status cards.

## Non-goals

- No change to the backend API, the spec, policy or the runner, except small read endpoints a page needs and cannot get today (call them out in the plan).
- No new features beyond what the pages show today, except the figures rows and list search/filter/paging, which use data the API already returns or can count cheaply.
- Slate blue theme: not now. The variables must make it a pure color-set addition later.

## Anti-goals (a failure even if it works)

- Adding a build step, a framework, npm dependencies, a CSS framework or an icon font. The UI stays plain ES modules with no build, as today.
- Weakening the CSP or the "no innerHTML" rule (`TestWebNeverParsesHTML`). Agent-written text must still only enter the DOM as text.
- Cutting off names. Model names, agent names and hosts are never truncated with ellipsis. They wrap (`word-break: break-all` where needed). Dropdown/picker lists are wide enough to show the full name, plus its host underneath.
- Feedback the user cannot see. Save results use the existing toast (`notice.js`). Long forms get a sticky save bar at the bottom.
- Hiding the kill switch. Stop all stays visible at all times, also on narrow screens and outside any menu.
- Losing UI-first coverage. Every setting reachable today stays reachable in the web UI.

## Constraints

- `internal/control/web`: plain ES modules, `h()` helper only, strict CSP (no inline script or style attributes in served HTML). SVG icons are served as files or built with `document.createElementNS` from fixed path data in our own code. They are never parsed from strings.
- Paired devices (phone, `deviceName` mode) see a reduced set of pages today. Keep that rule: the sidebar shows only what the device may use.
- Narrow screens: the sidebar folds behind a menu button. The top bar keeps Stop all.
- `remote_serve.go` `appFiles` must list every new module and asset (`TestRemoteServesEveryImportedModule`).
- Tests come with the code (view tests in `webview_test.go`). Each finished step gets headless screenshots in both themes, which the lead checks.

## Approaches considered

1. **Restyle in place**: new CSS on today's markup, Settings hub kept. Cheapest, but it does not fix findability (the main complaint) and cannot give the list pattern. Rejected.
2. **Rewrite on a UI framework** (React/Tailwind like LiteLLM). It gives that look fastest, but it breaks the no-build, no-dependency, CSP and agent-text-safety rules. Rejected.
3. **New shell plus a shared component layer in our own ES modules, migrating page by page** (chosen). New `shell.js` (sidebar, top bar), a small component module (table with search/filter/paging, tabs, stat row, card, pill, sticky save bar, icon), and a CSS rewrite on variables. Existing views move onto it one at a time. It keeps every safety rule and ships in reviewable steps. It is the only approach that meets both the look and the constraints.

## Decided by the owner

- **Sidebar groups and items** (the Settings hub goes away):
  - AGENTS: Home · Agents (folds out: items that need you first, then running, then the last 5 used; then "All agents (N) →") · Schedules · Runs
  - SETUP: Runners · Models · Network · Secrets & variables · Tools
  - OBSERVABILITY: Dashboard
  - Account at the bottom (avatar + name, opens a menu): Devices · Sign-in · Log out
- The sidebar never grows with the number of agents (about 8 agent rows at most). The full list is the Agents page. ⌘K finds any agent or runner by name.
- Themes: **Graphite** (dark) is the default, **Light** is the alternative. The moon button in the top bar switches between them, remembered per browser.
- New logo and brand line (owner request): today's sidebar logo looks broken. The small "+" square and "Harness Control" wrap onto two lines. Make a new simple SVG mark, used for icon.svg and the PWA icons too, plus the name "Harness Control Center" on one line (shortened to "HCC" only when the sidebar is collapsed). It must be clearly visible in both themes.
- Icons in front of every sidebar item; group names as small grey caps; the current item highlighted with an accent bar.
- Status dots: green = succeeded/running, red = failed, yellow = needs you, grey = never ran/unknown (as shipped in #87).
- Home: big "What should an agent do?" box. Under it, chips for Runs on / Model (full name + host) / Tools that wrap rather than cut, plus Edit details and Start. Then example tasks. Then three cards: Waiting for you (Allow/Deny inline), Today (runs, spend, small curve), Runners (answering/busy). Then Recent activity.
- Agent page: header with name, status pill, Edit / ⋯ / Run now, and a one-line meta (runner, last run, risk). Tabs: Conversation · Runs · What it may do · Definition (the YAML moves here). Conversation on the left: your messages right-aligned, tool calls as compact grey lines, input with Send and End session. On the right, cards: This session, Budget (with bar), May reach, Tools in the sandbox.
- Runners: the list page with figures (runners, not answering, jobs running of slots, need an update), search and filters (status, kind, version), and a table with problems first and an "update" tag. The runner detail page has tabs Overview · Settings · Blocked tools · Images & tools · Runs. Settings are grouped into cards (Capacity, Waiting for people, Model prices, Blocked tools), each field with its explanation under the label, plus a sticky save bar and a right column with Status and Recent runs.
- Models: one sentence explaining connection vs model. Figures (connections, models + agents using them, unencrypted, spent today). Tabs Models · Connections · Prices. The table is grouped by connection; each group row shows type, address, "your network" and an "unencrypted" tag. Model rows show the full name, price per 1M in/out, "used by N agents" and status. Switched-off connections are greyed out. "+ Add connection".

The mockups the owner approved are in the lead's working copy under `tmp/.superpowers/brainstorm/70241-1797456997/content/` (layout-agents, agent-page, home-page-v2, runner-page, runners-list, models-page). They are reference for look and layout only. They contain the owner's host names, so do not commit them.

## Left to the builder

- Exact icon set: simple 24px stroke icons in the style of the mockups, drawn by us, a few lines of path data each.
- Network, Secrets & variables, Tools, Schedules, Runs, Dashboard and Devices pages: apply the list/detail pattern and the visual system. No owner mockup exists, so follow the approved pages. The Tools page gathers what exists today (tool sets, mirror status, cache per runner from `toolcache.js`, blocked tools per runner as links).
- ⌘K: a dialog that searches pages, agents and runners by name, with keyboard navigation. Keep it client-side over data the UI already loads.
- Route names and redirects: old `#/settings` and its sub-routes keep working (redirect to the new place) so bookmarks do not break.
- Order of migration and how to split it into commits (one commit per page or component is preferred, each with tests and screenshots).
