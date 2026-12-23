// Icons are 24px stroke glyphs drawn by us: one fixed path per name, built
// with createElementNS so nothing is ever parsed from a string. That keeps
// the strict CSP and the no-HTML-parsing rule intact - there is no icon font
// and no markup parsing, just path data we own.
//
// Every glyph is a single <path> whose "d" may hold several subpaths (a sun
// is one path of many strokes). stroke="currentColor" so an icon takes the
// colour of whatever it sits in, and reads in both themes.

const NS = "http://www.w3.org/2000/svg";

// The navigation glyphs are the mockup's own drawings, copied path for path
// (layout-agents.html's <aside>): a house for Home, a robot head for Agents,
// a clock for Schedules, three lines for Runs, two stacked boxes for Runners,
// a cube for Models, a globe for Network, a key for Secrets, a wrench for
// Tools and bars for Dashboard. The mockup draws some of them with <rect>
// and <circle>; those are written here as path subpaths (the same rounded
// rectangle and the same circle, arc for arc) so every glyph stays the one
// <path> this file promises.
const PATHS = {
  home: "M3 11l9-8 9 8v10H3zM9 21v-6h6v6",
  agents: "M8 7h8a3 3 0 0 1 3 3v6a3 3 0 0 1-3 3H8a3 3 0 0 1-3-3v-6a3 3 0 0 1 3-3zM12 3v4M9 12h.01M15 12h.01M9 16h6",
  schedules: "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0zM12 7v5l3 2",
  runs: "M4 6h16M4 12h16M4 18h10",
  runners: "M5 4h14a2 2 0 0 1 2 2v3a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2zM5 13h14a2 2 0 0 1 2 2v3a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-3a2 2 0 0 1 2-2zM7 7.5h.01M7 16.5h.01",
  models: "M12 3l8 4.5v9L12 21l-8-4.5v-9zM12 12l8-4.5M12 12v9M12 12L4 7.5",
  network: "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0zM3 12h18M12 3a14 14 0 0 1 0 18M12 3a14 14 0 0 0 0 18",
  secrets: "M12 15a4 4 0 1 1-8 0 4 4 0 0 1 8 0zM11 12l9-9M17 6l3 3M15 8l2 2",
  tools: "M14.7 6.3a4 4 0 0 0-5.4 5.4L3 18l3 3 6.3-6.3a4 4 0 0 0 5.4-5.4l-2.6 2.6-2.4-.6-.6-2.4z",
  // The MCP servers page: a plug - two pins, a body, a cord. Not from the
  // mockup's set: the page is newer than the drawings.
  mcp: "M9 3v4M15 3v4M6 7h12v3a6 6 0 0 1-12 0zM12 16v5",
  // The Harnesses page: a terminal window with a prompt - the agent program
  // runs in one. Not from the mockup's set: the page is newer than the drawings.
  harness: "M3 5h18v14H3zM7 10l2.5 2.5L7 15M13 15h4",
  dashboard: "M4 20V10M10 20V4M16 20v-7M22 20H2",
  activity: "M2 12h4l3-8 5 16 3-8h5",
  devices: "M8 2h8v20H8zM11 18h2",
  signin: "M15 3h4v18h-4M10 17l5-5-5-5M15 12H3",
  // The Preferences page: three sliders, each with its knob. Not from the
  // mockup's set: the page is newer than the drawings.
  prefs: "M4 7h7M15 7h5M11 7a2 2 0 1 0 4 0a2 2 0 1 0-4 0M4 12h3M11 12h9M7 12a2 2 0 1 0 4 0a2 2 0 1 0-4 0M4 17h9M17 17h3M13 17a2 2 0 1 0 4 0a2 2 0 1 0-4 0",
  search: "M11 18a7 7 0 1 0 0-14 7 7 0 0 0 0 14zM21 21l-5-5",
  moon: "M20 13A8 8 0 1 1 11 4a6.5 6.5 0 0 0 9 9z",
  sun: "M12 17a5 5 0 1 0 0-10 5 5 0 0 0 0 10zM12 1v3M12 20v3M4.2 4.2l2 2M17.8 17.8l2 2M1 12h3M20 12h3M4.2 19.8l2-2M17.8 6.2l2-2",
  stop: "M7 7h10v10H7z",
  // The play triangle of the mockup's Start button: the same stroke glyph
  // the set draws, outlined like every other one.
  play: "M8 5v14l11-7z",
  plus: "M12 5v14M5 12h14",
  chevron: "M6 9l6 6 6-6",
  chevronUp: "M6 15l6-6 6 6",
  chevronRight: "M9 6l6 6-6 6",
  // The reload glyph: a circle with its gap at the top right and the arrow
  // head that closes it - one path of two subpaths, like the rest.
  refresh: "M20 12a8 8 0 1 1-2.34-5.66M20 4v4h-4",
  dots: "M5 12h.01M12 12h.01M19 12h.01",
  external: "M14 4h6v6M20 4l-9 9M18 13v7H4V6h7",
  check: "M4 12l5 5L20 7",
  x: "M6 6l12 12M18 6L6 18",
  alert: "M12 3l10 18H2zM12 10v4M12 17h.01",
  // The row menu's own glyphs, in the line style the sidebar wears: a
  // pencil for edit, a trash can for remove and delete, two bars for pause,
  // an arrow up for "bring this up to date", a power mark for on and off.
  pencil: "M4 20l1-4L16 5l3 3L8 19l-4 1zM14 7l3 3",
  trash: "M4 7h16M10 7V4h4v3M6 7l1 13h10l1-13M10 11v6M14 11v6",
  pause: "M9 5v14M15 5v14",
  up: "M12 19V5M5 12l7-7 7 7",
  power: "M18.36 6.64a9 9 0 1 1-12.73 0M12 2v10",
  // The account menu's own glyphs, in the same line style: a padlock for
  // the password and sessions page, and a door with the arrow leaving it
  // for logging out.
  lock: "M5 11h14v10H5zM8 11V7a4 4 0 0 1 8 0v4",
  logout: "M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4M16 17l5-5-5-5M21 12H9",
};

