"use strict";
// ---------- help: the ? button and the Help panel ----------
// The text lives in help-data.js (HELP). Everything is set with textContent; the indicator shapes come from indSvg in page-head.js.
(function () {
  const btn = document.getElementById("helpBtn");
  if (!btn) return;
  if (typeof panelOpen !== "function" || typeof HELP === "undefined") { btn.remove(); return; }

  const SHAPES = {dotted: ["idle", null], arc: ["idle", 60], dashed: ["busy", null], disc: ["asked", null], bar: ["exited", null], cross: ["dead", null]};
  const TOKEN = /\{(tap|key:prev|key:next|key:up|light:[\w-]+|shape:\w+)\}/;

  function mk(tag, cls, text) { const e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; }

  function shape(name) {
    const [st, drain] = SHAPES[name] || SHAPES.dotted, w = mk("span", "hmark");
    w.setAttribute("aria-hidden", "true");
    w.insertAdjacentHTML("beforeend", indSvg(st, drain, null)); // markup from page-head.js only, no help text
    return w;
  }

  // fill writes a help string into e: plain text, with each {token} drawn as its own element.
  function fill(e, str) {
    str.split(TOKEN).forEach((part, i) => {
      if (i % 2 === 0) { if (part) e.append(part); return; }
      const [kind, arg] = part.split(":");
      if (kind === "tap") e.append(TAP);
      else if (kind === "key") {
        const k = mk("span", "kbd", keyLabel(arg));
        k.dataset.helpKey = arg; k.dataset.key = stepKeys[arg];
        e.append(k);
      } else if (kind === "light") { const l = mk("span", "light " + arg); l.setAttribute("aria-hidden", "true"); e.append(l); }
      else e.append(shape(arg));
    });
  }

  function shown(r) {
    const phone = panelIsSheet();
    return !r.only || (r.only === "touch" ? TOUCH : r.only === "mouse" ? !TOUCH : r.only === "phone" ? phone : !phone);
  }

  function rowEl(r) {
    const d = mk("div", "hrow");
    if (r.term) { const k = mk("span", "hk"); fill(k, r.term); d.appendChild(k); }
    const t = mk("span", "ht"); fill(t, r.text);
    d.appendChild(t);
    return d;
  }

  function build() {
    const wrap = mk("div", "hbody");
    const tabs = mk("div", "helptabs"); tabs.setAttribute("role", "tablist"); tabs.setAttribute("aria-label", "Help topics");
    wrap.appendChild(tabs);
    const buttons = [], bodies = [];
    HELP.forEach(tab => {
      const b = mk("button", null, tab.label); b.type = "button"; b.setAttribute("role", "tab"); b.dataset.tab = tab.id;
      b.id = "helpTab-" + tab.id; b.setAttribute("aria-controls", "helpBody-" + tab.id);
      const p = mk("div", "hsec"); p.setAttribute("role", "tabpanel"); p.dataset.tab = tab.id; p.id = "helpBody-" + tab.id;
      p.setAttribute("aria-labelledby", b.id);
      tab.rows.filter(shown).forEach(r => p.appendChild(rowEl(r)));
      buttons.push(b); bodies.push(p);
      tabs.appendChild(b); wrap.appendChild(p);
    });
    function select(i, focus) {
      buttons.forEach((b, j) => {
        b.setAttribute("aria-selected", String(i === j)); b.tabIndex = i === j ? 0 : -1;
        bodies[j].hidden = i !== j;
      });
      if (focus) buttons[i].focus();
    }
    buttons.forEach((b, i) => b.addEventListener("click", () => select(i)));
    tabs.addEventListener("keydown", ev => {
      const at = buttons.indexOf(document.activeElement);
      if (at < 0) return;
      const to = {ArrowRight: (at + 1) % buttons.length, ArrowLeft: (at + buttons.length - 1) % buttons.length, Home: 0, End: buttons.length - 1}[ev.key];
      if (to === undefined) return;
      ev.preventDefault(); select(to, true);
    });
    select(0);
    return wrap;
  }

  function footer() {
    const f = mk("div"), sheet = panelIsSheet();
    f.append(mk("span", "sp"));
    const b = mk("button", "btn", sheet ? "Settings…" : "Keys…"); b.type = "button";
    b.id = sheet ? "helpToSettings" : "helpToKeys";
    b.addEventListener("click", () => {
      panelCloseAll();
      const gear = document.getElementById("gearBtn");
      if (sheet) { if (gear) gear.click(); } else keysPanel();
    });
    f.appendChild(b);
    return f;
  }

  let panel = null;
  btn.setAttribute("aria-controls", "helpPanel");
  btn.setAttribute("aria-expanded", "false");
  btn.addEventListener("click", () => {
    if (panel && panel.isConnected && panel.dataset.state !== "closing") { panelCloseAll(); panel = null; return; }
    panel = panelOpen({id: "helpPanel", title: "Help", body: build(), footer: footer(), opener: btn}).el;
  });
})();
