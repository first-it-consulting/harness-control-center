// A runner's settings: how much it may run at once, how long it keeps
// finished jobs, how long it waits for people, what models cost, and which
// tools no agent on this runner may have.
// The runner reports the bounds its host allows; it checks them again
// when saving. Saving restarts the runner, so it is refused while jobs
// run there. On a server the change is made with sudo over ssh, which may
// ask for the password.
//
// The page shows them as cards of fields - the label with its explanation
// under it, the value at the right of the row - and the save lives in the
// sticky save bar under the cards, the way the agent's form saves.

import { card, saveBar } from "./components.js";

// deniedToolRe is the shape of a package name, as the runner checks it.
const deniedToolRe = /^[a-z0-9][a-z0-9._+-]{0,63}$/;

// short drops a Go duration's zero tail: "720h0m0s" reads as "720h".
function short(d) {
  return d === "off" ? d : d.replace(/(\D)0s$/, "$1").replace(/(h)0m$/, "$1");
}

// field is one row of a card: the label with its explanation under it at
// the left, the value a column over, and the unit it is measured in beside
// the value when it has one.
function field(h, label, why, input, unit) {
  return h("div", { class: "field" },
    h("label", {}, label, why && h("small", {}, why)),
    unit ? h("div", { class: "field-val" }, input, h("span", { class: "muted" }, unit)) : input);
}

// settingsPanel shows a runner's settings as a form in the page (the
// runner's detail page); done is called after a save.
//
// ui.canUpdate() says whether the page has an "Update runner" button for
// this runner right now. The notice below points at that button, and the
// button is not always there: it needs a newer version to install, which a
// runner this Control Center knows nothing newer about does not have.
export function settingsPanel(ui, r, done) {
  const { h, api, set, canUpdate } = ui;
  const box = h("div", {}, h("p", { class: "muted" }, "Asking " + r.name + "…"));
  api("GET", "/api/runners/" + encodeURIComponent(r.name) + "/settings").then(
    (v) => {
      const sc = settingsCards(ui, r, v, done);
      // The deny card is its own node so the runner's page can wear it on
      // two tabs; a caller that shows the whole form gets it here.
      set(box, sc.form, sc.deny());
    },
    (err) => set(box, err.data && err.data.needUpdate
      ? h("div", { class: "notice-box" }, r.name + " runs an older version that cannot change its settings from here yet. " +
        (canUpdate && canUpdate() ? "Update it first (“Update runner” above)."
          : "Update it on the machine that runs it first."))
      : h("div", { class: "error-box" }, "Could not ask " + r.name + ": " + err.message)));
  return box;
}

