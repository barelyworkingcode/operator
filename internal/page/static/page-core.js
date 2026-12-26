"use strict";
// ---------- state: what ps, nodes and transcript return ----------
const LOCAL = "local";
const SAVE_KEY = "op-page-open";
const PAGE = 200;
let NODES = [];           // from `nodes`
let MOCKUPS = [];         // from `mockups`: {id, slug, title, url}
let FILES = [];            // from `files`: {id, host, path, name, size, url}
let S = {};               // "node/name" -> ps row plus id, node
let T = {};               // id -> {entries, first, last, total, err, pending, early}
const REFS = {urls:{}, chief:"", rev:0};  // issue address templates by project, {number} for the issue
const issueHref = (tpl,n) => tpl.replace("{number}",n);
const ACTIONS = new Set(["send","slash","answer","stop","resume","clear","start","rename","project.put"]);
let ns=null;              // the project popup: {node,state,tools,home,start,tool,dir,err,seq,projects,pick,sel,q,np,local,ui}
let nsSeq=0;
const DRAFT_KEY = "op-page-drafts";  // localStorage: {"<pane id>": "<text typed and not yet sent>"}
const drafts = Object.fromEntries(Object.entries(lsGet(DRAFT_KEY,null)||{}).filter(([,v])=>typeof v==="string"));  // pane id -> text typed and not yet sent
const draftMine = Object.assign({}, drafts);  // pane id -> what this tab last stored; a send clears the stored draft only while it is still that
const asking = {};        // pane id -> true while "Answer differently" is open
let renaming = null;     // {id, text, err} while a pane header title is being edited
const busyAct = {};       // pane id -> true while an action is in flight
const PEND = {};          // pane id -> [P] in send order; memory only
const SEND_WAIT_MS = 30000;
const UNSENT_KEY = "op-page-unsent";   // sessionStorage: {"<pane id>": [{"text": "...", "images": 0}]}
const unsentNote = {};    // pane id -> true after a restore (or "images" when the record had images), until the next send in that pane
const psSeen = {};        // node -> ps answers read so far
let pendKey = 0;
let armed = null;         // {id, timer}: stop was tapped once
const REC_TEXT = "Go with your recommendation.";
const loaded = {};        // node -> ps answered once
const unreach = {};       // node -> true while it does not answer
const streams = {};       // node -> a token while its changes (or, on a legacy node, events) stream runs
const legacy = {};        // node -> true when it has no changes method and the page follows events
let nodesLive = false;    // true while the nodes follow stream runs
// The Mac host (version 3) opens a session in a window of its own; version 4 also a mockup or file preview. SOLO is that
// session path or preview id ("mockup:<id>", "file:<id>"), shown alone and never saved as the open list.
const HOST3 = !!(window.opHost && window.opHost.version >= 3 && window.webkit && webkit.messageHandlers.opHost);
const HOST4 = HOST3 && window.opHost.version >= 4;
const PREVIEW_ID = /^(mockup|file):[A-Za-z0-9_-]{1,64}$/;
const SOLO = HOST3 && typeof window.opHost.solo === "string" && (window.opHost.solo.includes("/") || PREVIEW_ID.test(window.opHost.solo)) ? window.opHost.solo : "";
let open = SOLO.includes("/") ? [SOLO] : SOLO ? [] : load() || [];
const AWAY = new Set();   // preview pane ids torn off into a host window; they leave this workspace until the host returns them
// a native host keeps the zoomed pane in localStorage, so a remount of its web view lands on the same session; the stored
// id waits for every online node's first ps (a pinned chief joins the tree only then), then falls back to the overview
const ZOOM_KEY = window.opHost && !SOLO ? "op-page-zoom" : "";
let zoomWant = ZOOM_KEY ? lsGet(ZOOM_KEY,"",true) : "";
let zoom = "root";

function roleOf(s){ return s.lead_of ? "lead" : s.role==="chief" ? "chief" : "worker"; }
function msgRole(m,s){
  if(m.kind!=="user") return roleOf(s);
  if(m.role!=="chief" && m.role!=="worker") return "";
  const sender=Object.values(S).find(x=>x.name===m.from);
  return sender && sender.lead_of ? "lead" : m.role;
}
function stampRole(el,role){
  if(role) el.dataset.role=role;
  else delete el.dataset.role;
}

function lsGet(k,def,raw){ try{ const s=localStorage.getItem(k); return s===null ? def : raw ? s : JSON.parse(s); }catch(e){ return def; } }
function lsSet(k,v,raw){ try{ if(v==null) localStorage.removeItem(k); else localStorage.setItem(k,raw?String(v):JSON.stringify(v)); return true; }catch(e){ return false; } }
// one key read and written, so another tab's drafts stay
function draftSave(id,sent){
  const o=lsGet(DRAFT_KEY,null), d=o && typeof o==="object" ? o : {};
  if(sent){ if(d[id]!==draftMine[id]) return; delete d[id]; } // another tab's newer draft stays
  else if(drafts[id]) d[id]=drafts[id]; else delete d[id];
  if(lsSet(DRAFT_KEY,Object.keys(d).length ? d : null)) draftMine[id]=d[id]; }
function load(){ const v=lsGet(SAVE_KEY); return Array.isArray(v)?v.filter(x=>typeof x==="string"&&x.includes("/")):null; }
function save(){ if(!SOLO) lsSet(SAVE_KEY,open); }

// ---------- websocket: the WebSocket client ----------
let sock=null, gen=0, nextId=0, pending=new Map(), delay=1000, retryTimer=null, everOpen=false, signedOut=false;
const recon=document.getElementById("recon");
function wsURL(){ return (location.protocol==="https:"?"wss://":"ws://")+location.host+"/ws"; }
function connect(){
  clearTimeout(retryTimer); retryTimer=null;
  if(sock && sock.readyState<=1) return;
  const my=++gen;
  const w=new WebSocket(wsURL()); sock=w;
  w.onopen=()=>{ if(my!==gen) return; everOpen=true; signedOut=false; delay=1000; recon.hidden=true; resync(); };
  w.onmessage=ev=>{ if(my!==gen) return; let f; try{ f=JSON.parse(ev.data); }catch(e){ return; } frame(f); };
  w.onclose=()=>{ if(my!==gen) return; dropped(); };
  w.onerror=()=>{};
}
function dropped(){
  sock=null;
  pending.forEach(p=>p.reject({code:"closed",message:"connection lost"})); pending.clear();
  Object.keys(streams).forEach(k=>delete streams[k]);
  Object.keys(legacy).forEach(k=>delete legacy[k]);
  Object.values(T).forEach(t=>{
    if(t && t.subs) Object.values(t.subs).forEach(sub=>{ sub.pending=false; sub.again=false; if(sub.early==="loading"||sub.early==="queued") sub.early=""; });
  });
  Object.keys(subInFlight).forEach(k=>delete subInFlight[k]);
  Object.keys(subQueue).forEach(k=>delete subQueue[k]);
  nodesLive=false;
  recon.hidden=false; recon.textContent=everOpen?"Reconnecting…":"Connecting…";
  probeAuth();
  retryTimer=setTimeout(connect,delay);
  delay=Math.min(delay*2,30000);
}
// a failed WebSocket handshake says nothing to the page, so a plain request tells a 401 apart
function probeAuth(){
  fetch("/static/page.css",{cache:"no-store",credentials:"same-origin"}).then(r=>{
    if(r.status===401){ signedOut=true; recon.hidden=false; recon.textContent="Signed out. Run `op page link --open` on the node to sign in again."; }
  }).catch(()=>{});
}
function frame(f){
  const p=pending.get(f.id); if(!p) return;
  if(f.data!==undefined){ if(p.onData) p.onData(f.data); return; }
  if(f.event!==undefined){ if(p.onEvent) p.onEvent(f.event); return; }
  pending.delete(f.id);
  if(f.error){ trail("error",f.error.code+" "+f.error.message); p.reject(f.error); } else p.resolve(f.result);
}
// toolLabel is how a session names its tool: "pi · anthropic" with a configuration, "claude" without
function toolLabel(tool,config){ return config?tool+" · "+config:tool; }
function mintTrace(){ const b=new Uint8Array(8); crypto.getRandomValues(b); return Array.from(b,x=>x.toString(16).padStart(2,"0")).join(""); }
function call(node,method,params,onEvent){
  return new Promise((resolve,reject)=>{
    if(!sock || sock.readyState!==1) return reject({code:"closed",message:"not connected"});
    const id="r"+(++nextId);
    pending.set(id,{resolve,reject,onEvent});
    const f={id,node,method,params:params||{}};
    if(ACTIONS.has(method)) f.trace=mintTrace();
    sock.send(JSON.stringify(f));
  });
}
// countUse adds one to a screen or feature on this node; the node holds the list of names
function countUse(name){ call("","count",{client:"web",name}).catch(()=>{}); }
// openStream opens a byte stream (terminal): the host's data and events go to the handlers, and send puts a frame on the open id
function openStream(node,method,params,h){
  const id="r"+(++nextId);
  const promise=new Promise((resolve,reject)=>{
    if(!sock || sock.readyState!==1) return reject({code:"closed",message:"not connected"});
    pending.set(id,{resolve,reject,onEvent:h.onEvent,onData:h.onData});
    sock.send(JSON.stringify({id,node,method,params,trace:mintTrace()}));
  });
  return {promise,send(f){ if(sock && sock.readyState===1 && pending.has(id)) sock.send(JSON.stringify(Object.assign({id},f))); }};
}
addEventListener("visibilitychange",()=>{
  if(document.visibilityState!=="visible") return;
  if(!(sock && sock.readyState<=1)){ delay=1000; connect(); return; }
  if(sock.readyState!==1) return;
  // a socket the OS dropped while hidden can still read as open: no reply in 5s drops it and dials again now
  const w=sock, my=gen; let ok=false;
  call(LOCAL,"project.ls",{}).then(()=>{ ok=true; },()=>{ ok=true; });
  setTimeout(()=>{ if(ok || my!==gen || sock!==w) return; gen++; try{ w.close(); }catch(e){} dropped(); connect(); },5000);
});

