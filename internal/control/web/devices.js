import { ask } from "./ask.js";
import { card, listTable, pageHeader, tabs } from "./components.js";
import { fmtWhen } from "./format.js";
// "Reach from other devices" (ADR-0024): the remote listener switch,
// the pairing code with its QR, and the list of paired devices. Only
// the loopback page ever shows this; the phone reaches the pairing page
// at /pair instead.

const LEAD = "Reach this Control Center from your own phone or laptop, on your own network or VPN — never port-forward it to the internet. Nothing is reachable from outside this Mac until you turn this on.";
const UNKNOWN = "—";

// The Devices page's two tabs: reaching the Control Center from other
// devices, and the devices that have paired. The tab rides in the address
// as #/devices/<id>, as the Tools page's does; the second tab's id is
// "paired", so the address reads #/devices/paired.
const TABS = [
  { id: "remote", label: "Remote access" },
  { id: "paired", label: "Paired devices" },
];

export async function devicesView(ui, tab) {
  if (ui.deviceName) {
    await phoneDevices(ui);
    return;
  }
  const { h, api, set, show, fail } = ui;
  // The cards are the section's own children, so the column's gap is the
  // air between them; a wrapper slot would stack them touching.
  const head = pageHeader(h, "Devices", LEAD);
  const root = h("section", { class: "devices-root" });
  show(root);
  set(root, head, h("div", { class: "muted" }, "Loading…"));
  let st;
  try {
    st = await api("GET", "/api/remote");
  } catch (err) {
    fail(err);
    return;
  }
  // The tab rides in the address (#/devices/<id>), so a reload or the back
  // button lands on the tab the person left on. A bare #/devices - or a tab
  // the page does not know - opens Remote access.
  const active = TABS.some((t) => t.id === tab) ? tab : "remote";
  render(ui, root, head, st, active);
}

// From a phone this page is the list itself: names and times, this
// device marked, and the one act a device may take - on itself. The
// switch, the certificate and the pairing live on the computer.
async function phoneDevices(ui) {
  const { h, api, set, show, fail } = ui;
  const head = pageHeader(h, "Devices", "Pairing new devices and changing remote access is done on your computer.");
  const root = h("section", { class: "devices-root" });
  show(root);
  set(root, head, h("div", { class: "muted" }, "Loading…"));
  let devs;
  try {
    devs = (await api("GET", "/api/devices")).devices;
  } catch (err) {
    fail(err);
    return;
  }
  set(root, head, deviceTable(ui, devs, true, () => {}));
}

// removeOwnDevice unpairs the device that is reading this page: it asks
// first, revokes the token on the server, and clears the local copy.
// after() lands the page wherever the caller wants - the pairing page
// from the Devices list, the pairing card from the menu.
export async function removeOwnDevice(ui, name, after) {
  const { api, fail } = ui;
  if (!(await ask("Remove this device? It will have to pair again."))) return;
  try {
    await api("DELETE", "/api/devices/" + encodeURIComponent(name));
    try { localStorage.removeItem("hcc-device-token"); } catch { /* private mode */ }
    after();
  } catch (err) {
    fail(err);
  }
}

// deviceTable is the paired devices as one list: who, since when, last
// seen, and the act a person on this face may take. The phone's face
// offers only the one act a device may take - on itself.
function deviceTable(ui, devs, phone, reload) {
  const { h, api, fail, say } = ui;
  return listTable(h, {
    columns: [
      { key: "name", label: "Name", render: (d) => h("b", {}, phone && d.name === ui.deviceName
        ? d.name + " (this device)"
        : d.name) },
      { key: "paired", label: "Paired", cls: "num", render: (d) => fmtWhen(d.created) },
      { key: "seen", label: "Last seen", cls: "num", render: (d) => (d.lastSeen ? fmtWhen(d.lastSeen) : UNKNOWN) },
      { key: "act", label: "", cls: "cell-act", render: (d) => {
        if (phone) {
          return d.name === ui.deviceName
            ? h("button", {
              type: "button", class: "button",
              onclick: () => removeOwnDevice(ui, d.name, () => {
                say("This device is unpaired.");
                location.assign("/pair");
              }),
            }, "Remove this device")
            : null;
        }
        return h("button", {
          type: "button", class: "button",
          onclick: async () => {
            if (!(await ask("Remove " + d.name + "? It stops working at once and has to pair again."))) return;
            try {
              await api("DELETE", "/api/devices/" + encodeURIComponent(d.name));
              say(d.name + " removed.");
            } catch (err) {
              fail(err);
            }
            reload();
          },
        }, "Remove");
      } },
    ],
    rows: devs,
    empty: phone ? "This is the only device, and you are reading this on it." : "No paired devices yet.",
    chrome: false,
    bare: true,
  }).el;
}

