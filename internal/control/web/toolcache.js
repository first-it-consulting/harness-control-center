// toolcache.js - the packages a runner has fetched and keeps between jobs
// (ADR-0026), said in the words a person uses.
//
// Read-only on purpose. The card says what is held, how much of the cap that
// is, and where the packages come from; it offers no delete and no prune.
// Freeing disk is a decision, and a card on a page that refreshes every few
// seconds is no place to make one.

import { NO_AGE } from "./format.js";

// MIRROR_PLAIN says the mirror's state the way you would over someone's
// shoulder. The words come from the runner; the sentence is the page's.
export const MIRROR_PLAIN = {
  ok: "answering",
  unreachable: "not answering",
  none: "none configured",
  untried: "not asked yet",
  // Some of the repositories answered and some did not (ADR-0027). Neither
  // "answering" nor "not answering" would be true, and the tools on offer
  // are somewhere in between.
  partial: "partly answering",
};

// bareName drops the version a catalog carries: a line of built-in packages
// is a list of what is there, and the versions are in the list below it.
const bareName = (p) => String(p).split("@")[0];

// mirrorText is the tool mirror's state, with the Alpine release the mirror
// serves in front of it when the runner names one ("Alpine 3.24 · ok"). The
// state stays the runner's own word; the page around it decides what the
// word wears. A runner that has not answered (or keeps no cache) has no
// mirror to describe, and the dash says so.
export function mirrorText(st) {
  if (!st || !st.toolCache) return "—";
  const state = st.toolCache.mirror;
  return st.toolCache.release ? "Alpine " + st.toolCache.release + " · " + state : state;
}

// toolCacheCard is the runner page's Tools card. It is a function of the
// runner it was given and nothing else, so the page can call it again on
// every refresh without keeping any state of its own.
export function toolCacheCard(deps, r) {
  const { h, fmtBytes, fmtDuration, plural } = deps;
  const st = r.status;
  const cache = st && st.toolCache;

  const intro = h("p", { class: "muted" },
    "Packages an agent may install into its sandbox. An agent installs only the tools its harness lists; the runner fetches the rest from its package mirror and keeps them for the next run.");

  // A runner that does not answer has no cache to show. Saying "empty" would
  // send the owner looking at the wrong machine.
  if (!st) {
    return h("div", { class: "card" }, h("h2", {}, "Tools"), intro,
      h("p", { class: "muted" }, "The runner does not answer, so there is nothing to show here."));
  }
  // A runner with no cache directory keeps nothing between runs at all,
  // which is a different fact from having fetched nothing yet.
  if (!cache) {
    return h("div", { class: "card" }, h("h2", {}, "Tools"), intro,
      h("p", { class: "muted" }, "This runner keeps no packages between runs."));
  }

  const full = cache.bytes >= cache.cap;
  const held = cache.held || [];
  const builtIn = Object.entries(st.tools || {});

  // A sentence under the mirror's state, or nothing where the state needs no
  // explaining. This is a function and not a chain of conditionals inside the
  // call below because a state with a note for each of its values is several
  // things to read at once, and the words matter more than the shape.
  const mirrorNote = () => {
    if (cache.mirror === "partial") {
      return h("span", { class: "muted note" },
        "Some of its repositories answered and some did not, so the package list this runner is working from may be missing tools. The ones that answered are still offered.");
    }
    if (cache.mirror === "ok" && cache.indexAt) {
      const age = fmtDuration(cache.indexAt);
      // The runner read its package list on its own clock and this page
      // measures the age on this one, so the two can disagree and the age
      // can come back as NO_AGE. A dash inside a sentence reads as a bug in
      // the page, so the sentence is left out and the state stands alone.
      if (age === NO_AGE) return null;
      return h("span", { class: "muted note" },
        "The package list was read " + age + " ago; it is read again every few hours.");
    }
    if (cache.mirror === "unreachable") {
      return h("span", { class: "muted note" },
        "The last attempt did not work. Tools the image already carries can still be installed.");
    }
    if (cache.mirror === "untried") {
      return h("span", { class: "muted note" }, "Nothing has asked it yet, so its state is not known.");
    }
    return null;
  };

  return h("div", { class: "card" },
    h("h2", {}, "Tools"),
    intro,
    h("dl", { class: "facts" },
      h("dt", {}, "Held"),
      h("dd", {}, plural(cache.packages, "package") + ", " + fmtBytes(cache.bytes) + " of " + fmtBytes(cache.cap),
        full && h("span", { class: "muted note" },
          "Full: a run that needs a package this runner does not hold yet will be refused until space is freed.")),
      h("dt", {}, "Package mirror"),
      h("dd", {}, MIRROR_PLAIN[cache.mirror] || cache.mirror, mirrorNote())),
    builtIn.map(([img, list]) => list.length === 0 ? null
      : h("p", { class: "built-in" }, "Built into ", h("code", {}, img), ": ", list.map(bareName).join(", "))),
    // The whole list, collapsed: it is the answer to "what exactly is in
    // there", which is worth being able to reach and not worth taking up the
    // page. A long list scrolls rather than stretching the card.
    held.length === 0 ? h("p", { class: "muted" }, "Nothing has been fetched yet.")
      : h("details", {},
        h("summary", {}, "The " + plural(cache.packages, "package") + " held"),
        h("ul", { class: "cache-list" }, held.map((p) => h("li", {}, h("code", {}, p)))),
        cache.packages > held.length
          ? h("p", { class: "muted" }, "Showing the first " + held.length + " of " + plural(cache.packages, "package") + ".")
          : null));
}