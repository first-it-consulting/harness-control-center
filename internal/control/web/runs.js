// The runs page: every run on every runner, newest first, filterable by
// state and by runner. The runner rides in the address (#/runs/<runner> or
// #/runs/<state>/<runner>) so a link that says "on this runner" lands on
// this runner's runs; the two selects also work by hand.

import { TERMINAL } from "./states.js";

// JOB_FILTERS are the runs table's state views.
const JOB_FILTERS = [
  ["", "All jobs", () => true],
  ["failed", "Failed", (j) => j.state === "failed"],
  ["stopped", "Stopped (time, budget, cancelled)", (j) => ["timed_out", "over_budget", "cancelled"].includes(j.state)],
  ["active", "Running or waiting", (j) => !TERMINAL.has(j.state)],
  ["succeeded", "Succeeded", (j) => j.state === "succeeded"],
];

// JOB_COLUMNS are the table's columns, in order. A narrow screen stacks
// each row as a card and reads its column's name from the cell's
// data-label, so nothing sits off to the right of a sideways scroll.
const JOB_COLUMNS = ["State", "Harness", "Runner", "Started", "Duration", "Usage", "Results", "Detail"];

const isState = (x) => x === "" || JOB_FILTERS.some(([id]) => id === x);

// runsSplit reads the address. A first part that is a state view is the
// state and the second part the runner; a first part that is not a state is
// the runner (state: all). So #/runs/failed is the failed view, #/runs/build-box
// is build-box's runs, and #/runs/failed/build-box is both.
export function runsSplit(a, b) {
  if (isState(a)) return { state: a, runner: b || "" };
  return { state: "", runner: a || "" };
}

// runsURL builds the address from a state and a runner.
export function runsURL(state, runner) {
  if (!runner) return "#/runs" + (state ? "/" + state : "");
  if (!state) return "#/runs/" + encodeURIComponent(runner);
  return "#/runs/" + state + "/" + encodeURIComponent(runner);
}

// jobsView renders the runs page. deps come in as ui:
// { h, api, set, show, fail, badge, fmtTime, fmtWhen = fmtTime, fmtDuration, fmtUsage, plural, every }.
export async function jobsView(ui, filter, runnerParam) {
  const { h, api, set, show, fail, badge, fmtTime, fmtWhen = fmtTime, fmtDuration, fmtUsage, plural, every } = ui;
  const { state, runner } = runsSplit(filter, runnerParam);
  const chosen = JOB_FILTERS.find(([id]) => id === state) || JOB_FILTERS[0];
  const show_ = h("select", { name: "jobs-filter", "aria-label": "Show", onchange: (e) => { location.hash = runsURL(e.target.value, runner); } },
    JOB_FILTERS.map(([id, label]) => h("option", { value: id, selected: id === chosen[0] }, label)));
  const runnerSel = h("select", { name: "jobs-runner", "aria-label": "Runner", onchange: (e) => { location.hash = runsURL(state, e.target.value); } });
  const body = h("tbody");
  const errors = h("div");
  const note = h("div");
  show(
    h("div", { class: "head" },
      h("div", {}, h("h1", {}, "Runs"), h("p", { class: "muted" }, "Every run on every runner, newest first.")),
      h("div", { class: "actions" },
        h("label", { class: "inline" }, "Show ", show_),
        h("label", { class: "inline" }, "Runner ", runnerSel),
        h("a", { class: "button primary", href: "#/harnesses" }, "Start a harness"))),
    errors,
    note,
    h("div", { class: "table-wrap" }, h("table", { class: "stack-table" },
      h("thead", {}, h("tr", {}, JOB_COLUMNS.map((t) => h("th", {}, t)))),
      body)));
  const load = async () => {
    try {
      const [data, refs] = await Promise.all([
        api("GET", "/api/jobs"),
        api("GET", "/api/runners?status=false").catch(() => []),
      ]);
      set(errors, ...Object.entries(data.errors).map(([r, e]) =>
        h("div", { class: "error-box" }, "Runner " + r + " is unreachable: " + e)));
      const names = (Array.isArray(refs) ? refs : []).map((r) => r.name);
      // The runner select lists every runner; an address naming one that is
      // not here keeps it as the chosen option so the note can explain.
      set(runnerSel,
        h("option", { value: "", selected: runner === "" }, "All runners"),
        ...names.map((n) => h("option", { value: n, selected: n === runner }, n)),
        ...(runner && !names.includes(runner) ? [h("option", { value: runner, selected: true }, runner)] : []));
      let jobs = data.jobs;
      set(note);
      if (runner && !names.includes(runner)) {
        set(note, h("div", { class: "notice-box" }, runner + " is not a runner here; showing every run."));
      } else if (runner) {
        jobs = jobs.filter((j) => j.runner === runner);
      }
      jobs = jobs.filter(chosen[2]);
      if (jobs.length === 0) {
        set(body, h("tr", {}, h("td", { colspan: 8, class: "muted" },
          data.jobs.length === 0 ? "No jobs yet." : runner && names.includes(runner) ? "No runs on " + runner + " yet." : "No jobs to show here.")));
        return;
      }
      set(body, ...jobs.map((j) => {
        const href = "#/job/" + encodeURIComponent(j.runner) + "/" + encodeURIComponent(j.id);
        return h("tr", { class: "link", onclick: () => { location.hash = href; } },
          h("td", { "data-label": JOB_COLUMNS[0] }, badge(j.state)),
          h("td", { "data-label": JOB_COLUMNS[1] }, h("a", { href }, j.harness), j.parent && h("div", { class: "muted" }, "helper of " + j.parent)),
          h("td", { "data-label": JOB_COLUMNS[2] }, j.runner),
          h("td", { "data-label": JOB_COLUMNS[3] }, fmtWhen(j.started || j.created)),
          h("td", { "data-label": JOB_COLUMNS[4] }, fmtDuration(j.started, j.finished)),
          h("td", { "data-label": JOB_COLUMNS[5], title: j.usage ? undefined : "No usage recorded: the job used no model, or the runner no longer has its details" }, fmtUsage(j.usage)),
          h("td", { "data-label": JOB_COLUMNS[6], title: j.results && j.results.files > 0 ? undefined : "No files handed back" }, j.results && j.results.files > 0 ? plural(j.results.files, "file") : "–"),
          h("td", { class: "detail", "data-label": JOB_COLUMNS[7] }, j.error || ""));
      }));
    } catch (err) {
      fail(err);
    }
  };
  await load();
  every(3000, load);
}
