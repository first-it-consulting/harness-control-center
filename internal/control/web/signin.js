// The sign-in page (docs/superpowers/specs/2026-12-03-password-login-design.md):
// one password field, a box to stay signed in, the two states before
// a password exists at all - "open the link first" and "choose one" -
// and, on the phone face (the remote listener, which refuses the
// password door outright), the pairing card instead of any of them.
//
// The answer never says more than this page needs; a wrong password and
// a blocked machine both just say what to do next.
//
// The session book is the caller's business (app.js): this page only
// says which one the answer belongs in - localStorage when the person
// asked to stay, sessionStorage otherwise.

const MIN_LEN = 12; // the server checks it again; this is the early word

// signinPage builds the sign-in card, bare: the caller shows it with no
// shell around it - signed out, nothing else works. deps: { h, api,
// state, onReady }. state is what GET /api/signin/state answered.
export function signinPage(deps) {
  const { h, api, state, onReady } = deps;

  if (state.remote) {
    // The phone face: this address answers only to paired devices, so
    // a password form here could never be answered. Pairing is the door.
    return h("div", { class: "card signin-card" },
      h("h1", {}, "Pair this device"),
      h("p", {}, "This address is the phone face of the Control Center: it answers only to paired devices, and there is no password to sign in with here."),
      h("p", {}, "On your computer, open the Control Center, choose Add a device, and type the code the pairing page asks for."),
      h("a", { class: "button primary", href: "/pair" }, "Open the pairing page"));
  }

  if (!state.passwordSet) {
    // Nobody has claimed this Control Center yet. A local program must
    // not be able to set the first password, so the door is the link.
    return h("div", { class: "card signin-card" },
      h("h1", {}, "Harness Control Center"),
      h("p", {}, "Open the Control Center with "),
      h("p", { class: "mono" }, "hcc control open"),
      h("p", {}, "to set a password and sign in."));
  }

  const pw = h("input", { type: "password", autocomplete: "current-password", required: true });
  const ok = h("input", { type: "checkbox" });
  const btn = h("button", { class: "primary", type: "submit" }, "Sign in");
  const err = h("p", { class: "error-box", hidden: true });

  const form = h("form", { onsubmit: async (ev) => {
    ev.preventDefault();
    btn.disabled = true;
    err.hidden = true;
    try {
      const out = await api("POST", "/api/signin", { password: pw.value, stay: ok.checked });
      pw.value = "";
      onReady(out.session, ok.checked);
    } catch (e) {
      err.textContent = e.status === 429
        ? "Too many wrong passwords. Sign-in is paused for a while; try again in a few minutes."
        : "That password is not right.";
      err.hidden = false;
      btn.disabled = false;
      pw.focus();
    }
  } },
    h("label", {}, "Password", pw),
    // The hint goes under the box, not beside it: beside a checkbox
    // the words wrap to four lines in a card this narrow.
    h("label", { class: "check" }, ok, "Stay signed in for 30 days"),
    h("span", { class: "muted note stay-hint" },
      "Unticked: until this tab closes, or 12 hours."),
    err,
    h("div", { class: "actions" }, btn));

  return h("div", { class: "card signin-card" },
    h("h1", {}, "Harness Control Center"),
    form);
}

// choosePassword asks for a new password twice. What it is called and
// what it asks besides the two new ones depends on the situation, and
// the caller says which: "choose" when none exists (a link session
// before any password), "change" when one does (a link session may then
// skip the current one - that is the forgot-it case; a normal session
// must give it).
// deps: { h, api, mode: "choose" | "link-change" | "change", onDone }.
export function choosePassword(deps) {
  const { h, api, mode, onDone } = deps;
  const needCurrent = mode === "change";
  const verb = mode === "choose" ? "Choose a password" : "Change password";
  const cur = h("input", { type: "password", autocomplete: "current-password" });
  const pw = h("input", { type: "password", autocomplete: "new-password", required: true });
  const pw2 = h("input", { type: "password", autocomplete: "new-password", required: true });
  const btn = h("button", { class: "primary", type: "submit" }, verb);
  const err = h("p", { class: "error-box", hidden: true });

  function showErr(text) {
    err.textContent = text;
    err.hidden = false;
  }

  const form = h("form", { onsubmit: async (ev) => {
    ev.preventDefault();
    err.hidden = true;
    if (pw.value.length < MIN_LEN) {
      showErr("The new password needs at least " + MIN_LEN + " characters.");
      return;
    }
    if (pw.value !== pw2.value) {
      showErr("The two are not the same.");
      return;
    }
    btn.disabled = true;
    try {
      await api("POST", "/api/password", { current: needCurrent ? cur.value : "", new: pw.value });
      cur.value = "";
      pw.value = "";
      pw2.value = "";
      // The word goes inside the form, and the form then hands over to
      // whoever is waiting (start, or the page staying as it is).
      showErr(mode === "choose"
        ? "The password is set. From now on, this is how you sign in."
        : "The password is changed.");
      err.className = "notice-box";
      onDone();
    } catch (e) {
      showErr(e.status === 429
        ? "Too many wrong passwords. Changing the password is paused for a while; try again in a few minutes."
        : e.message || "The change did not go through.");
    } finally {
      btn.disabled = false;
    }
  } },
    needCurrent ? h("label", {}, "Your current password", cur) : null,
    mode === "link-change" ? h("p", { class: "muted note" },
      "You came through the link, so the current password is not asked.") : null,
    h("label", {}, "New password", pw, h("span", { class: "muted note" },
      "At least " + MIN_LEN + " characters; no other rule. Pick something you can remember.")),
    h("label", {}, "The same again", pw2),
    err,
    h("div", { class: "actions" }, btn));
  return form;
}

// signinState asks the server the one question the page cannot know.
export async function signinState(api) {
  try {
    const d = await api("GET", "/api/signin/state");
    return { passwordSet: !!(d && d.passwordSet) };
  } catch (err) {
    // The phone face (the remote listener) refuses the state read and
    // marks the refusal: there is no password door here at all, the
    // device pairs instead.
    if (err && err.data && err.data.remote === true) return { remote: true };
    // Unreachable state endpoint (an old server): treat as set, the
    // password form is the honest guess.
    return { passwordSet: true };
  }
}