// ---------- loading ----------
function resync(){
  startUsage();
  followMockups();
  followFiles();
  topWatch();
  call(LOCAL,"project.ls",{}).then(r=>{
    REFS.chief=r.chief_issue_url||"";
    REFS.urls=Object.assign(Object.create(null),{"operator-chief":REFS.chief},
      Object.fromEntries((r.projects||[]).map(p=>[p.name,p.issue_url||""])));
    REFS.rev++;
    wanted().forEach(id=>publish("tx:"+id));
    publish("ui:nodes");
  }).catch(()=>{});
  Object.keys(unreach).forEach(k=>delete unreach[k]);
  followNodes();
}
// the node sends the whole pane list at once and after every change; the urls are relative and carry the token
let focusSeq=null, pendingFocus=null;
function applyFocus(){ const id=pendingFocus; if(!id||!S[id]) return; pendingFocus=null; publish("layout"); openPane(id,true); }
function followMockups(){
  if(SOLO && !SOLO.startsWith("mockup:")) return;
  const my=gen; focusSeq=null;
  call("","mockups",{follow:true},ev=>{
    if(my!==gen) return;
    const prev=MOCKUPS;
    MOCKUPS=(ev&&Array.isArray(ev.panes))?ev.panes:[];
    publishMockups(prev);
    // the first event only records the last focus request; a later one with a new seq brings that session to the front
    const f=ev&&ev.focus;
    if(f&&focusSeq!==null&&f.seq!==focusSeq){
      focusSeq=f.seq; pendingFocus=f.session;
      // a session the chief just started may not be in S yet; loadPs applies the focus when it arrives
      if(!S[f.session]){ publish("layout"); return loadPs(f.session.split("/")[0]); }
      return applyFocus();
    }
    focusSeq=f?f.seq:(focusSeq===null?0:focusSeq);
  }).catch(()=>{});
}
// a mockup whose url or title differs publishes its own topic; a changed set of ids is a layout change
function publishMockups(prev){
  const was=new Map(prev.map(m=>[m.id,m])), now=new Map(MOCKUPS.map(m=>[m.id,m]));
  if(was.size!==now.size || [...now.keys()].some(id=>!was.has(id))) publish("layout");
  now.forEach((m,id)=>{ const o=was.get(id); if(!o || o.url!==m.url || o.title!==m.title) publish("mockup:"+id); });
  was.forEach((m,id)=>{ if(!now.has(id)) publish("mockup:"+id); });
}
// the same follow for file panes; a file whose url or size differs publishes its own topic
function followFiles(){
  const my=gen;
  call("","files",{follow:true},ev=>{
    if(my!==gen) return;
    const prev=FILES;
    FILES=(ev&&Array.isArray(ev.panes))?ev.panes:[];
    publishFiles(prev);
  }).catch(()=>{});
}
function publishFiles(prev){
  const was=new Map(prev.map(f=>[f.id,f])), now=new Map(FILES.map(f=>[f.id,f]));
  if(was.size!==now.size || [...now.keys()].some(id=>!was.has(id))) publish("layout");
  now.forEach((f,id)=>{ const o=was.get(id); if(!o || o.url!==f.url || o.size!==f.size) publish("file:"+id); });
  was.forEach((f,id)=>{ if(!now.has(id)) publish("file:"+id); });
}
// a phone deck entry is "mockup:<id>", "file:<id>" or a session id
function deckGone(id){ return (id.startsWith("mockup:") && !mockupOf(id.slice(7))) || (id.startsWith("file:") && !fileOf(id.slice(5))); }
function deckCard(id){ return id.startsWith("mockup:") ? mockupCard(mockupOf(id.slice(7))) : id.startsWith("file:") ? fileCard(fileOf(id.slice(5))) : card(sessOf(id)); }
function followNodes(){
  const my=gen;
  nodesLive=true;
  call("","nodes",{follow:true},ev=>{ if(my===gen) applyNodes((ev&&ev.nodes)||[]); })
    .catch(()=>{}).then(()=>{ if(my===gen) nodesLive=false; });
}
function applyNodes(list){
  const was=new Set(NODES.filter(n=>n.online).map(n=>n.name));
  const before=JSON.stringify(NODES), chief0=chiefId(), ids0=Object.keys(S).sort().join();
  NODES=list;
  opVoice.nodesChanged(NODES);
  Object.keys(S).forEach(id=>{ const s=S[id]; const n=NODES.find(n=>n.name===s.node); if(!n||!n.online) delete S[id]; });
  NODES.forEach(n=>{
    if(!n.online){ delete loaded[n.name]; delete unreach[n.name]; }
    else if(!was.has(n.name)){ delete unreach[n.name]; delete streams[n.name]; delete legacy[n.name]; }
  });
  if(JSON.stringify(NODES)!==before) publish("nodes");
  if(Object.keys(S).sort().join()!==ids0) publish("sessions");
  if(chiefId()!==chief0) publish("layout");
  NODES.filter(n=>n.online).forEach(n=>followNode(n.name));
}
async function refreshNodes(){
  const my=gen;
  let r; try{ r=await call("","nodes"); }catch(e){ return; }
  if(my!==gen) return;
  applyNodes(r.nodes||[]);
  await Promise.all(NODES.filter(n=>n.online).map(n=>loadPs(n.name)));
}
// one sess:<id> per row whose JSON differs, added or removed; sessions when the set of ids changes
function publishRows(node,old,chief0){
  const ids=Object.keys(S).filter(id=>S[id].node===node);
  let setChanged=false;
  ids.forEach(id=>{ if(!(id in old)){ setChanged=true; publish("sess:"+id); } else if(old[id]!==JSON.stringify(S[id])) publish("sess:"+id); });
  Object.keys(old).forEach(id=>{ if(!S[id]){ setChanged=true; publish("sess:"+id); } });
  if(setChanged) publish("sessions");
  if(chiefId()!==chief0) publish("layout");
}
async function loadPs(node){
  const my=gen;
  try{
    const r=await call(node,"ps");
    if(my!==gen) return;
    const old={}, chief0=chiefId();
    Object.keys(S).forEach(id=>{ if(S[id].node===node){ old[id]=JSON.stringify(S[id]); delete S[id]; } });
    (r.sessions||[]).forEach(row=>{ const id=node+"/"+row.name; S[id]=Object.assign({},row,{id,node}); });
    publishRows(node,old,chief0);
    if(!loaded[node] || unreach[node]) publish("reach:"+node);
    loaded[node]=true; unreach[node]=false; psSeen[node]=(psSeen[node]||0)+1; followNode(node);
    dropGonePending(node);
    wanted().forEach(id=>{ if(S[id] && S[id].node===node) loadTranscript(id); });
  }catch(e){ if(e&&e.code!=="closed"){ if(!unreach[node]) publish("reach:"+node); unreach[node]=true; } }
  openPending();
  applyFocus();
}
function followNode(node){
  if(streams[node] || unreach[node]) return;
  const tok={};
  streams[node]=tok;
  const my=gen;
  const events=!!legacy[node];
  let closed=false, fellBack=false;
  const p=events ? call(node,"events",{follow:true},ev=>onEvent(node,ev)) : call(node,"changes",{},ev=>onChange(node,ev));
  p.catch(e=>{
    closed=!!e&&e.code==="closed";
    if(!events && e && e.code==="unknown_method"){ legacy[node]=true; fellBack=true; }
  }).then(()=>{
    if(my!==gen || streams[node]!==tok) return;
    delete streams[node];
    if(fellBack){ followNode(node); loadPs(node); return; }
    const ne=nodeEntry(node);
    if(!closed && (!ne || ne.online)){ if(!unreach[node]) publish("reach:"+node); unreach[node]=true; }
  });
}
const timers={};
function later(key,fn,ms){ if(timers[key]) return; timers[key]=setTimeout(()=>{ delete timers[key]; fn(); },ms); }
function onEvent(node,ev){
  later("ps:"+node,()=>loadPs(node),150);
  if(ev && ev.session){ const id=node+"/"+ev.session; if(wanted().includes(id)){ later("t:"+id,()=>loadTranscript(id),150); assetAgain(id); } }
}
// a changes frame is a signal only: the page asks ps or transcript again
function onChange(node,ev){
  if(!ev) return;
  if(ev.kind==="sync") loadPs(node);
  else if(ev.kind==="status") later("ps:"+node,()=>loadPs(node),150);
  else if(ev.kind==="transcript" && ev.session){
    const id=node+"/"+ev.session;
    if(wanted().includes(id)){ later("t:"+id,()=>loadTranscript(id),150); assetAgain(id); }
  }
}
function wanted(){ const c=chiefId(); return !SOLO && c && !open.includes(c) ? [c,...open] : open.slice(); }

