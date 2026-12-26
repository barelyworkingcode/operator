// The Terminal view of a terminal session: xterm.js draws what the node's `terminal` stream carries.
// Terminal output is untrusted. It reaches the page only through xterm's write(): never innerHTML, no title
// handler, no clipboard or link addon, an empty OSC 8 link handler, a page-owned provider that opens plain http(s) URLs only, and no key leaves the page while input is off.
(() => {
"use strict";
const FIT_QUIET_MS = 150;  // no browser event ends a window resize or a keyboard step; a gutter drag has its pointer-up
const FIT_MIN_COLS = 20, FIT_MIN_ROWS = 5;  // a smaller slot does not size the session
const views = new Map();   // "node/name" -> view; a view outlives the renders that move its element
let loading = null;

function loadXterm(){
  if(!loading){
    const css = document.createElement("link");
    css.rel = "stylesheet"; css.href = "/static/xterm/xterm.css";
    document.head.appendChild(css);
    loading = import("/static/xterm/xterm.mjs").then(m => m.Terminal);
    loading.catch(() => { loading = null; });
  }
  return loading;
}
function el(tag, cls, text){ const e = document.createElement(tag); if(cls) e.className = cls; if(text != null) e.textContent = text; return e; }
function fromB64(s){ const b = atob(s), u = new Uint8Array(b.length); for(let i = 0; i < b.length; i++) u[i] = b.charCodeAt(i); return u; }
function toB64(u){ let s = ""; for(let i = 0; i < u.length; i += 0x8000) s += String.fromCharCode.apply(null, u.subarray(i, i + 0x8000)); return btoa(s); }

// The Mac host (opHost.version 2) draws a live terminal itself: the page keeps an empty slot and reports its rect.
const NATIVE = !!(window.opHost && window.opHost.version >= 2 && window.webkit && webkit.messageHandlers.opHost);
// Page overlays the native terminals would be drawn over.
const OCCLUDERS = '#ws[data-drawer], .scrim, #hmenu, .pickback, .zoom, .dragghost, #keysPanel:not([hidden]), .mark-detail:not([hidden]), section.panel, dialog[open], #modeview:not([hidden])';

function createNative(s){
  const v = {sid: s.id, node: s.node, name: s.name, dead: false, input: false, stream: null, term: null, native: true};
  v.root = el("div", "tview");
  v.screen = el("div", "term native-term-slot");
  v.screen.dataset.term = "native"; v.screen.dataset.session = s.node + "/" + s.name;
  v.root.append(v.screen);
  return v;
}
function create(s, api){
  if(NATIVE) return createNative(s);
  const v = {sid: s.id, node: s.node, name: s.name, dead: false, input: false, stream: null, term: null,
    fit: {on: false, cols: 0, rows: 0, sends: 0}, fitTimer: null, ro: null};
  v.root = el("div", "tview");
  v.bar = el("div", "tbar"); v.bar.hidden = true;
  v.status = el("span", "tstatus");
  v.bar.append(v.status);
  v.screen = el("div", "term");
  v.screen.dataset.term = "connecting";
  v.screen.dataset.fit = "off"; v.screen.dataset.fitSends = "0";
  v.root.append(v.bar, v.screen);
  loadXterm().then(Terminal => start(v, Terminal, api), e => fail(v, "the terminal could not load"));
  return v;
}
function setState(v, st){
  v.screen.dataset.term = st;
}
function setStatus(v, text, detail){
  v.status.textContent = text;
  v.bar.hidden = !text;
  if(detail) v.status.title = detail; else v.status.removeAttribute("title");
}
function resize(v, c, r){
  if(!(c > 0 && r > 0)) return;
  v.term.resize(c, r);
  v.screen.dataset.cols = String(c); v.screen.dataset.rows = String(r);
}
// measure gives the columns and rows the .term slot holds, from one cell of the grid xterm drew. Layout sizes only,
// so the zoom animation's transform does not bend the number. It gives null while there is nothing to measure.
function measure(v){
  const t = v.term, scr = v.screen.querySelector(".xterm-screen");
  if(!t || !scr || !v.screen.isConnected) return null;
  const cw = scr.offsetWidth / t.cols, ch = scr.offsetHeight / t.rows;
  if(!(isFinite(cw) && isFinite(ch) && cw > 0 && ch > 0)) return null;
  const cs = getComputedStyle(v.screen), vp = v.screen.querySelector(".xterm-viewport");
  const bar = vp ? Math.max(0, vp.offsetWidth - vp.clientWidth) : 0;
  const w = v.screen.clientWidth - (parseFloat(cs.paddingLeft) || 0) - (parseFloat(cs.paddingRight) || 0) - bar;
  const h = v.screen.clientHeight - (parseFloat(cs.paddingTop) || 0) - (parseFloat(cs.paddingBottom) || 0);
  return {cols: Math.floor(w / cw), rows: Math.floor(h / ch)};
}
// fit sends the size of the slot when it changed, and unsize when the slot stopped counting. It is safe to call at any time.
function fit(v){
  if(!v.stream || !v.term) return;
  const f = v.fit, m = measure(v);
  const counted = !!m && document.visibilityState === "visible" && m.cols >= FIT_MIN_COLS && m.rows >= FIT_MIN_ROWS;
  if(counted){
    if(f.on && f.cols === m.cols && f.rows === m.rows) return;
    f.on = true; f.cols = m.cols; f.rows = m.rows; f.sends++;
    v.stream.send({type: "control", control: {kind: "resize", cols: m.cols, rows: m.rows}});
  }else if(f.on){
    f.on = false;
    v.stream.send({type: "control", control: {kind: "unsize"}});
  }else return;
  v.screen.dataset.fit = f.on ? "on" : "off";
  v.screen.dataset.fitCols = String(f.cols); v.screen.dataset.fitRows = String(f.rows);
  v.screen.dataset.fitSends = String(f.sends);
}
function fitNow(v){ if(v.fitTimer){ clearTimeout(v.fitTimer); v.fitTimer = null; } fit(v); }
function fitSoon(v){
  if(document.querySelector(".gutter.drag")) return; // a held gutter sends once, at pointer-up
  if(v.fitTimer) clearTimeout(v.fitTimer);
  v.fitTimer = setTimeout(() => { v.fitTimer = null; fit(v); }, FIT_QUIET_MS);
}
function sendKeys(v, bytes){
  if(!v.input || !v.stream || !bytes.length) return;
  for(let i = 0; i < bytes.length; i += 65536) v.stream.send({type: "data", data: toB64(bytes.subarray(i, i + 65536))});
}
function start(v, Terminal, api){
  if(v.dead) return;
  const t = new Terminal({cols: 80, rows: 24, disableStdin: true, cursorBlink: false, scrollback: 5000, fontSize: 12,
    linkHandler: {activate(){}},
    macOptionClickForcesSelection: true, // Option-drag selects on a Mac, as Shift does elsewhere
    theme: {background: "#12171a", foreground: "#dde3e8"}});
  v.term = t;
  t.registerLinkProvider({provideLinks(y, done){
    const line = t.buffer.active.getLine(y - 1);
    if(!line) return done(undefined);
    const links = [];
    for(const m of line.translateToString(true).matchAll(/https?:\/\/[^\s<>"'`]+/g)){
      const url = m[0].replace(/[.,;:!?)\]}]+$/, "");
      links.push({text: url, range: {start: {x: m.index + 1, y}, end: {x: m.index + url.length, y}},
        activate(){ window.open(url, "_blank", "noopener"); }});
    }
    done(links.length ? links : undefined);
  }});
  t.open(v.screen);
  const enc = new TextEncoder();
  t.onData(d => sendKeys(v, enc.encode(d)));
  t.onBinary(d => sendKeys(v, Uint8Array.from(d, ch => ch.charCodeAt(0) & 255)));
  v.screen.dataset.cols = "80"; v.screen.dataset.rows = "24";
  v.ro = new ResizeObserver(() => fitSoon(v));
  v.ro.observe(v.screen);
  v.stream = api.open(v.node, api.method || "terminal", {name: v.name}, {
    onEvent: c => control(v, c),
    onData: b64 => { try{ t.write(fromB64(b64)); }catch(e){} },
  });
  v.stream.promise.then(res => ended(v, res), err => {
    if(err && (err.code === "session_exited" || err.code === "session_dead")){ finish(v, "Exited", err.message); return; }
    fail(v, (err && err.message) || "the terminal stream failed", err && err.code === "closed");
  });
}
function control(v, c){
  if(!c) return;
  switch(c.kind){
  case "waiting": setStatus(v, "Waiting for the session to go idle…"); break;
  case "attached":
    setStatus(v, "");
    resize(v, c.cols, c.rows); v.input = false; v.term.options.disableStdin = true;
    v.fit.on = false; v.fit.sends = 0; v.screen.dataset.fit = "off"; v.screen.dataset.fitSends = "0"; // a new stream is a new follower
    fitNow(v);
    if(v.stream) v.stream.send({type: "control", control: {kind: "take"}});
    break;
  case "size": resize(v, c.cols, c.rows); break;
  case "input":
    v.input = !!c.on; v.term.options.disableStdin = !c.on;
    if(c.on) setState(v, "live");
    break;
  }
}
function ended(v, res){
  if(res && res.state === "exited"){
    if(res.reason === "tool_exit" && typeof res.exit_code === "number") finish(v, "Exited (code " + res.exit_code + ")");
    else finish(v, "Exited" + (res.reason ? " (" + res.reason + ")" : ""));
    return;
  }
  finish(v, "Detached"); // the stream ended without the tool exiting
  v.screen.dataset.term = "error";
}
function finish(v, text, detail){
  v.input = false;
  if(v.term) v.term.options.disableStdin = true;
  v.stream = null;
  setState(v, "exited");
  setStatus(v, text, detail);
}
function fail(v, msg, lost){
  v.input = false; v.dead = true;
  if(v.term) v.term.options.disableStdin = true;
  v.stream = null;
  setState(v, "error");
  setStatus(v, lost ? "Connection lost" : msg);
}
function destroy(v){
  v.dead = true; v.input = false;
  if(v.stream) v.stream.send({type: "control", control: {kind: "detach"}});
  v.stream = null;
  if(v.term){ try{ v.term.dispose(); }catch(e){} v.term = null; }
  if(v.fitTimer) clearTimeout(v.fitTimer);
  if(v.ro) v.ro.disconnect();
  views.delete(v.sid);
}
function endedView(s){
  const v = {sid: s.id, dead: false, stream: null, term: null};
  v.root = el("div", "tview");
  v.screen = el("div", "term"); v.screen.dataset.term = "exited";
  v.status = el("span", "tstatus", s.reason && s.reason !== "tool_exit" ? "Exited (" + s.reason + ")" : "Exited");
  const bar = el("div", "tbar"); bar.appendChild(v.status);
  v.root.append(bar, v.screen);
  v.static = true;
  return v;
}

// mount gives the element of s's Terminal view, to put in the pane. The same element comes back on every update.
function mount(s, api){
  let v = views.get(s.id);
  const over = s.state === "exited" || s.state === "dead";
  if(v && v.dead && v.screen.dataset.term === "error") { destroy(v); v = null; }
  if(!v){
    v = over ? endedView(s) : create(s, api);
    views.set(s.id, v);
  }
  return v.root;
}
// drop closes the view of sid now: its stream detaches, and a chat session moves back to its harness.
function drop(sid){ const v = views.get(sid); if(v) destroy(v); }
function refocus(sid){ const v = views.get(sid); if(v && v.term && v.input) v.term.focus(); }
function active(node){ const v = [...views.values()].find(x => x.root.contains(node)); return v ? v.sid : null; }

// refit repaints every mounted view and sends the size of its slot at once. The node owns cols and rows of the grid,
// so the grid changes only when its size control comes back.
// With a sid it refits that view alone (a pane attaching).
function refit(sid){
  if(document.querySelector(".gutter.drag")) return; // a held gutter sends once, at pointer-up
  views.forEach(v => { if(sid && v.sid !== sid) return; if(v.term){ try{ v.term.refresh(0, v.term.rows - 1); }catch(e){} fitNow(v); } }); }
// syncSlots tells the host where each native terminal's slot is, and whether an overlay or a zoom animation (held)
// means the host must hide them. It posts only when the message changed.
let slotsHeld = false, slotsSent = "";
function syncSlots(held){
  if(!NATIVE) return;
  slotsHeld = !!held;
  const slots = [], bar = document.querySelector("#asks:not(:empty)"), a = bar && bar.getBoundingClientRect();
  views.forEach(v => {
    if(!v.native) return;
    const r = v.screen.getBoundingClientRect();
    const under = a && r.left < a.right && a.left < r.right && r.top < a.bottom && a.top < r.bottom; // the ask bar hides only the slots it covers
    slots.push({id: v.node + "/" + v.name, x: r.x, y: r.y, width: under ? 0 : r.width, height: under ? 0 : r.height});
  });
  const msg = {type: "terminalSlots", occluded: slotsHeld || !!document.querySelector(OCCLUDERS), slots};
  const j = JSON.stringify(msg);
  if(j === slotsSent) return;
  slotsSent = j;
  webkit.messageHandlers.opHost.postMessage(msg);
}
if(NATIVE){
  let raf = 0;
  const later = () => { if(!raf) raf = requestAnimationFrame(() => { raf = 0; syncSlots(slotsHeld); }); };
  new MutationObserver(later).observe(document.body, {childList: true, subtree: true, attributes: true, attributeFilter: ["hidden", "open", "data-drawer"]});
  later();
}
// fitState reads what the view last told the node, for a view whose slot is detached (a tile).
function fitState(sid){ const v = views.get(sid); return v && v.fit ? {counted: v.fit.on, cols: v.fit.cols, rows: v.fit.rows, sends: v.fit.sends} : null; }
document.addEventListener("visibilitychange", () => views.forEach(v => fitNow(v)));

window.OpTerminal = {mount, drop, refocus, active, refit, fitState, syncSlots};
})();
