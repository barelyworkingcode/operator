"use strict";
// ---------- Mesh Graph: nodes, live sessions and open topics as one SVG ----------
const MG_NS = "http://www.w3.org/2000/svg";
const MG_PULSE_MS = 2400, MG_SPARK_MS = 900;
const MG_GLYPH = {chief: "◆", lead: "▲", worker: "●"};
let mgSparks = [];          // {sid, t0}: drawn by each render until MG_SPARK_MS old
let mgPin = null, mgHover = null;

function mgEl(tag, cls, attrs) {
  const e = document.createElementNS(MG_NS, tag);
  if (cls) e.setAttribute("class", cls);
  if (attrs) Object.entries(attrs).forEach(([k, v]) => e.setAttribute(k, String(v)));
  return e;
}

function meshGraphSpark(sid) {
  if (opPrefs.reduceMotion()) return;
  mgSparks.push({sid, t0: performance.now()});
}

function mgRole(s, chief) { return s.id === chief ? "chief" : (s.lead_of ? "lead" : "worker"); }

function mgNodeState(n, live) {
  if (!n.online) return "offline";
  if (live.some(s => triageColumn(s) === "needs")) return "needs-you";
  if (live.some(s => s.state === "busy")) return "busy";
  return "idle";
}

// Positions are a pure function of NODES and S, so a redraw puts everything where it was.
function mgLayout(chief, W, H) {
  const cx = W / 2, cy = H / 2;
  const rx = W * 0.34, ry = H * 0.31;
  const nodes = [...NODES].sort((a, b) => a.name.localeCompare(b.name));
  const nestedIn = n => { const h = n.parent && nodes.find(x => x.name === n.parent); return !!h && h.online && h !== n; };
  const hub = nodes.find(n => kindOf(n) === "local") || nodes.find(n => n.online) || nodes[0];
  const pos = new Map();
  if (hub) pos.set(hub.name, {x: cx, y: cy, a: -Math.PI / 2, hub: true});
  const ring = nodes.filter(n => n !== hub && !nestedIn(n));
  ring.forEach((n, i) => {
    const a = -Math.PI / 2 + (i + (hub ? 0.5 : 0)) * 2 * Math.PI / Math.max(ring.length, 1);
    pos.set(n.name, {x: cx + rx * Math.cos(a), y: cy + ry * Math.sin(a), a});
  });
  let left = nodes.filter(n => !pos.has(n.name));
  for (let pass = 0; left.length && pass < 4; pass++) {
    nodes.filter(p => pos.has(p.name)).forEach(p => {
      const kids = left.filter(c => c.parent === p.name);
      const pp = pos.get(p.name);
      kids.forEach((c, k) => {
        const a = pp.hub ? -Math.PI / 2 + k * 2 * Math.PI / kids.length : pp.a + (k - (kids.length - 1) / 2) * 0.55;
        const d = pp.hub ? 130 : 105;
        pos.set(c.name, {x: pp.x + d * Math.cos(a), y: pp.y + d * Math.sin(a), a, parent: p.name});
      });
    });
    left = left.filter(n => !pos.has(n.name));
  }
  left.forEach((n, i) => pos.set(n.name, {x: 60 + i * 70, y: H - 40, a: Math.PI / 2}));
  pos.forEach(p => { p.x = Math.min(W - 48, Math.max(48, p.x)); p.y = Math.min(H - 56, Math.max(40, p.y)); });

  const orbs = new Map();
  nodes.forEach(n => {
    const p = pos.get(n.name);
    const live = liveSessionsOf(n.name, chief);
    p.live = live;
    p.r = p.hub ? 30 : (p.parent ? 20 : 24);
    p.orbit = p.r + 22;
    live.forEach((s, i) => {
      const a = -Math.PI / 2 + i * 2 * Math.PI / live.length;
      orbs.set(s.id, {x: p.x + p.orbit * Math.cos(a), y: p.y + p.orbit * Math.sin(a), s});
    });
  });
  return {pos, orbs, hub, cx, cy};
}

