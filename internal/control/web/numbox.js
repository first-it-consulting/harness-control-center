// numbox.js is the box a person types a number into. It is a text box: a
// browser's number box hides what it does not understand - it shows the "e"
// a person typed and hands the form "", which then saves as nothing or as 0.
// Here the text stays readable, what is wrong with it stands under it, and
// the form asks ok() before it saves.
import { ruleProblem, parseRule } from "./validate.js";

// numBox answers { el, err, problem, ok, value }: the input, its error line
// (place it under the input), why its text is refused ("" when it is not),
// and the number to save. A blank box is refused: these forms have no default
// to fall back on. onCheck is told after every check, so a save bar can
// follow.
export function numBox(h, rule, value, attrs = {}, onCheck) {
  const err = h("p", { class: "field-error", hidden: true });
  const problem = () => (box.el.value.trim() === "" ? "enter a number" : ruleProblem(rule, box.el.value) || "");
  const ok = () => {
    const why = problem();
    err.textContent = why;
    err.hidden = !why;
    box.el.classList.toggle("invalid", Boolean(why));
    box.el.setAttribute("aria-invalid", why ? "true" : "false");
    if (onCheck) onCheck(!why);
    return !why;
  };
  const box = { err, problem, ok, value: () => parseRule(rule, box.el.value) };
  box.el = h("input", { type: "text", inputmode: rule.float ? "decimal" : "numeric", autocomplete: "off", ...attrs,
    value: value === undefined || value === null ? "" : String(value), oninput: ok });
  return box;
}

// liveText watches a text field a form already has: while the text is wrong,
// what is wrong stands under it. rule answers "" or a sentence; when says
// whether the field counts right now (one that is hidden does not). It answers
// ok(), for the form to ask before it saves.
export function liveText(h, el, rule, { when, onCheck } = {}) {
  const err = h("p", { class: "field-error", hidden: true });
  const problem = () => (when && !when() ? "" : rule(el.value) || "");
  const ok = () => {
    const why = problem();
    err.textContent = why;
    err.hidden = !why;
    if (why && !err.parentElement) ((el.closest && el.closest("label, .field")) || el.parentElement).append(err);
    el.classList.toggle("invalid", Boolean(why));
    el.setAttribute("aria-invalid", why ? "true" : "false");
    if (onCheck) onCheck(!why);
    return !why;
  };
  el.addEventListener("input", ok);
  return { problem, ok, err };
}

// allOk asks every field, so each one that is wrong says so.
export const allOk = (fields) => !fields.map((f) => f.ok()).includes(false);
