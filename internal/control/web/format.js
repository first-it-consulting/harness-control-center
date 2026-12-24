// format.js - numbers the pages say out loud, in the units a person reads.
//
// Every time, date and number the UI writes goes through this module, and
// through the owner's preferences (prefs.js): the clock wears the chosen
// hour and zone, the dates wear the chosen format, the numbers wear the
// chosen grouping. With nothing chosen the browser's locale does the work:
// a de-DE browser reads 19:23, 19.12.2026 and 1.000 without a setting.
// No page writes a date or a number itself - that is how one line never
// shows two formats side by side.
//
// A module of its own so a test can load it: app.js cannot be imported in
// the view harness (it imports every page and touches the DOM at load), and
// a formatting rule nobody can run is a formatting rule nobody can check.

import { getPrefs } from "./prefs.js";

// loc is the locale a date or a clock is written in: the one a test pins,
// or the browser's own.
function loc(locale) {
  if (locale) return locale;
  try {
    const n = typeof navigator === "undefined" ? null : navigator;
    return (n && ((n.languages && n.languages[0]) || n.language)) || undefined;
  } catch {
    return undefined;
  }
}

// numLocale is the locale numbers are grouped in: the owner's choice
// ("en" reads 1,234.5, "de" reads 1.234,5), or the browser's.
function numLocale() {
  const p = getPrefs();
  if (p.numberFormat === "en") return "en-US";
  if (p.numberFormat === "de") return "de-DE";
  return loc();
}

// zone is the time zone the clock and the calendar wear: undefined for the
// browser's own, the chosen IANA name otherwise.
function zone() {
  const z = getPrefs().timeZone;
  return z && z !== "browser" ? z : undefined;
}

// timeOpts is the clock's options: the chosen hour, in the chosen zone.
function timeOpts(secs) {
  const o = { hour: "numeric", minute: "2-digit" };
  if (secs) o.second = "2-digit";
  const p = getPrefs();
  if (p.timeFormat === "24h") o.hour12 = false;
  if (p.timeFormat === "12h") o.hour12 = true;
  const z = zone();
  if (z) o.timeZone = z;
  return o;
}

const pad2 = (n) => String(n).padStart(2, "0");

// The calendar day a moment falls on, in the chosen zone, as "YYYY-MM-DD":
// the day boundaries the relative words walk on. en-CA writes that shape
// and no other, so the key is stable whatever the locale.
const dayFormatters = new Map();
function dayKey(d) {
  const z = zone() || "";
  let f = dayFormatters.get(z);
  if (!f) {
    f = new Intl.DateTimeFormat("en-CA", {
      timeZone: z || undefined, year: "numeric", month: "2-digit", day: "2-digit",
    });
    dayFormatters.set(z, f);
  }
  return f.format(d);
}

// dateParts answers the year, month and day a moment falls on in the
// chosen zone - the parts the chosen date formats are built from.
function dateParts(d) {
  const [y, m, day] = dayKey(d).split("-");
  return { y: Number(y), m: Number(m), day: Number(day) };
}

const MONTHS_SHORT = ["Jan", "Feb", "Mar", "Apr", "May", "Jun",
  "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
const MONTHS = ["January", "February", "March", "April", "May", "June",
  "July", "August", "September", "October", "November", "December"];
const DAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];

// chosenDate renders a date the way the owner's date format says, or null
// when the format is automatic and the locale wears it. The three chosen
// formats are renderings of their own, not locales: 19.12.2026,
// 2026-12-19 and Dec 19, 2026 are what the choices promise.
function chosenDate(d) {
  const p = dateParts(d);
  switch (getPrefs().dateFormat) {
    case "dmy": return pad2(p.day) + "." + pad2(p.m) + "." + p.y;
    case "iso": return p.y + "-" + pad2(p.m) + "-" + pad2(p.day);
    case "mdy": return MONTHS_SHORT[p.m - 1] + " " + p.day + ", " + p.y;
    default: return null;
  }
}