// settingsCards builds the settings form: the cards of fields, the
// password box and the problem box, and the save bar that saves them. It
// returns the form, the bar and a discard that asks the runner again and
// puts the fields back as they are there.
export function settingsCards(ui, r, v, done) {
  const { h, api, set, say } = ui;
  const path = "/api/runners/" + encodeURIComponent(r.name) + "/settings";
  const pw = h("input", { type: "password", autocomplete: "off" });
  const pwBox = h("div", { class: "notice-box", hidden: true },
    h("p", {}, ""), h("label", {}, "Your password on " + (r.ssh || ""), pw));
  const problem = h("div", {});
  let cur = build(v);

  const form = h("form", { class: "stack", onsubmit: async (ev) => {
    ev.preventDefault();
    await save();
  } });
  // The sentence that says what saving means wears the save bar's note,
  // the place the mockup keeps for it, and not a paragraph above the cards.
  const bar = saveBar(h, {
    saveLabel: "Save and restart",
    cleanNote: "Saving restarts the runner, so it is only possible while no job runs or waits there. Its schedules, credentials and finished jobs stay.",
    onSave: () => save(),
    onDiscard: () => discard(),
  });
  // Any field touched makes the bar say so; the bar is the only save.
  form.addEventListener("input", () => bar.setDirty(true));

  const paint = () => set(form, ...cur.nodes, pwBox, problem);
  paint();

  async function save() {
    set(problem);
    const settings = cur.read();
    if (settings === null) return; // the deny box shows why
    const req = { settings };
    if (!pwBox.hidden && pw.value !== "") req.sudoPassword = pw.value;
    pw.value = "";
    try {
      await api("PUT", path, req);
    } catch (err) {
      if (err.data && err.data.needPassword) {
        pwBox.hidden = false;
        pwBox.querySelector("p").textContent = err.message + ". It is used for this change only and is not stored.";
        pw.focus();
        return;
      }
      set(problem, h("div", { class: "error-box" }, err.message));
      return;
    }
    bar.setSaved();
    say("Saved the settings of " + r.name + "; it restarted with them.");
    done();
  }

  function discard() {
    api("GET", path).then((v2) => {
      cur = build(v2);
      paint();
      bar.setDirty(false);
    }, () => {}); // the next save asks again
  }

  // build makes the cards of one reading of the settings: the fields, the
  // prices table and the deny list, with the reader that reads them back.
  function build(v) {
    const s = v.settings;
    const b = v.bounds;
    // A value above its bound may stay as it is, but not grow.
    const num = (value, min, max) => h("input", { type: "number", required: true, min: String(min), max: String(Math.max(max, value)), value: String(value) });
    const dur = (value, placeholder) => h("input", { required: true, value: short(value), placeholder, autocomplete: "off", pattern: "off|([0-9]+(\\.[0-9]+)?(h|m|s))+" });
    const f = {
      maxConcurrent: num(s.maxConcurrent, 1, b.maxConcurrent),
      maxPluginVMs: num(s.maxPluginVMs, 0, b.maxPluginVMs),
      maxDiskMiB: num(s.maxDiskMiB, 1, b.maxDiskMiB),
      retentionJobs: num(s.retentionJobs, 1, 1000000),
      retentionAge: dur(s.retentionAge, "720h"),
      approvalTimeout: dur(s.approvalTimeout, "30m"),
      minScheduleInterval: dur(s.minScheduleInterval, "15m"),
      contactTimeout: dur(s.contactTimeout, "72h"),
    };
    const prices = h("div", { class: "price-rows" });
    const priceRow = (model, p) => {
      const row = h("div", { class: "price-row" },
        // The head row is hidden on a phone, where each price is its own
        // stacked block; there each field wears its name above it, so a
        // price never reads as two bare numbers.
        h("span", { class: "price-label price-label-model" }, "Model"),
        h("input", { class: "model", required: true, value: model, placeholder: "claude-opus-5-5", autocomplete: "off", "aria-label": "Model", pattern: "[A-Za-z0-9][A-Za-z0-9._:\\/@+\\-]{0,127}" }),
        h("span", { class: "price-label price-label-in" }, "Input $/1M"),
        h("span", { class: "price-label price-label-out" }, "Output $/1M"),
        h("input", { class: "in", type: "number", required: true, min: "0", max: "10000", step: "any", value: String(p.input), "aria-label": "Input price per million tokens" }),
        h("input", { class: "out", type: "number", required: true, min: "0", max: "10000", step: "any", value: String(p.output), "aria-label": "Output price per million tokens" }),
        h("button", { type: "button", onclick: () => { row.remove(); bar.setDirty(true); } }, "Remove"));
      prices.append(row);
    };
    Object.entries(s.pricing || {}).sort(([a], [b]) => a.localeCompare(b)).forEach(([m, p]) => priceRow(m, p));

    // The admin's brake (ADR-0026): the names listed here are refused for
    // every agent on this runner. The runner reads them again for every job,
    // so the list applies without a restart - saving still restarts it, like
    // every other setting on this form.
    const deny = { names: [...(s.toolsDeny || [])] };
    const denyChips = h("ul", { class: "chips" });
    const denyInput = h("input", {
      type: "text", placeholder: "Tool to block, e.g. jq", "aria-label": "Tool to block",
      autocomplete: "off", spellcheck: "false",
    });
    const denyProblem = h("div", { class: "error-box", hidden: true });
    const renderDeny = () => {
      set(denyChips, deny.names.length === 0
        ? h("li", { class: "muted" }, "No tools are blocked.")
        : deny.names.map((n) => h("li", { class: "policy-chip" }, n,
            h("button", { type: "button", "aria-label": "Unblock " + n, onclick: () => {
              deny.names = deny.names.filter((x) => x !== n);
              renderDeny();
              bar.setDirty(true);
            } }, "×"))));
    };
    const sayDeny = (text) => {
      set(denyProblem, text);
      denyProblem.hidden = text === "";
    };
    const addDeny = () => {
      const n = denyInput.value.trim();
      denyInput.value = "";
      sayDeny("");
      if (n === "") return;
      if (!deniedToolRe.test(n)) {
        sayDeny(n + " is not a tool name: it starts with a letter or a digit and holds only letters, digits and . _ + -");
        return;
      }
      if (deny.names.includes(n)) return;
      deny.names = [...deny.names, n].sort();
      renderDeny();
      bar.setDirty(true);
    };
    denyInput.addEventListener("keydown", (e) => {
      if (e.key !== "Enter") return;
      // Enter is a browser's submit inside a form; adding the name is what
      // this box means by it.
      e.preventDefault();
      addDeny();
    });
    renderDeny();

    const read = () => {
      // A name typed but not added is added now: pressing "Save and restart"
      // with a name in the box means the person wants it refused (hcc-0mox).
      // A name that is not a tool name stops the save instead, with its
      // reason shown in the deny box, so the list is never saved without it.
      if (denyInput.value.trim() !== "") {
        addDeny();
        if (!denyProblem.hidden) return null;
      }
      const out = {};
      for (const [k, input] of Object.entries(f)) {
        out[k] = input.type === "number" ? Number(input.value) : input.value.trim();
      }
      out.pricing = {};
      for (const row of prices.children) {
        const model = row.querySelector(".model").value.trim();
        out.pricing[model] = { input: Number(row.querySelector(".in").value), output: Number(row.querySelector(".out").value) };
      }
      out.toolsDeny = [...deny.names];
      return out;
    };

    // Two nodes, so the card's head row puts the explanation at the right,
    // as the mockup writes it.
    const title = (words, why) => [h("span", {}, words), h("small", { class: "card-why" }, why)];
    return {
      read,
      // The deny card is returned on its own: the page wears it on the
      // Settings tab and on the Blocked tools tab, and one node cannot sit
      // in two panels at once.
      deny: card(h, title("Blocked tools", "no agent on this runner may install these"),
        h("p", { class: "muted" }, "Agents on this runner can never install these tools, even if their setup asks for them. A run that asks for one is stopped before its VM starts."),
        denyChips,
        h("div", { class: "add-pick deny-add" }, denyInput,
          h("button", { type: "button", onclick: addDeny }, "Block")),
        denyProblem),
      nodes: [
        card(h, title("Capacity", "how much this runner may do at once"),
          field(h, "Jobs at once", "each job is one VM; at most " + b.maxConcurrent + " here", f.maxConcurrent),
          field(h, "Plugin VMs at once", "plugins run in VMs of their own", f.maxPluginVMs),
          field(h, "Largest disk per agent", "reserved for each job", f.maxDiskMiB, "MiB")),
        card(h, title("Finished jobs", "how long its history stays"),
          field(h, "Keep at most", "jobs, with their logs and results", f.retentionJobs),
          field(h, "Keep for", "e.g. 720h (30 days), at least 1h", f.retentionAge)),
        card(h, title("Waiting for people", "what happens when nobody answers"),
          field(h, "An approval waits for", "then the request is denied (1m to 24h)", f.approvalTimeout),
          field(h, "Schedules pause after", "no contact from this Control Center (1h to 8760h)", f.contactTimeout),
          field(h, "Schedules run at most every", "1m to 24h", f.minScheduleInterval)),
        card(h, title("Model prices", "in USD per million tokens"),
          h("p", { class: "muted" }, "An agent's cost budget (maxCostUSD) is enforced only for models with a price here; for the others only its token budget applies."),
          h("div", { class: "prices" },
            h("div", { class: "price-row price-head" },
              h("span", {}, "Model"), h("span", {}, "Input"), h("span", {}, "Output"), h("span", {})),
            prices),
          h("div", { class: "actions" }, h("button", { type: "button", onclick: () => priceRow("", { input: 0, output: 0 }) }, "Add a price"))),
      ],
    };
  }

  // deny is a function because discard rebuilds the cards, deny card with
  // them: the page asks for the node it should wear right now.
  return { form, bar, discard, deny: () => cur.deny };
}