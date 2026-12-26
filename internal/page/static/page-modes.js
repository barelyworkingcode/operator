"use strict";
// ---------- modes: Pulse, Workspace, Triage Board and Mesh Map ----------
let MODE = "workspace";
const MODE_SET = new Set(["pulse", "workspace", "triage", "mesh"]);
const TRIAGE_COLS = [
  ["needs", "Needs you"],
  ["busy", "Busy"],
  ["idle", "Idle"],
  ["done", "Completed"],
];
const TRIAGE_DONE_MAX = 20;
const TOPIC_WORD = {"needs-you": "needs you", stalled: "stalled", busy: "busy", idle: "idle", exited: "ended"};
const modeSubs = new Set();
let meshSelected = null;
let meshView = "graph";
let returnMode = null;
let triageView = "needs";

function triageColumn(s) {
  if (!s || isDown(s.node)) return null;
  if (isEnded(s)) return "done";
  if (s.state === "needs-you" || s.state === "stalled" || s.latest_question || (s.questions && s.questions.length)) return "needs";
  if (s.state === "busy") return "busy";
  if (s.state === "idle" || s.state === "running" || s.state === "attached") return "idle";
  return null;
}

function openFromBoard(id) {
  const from = MODE;
  setMode("workspace");
  zoom = "root";
  zprev = null;
  openPane(id);
  if (zoom !== "p:" + id) zoomTo("p:" + id);
  if (from !== "workspace") returnMode = from;
  if (returnMode === "pulse") sumOpen(id);
}

// Zoom out or Back from a session opened on Pulse, Triage or Mesh lands back on that mode.
function backToMode() {
  if (returnMode && zoom === "root") setMode(returnMode);
}

function setMode(m, opts) {
  returnMode = null;
  const next = MODE_SET.has(m) ? m : "workspace";
  if (next !== MODE) countUse("screen." + next);
  MODE = next;
  if (opts && opts.node) meshSelected = opts.node;
  if (next === "workspace") document.documentElement.removeAttribute("data-mode");
  else document.documentElement.dataset.mode = next;
  const nav = document.getElementById("modes");
  if (nav) {
    nav.querySelectorAll("button[data-mode]").forEach(b => {
      b.setAttribute("aria-pressed", String(b.dataset.mode === next));
    });
  }
  const mv = document.getElementById("modeview");
  ws.inert = next !== "workspace";
  if (mv) {
    if (next === "workspace") {
      mv.hidden = true;
      delete mv.dataset.mode;
    } else {
      mv.hidden = false;
      mv.dataset.mode = next;
    }
  }
  if ((next === "mesh" || next === "pulse") && typeof TOP !== "undefined") {
    TOP.refresh().then(() => { if (MODE === next) renderMode(); });
  }
  if (next === "mesh" && meshView === "schedules") loadSchedules();
  renderMode();
  publish("ui:mode");
}

function triageCard(s, chief) {
  const b = el("button", "tcard");
  b.type = "button";
  b.dataset.sid = s.id;
  const role = s.id === chief ? "chief" : (s.lead_of ? "lead" : "worker");
  b.dataset.role = role;
  const st = eff(s);
  const a = ageAt(s);
  const age = a ? agoShort(a.iso) : (s.since ? agoShort(s.since) : "");
  const head = el("div", "tchead");
  head.append(
    el("span", "light " + lightOf(st)),
    el("span", "tctitle", esc(titleOf(s, s.id === chief))),
  );
  if (age) head.appendChild(el("span", "tcage", esc(age)));
  const meta = el("div", "tcmeta", esc(s.node + (s.tool ? " · " + s.tool : "")));
  const q = s.latest_question || (s.questions && s.questions[0]);
  const noteText = q ? q.question : (s.last_line || noteOf(s));
  const note = el("div", "tcnote", esc(noteText || ""));
  b.append(head, meta, note);
  b.addEventListener("click", () => openFromBoard(s.id));
  return b;
}