const SUB_MAX_INFLIGHT=4;
const subInFlight={};
const subQueue={};
function ensureSub(t,pid){
  if(!t.subs) t.subs={};
  return t.subs[pid]||(t.subs[pid]={entries:[],first:0,last:0,seenLast:0,hasEarlier:false,err:null,pending:false,again:false,early:"",loaded:false,lastRun:false});
}
function recordSubParents(t,entries,parentPid){
  if(!t.subParent) t.subParent={};
  (entries||[]).forEach(e=>{ if(e && e.kind==="tool" && e.id) t.subParent[e.id]=parentPid||""; });
}
function isSubagentVisibleOpen(id,pid){
  const t=T[id];
  if(!t || !pid || typeof subagentOpen==="undefined" || !subagentOpen.has(id+":"+pid)) return false;
  const seen=new Set();
  let cur=pid;
  while(cur){
    if(seen.has(cur)) return false;
    seen.add(cur);
    if(!subagentOpen.has(id+":"+cur)) return false;
    const par=t.subParent && (cur in t.subParent) ? t.subParent[cur] : undefined;
    if(par===undefined) return false;
    if(par==="") return true;
    cur=par;
  }
  return true;
}
function subEq(a,b){
  if(!a||!b) return false;
  return (a.type||"")===(b.type||"") && (a.calls||0)===(b.calls||0) && (a.total_calls||0)===(b.total_calls||0) &&
    (a.entries||0)===(b.entries||0) && (a.bytes||0)===(b.bytes||0) && !!a.running===!!b.running &&
    (a.last||0)===(b.last||0) && (a.last_tool||"")===(b.last_tool||"") && (a.last_tool_n||0)===(b.last_tool_n||0);
}
function mergeSubagents(t,map){
  if(!map || typeof map!=="object") return false;
  if(!t.subagents) t.subagents={};
  let changed=false;
  Object.keys(map).forEach(pid=>{
    const nxt=map[pid]||{};
    if(!subEq(t.subagents[pid],nxt)) changed=true;
    t.subagents[pid]=nxt;
  });
  return changed;
}
function queueSubagent(id,pid){
  const t=T[id]; if(!t || !isSubagentVisibleOpen(id,pid)) return;
  const sub=ensureSub(t,pid);
  if(sub.pending){ sub.again=true; return; }
  if((subInFlight[id]||0)>=SUB_MAX_INFLIGHT){
    (subQueue[id]||(subQueue[id]=new Set())).add(pid);
    return;
  }
  loadSubagent(id,pid);
}
function drainSubQueue(id){
  const q=subQueue[id]; if(!q||!q.size) return;
  while((subInFlight[id]||0)<SUB_MAX_INFLIGHT && q.size){
    const next=q.values().next().value;
    q.delete(next);
    if(isSubagentVisibleOpen(id,next)) loadSubagent(id,next);
  }
}
function refreshOpenSubagents(id){
  const t=T[id]; if(!t || !t.folded || typeof subagentOpen==="undefined") return;
  const prefix=id+":";
  subagentOpen.forEach(key=>{
    if(!key.startsWith(prefix)) return;
    const pid=key.slice(prefix.length);
    if(!pid || !(t.subagents && pid in t.subagents) || !isSubagentVisibleOpen(id,pid)) return;
    const summary=t.subagents[pid], sub=ensureSub(t,pid), run=!!summary.running;
    if(!sub.loaded || (summary.last||0)>(sub.seenLast||0) || run!==!!sub.lastRun) queueSubagent(id,pid);
  });
}
function appendEntries(st,got,t,pid){
  const fresh=[];
  got.forEach(e=>{ if(e.n>st.last){ st.entries.push(e); st.last=e.n; fresh.push(e); } });
  recordSubParents(t,got,pid);
  if(st.entries.length) st.first=st.entries[0].n;
  return fresh;
}
async function loadTx(id,pid){
  const s=S[id]; if(!s || isDown(s.node) || s.terminal) return;
  const t=pid ? T[id] : (T[id]||(T[id]={entries:[],first:0,last:0,total:0,folded:false,hasEarlier:false,subagents:{},subs:{},subParent:{},streaming:""}));
  if(!t || (pid && !isSubagentVisibleOpen(id,pid))) return;
  const st=pid ? ensureSub(t,pid) : t;
  if(st.pending){ st.again=true; return; }
  st.pending=true;
  if(pid) subInFlight[id]=(subInFlight[id]||0)+1;
  const my=gen, hadEntries=st.entries.length>0;
  const sumAtReq=pid && t.subagents && t.subagents[pid];
  const runAtReq=!!(sumAtReq && sumAtReq.running), sumLastAtReq=(sumAtReq && sumAtReq.last)||0;
  const hadErr=!pid && (t.err||null), wasFolded=!pid && !!t.folded, hadStream=!pid && (t.streaming||"");
  let fresh=null, reset=false, subChanged=false, live=false;
  try{
    const base=pid ? {name:s.name,parent:pid,limit:PAGE,raw:true} : {name:s.name,limit:PAGE,raw:true,fold_subagents:true};
    const params=st.last ? Object.assign({},base,{after:st.last}) : base;
    live=!!params.after;
    let r=await call(s.node,"transcript",params);
    if(my!==gen) return;
    const modeChanged=!pid && !wasFolded && !!r.folded && hadEntries;
    if(modeChanged && params.after){ r=await call(s.node,"transcript",base); if(my!==gen) return; }
    if(!pid && r.folded) t.folded=true;
    const got=r.entries||[];
    const gapReset=modeChanged || ((pid||t.folded) ? !!r.gap : (t.last && got.length && got[0].n>t.last+1));
    if(gapReset){ st.entries=[]; st.first=0; st.last=0; if(!pid){ t.subParent={}; if(modeChanged) t.subagents={}; } reset=true; }
    fresh=appendEntries(st,got,t,pid);
    if(!hadEntries || reset) st.hasEarlier=(pid||t.folded) ? !!r.has_earlier : st.first>1;
    else if(!pid && !t.folded) st.hasEarlier=st.first>1;
    subChanged=mergeSubagents(t,r.subagents);
    st.err=null;
    if(pid){
      st.loaded=true;
      const sumAfter=t.subagents && t.subagents[pid];
      st.lastRun=sumAfter ? !!sumAfter.running : runAtReq;
      st.seenLast=Math.max(st.seenLast||0,sumLastAtReq,(sumAfter && sumAfter.last)||0,st.last||0);
      publish("tx:"+id,null);
      refreshOpenSubagents(id);
    } else {
      t.streaming=typeof r.streaming==="string" ? r.streaming : "";
      t.total=r.total||0;
    }
  }catch(e){
    if(my===gen && e && e.code!=="closed"){ st.err=(e&&e.message)||"unavailable"; if(pid) publish("tx:"+id,null); }
  }finally{
    if(my!==gen){ st.pending=false; return; }
    if(pid) subInFlight[id]=Math.max(0,(subInFlight[id]||1)-1);
    st.pending=false;
    if(st.again){ st.again=false; if(pid){ if(isSubagentVisibleOpen(id,pid)) queueSubagent(id,pid); } else loadTranscript(id); }
    if(st.early==="queued"){ st.early=""; if(!pid || isSubagentVisibleOpen(id,pid)) showEarlierFor(id,pid); }
    if(pid){ drainSubQueue(id); return; }
  }
  if(fresh){ assetAgain(id); refreshOpenSubagents(id); }
  if(fresh && live && !reset) askResults(id,s,t,fresh);
  // a good poll that clears t.err publishes; a closed-code failure leaves t.err as it was and publishes nothing
  const errMoved=(t.err||null)!==hadErr, streamMoved=(t.streaming||"")!==hadStream;
  if((fresh && fresh.length) || subChanged || reset || errMoved || streamMoved) publish("tx:"+id, reset ? {reset:true} : null);
  if(fresh){ matchPending(s,fresh); sweepPending(id); }
}
function loadSubagent(id,pid){ return loadTx(id,pid); }
function loadTranscript(id){ return loadTx(id,""); }
// t.early is Show earlier's own state: "" idle, "queued" waiting for a live load, "loading", "failed"
async function showEarlierFor(id,pid){
  const s=S[id], t=T[id], st=t && (pid ? ensureSub(t,pid) : t);
  const more=st && (pid||t.folded ? st.hasEarlier : st.first>1);
  if(!s||!st||!more||st.first<=1||st.early==="loading"||st.early==="queued") return;
  if(st.pending){ st.early="queued"; publish("tx:"+id,null); return; }
  st.early="loading"; publish("tx:"+id,null);
  const my=gen, wasFolded=!pid && !!t.folded; let failed=false, reset=false;
  try{
    const base=pid ? {name:s.name,parent:pid,limit:PAGE,raw:true} : {name:s.name,limit:PAGE,raw:true,fold_subagents:true};
    let r=await call(s.node,"transcript",Object.assign({},base,{before:st.first}));
    if(my!==gen){ st.early=""; return; }
    if(!pid && !wasFolded && r.folded){
      r=await call(s.node,"transcript",base);
      if(my!==gen){ st.early=""; return; }
      t.folded=true; t.entries=[]; t.first=0; t.last=0; t.subParent={}; t.subagents={}; reset=true;
      appendEntries(t,r.entries||[],t,"");
      t.hasEarlier=!!r.has_earlier;
      mergeSubagents(t,r.subagents);
      t.total=r.total||0;
    } else {
      if(!pid && r.folded) t.folded=true;
      mergeSubagents(t,r.subagents);
      const got=(r.entries||[]).filter(e=>e.n<st.first);
      st.entries=got.concat(st.entries);
      recordSubParents(t,got,pid);
      if(st.entries.length) st.first=st.entries[0].n;
      st.hasEarlier=got.length ? (pid||t.folded ? !!r.has_earlier : st.first>1) : false;
    }
  }catch(e){ if(my===gen && (!e || e.code!=="closed")) failed=true; }
  if(my===gen){ st.early=failed?"failed":""; publish("tx:"+id,pid ? null : reset ? {reset:true} : {prepend:true}); if(reset) refreshOpenSubagents(id); }
}
function showEarlierSubagent(id,pid){ return showEarlierFor(id,pid); }
function showEarlier(id){ return showEarlierFor(id,""); }
// A live poll asks for the result of each new top-level call, and of each call still running, so its line can show the
// first lines of the output. Calls loaded from history are not asked: a tap still fetches them.
function askResults(id,s,t,fresh){
  const wait=t.waitCalls||(t.waitCalls=new Set()), asking=t.askingCalls||(t.askingCalls=new Set());
  fresh.forEach(e=>{ if(e.kind==="tool" && !e.parent) wait.add(e.n); });
  const my=gen;
  wait.forEach(n=>{
    if(asking.has(n)) return;
    asking.add(n);
    call(s.node,"transcript",{name:s.name,call:n}).then(res=>{
      if(my!==gen) return;
      const e=((res&&res.entries)||[]).find(x=>x.n===n);
      if(e && e.pending) return;
      wait.delete(n);
      if(!e || e.input===undefined) return;
      callCache.set(id+":"+n,e);
      const m=t.entries.find(x=>x.n===n); if(!m) return;
      m.result=shortResult(e.output); m.resultFailed=!!e.failed;
      publish("tx:"+id,null);
    },()=>{}).finally(()=>asking.delete(n));
  });
}
// the first 3 non-empty lines of a call's output, each cut to 120 characters
function shortResult(out){
  return (out||"").split("\n").filter(l=>l.trim()).slice(0,3).map(l=>[...l].slice(0,120).join("")).join("\n");
}
// the tick covers only what no live feed does: the node list, unreachable nodes, nodes without changes
setInterval(()=>{
  if(!(sock && sock.readyState===1)) return;
  if(!nodesLive){ followNodes(); refreshNodes(); }
  Object.keys(unreach).forEach(n=>{ if(unreach[n]) loadPs(n); });
  Object.keys(legacy).forEach(n=>{ const e=nodeEntry(n); if(e&&e.online&&!unreach[n]) loadPs(n); });
  wanted().forEach(id=>{ if(S[id] && S[id].state==="busy" && legacy[S[id].node]) loadTranscript(id); });
},10000);