function render(ui, root, head, st, active) {
  const { h, api, set, fail, say } = ui;
  const listen = h("input", { value: st.listen || "", placeholder: "192.168.1.10:7443", size: 24 });
  const hosts = h("input", { value: (st.hosts || []).join(", "), placeholder: "hcc.fritz.box (optional)", size: 32 });
  const cert = h("input", { value: st.certFile || "", placeholder: "/path/to/fullchain.pem (optional)", size: 32 });
  const key = h("input", { value: st.keyFile || "", placeholder: "/path/to/privkey.pem (optional)", size: 32 });
  const save = async () => {
    const split = (t) => t.split(/[\n,;\s]+/).filter(Boolean);
    try {
      const next = await api("PUT", "/api/remote", {
        listen: listen.value.trim(),
        hosts: split(hosts.value).map((x) => x.toLowerCase()),
        certFile: cert.value.trim(),
        keyFile: key.value.trim(),
      });
      say(next.running ? "The remote listener is up." : "Remote access is off.");
      render(ui, root, head, next, active);
    } catch (err) {
      fail(err);
    }
  };
  // The cards that only exist while the listener runs are collected and
  // filtered, so the stack never wears a hole.
  const cards = [
    card(h, st.running ? "Remote access (on)" : "Remote access (off)",
      h("div", { class: "form-stack" },
        h("label", {}, "Address to serve https on ", listen),
        // The listen address and this Mac's <hostname>.local answer and are
        // named on the certificate without being typed, so this field is
        // only for extra names.
        h("label", { title: "Extra names you use to reach this Mac, e.g. a FritzBox or WireGuard name. Its address and <hostname>.local are always included." },
          "Other names (optional) ", hosts),
        h("label", {}, "Your own certificate (leave empty to get one from the Control Center) ", cert),
        h("label", {}, "Its key ", key)),
      h("div", { class: "actions" },
        h("button", { class: "primary", onclick: save }, "Save"),
        st.listen ? h("button", { onclick: async () => { listen.value = ""; await save(); } }, "Turn off") : null)),
    keepUpCard(ui),
    st.running && st.ownCA ? card(h, "The certificate a phone must trust",
      h("p", {}, "Fingerprint: ", h("code", {}, st.fingerprint)),
      h("p", { class: "muted" }, "The pairing page offers the certificate for download. Check the fingerprint against this screen on the phone before trusting it."),
      h("div", { class: "actions" }, h("a", { class: "button", href: "/api/remote/ca.pem", download: "hcc-remote-ca.pem" }, "Download the certificate"))) : null,
    st.running ? pairCard(ui, st) : null,
    // Every name the listener answers to - typed, the address itself,
    // this machine's own - so a person sees what their typed names plus
    // the automatic ones add up to, and what the certificate names.
    // Comma-separated: glued together they read as one long word.
    st.running && (st.effectiveHosts || []).length > 0 ? card(h, "This address answers to",
      h("p", {}, (st.effectiveHosts || []).flatMap((x, i) => (i ? [", ", h("code", {}, x)] : [h("code", {}, x)]))),
      h("p", { class: "muted" }, "Your names, the address itself, and this Mac's own name — the same list the certificate names.")) : null,
  ].filter((x) => x);
  // The paired devices wear their own tab: how the Control Center is
  // reached and the devices that paired are two jobs, and stacking them
  // made one long page. The tab is in the address, so a reload keeps it;
  // replaceState, not a new history entry, so the back button does not walk
  // tab by tab.
  const tabbar = tabs(h, TABS, active, (id) => {
    history.replaceState(null, "", "#/devices/" + id);
    render(ui, root, head, st, id);
  });
  set(root, head, tabbar, ...(active === "paired" ? [devicesCard(ui)] : cards));
}

// The phone only finds the Control Center if it is running. On a Mac hcc
// can install a login agent for that; elsewhere the switch says how that
// system does it instead of pretending.
function keepUpCard(ui) {
  const { h, api, set, fail, say } = ui;
  const body = h("p", { class: "muted" }, "Loading…");
  const load = async () => {
    let st;
    try {
      st = await api("GET", "/api/service");
    } catch (err) {
      fail(err);
      return;
    }
    if (!st.supported) {
      set(body, h("p", { class: "muted" }, "This system keeps services differently. Run \"hcc control install\" to see how."));
      return;
    }
    const box = h("input", { type: "checkbox" });
    box.checked = st.installed;
    box.addEventListener("change", async () => {
      try {
        const next = await api("POST", "/api/service", { on: box.checked });
        say(next.installed
          ? "The Control Center now starts with this Mac."
          : "It will no longer start by itself.");
      } catch (err) {
        box.checked = !box.checked;
        fail(err);
      }
    });
    set(body,
      h("label", { class: "check" }, box, "Start the Control Center with this Mac"),
      h("p", { class: "muted" }, "Starts it at login and brings it back when it crashes, so your phone finds it after a reboot. Keep the Mac awake too."));
  };
  load();
  return card(h, "Always within reach", body);
}