// fmtBytes says a byte count in the largest unit that keeps it under four
// digits: 940 B, 12.3 KiB, 48.0 MiB, 4.0 GiB. Past a gigabyte a number in
// mebibytes is four digits of nothing, and the tool cache's cap is one of
// those - "4096.0 MiB" makes a reader do the arithmetic the page was built
// to avoid.
export function fmtBytes(n) {
  if (n < 1024) return n + " B";
  const f = (x) => x.toLocaleString(numLocale(), { minimumFractionDigits: 1, maximumFractionDigits: 1 });
  if (n < 1024 * 1024) return f(n / 1024) + " KiB";
  if (n < 1024 * 1024 * 1024) return f(n / 1024 / 1024) + " MiB";
  return f(n / 1024 / 1024 / 1024) + " GiB";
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

// fmtTime says a moment of the day the way the owner reads it: the chosen
// hour (or the locale's own), in the chosen zone, never a date - a date
// belongs to the callers that print one (relTime, the tables), not to the
// clock. Every page takes this one function, so one line never shows two
// formats side by side. The locale is a parameter only so a test can pin
// the answer; pages pass none and get the browser's.
export function fmtTime(s, locale) {
  if (!s) return NO_AGE;
  const d = new Date(s);
  return isNaN(d) ? NO_AGE : d.toLocaleTimeString(loc(locale), timeOpts(false));
}

// fmtTimeSecs is fmtTime with seconds: the moments a list has to tell
// apart when two of them share a minute ("9:42:05 AM" beside "9:42 AM"
// would be two words for one minute).
export function fmtTimeSecs(s, locale) {
  if (!s) return NO_AGE;
  const d = new Date(s);
  return isNaN(d) ? NO_AGE : d.toLocaleTimeString(loc(locale), timeOpts(true));
}

// fmtHour is the clock's hour alone, for the dashboard's axis labels: the
// chosen hour, no minutes, so the labels keep clear space between them.
export function fmtHour(s, locale) {
  const d = s ? new Date(s) : null;
  if (!d || isNaN(d)) return NO_AGE;
  const o = { hour: "numeric" };
  const p = getPrefs();
  if (p.timeFormat === "24h") o.hour12 = false;
  if (p.timeFormat === "12h") o.hour12 = true;
  const z = zone();
  if (z) o.timeZone = z;
  return d.toLocaleTimeString(loc(locale), o);
}

// fmtDate says a calendar day: the owner's chosen format, or the locale's
// own ("19.12.2026" for de-DE, "12/19/2026" for en-US).
export function fmtDate(s, locale) {
  const d = s ? new Date(s) : null;
  if (!d || isNaN(d)) return NO_AGE;
  const chosen = chosenDate(d);
  if (chosen) return chosen;
  return d.toLocaleDateString(loc(locale), { timeZone: zone() });
}

// fmtShortDate is the compact date lists and relative wording wear: the
// locale's short month and day ("Dec 11", "11. Dez."), or the owner's
// chosen format in full - a chosen format is a promise about dates, and
// it is kept where space is tight too.
export function fmtShortDate(s, locale) {
  const d = s ? new Date(s) : null;
  if (!d || isNaN(d)) return NO_AGE;
  const chosen = chosenDate(d);
  if (chosen) return chosen;
  return d.toLocaleDateString(loc(locale), { month: "short", day: "numeric", timeZone: zone() });
}

// fmtWeekday is a day of the week in words: "Mon" or "Monday".
export function fmtWeekday(s, style, locale) {
  const d = s ? new Date(s) : null;
  if (!d || isNaN(d)) return NO_AGE;
  return d.toLocaleDateString(loc(locale), { weekday: style, timeZone: zone() });
}

// fmtDayLabel is the weekday with its date, for the dashboard's tooltips:
// "Mon, Dec 11".
export function fmtDayLabel(s, locale) {
  const d = s ? new Date(s) : null;
  if (!d || isNaN(d)) return NO_AGE;
  return d.toLocaleDateString(loc(locale),
    { weekday: "short", month: "short", day: "numeric", timeZone: zone() });
}

// relTime says when something last happened in the words the mockup uses:
// "now", "N min ago", a time of day, "yesterday", or the compact date. A
// dash for nothing at all. The clock is a parameter so the page can hand
// over the one it wears; justNow is the one word a page may choose: the
// runners table writes "just now" for the last contact, where the agents
// table writes "now", and the two mockups disagree on purpose. The days
// are the days the owner's zone wears, and the compact date the locale (or
// the chosen format) writes.
export function relTime(s, fmt, justNow) {
  const t = s ? new Date(s) : null;
  if (!t || Number.isNaN(t.getTime())) return "—";
  const now = new Date();
  const mins = (now - t) / 60000;
  if (mins < 2) return justNow ? "just now" : "now";
  if (mins < 60) return Math.round(mins) + " min ago";
  if (dayKey(t) === dayKey(now)) return fmt(s);
  const yesterday = new Date(now);
  yesterday.setDate(yesterday.getDate() - 1);
  if (dayKey(t) === dayKey(yesterday)) return "yesterday";
  return fmtShortDate(t);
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
  const diff = Math.round((Date.parse(dayKey(d)) - Date.parse(dayKey(at))) / 86400000);
  const said = clock(d, locale);
  if (diff === 0) return said;
  if (diff === 1 || diff === -1) {
    const rel = new Intl.RelativeTimeFormat(loc(locale), { numeric: "auto" }).format(diff, "day");
    return rel + " " + said;
  }
  if (diff > -7 && diff < 7) return d.toLocaleDateString(loc(locale), { weekday: "short", timeZone: zone() }) + " " + said;
  return fmtShortDate(d, locale) + ", " + said;
}

// fmtNumber says a number the way the owner's number format groups it:
// 1,234 or 1.234. Anything that is not a finite number is written as it
// came, never as a crash in the middle of a row.
export function fmtNumber(n) {
  if (typeof n !== "number" || !isFinite(n)) return String(n);
  return n.toLocaleString(numLocale());
}

// fmtCompact is a token count abbreviated for the figures and the second
// lines: 940, 1.2K, 34K, 1.5M, 1.1B. The decimal wears the owner's number
// format; the letters are the abbreviations the mockups wear.
export function fmtCompact(n) {
  if (n < 1000) return String(Math.round(n));
  const f = (x, digits) => x.toLocaleString(numLocale(),
    { minimumFractionDigits: 0, maximumFractionDigits: digits });
  if (n < 1e6) return f(n / 1e3, n < 1e4 ? 1 : 0) + "K";
  if (n < 1e9) return f(n / 1e6, n < 1e7 ? 1 : 0) + "M";
  return f(n / 1e9, 1) + "B";
}

// fmtCost is a price the way usage carries it: four decimals ("$0.0375"),
// in the owner's number format.
export function fmtCost(usd) {
  return "$" + usd.toLocaleString(numLocale(),
    { minimumFractionDigits: 4, maximumFractionDigits: 4 });
}

// fmtUsage says a job's metered usage the way every page wears it: the
// tokens, and the money beside them when the model has a price. A job with
// no usage recorded says so with the dash, never with a blank.
export function fmtUsage(u) {
  if (!u) return "—";
  // The measured count is what the stream actually reported. A stream cut
  // short is charged its request's maximum, a bound, not tokens anyone saw,
  // so it rides behind as "up to ... not measured" and never as used.
  const un = u.unmeasured || 0;
  let out = fmtNumber(u.inputTokens + u.outputTokens - un) + " tokens";
  if (un > 0) out += " + up to " + fmtNumber(un) + " not measured";
  if (u.costKnown) out += " (" + fmtCost(u.costUSD) + ")";
  return out;
}

// usageTitle explains the "not measured" part of fmtUsage: the answer was
// stopped mid-stream and the charge is its request's maximum, a bound. Empty
// when nothing was cut short, so a caller can pass it straight as a title.
export function usageTitle(u) {
  if (!u || !(u.unmeasured > 0)) return "";
  return "The last answer was stopped mid-stream: up to " + fmtNumber(u.unmeasured) +
    " tokens are charged as its request's maximum (stopped mid-answer); they are not counted as measured.";
}

// money is a price in dollars: two decimals under ten dollars ("$2.50"),
// up to four for the very small ("$0.0375"), plain above ("$15"), and
// never in scientific notation. The decimals wear the owner's number
// format.
export function money(n) {
  if (n === 0) return "$0";
  // Float dust: 0.0000001 * 1e6 is 0.09999999999999999, a hair under
  // the 0.1 boundary it was meant to sit on, and the four-decimal branch
  // would then strip "$0.10" down to "$0.1". Round the dust off first.
  const r = Math.round(n * 1e6) / 1e6;
  const f = (min, max) => r.toLocaleString(numLocale(),
    { minimumFractionDigits: min, maximumFractionDigits: max });
  if (r < 0.1) return "$" + f(0, 4);
  if (r < 10) return "$" + f(2, 2);
  return "$" + f(0, 2);
}

// The engine's number format: dot decimal, comma thousands separator -
// the way internal/policy writes money and token counts in its explain
// lines ("$1.00", "1,000,000 tokens"). The agent page quotes those lines
// and sets the spent against the limit, so every number the page wears
// wears the engine's format: one story, one voice, on the page that reads
// the engine's words. The rest of the UI keeps the owner's number format.
export function numEngine(n) {
  if (typeof n !== "number" || !isFinite(n)) return String(n);
  return n.toLocaleString("en-US");
}

// moneyEngine is a price in the engine's format with the decimals asked
// for: two on the budget card's pair, four where usage carries them.
export function moneyEngine(n, decimals) {
  const r = typeof n === "number" && isFinite(n) ? Math.round(n * 1e6) / 1e6 : 0;
  const d = typeof decimals === "number" ? decimals : 2;
  return "$" + r.toLocaleString("en-US", { minimumFractionDigits: d, maximumFractionDigits: d });
}

// moneyFixed is the budget card's pair money: the engine's format with two
// decimals on both sides, so the card and the explain text beside it wear
// one decimal mark ("$0.00 of $1.00", never "$0 of $1.00").
export function moneyFixed(n) {
  return moneyEngine(n, 2);
}

// fmtUsageEngine is fmtUsage in the engine's number format: the agent page
// wears it in the runs tab, beside the engine's explain lines and the
// budget card, so one page wears one format.
export function fmtUsageEngine(u) {
  if (!u) return "—";
  const un = u.unmeasured || 0;
  let out = numEngine(u.inputTokens + u.outputTokens - un) + " tokens";
  if (un > 0) out += " + up to " + numEngine(un) + " not measured";
  if (u.costKnown) out += " (" + moneyEngine(u.costUSD, 4) + ")";
  return out;
}

// plural counts in the words the tables wear: the number, the word, and
// the s only when there is more than one.
export function plural(n, word) {
  return fmtNumber(n) + " " + word + (n === 1 ? "" : "s");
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

// listTime is how a list writes a moment: the relative words ("2 h ago")
// or the exact moment, in the format the owner chose. relTime's clock and
// weekday shapes stay for the pages that are not lists.
export function listTime(s, now) {
  return getPrefs().timesInLists === "exact" ? fmtWhen(s, now) : relAgo(s, now);
}

// listTimeTip is the tooltip a list cell wears beside its relative words:
// the exact moment, so the short words lose nothing. In the exact format
// the cell already says the moment, and with no moment there is nothing
// to say.
export function listTimeTip(s, now) {
  if (!s || getPrefs().timesInLists === "exact") return "";
  return fmtWhen(s, now);
}

// shortDay is a date in the words a muted second line wears: the locale's
// compact day ("Dec 18", "18. Dez."), or the owner's chosen format in
// full, and the year beside it when the date is not this year's - a
// schedule created last December says which December. The locale is a
// parameter only so a test can pin the answer.
export function shortDay(s, locale) {
  const t = s ? new Date(s) : null;
  if (!t || Number.isNaN(t.getTime())) return "";
  const chosen = chosenDate(t);
  if (chosen) return chosen;
  const day = t.toLocaleDateString(loc(locale), { day: "numeric", month: "short", timeZone: zone() });
  const p = dateParts(t);
  return p.y === dateParts(new Date()).y ? day : day + " " + p.y;
}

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
// owner's hour format and zone wear here too, so a reader in UTC+3 reads
// the line as their morning, not the runner's.
function clockWords(h, m, locale) {
  const d = new Date(Date.UTC(2026, 0, 1, h, m));
  return d.toLocaleTimeString(loc(locale), timeOpts(false));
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

// HARNESS_NAMES are the runtimes the pages know by a written-out name: the
// image's harness is "claude-code" to the runner, and "Claude Code" to a
// person. A name not listed here travels as given.
const HARNESS_NAMES = { "claude-code": "Claude Code" };

// harnessLabel names a harness the way the pages say it: the display name
// for the runtimes we know, the name as given for any other, and the
// version beside it. A run on an image built before versions were recorded
// carries no version, and says so instead of looking broken. No name, no
// label: a page with nothing to say shows nothing, never "undefined".
export function harnessLabel(name, version) {
  if (!name) return "";
  return (HARNESS_NAMES[name] || name) + (version ? " " + version : " (version unknown)");
}

// The bases an image may be built on beside the default one (ADR-0035,
// internal/spec/base.go), with the words that say why somebody wants one.
export const BASES = {
  wolfi: { name: "Wolfi (glibc)", why: "For agents whose tools need glibc: most Python wheels and Node modules with native code. It has the same rights as the default." },
};

// baseOf is the base an image's name carries, or "" for the default.
export function baseOf(image) {
  return Object.keys(BASES).find((b) => String(image || "").endsWith("-" + b)) || "";
}

// jobsKept is the job list after an answer: a runner that did not answer
// (it stands in errors) keeps the jobs it named last, so a silent runner does
// not look like one that never ran anything.
export function jobsKept(before, answer) {
  const jobs = (answer && answer.jobs) || [], errors = (answer && answer.errors) || {};
  const kept = (before || []).filter((j) => Object.hasOwn(errors, j.runner) && !jobs.some((x) => x.runner === j.runner && x.id === j.id));
  if (!kept.length) return jobs;
  return jobs.concat(kept).sort((a, b) => String(b.created || "").localeCompare(String(a.created || "")));
}

// noRuns is what an empty run list says: words for "there are none", unless a
// runner, or the Control Center itself, did not answer - then nobody knows.
export function noRuns(answer, words) {
  if (!answer) return "Not known yet: the runs could not be read.";
  const silent = Object.keys(answer.errors || {});
  return silent.length ? "No runs to show: " + silent.join(", ") + " did not answer." : words;
}
