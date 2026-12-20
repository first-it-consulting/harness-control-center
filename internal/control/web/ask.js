// ask is the app's own yes/no question, in place of window.confirm.
//
// A native confirm() asked after the page has waited on the network (as
// every action here does: it reads the harness again before asking) is
// dropped by iOS Safari without a word, so the button seems to do nothing.
// A native dialog also cuts a long question short on a phone. This one is
// a <dialog> of the page: shown on every browser, as long as it needs, and
// built from text only (the question may carry names an agent chose).

let open = null;

// approvalQuestion is the yes/no question an approval card asks before
// it answers: letting the agent through is the bigger act, and a denial
// is a decision too, so both get their word.
export function approvalQuestion(a, approve) {
  return approve
    ? "Let the agent do this?\n\n" + a.method + " " + a.host + a.path
    : "Deny this request?\n\nThe agent gets a refusal and moves on.";
}

// cancelQuestion asks before a run is cancelled: the agent stops at
// once, so the tap deserves a word first.
export const cancelQuestion = "Cancel this run? The agent stops at once; the job keeps what it has.";

// endNowLabel is the button that stops a turn in flight where it is. It is
// a constant because askChoice resolves to the label of the button pressed,
// and the callers act on that word: ending now cancels the job, the only
// way that reaches a turn already running.
export const endNowLabel = "End now (stops it at once, keeps what it has)";

// endTurnChoice is the question a run in flight asks before it is ended:
// the end flag reaches the guest between turns, so ending a working
// session quietly does nothing until the turn ends - the lead's case ran
// four minutes of thinking on an End that never arrived. Ending now stops
// the turn where it is and keeps what it has; ending after this turn
// closes the session when the turn ends. The calm way wears the accent.
export function endTurnChoice() {
  return askChoice(
    "The agent is in the middle of a turn.",
    [{ label: "End after this turn", primary: true },
      { label: endNowLabel },
      { label: "Cancel" }],
    "Ending after this turn closes the session when the turn ends; ending now stops the turn where it is and keeps what it has.");
}

// ask shows the question and resolves to true for yes, false otherwise
// (No, Escape, or another question taking its place).
export function ask(question, yes = "Yes", no = "Cancel") {
  if (open) open(false);
  return new Promise((resolve) => {
    let dlg = document.getElementById("ask");
    if (!dlg) {
      dlg = document.createElement("dialog");
      dlg.id = "ask";
      document.body.append(dlg);
    }
    const text = document.createElement("p");
    text.className = "ask-text";
    text.textContent = question;
    const yesBtn = document.createElement("button");
    yesBtn.type = "button";
    yesBtn.className = "primary";
    yesBtn.textContent = yes;
    const noBtn = document.createElement("button");
    noBtn.type = "button";
    noBtn.textContent = no;
    const row = document.createElement("div");
    row.className = "actions";
    row.append(yesBtn, noBtn);
    dlg.replaceChildren(text, row);
    let done = false;
    const finish = (answer) => {
      if (done) return;
      done = true;
      open = null;
      if (dlg.open) dlg.close();
      resolve(answer);
    };
    open = finish;
    yesBtn.addEventListener("click", () => finish(true));
    noBtn.addEventListener("click", () => finish(false));
    dlg.addEventListener("cancel", () => finish(false), { once: true });
    dlg.showModal();
    noBtn.focus();
  });
}

