// streamrows.js - reading a console that holds Claude Code's stream-json.
//
// A session run's stdout is Claude Code's stream-json. The live conversation
// reads it from the runner's session log; a run from before that log was
// stored has none, but the sandbox console still holds every line. This module reads the
// console the way the live conversation reads it - the agent's words and its
// tool rows - so a restored run's page shows the conversation instead of a
// wall of JSON. It never parses a line as HTML: the text is only ever put on
// the page as text.

import { renderMarkdown } from "./markdown.js";
import { userRow } from "./session.js";

// streamEvents parses console text into the conversation it carries. A line
// that is not a stream event (the VM's noise, the agent's own prose) gives no
// event; the init banner and the hooks carry no conversation and are dropped,
// exactly as the runner's own parser drops them. The final result line repeats
// the agent's last words and is dropped too, unless it says something else: an
// error of the model server is said nowhere but there. Something that looks like JSON but is not a stream event is skipped,
// never thrown on.
export function streamEvents(text) {
  const out = [];
  let said = "";
  for (const raw of String(text || "").split("\n")) {
    const line = raw.trim();
    if (!line.startsWith("{")) continue;
    let msg;
    try {
      msg = JSON.parse(line);
    } catch {
      continue;
    }
    if (!msg || typeof msg.type !== "string") continue;
    const content = msg.message && Array.isArray(msg.message.content) ? msg.message.content : [];
    if (msg.type === "assistant") {
      for (const c of content) {
        if (!c) continue;
        if (c.type === "text" && c.text) {
          said = c.text;
          out.push({ kind: "text", author: "agent", text: c.text });
        }
        if (c.type === "tool_use") out.push({ kind: "tool", author: "agent", text: (c.name || "") + ": " + compact(c.input) });
      }
    } else if (msg.type === "user") {
      for (const c of content) {
        if (c && c.type === "tool_result") out.push({ kind: "tool_result", author: "agent", text: contentText(c.content) });
      }
    } else if (msg.type === "result" && typeof msg.result === "string" && msg.result.trim() && msg.result.trim() !== said.trim()) {
      said = msg.result;
      out.push({ kind: "text", author: "agent", text: msg.result });
    }
  }
  return out;
}

// compact prints a tool's input on one line, the way the runner's session log
// does, so the same call always reads the same.
function compact(v) {
  if (v === undefined || v === null) return "";
  try {
    return JSON.stringify(v);
  } catch {
    return String(v);
  }
}

// contentText pulls the words out of a tool result's content, which is either
// a bare string or a list of text parts.
function contentText(c) {
  if (typeof c === "string") return c;
  if (Array.isArray(c)) return c.map((p) => (p && p.text) || "").join("");
  if (c && typeof c.text === "string") return c.text;
  return "";
}

// streamRows renders the conversation read-only, wearing the same rows the
// live view wears: the agent's words as prose, its tool calls and results as
// the compact grey line that opens on a click. There is no clock to show - a
// console line carries no timestamp - so the rows carry no meta line.
export function streamRows(h, events) {
  return events.map((e) => {
    if (e.kind === "tool" || e.kind === "tool_result") {
      const d = h("details", { class: "session-row " + e.kind });
      const line = (e.text || "").split("\n")[0].trim();
      const colon = e.kind === "tool" ? line.indexOf(":") : -1;
      const name = colon > 0 ? line.slice(0, colon) : null;
      const rest = colon > 0 ? line.slice(colon + 1).trim() : line;
      d.append(h("summary", {},
        h("span", { class: "session-kind" }, e.kind === "tool" ? "used " : "result"),
        name ? h("b", {}, name) : null,
        rest ? h("span", { class: "session-brief" }, " · " + rest) : null));
      d.append(h("pre", { class: "session-full" }, e.text));
      return d;
    }
    // A row the person wrote (the run's prompt) wears the live view's face
    // for their words: the body face and the "You" label, no clock - a
    // console line carries none. The face is the live view's own, so both
    // views open the conversation the same way.
    if (e.author === "user") return userRow(h, e.text);
    return h("div", { class: "session-row text agent" },
      h("div", { class: "session-text md-body" }, ...renderMarkdown(h, e.text)));
  });
}