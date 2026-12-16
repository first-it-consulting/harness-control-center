// Icons are 24px stroke glyphs drawn by us: one fixed path per name, built
// with createElementNS so nothing is ever parsed from a string. That keeps
// the strict CSP and the no-HTML-parsing rule intact - there is no icon font
// and no markup parsing, just path data we own.
//
// Every glyph is a single <path> whose "d" may hold several subpaths (a sun
// is one path of many strokes). stroke="currentColor" so an icon takes the
// colour of whatever it sits in, and reads in both themes.

const NS = "http://www.w3.org/2000/svg";

const PATHS = {
  home: "M3 11l9-8 9 8M5 10v10h5v-6h4v6h5V10",
  agents: "M8 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM2 21c0-3.3 2.7-6 6-6s6 2.7 6 6",
  schedules: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM12 7v5l3 3",
  runs: "M8 5v14l11-7z",
  runners: "M4 5h16v6H4zM4 13h16v6H4zM8 8h.01M8 16h.01",
  models: "M12 3l9 5-9 5-9-5 9-5zM3 13l9 5 9-5",
  network: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM3 12h18M12 3c3 3.5 3 14 0 18M12 3c-3 3.5-3 14 0 18",
  secrets: "M14.5 9.5a4.5 4.5 0 1 0-5 5L4 20v1h3v-2h2v-2h1.5l1-1",
  tools: "M4 21v-4l9-9 4 4-9 9zM14 5l5 5",
  dashboard: "M4 20V9M10 20V4M16 20v-9M2 20h20",
  devices: "M8 2h8v20H8zM11 18h2",
  signin: "M15 3h4v18h-4M10 17l5-5-5-5M15 12H3",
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
  dots: "M5 12h.01M12 12h.01M19 12h.01",
  external: "M14 4h6v6M20 4l-9 9M18 13v7H4V6h7",
  check: "M4 12l5 5L20 7",
  x: "M6 6l12 12M18 6L6 18",
  alert: "M12 3l10 18H2zM12 10v4M12 17h.01",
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