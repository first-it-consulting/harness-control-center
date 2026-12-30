// The theme lives on <html data-theme="..."> so the CSS variables switch as
// one set: Graphite (dark) and Light. The owner's choice is the theme
// preference (prefs.js): "system" follows the computer, "light" and "dark"
// are the two faces. The top bar's moon button and the menu's Dark mode row
// are the shortcut: they paint the choice at once and save it; the
// subscriber here paints every change, from the page or from another face.
//
// This is a module, and index.html loads it before app.js, so the attribute
// is set as early as a strict-CSP page allows (no inline script is used).
// A Light user on a slow load may see a brief Graphite frame; that is
// accepted rather than weakening the CSP.

import { getPrefs, subscribePrefs } from "./prefs.js";

const THEMES = ["graphite", "light"];

// systemDark answers whether the computer asks for the dark face. A face
// without matchMedia gets the light one: "system" has to land somewhere.
function systemDark() {
  try {
    return typeof matchMedia === "function" && matchMedia("(prefers-color-scheme: dark)").matches === true;
  } catch {
    return false;
  }
}

// resolve maps the owner's choice to the attribute value.
function resolve(name) {
  if (name === "light") return "light";
  if (name === "dark") return "graphite";
  return systemDark() ? "graphite" : "light";
}

function apply(name) {
  document.documentElement.dataset.theme = THEMES.includes(name) ? name : "graphite";
}

function paint() {
  apply(resolve(getPrefs().theme));
}

// initTheme paints the owner's theme and hands back the handle the top
// bar's moon button uses. The preference subscriber is wired once, at
// module load; the system's own change listener is wired here. Calling
// initTheme again is safe.
export function initTheme() {
  paint();
  try {
    if (typeof matchMedia === "function") {
      const mq = matchMedia("(prefers-color-scheme: dark)");
      const onChange = () => {
        const t = getPrefs().theme;
        if (t !== "light" && t !== "dark") paint();
      };
      if (mq.addEventListener) mq.addEventListener("change", onChange);
      else if (mq.addListener) mq.addListener(onChange);
    }
  } catch {
    // A face without matchMedia: "system" stays as it first painted.
  }
  return {
    // get answers the theme painted now.
    get() { return document.documentElement.dataset.theme; },
    // setPref paints a choice at once, before the save that carries it has
    // landed: the moon button must not wait for a round trip to change the
    // page in front of the person pressing it.
    setPref(name) { apply(resolve(name)); },
  };
}

// Paint the attribute the moment this module loads, so the page paints in
// the right theme even before app.js wires the button; app.js's readCache
// and the server's answer repaint it through the subscriber.
paint();
subscribePrefs(paint);