function mgArc(a, b, cx, cy) {
  const mx = (a.x + b.x) / 2, my = (a.y + b.y) / 2, dx = b.x - a.x, dy = b.y - a.y;
  const len = Math.hypot(dx, dy) || 1;
  let nx = -dy / len, ny = dx / len;
  if ((cx - mx) * nx + (cy - my) * ny < 0) { nx = -nx; ny = -ny; }
  const bow = Math.max(24, len * 0.28);
  return `M${a.x.toFixed(1)} ${a.y.toFixed(1)} Q${(mx + nx * bow).toFixed(1)} ${(my + ny * bow).toFixed(1)} ${b.x.toFixed(1)} ${b.y.toFixed(1)}`;
}

function mgActivate(g, fn) {
  g.setAttribute("role", "button");
  g.setAttribute("tabindex", "0");
  g.addEventListener("click", ev => { ev.stopPropagation(); fn(); });
  g.addEventListener("keydown", ev => { if (ev.key === "Enter" || ev.key === " ") { ev.preventDefault(); ev.stopPropagation(); fn(); } });
}

function mgSvg(ctx, open) {
  const narrow = isNarrow();
  const W = narrow ? 600 : 1000, H = narrow ? 460 : 640;
  const L = mgLayout(ctx.chief, W, H);
  const now = performance.now();
  mgSparks = mgSparks.filter(k => now - k.t0 < MG_SPARK_MS);
  const lit = mgHover || mgPin;
  const svg = mgEl("svg", null, {id: "meshGraph", viewBox: `0 0 ${W} ${H}`, preserveAspectRatio: "xMidYMid meet", role: "group", "aria-label": "Mesh graph"});
  svg.style.setProperty("--mg-phase", `-${Math.round(now % MG_PULSE_MS)}ms`);
  if (lit) svg.setAttribute("data-hot", lit);
  const links = mgEl("g", "mglinks"), arcs = mgEl("g", "mgarcs"), nodesG = mgEl("g", "mgnodes"), orbsG = mgEl("g", "mgorbs"), sparks = mgEl("g", "mgsparks");

  L.pos.forEach((p, name) => {
    if (p.hub) return;
    const from = p.parent ? L.pos.get(p.parent) : (L.hub && L.pos.get(L.hub.name));
    if (!from) return;
    const n = NODES.find(x => x.name === name);
    links.appendChild(mgEl("line", "mglink" + (p.parent ? " tether" : "") + (n && n.online ? "" : " off"), {x1: from.x, y1: from.y, x2: p.x, y2: p.y}));
  });

  NODES.forEach(n => {
    const p = L.pos.get(n.name);
    const state = mgNodeState(n, p.live);
    const g = mgEl("g", "mgnode", {transform: `translate(${p.x.toFixed(1)} ${p.y.toFixed(1)})`, "data-node": n.name, "data-state": state,
      "aria-label": `${n.name}, ${state}, ${p.live.length} live`, "aria-selected": String(ctx.selected === n.name)});
    if (p.hub) g.setAttribute("data-hub", "");
    if (p.live.length) g.appendChild(mgEl("circle", "mgorbit", {r: p.orbit}));
    g.appendChild(mgEl("circle", "mghalo", {r: p.r + 7}));
    if (state === "busy" || state === "needs-you") g.appendChild(mgEl("circle", "mgpulse", {r: p.r + 7}));
    g.appendChild(mgEl("circle", "mgdisc", {r: p.r}));
    const cnt = mgEl("text", "mgcount", {y: 1});
    cnt.textContent = String(p.live.length);
    const label = mgEl("text", "mglabel", {y: p.live.length ? p.orbit + 28 : p.r + 18});
    label.textContent = n.name.length > 18 ? n.name.slice(0, 17) + "…" : n.name;
    const kind = kindOf(n);
    const tip = mgEl("title");
    tip.textContent = n.name + (kind ? " · " + kind : "") + " · " + (n.online ? "online" : "offline");
    g.append(tip, cnt, label);
    mgActivate(g, () => ctx.onSelect(n.name));
    nodesG.appendChild(g);
  });

  L.orbs.forEach((o, sid) => {
    const s = o.s, role = mgRole(s, ctx.chief);
    const g = mgEl("g", "mgorb", {transform: `translate(${o.x.toFixed(1)} ${o.y.toFixed(1)})`, "data-sid": sid, "data-role": role, "data-light": lightOf(eff(s))});
    const tip = mgEl("title");
    const title = titleOf(s, s.id === ctx.chief);
    tip.textContent = title + (s.last_line ? " — " + s.last_line : "");
    g.setAttribute("aria-label", title);
    g.append(tip, mgEl("circle", "mgorbbg", {r: 11}));
    const glyph = mgEl("text", "mgglyph", {y: 1});
    glyph.textContent = MG_GLYPH[role];
    g.appendChild(glyph);
    mgActivate(g, () => ctx.onOpen(sid));
    orbsG.appendChild(g);
  });

  const t = lit && open.find(x => x.rec.id === lit);
  if (t) {
    const lead = t.members.find(s => s.lead_of === t.rec.id);
    const ms = (lead ? [lead, ...t.members.filter(s => s !== lead)] : t.members).filter(s => L.orbs.has(s.id));
    ms.forEach(s => orbsG.querySelector(`[data-sid="${CSS.escape(s.id)}"]`).classList.add("hot"));
    for (let i = 1; i < ms.length; i++) {
      arcs.appendChild(mgEl("path", "mgarc hot", {d: mgArc(L.orbs.get(ms[i - 1].id), L.orbs.get(ms[i].id), L.cx, L.cy), "data-topic": t.rec.id}));
    }
  }

  const hp = L.hub && L.pos.get(L.hub.name);
  if (hp) mgSparks.forEach(k => {
    const o = L.orbs.get(k.sid);
    if (!o) return;
    const c = mgEl("circle", "mgspark", {cx: hp.x, cy: hp.y, r: 4});
    c.style.setProperty("--dx", `${(o.x - hp.x).toFixed(1)}px`);
    c.style.setProperty("--dy", `${(o.y - hp.y).toFixed(1)}px`);
    c.style.animationDelay = `-${Math.round(now - k.t0)}ms`;
    sparks.appendChild(c);
  });

  svg.append(links, arcs, sparks, nodesG, orbsG);
  return svg;
}

