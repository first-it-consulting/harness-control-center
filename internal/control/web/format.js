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
export const NO_AGE = "—";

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
  // The zero parts fall away: "4 min", not "4 min 0 s"; "25 h 59 min"
  // keeps its minutes because they are not zero.
  if (m < 60) return m + " min" + (s % 60 ? " " + (s % 60) + " s" : "");
  const h = Math.floor(m / 60);
  return h + " h" + (m % 60 ? " " + (m % 60) + " min" : "");
}

// fmtTime says a moment of the day the way a person reads it in the browser's
// locale: "9:05 PM", never "09:05" and never a date - a date belongs to the
// callers that print one (relTime, the tables), not to the clock. Every page
// takes this one function, so one line never shows two formats side by side.
// The locale is a parameter only so a test can pin the answer; pages pass
// none and get the browser's.
export function fmtTime(s, locale) {
  if (!s) return NO_AGE;
  const d = new Date(s);
  return isNaN(d) ? NO_AGE : d.toLocaleTimeString(locale, { hour: "numeric", minute: "2-digit" });
}

// fmtTimeSecs is fmtTime with seconds: the moments a list has to tell
// apart when two of them share a minute ("9:42:05 AM" beside "9:42 AM"
// would be two words for one minute).
export function fmtTimeSecs(s, locale) {
  if (!s) return NO_AGE;
  const d = new Date(s);
  return isNaN(d) ? NO_AGE : d.toLocaleTimeString(locale, { hour: "numeric", minute: "2-digit", second: "2-digit" });
}

// relTime says when something last happened in the words the mockup uses:
// "now", "N min ago", a time of day, "yesterday", or the date. A dash for
// nothing at all. The clock is a parameter so the page can hand over the
// one it wears; the short dates are the mockup's ("Dec 11"), never a bare
// ISO date. justNow is the one word a page may choose: the runners table
// writes "just now" for the last contact, where the agents table writes
// "now", and the two mockups disagree on purpose.
export function relTime(s, fmt, justNow) {
  const t = s ? new Date(s) : null;
  if (!t || Number.isNaN(t.getTime())) return "—";
  const now = new Date();
  const mins = (now - t) / 60000;
  if (mins < 2) return justNow ? "just now" : "now";
  if (mins < 60) return Math.round(mins) + " min ago";
  if (t.toDateString() === now.toDateString()) return fmt(s);
  const yesterday = new Date(now);
  yesterday.setDate(yesterday.getDate() - 1);
  if (t.toDateString() === yesterday.toDateString()) return "yesterday";
  return ["Jan", "Feb", "Mar", "Apr", "May", "Jun",
    "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"][t.getMonth()] + " " + t.getDate();
}

// fmtWhen says a moment with as much date as it needs: today is the clock
// alone ("9:00 AM"), the days around it name the day ("tomorrow 9:00 AM",
// "Mon 9:00 AM"), and anything further out carries its short date
// ("Dec 20, 9:00 AM"). A time that is not today must never lose its date,
// and a time that is today must not wear one. `now` and `locale` are
// parameters so a test can pin the answer; pages pass neither.
export function fmtWhen(s, now, locale) {
  return whenWith(s, now, locale, fmtTime);
}

// fmtWhenSecs is fmtWhen with seconds on the clock: for the lists that
// wear two moments of the same minute and must not wear one word twice.
export function fmtWhenSecs(s, now, locale) {
  return whenWith(s, now, locale, fmtTimeSecs);
}

// whenWith is fmtWhen's shape with the clock as a parameter: the date a
// moment needs is the same whatever precision the clock wears.
function whenWith(s, now, locale, clock) {
  if (!s) return NO_AGE;
  const d = new Date(s);
  if (isNaN(d)) return NO_AGE;
  const at = now ? new Date(now) : new Date();
  const day = (x) => new Date(x.getFullYear(), x.getMonth(), x.getDate());
  const diff = Math.round((day(d) - day(at)) / 86400000);
  const said = clock(d, locale);
  if (diff === 0) return said;
  if (diff === 1 || diff === -1) {
    const rel = new Intl.RelativeTimeFormat(locale, { numeric: "auto" }).format(diff, "day");
    return rel + " " + said;
  }
  if (diff > -7 && diff < 7) return d.toLocaleDateString(locale, { weekday: "short" }) + " " + said;
  return d.toLocaleDateString(locale, { month: "short", day: "numeric" }) + ", " + said;
}

// fmtUsage says a job's metered usage the way every page wears it: the
// tokens, and the money beside them when the model has a price. A job with
// no usage recorded says so with the dash, never with a blank.
export function fmtUsage(u) {
  if (!u) return "—";
  let out = (u.inputTokens + u.outputTokens).toLocaleString() + " tokens";
  if (u.costKnown) out += " ($" + u.costUSD.toFixed(4) + ")";
  return out;
}

// plural counts in the words the tables wear: the number, the word, and
// the s only when there is more than one.
export function plural(n, word) {
  return n.toLocaleString() + " " + word + (n === 1 ? "" : "s");
}

