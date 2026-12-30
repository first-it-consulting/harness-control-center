// The live session view (ADR-0022): what the agent said, what people
// answered, and a way to answer back.
//
// Every line here was written by an agent or by a person, so it is only
// ever put on the page as text - never parsed as HTML.

const WHO = { agent: "agent", user: "You", system: "system", supervisor: "supervisor" };

import { TERMINAL } from "./states.js";
import { renderMarkdown } from "./markdown.js";
import { ask, endNowLabel, endTurnChoice } from "./ask.js";
import { harnessLabel, moneyFixed, numEngine } from "./format.js";
import { hostErrorSentences } from "./hosterrors.js";

// The states a live session can be in, so the host-error line ends "the agent
// keeps trying" rather than "when the run ended".
const SESSION_LIVE = new Set(["queued", "provisioning", "starting", "running", "waiting", "awaiting_approval"]);

// The row a person's words wear: the body face and the "You" label, no
// clock - a console line carries none, and the run's prompt has no moment
// of its own to show. The record view opens with the same row, so the live
// view and the record view open the conversation the same way.
export function userRow(h, text) {
  return h("div", { class: "session-row text user" },
    h("div", { class: "session-meta" }, h("span", { class: "session-who" }, "You")),
    h("div", { class: "session-plain md-body" }, ...renderMarkdown(h, text)));
}

const POLL_MS = 1000; // new lines from the agent
const JOB_MS = 5000; // the job's own state and usage