// Draws the Graph view into host and its topic pills into ctx.head.
// ctx: {chief, selected, head, onSelect(nodeName), onOpen(sessionId)}
function renderMeshGraph(host, ctx) {
  const open = typeof topicTree === "function" ? topicTree().open : [];
  if (mgPin && !open.some(t => t.rec.id === mgPin)) mgPin = null;
  if (mgHover && !open.some(t => t.rec.id === mgHover)) mgHover = null;
  const pills = [];
  const redraw = () => {
    pills.forEach(b => {
      b.setAttribute("aria-pressed", String(b.dataset.topic === mgPin));
      b.classList.toggle("hot", b.dataset.topic === (mgHover || mgPin));
    });
    host.replaceChildren(mgSvg(ctx, open));
  };
  if (ctx.head && open.length) {
    const strip = el("div", "mgtopics");
    strip.setAttribute("role", "group");
    strip.setAttribute("aria-label", "Open topics");
    open.forEach(t => {
      const b = el("button", "mgtopic");
      b.type = "button";
      b.dataset.topic = t.rec.id;
      b.append(el("span", "light " + lightOf(t.light)), el("span", "mgttitle", esc(t.rec.title || t.rec.id)));
      b.addEventListener("click", () => { mgPin = mgPin === t.rec.id ? null : t.rec.id; redraw(); });
      b.addEventListener("pointerenter", ev => { if (ev.pointerType === "mouse") { mgHover = t.rec.id; redraw(); } });
      b.addEventListener("pointerleave", ev => { if (ev.pointerType === "mouse" && mgHover === t.rec.id) { mgHover = null; redraw(); } });
      pills.push(b);
      strip.appendChild(b);
    });
    ctx.head.appendChild(strip);
  }
  redraw();
}