// relAgo says how long ago a moment was, in pure relative words: "just
// now", "17 min ago", "2 h ago", "3 d ago". Unlike relTime it never turns
// to a clock, a weekday or a date - a cell that wears it carries the exact
// moment in its tooltip instead, so the two together lose nothing.
// `now` is a parameter so a test can pin the answer.
export function relAgo(s, now) {
  const t = s ? new Date(s) : null;
  if (!t || Number.isNaN(t.getTime())) return NO_AGE;
  const at = now ? new Date(now) : new Date();
  const mins = (at - t) / 60000;
  if (mins < 2) return "just now";
  if (mins < 60) return Math.round(mins) + " min ago";
  if (mins < 60 * 24) return Math.floor(mins / 60) + " h ago";
  const days = Math.floor(mins / (60 * 24));
  if (days < 7) return days + " d ago";
  if (days < 30) return Math.floor(days / 7) + " wk ago";
  return Math.floor(days / 30) + " mo ago";
}

// shortDay is a date in the words a muted second line wears: "18 Dec", the
// day first as the Schedules page writes it, and the year beside it when
// the date is not this year's - a schedule created last December says which
// December.
export function shortDay(s) {
  const t = s ? new Date(s) : null;
  if (!t || Number.isNaN(t.getTime())) return "";
  const day = t.getDate() + " " + MONTHS_SHORT[t.getMonth()];
  return t.getFullYear() === new Date().getFullYear() ? day : day + " " + t.getFullYear();
}

const MONTHS_SHORT = ["Jan", "Feb", "Mar", "Apr", "May", "Jun",
  "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
const MONTHS = ["January", "February", "March", "April", "May", "June",
  "July", "August", "September", "October", "November", "December"];
const DAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];

// cronWords says a cron line in the reader's words and the reader's time:
// the line itself is UTC on the runner, the words are the reader's own
// clock ("every day at 9:00 AM", "every Monday and Wednesday at 7:00 AM",
// "every 30 minutes"). It answers null for a line too fine-grained to say
// plainly (ranges, a day of the week with a day of the month, several
// minutes): the caller then wears the raw line, which is data and stays
// readable. The raw line rides in the caller's tooltip either way.
export function cronWords(cron, locale) {
  const fields = String(cron || "").trim().split(/\s+/);
  if (fields.length !== 5) return null;
  const parts = fields.map(cronField);
  if (parts.some((p) => p === null)) return null;
  const [mi, ho, dm, mo, dw] = parts;
  const everyDay = dm.wild && mo.wild && dw.wild;
  if (mi.step && ho.wild && everyDay) return "every " + mi.step + " minutes";
  // A plain minute and a plain hour are a time; a minute list or a wild
  // minute with an hour list is not one this says plainly.
  if (mi.wild || mi.vals.length !== 1 || !ho.vals.length) return null;
  const when = joinWords(ho.vals.map((h) => "at " + clockWords(h, mi.vals[0], locale)));
  let cadence;
  if (everyDay) cadence = "every day";
  else if (!dw.wild && dm.wild && mo.wild) cadence = "every " + joinWords(dw.vals.map(dayName));
  else if (dw.wild && !dm.wild && mo.wild) cadence = "on the " + joinWords(dm.vals.map(ordinal)) + " of the month";
  else if (dw.wild && dm.wild && !mo.wild) cadence = "in " + joinWords(mo.vals.map((m) => MONTHS[m - 1]));
  else if (dw.wild && !dm.wild && !mo.wild) {
    cadence = "on the " + joinWords(dm.vals.map(ordinal)) + " of " + joinWords(mo.vals.map((m) => MONTHS[m - 1]));
  } else return null;
  return cadence + " " + when;
}

// cronField reads one cron field: "*", a "*/n" step, or a list of plain
// numbers. A range or a stepped range is null - the caller falls back to
// the raw line rather than say a range wrong.
function cronField(x) {
  if (x === "*") return { wild: true, vals: [], step: 0 };
  const step = /^\*\/(\d+)$/.exec(x);
  if (step) return { wild: false, vals: [], step: Number(step[1]) };
  const vals = x.split(",").map((p) => (/^\d+$/.test(p) ? Number(p) : NaN));
  if (vals.some((v) => Number.isNaN(v))) return null;
  return { wild: false, vals, step: 0 };
}

// clockWords is a UTC hour and minute in the reader's own clock: the
// browser's locale does the conversion, so a reader in UTC+3 reads the
// line as their morning, not the runner's.
function clockWords(h, m, locale) {
  const d = new Date(Date.UTC(2026, 0, 1, h, m));
  return d.toLocaleTimeString(locale, { hour: "numeric", minute: "2-digit" });
}

// dayName is a day of week in words; 7 is Sunday too, as cron allows it.
function dayName(d) {
  return DAYS[d === 7 ? 0 : d];
}

// ordinal is a day of the month in words: "1st", "2nd", "21st".
function ordinal(n) {
  const tail = n % 100 >= 11 && n % 100 <= 13 ? "th"
    : n % 10 === 1 ? "st" : n % 10 === 2 ? "nd" : n % 10 === 3 ? "rd" : "th";
  return n + tail;
}

// joinWords is a list in the words a sentence wears: one word alone, two
// joined by "and", three or more by commas and an "and" at the end.
function joinWords(list) {
  if (list.length === 1) return list[0];
  return list.slice(0, -1).join(", ") + " and " + list[list.length - 1];
}