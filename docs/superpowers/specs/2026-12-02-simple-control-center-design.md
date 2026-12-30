# A simple, modern Control Center

Status: implemented in #90 (daf5aa9).

- Date: 2026-12-02
- Status: approved by the user ("Looks much better. go for it.")
- Mockup: `2026-12-02-simple-control-center-mockup.html` (open it in a browser)
- Beans: "UI: move the navigation into a left sidebar", "UI: make the Control Center simple and modern"

## Why

The user: "the whole page is much too complicated. No one really understands
how to use it... The UX must be very modern and simple to use." Pages are not
well organized, there are no descriptions, hovers do not exist. The model is
Claude's web app: a clean sidebar, one main area, context on the right. A wizard
was rejected as old style.

## Goals

- Three main screens, in the mockup:
  1. **Home**: one question in the middle, "What should an agent do?", with
     runner, model and schedule as chips under it; two summary cards (agents
     that wait for you, spent today).
  2. **All agents**: search, filter chips (needs you, running, scheduled,
     failed, runner), one table (agent, status, runner, next/last run).
  3. **One agent**: the conversation using the full width between sidebar and
     right panel (agent left, you right, drafts as cards at most ~720px wide
     with Approve & send / Edit / Discard), one reply input at the bottom;
     right panel: environment, what it may reach (hover says why), budget,
     runs.
- **Sidebar** on every page: New agent, Search, Schedules, Settings; then
  "Needs you" (yellow dots, with count), "Running", "Recent" (5-8), and
  "All agents (n)". **Stop everything** is always visible at the bottom.
  On narrow screens the sidebar folds into a menu button (needed for step 3,
  the phone).
- **Settings** holds everything advanced: Runners, Connections (models),
  Network, Secrets & variables, Policies, Harness files. Each settings page
  starts with one plain sentence saying what it is for.
- **Descriptions and hovers everywhere**: every page has a one-line subtitle;
  every non-obvious field, badge and permission has a hover (title/tooltip)
  in plain words, built with `h()` like all other text.

## Non-goals

- No new framework, no build step, no dependencies (project rule): plain ES
  modules and CSS.
- Nothing about safety changes: deny by default, `hcc explain` stays the
  source of what an agent may do; the Home question creates a harness through
  the same strict spec and shows its explanation before the first run.
- Approve & send for drafts depends on approval gates (existing) and later on
  supervisors (step 2); the first version shows pending approvals there.

## Approaches

1. **Rebuild the shell, move existing pages under it (picked).** New layout
   (sidebar, main, right panel) and the three main screens; existing pages
   (runners, connections, network, secrets, harness form) move under Settings
   mostly unchanged, then get subtitles and hovers. Incremental, each PR
   usable.
2. Rewrite every page at once. One big risky PR; rejected.
3. Adopt a UI framework. Breaks the no-build, no-dependency rule and the CSP
   discipline; rejected.

## Order (each its own pull request, after feat/live-sessions is merged)

1. **Shell**: left sidebar with the sections above and the kill switch,
   menu button on narrow screens, existing pages reachable from it (Settings
   groups the advanced ones). Commit `hack/` screenshot script (`snap.mjs`)
   for layout checks at 1770, 976, 400 px.
2. **One agent page**: the current session view becomes the agent page in the
   mockup's layout (full-width conversation, right panel). Jobs of a harness
   are its "Runs".
3. **All agents** page and the sidebar sections (needs you / running / recent).
4. **Home** with the "What should an agent do?" question (creates a harness
   with safe defaults, shows the explanation, then starts it).
5. **Descriptions and hovers** pass over every page, plus Settings subtitles.

## Lead's calls (the user can overrule)

- "Agent" in the UI = a harness and its runs; "session" stays the technical
  word in code.
- Every layout PR is checked with headless Chrome screenshots at three widths
  and once by the user in the browser before merge.

## Left to the builder

Exact CSS, icons (inline SVG, no icon font), how Home turns a sentence into a
harness (a template plus the existing form is fine for the first version).
