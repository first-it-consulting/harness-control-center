// markdown.js: the conversation's text, read as a person would read it.
// Agent answers and messages arrive as markdown - **bold**, `code`, lists,
// fences - and wearing it raw in a mono box made a finished answer harder
// to read than a terminal. This renders it: paragraphs, line breaks,
// headings as bold text sizes, lists, quotes, rules, pipe tables, fenced
// code with a copy button, and inline bold, italic, code and links.
//
// The text is agent-written and untrusted, so this is a security-relevant
// parser and it is written as one:
//
//   - Nothing is ever parsed into markup the allowlist does not name. The
//     output is built with h() from text nodes and a fixed set of tags, and
//     no HTML string is ever handed to the DOM, so a "<script>" in the
//     source is a string of characters like any other.
//   - Links are only http and https, and they open in a new tab with
//     rel="noopener noreferrer" and the whole URL in the title. Every
//     other scheme - javascript:, data:, file: - stays plain text, because
//     a link an agent wrote is not a link a person chose to follow.
//   - Images are never loaded: ![alt](src) stays text, so no remote fetch,
//     no tracking pixel, no exfiltration through a render.
//   - The text has already been through the same safetext neutralization
//     as the console and the session events (internal/safetext, applied by
//     the Control Center before the browser sees it), so bidi controls and
//     other invisible characters are gone before parsing; the allowlist
//     above is the second wall, not the first.
//
// The parser is deliberately small and total: every input produces nodes,
// nothing throws, an unclosed fence ends at the end of the text, and a
// hundred thousand characters parse in the time it takes to blink.

// ALLOWED are the tags this file may create, and the only attributes any
// of them may wear: href and title on a link, class on everything the CSS
// styles. The webview test walks the output against this list.
export const ALLOWED_TAGS = ["div", "p", "b", "i", "code", "pre", "ul", "ol", "li",
  "hr", "a", "table", "thead", "tbody", "tr", "th", "td", "span", "button", "br"];

const FENCE = /^\s{0,3}(`{3,}|~{3,})\s*([^\s`]*)\s*$/;
const HEAD = /^\s{0,3}(#{1,3})\s+(.*)$/;
const RULE = /^\s{0,3}(-{3,}|\*{3,}|_{3,})\s*$/;
const QUOTE = /^\s{0,3}> ?/;
const ITEM = /^(\s{0,3})([-*]|\d+[.)])\s+(.*)$/;
const TABLE_SEP = /^\s{0,3}\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$/;
const LINK = /^\[([^\]]*)\]\(\s*([^)\s]+)(?:\s+"[^"]*")?\s*\)/;
const IMAGE = /^!\[([^\]]*)\]\(\s*([^)\s]*)\s*\)/;
const SAFE_URL = /^https?:\/\//i;

// renderMarkdown is the whole entry: the text as an array of block nodes,
// ready for a parent to take. It never throws and never returns nothing
// for nothing: empty text is an empty array, and the caller says what an
// empty answer means.
export function renderMarkdown(h, text) {
  return blocks(h, String(text === undefined || text === null ? "" : text).split("\n"), 0);
}

// isBlockStart says whether a line opens a block of its own, so a paragraph
// stops before it instead of swallowing it.
function isBlockStart(line, next) {
  return FENCE.test(line) || HEAD.test(line) || RULE.test(line) || QUOTE.test(line)
    || ITEM.test(line) || (line.includes("|") && next !== undefined && TABLE_SEP.test(next));
}

// blocks walks the lines and builds the page's blocks. depth is the list
// nesting this call is inside; one level of nesting is as deep as this goes.
function blocks(h, lines, depth) {
  const out = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (/^\s*$/.test(line)) { i++; continue; }

    const fence = line.match(FENCE);
    if (fence) {
      const body = [];
      i++;
      while (i < lines.length && !FENCE.test(lines[i])) { body.push(lines[i]); i++; }
      if (i < lines.length) i++; // the closing fence, closed or not
      out.push(codeBlock(h, body.join("\n"), fence[2]));
      continue;
    }
    if (RULE.test(line)) { out.push(h("hr", { class: "md-rule" })); i++; continue; }

    const head = line.match(HEAD);
    if (head) {
      out.push(h("div", { class: "md-h md-h" + head[1].length }, ...inline(h, head[2])));
      i++;
      continue;
    }
    if (QUOTE.test(line)) {
      const body = [];
      while (i < lines.length && QUOTE.test(lines[i])) { body.push(lines[i].replace(QUOTE, "")); i++; }
      out.push(h("div", { class: "md-quote" }, ...blocks(h, body, depth)));
      continue;
    }
    if (ITEM.test(line)) {
      const made = list(h, lines, i, depth);
      out.push(made.el);
      i = made.next;
      continue;
    }
    if (line.includes("|") && i + 1 < lines.length && TABLE_SEP.test(lines[i + 1])) {
      const made = table(h, lines, i);
      out.push(made.el);
      i = made.next;
      continue;
    }

    // A paragraph: the lines until a blank line or the start of another
    // block, with the line breaks inside it kept as breaks.
    const para = [];
    while (i < lines.length && !/^\s*$/.test(lines[i]) && !isBlockStart(lines[i], lines[i + 1])) {
      para.push(lines[i]);
      i++;
    }
    const kids = [];
    para.forEach((l, k) => {
      if (k > 0) kids.push(h("br", {}));
      kids.push(...inline(h, l));
    });
    out.push(h("p", { class: "md-p" }, ...kids));
  }
  return out;
}

