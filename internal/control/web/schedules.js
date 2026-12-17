import { ask } from "./ask.js";
// The Schedules page: the harnesses with a trigger, their state, when the
// next run is due and when the last one ran. Times are UTC on the runner;
// they are shown here in the reader's time.

// SCHEDULE_COLUMNS are the table's columns, in order. A narrow screen
// stacks each row as a card and reads its column's name from the cell's
// data-label, so the row's own buttons stay on the screen.
const SCHEDULE_COLUMNS = ["State", "Harness", "Runner", "When", "Runs", "Next run", "Last run", "Detail"];

// schedulesView renders the page (ui.show) and keeps it fresh (ui.every).
// deps come in as ui: { h, api, set, show, fail, badge, fmtTime, fmtWhen = fmtTime, every }.
export async function schedulesView(ui) {
  const { h, api, set, show, fail, badge, fmtTime, fmtWhen = fmtTime, every } = ui;
  const body = h("tbody");
  const errors = h("div");
  show(
    h("div", { class: "head" },
      h("div", {}, h("h1", {}, "Schedules"),
        h("p", { class: "muted" }, "Harnesses with a trigger run on their own. Times are UTC on the runner; shown here in your time.")),
      h("div", { class: "actions" }, h("a", { class: "button primary", href: "#/harnesses", title: "Open a harness and set \"When it runs\" to a schedule" }, "Choose a harness to schedule"))),
    errors,
    h("div", { class: "table-wrap" }, h("table", { class: "stack-table" },
      h("thead", {}, h("tr", {}, [...SCHEDULE_COLUMNS, ""].map((t) => h("th", {}, t)))),
      body)));
  const load = async () => {
    try {
      const data = await api("GET", "/api/schedules");
      set(errors, ...Object.entries(data.errors).map(([r, e]) => h("div", { class: "error-box" }, "Runner " + r + " is unreachable: " + e)));
      if (data.schedules.length === 0) {
        set(body, h("tr", {}, h("td", { colspan: 9, class: "muted" }, "No schedules. A harness with spec.trigger becomes one when you start it.")));
        return;
      }
      set(body, ...data.schedules.map((s) => scheduleRow(ui, s)));
    } catch (err) {
      fail(err);
    }
  };
  await load();
  every(5000, load);
}

// scheduleRow is one schedule's row. The last run shows when it started (in
// the reader's time) beside the link to the job it made; a schedule saved
// before the time was kept shows the link alone. A schedule whose model sits
// at a switched-off connection will fail when it fires, so the row says so -
// but a finished schedule can not fire again, and stays quiet.
export function scheduleRow(ui, s) {
  const { h, api, fail, badge, fmtTime, fmtWhen = fmtTime } = ui;
  const path = "/api/runners/" + encodeURIComponent(s.runner) + "/schedules/" + encodeURIComponent(s.id);
  const act = (method, what, question) => async () => {
    if (question && !(await ask(question))) return;
    try {
      await api(method, what ? path + "/" + what : path);
      schedulesView(ui);
    } catch (err) {
      fail(err);
    }
  };
  const when = s.cron
    ? h("span", {}, h("code", {}, s.cron), " UTC")
    : "loop, at most " + s.maxRuns + " runs" + (s.interval ? ", " + Math.round(s.interval / 6e10) + " min apart" : "");
  const kind = { active: "running", paused: "cancelled", finished: "queued" }[s.state] || s.state;
  const cell = (i, ...kids) => h("td", { "data-label": SCHEDULE_COLUMNS[i] }, ...kids);
  return h("tr", {},
    cell(0, badge(s.state, kind, s.state),
      s.offConnection && s.state !== "finished" && badge("will fail: connection switched off", "failed", "off")),
    cell(1, s.harness),
    cell(2, s.runner),
    cell(3, when),
    cell(4, String(s.runs)),
    cell(5, s.nextRun ? fmtWhen(s.nextRun) : "–"),
    cell(6, s.lastJob
      ? h("span", {}, s.lastRunAt ? fmtWhen(s.lastRunAt) + " - " : "",
          h("a", { href: "#/job/" + encodeURIComponent(s.runner) + "/" + encodeURIComponent(s.lastJob) }, "open"))
      : "–"),
    h("td", { class: "detail", "data-label": "Detail" }, s.message || ""),
    h("td", {}, h("div", { class: "actions" },
      s.state === "active" && h("button", { onclick: act("POST", "pause") }, "Pause"),
      s.state === "paused" && h("button", { onclick: act("POST", "resume") }, "Resume"),
      h("button", { onclick: act("DELETE", "", "Delete this schedule? Its past jobs are kept; a running one goes on.") }, "Delete"))));
}
