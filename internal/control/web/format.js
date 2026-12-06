// format.js - numbers the pages say out loud, in the units a person reads.
//
// A module of its own so a test can load it: app.js cannot be imported in
// the view harness (it imports every page and touches the DOM at load), and
// a formatting rule nobody can run is a formatting rule nobody can check.

// fmtBytes says a byte count in the largest unit that keeps it under four
// digits: 940 B, 12.3 KiB, 48.0 MiB, 4.0 GiB. Past a gigabyte a number in
// mebibytes is four digits of nothing, and the tool cache's cap is one of
// those - "4096.0 MiB" makes a reader do the arithmetic the page was built
// to avoid.
export function fmtBytes(n) {
  if (n < 1024) return n + " B";
  if (n < 1024 * 1024) return (n / 1024).toFixed(1) + " KiB";
  if (n < 1024 * 1024 * 1024) return (n / 1024 / 1024).toFixed(1) + " MiB";
  return (n / 1024 / 1024 / 1024).toFixed(1) + " GiB";
}

// NO_AGE is what fmtDuration answers when there is no age to give: no
// timestamp, or one that has not happened yet. It is exported because a
// caller that puts the answer inside a sentence needs to be able to tell
// "no age" from an age, and comparing against a literal in two files is how
// the two drift apart.
export const NO_AGE = "–";

// fmtDuration says how long ago `from` was, or how long a job took between
// `from` and `to`. A timestamp in the future - a runner whose clock runs
// ahead of this computer's - has no age, and gets NO_AGE rather than a
// negative number.
export function fmtDuration(from, to) {
  if (!from) return NO_AGE;
  const ms = (to ? new Date(to) : new Date()) - new Date(from);
  if (!(ms >= 0)) return NO_AGE;
  const s = Math.round(ms / 1000);
  if (s < 60) return s + " s";
  const m = Math.floor(s / 60);
  if (m < 60) return m + " min " + (s % 60) + " s";
  return Math.floor(m / 60) + " h " + (m % 60) + " min";
}