function triageSwitch(mv, count) {
  const head = el("div", "mghead");
  const sw = el("div", "seg tvsw");
  sw.id = "tview";
  sw.setAttribute("role", "group");
  sw.setAttribute("aria-label", "Triage view");
  [["needs", "Needs you"], ["all", "All work"]].forEach(([v, t]) => {
    const b = el("button", "", esc(t));
    b.type = "button";
    b.dataset.tview = v;
    b.setAttribute("aria-pressed", String(triageView === v));
    if (v === "needs") b.appendChild(el("span", "tvcount", String(count)));
    b.addEventListener("click", () => { triageView = v; renderTriage(mv); });
    sw.appendChild(b);
  });
  head.appendChild(sw);
  return head;
}

function needsRow(i) {
  const b = el("button", "nyitem", esc(i.text));
  b.type = "button";
  b.dataset.kind = i.kind;
  if (i.sid) {
    b.dataset.sid = i.sid;
    b.addEventListener("click", () => openFromBoard(i.sid));
  } else if (i.askId) {
    b.dataset.askId = i.askId;
    b.addEventListener("click", () => showAskCard(i.askId));
  } else {
    b.disabled = true;
  }
  return b;
}

// The Needs you view lists needsYouItems: approvals first, then one group per open topic that holds an item's session, then the rest.
function renderNeedsView(list) {
  treeTopics(chiefId());
  const items = needsYouItems();
  const topics = topicTree().open;
  const asks = [], other = [], byTopic = new Map();
  items.forEach(i => {
    if (i.kind === "ask") { asks.push(i); return; }
    const t = i.sid && topics.find(r => r.members.some(s => s.id === i.sid));
    if (!t) { other.push(i); return; }
    if (!byTopic.has(t)) byTopic.set(t, []);
    byTopic.get(t).push(i);
  });
  const group = (title, rows, mark) => {
    const g = el("section", "nygroup");
    mark(g);
    g.append(el("div", "nyghead", esc(title)), ...rows.map(needsRow));
    list.appendChild(g);
  };
  if (asks.length) group("Approvals", asks, g => { g.dataset.group = "asks"; });
  topics.forEach(t => {
    const rows = byTopic.get(t);
    if (rows) group(t.rec.title || t.rec.id, rows, g => { g.dataset.topic = t.rec.id; });
  });
  if (other.length) group("Other", other, g => { g.dataset.group = "other"; });
  if (!items.length) list.appendChild(el("div", "tempty", "Nothing needs you"));
  return items.length;
}

function renderTriage(mv) {
  if (triageView === "needs") {
    const list = el("div", "nylist");
    const n = renderNeedsView(list);
    mv.replaceChildren(triageSwitch(mv, n), list);
    return;
  }
  const cols = {needs: [], busy: [], idle: [], done: []};
  const chief = chiefId();
  Object.values(S).forEach(s => {
    const c = triageColumn(s);
    if (c) cols[c].push(s);
  });
  const liveSort = (a, b) => (ORDER[a.state] - ORDER[b.state]) || ((b.id === chief) - (a.id === chief)) || String(a.id).localeCompare(String(b.id));
  cols.needs.sort(liveSort);
  cols.busy.sort(liveSort);
  cols.idle.sort(liveSort);
  const sinceMs = s => Date.parse(s.since) || (ageAt(s) ? ageAt(s).ms : 0);
  cols.done.sort((a, b) => sinceMs(b) - sinceMs(a));

  const board = el("div", "tboard");
  TRIAGE_COLS.forEach(([key, label]) => {
    const col = el("div", "tcol");
    col.dataset.col = key;
    const list = cols[key];
    const head = el("div", "tcolhead");
    head.append(el("span", "tcoltitle", esc(label)), el("span", "tcolcount", String(list.length)));
    col.appendChild(head);
    const body = el("div", "tcolbody");
    const shown = key === "done" ? list.slice(0, TRIAGE_DONE_MAX) : list;
    shown.forEach(s => body.appendChild(triageCard(s, chief)));
    if (key === "done" && list.length > TRIAGE_DONE_MAX) {
      body.appendChild(el("div", "tmore", `${list.length - TRIAGE_DONE_MAX} more`));
    }
    if (!list.length) body.appendChild(el("div", "tempty", "None"));
    col.appendChild(body);
    board.appendChild(col);
  });
  mv.replaceChildren(triageSwitch(mv, needsYouItems().length), board);
}