// ---------- derived ----------
const ORDER={"needs-you":0,stalled:1,busy:2,attached:3,idle:3,running:3,exited:4,dead:4,unreachable:5,unknown:6};
function nodeEntry(name){ return NODES.find(n=>n.name===name); }
function isDown(node){ const n=nodeEntry(node); return !!unreach[node] || (!!n && !n.online); }
function eff(s){ return isDown(s.node) ? "unreachable" : s.state; }
const LIGHTS=new Set(["idle","running","busy","needs-you","stalled","attached","exited","unreachable","unknown"]);
function lightOf(st){ if(st==="dead") return "exited"; return LIGHTS.has(st) ? st : "unknown"; }
function stateLabel(st){ return st==="exited"||st==="dead" ? "ended" : st; }
function isEnded(s){ return s.state==="exited"||s.state==="dead"; }
function nodeOfId(id){ return id.slice(0,id.indexOf("/")); }
function nameOfId(id){ return id.slice(id.indexOf("/")+1); }
// leadSid is the pane id of a topic's lead; a project worker on a peer leads as "<node>/<name>"
function leadSid(r){ return r.lead.includes("/") ? r.lead : LOCAL+"/"+r.lead; }
function sessOf(id){
  if(S[id]) return S[id];
  const node=nodeOfId(id);
  return {id,node,name:nameOfId(id),tool:"",state:"unknown",title:nameOfId(id),gone:loaded[node]&&!isDown(node),stub:true};
}
function mockupOf(id){ return MOCKUPS.find(m=>m.id===id); }
function fileOf(id){ return FILES.find(f=>f.id===id); }
function chiefId(){
  const ops=Object.values(S).filter(s=>s.role==="chief"&&!s.lead_of); // a topic's chief shows as a session card, never as the chief
  const live=s=>!isEnded(s);
  const c=ops.find(s=>s.node===LOCAL&&live(s))||ops.find(s=>s.node===LOCAL)||ops.find(live)||ops[0];
  return c?c.id:null;
}
function titleOf(s,chief){ return chief ? "Chief of staff" : (s.title||s.name); }
function ago(iso){
  const t=Date.parse(iso); if(!t) return "";
  const d=Math.max(0,Math.round((Date.now()-t)/1000));
  if(d<60) return d+"s"; if(d<3600) return Math.floor(d/60)+"m "+(d%60)+"s";
  if(d<86400) return Math.floor(d/3600)+"h "+Math.floor(d%3600/60)+"m";
  return Math.floor(d/86400)+"d";
}
function agoShort(iso){ return ago(iso).split(" ")[0]; }
function stallText(s){
  const st=s.stall||{};
  return "Stalled: "+(st.reason||"no output")+(st.tool_call?" · "+st.tool_call:"")+(st.since?" · "+ago(st.since):"");
}
const CANCEL_LATE = "Cancel sent; the tool has not stopped yet";
function noteOf(s){
  if(s.cancel && (s.state==="busy" || s.state==="stalled")) return CANCEL_LATE;
  if(s.state==="stalled") return stallText(s);
  if(s.state==="busy" && s.open_call) return "busy · "+s.open_call;
  if(s.state==="idle" && s.reason==="cancelled") return "idle · last turn cancelled";
  return s.note || stateLabel(s.state);
}
function kindOf(n){ return n.runtime_kind||n.kind||""; }
function counts(){
  const c={idle:0,busy:0,"needs-you":0,stalled:0,ended:0};
  Object.values(S).forEach(s=>{ if(isDown(s.node)) return; const k=isEnded(s)?"ended":s.state==="running"?"idle":s.state; if(k in c) c[k]++; });
  return c;
}
// What the Status section shows: null until a node's ps has arrived, so no zero is drawn before the first feed.
// While no node is reachable (a restart, a reconnect) the last good numbers stay.
let lastStatus=null;
function statusNums(){
  if(NODES.some(n=>n.online && loaded[n.name] && !isDown(n.name))){
    const c=counts();
    c["needs-you"]+=ASKS.length; // an owner ask waits on the owner too
    lastStatus={c, on:NODES.filter(n=>n.online).length, total:NODES.length};
  }
  return lastStatus;
}

// ---------- layout: the layout tree ----------
function tree(){ const t=baseTree(); applyRatios(t); return t; }
// unpinned, the Overview column leaves the desktop layout and slides over the chat as a drawer while sideOpen; the phone always draws its overview
let sideOpen=false;
const sidePinned=()=>lsGet("op-page-pin","1",true)!=="0";
function setPinned(on){ lsSet("op-page-pin",on?null:"0",true); sideOpen=false; layout(); }
function baseTree(){
  if(SOLO.startsWith("mockup:")) return {type:"pane", kind:"mockup", id:"p:"+SOLO, mid:SOLO.slice(7)};
  if(SOLO.startsWith("file:")) return {type:"pane", kind:"file", id:"p:"+SOLO, fid:SOLO.slice(5)};
  if(SOLO) return {type:"pane", kind:"session", id:"p:"+SOLO, sid:SOLO};
  const chief=chiefId(), side=isNarrow() || sidePinned() || sideOpen, allPanes=areaPanes();
  const t={type:"split", dir:"row", id:"root", w:side?["230px",2]:[2], kids:[
    ...(side?[{type:"pane", kind:"nodes", id:"p:nodes"}]:[]),
    chief ? {type:"pane", kind:"session", id:"p:"+chief, sid:chief, chief:true}
          : {type:"pane", kind:"nochief", id:"p:chief"}
  ]};
  if(allPanes.length){
    t.kids.push(sessionTree(allPanes));
    t.w.push(3.2);
  }
  return t;
}
// the panes beside the chief: sessions, then mockups, then files, until a swap sets paneOrder (kept until reload); a pane not in it follows
let paneOrder=null;
function areaPanes(){
  const chief=chiefId();
  const all=open.filter(id=>id!==chief).map(id=>({type:"pane",kind:"session",id:"p:"+id,sid:id}))
    .concat(MOCKUPS.map(m=>({type:"pane",kind:"mockup",id:"p:mockup:"+m.id,mid:m.id})),FILES.map(f=>({type:"pane",kind:"file",id:"p:file:"+f.id,fid:f.id})))
    .filter(p=>!AWAY.has(p.id));
  if(!paneOrder) return all;
  const at=p=>{ const i=paneOrder.indexOf(p.id); return i<0 ? paneOrder.length : i; };
  return all.sort((x,y)=>at(x)-at(y));
}
// each new pane takes half of the previous pane's space; directions alternate col, row, col, ...
function sessionTree(panes){
  if(panes.length===1) return panes[0];
  const mk=(i)=>{
    const dir=i%2===0?"col":"row";
    const kids = i===panes.length-2 ? [panes[i],panes[i+1]] : [panes[i],mk(i+1)];
    return {type:"split", dir, id:i===0?"sessions":"s:"+i, label:i===0?"Sessions":"Sessions from "+(panes[i].sid||label(panes[i])), w:[1,1], kids};
  };
  return mk(0);
}
function find(t,id,path=[]){ if(t.id===id) return [...path,t]; for(const k of t.kids||[]){ const r=find(k,id,[...path,t]); if(r) return r; } return null; }
function label(t){
  if(t.id==="root") return "Workspace";
  if(t.label) return t.label;
  if(t.kind==="nodes") return "Overview";
  if(t.kind==="nochief") return "Chief of staff";
  if(t.kind==="mockup"){ const m=mockupOf(t.mid); return m?m.title:"Mockup"; }
  if(t.kind==="file"){ const f=fileOf(t.fid); return f?f.name:"File"; }
  if(t.kind==="session") return t.chief ? "Chief of staff" : (S[t.sid]&&S[t.sid].title)||nameOfId(t.sid);
  return "";
}

