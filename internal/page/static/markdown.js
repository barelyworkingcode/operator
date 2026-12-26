/* Draws an agent's reply as formatted text. The reply is untrusted: a prompt-injected
   harness may have written it. Two walls, one policy: wall 1 judges each raw-HTML token at
   the parser, wall 2 sanitises the whole output into a DOM fragment that is never
   serialised again. A missing library draws escaped text, never markup. */
(function () {
  "use strict";

  const LIMITS = Object.freeze({ chars: 32768, nodes: 6000, depth: 40 });
  const CACHE_ENTRIES = 300;
  const CACHE_CHARS = 4 * 1024 * 1024;
  const RAW_TOKENS = 400; /* sanitiser calls per render; later raw HTML draws as source */
  const SLASHES = "/".repeat(2);
  /* document.currentScript is set only while this file first runs. */
  const BASE = document.currentScript && document.currentScript.src ? new URL("markdown/", document.currentScript.src).href : "/static/markdown/";

  const TAGS = ("a b blockquote br caption code del details em h1 h2 h3 h4 h5 h6 hr i ins kbd li mark " +
    "ol p pre s strong sub summary sup table tbody td tfoot th thead tr u ul").split(" ");
  const ATTRS = ["href", "title", "align", "colspan", "rowspan", "start", "open", "class"];
  const FORBIDDEN_ATTRS = ["style", "id", "name", "target", "rel", "src", "srcset", "srcdoc", "ping",
    "formaction", "poster", "xlink:href", "action"];
  const ALIGNS = ["left", "center", "right"];
  const CODE_CLASS = /^language-[A-Za-z0-9_+#.-]{1,24}$/;
  const UNSAFE_URL_CHAR = new RegExp("[\\u0000-\\u0020\\u007f-\\u00a0\\u1680\\u180e\\u2000-\\u200f\\u2028-\\u202f\\u205f-\\u2064\\u3000\\ufeff]");

  const SANITIZER_CONFIG = {
    ALLOWED_TAGS: TAGS,
    ALLOWED_ATTR: ATTRS,
    ADD_URI_SAFE_ATTR: ["align", "colspan", "rowspan", "start", "open"],
    FORBID_ATTR: FORBIDDEN_ATTRS,
    ALLOW_DATA_ATTR: false,
    ALLOW_ARIA_ATTR: false,
    ALLOWED_URI_REGEXP: /^https?:/i,
    ALLOW_UNKNOWN_PROTOCOLS: false,
    SANITIZE_DOM: true,
    SANITIZE_NAMED_PROPS: true,
    WHOLE_DOCUMENT: false,
    KEEP_CONTENT: true,
    RETURN_DOM_FRAGMENT: true,
  };

  let state = "loading";
  let md = null;
  let purify = null;

  /* The one URL rule. Absolute http or https, a host, no user name or password,
     no whitespace or control character. Returns the URL, or null. */
  function safeHref(value) {
    if (typeof value !== "string" || value.length === 0 || value.length > 8192) return null;
    if (UNSAFE_URL_CHAR.test(value)) return null;
    if (!/^https?:/i.test(value)) return null;
    let u;
    try {
      u = new URL(value);
    } catch (e) {
      return null;
    }
    if (u.protocol !== "http:" && u.protocol !== "https:") return null;
    if (!u.hostname || u.username || u.password) return null;
    if (value.slice(u.protocol.length, u.protocol.length + 2) !== SLASHES) return null;
    return value;
  }

  function isInt(value, min, max) {
    if (!/^[0-9]{1,7}$/.test(value)) return false;
    const n = Number(value);
    return n >= min && n <= max;
  }

  /* Per tag attribute rules. DOMPurify's allow-list is global, so this hook narrows it. */
  function attributeHook(node, data) {
    const tag = node.nodeName.toLowerCase();
    const name = String(data.attrName).toLowerCase();
    const value = String(data.attrValue);
    let ok = false;
    switch (name) {
      case "href":
        ok = tag === "a" && safeHref(value) !== null;
        break;
      case "title":
        ok = tag === "a";
        break;
      case "align": {
        const v = value.toLowerCase();
        ok = (tag === "th" || tag === "td") && ALIGNS.indexOf(v) >= 0;
        if (ok) data.attrValue = v;
        break;
      }
      case "colspan":
      case "rowspan":
        ok = (tag === "th" || tag === "td") && isInt(value, 1, 20);
        break;
      case "start":
        ok = tag === "ol" && isInt(value, 0, 999999);
        break;
      case "open":
        ok = tag === "details";
        if (ok) data.attrValue = "";
        break;
      case "class":
        ok = (tag === "code" && CODE_CLASS.test(value)) || (tag === "a" && value === "imglink");
        break;
      default:
        ok = false;
    }
    data.keepAttr = ok;
  }

  /* DOMPurify lists the parsed document's own body as removed. A written body, html or head
     tag is dropped by the HTML parser before the sanitiser sees it, so the token is judged by its text. */
  const DOCUMENT_TAG = /<[\s/]*(?:html|head|body)(?![A-Za-z0-9])/i;
  function isParserBody(entry) {
    return !!entry.element && entry.element.nodeName === "BODY";
  }

  function sanitize(markup) {
    return purify.sanitize(markup);
  }

  /* Wall 1. A raw-HTML token stays only if the sanitiser changes nothing in it. The "x" in front
     keeps a leading script, style, link or meta in the body, where the sanitiser sees it go. */
  const VOID_TAGS = ["br", "hr"];
  const TAG_SCAN = /<(\/?)([A-Za-z][A-Za-z0-9]*)(?:[^>"']|"[^"]*"|'[^']*')*>/g;

  /* Net open tags of each name that a drawn token leaves behind. A token with an end tag that no
     drawn opener matches is not clean: it returns false and leaves env alone. */
  function noteOpeners(raw, env) {
    const open = Object.assign(Object.create(null), env.open);
    TAG_SCAN.lastIndex = 0;
    let m;
    while ((m = TAG_SCAN.exec(raw)) !== null) {
      const name = m[2].toLowerCase();
      if (VOID_TAGS.indexOf(name) >= 0 || /\/>$/.test(m[0])) continue;
      const n = open[name] || 0;
      if (m[1] && n === 0) return false;
      open[name] = m[1] ? n - 1 : n + 1;
    }
    env.open = open;
    return true;
  }

  function rawToken(raw, env, block) {
    const closing = /^<\/([A-Za-z][A-Za-z0-9]*)[ \t]*>\s*$/.exec(raw);
    let clean = false;
    if (closing) {
      /* A lone end tag never trips the sanitiser. It is drawn only when a drawn opener
         of its name is still open; otherwise it shows as source and nothing vanishes. */
      const name = closing[1].toLowerCase();
      clean = TAGS.indexOf(name) >= 0 && (env.open[name] || 0) > 0;
      if (clean) clean = noteOpeners(raw, env);
    } else {
      const memo = env.rawMemo;
      clean = memo.get(raw);
      if (clean === undefined) {
        clean = false;
        if (env.rawCalls < RAW_TOKENS) {
          env.rawCalls += 1;
          try {
            sanitize("x" + raw);
            clean = !DOCUMENT_TAG.test(raw) && purify.removed.every(isParserBody);
          } catch (e) {
            clean = false;
          }
        }
        memo.set(raw, clean);
      }
      if (clean) clean = noteOpeners(raw, env);
    }
    if (clean) return raw;
    const shown = md.utils.escapeHtml(raw);
    return block ? "<p>" + shown.replace(/\n+$/, "").replace(/\n/g, "<br>") + "</p>\n" : shown;
  }

  /* Table cells arrive with a style attribute; the policy keeps align instead. */
  function alignRule(stateCore) {
    const toks = stateCore.tokens;
    for (let i = 0; i < toks.length; i++) {
      const t = toks[i];
      if (t.type !== "th_open" && t.type !== "td_open") continue;
      const style = t.attrGet("style") || "";
      const m = /^text-align:(left|center|right)$/.exec(style);
      t.attrs = m ? [["align", m[1]]] : null;
    }
  }

  function imageRule(tokens, idx, options, env, self) {
    const t = tokens[idx];
    const label = "[image: " + t.content + "]";
    const href = safeHref(t.attrGet("src") || "");
    if (href) {
      return '<a class="imglink" href="' + md.utils.escapeHtml(href) + '">' + md.utils.escapeHtml(label) + "</a>";
    }
    return '<a class="imglink">' + md.utils.escapeHtml(label) + "</a>";
  }

  function buildParser() {
    const parser = window.markdownit({
      html: true,
      linkify: true,
      typographer: false,
      breaks: true,
      maxNesting: 100,
    });
    /* Only an address that starts with a scheme becomes a link; validateLink then keeps http and https. */
    parser.linkify.set({ fuzzyLink: false, fuzzyEmail: false, fuzzyIP: false });
    /* An address with a user name or password is never linked: the match would stop at the
       user name and point at the wrong host. The parser asks through match and matchAtStart. */
    function hostOnly(text, m) {
      return !/^\/\/[^\s\/?#]*@/.test(text.slice(m.index + m.schema.length));
    }
    const match = parser.linkify.match.bind(parser.linkify);
    parser.linkify.match = function (text) {
      const found = match(text);
      return found && found.filter(function (m) { return hostOnly(text, m); });
    };
    const matchAtStart = parser.linkify.matchAtStart.bind(parser.linkify);
    parser.linkify.matchAtStart = function (text) {
      const m = matchAtStart(text);
      return m && hostOnly(text, m) ? m : null;
    };
    let inImage = false;
    parser.validateLink = function (url) {
      return inImage || safeHref(url) !== null;
    };
    /* An image with a link that fails the link rule must still parse, to draw as a label. */
    const rules = parser.inline.ruler.__rules__;
    let base = null;
    for (let i = 0; i < rules.length; i++) if (rules[i].name === "image") base = rules[i].fn;
    if (!base) throw new Error("markdown-it image rule not found");
    parser.inline.ruler.at("image", function (st, silent) {
      inImage = true;
      try {
        return base(st, silent);
      } finally {
        inImage = false;
      }
    });
    parser.core.ruler.push("op_align", alignRule);
    parser.renderer.rules.image = imageRule;
    parser.renderer.rules.html_block = function (tokens, idx, options, env) {
      return rawToken(tokens[idx].content, env, true);
    };
    parser.renderer.rules.html_inline = function (tokens, idx, options, env) {
      return rawToken(tokens[idx].content, env, false);
    };
    return parser;
  }

  function buildSanitizer() {
    const inst = typeof window.DOMPurify === "function" ? window.DOMPurify(window) : window.DOMPurify;
    if (!inst || !inst.isSupported) throw new Error("DOMPurify unsupported");
    inst.addHook("uponSanitizeAttribute", attributeHook);
    inst.setConfig(SANITIZER_CONFIG);
    return inst;
  }

  function setState(next) {
    state = next;
    document.documentElement.dataset.md = next;
    document.dispatchEvent(new CustomEvent("opmarkdown", { detail: { state: next } }));
  }

  function ready() {
    if (typeof window.markdownit !== "function" || !window.DOMPurify) return false;
    try {
      md = buildParser();
      purify = buildSanitizer();
      return true;
    } catch (e) {
      md = null;
      purify = null;
      return false;
    }
  }

  function loadLibraries() {
    const files = ["markdown-it.umd.min.js", "purify.min.js"];
    let pending = files.length;
    function settled() {
      pending -= 1;
      if (pending === 0) setState(ready() ? "ready" : "failed");
    }
    files.forEach(function (file) {
      const s = document.createElement("script");
      s.async = false;
      s.addEventListener("load", settled);
      s.addEventListener("error", settled);
      s.src = BASE + file;
      document.head.appendChild(s);
    });
  }

  function element(tag, attrs, text) {
    const e = document.createElement(tag);
    if (attrs) for (const k in attrs) e.setAttribute(k, attrs[k]);
    if (text !== undefined) e.textContent = text;
    return e;
  }

  function copyButton(label) {
    return element("button", { type: "button", class: "copybtn", "aria-label": label });
  }

  /* Counts every node and the deepest element; stops as soon as a limit is passed. */
  function measure(top, lim) {
    let nodes = 0;
    const stack = [[top, 0]];
    while (stack.length) {
      const [n, d] = stack.pop();
      for (let c = n.firstChild; c; c = c.nextSibling) {
        nodes += 1;
        if (nodes > lim.nodes) return "nodes";
        if (c.nodeType === 1) {
          if (d + 1 > lim.depth) return "deep";
          stack.push([c, d + 1]);
        }
      }
    }
    return "";
  }

  /* Copy copies what the screen shows. A closed details hides its content, so inside code and
     table cells details and summary give way to their children. No other allowed element hides text. */
  function flattenHidden(root) {
    Array.from(root.querySelectorAll("details, summary")).forEach(function (n) {
      if (!n.closest("pre, th, td")) return;
      const parent = n.parentNode;
      while (n.firstChild) parent.insertBefore(n.firstChild, n);
      parent.removeChild(n);
    });
  }

  function decorateLinks(root) {
    const anchors = Array.from(root.querySelectorAll("a"));
    anchors.forEach(function (a) {
      const href = safeHref(a.getAttribute("href") || "");
      if (href) {
        a.setAttribute("target", "_blank");
        a.setAttribute("rel", "noopener noreferrer");
        a.setAttribute("title", href);
        return;
      }
      a.removeAttribute("href");
      a.removeAttribute("title");
      if (a.classList.contains("imglink")) {
        const span = element("span", { class: "imglink" });
        while (a.firstChild) span.appendChild(a.firstChild);
        a.replaceWith(span);
        return;
      }
      const parent = a.parentNode;
      while (a.firstChild) parent.insertBefore(a.firstChild, a);
      parent.removeChild(a);
    });
  }

  function decorateTables(root) {
    Array.from(root.querySelectorAll("table")).forEach(function (table) {
      Array.from(table.querySelectorAll("thead th")).forEach(function (th) {
        th.setAttribute("scope", "col");
      });
      const block = element("div", { class: "tableblock" });
      const foot = element("div", { class: "blockbar foot" });
      foot.appendChild(copyButton("Copy table as Markdown"));
      const wrap = element("div", { class: "tablewrap" });
      table.parentNode.replaceChild(block, table);
      wrap.appendChild(table);
      block.appendChild(wrap);
      block.appendChild(foot);
    });
  }

  function decorateCode(root) {
    Array.from(root.querySelectorAll("pre")).forEach(function (pre) {
      const code = pre.querySelector("code");
      const m = code && /^language-(.+)$/.exec(code.getAttribute("class") || "");
      const lang = m ? m[1] : "";
      const attrs = { class: "codeblock" };
      if (lang) attrs["data-lang"] = lang;
      const block = element("div", attrs);
      const bar = element("div", { class: "blockbar" });
      bar.appendChild(element("span", { class: "lang" }, lang));
      const foot = element("div", { class: "blockbar foot" });
      foot.appendChild(copyButton("Copy code"));
      pre.parentNode.replaceChild(block, pre);
      block.appendChild(bar);
      block.appendChild(pre);
      block.appendChild(foot);
    });
  }

  function decorateTasks(root) {
    Array.from(root.querySelectorAll("li")).forEach(function (li) {
      let n = li.firstChild;
      if (n && n.nodeName === "P") n = n.firstChild;
      if (!n || n.nodeType !== 3) return;
      const m = /^\[([ xX])\](?:[ \t]|$)/.exec(n.data);
      if (!m) return;
      const done = m[1] !== " ";
      n.data = n.data.slice(m[0].length);
      li.setAttribute("class", "task");
      li.setAttribute("data-done", done ? "1" : "0");
      const box = element("span", { class: "tbox", role: "img", "aria-label": done ? "done" : "not done" });
      li.insertBefore(box, li.firstChild);
    });
  }

  function plainRoot(src, why) {
    const root = element("div", { class: "md", "data-md": "plain", "data-why": why });
    root.appendChild(element("div", { class: "plain" }, src));
    return root;
  }

  function buildHtml(src, lim) {
    const env = { rawMemo: new Map(), rawCalls: 0, open: Object.create(null) };
    const out = md.render(src, env);
    const fragment = sanitize(out);
    const root = element("div", { class: "md", "data-md": "html", "data-why": "" });
    root.appendChild(fragment);
    const over = measure(root, lim);
    if (over) return plainRoot(src, over);
    flattenHidden(root);
    decorateLinks(root);
    decorateTables(root);
    decorateCode(root);
    decorateTasks(root);
    return root;
  }

  /* Cache of finished roots by source text; the oldest entry goes first. */
  const cache = new Map();
  let cacheChars = 0;

  function remember(src, root) {
    cache.set(src, root);
    cacheChars += src.length;
    for (const [key] of cache) {
      if (cache.size <= CACHE_ENTRIES && cacheChars <= CACHE_CHARS) break;
      cache.delete(key);
      cacheChars -= key.length;
    }
  }

  function writeText(text) {
    const cb = navigator.clipboard;
    if (window.isSecureContext && cb && typeof cb.writeText === "function") {
      return Promise.resolve().then(function () {
        return cb.writeText(text);
      });
    }
    return new Promise(function (resolve, reject) {
      const prior = document.activeElement;
      const shim = element("textarea", { class: "copyshim", "aria-hidden": "true", tabindex: "-1" });
      shim.readOnly = true;
      shim.value = text;
      let ok = false;
      try {
        document.body.appendChild(shim);
        shim.select();
        shim.setSelectionRange(0, text.length);
        ok = document.execCommand("copy");
      } catch (e) {
        ok = false;
      } finally {
        shim.remove();
        if (prior && typeof prior.focus === "function") prior.focus({ preventScroll: true });
      }
      if (ok) resolve();
      else reject(new Error("copy refused"));
    });
  }

  const CELL_BLOCKS = /^(?:ADDRESS|ARTICLE|ASIDE|BLOCKQUOTE|DD|DETAILS|DIV|DL|DT|FIGURE|H[1-6]|HR|LI|OL|P|PRE|SECTION|SUMMARY|TABLE|TBODY|THEAD|TFOOT|TR|UL)$/;

  /* The text a node shows. A button bar of a nested table or code block is not text of the page. */
  function shownText(node, out, inCell) {
    for (let c = node.firstChild; c; c = c.nextSibling) {
      if (c.nodeType === 3) {
        out.push(c.data);
      } else if (c.nodeType === 1) {
        if (c.classList.contains("blockbar")) continue;
        const name = c.nodeName;
        if (name === "BR" || name === "HR") {
          out.push(inCell ? " " : "\n");
        } else {
          const nested = c.classList.contains("tableblock") || c.classList.contains("codeblock");
          const sep = inCell ? " " : "\n";
          const block = inCell ? CELL_BLOCKS.test(name) || nested : nested;
          if (block) out.push(sep);
          shownText(c, out, inCell);
          if (block) out.push(sep);
        }
      }
    }
  }

  function cellText(cell) {
    const parts = [];
    shownText(cell, parts, true);
    return parts.join("").replace(/\s*[\r\n]+\s*/g, " ").replace(/ {2,}/g, " ").trim().replace(/\|/g, "\\|");
  }

  function tableMarkdown(table) {
    const rows = Array.from(table.rows);
    if (!rows.length) return "";
    const line = function (row) {
      return "| " + Array.from(row.cells).map(cellText).join(" | ") + " |";
    };
    const head = rows[0];
    const rule = Array.from(head.cells).map(function (c) {
      switch (c.getAttribute("align")) {
        case "left": return ":---";
        case "center": return ":---:";
        case "right": return "---:";
        default: return "---";
      }
    });
    const lines = [line(head), "| " + rule.join(" | ") + " |"];
    rows.slice(1).forEach(function (r) {
      lines.push(line(r));
    });
    return lines.join("\n");
  }

  function codeText(pre) {
    const parts = [];
    shownText(pre, parts, false);
    return parts.join("").replace(/\n$/, "");
  }

  const resetTimers = new WeakMap();

  function onCopy(ev) {
    const btn = ev.currentTarget;
    const block = btn.closest(".tableblock, .codeblock");
    if (!block) return;
    const target = block.classList.contains("tableblock")
      ? block.querySelector("table")
      : block.querySelector("pre");
    if (!target) return;
    const text = block.classList.contains("tableblock") ? tableMarkdown(target) : codeText(target);
    copyWithFeedback(btn, text);
  }

  /* The button shows done or failed for two seconds; a glyph in CSS draws each state. */
  function copyWithFeedback(btn, text) {
    const finish = function (st) {
      btn.dataset.state = st;
      btn.title = st === "failed" ? "Copy failed" : "Copied";
      clearTimeout(resetTimers.get(btn));
      resetTimers.set(btn, setTimeout(function () {
        btn.dataset.state = "";
        btn.removeAttribute("title");
      }, 2000));
    };
    if (text === "") {
      finish("failed");
      return;
    }
    writeText(text).then(function () { finish("copied"); }, function () { finish("failed"); });
  }

  function bind(root) {
    root.querySelectorAll("button.copybtn").forEach(function (b) {
      b.addEventListener("click", onCopy);
    });
    return root;
  }

  /* Diagrams. Mermaid loads on the first mermaid fence. Its SVG passes a second sanitiser that knows only SVG,
     so the Markdown policy never meets SVG and no label reaches the page as HTML. A failed draw leaves the code block. */
  const DIAGRAM_CACHE = 50; /* a streaming reply is rebuilt on every chunk; a hit redraws before paint */
  const SECURE_KEYS = ["secure", "securityLevel", "startOnLoad", "maxTextSize", "suppressErrorRendering", "maxEdges",
    "theme", "themeCSS", "themeVariables", "fontFamily", "altFontFamily", "darkMode", "htmlLabels"];
  const SVG_POLICY = { USE_PROFILES: { svg: true, svgFilters: true }, FORBID_TAGS: ["image"], RETURN_DOM_FRAGMENT: true };
  const XLINK = "http://www.w3.org/1999/xlink";
  const diagrams = new Map();
  let mermaidLoad = null;
  let svgPurify = null;
  let layoutBox = null;
  let diagramSeq = 0;

  function startMermaid() {
    const top = document.documentElement;
    const dark = top.hasAttribute("data-dark") || top.dataset.theme === "contrast";
    window.mermaid.initialize({
      startOnLoad: false,
      securityLevel: "strict",
      htmlLabels: false,
      flowchart: { htmlLabels: false },
      suppressErrorRendering: true,
      theme: dark ? "dark" : "default",
      secure: SECURE_KEYS,
    });
    svgPurify = window.DOMPurify(window);
    /* A diagram refers only to its own parts: a link or resource elsewhere is dropped. */
    svgPurify.addHook("uponSanitizeAttribute", function (node, data) {
      const name = String(data.attrName).toLowerCase();
      if ((name === "href" || name === "xlink:href") && String(data.attrValue).charAt(0) !== "#") data.keepAttr = false;
    });
    /* Mermaid lays a diagram out in the page before it hands back the markup; it does so in a slot of this hidden box, one per draw. */
    layoutBox = element("div", { class: "mmdlayout", "aria-hidden": "true" });
    document.body.appendChild(layoutBox);
    return window.mermaid;
  }

  function loadMermaid() {
    if (!mermaidLoad) {
      mermaidLoad = new Promise(function (resolve, reject) {
        const s = document.createElement("script");
        s.addEventListener("load", function () {
          try {
            resolve(startMermaid());
          } catch (e) {
            reject(e);
          }
        });
        s.addEventListener("error", reject);
        s.src = BASE + "mermaid.min.js";
        document.head.appendChild(s);
      });
    }
    return mermaidLoad;
  }

  /* A link left without an address keeps only what it holds. */
  function unwrapLinks(svg) {
    Array.from(svg.querySelectorAll("a")).forEach(function (a) {
      if (a.getAttribute("href") || a.getAttributeNS(XLINK, "href")) return;
      while (a.firstChild) a.parentNode.insertBefore(a.firstChild, a);
      a.remove();
    });
  }

  /* The SVG takes its natural width, so a wide diagram scrolls instead of shrinking to the pane. */
  async function diagramFor(src) {
    let svg = diagrams.get(src);
    if (!svg) {
      const mermaid = await loadMermaid();
      diagramSeq += 1;
      const slot = layoutBox.appendChild(element("div"));
      let out;
      try {
        out = await mermaid.render("opmmd-" + diagramSeq, src, slot);
      } finally {
        slot.remove();
      }
      svg = svgPurify.sanitize(out.svg, SVG_POLICY).querySelector("svg");
      if (!svg) throw new Error("no diagram");
      unwrapLinks(svg);
      const w = Number((svg.getAttribute("viewBox") || "").trim().split(/[\s,]+/)[2]);
      if (w > 0) svg.setAttribute("width", String(Math.ceil(w)));
      svg.style.maxWidth = "";
      if (diagrams.size >= DIAGRAM_CACHE) diagrams.clear();
      diagrams.set(src, svg);
    }
    return svg.cloneNode(true);
  }

  async function drawDiagrams(root) {
    for (const block of root.querySelectorAll('.codeblock[data-lang="mermaid"]')) {
      const pre = block.querySelector("pre");
      try {
        const box = element("div", { class: "diagram" });
        box.appendChild(await diagramFor(codeText(pre)));
        block.insertBefore(box, pre);
        block.dataset.diagram = "drawn";
      } catch (e) {
        block.dataset.diagram = "failed";
      }
    }
  }

  function withDiagrams(root) {
    if (root.querySelector('.codeblock[data-lang="mermaid"]')) drawDiagrams(root);
    return root;
  }

  /* opts may raise chars and nodes (maxChars, maxNodes; a file pane); a call with opts skips the cache, which is keyed by source alone. */
  function render(input, opts) {
    const t0 = performance.now();
    let src = "";
    try {
      src = typeof input === "string" ? input : String(input == null ? "" : input);
      if (state === "loading") return result(plainRoot(src, "loading"), t0);
      if (state !== "ready" || !md || !purify) return result(plainRoot(src, "lib"), t0);
      const lim = opts ? { chars: opts.maxChars || LIMITS.chars, nodes: opts.maxNodes || LIMITS.nodes, depth: LIMITS.depth } : LIMITS;
      if (src.length > lim.chars) return result(plainRoot(src, "big"), t0);
      const hit = opts ? null : cache.get(src);
      if (hit) return { root: withDiagrams(bind(hit.cloneNode(true))), mode: hit.dataset.md, why: hit.dataset.why, ms: 0 };
      const root = buildHtml(src, lim);
      if (!opts) remember(src, root);
      return result(withDiagrams(bind(root.cloneNode(true))), t0);
    } catch (e) {
      return result(plainRoot(src, "error"), t0);
    }
  }

  function result(root, t0) {
    return { root: root, mode: root.dataset.md, why: root.dataset.why, ms: performance.now() - t0 };
  }

  window.OpMarkdown = Object.freeze({
    state: function () { return state; },
    limits: LIMITS,
    render: render,
    copy: copyWithFeedback,
  });

  try {
    loadLibraries();
  } catch (e) {
    setState("failed");
  }
})();
