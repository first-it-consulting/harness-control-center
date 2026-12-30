import { ask } from "./ask.js";
import { chipCap, listTable, rowMenu, statRow } from "./components.js";
import { allOk, liveText } from "./numbox.js";
import { nameProblem, policyHostsProblem } from "./textrules.js";
// Network policies: named sets of hosts an agent may reach, defined once
// and attached to harnesses. Attaching copies a policy's hosts into the
// harness, so every runner enforces exactly what the harness says.
//
// The page wears the system's list: the head with its add button, a strip
// of numbers (how many policies, how many host names they cover, how many
// are in the person's own network), and one table of the policies - their
// hosts in full, never cut, because a host you cannot read is a host you
// cannot vouch for. The card's two buttons live in the row's ⋯ menu.

// Templates for what agents commonly need.
const TEMPLATES = [
  { name: "github", description: "GitHub: the site, its API and downloads", hosts: ["github.com", "api.github.com", "codeload.github.com", "objects.githubusercontent.com", "raw.githubusercontent.com"] },
  { name: "gitlab", description: "GitLab.com", hosts: ["gitlab.com"] },
  { name: "python-packages", description: "Python packages from PyPI (pip)", hosts: ["pypi.org", "files.pythonhosted.org"] },
  { name: "npm-packages", description: "JavaScript packages from npm", hosts: ["registry.npmjs.org"] },
  { name: "go-modules", description: "Go modules", hosts: ["proxy.golang.org", "sum.golang.org"] },
  { name: "rust-crates", description: "Rust crates from crates.io", hosts: ["crates.io", "index.crates.io", "static.crates.io"] },
];

// The dash: a cell whose value does not exist says so, and never sits
// blank where a value would be.
const UNKNOWN = "—";

const hostText = (r) => r.host + (r.ports && r.ports.length > 0 && !(r.ports.length === 1 && r.ports[0] === 443) ? ":" + r.ports.join(",") : "");

export async function networkView(ui) {
  const { h, api, set, show, fail } = ui;
  const page = { ui, policies: [] };
  const stats = h("div", {});
  const table = listTable(h, {
    searchPlaceholder: "Search policies…",
    columns: [
      // The policy's name is the card's title: bold, on the label's line.
      // The description and the host list are sentences and lists, not
      // values: stacked on a phone they wear the label above and the full
      // width under it, not a column beside a label. The description rides
      // in the name column on a desktop, where the About column is hidden.
      { key: "name", label: "Policy", render: (p) => h("div", {},
        h("span", { class: "policy-name" },
          h("b", {}, p.name),
          p.private ? h("span", { class: "risk-tag" }, "own network") : null),
        p.description ? h("div", { class: "muted small about-only" }, p.description) : null) },
      { key: "about", label: "About", cls: "detail col-about", render: (p) => p.description || h("span", { class: "muted" }, UNKNOWN) },
      // A policy may name many hosts; the cell wears three of them and a
      // "+N more" that opens the whole list, because a column that grows
      // with the policy grows past its width.
      { key: "hosts", label: "Hosts", cls: "detail", render: (p) => chipCap(h, ui, p.hosts,
        (r) => h("span", { class: "agent-tag" }, hostText(r)),
        { title: "Hosts " + p.name + " may reach", name: hostText }) },
      { key: "used", label: "Used by", cls: "nowrap", render: (p) => (p.usedBy.length === 0
        ? h("span", { class: "muted" }, "not attached")
        : p.usedBy.length + (p.usedBy.length === 1 ? " agent" : " agents")) },
      { key: "act", label: "", cls: "cell-act", render: (p) => menu(p) },
    ],
    rows: [],
    filters: [
      { id: "used", label: "Used:", value: "all",
        options: [{ id: "all", label: "all" }, { id: "used", label: "used" }, { id: "unused", label: "unused" }],
        match: (p, v) => v === "all" || (v === "used" ? p.usedBy.length > 0 : p.usedBy.length === 0) },
    ],
    empty: "No policy matches.",
    none: "No policies yet.",
  });

  // The menu at the end of a row: the card's two buttons, as the Agents
  // list wears them. The index is read at the click, so a row that was
  // removed meanwhile opens nothing.
  function menu(p) {
    const open = (fn) => () => {
      const i = page.policies.indexOf(p);
      if (i >= 0) fn(page, i);
    };
    return rowMenu(h, p.name, [
      { label: "Change", icon: "pencil", fn: open(editPolicy) },
      { label: "Remove", icon: "trash", danger: true, fn: open(removePolicy) },
    ]);
  }

  // The strip of numbers: how many policies there are and how many agents
  // carry one, how many host names they cover in all (names only - the
  // egress rules accept host names, never addresses), and how many of the
  // policies are in the person's own network.
  function paintStats() {
    const attached = page.policies.filter((p) => p.usedBy.length > 0).length;
    const hosts = new Set();
    for (const p of page.policies) for (const r of p.hosts) hosts.add(r.host);
    const own = page.policies.filter((p) => p.private).length;
    set(stats, statRow(h, [
      { label: "Policies", value: String(page.policies.length),
        sub: page.policies.length === 0 ? "none yet" : attached + " attached to agents" },
      { label: "Hosts", value: String(hosts.size), sub: "names only, never addresses" },
      { label: "Own network", value: String(own),
        sub: own === 0 ? "none" : own === 1 ? "policy reaches your own network"
          : own + " policies reach your own network" },
    ]));
  }

  function paint() {
    paintStats();
    table.setRows(page.policies);
  }
  // save() repaints through the page, so the repaint is part of it.
  page.render = paint;

  show(h("section", { class: "network-root" },
    h("div", { class: "head head-side" },
      h("div", {}, h("h1", {}, "Network"),
        h("p", { class: "muted" }, "An agent can reach nothing unless its settings allow it. A policy is a named set of hosts (\"GitHub\", \"Python packages\"); attach it to an agent instead of listing its hosts there each time.")),
      h("button", { class: "primary", onclick: () => editPolicy(page, -1) }, "+ Add policy")),
    stats, table.el));
  try {
    page.policies = (await api("GET", "/api/policies")).policies;
  } catch (err) {
    fail(err);
    return;
  }
  paint();
}