function liveSessionsOf(nodeName, chief) {
  return Object.values(S)
    .filter(s => s.node === nodeName && !isEnded(s))
    .sort((a, b) => ((b.id === chief) - (a.id === chief)) || (ORDER[a.state] - ORDER[b.state]) || String(a.id).localeCompare(String(b.id)));
}

function renderMeshInspector(insp, chief) {
  insp.replaceChildren();
  const n = meshSelected ? NODES.find(x => x.name === meshSelected) : null;
  if (!n) {
    insp.appendChild(el("div", "tempty", "Select a node to inspect."));
    return;
  }
  const live = liveSessionsOf(n.name, chief);
  const head = el("div", "mihead");
  head.append(
    el("span", "light " + (n.online ? "idle" : "exited")),
    el("span", "miname", esc(n.name)),
  );
  insp.appendChild(head);
  const meta = el("dl", "mimeta");
  const addRow = (k, v) => { meta.append(el("dt", null, esc(k)), el("dd", null, esc(v))); };
  addRow("Kind", kindOf(n) || "node");
  addRow("Status", n.online ? "online" : "offline");
  addRow("Live sessions", String(live.length));
  if (n.parent) addRow("Parent", n.parent);
  insp.appendChild(meta);

  insp.appendChild(el("div", "misec", "Topics"));
  const topics = typeof topicTree === "function"
    ? topicTree().open.filter(t => t.members.some(s => s.node === n.name))
    : [];
  const tlist = el("div", "mtopics");
  if (!topics.length) {
    tlist.appendChild(el("div", "tempty", "No open topics"));
  } else {
    topics.forEach(t => {
      const row = el("div", "mtopic");
      row.dataset.topic = t.rec.id;
      row.append(
        el("span", "light " + lightOf(t.light)),
        el("span", "mttitle", esc(t.rec.title || t.rec.id)),
        el("span", "mtstate", esc(TOPIC_WORD[t.light] || t.light)),
      );
      tlist.appendChild(row);
    });
  }
  insp.appendChild(tlist);
}

// This node's schedules: read when the view opens and after a delete; a redraw from the store reads only this cache.
const SCHED = {ready: false, ls: [], err: "", open: null, confirm: null, runs: {}};

function schedRedraw() { if (MODE === "mesh" && meshView === "schedules") renderMode(); }

async function loadSchedules() {
  try {
    const r = await call(LOCAL, "schedule.ls", {});
    SCHED.ls = r && Array.isArray(r.schedules) ? r.schedules : [];
    SCHED.err = "";
    SCHED.ready = true;
  } catch (e) {
    SCHED.err = (e && e.message) || "failed";
  }
  if (SCHED.open && !SCHED.ls.some(s => s.name === SCHED.open)) SCHED.open = null;
  schedRedraw();
}

async function loadRuns(name) {
  delete SCHED.runs[name];
  try {
    const r = await call(LOCAL, "schedule.ls", {name});
    SCHED.runs[name] = r && Array.isArray(r.runs) ? r.runs : [];
  } catch (e) {
    SCHED.runs[name] = (e && e.message) || "failed";
  }
  schedRedraw();
}

async function removeSchedule(name) {
  try {
    await call(LOCAL, "schedule.rm", {name});
  } catch (e) {
    toast((e && e.message) || "failed");
    SCHED.confirm = null;
    schedRedraw();
    return;
  }
  SCHED.confirm = null;
  await loadSchedules();
}

function schedTime(iso) { const t = Date.parse(iso); return t ? new Date(t).toLocaleString() : ""; }

function schedTarget(s) {
  if (s.script) return s.script;
  return (s.prompt || "") + " → " + (s.project || "chief");
}