// ---------- render ----------
const ws = document.getElementById("ws");
ws.dataset.swaps="0";     // swaps committed since load; moves after the redraw
let shown=new Set();      // terminal sessions shown
let gutterHeld=null, deferred=false;
const DRAG_PX = 6;
let paneDrag=null;        // {sid, pid, pointerId, x0, y0, on, over, ghost, ended0, overEnded0}: a pointer is down on a pane header or tile; sid is "" for a file or mockup
function gutterBusy(){ return !!(gutterHeld && gutterHeld.isConnected); }
function dragBusy(){ return gutterBusy() || !!(paneDrag && paneDrag.on); }
// a layout change waits while a pointer is held on a gutter or a pane drag is on, then runs once
function layoutNow(){
  if(paneDrag && paneDrag.on && dragStale(paneDrag)) dropDrag();
  if(dragBusy()){ deferred=true; return; }
  layout();
}
function flushDeferred(){ if(deferred && !dragBusy()){ deferred=false; layout(); } }
function captureDrag(el,pointerId,onMove,onEnd){
  el.setPointerCapture(pointerId);
  gutterHeld=el;
  let done=false;
  const up=()=>{
    if(done) return;
    done=true;
    ["pointermove","pointerup","pointercancel","lostpointercapture"].forEach(n=>el.removeEventListener(n,n==="pointermove"?onMove:up));
    if(gutterHeld===el) gutterHeld=null;
    if(onEnd) onEnd();
    flushDeferred();
  };
  ["pointermove","pointerup","pointercancel","lostpointercapture"].forEach(n=>el.addEventListener(n,n==="pointermove"?onMove:up));
}
subscribe("layout",layoutNow);
let drawn="", drawnPager="", laidNarrow=null;
// what the phone pager shows for the zoomed pane: its place and the count
function pagerKey(){ const o=phoneOrder(); return o.indexOf(zoom.slice(2))+"/"+o.length; }
function leafList(t){ return t.kids ? t.kids.flatMap(leafList) : [t]; }
const leafKey=p=>p.id+"|"+p.kind+(p.chief?"*":"");
// A resize reflows a log before layout() runs (the observer waits 120 ms), so the live distance from the bottom is
// already wrong by then. pinned[id] remembers, from scroll events outside a resize, that the log sat at the bottom.
// anchor[id] is the same for a log scrolled up: the first entry in view and how far its top sits below the log's top.
const pinned={}, anchor={}; let resizing=false;
function readAnchor(log){
  const top=log.getBoundingClientRect().top, k=log.children;
  for(let i=0;i<k.length;i++){ const r=k[i].getBoundingClientRect(); if(r.bottom>top+1) return {i,off:r.top-top}; }
  return null;
}
ws.addEventListener("scroll",ev=>{
  const log=ev.target, p=log.closest && log.closest(".pane[data-id]");
  if(!resizing && p && log.classList.contains("log")){
    const at=pinned[p.dataset.id]=log.scrollHeight-log.scrollTop-log.clientHeight<=4;
    anchor[p.dataset.id]=at ? null : readAnchor(log);
  }
  if(p && log.classList.contains("log")) jumpSync(p);
},true);
// scrollMem outlives the DOM: a pane that leaves the screen (pager, back, another pane) keeps its place for its return.
const scrollMem={};
// A late image grows the log after the one-shot snap in attachPane; a pinned log follows it down.
ws.addEventListener("load",ev=>{
  const log=ev.target.closest && ev.target.closest(".log"), p=log && log.closest(".pane[data-id]");
  if(p && pinned[p.dataset.id]) log.scrollTop=log.scrollHeight;
},true);
function logMem(id,log){
  return {log: resizing && pinned[id] ? 0 : log.scrollHeight-log.scrollTop-log.clientHeight, anchor: resizing && !pinned[id] ? anchor[id] : null};
}
// registry: one pane object and one element per pane id while the id is in the tree.
// A pane's el is built once and kept; its content is rebuilt into it when its data changed. A layout moves els between split
// containers and never builds one. A pane off screen stays registered and is brought up to date when it returns.
const PANES=new Map();    // pane id -> {id, key, p, el, stale, view}
const SPLITS=new Map();   // split id -> {el, key, gutters}; reused while the id and size key hold
const rootEl=el("div","root"); rootEl.style.display="flex"; ws.appendChild(rootEl);
function paneFor(p){
  const key=leafKey(p); let o=PANES.get(p.id);
  if(o && o.key!==key){ disposePane(o); o=null; }
  if(!o){
    o={id:p.id,key,p,el:el("section","pane"),stale:true,view:null,built:false,subs:new Map(),tile:null,card:null,pe:null,timer:0};
    PANES.set(p.id,o); o.p=p; syncSubs(o);
    if(p.kind==="session"){ const s=sessOf(p.sid); if(!s.stub) cancelWatch(s); }
    if(p.kind==="nodes") startRefusedTimer(o);
  }
  o.p=p; return o;
}
function disposePane(o){
  PANES.delete(o.id);
  if(o.tmo) o.tmo.disconnect();
  if(o.timer) clearInterval(o.timer);
  o.subs.forEach(off=>off()); o.subs.clear();
  if(o.p.kind==="session") OpTerminal.drop(o.p.sid);   // leaving the tree closes its stream; an off-screen pane keeps it
  const cur=paneEl(o.id); if(cur) cur.remove();
  [o.el,o.tile,o.card,o.pe].forEach(x=>{ if(x) x.remove(); });
}
// The registry subscribes a pane to the topics it reads and drops them when the pane leaves. Status and Nodes read every
// session and node, so their topic list follows S and NODES and is renewed when "nodes" or "sessions" fires.
function topicsOf(o){
  const k=o.p.kind, t=new Set();
  const each=f=>{ Object.keys(S).forEach(f); };
  if(k==="nodes"){ ["sessions","nodes","needs","usage","refused","minute","ui:nodes"].forEach(x=>t.add(x)); each(id=>{ t.add("sess:"+id); t.add("ui:"+id); }); NODES.forEach(n=>t.add("reach:"+n.name)); }
  else if(k==="nochief") t.add("nodes");
  else if(k==="session"){ t.add("minute"); t.add("fold"); t.add("markdown"); t.add("sess:"+o.p.sid); t.add("tx:"+o.p.sid); t.add("pend:"+o.p.sid); t.add("ui:"+o.p.sid); t.add("nodes"); t.add("reach:"+nodeOfId(o.p.sid)); if(hearsQuestions(o.p.sid)){ t.add("sessions"); each(id=>t.add("sess:"+id)); } }
  else if(k==="mockup") t.add("mockup:"+o.p.mid);
  else if(k==="file") t.add("file:"+o.p.fid);
  return t;
}
function syncSubs(o){
  const want=topicsOf(o);
  o.subs.forEach((off,k)=>{ if(!want.has(k)){ off(); o.subs.delete(k); } });
  want.forEach(k=>{ if(!o.subs.has(k)) o.subs.set(k,subscribe(k,topic=>paneTopic(o,topic))); });
}
// one patch per pane per flush, however many of its topics were dirty
function paneTopic(o,topic){
  if(PANES.get(o.id)!==o) return;
  if(topic==="nodes" || topic==="sessions") syncSubs(o);
  // the cancel toasts run once per change of the session row, whether the pane is on screen or not
  if(o.p.kind==="session" && topic==="sess:"+o.p.sid){ const s=sessOf(o.p.sid); if(!s.stub) cancelWatch(s); }
  // the pager's place follows every session's urgency, and the Overview pane hears them all
  if(topic.startsWith("sess:") && isNarrow() && pagerKey()!==drawnPager){ drawnPager=pagerKey(); refreshCrumbs(); }
  // the Markdown library arrived after the entries drew as plain text: each entry draws again
  if(topic==="markdown") [o.parts, o.chatParts].forEach(P=>{ if(P && P.log) [...P.log.children].forEach(c=>{ c._sig=null; }); });
  (o.dirty||(o.dirty=new Set())).add(topic);
  if(o.pend) return;
  o.pend=true;
  queueMicrotask(()=>{ o.pend=false; const d=o.dirty; o.dirty=null; if(PANES.get(o.id)===o) refreshPane(o,d); });
}
// A topic write reaches only its subscribers. An overview pane patches its bodies (the pane element and the phone's), a
// session or mockup pane rewrites its tile and phone card; a pane off screen is brought up to date when it returns.
function refreshPane(o,dirty){
  const k=o.p.kind, phone=!!(PHONE && PHONE.isConnected);
  if(k==="session") termGuard(sessOf(o.p.sid)); // a hidden pane drops a saved Terminal view of an ended, gone or unreachable session too
  if(INPLACE.has(k)){
    if(!o.built && !o.pe) return;
    const seen=phone ? (o.pe && o.pe.isConnected) : !!paneEl(o.id);
    if(!seen){ o.stale=true; return; }
    if(o.built){ const b=o.el.querySelector(":scope > .pbody"); if(b) patchBody(k,b); }
    if(o.pe) patchBody(k,o.pe);
    const cur=paneEl(o.id);
    if(cur && cur.classList.contains("tile")) fillTile(cur,o.el);
    return;
  }
  if(phone){ o.stale=true; if(o.card && o.card.isConnected) fillCard(o); return; }
  // a pane or tile on screen patches where it stands; one off screen is brought up to date when it returns
  if(!paneEl(o.id) || !o.built){ o.stale=true; return; }
  // the minute tick matters to a session only where it shows minutes (stalled, unreachable); the clock text ticks in place
  if(k==="session" && dirty && dirty.size===1 && dirty.has("minute") && sessOf(o.p.sid).state!=="stalled" && !isDown(nodeOfId(o.p.sid))) return;
  const own="ui:"+o.p.sid;
  updatePane(o, k==="session" && dirty && [...dirty].every(t=>t===own) ? "ui" : "data");
  if(k==="mockup") scheduleFrames();
}
function replacePaneEl(o){
  const e=o.el, n=pane(o.p);
  for(const k of Object.keys(e.dataset)) delete e.dataset[k];
  for(const k of Object.keys(n.dataset)) e.dataset[k]=n.dataset[k];
  e.replaceChildren(...n.childNodes);
  o.built=true;
  return n;
}
// rebuild o's content into its own el; a pane shown as a tile gets a new tile in the same slot
function updatePane(o,mode){
  if(mode!=="ui") o.stale=false;
  const e=o.el;
  if(o.p.kind==="session") updateSession(o,mode);
  else if(INPLACE.has(o.p.kind) && o.built){
    const b=e.querySelector(":scope > .pbody"); if(b) patchBody(o.p.kind,b);
    if(o.pe) patchBody(o.p.kind,o.pe);
  } else replacePaneEl(o);
  const cur=paneEl(o.id);
  if(cur && cur!==e && cur.classList.contains("tile")) retile(o,cur);
  watchTerminal(o);
}
// A terminal view's size grows once its screen loads and its state changes, and a tiled pane is out of the document, so this
// watches the pane's own element: each state change measures a tiled terminal pane again.
function watchTerminal(o){
  if(o.tmo || !o.el.dataset.terminal) return;
  let raf=0;
  o.tmo=new MutationObserver(()=>{
    if(raf) return;
    raf=requestAnimationFrame(()=>{ raf=0; const cur=paneEl(o.id); if(PANES.get(o.id)===o && cur && cur.classList.contains("tile")) retile(o,cur); });
  });
  o.tmo.observe(o.el,{subtree:true,attributes:true,attributeFilter:["data-term"]});
}
// A tile shows its pane's new data. Its size says nothing about the pane with its content in it (a terminal view or a
// compose bar sets a minimum), so the pane goes back into the slot and is measured: it stays a pane if it fits.
// A tile held by a drag takes its new text in place, so the drag keeps its element.
function retile(o,cur){
  const e=o.el, t=tileFor(e), held=["swap-src","swap-target"].filter(c=>cur.classList.contains(c)), f=document.activeElement===cur;
  if(held.length) return;
  t.style.flex=cur.style.flex;
  modeObs.unobserve(cur); cur.replaceWith(e);
  const r=e.getBoundingClientRect(), small=r.width<MIN.pane[0] || r.height<MIN.pane[1];
  const next=small ? t : e;
  if(small) e.replaceWith(t);
  modeObs.observe(next); if(f) next.focus();
}
// detach records pane o's place before a layout moves it: the scroll of its log or body and, where the browser lacks moveBefore,
// the focus and selection inside it. attach puts them back. A pane new to the screen has no record and opens at the bottom.
function detachPane(o,fa){
  const log=o.el.querySelector(".log"), b=o.el.querySelector(".pbody");
  if(o.el.isConnected){
    if(log) scrollMem[o.id]=logMem(o.id,log);
    else if(b) scrollMem[o.id]={body:b.scrollTop};
  }
  const inside=fa && fa!==document.body && !rootEl.moveBefore && o.el.contains(fa);
  // a focused tile is swapped for its pane for the layout; the pane's header takes the focus and the tile swap hands it on
  o.view = o.tile && fa===o.tile ? {head:true} : inside ? {el:fa,a:fa.selectionStart,b:fa.selectionEnd} : null;
  return o;
}
function attachPane(o){
  const v=o.view, sv=scrollMem[o.id]; o.view=null;
  if(o.el.isConnected && o.el.classList.contains("pane")){
    const log=o.el.querySelector(".log"), b=o.el.querySelector(".pbody");
    if(log){
      log.scrollTop = log.scrollHeight-log.clientHeight-(sv&&sv.log||0);
      const a=sv && sv.anchor, e=a && log.children[a.i];
      if(e) log.scrollTop += e.getBoundingClientRect().top-log.getBoundingClientRect().top-a.off;
      pinned[o.id]=!(sv&&sv.log); anchor[o.id]=pinned[o.id] ? null : readAnchor(log); jumpSync(o.el);
    } else if(b && sv && sv.body) b.scrollTop=sv.body;
  }
  if(o.el.dataset.terminal && o.el.isConnected) OpTerminal.refit(o.p.sid);
  if(v && v.head){ const h=o.el.isConnected && o.el.querySelector(":scope > .phead[tabindex]"); if(h) h.focus(); return; }
  if(!v || !v.el.isConnected || document.activeElement===v.el) return;
  v.el.focus(); if(v.a!=null) try{ v.el.setSelectionRange(v.a,v.b); }catch(e){}
}
// a terminal pane off screen keeps its view and stream; it is brought up to date when it returns
function staleTerminals(){ PANES.forEach(o=>{ if(o.el.dataset.terminal && !paneEl(o.id)) o.stale=true; }); }
const flexOf=(t,i,rt,narrow)=>{ const w=t.w[i]; return rt ? ratioFlex(rt[i]) : w===0 ? "0 0 auto" : typeof w==="string" ? (narrow ? "1 1 0" : "0 0 "+w) : w+" 1 0"; };
// realize returns the element for tree node t: a pane's el, or a split container reused while its id and size key hold.
// plan collects [container, children] in parent-first order, so a container is in the document before its panes move into it.
function realize(t,narrow,plan,leaves){
  if(t.type!=="split"){ const o=paneFor(t); leaves.push(o); return o.el; }
  const key=sizeKey(t)+"|"+t.dir+"|"+narrow;
  let sp=SPLITS.get(t.id);
  if(!sp || sp.key!==key){
    const e=el("div","split "+(narrow && t.dir==="row" ? "col" : t.dir));
    e.dataset.id=t.id; if(narrow) e.classList.add("stacked");
    sp={el:e,key,gutters:[]};
    if(!narrow) for(let i=0;i<t.kids.length-1;i++) sp.gutters.push(gutter(t,i));
    SPLITS.set(t.id,sp);
  }
  sp.used=true;
  const rt=!narrow && t.ratios;
  if(rt) sp.el.dataset.ratio="1"; else delete sp.el.dataset.ratio;
  const entry=[sp.el,null]; plan.push(entry);
  const want=[];
  t.kids.forEach((k,i)=>{
    const c=realize(k,narrow,plan,leaves);
    c.style.flex=flexOf(t,i,rt,narrow);
    if(i && !narrow) want.push(sp.gutters[i-1]);
    want.push(c);
  });
  entry[1]=want;
  return sp.el;
}
// put each wanted node at its index; a node already in the document moves with moveBefore where the browser has it
function place(parent,want){
  want.forEach((n,i)=>{
    const at=parent.children[i];
    if(at===n) return;
    if(n.isConnected && parent.isConnected && parent.moveBefore){ try{ parent.moveBefore(n,at||null); return; }catch(e){} }
    parent.insertBefore(n,at||null);
  });
}
// layout puts the tree on screen: it reuses containers, moves pane els into them and builds no pane. A pane whose data
// changed while it was off screen, or whose form changed with the width, is updated on the way in.
let layoutGen=0, paintedGen=0, paintWorkGen=0, rt=0, modeTimer=0;
// A frame pass that no frame came for counts as painted after this long: a headless or suspended page produces no
// animation frames, but its timers still run, so the pass must not wait on a frame that may never come. The delay is
// long beside two frames, so in normal use the frame path always marks the pass first.
const PAINT_FALLBACK_MS=1000;
// layoutSettled is true once the latest layout's frame pass has run and neither follow-up timer (resize 120 ms, mode 60 ms) is
// pending. #ws carries data-layout=<generation> while settled and none while not; window.opLayoutSettled() answers the same.
function layoutSettled(){ return paintedGen===layoutGen && !rt && !modeTimer; }
function layoutPulse(){ if(layoutSettled()) ws.dataset.layout=layoutGen; else delete ws.dataset.layout; }
window.opLayoutSettled=layoutSettled;
function paintWork(gen, animateFrom){
  if(paintWorkGen===gen) return;
  if(!rootEl.querySelector(".phone")){ syncGutters(rootEl); compact(rootEl); watchModes(rootEl); }
  OpTerminal.refit(); syncFrames(); if(animateFrom) fly(rootEl, animateFrom);
  paintWorkGen=gen; // record completion only after the work succeeds: a throw leaves the pass unpainted for a retry
}
function layout(animateFrom){
  const gen=++layoutGen; layoutPulse();
  dropDrag();
  // the root outlives a layout, so a zoom or swipe animation still running would carry the new layout's rects with it
  rootEl.getAnimations().forEach(a=>a.cancel());
  drawn=ws.clientWidth+"x"+ws.clientHeight;
  deferred=false; gutterHeld=null;
  const fa=document.activeElement, tfocus=OpTerminal.active(fa);
  const t = tree();
  const ls=leafList(t);
  drawnPager=pagerKey();
  if(zoomWant){
    if(zoom!=="root") zoomWant="";
    else if(find(t,zoomWant)){ zoom=zoomWant; zoomWant=""; }
    else if(NODES.length && !NODES.some(n=>n.online && !loaded[n.name] && !unreach[n.name])) zoomWant="";
  }
  let path = find(t, zoom);
  if(ZOOM_KEY && !zoomWant) lsSet(ZOOM_KEY,zoom,true);
  if(!path){ zoom="root"; path=[t]; }
  const target = path[path.length-1];
  const narrow = isNarrow();
  // the registry follows the whole tree: a pane that left it is gone for good, one only off screen stays
  const ids=new Set(ls.map(p=>p.id));
  PANES.forEach(o=>{ if(!ids.has(o.id) || o.key!==leafKey(ls.find(p=>p.id===o.id))) disposePane(o); });
  let phoneScroll=0;
  const plan=[], leaves=[]; SPLITS.forEach(sp=>{ sp.used=false; });
  let top;
  if(narrow && target.id==="root"){
    const old=rootEl.querySelector(".phone"), ph=phoneOverview();
    top=ph; phoneScroll=old ? old.scrollTop : 0;
  } else top=realize(target,narrow,plan,leaves);
  SPLITS.forEach((sp,id)=>{ if(!sp.used) SPLITS.delete(id); });
  if(top.classList.contains("pane") || top.classList.contains("split")) top.style.flex="";
  const views=[...PANES.values()].filter(o=>o.el.isConnected || o.tile && o.tile.isConnected).map(o=>detachPane(o,fa));
  plan.unshift([rootEl,[top]]);
  plan.forEach(([c,w])=>place(c,w));
  if(phoneScroll) top.scrollTop=phoneScroll;
  plan.forEach(([c,w])=>{ const ok=new Set(w); [...c.children].forEach(k=>{ if(!ok.has(k)) k.remove(); }); });
  // a pane on screen is current: new, off-screen-stale, or changed with the width
  const flip=laidNarrow!==null && laidNarrow!==narrow; laidNarrow=narrow;
  leaves.forEach(o=>{ if(flip || o.stale || o.p.kind==="nodes") updatePane(o); });   // the Nodes rows show which sessions are open
  PANES.forEach(attachPane); resizing=false;
  if(!rootEl.querySelector(".phone")){ clampRatios(rootEl); syncGutters(rootEl); }
  staleTerminals();
  if(tfocus) OpTerminal.refocus(tfocus);
  crumbs(path);
  sideBtn.hidden=sideTab.hidden=SOLO || narrow || ids.has("p:nodes");
  if(sideOpen && !narrow && !sidePinned()) ws.dataset.drawer="1"; else delete ws.dataset.drawer;
  document.getElementById("outBtn").disabled = zoom==="root";
  wanted().forEach(id=>{ if(S[id] && !T[id]) loadTranscript(id); });
  // a later layout does this work for itself; the root is shared, so an earlier one must not animate the later one's tree
  requestAnimationFrame(() => { if(gen!==layoutGen) return; paintWork(gen, animateFrom);
    // a second frame: the observers the pass armed have fired by then
    requestAnimationFrame(() => { if(gen===layoutGen){ paintedGen=gen; layoutPulse(); } }); });
  setTimeout(() => { if(gen!==layoutGen || paintedGen===gen) return; paintWork(gen, animateFrom); paintedGen=gen; layoutPulse(); }, PAINT_FALLBACK_MS);
}
const sideBtn=el("button","tbtn","Overview");
sideBtn.type="button"; sideBtn.dataset.act="side-open"; sideBtn.hidden=true;
// the drawer opens at the root: a zoomed pane would leave the Overview out of the drawn tree
function openSide(){ sideOpen=true; zoom="root"; zprev=null; layout(); }
sideBtn.addEventListener("click",openSide);
document.querySelector("header.top .brand").after(sideBtn);
if(SOLO) document.querySelector("header.top").hidden=true;
const sideTab=el("button","drawer-tab","&rsaquo;");
sideTab.type="button"; sideTab.dataset.act="side-tab"; sideTab.hidden=true; sideTab.title="Open Overview"; sideTab.setAttribute("aria-label",sideTab.title);
sideTab.addEventListener("click",openSide);
ws.appendChild(sideTab);
document.addEventListener("pointerdown",ev=>{
  if(sideOpen && !ev.target.closest('[data-id="p:nodes"],[data-act="side-open"],[data-act="side-tab"]')){ sideOpen=false; layoutNow(); }
},true);
function el(tag,cls,html){ const e=document.createElement(tag); if(cls) e.className=cls; if(html!=null) e.innerHTML=html; return e; }
function mk(tag,cls,text){ const e=el(tag,cls); if(text!=null) e.textContent=text; return e; }
// the chief first, then the open sessions most urgent first; swipe follows the same order
function phoneOrder(){
  const c=chiefId();
  const rest=open.filter(id=>id!==c).sort((a,b)=>ORDER[eff(sessOf(a))]-ORDER[eff(sessOf(b))]);
  const ms=MOCKUPS.map(m=>"mockup:"+m.id).concat(FILES.map(f=>"file:"+f.id));
  return c ? [c,...rest,...ms] : [...rest,...ms];
}
// on a phone, fully zoomed out: summary, a card per open pane (most urgent first), then every node.
// The overview element, its Status and Nodes parts and each card are kept; a call makes them match the data and touches only what differs.
let PHONE=null;
function phoneOverview(){
  const e=PHONE||(PHONE=el("div","phone"));
  const leaves=new Map(leafList(tree()).map(p=>[p.id,p]));
  const part=(id,kind)=>{
    const o=leaves.has(id) ? paneFor(leaves.get(id)) : null; if(!o) return el("div","pane");
    if(!o.pe){ o.pe=el("div","pane"); o.pe.dataset.kind=kind; }
    patchBody(kind,o.pe);
    return o.pe;
  };
  if(!e.querySelector(":scope > .cards")) e.appendChild(el("div","cards"));
  const list=e.querySelector(":scope > .cards");
  const cards=[];
  phoneOrder().forEach(id=>{
    const lf=leaves.get("p:"+id), o=lf ? paneFor(lf) : null;
    if(deckGone(id)) return;
    if(!o) return cards.push(deckCard(id));
    if(!o.card) o.card=deckCard(id);
    fillCard(o); cards.push(o.card);
  });
  place(list,cards);
  const ok=new Set(cards); [...list.children].forEach(k=>{ if(!ok.has(k)) k.remove(); });
  const n=part("p:nodes","nodes");
  place(e,[list,n]);
  return e;
}
function recButton(s,q){
  const id=s.id, ok=el("button","btn primary","Use the recommendation");
  ok.addEventListener("click",ev=>{
    ev.stopPropagation();
    const cur=sessOf(id);
    if(!qsOf(cur).some(k=>k.id===q.id)) return;
    act(cur,"answer",{name:cur.name,id:q.id,text:REC_TEXT},"Answered "+cur.name+".");
  });
  return ok;
}
// A card's data is rewritten only when the session changed; its click handler reads the session at event time.
function card(s){
  const c=el("div","card "+lightOf(eff(s))); c.dataset.sid=s.id;
  c.addEventListener("click",ev=>{
    const s=sessOf(c.dataset.sid), b=ev.target.closest("button");
    const q=!isDown(s.node) && !isEnded(s) && s.latest_question;
    if(b && b.dataset.act==="rec"){ ev.stopPropagation(); if(q && String(q.id)===b.dataset.qid) act(s,"answer",{name:s.name,id:q.id,text:REC_TEXT},"Answered "+s.name+"."); return; }
    if(!q ? !b || b.classList.contains("chead") : (b && (b.classList.contains("chead") || b.dataset.act==="open"))) zoomTo("p:"+s.id,c);
  });
  return c;
}
function fillCard(o){
  const c=o.card;
  if(c.dataset.mid){ const m=mockupOf(c.dataset.mid); if(m) fillMockupCard(c,m); return; }
  if(c.dataset.fid){ const f=fileOf(c.dataset.fid); if(f) fillFileCard(c,f); return; }
  const s=sessOf(c.dataset.sid), stall=s.state==="stalled" ? Math.floor(Math.max(0,Date.now()-Date.parse((s.stall||{}).since||0))/60000) : 0;
  const sig=JSON.stringify([s,isDown(s.node),chiefId()===s.id,stall]);
  if(c._sig===sig) return;
  c._sig=sig;
  const st=eff(s), chief=s.id===chiefId();
  c.className="card "+lightOf(st);
  const q=!isDown(s.node) && !isEnded(s) && s.latest_question;
  const lastText = s.gone ? "This session is gone." : st==="unreachable" ? "unreachable" : s.state==="stalled" ? stallText(s) : (s.last_line||s.note||"");
  c.innerHTML=`<button class="chead"><span class="light ${lightOf(st)}"></span><span class="ct">${esc(titleOf(s,chief))}</span><span class="cs">${esc(s.gone?"gone":stateLabel(st))}</span></button>
    <div class="cmeta"><span>${esc(s.node+"/"+s.name)}</span><span>${esc([toolLabel(s.tool,s.config),modelEffort(s),ctxTileText(s)].filter(Boolean).join(" · "))}</span>${cacheSpan(s,"tcache")}${ageSpan(s,"tage","last message ")}</div>
    ${q?`<div class="cq">${esc(q.question)}</div>`:`<div class="cl">${esc(lastText)}</div>`}`;
  if(q){
    const row=el("div","qa");
    const more=el("button","btn","Open"); more.dataset.act="open";
    if(q.recommendation && !s.terminal){ const ok=el("button","btn primary","Use the recommendation"); ok.dataset.act="rec"; ok.dataset.qid=q.id; row.appendChild(ok); }
    row.appendChild(more); c.appendChild(row);
  }
}
// act runs one action on a session, then refreshes what it changed; an error shows as a toast
// opts, when given, takes {node, hint, noTx, onOk} and receives result/error
async function act(s,method,params,done,opts){
  if(busyAct[s.id]) return false;
  busyAct[s.id]=true; publish("ui:"+s.id);
  try{
    const r=await call((opts&&opts.node)||s.node,method,params);
    if(opts){ opts.result=r; if(opts.onOk) opts.onOk(r); }
    if(done) toast(done);
    return true;
  }catch(e){
    const msg=(e&&e.message)||"failed";
    if(/^q-[0-9]{6} on \S+ was already (answered|dismissed)/.test(msg)){ toast(msg); return false; } // the loser of a race: information, not a fault
    if(opts) opts.error=e;
    toast(opts&&opts.hint ? refusalText(e) : msg);
    return false;
  }finally{
    delete busyAct[s.id]; publish("ui:"+s.id);
    loadPs(s.node); if(!(opts&&opts.noTx)) loadTranscript(s.id);
  }
}

