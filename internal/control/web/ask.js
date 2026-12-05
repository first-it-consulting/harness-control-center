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