function renderSchedules() {
  const list = el("div", "msched");
  if (SCHED.ready) list.dataset.sready = "1";
  if (SCHED.err && !SCHED.ready) {
    list.appendChild(mk("div", "tempty", SCHED.err));
    return list;
  }
  if (!SCHED.ready) {
    list.appendChild(mk("div", "tempty", "Loading schedules…"));
    return list;
  }
  if (!SCHED.ls.length) list.appendChild(mk("div", "tempty", "No schedules"));
  SCHED.ls.forEach(s => {
    const row = el("div", "mtile msrow");
    row.dataset.schedule = s.name;
    row.tabIndex = 0;
    row.setAttribute("aria-expanded", String(SCHED.open === s.name));
    const head = el("div", "mthead");
    head.append(el("span", "light " + (s.running ? "busy" : "idle")), mk("span", "mtname", s.name));
    if (s.running) head.appendChild(mk("span", "mtkind", "running"));
    const acts = el("div", "msacts");
    const btn = (act, text) => {
      const b = mk("button", "", text);
      b.type = "button";
      b.dataset.act = act;
      return b;
    };
    if (SCHED.confirm === s.name) {
      const yes = btn("sched-rm-confirm", "Confirm"), no = btn("sched-rm-cancel", "Cancel");
      yes.addEventListener("click", ev => { ev.stopPropagation(); removeSchedule(s.name); });
      no.addEventListener("click", ev => { ev.stopPropagation(); SCHED.confirm = null; schedRedraw(); });
      acts.append(yes, no);
    } else {
      const del = btn("sched-rm", "Delete");
      del.addEventListener("click", ev => { ev.stopPropagation(); SCHED.confirm = s.name; schedRedraw(); });
      acts.appendChild(del);
    }
    head.appendChild(acts);
    row.appendChild(head);
    const meta = el("dl", "mimeta");
    const add = (k, v) => { meta.append(mk("dt", null, k), mk("dd", null, v)); };
    add("Cron", s.cron + " " + (s.tz || "local"));
    add("Target", schedTarget(s));
    add("Next", schedTime(s.next_run));
    add("Last", s.last_run ? schedTime(s.last_run.started_at) + " " + s.last_run.result : "never");
    row.appendChild(meta);
    if (SCHED.open === s.name) row.appendChild(scheduleDetail(s));
    const toggle = () => {
      SCHED.open = SCHED.open === s.name ? null : s.name;
      if (SCHED.open) loadRuns(s.name);
      schedRedraw();
    };
    row.addEventListener("click", toggle);
    row.addEventListener("keydown", ev => { if (ev.target === row && (ev.key === "Enter" || ev.key === " ")) { ev.preventDefault(); toggle(); } });
    list.appendChild(row);
  });
  return list;
}

function scheduleDetail(s) {
  const d = el("div", "msdetail");
  d.dataset.name = s.name;
  const meta = el("dl", "mimeta");
  const add = (k, v) => { if (v) meta.append(mk("dt", null, k), mk("dd", null, v)); };
  add("Script", s.script);
  add("Prompt", s.prompt);
  add("Project", s.project);
  add("Tool", s.tool);
  add("Model", s.model);
  add("Effort", s.effort);
  d.appendChild(meta);
  const runs = SCHED.runs[s.name];
  if (runs === undefined) return d;
  d.dataset.runsReady = "1";
  if (typeof runs === "string" || !runs.length) {
    d.appendChild(mk("div", "tempty", typeof runs === "string" ? runs : "No runs yet"));
    return d;
  }
  runs.forEach(r => {
    const secs = Math.max(0, Math.round((Date.parse(r.ended_at) - Date.parse(r.started_at)) / 1000)) || 0;
    const parts = ["#" + r.id, schedTime(r.started_at), r.result, secs + "s"];
    if (r.exit_code != null) parts.push("exit " + r.exit_code);
    if (r.session) parts.push("session " + r.session);
    if (r.error) parts.push("error: " + r.error);
    const line = mk("div", "msrun", parts.join("  "));
    line.dataset.run = String(r.id);
    d.appendChild(line);
  });
  return d;
}

