// The card-gap sweep: every page and tab, the smallest air between two
// stacked cards, as a table. The rule the pages wear is 20px between
// stacked cards (16px on a phone is the existing phone rule, and the
// table says so when it measures one); a 0px row is cards touching.
//
// It is a driver for the browser-automation skill, so the browser, the
// console capture and the teardown are the skill's:
//
//   node <browser-automation skill>/browser.mjs "<base>/?sweep=app" \
//     --script hack/sweep-gaps.mjs
//
// Two modes, picked by ?sweep= (default: app when the base serves the
// real index.html, mocks otherwise):
//
//   app   - the real Control Center. Every hash route, tabs clicked
//           through, agent and runner names discovered from the lists.
//           Needs a signed-in browser; a route that lands on sign-in
//           reports n/a.
//   mocks - the shot harness's throwaway pages (_runs.html & co), which
//           mount the real views with mock data and need no server data.
//
// Phases: 1280 graphite, 1280 light, 390 graphite (the phone). The theme
// is the app's own (localStorage hcc-theme), set before every load.
//
// The measurement: every .card with a box inside #view, grouped by its
// parent, consecutive pairs that overlap horizontally (stacked, not side
// by side) contribute next.top - prev.bottom. The table reports the
// smallest of those per page and tab, with the pair count, so a page with
// one pair is not read as well-measured as one with twenty.

const PHASES = [
  { w: 1280, h: 900, theme: "graphite", tag: "1280-graphite" },
  { w: 1280, h: 900, theme: "light", tag: "1280-light" },
  { w: 390, h: 900, theme: "graphite", tag: "390-graphite" },
];

// The real app's routes, in the sidebar's order. The two detail pages
// take a name discovered from their list.
const APP_ROUTES = [
  { tag: "home", hash: "#/" },
  { tag: "agents", hash: "#/agents" },
  { tag: "agent", hash: "#/agent/", name: "agent" },
  { tag: "schedules", hash: "#/schedules" },
  { tag: "runs", hash: "#/runs" },
  { tag: "runners", hash: "#/runners" },
  { tag: "runner", hash: "#/runner/", name: "runner" },
  { tag: "models", hash: "#/models" },
  { tag: "network", hash: "#/network" },
  { tag: "credentials", hash: "#/credentials" },
  { tag: "tools", hash: "#/tools" },
  { tag: "mcp", hash: "#/mcp-servers" },
  { tag: "mcp-server", hash: "#/mcp-server/", name: "mcp" },
  { tag: "dashboard", hash: "#/dashboard" },
  { tag: "devices", hash: "#/devices" },
  { tag: "signin-settings", hash: "#/signin-settings" },
];

// The shot harness's pages. A page whose mock is missing reports n/a.
const MOCK_PAGES = [
  { tag: "home", file: "_home.html" },
  { tag: "agents", file: "_agents.html" },
  { tag: "agent", file: "_agent.html" },
  { tag: "schedules", file: "_sched.html" },
  { tag: "runs", file: "_runs.html" },
  { tag: "runners", file: "_runners.html" },
  { tag: "runner", file: "_runner.html" },
  { tag: "models", file: "_models.html" },
  { tag: "network", file: "_network.html" },
  { tag: "credentials", file: "_credentials.html" },
  { tag: "tools", file: "_tools.html" },
  { tag: "dashboard", file: "_dash.html" },
  { tag: "devices", file: "_devices.html" },
  { tag: "signin-settings", file: "_signin.html" },
];

// The gaps between the stacked cards in #view, as the page wears them.
const MEASURE = `(() => {
  const view = document.querySelector("#view");
  if (!view) return { err: "no #view" };
  const cards = [...view.querySelectorAll(".card")].filter((c) => {
    const r = c.getBoundingClientRect();
    return r.width > 0 && r.height > 0;
  });
  const byParent = new Map();
  for (const c of cards) {
    const p = c.parentElement;
    if (!byParent.has(p)) byParent.set(p, []);
    byParent.get(p).push(c);
  }
  let min = null, pairs = 0, worst = "";
  for (const list of byParent.values()) {
    for (let i = 1; i < list.length; i++) {
      const a = list[i - 1].getBoundingClientRect();
      const b = list[i].getBoundingClientRect();
      // Stacked means they share a column: side-by-side cards in a grid
      // are not a gap the rule speaks of.
      if (Math.min(a.right, b.right) - Math.max(a.left, b.left) < 10) continue;
      const gap = Math.round(b.top - a.bottom);
      pairs += 1;
      if (min === null || gap < min) {
        min = gap;
        const name = (el) => ((el.querySelector("h2, h3, .card-title") || {}).textContent || "?").trim().slice(0, 24);
        worst = name(list[i - 1]) + " -> " + name(list[i]);
      }
    }
  }
  return { min, pairs, cards: cards.length, worst };
})()`;

