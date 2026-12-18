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