function renderMesh(mv) {
  const chief = chiefId();
  const nestedIn = n => { const h = n.parent && NODES.find(x => x.name === n.parent); return !!h && h.online; };
  if (meshSelected && !NODES.some(n => n.name === meshSelected)) meshSelected = null;

  const head = el("div", "mghead");
  const sw = el("div", "seg mview");
  sw.setAttribute("role", "group");
  sw.setAttribute("aria-label", "Mesh view");
  [["graph", "Graph"], ["grid", "Grid"], ["schedules", "Schedules"]].forEach(([v, t]) => {
    const b = el("button", "", t);
    b.type = "button";
    b.dataset.mview = v;
    b.setAttribute("aria-pressed", String(meshView === v));
    b.addEventListener("click", () => {
      meshView = v;
      if (v === "schedules") loadSchedules();
      renderMesh(mv);
    });
    sw.appendChild(b);
  });
  head.appendChild(sw);
  if (meshView === "schedules") {
    mv.replaceChildren(head, renderSchedules());
    return;
  }
  const wrap = el("div", "mwrap");
  const grid = el("div", meshView === "graph" ? "mgraph" : "mgrid");
  const insp = el("aside", "minsp");
  insp.id = "meshInspector";

  function buildTile(n, nested) {
    const tile = el("div", "mtile" + (nested ? " nested" : ""));
    tile.dataset.node = n.name;
    tile.tabIndex = 0;
    tile.setAttribute("aria-selected", String(meshSelected === n.name));
    const live = liveSessionsOf(n.name, chief);
    const head = el("div", "mthead");
    head.append(
      el("span", "light " + (n.online ? "idle" : "exited")),
      el("span", "mtname", esc(n.name)),
    );
    const k = kindOf(n);
    if (k) head.appendChild(el("span", "mtkind", esc(k)));
    head.appendChild(el("span", "mtcnt", String(live.length)));
    tile.appendChild(head);

    if (live.length) {
      const chips = el("div", "mchips");
      live.forEach(s => {
        const chip = el("button", "mchip");
        chip.type = "button";
        chip.dataset.sid = s.id;
        chip.append(
          el("span", "light " + lightOf(eff(s))),
          el("span", "mclabel", esc(titleOf(s, s.id === chief))),
        );
        chip.addEventListener("click", ev => { ev.stopPropagation(); openFromBoard(s.id); });
        chips.appendChild(chip);
      });
      tile.appendChild(chips);
    }

    const kids = NODES.filter(c => c.parent === n.name && nestedIn(c));
    if (kids.length) {
      const kbox = el("div", "mkids");
      kids.forEach(c => kbox.appendChild(buildTile(c, true)));
      tile.appendChild(kbox);
    }

    const select = ev => {
      ev.stopPropagation();
      meshSelected = n.name;
      renderMesh(mv);
    };
    tile.addEventListener("click", select);
    tile.addEventListener("keydown", ev => { if (ev.key === "Enter" || ev.key === " ") { ev.preventDefault(); select(ev); } });
    return tile;
  }

  if (!NODES.length) grid.appendChild(el("div", "tempty", "Loading nodes…"));
  else if (meshView === "graph") {
    renderMeshGraph(grid, {chief, selected: meshSelected, head,
      onSelect: name => { meshSelected = name; renderMesh(mv); }, onOpen: openFromBoard});
  } else NODES.filter(n => !nestedIn(n)).forEach(n => grid.appendChild(buildTile(n, false)));
  renderMeshInspector(insp, chief);
  wrap.append(grid, insp);
  mv.replaceChildren(head, wrap);
}

function renderMode() {
  const mv = document.getElementById("modeview");
  if (!mv || MODE === "workspace") return;
  if (MODE === "pulse") renderPulse(mv);
  else if (MODE === "triage") renderTriage(mv);
  else if (MODE === "mesh") renderMesh(mv);
}