export const ICON_NAMES = Object.keys(PATHS);

// logoMark is the brand mark, the one the user picked: a shield holding a
// small panel - the sandbox and what runs inside it. The shield takes the
// colour of whatever it sits in (the accent in both themes); the panel and
// its dot stay white on it.
export function logoMark(cls) {
  const NS = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(NS, "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("fill", "none");
  svg.setAttribute("aria-hidden", "true");
  if (cls) svg.setAttribute("class", cls);
  const shield = document.createElementNS(NS, "path");
  shield.setAttribute("d", "M12 1.8l8.5 3.4v6.3c0 5.3-3.6 9.3-8.5 10.7C7.1 20.8 3.5 16.8 3.5 11.5V5.2z");
  shield.setAttribute("fill", "currentColor");
  const panel = document.createElementNS(NS, "rect");
  panel.setAttribute("x", "8");
  panel.setAttribute("y", "8.5");
  panel.setAttribute("width", "8");
  panel.setAttribute("height", "7");
  panel.setAttribute("rx", "1.6");
  panel.setAttribute("stroke", "#fff");
  panel.setAttribute("stroke-width", "1.8");
  const dot = document.createElementNS(NS, "circle");
  dot.setAttribute("cx", "12");
  dot.setAttribute("cy", "12");
  dot.setAttribute("r", "1.2");
  dot.setAttribute("fill", "#fff");
  svg.append(shield, panel, dot);
  return svg;
}

// icon(name, cls, fill) returns an <svg> with one <path>. An unknown name
// falls back to the dots glyph rather than throwing: a missing icon should
// not take a page down with it. With fill the glyph is a solid shape (the
// mockup's play triangle is filled, not outlined).
export function icon(name, cls, fill) {
  const svg = document.createElementNS(NS, "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("fill", "none");
  svg.setAttribute("stroke", "currentColor");
  svg.setAttribute("stroke-width", "2");
  svg.setAttribute("stroke-linecap", "round");
  svg.setAttribute("stroke-linejoin", "round");
  svg.setAttribute("aria-hidden", "true");
  if (cls) svg.setAttribute("class", cls);
  if (fill) {
    svg.setAttribute("stroke", "none");
  }
  const p = document.createElementNS(NS, "path");
  p.setAttribute("d", PATHS[name] || PATHS.dots);
  if (fill) p.setAttribute("fill", "currentColor");
  svg.append(p);
  return svg;
}

// setIcon redraws an icon() svg with another glyph's path, so a control
// that wears two states - the theme's moon and sun, the account caret's
// two directions - swaps in place instead of stacking two svgs and hiding
// one. Only for the outlined glyphs: the new path carries no fill, and the
// svg keeps its own stroke settings.
export function setIcon(svg, name) {
  const p = document.createElementNS(NS, "path");
  p.setAttribute("d", PATHS[name] || PATHS.dots);
  svg.replaceChildren(p);
}