// The theme lives on <html data-theme="..."> so the CSS variables switch as
// one set: Graphite (dark) is the default, Light the alternative. The choice
// is remembered per browser.
//
// This is a module, and index.html loads it before app.js, so the attribute
// is set as early as a strict-CSP page allows (no inline script is used).
// A Light user on a slow load may see a brief Graphite frame; that is
// accepted rather than weakening the CSP.

const KEY = "hcc-theme";
const THEMES = ["graphite", "light"];

function apply(name) {
  document.documentElement.dataset.theme = THEMES.includes(name) ? name : "graphite";
}

function stored() {
  try { return localStorage.getItem(KEY) || ""; } catch { return ""; }
}

// initTheme applies the remembered theme (or Graphite) and hands back the
// handle the top bar's moon button uses. Calling it again is safe: it
// re-applies the same value and returns a fresh handle.
export function initTheme() {
  apply(stored());
  return {
    get() { return document.documentElement.dataset.theme; },
    set(name) {
      if (!THEMES.includes(name)) return;
      apply(name);
      try { localStorage.setItem(KEY, name); } catch { /* private mode */ }
    },
    toggle() { this.set(this.get() === "graphite" ? "light" : "graphite"); },
  };
}

// Set the attribute the moment this module loads, so the page paints in the
// right theme even before app.js wires the button.
apply(stored());