function watchModeStore() {
  const redraw = () => { if (MODE !== "workspace") renderMode(); };
  Object.keys(S).forEach(id => {
    const t = "sess:" + id;
    const spark = () => {
      if (MODE === "mesh" && meshView === "graph") meshGraphSpark(id);
      redraw();
    };
    if (!modeSubs.has(t)) { modeSubs.add(t); subscribe(t, spark); }
  });
  NODES.forEach(n => {
    const t = "reach:" + n.name;
    if (!modeSubs.has(t)) { modeSubs.add(t); subscribe(t, redraw); }
  });
}

(function initModes() {
  const nav = document.getElementById("modes");
  if (nav) {
    nav.addEventListener("click", ev => {
      const b = ev.target.closest("button[data-mode]");
      if (b) setMode(b.dataset.mode);
    });
  }
  const redraw = () => { watchModeStore(); if (MODE !== "workspace") renderMode(); };
  subscribe("sessions", redraw);
  subscribe("nodes", redraw);
  subscribe("ui:mode", () => { if (MODE !== "workspace") renderMode(); });
  subscribe("needs", () => { if (MODE === "triage") renderMode(); });
  subscribe("ui:nodes", () => { if (MODE === "triage" && triageView === "needs") renderMode(); });
  watchModeStore();
})();

// ---------- quickjump: Ctrl+K / Cmd+K ----------
let qjDlg = null, qjInput = null, qjList = null, qjRows = [];

function quickJumpItems() {
  const chief = chiefId();
  const rows = [
    {kind: "mode", label: "Workspace", go: () => setMode("workspace")},
    {kind: "mode", label: "Triage Board", go: () => setMode("triage")},
    {kind: "mode", label: "Mesh Map", go: () => setMode("mesh")},
    {kind: "action", label: "Quick Capture", go: openCapture},
  ];
  NODES.forEach(n => {
    rows.push({kind: "node", label: n.name, meta: n.online ? (kindOf(n) || "online") : "offline", go: () => setMode("mesh", {node: n.name})});
  });
  Object.values(S)
    .sort((a, b) => (isEnded(a) - isEnded(b)) || (ORDER[a.state] - ORDER[b.state]) || ((b.id === chief) - (a.id === chief)) || String(a.id).localeCompare(String(b.id)))
    .forEach(s => {
      rows.push({kind: "session", label: titleOf(s, s.id === chief) + " · " + s.node, meta: stateLabel(eff(s)), go: () => openFromBoard(s.id)});
    });
  return rows;
}

function runQuickJump(item) {
  if (!item) return;
  if (qjDlg && qjDlg.open) qjDlg.close();
  item.go();
}

function renderQuickJump() {
  if (!qjList) return;
  const q = (qjInput.value || "").trim().toLowerCase();
  qjRows = quickJumpItems().filter(r => !q || r.label.toLowerCase().includes(q));
  qjList.replaceChildren();
  if (!qjRows.length) {
    qjList.appendChild(el("div", "tempty", "No matches"));
    return;
  }
  qjRows.forEach(item => {
    const b = el("button", "qjrow");
    b.type = "button";
    b.dataset.kind = item.kind;
    b.append(
      el("span", "qjkind", esc(item.kind)),
      el("span", "qjlabel", esc(item.label)),
    );
    if (item.meta) b.appendChild(el("span", "qjmeta", esc(item.meta)));
    b.addEventListener("click", () => runQuickJump(item));
    qjList.appendChild(b);
  });
}