const load = async (page, phase, url) => {
  await page.setViewportSize({ width: phase.w, height: phase.h });
  await page.goto(url, { waitUntil: "load" });
  try {
    await page.waitForSelector("#view .card, #view table, #view h1", { timeout: 8000 });
  } catch (e) {
    return false;
  }
  await page.waitForTimeout(400);
  return true;
};

// The theme is the app's own memory: set once per phase, and every load
// after it reads the phase's theme. localStorage outlives the gotos on
// this origin, so one write covers the whole phase.
const setTheme = async (page, phase, base) => {
  await page.setViewportSize({ width: phase.w, height: phase.h });
  await page.goto(base, { waitUntil: "load" }).catch(() => {});
  await page.evaluate((t) => {
    try { localStorage.setItem("hcc-theme", t); } catch (e) { /* no storage, no theme */ }
  }, phase.theme);
};

// The tabs a page wears, clicked through in order: the measurement is of
// the panel that shows, and a page whose tabs never render measures its
// first panel only.
const tabsOf = (page) => page.evaluate(() =>
  [...document.querySelectorAll("#view .tabs .tab, #view .tab")].map((t) => (t.textContent || "").trim()));

const clickTab = async (page, i) => page.evaluate((n) => {
  const tabs = [...document.querySelectorAll("#view .tabs .tab, #view .tab")];
  if (tabs[n]) tabs[n].click();
}, i);

export default async function run(page) {
  const here = new URL(page.url());
  const base = here.origin + here.pathname;
  const mode = here.searchParams.get("sweep")
    || (here.pathname.endsWith("index.html") || here.pathname.endsWith("/") ? "app" : "mocks");
  const rows = [];
  const names = {};

  for (const phase of PHASES) {
    await setTheme(page, phase, base);
    for (const route of mode === "app" ? APP_ROUTES : MOCK_PAGES) {
      let url;
      if (mode === "app") {
        if (route.name) {
          // The detail page needs a name the lists know: discover it once
          // per phase from the list that links to it.
          const list = route.name === "agent" ? "#/agents" : route.name === "mcp" ? "#/mcp-servers" : "#/runners";
          const prefix = route.name === "agent" ? "#/agent/" : route.name === "mcp" ? "#/mcp-server/" : "#/runner/";
          if (!names[phase.tag + route.name]) {
            if (!(await load(page, phase, base + list))) { names[phase.tag + route.name] = null; continue; }
            names[phase.tag + route.name] = await page.evaluate((p) => {
              // The list's rows walk by click, not by link, so the only
              // link of the prefix can be a tab of the detail (the MCP
              // list's Used-by column): take the plain remainder when
              // there is one, else the first segment of the first link.
              const hrefs = [...document.querySelectorAll('#view a[href^="' + p + '"]')]
                .map((x) => decodeURIComponent(x.getAttribute("href").slice(p.length)));
              const plain = hrefs.find((n) => n !== "" && !n.includes("/"));
              if (plain) return plain;
              const first = hrefs.length > 0 ? hrefs[0].split("/")[0] : "";
              return first !== "" ? first : null;
            }, prefix);
          }
          if (!names[phase.tag + route.name]) { rows.push([phase.tag, route.tag, "n/a", "-", "-", "no name in the list"]); continue; }
        }
        url = base + route.hash + (route.name ? encodeURIComponent(names[phase.tag + route.name]) : "");
      } else {
        url = base + route.file + "?v=sweep-" + phase.tag;
      }
      if (!(await load(page, phase, url))) { rows.push([phase.tag, route.tag, "n/a", "-", "-", "nothing rendered"]); continue; }
      const n = (await tabsOf(page)).length;
      for (let i = 0; i < Math.max(n, 1); i++) {
        if (i > 0) {
          await clickTab(page, i);
          await page.waitForTimeout(400);
        }
        const label = n > 0 ? route.tag + "·tab" + i : route.tag;
        const m = await page.evaluate(MEASURE);
        if (m.err) { rows.push([phase.tag, label, "n/a", "-", "-", m.err]); continue; }
        rows.push([phase.tag, label, m.min === null ? "no stacked cards" : m.min + "px",
          m.pairs, m.cards, m.min === null ? "" : m.worst]);
      }
    }
  }

  const head = ["phase", "page/tab", "min gap", "pairs", "cards", "tightest pair"];
  const table = [head.join(" | "), ...rows.map((r) => r.join(" | "))].join("\n");
  console.log(table);
  return { mode, table, rows: rows.length };
}