// askChoice is ask for a question with more than one way through it: the
// buttons are [{ label, primary }], and the note is a muted sentence under
// the question saying what a choice costs. It resolves to the label of the
// button pressed, or null for Escape or another question taking its place.
// The first button wears the accent and takes the focus, so the way through
// a keyboard takes is the way through a mouse; a button marked danger wears
// the red and is never the one the focus lands on.
export function askChoice(question, buttons, note) {
  if (open) open(null);
  return new Promise((resolve) => {
    let dlg = document.getElementById("ask");
    if (!dlg) {
      dlg = document.createElement("dialog");
      dlg.id = "ask";
      document.body.append(dlg);
    }
    // The question and its note wear one box, so the dialog keeps the two
    // children ask() wears - the words and the buttons - and every caller
    // that walks the dialog by index keeps working.
    const box = document.createElement("div");
    const text = document.createElement("p");
    text.className = "ask-text";
    text.textContent = question;
    box.append(text);
    if (note) {
      const n = document.createElement("p");
      n.className = "ask-note";
      n.textContent = note;
      box.append(n);
    }
    const kids = [box];
    const row = document.createElement("div");
    row.className = "actions";
    let done = false;
    let first = null;
    const finish = (answer) => {
      if (done) return;
      done = true;
      open = null;
      if (dlg.open) dlg.close();
      resolve(answer);
    };
    open = finish;
    (buttons || []).forEach((b) => {
      const label = b && b.label ? b.label : "OK";
      const btn = document.createElement("button");
      btn.type = "button";
      // A destructive button wears the red and never takes the focus: the
      // way through a keyboard is the way through a mouse, and the way
      // through a mouse is the calm one.
      if (b && b.danger) btn.className = "danger";
      else if (b && b.primary) btn.className = "primary";
      btn.textContent = label;
      btn.addEventListener("click", () => finish(label));
      row.append(btn);
      if (!first && !(b && b.danger)) first = btn;
    });
    dlg.replaceChildren(...kids, row);
    dlg.addEventListener("cancel", () => finish(null), { once: true });
    dlg.showModal();
    if (first) first.focus();
  });
}

// resumeAllBody is Resume all's one question: which runners come back, the
// schedules Stop all paused behind a single checkbox that is on by default,
// and the runners not answering named as "they accept jobs again when they
// answer" (the Control Center retries them on their next contact). Built
// from text only - names are chosen by agents and people.
// deps: { h }; o: { killed: [names], down: [names],
// marked: [{ harness, runner }], onYes, onNo }. onYes receives the
// checkbox's state (true: resume the schedules too); onNo is Cancel.
// The caller mounts the body in its dialog and closes it from the
// callbacks.
export function resumeAllBody(deps, o) {
  const { h } = deps;
  const killed = o.killed || [];
  const down = o.down || [];
  const marked = o.marked || [];
  const list = (names, n) =>
    names.slice(0, n).join(", ") + (names.length > n ? " +" + (names.length - n) + " more" : "");
  const schedNames = marked.map((s) => s.harness + " (" + s.runner + ")");
  const box = h("input", { type: "checkbox", checked: true, id: "resume-schedules" });
  // The heading is the question; the body carries what the answer brings
  // back. The rare race: the fleet moved between the press and this read,
  // and no runner is killed any more - only the down ones remain, and the
  // note below says they come back when they answer, so no empty list
  // wears a sentence about runners that are not there.
  return h("div", { class: "form-stack" },
    h("h1", {}, "Resume all?"),
    killed.length > 0 && h("p", {},
      (killed.length === 1 ? "1 runner accepts" : killed.length + " runners accept") +
        " jobs again: " + list(killed, 8) + "."),
    down.length > 0 && h("p", { class: "muted" },
      list(down, 8) + " do" + (down.length === 1 ? "es" : "") + " not answer: " +
        (down.length === 1 ? "it accepts" : "they accept") + " jobs again when " +
        (down.length === 1 ? "it answers." : "they answer.")),
    marked.length > 0 && h("label", { class: "check-row", for: "resume-schedules" },
      box,
      h("span", {}, "Also resume the " + marked.length + (marked.length === 1 ? " schedule" : " schedules") +
        " that Stop all paused",
        h("span", { class: "muted check-list", title: schedNames.join(", ") },
          ": " + list(schedNames, 6)))),
    h("div", { class: "actions" },
      h("button", { class: "primary", type: "button", onclick: () => o.onYes(box.checked) }, "Resume all"),
      h("button", { type: "button", onclick: () => o.onNo() }, "Cancel")));
}