function openQuickJump() {
  if (!qjDlg) {
    qjDlg = el("dialog", "qjump");
    qjDlg.id = "quickJump";
    qjDlg.setAttribute("aria-label", "Quick Jump");
    qjInput = el("input", "qjinput");
    qjInput.type = "search";
    qjInput.placeholder = "Jump to session, node or mode…";
    qjInput.setAttribute("aria-label", "Quick Jump");
    qjList = el("div", "qjlist");
    qjDlg.append(qjInput, qjList);
    qjInput.addEventListener("input", renderQuickJump);
    qjInput.addEventListener("keydown", ev => {
      if (ev.key === "Enter") { ev.preventDefault(); runQuickJump(qjRows[0]); }
    });
    qjDlg.addEventListener("click", ev => { if (ev.target === qjDlg) qjDlg.close(); });
    document.body.appendChild(qjDlg);
  }
  if (qjDlg.open) { qjDlg.close(); return; }
  countUse("search");
  qjInput.value = "";
  renderQuickJump();
  qjDlg.showModal();
  qjInput.focus();
}

addEventListener("keydown", ev => {
  if (ev.defaultPrevented || ev.isComposing || ev.keyCode === 229) return;
  if (ev.altKey || ev.shiftKey) return;
  if (!(ev.metaKey || ev.ctrlKey) || String(ev.key).toLowerCase() !== "k") return;
  if (ev.ctrlKey && !ev.metaKey) {
    if (document.activeElement && document.activeElement.closest("#ws .term[data-term=live]")) return;
    if (typeof stepKeys !== "undefined" && Object.values(stepKeys).includes("k")) return;
  }
  ev.preventDefault();
  openQuickJump();
});

// ---------- capture: Quick Capture, a text line to the chief's chosen inbox ----------
const CAPTURE_KEY = "op-page-capture";  // localStorage: {"<chief id>": "<inbox session id>"}
let capDlg = null;
const capLive = s => !!s && !s.terminal && !s.gone && !isEnded(s) && !isDown(s.node);
const capStore = () => lsGet(CAPTURE_KEY, null) || {};

function paintCapture(note) {
  const dest = S[capStore()[chiefId() || ""]];
  const pick = !capLive(dest);
  capDlg.dataset.state = pick ? "pick" : "write";
  capDlg.querySelector(".capnote").textContent = pick && dest && note ? titleOf(dest, dest.id === chiefId()) + " has ended. Pick another inbox." : "";
  capDlg.querySelector("[data-dest]").textContent = pick ? "" : "To: " + titleOf(dest, dest.id === chiefId());
  const list = capDlg.querySelector(".qjlist");
  list.replaceChildren();
  if (!pick) return;
  Object.values(S).filter(capLive).forEach(s => {
    const b = el("button", "qjrow");
    b.type = "button"; b.dataset.sid = s.id;
    b.append(el("span", "qjlabel", esc(titleOf(s, s.id === chiefId()) + " · " + s.node)));
    b.addEventListener("click", () => {
      lsSet(CAPTURE_KEY, Object.assign(capStore(), {[chiefId() || ""]: s.id}));
      paintCapture(false);
      capDlg.querySelector("textarea").focus();
    });
    list.appendChild(b);
  });
}

function openCapture() {
  countUse("capture");
  if (!capDlg) {
    capDlg = el("dialog", "qjump qcap");
    capDlg.id = "quickCapture";
    capDlg.setAttribute("aria-label", "Quick Capture");
    const ta = el("textarea", "qjinput");
    ta.name = "capture"; ta.rows = 3; ta.placeholder = "Capture a thought…";
    const go = el("button", "btn", "Send");
    go.type = "button"; go.dataset.act = "capture-send";
    go.addEventListener("click", () => {
      const dest = S[capStore()[chiefId() || ""]], text = ta.value.trim();
      if (!capLive(dest)) { paintCapture(true); return; }
      if (!text) return;
      startSend(dest, text, [], true);
      ta.value = "";
      capDlg.close();
    });
    const dest = el("div", "qjmeta");
    dest.dataset.dest = "";
    capDlg.append(el("div", "capnote"), dest, ta, go, el("div", "qjlist"));
    capDlg.addEventListener("click", ev => { if (ev.target === capDlg) capDlg.close(); });
    document.body.appendChild(capDlg);
  }
  paintCapture(true);
  capDlg.showModal();
  if (capDlg.dataset.state === "write") capDlg.querySelector("textarea").focus();
}