// sessionView returns the conversation of one live session, with an input
// to answer and a button to end it. `job` is the job as the caller last saw
// it; the view keeps its state and usage fresh by itself. opts.bare drops
// the heading and the facts column: the agent page wears them elsewhere
// (the right column), so the conversation is the whole card.
export function sessionView(deps, jobPath, job, opts) {
  const { h, api, fail, badge, fmtTime, remote } = deps;
  const bare = Boolean(opts && opts.bare);
  // The page's cue to read again: the runner moves the job the moment the
  // turn ends, so the words arriving carry that fact with them.
  const onTurnEnd = opts && opts.onTurnEnd;
  // The page's cue that the person ended the session: the sidebar's agent
  // row must drop its running word at once, as it does on a turn end.
  const onEnded = opts && opts.onEnded;
  // A fetch that stops answering must not hold the poll guard for good: after
  // this long the request is aborted and the next tick asks again. The tests
  // lower it; production keeps the ten seconds.
  const pollTimeoutMs = deps.pollTimeoutMs || 10000;

  let events = [];
  // The run's prompt opens the conversation, the way the record view opens
  // with it: the stream does not carry the prompt, the job does (the
  // single-job GET's field; the job lists keep it off). A job stored before
  // the runner kept the prompt has none, and shows none.
  const promptText = job && typeof job.prompt === "string" ? job.prompt : "";
  let last = 0; // sequence number of the last event we show
  let done = TERMINAL.has(job.state);
  // ended is the person pressing "End session"; done is the job really being
  // over. The controls follow ended, but the State card follows done, so it
  // keeps refreshing until the job is terminal and agrees with the header
  // instead of freezing on the last polled state (hcc-khdp).
  let ended = false;
  let state = job.state;
  let usage = job.usage;
  // The model's live reasoning estimate, if the runtime reports one: a turn
  // that only thinks wears it on the working row so a person sees a busy
  // model, not a dead conversation.
  let thinking = job.thinking;
  // When the turn started, for the working row's ticking timer.
  const startedAt = job.started ? new Date(job.started).getTime()
    : job.created ? new Date(job.created).getTime() : 0;

  const log = h("div", { class: "session-log", "aria-live": "polite" });
  const side = h("dl", { class: "facts" });
  const errLine = h("p", { class: "muted" });
  errLine.hidden = true;
  const input = h("textarea", {
    rows: remote || bare ? "1" : "3",
    placeholder: done ? "This session has ended." : "Write to the agent. Enter sends, Shift+Enter starts a new line.",
    // The bare composer is one line, as the mockup's is: the long hint
    // rides in the tooltip instead of wrapping inside it.
    title: "Enter sends, Shift+Enter starts a new line.",
  });
  const sendBtn = h("button", { class: "primary", type: "submit" }, "Send");
  const endBtn = h("button", { class: "button end-session", type: "button", onclick: endSession }, "End session");

  const main = h("div", { class: "session-main" },
    bare ? null : h("h2", {}, "Conversation"),
    log,
    h("form", { class: "session-send", onsubmit: (e) => { e.preventDefault(); send(); } },
      input,
      // On a phone the reply row is just the reply; ending the session
      // is not an emergency control, so it waits in the Details sheet.
      h("div", { class: "session-send-actions" }, sendBtn, remote ? null : endBtn)),
    errLine);
  const root = bare
    ? h("div", { class: "session-bare" }, main)
    : h("div", { class: "session" }, main,
      h("div", { class: "session-side" }, h("h2", {}, "This session"), side));

  // What an ended session offers: nothing to write with, and no button that
  // would only come back with "this session is over".
  function setControls() {
    const off = ended || done;
    // Only the last turn waits for words, and only while the session does:
    // the style shows the note there and nowhere else.
    log.classList.toggle("waits", state === "waiting" && !off);
    input.disabled = off;
    input.placeholder = off ? "This session has ended."
      : bare ? "Write a message…"
      : "Write to the agent. Enter sends, Shift+Enter starts a new line.";
    sendBtn.disabled = off;
    endBtn.hidden = off;
  }
  setControls();
  // The phone bar is one chat row: the field grows as you write, up to a
  // few lines, and the button rides beside it.
  if (remote) {
    input.addEventListener("input", () => {
      input.style.height = "auto";
      input.style.height = Math.min(input.scrollHeight, 160) + "px";
    });
  }
  // Enter sends, Shift+Enter writes a new line.
  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      send();
    }
  });

  function showError(message) {
    errLine.textContent = message;
    errLine.hidden = !message;
  }

  async function send() {
    const text = input.value;
    // The runner refuses an empty message; saying so here keeps the text
    // where it was typed and saves the round trip.
    if (!text.trim()) {
      showError("Write something first.");
      input.focus();
      return;
    }
    sendBtn.disabled = true;
    try {
      await api("POST", jobPath + "/messages", { text });
      input.value = "";
      showError("");
      await poll(); // show the message right away
    } catch (err) {
      // The text stays typed: nothing is lost when a message cannot go.
      showError(err.message || String(err));
    } finally {
      sendBtn.disabled = ended || done;
    }
  }

  async function endSession() {
    // The end flag reaches the guest between turns, so ending a working
    // session quietly does nothing until the turn ends - the lead's case
    // ran four minutes of thinking on an End that never arrived. While the
    // agent works, ending is a decision with three ways through it.
    let pick;
    if (state === "running") {
      pick = await endTurnChoice();
    } else {
      pick = (await ask("End this session? The agent is closed and the job finishes with its artifacts.")) ? "end" : "Cancel";
    }
    if (pick === null || pick === "Cancel") return;
    try {
      await api("POST", pick === endNowLabel ? jobPath + "/cancel" : jobPath + "/end");
      // The VM takes a moment to close, so the job still says "waiting" for
      // a few seconds. The controls follow the click; the State card keeps
      // refreshing until the job is terminal, so it converges with the header
      // instead of freezing on the last polled state (hcc-khdp).
      ended = true;
      setControls();
      renderSide();
      // Read the job again at once: after "End now" the job is over, and
      // the working row must not keep ticking under a header that already
      // says stopped for the five seconds the next job poll would take.
      refreshJob().catch(lost);
      if (onEnded) onEnded();
    } catch (err) {
      fail(err);
    }
  }

  function row(e) {
    const who = WHO[e.author] || e.author;
    const at = fmtTime(e.at);
    if (e.kind === "tool" || e.kind === "tool_result") {
      // One compact grey line, the whole thing on click: a turn can hold
      // dozens of these. The mockup writes them as the glyph, the tool's
      // name and what it was given or handed back - the who and the clock
      // ride in the full text under the click.
      const d = h("details", { class: "session-row " + e.kind });
      const line = (e.text || "").split("\n")[0].trim();
      const colon = e.kind === "tool" ? line.indexOf(":") : -1;
      const name = colon > 0 ? line.slice(0, colon) : null;
      const rest = colon > 0 ? line.slice(colon + 1).trim() : line;
      // The result's head is bolded the way the tool line bolds the tool
      // name: the words that name what came back - the first word, plus any
      // word after it that carries a number, as a version does.
      const tokens = rest.split(/\s+/).filter(Boolean);
      let head = 0;
      while (head < tokens.length && (head === 0 || /\d/.test(tokens[head]))) head++;
      const headText = e.kind === "tool_result" && head > 0 ? tokens.slice(0, head).join(" ") : null;
      const tailText = headText ? tokens.slice(head).join(" ") : rest;
      d.append(h("summary", {},
        h("span", { class: "session-kind" }, e.kind === "tool" ? "used " : "result"),
        name ? h("b", {}, name) : null,
        h("span", { class: "session-brief" },
          headText
            ? [" · ", h("b", {}, headText), tailText ? " " + brief(tailText) : ""]
            : rest ? " · " + brief(rest) : "")));
      d.append(h("pre", { class: "session-full" }, e.text));
      return d;
    }
    if (e.kind === "turn_end" || e.kind === "notice") {
      return h("p", { class: "session-line " + e.kind }, e.kind === "turn_end"
        ? h("span", { class: "session-brief" }, "End of turn" + (e.text ? " (" + e.text + ")" : ""),
          h("span", { class: "session-waits" }, " · waiting for your message"))
        : h("span", { class: "session-brief" }, e.text));
    }
    // The mockup writes your own words in the body face and the agent's in
    // the mono one.
    // The words as a person reads them: markdown rendered, prose in the
    // body face, code in mono. The text has been through safetext before
    // it got here, and the renderer builds only from its allowlist.
    const body = e.author === "user"
      ? h("div", { class: "session-plain md-body" }, ...renderMarkdown(h, e.text))
      : h("div", { class: "session-text md-body" }, ...renderMarkdown(h, e.text));
    return h("div", { class: "session-row " + e.kind + " " + e.author },
      h("div", { class: "session-meta" }, h("span", { class: "session-who" }, who), h("span", { class: "session-at" }, at)),
      body);
  }

  // The agent is alive but has not said anything yet: the turn is running and
  // the words only arrive at the end of it. "Nothing said yet." is true but
  // reads as broken - the user took it for one and ended the session - so the
  // row wears the sign of life instead: a timer that ticks, the tokens read so
  // far, and dots that pulse so the row never looks stalled.
  function isWorking() {
    return !done && events.length === 0 &&
      (state === "running" || state === "provisioning" || state === "queued");
  }

  function elapsedText() {
    if (!startedAt) return "0:00";
    const secs = Math.max(0, Math.round((Date.now() - startedAt) / 1000));
    return Math.floor(secs / 60) + ":" + String(secs % 60).padStart(2, "0");
  }

  function workingRow() {
    // A turn the runtime reports as thinking wears the reasoning estimate
    // instead of the metered tokens: the estimate is what is happening now,
    // the meter only knows what the request already charged for.
    const tail = thinking && thinking.tokens
      ? " · thinking (≈" + numEngine(thinking.tokens) + " tokens)"
      : " · " + numEngine(usage ? (usage.inputTokens || 0) + (usage.outputTokens || 0) : 0) + " tokens";
    return h("p", { class: "session-working muted", "aria-live": "polite" },
      "The agent is working",
      h("span", { class: "working-dots", "aria-hidden": "true" }, "…"),
      " ", elapsedText(), tail);
  }

  // What the working row says while the model is quiet, in three states.
  // Before the turn's first token a local model may still be loading, so the
  // page waits calmly and warns only after five minutes, worded for loading.
  // Once tokens flow, thinking at length is work and not a hang: the page
  // shows a calm hint past two minutes. Only tokens that stopped moving for
  // a minute may wear the yellow "stuck in its reasoning" warning.
  const LONG_THINK_MS = 2 * 60 * 1000;
  const STUCK_MS = 60 * 1000;
  const FIRST_TOKEN_MS = 5 * 60 * 1000;
  const ago = (when) => {
    const t = new Date(when).getTime();
    return isNaN(t) ? 0 : Date.now() - t;
  };

  function stuckRow(what) {
    return h("p", { class: "session-stuck" }, what,
      h("button", { class: "pill-hit", type: "button", onclick: endSession }, "End now"));
  }

  // quietRows is the line under the working row for a silent turn, or null
  // when nothing should be said (thinking that is flowing and not yet long).
  function quietRows() {
    if (thinking && thinking.tokens) {
      if (ago(thinking.at) >= STUCK_MS) {
        return stuckRow("No progress for a minute — the model may be stuck in its reasoning.");
      }
      if (ago(thinking.since) >= LONG_THINK_MS) {
        return h("div", { class: "info-box" },
          h("div", {}, "Still thinking — " + numEngine(thinking.tokens) +
            " tokens so far. This model thinks at length before it answers; it is working."),
          h("div", {}, h("button", { class: "button", type: "button", onclick: endSession }, "End now")));
      }
      return null;
    }
    if (startedAt && ago(startedAt) >= FIRST_TOKEN_MS) {
      return stuckRow("No answer for 5 minutes — the model may still be loading or its server is unreachable.");
    }
    return h("p", { class: "muted" },
      "Waiting for the model's first token — a local model may still be loading.");
  }

  // What the log is showing, so a state flip can retire the working row at
  // once: the State card and the conversation should not disagree.
  let showingWorking = false;

  function render() {
    const nearBottom = log.scrollTop + log.clientHeight >= log.scrollHeight - 24;
    const working = events.length === 0 && isWorking();
    showingWorking = working;
    // replaceChildren takes nodes, one per argument: an array thrown at it
    // whole is a TypeError, and the conversation never appears.
    // The person's words open it, the way the record view opens: the run's
    // prompt is the first message of the run, in both views.
    const kids = [];
    if (promptText) kids.push(userRow(h, promptText));
    if (events.length === 0) {
      if (working) {
        kids.push(workingRow());
        const quiet = quietRows();
        if (quiet) kids.push(quiet);
      } else if (!promptText) {
        kids.push(h("p", { class: "muted" }, "Nothing said yet."));
      }
    } else {
      kids.push(...events.map(row));
    }
    // A flaky model server (503s, a rejected key) says so here too, so a live
    // session is not just a silent spinner with no reason.
    for (const s of hostErrorSentences(job.hostErrors, SESSION_LIVE.has(state))) {
      kids.push(h("p", { class: "session-hosterr", "aria-live": "polite" }, s));
    }
    log.replaceChildren(...kids);
    if (nearBottom) log.scrollTop = log.scrollHeight;
  }

  function renderSide() {
    side.replaceChildren(
      h("dt", {}, "Runner"), h("dd", {}, job.runner),
      // The harness version this run recorded, beside the runner: a run
      // keeps what it ran with, even after an update.
      ...(job.runtime ? [h("dt", {}, "Harness"), h("dd", {}, harnessLabel(job.runtime.name, job.runtime.version))] : []),
      h("dt", {}, "Model"), h("dd", {}, job.model || "-"),
      h("dt", {}, "State"), h("dd", {}, badge(state)),
      h("dt", {}, "Model usage"), h("dd", {}, usage
        ? numEngine(usage.inputTokens) + " in / " + numEngine(usage.outputTokens) + " out" +
          (usage.costKnown ? " (" + moneyFixed(usage.costUSD) + ")" : "")
        : "-"));
  }

  // A poll that outlasts its interval (a runner reached over ssh answers in
  // more than a second) must not start a second one: two requests with the
  // same `last` would append the same events twice.
  let polling = false;
  let gone = false;

  async function poll() {
    if (polling) return;
    polling = true;
    // Abort a fetch that stops answering so the guard below is released and
    // the next tick asks again; a hung request must not freeze the room.
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(new DOMException("no answer", "TimeoutError")), pollTimeoutMs);
    try {
      const d = await api("GET", jobPath + "/session?after=" + last, undefined, { signal: ctrl.signal });
      const got = (d && d.events) || [];
      const fresh = got.filter((e) => e.seq > last);
      if (fresh.length === 0) return;
      last = fresh[fresh.length - 1].seq;
      events = events.concat(fresh);
      render();
      if (fresh.some((e) => e.kind === "turn_end")) {
        // The runner moves the job to waiting the instant the turn ends, so
        // the State card and the controls follow the words in this same tick
        // instead of the job poll five seconds later; the page re-reads its
        // own header and the sidebar's agent list with it.
        state = "waiting";
        setControls();
        renderSide();
        refreshJob().catch(lost);
        if (onTurnEnd) onTurnEnd();
      }
    } finally {
      clearTimeout(timer);
      polling = false;
    }
  }

  // The job's state decides what the viewer may do, so it is refreshed too.
  async function refreshJob() {
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(new DOMException("no answer", "TimeoutError")), pollTimeoutMs);
    try {
      const j = await api("GET", jobPath, undefined, { signal: ctrl.signal });
      state = j.state;
      usage = j.usage;
      thinking = j.thinking;
      done = TERMINAL.has(j.state);
      setControls();
      renderSide();
      // The working row gives way at once when the state leaves the working
      // set - no waiting for the next tick to stop the lie.
      if (showingWorking && !isWorking()) render();
    } finally {
      clearTimeout(timer);
    }
  }

  render();
  renderSide();
  // Ask for what is there at once, however the job's state reads at mount:
  // the runner keeps an ended session's conversation for people to come
  // back to read, and a view that only ever asks for what is new would sit
  // on "Nothing said yet." for good on a reload of a finished session. The
  // loops below then only ask for what is newer.
  poll().catch(lost);

  // Both loops stop on their own once the view is off the page (the router
  // replaced it) or the session ended.
  let timer = setInterval(() => {
    if (!root.isConnected) {
      clearInterval(timer);
      return;
    }
    if (!done && !gone) {
      poll().catch(lost);
      // The working row's timer ticks every second while the turn runs and
      // nothing has been said yet.
      if (isWorking()) render();
    }
  }, POLL_MS);
  let jobTimer = setInterval(() => {
    if (!root.isConnected) {
      clearInterval(jobTimer);
      return;
    }
    if (!done && !gone) refreshJob().catch(lost);
  }, JOB_MS);

  // A job cleared from the runner's list answers 404 for good. Say so
  // once, keep what is on screen, and stop asking; a blip (any other
  // error) keeps the loops running.
  function lost(err) {
    if (!err || err.status !== 404 || gone) return;
    gone = true;
    clearInterval(timer);
    clearInterval(jobTimer);
    log.appendChild(h("p", { class: "muted" },
      "This session is no longer on the runner — its job was cleared from the list. What is above is all that is left."));
  }

  return root;
}

// brief is the first line of a tool call or result, shortened: the row is
// a summary, the whole text is one click away.
function brief(text) {
  const line = (text || "").split("\n")[0].trim();
  return line.length > 90 ? line.slice(0, 90) + "…" : line;
}