// list gathers the run of list items starting at lines[start]: the items
// at this indent, and the indented lines under an item as one nested list.
function list(h, lines, start, depth) {
  const first = lines[start].match(ITEM);
  const ordered = /\d/.test(first[2]);
  const el = h(ordered ? "ol" : "ul", { class: "md-list" });
  let i = start;
  let item = null;
  const nested = [];
  const flushItem = () => {
    if (!item) return;
    el.append(h("li", {}, ...inline(h, item.text),
      nested.length ? list(h, nested, 0, depth + 1).el : null));
    item = null;
    nested.length = 0;
  };
  while (i < lines.length) {
    const m = lines[i].match(ITEM);
    if (m && m[1].length < 2) {
      flushItem();
      item = { text: m[3] };
      i++;
      continue;
    }
    if (m && m[1].length >= 2 && item) {
      // One level of nesting: the indented item under the one above.
      nested.push("  ".repeat(0) + m[0].trimStart());
      i++;
      continue;
    }
    if (!m && /^\s*$/.test(lines[i])) { i++; continue; }
    break;
  }
  flushItem();
  return { el, next: i };
}

// table reads a pipe table: the header line, the separator under it, and
// the rows until a blank line or another block.
function table(h, lines, start) {
  const cells = (line) => line.replace(/^\s*\|/, "").replace(/\|\s*$/, "").split("|").map((c) => c.trim());
  const header = cells(lines[start]);
  let i = start + 2;
  const rows = [];
  while (i < lines.length && !/^\s*$/.test(lines[i]) && !isBlockStart(lines[i], lines[i + 1]) && lines[i].includes("|")) {
    rows.push(cells(lines[i]));
    i++;
  }
  return {
    el: h("table", { class: "md-table" },
      h("thead", {}, h("tr", {}, ...header.map((c) => h("th", {}, ...inline(h, c))))),
      h("tbody", {}, ...rows.map((r) => h("tr", {}, ...r.map((c) => h("td", {}, ...inline(h, c)))))),
    ),
    next: i,
  };
}

// codeBlock is a fenced block: the code in mono, scrollable sideways, with
// the language when the fence named one and a copy button beside it.
function codeBlock(h, code, lang) {
  const btn = h("button", {
    type: "button", class: "md-copy pill-hit",
    onclick: () => {
      const done = () => { btn.textContent = "Copied"; setTimeout(() => { btn.textContent = "Copy"; }, 1500); };
      if (typeof navigator !== "undefined" && navigator.clipboard) {
        navigator.clipboard.writeText(code).then(done, done);
      } else {
        done();
      }
    },
  }, "Copy");
  // The fence's language on the left of the bar, "text" when the fence
  // named none: a bar with only a button in it reads as an empty header.
  return h("div", { class: "md-codeblock" },
    h("div", { class: "md-codebar" }, h("span", { class: "md-lang" }, lang || "text"), btn),
    h("pre", { class: "md-code" }, code));
}

// inline parses one line of prose: code spans, bold, italic and links as
// nodes, everything else as text. The scanner walks the string once; a
// marker without its closer is text, so a stray asterisk never eats a line.
function inline(h, text) {
  const out = [];
  let buf = "";
  let i = 0;
  const flush = () => {
    if (buf) { out.push(document.createTextNode(buf)); buf = ""; }
  };
  while (i < text.length) {
    const ch = text[i];
    if (ch === "`") {
      const end = text.indexOf("`", i + 1);
      if (end > i) {
        flush();
        out.push(h("code", { class: "md-inline-code" }, text.slice(i + 1, end)));
        i = end + 1;
        continue;
      }
    }
    if (ch === "*" && text[i + 1] === "*") {
      const end = text.indexOf("**", i + 2);
      if (end > i + 1) {
        flush();
        out.push(h("b", {}, ...inline(h, text.slice(i + 2, end))));
        i = end + 2;
        continue;
      }
    }
    if (ch === "*" && text[i + 1] !== "*" && text[i + 1] !== undefined) {
      const end = text.indexOf("*", i + 1);
      if (end > i && text[end + 1] !== "*") {
        flush();
        out.push(h("i", {}, ...inline(h, text.slice(i + 1, end))));
        i = end + 1;
        continue;
      }
    }
    if (ch === "!") {
      const m = text.slice(i).match(IMAGE);
      if (m) {
        // An image is never loaded: the source stays text.
        flush();
        out.push(document.createTextNode(m[0]));
        i += m[0].length;
        continue;
      }
    }
    if (ch === "[") {
      const m = text.slice(i).match(LINK);
      if (m) {
        flush();
        if (SAFE_URL.test(m[2])) {
          out.push(h("a", {
            class: "md-link", href: m[2], title: m[2],
            target: "_blank", rel: "noopener noreferrer",
          }, ...inline(h, m[1])));
        } else {
          // A scheme this page does not vouch for stays as written.
          out.push(document.createTextNode(m[0]));
        }
        i += m[0].length;
        continue;
      }
    }
    buf += ch;
    i++;
  }
  flush();
  return out;
}