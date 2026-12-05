// The run confirmation (hcc-lbk1): the one gate between pressing Start
// (or Run now) and starting an agent, shared by the harness form and the
// agent page so both wear the same look. The heading says what will start
// and where, the first engine line says what it is, the rest sits in
// small labelled sections, and the news - clear text, your own network,
// the risk rating and its reasons - sits in one callout at the top instead
// of hiding in the text. Built from text only, like every node of this app.

// RUN_SECTIONS are the labelled groups: a line joins the first group whose
// prefix it carries, and anything else - including lines this list does
// not know - lands in "Other", never in silence.
const RUN_SECTIONS = [
  ["Limits", ["Stops after", "When it finishes, it can hand back"]],
  ["Model", ["Uses the model"]],
  ["Network", ["Has no network access at all.", "Can connect only to:"]],
  ["Credentials", ["Has no credentials.", "Can act as you using:", "The agent can READ the secret"]],
];

// RUN_WARNING_MARKS are the lines that are news, not details: a model
// reached in clear text and a reach into the reader's own network.
const RUN_WARNING_MARKS = ["UNENCRYPTED", "private network"];

// classifyRun splits the engine's lines: the first line is the subtitle,
// warnings leave for the callout, and the rest group into sections.
export function classifyRun(lines) {
  const out = { subtitle: "", warnings: [], sections: {}, other: [] };
  for (const name of RUN_SECTIONS) out.sections[name[0]] = [];
  lines.forEach((line, i) => {
    if (i === 0) {
      out.subtitle = line;
      return;
    }
    if (line.includes("UNENCRYPTED") && line.startsWith("Uses the model")) {
      // The model line stays under Model - it is a detail of what it talks
      // to - and the callout carries the short sentence about it.
      const group = RUN_SECTIONS.find(([, prefixes]) => prefixes.some((p) => line.startsWith(p)));
      if (group) out.sections[group[0]].push(line);
      const scheme = /at (https?):\/\//.exec(line);
      out.warnings.push("Talks to its model unencrypted (" + (scheme ? scheme[1] : "http") + ").");
      return;
    }
    if (RUN_WARNING_MARKS.some((mark) => line.includes(mark))) {
      out.warnings.push(line);
      return;
    }
    const group = RUN_SECTIONS.find(([, prefixes]) => prefixes.some((p) => line.startsWith(p)));
    if (group) out.sections[group[0]].push(line);
    else out.other.push(line);
  });
  return out;
}

// runConfirmBody builds the dialog's content. deps: { h, badge }; o:
// { name, runner, check, onYes, onNo, yesLabel, note, noRunner, extra }.
// check is the engine's answer: name, risk, valid, explain, reasons,
// offConnection, offWhy. noRunner ({ text, linkText, href }) replaces the
// runner story with the sentence and the way to fix it; note is the plain
// sentence about which version starts; extra is whatever the caller needs
// inside the dialog (a schedule warning, a password box).
export function runConfirmBody(deps, o) {
  const { h, badge } = deps;
  const c = o.check || {};
  const parts = classifyRun(c.explain || []);
  // The badge already says the rating; the callout leads with a plain
  // line and then the reasons, instead of repeating the rating as a bullet.
  const reasons = c.reasons || [];
  const lead = reasons.length > 0 || c.risk === "high"
    ? (c.risk === "high" ? "Why this is high risk:" : "Why it is rated " + (c.risk || "unknown") + ":")
    : "";
  const warnings = reasons.map((r) => "Because it " + r);
  warnings.push(...parts.warnings);
  const section = (name, lines) => lines.length === 0 ? null : h("section", { class: "run-section" },
    h("h2", {}, name),
    h("ul", { class: "run-list" }, lines.map((l) => h("li", {}, l))));
  const blocked = !c.valid || Boolean(c.offConnection) || Boolean(o.noRunner);
  return h("div", { class: "run-confirm" },
    h("div", { class: "run-head" },
      h("h1", {}, "Start " + o.name + " on " + o.runner + "?"),
      badge(c.risk || "unknown", c.risk || "unknown")),
    parts.subtitle && h("p", { class: "muted run-subtitle" }, parts.subtitle),
    o.note && h("p", { class: "muted run-note" }, o.note),
    o.noRunner && h("div", { class: "error-box run-norunner" },
      o.noRunner.text, " ",
      h("a", { href: o.noRunner.href, onclick: o.onNo }, o.noRunner.linkText)),
    (lead || warnings.length > 0) && h("div", { class: "warn-box run-warnings" },
      lead && h("p", { class: "run-lead" }, lead),
      warnings.length > 0 && h("ul", { class: "run-list" }, warnings.map((w) => h("li", {}, w)))),
    !c.valid && h("div", { class: "error-box" },
      h("p", {}, "Not valid yet, so it cannot be started.")),
    section("Limits", parts.sections["Limits"]),
    section("Model", parts.sections["Model"]),
    section("Network", parts.sections["Network"]),
    section("Credentials", parts.sections["Credentials"]),
    section("Other", parts.other),
    c.offConnection && h("div", { class: "warn-box" }, c.offWhy),
    o.extra,
    h("div", { class: "actions run-actions" },
      h("button", {
        class: "primary", type: "button", disabled: blocked,
        onclick: o.onYes,
      }, o.yesLabel || "Start"),
      h("button", { type: "button", onclick: o.onNo }, "Cancel")));
}