// ---------- jump: the jump-to-latest button ----------
// The jump-to-latest button shows while a log is scrolled up: pinned[id] is false (layout and scroll events keep it). jumpBase[id] is the entry total last seen at the bottom;
// the badge counts what the transcript holds beyond it. "first" shifts when older entries load, so first+length is stable.
const jumpBase={};
// The live chief counts: jumpSeq[id] is the last transcript sequence seen at the bottom, and the badge counts the entries beyond it. Older entries have lower sequences, so loading history adds nothing.
const jumpSeq={};
function jumpCount(id,sid,up){
  const t=T[sid], es=t && Array.isArray(t.entries) ? t.entries : [];
  const key=id, last=es.length ? es[es.length-1].n : 0;
  if(!up || jumpSeq[key]==null) jumpSeq[key]=last;
  if(!up) return 0;
  return es.filter(e=>e.n>jumpSeq[key]).length;
}
function jumpSync(p){
  const id=p.dataset.id, log=p.querySelector(".log"), b=p.querySelector(".jump"); if(!log || !b) return;
  const sid=b.dataset.sid, t=T[sid], n=t ? (t.first||0)+t.entries.length : 0, up=pinned[id]===false;
  const useSeq=(S[sid] && OpThreads.live(S[sid])) || !!(t && t.folded);
  if(!useSeq && (!up || jumpBase[id]==null)) jumpBase[id]=n;
  const c=useSeq ? jumpCount(id,sid,up) : up ? Math.max(0,n-jumpBase[id]) : 0, bd=b.querySelector(".jbadge");
  b.hidden=!up; bd.hidden=!c; bd.textContent=c>99 ? "99+" : String(c);
  b.setAttribute("aria-label", c ? "Jump to latest, "+c+" new" : "Jump to latest");
}