const plain = (p) => {
  const out = { name: p.name, hosts: p.hosts.map((r) => (r.ports && r.ports.length > 0 ? { host: r.host, ports: r.ports } : { host: r.host })) };
  if (p.description) out.description = p.description;
  if (p.private) out.private = true;
  return out;
};

async function save(page, next, problem) {
  const { h, api, set, say } = page.ui;
  try {
    page.policies = (await api("PUT", "/api/policies", { policies: next })).policies;
    say("Saved the policies.");
    page.render();
    return true;
  } catch (err) {
    const errs = (err.data && err.data.errors) || [err.message];
    set(problem, h("div", { class: "error-box" }, h("ul", { class: "explain errors" }, errs.map((e) => h("li", {}, e)))));
    return false;
  }
}

// parseHosts reads "host" or "host:port,port" per line.
function parseHosts(text) {
  return text.split(/[\n,;\s]+/).filter(Boolean).reduce((out, item) => {
    const [host, ports] = item.split(":");
    const p = (ports || "").split("/").filter(Boolean).map(Number);
    out.push(p.length > 0 ? { host: host.trim().toLowerCase(), ports: p } : { host: host.trim().toLowerCase() });
    return out;
  }, []);
}

function editPolicy(page, index) {
  const { h, set, say } = page.ui;
  const dialog = document.getElementById("dialog");
  const existing = index >= 0 ? page.policies[index] : null;
  const help = (t) => h("span", { class: "muted note" }, t);
  const template = h("select", {}, [h("option", { value: "" }, "Start empty"), ...TEMPLATES.map((t, i) => h("option", { value: String(i) }, t.description))]);
  const name = h("input", { required: true, pattern: "[a-z0-9]([a-z0-9\\-]{0,61}[a-z0-9])?", autocomplete: "off", placeholder: "github" });
  const description = h("input", { maxlength: "200", autocomplete: "off", placeholder: "What it is for (optional)" });
  const hosts = h("textarea", { rows: "6", required: true, spellcheck: "false", placeholder: "github.com\napi.github.com\nnas.lan:8443" });
  const priv = h("input", { type: "checkbox" });
  const problem = h("div", {});
  const checks = [liveText(h, name, nameProblem), liveText(h, hosts, policyHostsProblem)];
  template.addEventListener("change", () => {
    const t = TEMPLATES[Number(template.value)];
    if (!t) return;
    name.value = t.name;
    description.value = t.description;
    hosts.value = t.hosts.join("\n");
    priv.checked = false;
  });
  if (existing) {
    name.value = existing.name;
    description.value = existing.description || "";
    hosts.value = existing.hosts.map((r) => r.host + (r.ports && r.ports.length > 0 ? ":" + r.ports.join("/") : "")).join("\n");
    priv.checked = !!existing.private;
  }
  const form = h("form", { method: "dialog", onsubmit: async (ev) => {
    ev.preventDefault();
    set(problem);
    if (!allOk(checks)) return; // each field says why
    const p = { name: name.value.trim(), description: description.value.trim(), hosts: parseHosts(hosts.value), private: priv.checked };
    const next = page.policies.map(plain);
    if (existing) next[index] = plain(p);
    else next.push(plain(p));
    if (await save(page, next, problem)) {
      dialog.close();
      say("Saved the policy " + p.name + "." + (existing && existing.usedBy.length > 0 ? " Agents that have it keep their hosts until you change them there." : ""));
    }
  } },
  h("h1", {}, existing ? "Change " + existing.name : "Add a network policy"),
  h("div", { class: "form-stack" },
    !existing && h("label", {}, "Template", template, help("Common sets of hosts, to start from.")),
    h("label", {}, "Name", name),
    h("label", {}, "Description", description),
    h("label", {}, "Hosts", hosts, help("One per line. Port 443 (https) unless you add others: nas.lan:8443, or several as git.lan:22/443. *.example.com allows all of example.com's subdomains.")),
    h("label", { class: "check" }, priv, "These hosts are in my own network (at home or at work)"),
    help("Needed for names like nas.lan, and for any host whose address is in your own network.")),
  problem,
  h("div", { class: "actions" }, h("button", { class: "primary" }, "Save"), h("button", { type: "button", onclick: () => dialog.close() }, "Cancel")));
  set(dialog, form);
  dialog.showModal();
}

async function removePolicy(page, index) {
  const { h, say, fail } = page.ui;
  const p = page.policies[index];
  if (!(await ask("Remove the policy " + p.name + "?" + (p.usedBy.length > 0 ? " The agents that have it (" + p.usedBy.join(", ") + ") keep its hosts." : "")))) return;
  const problem = h("div", {});
  save(page, page.policies.filter((_, i) => i !== index).map(plain), problem)
    .then((ok) => (ok ? say("Removed " + p.name + ".") : fail(new Error(problem.textContent))));
}
