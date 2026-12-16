// The notice is a toast, fixed to the viewport by style.css (#notice), so a
// save made at the bottom of a long page still says so - the banner used to
// sit at the top of the page and scrolled out of sight (hcc-nb9k). A success
// leaves on its own after a few seconds; an error stays until it is dismissed.
//
// The element already carries role="status" and aria-live="polite" (shell.js),
// so the message is announced without stealing focus. The message is appended
// as a text node (never markup): some messages carry a name or an error that
// came from a runner, and those must not become HTML.
//
// createNotifier binds say() to one element; app.js wires it to #notice and
// passes the page's h() so the dismiss button is built the same way as
// everything else.
export function createNotifier(el, h, hideAfterMs) {
  let timer = null;
  const clear = () => {
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
  };
  return function say(message, isError) {
    clear();
    el.replaceChildren();
    el.className = isError ? "error" : "";
    if (!message) {
      el.hidden = true;
      return;
    }
    el.append(h("span", {}, message));
    if (isError) {
      // An error stays on screen until the person dismisses it.
      el.append(h("button", {
        class: "toast-dismiss", type: "button", "aria-label": "Dismiss the notice",
        onclick: () => {
          clear();
          el.hidden = true;
        },
      }, "×"));
    } else {
      timer = setTimeout(() => {
        el.hidden = true;
      }, hideAfterMs);
    }
    el.hidden = false;
  };
}