// isAddr says whether a host is an address rather than a name (the
// page's own quick check: a colon means IPv6, all digits and dots
// means IPv4). Names get the "if your phone knows this machine by
// name" treatment; addresses are the QR's own.
function isAddr(host) {
  return host.includes(":") || /^[0-9.]+$/.test(host);
}

function pairCard(ui, st) {
  const { h, api, fail } = ui;
  const out = h("div", {});
  let timer = null;
  const make = async () => {
    try {
      const pc = await api("POST", "/api/remote/paircode");
      if (timer) clearInterval(timer);
      btn.textContent = "New code";
      // The code the way a person reads it off the screen: large and in
      // the mono face, above the addresses, with the countdown under.
      const code = h("p", { class: "pair-code" }, h("b", {}, pc.code));
      const canvas = drawQR(h, pc.qr);
      const msg = h("p", { class: "muted" }, "Works once, for five minutes.");
      const tick = () => {
        const left = Math.max(0, Math.round((new Date(pc.expiresAt) - Date.now()) / 1000));
        msg.textContent = left > 0
          ? Math.floor(left / 60) + ":" + String(left % 60).padStart(2, "0") + " left."
          : "Expired — ask for a new code.";
        if (left === 0) clearInterval(timer);
      };
      tick();
      timer = setInterval(tick, 1000);
      // The address itself, as selectable text: the QR is the camera's
      // way in, this is everyone else's — a phone that cannot scan, or
      // a person who types it on the phone instead of the Mac.
      const addr = h("p", { class: "pair-addr" }, h("code", {}, pc.url));
      // The same code under the other names, for the phone that knows
      // this machine by one of them (the certificate names them all).
      const port = (pc.url.match(/:(\d+)\//) || [])[1] || "";
      const names = (st.effectiveHosts || []).filter((x) => !isAddr(x)
        && !pc.url.includes("//" + x + ":"));
      const alt = names.length ? h("div", {},
        h("p", { class: "muted" }, "Or, if your phone knows this machine by name:"),
        ...names.map((n) => h("p", { class: "pair-addr" },
          h("code", {}, "https://" + n + ":" + port + "/pair?code=" + pc.code)))) : null;
      out.replaceChildren(canvas, code, addr, alt, msg);
    } catch (err) {
      fail(err);
    }
  };
  const btn = h("button", { class: "primary", onclick: make }, "Show a code");
  return card(h, "Add a device",
    h("p", { class: "muted" }, "Scan the QR, or open the pairing address shown under it, and type this code."),
    out,
    h("div", { class: "actions" }, btn));
}

// drawQR paints the module matrix the paircode response carries - one
// string per row, "1" dark - on a canvas. An <img> request carries no
// session header, so the code travels as data and the page draws it:
// black on white with the standard's four-module quiet zone.
function drawQR(h, rows) {
  const quiet = 4;
  const scale = 6;
  const size = (rows.length + 2 * quiet) * scale;
  const canvas = h("canvas", { width: String(size), height: String(size) },
    "A QR code for pairing. If it cannot be shown, open the pairing address and type this code.");
  const ctx = canvas.getContext && canvas.getContext("2d");
  if (ctx) {
    ctx.fillStyle = "#ffffff";
    ctx.fillRect(0, 0, size, size);
    ctx.fillStyle = "#000000";
    for (let r = 0; r < rows.length; r++) {
      const row = rows[r];
      for (let c = 0; c < row.length; c++) {
        if (row[c] === "1") {
          ctx.fillRect((c + quiet) * scale, (r + quiet) * scale, scale, scale);
        }
      }
    }
  }
  return canvas;
}

function devicesCard(ui) {
  const { h, api, set, fail } = ui;
  const list = h("div", {});
  const load = async () => {
    let devs;
    try {
      devs = (await api("GET", "/api/devices")).devices;
    } catch (err) {
      fail(err);
      return;
    }
    set(list, deviceTable(ui, devs, false, load));
  };
  load();
  // No card heading: the tab above already says "Paired devices", and a
  // second of them over the table only repeats it.
  return card(h, null, list);
}