// ---------- running: work outside any agent's turn, a top-bar chip and the list it opens ----------
const RUN_GROUPS={overdue:"Overdue",running:"Running",waiting:"Waiting on",finished:"Finished"};
function runItems(){
  const now=Date.now(), items=[], kinds=Object.keys(RUN_GROUPS);
  const hhmm=iso=>new Date(iso).toLocaleTimeString(undefined,{hour:"2-digit",minute:"2-digit",hourCycle:"h23"});
  Object.values(S).forEach(s=>{
    if(isEnded(s) || isDown(s.node)) return;
    const add=(kind,what,at,age)=>items.push({kind,what,at:Date.parse(at)||0,age,sid:s.id,title:titleOf(s,s.id===chiefId())});
    const r=s.run, w=s.waiting;
    if(r) r.ended_at ? add("finished",r.command||"background process",r.ended_at,"finished "+agoShort(r.ended_at)+" ago")
      : add("running",r.command||"background process",r.since,agoShort(r.since));
    if(w) Date.parse(w.until)>now ? add("waiting",w.what,w.since||w.until,(w.since ? agoShort(w.since)+" · " : "")+"until "+hhmm(w.until))
      : add("overdue",w.what,w.since||w.until,"overdue "+agoShort(w.until));
  });
  return items.sort((a,b)=>kinds.indexOf(a.kind)-kinds.indexOf(b.kind) || a.at-b.at);
}
const runBtn=el("button","tbtn runbtn");
runBtn.type="button"; runBtn.id="runBtn"; runBtn.hidden=true; runBtn.title="What runs outside a turn"; runBtn.setAttribute("aria-expanded","false");
document.getElementById("flagBtn").before(runBtn);
let runPanel=null, runSig="";
runBtn.addEventListener("click",()=>{
  if(runPanel && runPanel.el.isConnected && runPanel.el.dataset.state!=="closing") return runPanel.close();
  const list=el("div"); list.id="runList"; fillRunList(list,runItems());
  runPanel=panelOpen({id:"runPanel",title:"Outside a turn",body:list,opener:runBtn});
});
function fillRunList(list,items){
  list.replaceChildren();
  items.forEach((i,n)=>{
    if(!n || items[n-1].kind!==i.kind) list.appendChild(el("h3","",RUN_GROUPS[i.kind]));
    const b=el("button","runitem",`<span class="rundot ${i.kind}"></span><span class="rwhat">${esc(i.what)}</span><span class="rage">${esc(i.age)}</span><span class="rwho">${esc(i.title+" · "+i.sid)}</span>`);
    b.type="button"; b.dataset.sid=i.sid; b.dataset.kind=i.kind;
    b.addEventListener("click",()=>{ runPanel.close(); openPane(i.sid); });
    list.appendChild(b);
  });
}
function drawRunning(){
  const items=runItems(), sig=JSON.stringify(items);
  if(sig===runSig) return;
  runSig=sig;
  const n=(...kinds)=>items.filter(i=>kinds.includes(i.kind)).length;
  const parts=[["running",n("running","waiting")],["overdue",n("overdue")]].filter(p=>p[1]);
  if(!parts.length && items.length) parts.push(["finished",items.length]);
  runBtn.innerHTML=parts.map(([k,c])=>`<span class="rundot ${k}"></span><b>${c}</b><span class="rword"> ${k}</span>`).join(" ");
  runBtn.setAttribute("aria-label",parts.map(([k,c])=>c+" "+k).join(" "));
  runBtn.hidden=!items.length;
  const list=document.getElementById("runList");
  if(list) items.length ? fillRunList(list,items) : runPanel.close();
}
const runTopics=new Set();
function watchRunning(){
  Object.keys(S).map(id=>"sess:"+id).concat(NODES.map(n=>"reach:"+n.name)).forEach(t=>{ if(!runTopics.has(t)){ runTopics.add(t); subscribe(t,drawRunning); } });
  drawRunning();
}
["sessions","nodes"].forEach(t=>subscribe(t,watchRunning));
subscribe("minute",drawRunning);
