"use strict";
// ---------- splitters ----------
const SIZES_KEY = "op-page-sizes";
function sizeKey(t){ return t.id+"|"+leafList(t).map(p=>p.id).sort().join("|"); }
function loadSizes(){ const v=lsGet(SIZES_KEY); return v && typeof v==="object" && !Array.isArray(v) ? v : {}; }
function storeSizes(m){ lsSet(SIZES_KEY,m); }
function ratioFlex(r){ return (r*1000)+" 1 0"; }
function applyRatios(t){
  const m=loadSizes();
  (function walk(n){
    if(!n.kids) return;
    const r=m[sizeKey(n)];
    // a kid of weight 0 sizes to its content; a stored ratio would stretch it
    if(!n.w.includes(0) && Array.isArray(r) && r.length===n.kids.length && r.every(x=>typeof x==="number" && isFinite(x) && x>0)) n.ratios=r;
    n.kids.forEach(walk);
  })(t);
}
function saveRatios(id, ratios){
  const t=tree(), keys=new Set(), m=loadSizes(), out={};
  let node=null;
  (function walk(n){ if(!n.kids) return; keys.add(sizeKey(n)); if(n.id===id) node=n; n.kids.forEach(walk); })(t);
  Object.keys(m).forEach(k=>{ if(keys.has(k)) out[k]=m[k]; });
  if(node){ if(ratios) out[sizeKey(node)]=ratios; else delete out[sizeKey(node)]; }
  storeSizes(out);
}
function gutter(t,i){
  const g=el("div","gutter");
  g.setAttribute("role","separator");
  g.tabIndex=0;
  g.dataset.split=t.id; g.dataset.index=String(i);
  g.setAttribute("aria-orientation", t.dir==="row" ? "vertical" : "horizontal");
  g.setAttribute("aria-label", t.dir==="row" ? "Resize panes side by side" : "Resize panes top and bottom");
  g.addEventListener("pointerdown", gutterDown);
  g.addEventListener("keydown", gutterKey);
  g.addEventListener("dblclick", gutterReset);
  return g;
}
function axisOf(g){ return g.parentElement.classList.contains("row") ? 0 : 1; }
function kidsOf(sp){ return [...sp.children].filter(c=>!c.classList.contains("gutter")); }
function minAlong(e, ax){
  if(!e.classList.contains("split")) return MIN.pane[ax];
  const ks=kidsOf(e), same=e.classList.contains("row")===(ax===0);
  const ms=ks.map(k=>minAlong(k,ax));
  if(!same) return Math.max(...ms);
  // children share the space in their current proportions, so the container must be large
  // enough that the child needing the largest share still gets its own minimum
  const sz=ks.map(k=>sizeOf(k,ax)), tot=sz.reduce((a,b)=>a+b,0), sum=ms.reduce((a,b)=>a+b,0);
  const need=tot>0 ? Math.max(...ks.map((k,j)=>sz[j]>0 ? ms[j]*tot/sz[j] : 0)) : 0;
  // a leaf's own border widens it past its share, so a split sibling can end up 2px narrower than an equal one
  return Math.max(sum, need)+6*(ks.length-1)+2*ks.length;
}
function sizeOf(e, ax){ const r=e.getBoundingClientRect(); return ax===0 ? r.width : r.height; }
// pixel sizes of every child at the start of a move; the pair around gutter g is the only part that changes
function grab(g){
  const sp=g.parentElement, ax=axisOf(g), i=+g.dataset.index, ks=kidsOf(sp);
  const sizes=ks.map(k=>sizeOf(k,ax));
  const a=sizes[i], b=sizes[i+1];
  return {g, sp, ax, i, ks, sizes, a0:a, total:a+b, lo:minAlong(ks[i],ax), hi:a+b-minAlong(ks[i+1],ax)};
}
function shift(d, delta){
  const a=Math.max(d.lo, Math.min(d.hi, d.a0+delta));
  d.sizes[d.i]=a; d.sizes[d.i+1]=d.total-a;
  d.ks.forEach((k,j)=>{ k.style.flex="0 0 "+d.sizes[j]+"px"; });
  paintGutter(d.g, a, d.total, d.lo, d.hi);
}
function paintGutter(g, a, total, lo, hi){
  const pct=v=>String(Math.round(100*v/total));
  g.setAttribute("aria-valuemin",pct(lo)); g.setAttribute("aria-valuemax",pct(hi)); g.setAttribute("aria-valuenow",pct(a));
}
function syncGutters(root){
  root.querySelectorAll(".gutter").forEach(g=>{
    const d=grab(g);
    if(d.total>0) paintGutter(g, d.a0, d.total, d.lo, d.hi);
  });
}
// a stored ratio from a wider window can leave a pane under its minimum; lift it and take the difference from its siblings
function clampRatios(root){
  root.querySelectorAll(".split[data-ratio]").forEach(sp=>{
    const ax=sp.classList.contains("row") ? 0 : 1, ks=kidsOf(sp);
    const sz=ks.map(k=>sizeOf(k,ax)), lo=ks.map(k=>minAlong(k,ax));
    const tot=sz.reduce((a,b)=>a+b,0);
    if(!(tot>0) || sz.every((x,j)=>x>=lo[j])) return;
    if(lo.reduce((a,b)=>a+b,0)>tot){ ks.forEach(k=>{ k.style.flex=ratioFlex(1/ks.length); }); return; }
    // lifting one pane takes space from the rest, which can push another under its minimum: repeat until none is
    const fixed=sz.map((x,j)=>x<lo[j]);
    let out;
    for(;;){
      const free=tot-lo.reduce((a,l,j)=>a+(fixed[j] ? l : 0),0);
      const freeSum=sz.reduce((a,x,j)=>a+(fixed[j] ? 0 : x),0);
      out=sz.map((x,j)=>fixed[j] ? lo[j] : x*free/freeSum);
      const more=out.map((x,j)=>!fixed[j] && x<lo[j]);
      if(!more.some(Boolean)) break;
      more.forEach((m,j)=>{ if(m) fixed[j]=true; });
    }
    // a pane's border sits outside its flex basis, so only what is left after the borders is shared by ratio
    const bd=ks.map(borderOf), share=tot-bd.reduce((a,b)=>a+b,0);
    out.forEach((x,j)=>{ ks[j].style.flex=ratioFlex((x-bd[j])/share); });
  });
}
function borderOf(k){ return k.classList.contains("pane") ? 2 : 0; }
function endMove(d){
  const bd=d.ks.map(borderOf), share=d.sizes.reduce((a,b)=>a+b,0)-bd.reduce((a,b)=>a+b,0);
  if(share>0){
    const r=d.sizes.map((x,j)=>(x-bd[j])/share);
    d.ks.forEach((k,j)=>{ k.style.flex=ratioFlex(r[j]); });
    saveRatios(d.sp.dataset.id, r);
  }
  settle();
}
function settle(){ const root=ws.querySelector(".root"); if(root) compact(root); OpTerminal.refit(); }
function gutterDown(ev){
  if(ev.button) return;
  ev.preventDefault();
  const g=ev.currentTarget, d=grab(g), ax=d.ax, start=ax===0 ? ev.clientX : ev.clientY;
  g.focus();
  g.classList.add("drag"); document.body.classList.add("gutterdrag");
  let moved=false;
  captureDrag(g,ev.pointerId,
    e=>{ const delta=(ax===0 ? e.clientX : e.clientY)-start; if(delta) moved=true; shift(d, delta); },
    ()=>{ g.classList.remove("drag"); document.body.classList.remove("gutterdrag"); if(moved && g.isConnected) endMove(d); else OpTerminal.refit(); });
}
function gutterKey(ev){
  const dir = ev.key==="ArrowLeft"||ev.key==="ArrowUp" ? -1 : ev.key==="ArrowRight"||ev.key==="ArrowDown" ? 1 : 0;
  if(!dir) return;
  ev.preventDefault();
  const d=grab(ev.currentTarget);
  if(d.lo>d.hi) return;
  shift(d, dir*(ev.shiftKey ? 64 : 16));
  endMove(d);
}
function gutterReset(ev){
  ev.preventDefault();
  saveRatios(ev.currentTarget.dataset.split, null);
  layout();
  OpTerminal.refit();
}

// ---------- tiles: panes too small to use ----------
// panes below a usable size become tiles
const MIN = {pane:[200,130]};
function compact(root){
  root.querySelectorAll(".pane").forEach(pe=>{
    const r=pe.getBoundingClientRect();
    if(r.width<MIN.pane[0] || r.height<MIN.pane[1]){
      const hadFocus=document.activeElement===pe.querySelector(":scope > .phead");
      const t=tileFor(pe); t.style.flex=pe.style.flex; pe.replaceWith(t); modeObs.observe(t);
      if(hadFocus) t.focus();
    }
  });
}
// a tile whose slot is big enough for a pane was measured too early or too small: the layout needs redrawing
function tilesStale(root){
  return [...root.querySelectorAll(".tile")].some(t=>{ const r=t.getBoundingClientRect(); return r.width>=MIN.pane[0] && r.height>=MIN.pane[1]; });
}
// each pane and tile reports its own size, on first layout and on every change, so its mode never rests on one early measurement
let staleTried="";
const modeObs=new ResizeObserver(()=>{
  clearTimeout(modeTimer);
  modeTimer=setTimeout(()=>{
    modeTimer=0;
    const root=ws.querySelector(".root");
    if(!root || root.querySelector(".phone") || dragBusy() || !tilesStale(root)){ layoutPulse(); return; }
    // one redraw per workspace size: a tile that is still big after a redraw is a real tile, not a stale one
    const k=ws.clientWidth+"x"+ws.clientHeight;
    if(staleTried===k){ layoutPulse(); return; }
    staleTried=k; layout();
  },60);
  layoutPulse();
});
function watchModes(root){ modeObs.disconnect(); root.querySelectorAll(".pane,.tile").forEach(n=>modeObs.observe(n)); }
// A pane's tile is built once and kept on its pane object; a data change rewrites its text in place.
function tileFor(src){
  const o=PANES.get(src.dataset.id);
  const t=o ? (o.tile||(o.tile=newTile(src.dataset.id))) : newTile(src.dataset.id);
  fillTile(t,src);
  return t;
}
function newTile(id){
  const t=el("button","tile"); t.dataset.id=id; t.title="Zoom in";
  t.addEventListener("click",()=>zoomTo(id,t));
  return t;
}
function fillTile(t,src){
  let h="", needs=false, sig="";
  if(src.dataset.sid){
    const s=sessOf(src.dataset.sid), st=eff(s);
    sig=JSON.stringify([s,st]);
    h=`<span class="light lg ${lightOf(st)}"></span><span class="tname">${esc(s.node+"/"+s.name)}</span><span class="tsub">${esc(s.gone?"gone":stateLabel(st))}</span>${ctxTileText(s)?`<span class="tsub tctx">${esc(ctxTileText(s))}</span>`:""}${cacheSpan(s,"tsub tcache")}${ageSpan(s,"tsub tage","msg ")}`;
    needs = st==="needs-you";
  } else {
    const k=src.dataset.kind, g=statusNums();
    h = k==="nodes"
      ? `<span class="dots"><span class="light lg needs-you"></span><span class="light lg stalled"></span></span><span class="tname">Overview</span><span class="tsub">${g?`${g.c["needs-you"]} need you · ${g.c.stalled} stalled`:"waiting for the node"}</span>`
      : `<span class="tname">${k==="nochief"?"Chief":k==="mockup"?esc(label({kind:"mockup",mid:src.dataset.id.slice(9)})):k==="file"?esc(label({kind:"file",fid:src.dataset.id.slice(7)})):"…"}</span><span class="tsub">${NODES.filter(n=>n.online).length} online</span>`;
    sig=h;
  }
  // the age span is ticked in place by the clock, so a session tile compares its data, not its text
  if(t._sig!==sig){ t.innerHTML=h; t._sig=sig; }
  t.classList.toggle("needs",needs);
}

// ---------- overview: Status, Nodes, nochief and blank patch in place ----------
// Each patch reads the current data and changes only the element whose text or state differs; the pane's own element, its
// scroll and every part that did not change stay as they were. A keyed child whose sig changed is replaced alone.
function setText(e,t){ if(e && e.textContent!==t) e.textContent=t; }
// syncKeyed makes the keyed children of parent match want ([{key,sig,make}]) in order, from the node `after` on:
// a child with the same key and sig stays untouched, a new key is made, a changed sig patches that child in place when the
// item is marked patch (its handlers hold only stable ids) and its root kind is unchanged, else replaces that child alone.
function morph(a,b){
  if(a.nodeType!==b.nodeType || a.nodeName!==b.nodeName) return false;
  if(a.nodeType!==1){ if(a.nodeValue!==b.nodeValue) a.nodeValue=b.nodeValue; return true; }
  [...a.attributes].forEach(x=>{ if(!b.hasAttribute(x.name)) a.removeAttribute(x.name); });
  [...b.attributes].forEach(x=>{ if(a.getAttribute(x.name)!==x.value) a.setAttribute(x.name,x.value); });
  const ac=[...a.childNodes], bc=[...b.childNodes];
  for(let i=0;i<bc.length;i++){
    if(i>=ac.length) a.appendChild(bc[i]);
    else if(!morph(ac[i],bc[i])) ac[i].replaceWith(bc[i]);
  }
  for(let i=bc.length;i<ac.length;i++) ac[i].remove();
  return true;
}
function syncKeyed(parent,want,after){
  const keys=new Set(want.map(w=>w.key)), have=new Map();
  // a child whose key is no longer wanted goes first, so the cursor never rests on a child about to leave
  [...parent.children].forEach(c=>{ if(c._k===undefined) return; if(keys.has(c._k)) have.set(c._k,c); else c.remove(); });
  let at=after ? after.nextSibling : parent.firstChild;
  want.forEach(w=>{
    let c=have.get(w.key); have.delete(w.key);
    if(c && c._sig!==w.sig && w.update){ w.update(c); c._sig=w.sig; }
    else if(c && c._sig!==w.sig && w.patch && morph(c,w.make())) c._sig=w.sig;
    else if(c && c._sig!==w.sig){ const n=w.make(); n._k=w.key; n._sig=w.sig; if(c===at) at=n; c.replaceWith(n); c=n; }
    else if(!c){ c=w.make(); c._k=w.key; c._sig=w.sig; }
    if(c===at) at=at.nextSibling; else parent.insertBefore(c,at);
  });
}
function patchStatus(b){
  const g=statusNums(), c=g?g.c:{}, dash="–";
  const vals=[["Needs you",c["needs-you"],"needs-you"],["Stalled",c.stalled,"stalled"],["Busy",c.busy,"busy"],["Idle",c.idle,"idle"],["Nodes",g?g.on+"/"+g.total:undefined,""]]
    .map(([l,n,cls])=>[l,n===undefined?dash:n,cls]);
  let box=b.querySelector(":scope > .stats");
  if(!box){
    box=el("div","stats");
    vals.forEach(([l,n,cls])=>box.appendChild(el("div","stat",`<div class="n">${n}</div><div class="l">${cls?`<span class="light ${cls}"></span>`:""}${l}</div>`)));
    b.appendChild(box);
  }
  vals.forEach(([l,n],i)=>setText(box.children[i].firstChild,String(n)));
  patchNeedsYou(b,box);
}
// one ended strip per copy, last in the list: built once, then its count and the Clear button's disabled state are set in place
function clearEndedBtn(n){
  const d=el("div","endstrip"), cb=el("button","","Clear");
  cb.type="button"; cb.dataset.act="clear-ended"; cb.addEventListener("click",clearEnded);
  d.append(el("span"),cb);
  return setClearEnded(d,n);
}
function setClearEnded(d,n){ setText(d.firstChild,n+" ended · "); const cb=d.lastChild; if(cb.disabled!==clearing) cb.disabled=clearing; return d; }
function syncClearEnded(w,n){ const d=[...w.children].find(c=>c._k==="clear"); if(d) setClearEnded(d,n); }
function treeCaret(cls,label,open,key){
  const b=el("button",cls); b.type="button"; b.dataset.act="tree-toggle";
  b.setAttribute("aria-expanded",String(open));
  b.setAttribute("aria-label",(open?"Fold ":"Expand ")+label);
  b.addEventListener("click",()=>treeToggle(key));
  return b;
}
// nest is {nested, mark, kids, folded}: nested under its host, the top-level mark of an orphan, and the box count of a host with nested nodes.
// morph pairs the row's children by index, so a button can become the other kind of button: the row's one listener reads the tapped button's own attributes.
function nodeRow(n,down,nest){
  nest=nest||{};
  const tag = [nest.mark, n.duplicate ? "conflict" : !n.online ? "offline"+(n.last_seen?" · "+agoShort(n.last_seen):"") : down ? "unreachable" : ""].filter(Boolean).join(" · ");
  const row=el("div","nrow"+(nest.nested?" nested":"")+(down?" unreach":""),`<span class="light ${n.online&&!down?"idle":"exited"}"></span><span class="nn">${esc(n.name)}</span><span class="nk">${esc(kindOf(n))}</span>${tag?`<span class="off">${esc(tag)}</span>`:""}`);
  if(n.duplicate) row.title="Two nodes answer to this name: "+(n.devices||[]).join(", ");
  row.addEventListener("click",e=>{
    const b=e.target.closest("button"); if(!b || b.disabled) return;
    if(b.dataset.act==="tree-toggle") treeToggle("flip:node-"+n.name); else if(b.classList.contains("newsess")) openPicker(n.name);
  });
  if(nest.kids){
    const bx=el("button","boxes",nest.kids+(nest.kids===1?" box ":" boxes ")+(nest.folded?"▸":"▾")); bx.type="button"; bx.dataset.act="tree-toggle";
    bx.setAttribute("aria-expanded",String(!nest.folded)); bx.setAttribute("aria-label",(nest.folded?"Expand ":"Fold ")+n.name);
    row.append(bx);
  }
  const plus=el("button","newsess","+"); plus.type="button"; plus.setAttribute("aria-label","New session on "+n.name); plus.title="New session";
  plus.disabled=!n.online||down;
  row.append(plus);
  return row;
}
function sessRow(s,chief){
  const st=eff(s);
  const r=el("button","srow"+(open.includes(s.id)||s.id===chief?" open":"")); r.dataset.sid=s.id;
  const ttl=titleOf(s,s.id===chief), mdl=s.model?String(s.model).replace(/^claude-/,""):"";
  const det=[s.tool?`<span class="stool">${esc(toolLabel(s.tool,s.config))}</span>`:"",mdl?`<span class="model" title="${esc(s.model)}">${esc(mdl)}</span>`:"",s.effort?`<span class="eff">${esc(s.effort)}</span>`:""].filter(Boolean).join(" · ");
  r.innerHTML=`<span class="light ${lightOf(st)}" title="${esc(stateLabel(st))}"></span><span class="stext"><span class="st" title="${esc(ttl)}">${esc(ttl)}</span><span class="sdet"><span class="sd">${det}</span>${ageSpan(s,"sage","")}</span></span>`;
  r.addEventListener("click",()=>{ if(swiped===s.id){ swiped=null; publish("ui:nodes"); return; } openPane(s.id); });
  return swipeRow(s,r,s.id===chief);
}
function patchNodes(b){
  let st=b.querySelector(':scope > .ovsec[data-part="status"]');
  if(!st){ st=el("div","ovsec"); st.dataset.part="status"; st.appendChild(el("div","slabel","Status")); b.prepend(st); }
  patchStatus(st);
  let nl=b.querySelector(":scope > .slabel.ovdiv");
  if(!nl){
    nl=el("div","slabel ovdiv","<span>Nodes</span>");
    const nb=el("button","newbtn","+ New"); nb.type="button"; nb.dataset.act="new-session"; nb.setAttribute("aria-label","New session");
    nb.addEventListener("click",()=>openPicker(lastNode()));
    nl.append(nb); st.after(nl);
  }
  let w=b.querySelector(":scope > .nodes");
  if(!w){ w=el("div","nodes"); w.dataset.part="nodes"; nl.after(w); }
  patchTreeHead(b,w);
  if(hasChief() && treeMode()==="topic") return patchTopicTree(b);
  if(hasChief() && treeMode()==="goals") return patchGoalsView(b);
  for(const k of ["tree","tready","gready","rev"]) delete w.dataset[k];
  const want=[], chief=chiefId();
  if(!NODES.length) want.push({key:"loading",sig:"",make:()=>el("div","empty-note","Loading nodes…")});
  const ended=Object.values(S).filter(clearable);
  const completed=Object.values(S).filter(isEnded);
  const completedIds=new Set(completed.map(s=>s.id));
  const sessWant=n=>Object.values(S).filter(s=>s.node===n.name && !completedIds.has(s.id)).sort((a,b)=>(b.id===chief)-(a.id===chief)||ORDER[a.state]-ORDER[b.state]).forEach(s=>{
    const a=ageAt(s), sig=JSON.stringify([eff(s),titleOf(s,s.id===chief),s.tool,s.config,s.model,s.effort,a&&a.ms,open.includes(s.id),s.id===chief,swiped===s.id,!!busyAct[s.id],isDown(s.node),!!s.terminal]);
    want.push({key:"s:"+s.id,patch:true,sig,make:()=>sessRow(s,chief)});
  });
  const folds=treeOpenSet();
  // a node with a parent nests in that host's group when the host is listed and online; otherwise it stays top level with the reason
  const hostOf=n=>n.parent && NODES.find(h=>h.name===n.parent);
  const nestedIn=n=>{ const h=hostOf(n); return !!h && h.online; };
  const nodeWant=(n,nested)=>{
    const down=isDown(n.name), h=hostOf(n);
    const mark=n.parent && !nested ? (h ? "parent offline" : "parent unknown") : "";
    const kids=NODES.filter(k=>k.parent===n.name && nestedIn(k)).length, folded=folds.has("flip:node-"+n.name);
    want.push({key:"n:"+n.name,patch:true,sig:JSON.stringify([n.name,n.online,kindOf(n),!n.online&&n.last_seen?agoShort(n.last_seen):"",down,n.duplicate?(n.devices||[]).join(","):"",n.parent||"",nested,mark,kids,folded]),make:()=>nodeRow(n,down,{nested,mark,kids,folded})});
    sessWant(n);
  };
  NODES.filter(n=>!nestedIn(n)).forEach(n=>{
    nodeWant(n,false);
    if(!folds.has("flip:node-"+n.name)) NODES.filter(k=>k.parent===n.name && nestedIn(k)).forEach(k=>nodeWant(k,true));
  });
  if(completed.length){
    const x=treeOpenSet().has("flip:node-completed");
    want.push({key:"node-completed",sig:JSON.stringify([completed.length,x]),make:()=>closedHead("node-completed","Completed sessions",completed.length,x,false)});
    if(x) completed.sort((a,b)=>(t=>t(b)-t(a))(s=>ageAt(s)?ageAt(s).ms:(Date.parse(s.since)||0))).forEach(s=>{
      want.push({key:"completed:"+s.id,sig:JSON.stringify([s,open.includes(s.id),s.id===chief,swiped===s.id,!!busyAct[s.id],isDown(s.node)]),make:()=>memberRow(s,chief)});
    });
  }
  const rf=refusedPart(); if(rf) want.push({key:"refused",sig:rf.outerHTML,make:()=>rf});
  if(ended.length) want.push({key:"clear",sig:"",make:()=>clearEndedBtn(ended.length)});
  syncKeyed(w,want);
  syncClearEnded(w,ended.length);
  patchNeedsSection(b,topicTree());
  patchUsage(b,w);
}
// the Usage part sits under the list; a new reading replaces that part alone
function patchUsage(b,w){
  const tmp=document.createElement("div"); usageBody(tmp);
  const nu=tmp.firstChild, old=w.nextElementSibling && w.nextElementSibling.dataset.part==="usage" ? w.nextElementSibling : null;
  if(!nu){ if(old) old.remove(); return; }
  if(old && old.outerHTML===nu.outerHTML) return;
  if(old) old.replaceWith(nu); else w.after(nu);
}
function patchNoChief(b){
  const host=NODES.find(n=>n.name===LOCAL&&n.online) ? LOCAL : ((NODES.find(n=>n.online)||{}).name||LOCAL);
  const html=`No chief of staff is running. Start one with<br><code>${esc("op start "+host+" claude --dir <dir> --role chief")}</code>`;
  let note=b.querySelector(":scope > .empty-note");
  if(!note){ note=el("div","empty-note"); b.appendChild(note); }
  if(note._h!==html){ note.innerHTML=html; note._h=html; }
}
const INPLACE=new Set(["nodes","nochief"]);
// patchBody puts the current data into body b of an overview pane of this kind
function patchBody(kind,b){
  if(kind==="nodes") patchNodes(b);
  else if(kind==="nochief") patchNoChief(b);
}
// The Nodes pane owns the Refused timer: it asks for a new list when the copy is over REFUSED_MS old, and the answer
// reaches the pane and the Status strip through the "refused" and "needs" topics.
function startRefusedTimer(o){
  const tick=()=>{ if(!document.hidden && !refusedBusy && Date.now()-refusedAt>REFUSED_MS) loadRefused(); };
  o.timer=setInterval(tick,1000); tick();
}

// ---------- panes: pane bodies ----------
// Session pane: the head, the bar and the message box update in place.
// The head, the bar and the message box are built once. A data update patches the part whose data changed; the message box
// takes only `disabled`, `placeholder` and `data-off`, so focus, caret, selection and typed text stay. Every listener reads
// the session with sessOf at event time. The log and the question card are rebuilt as before until the log batch.
function termGuard(s){
  if(!s.stub && s.state!=="starting" && !termSeen.has(s.id)){
    termSeen.add(s.id);
    if(!s.terminal && s.state==="attached" && s.reason==="ready" && !s.gone && !isDown(s.node)) termSet(s.id,true);
  }
  if(termOn.has(s.id) && (s.gone || isEnded(s) || isDown(s.node))){ termSet(s.id,false); OpTerminal.drop(s.id); publish("ui:"+s.id); } // a return is not a silent hand-off to the pty
}
function chatCtx(s){
  termGuard(s);
  const down=isDown(s.node), ended=isEnded(s), gone=!!s.gone;
  return {down,ended,gone,attached:s.state==="attached" && !s.terminal,narrow:isNarrow(),asTerm:!s.terminal && termViewOn(s,down,ended,gone)};
}
function chatView(s,x){ return s.terminal && !x.gone ? "tool" : x.asTerm ? "term" : x.gone ? "gone" : "chat"; }
// the keyed parts of the bar; on a phone the toggle is a row of the ⋯ menu and the action sits in the head
function barWant(s,x){
  const note = x.gone ? "This session is gone." : x.down ? "unreachable" : noteOf(s);
  const bar=[{key:"note",sig:note,make:()=>el("span","note",esc(note))}];
  if(!s.terminal && !x.narrow) bar.push({key:"view",sig:[x.asTerm,termWhyNot(s,x.down,x.ended,x.gone)].join("|"),make:()=>viewToggle(s,x.asTerm,x.down,x.ended,x.gone)});
  if(!x.narrow){ const slot=actionSlot(s,x); if(slot) bar.push({key:"slot",sig:slot.outerHTML,make:()=>slot}); }
  return {bar};
}
function termQuestion(s,x){
  const q=!x.down && !x.ended && s.latest_question;
  return q ? [{key:"q",sig:q.question,make:()=>el("div","q",`<div class="qh">Needs you</div><div>${esc(q.question)}</div><div class="rec">Answer in the terminal</div>`)}] : [];
}
function noteWant(s){
  const w=[], u=unsentNote[s.id];
  if(u) w.push({key:"unsent",sig:String(u),make:()=>{ const n=el("div","unsentnote"); n.textContent="Not confirmed sent before the page reloaded. Check the transcript before sending again."+(u==="images"?" Its images were not kept.":""); return n; }});
  return w;
}
function chatBody(b,s,x){
  const c=el("div","chat"), bar=el("div","sbar"), view=chatView(s,x), w=barWant(s,x);
  const P={c,bar,view,comp:null,log:null,qbar:null};
  b._parts=P;
  syncKeyed(bar,w.bar);
  if(view==="tool" || view==="term"){
    c.className="chat tchat"; c.appendChild(bar);
    P.head=topicHead(s,bar,P);
    syncKeyed(c,termQuestion(s,x),bar);
    c.appendChild(OpTerminal.mount(s,{open:openStream,method:view==="term"?"attach":undefined}));
    b.appendChild(c); return;
  }
  P.log=buildLog(s,x);
  c.appendChild(bar);
  P.head=topicHead(s,bar,P);
  c.appendChild(P.log);
  patchQbar(P,s,x);
  c.appendChild(jumpButton(s.id));
  if(!x.gone){
    P.comp=buildCompose(s,x); c.appendChild(P.comp);
    syncKeyed(c,noteWant(s),P.comp);
  }
  OpThreads.sync(c,s,x);
  sumSync(P,s);
  b.appendChild(c);
}
// The log's keyed parts: an entry is m:<n>, a fold run r:<first n>:<trailing-busy>, a pending message p:<key>.
// An entry's sig holds what its drawing reads besides its own record, so a rename or a new question redraws that entry alone.
function entrySig(m,s,fs){
  const kids=m.kind==="tool" && m.id ? ((foldKids.get(s.id)||new Map()).get(m.id)||[]).filter(k=>k.kind==="tool").length : 0;
  const refs=m.kind==="user" || m.kind==="assistant" ? [REFS.rev,issueTpl(m,s)].join(":") : "";
  return [s.name,foldKind(m,s),fs,kids,m.assets ? JSON.stringify(m.assets) : "",m.result||"",m.resultFailed?1:0,refs,JSON.stringify(entrySender(m,s))].join("|");
}
function earlierButton(cls,st,fn){
  const more=el("button",cls,st==="loading"||st==="queued" ? "Loading…" : st==="failed" ? "Show earlier failed: tap to retry" : "Show earlier");
  if(st==="loading"||st==="queued") more.disabled=true;
  more.addEventListener("click",fn); return more;
}
function logWant(s,x){
  const sid=s.id, t=T[sid], w=[], fs=[...foldStart()].sort().join(), q0=s.latest_question;
  if(t){
    const hasEarlier=t.folded ? !!t.hasEarlier : t.first>1;
    if(hasEarlier) {
      const st=t.early||"";
      w.push({key:"earlier",patch:true,sig:st,make:()=>earlierButton("earlier",st,()=>showEarlier(sid))});
    }
    const items=branchWant(foldItems(t.entries,s,{folded:!!t.folded,trailing:!t.streaming}),s,fs,q0,0,"");
    (s.lead_of ? pulseInterleave(s,t,items) : items).forEach(item=>w.push(item));
    if(t.streaming) w.push({key:"stream",sig:[s.name,pulseIsTopic(s),t.streaming].join("|"),make:()=>streamingEntry(t.streaming,s),update:el=>patchStreamingEntry(el,t.streaming,s)});
    if(t.err && !t.entries.length) w.push({key:"err",sig:t.err,make:()=>el("div","tool",esc("conversation unavailable: "+t.err))});
  } else if(!x.gone && !x.down && !s.stub) w.push({key:"loading",sig:"1",make:()=>el("div","tool","loading…")});
  (PEND[sid]||[]).forEach(p=>w.push({key:"p:"+p.key,sig:[p.state,p.why,p.reason,p.mid,p.text,p.images.length,pulseIsTopic(s)].join("|"),make:()=>pendingEntry(p,s)}));
  if(s.state==="busy" && !x.down) w.push({key:"working",sig:"1",make:()=>el("div","tool","working…")});
  return w;
}
// The pending-question card sits above the composer, outside the log scroll: the oldest question open, the rest one line each.
// qopen[pane id] is the "<session id>:<question id>" the owner opened; a closed one hands the bar back to the oldest.
const qopen={};
function qsOf(s){ return s.questions || (s.latest_question ? [s.latest_question] : []); }
// a chief's window also hears the questions noticed to it: a live row on its node whose question names it in "to"
function hearsQuestions(sid){ const s=S[sid]; return !!s && (chiefId()===sid || !!s.lead_of); }
function qbarItems(s){
  const mine=qsOf(s).map(q=>({sid:s.id,q,key:s.id+":"+q.id}));
  if(!hearsQuestions(s.id)) return mine;
  const heard=[];
  Object.values(S).forEach(r=>{
    if(r.id===s.id || r.node!==s.node || isDown(r.node) || isEnded(r)) return;
    (r.questions||[]).filter(q=>q.to===s.name).forEach(q=>heard.push({sid:r.id,q,key:r.id+":"+q.id,from:titleOf(r,false)}));
  });
  return mine.concat(heard).sort((a,b)=>String(a.q.asked_at).localeCompare(String(b.q.asked_at)));
}
function qbarWant(s,x){
  const items=!x.down && !x.gone && !x.ended ? qbarItems(s) : [];
  if(!items.length) return null;
  const open=(items.find(i=>i.key===qopen[s.id])||items[0]).key;
  const sig=JSON.stringify([items.map(i=>[i.key,i.from,i.q.question,i.q.recommendation,!!asking[i.key]]),open]);
  return {sig,make:()=>questionBar(s.id,items,open)};
}
// patchQbar keeps the pane's card directly above its composer (or after the log when there is none); it is not a keyed child, so the keyed note lines leave it alone.
function patchQbar(P,s,x){
  const w=qbarWant(s,x), cur=P.qbar;
  if(!w){ if(cur){ cur.remove(); P.qbar=null; } return; }
  if(cur && cur._sig===w.sig) return;
  const n=w.make(); n._sig=w.sig;
  if(cur) cur.replaceWith(n); else if(P.comp) P.comp.before(n); else P.log.after(n);
  P.qbar=n;
}
function questionBar(pid,items,open){
  const n=items.length, bar=el("div","qbar");
  const head=el("div","qcount",`${n} question${n===1?"":"s"}`); head.dataset.count=String(n);
  bar.appendChild(head);
  items.forEach(i=>{
    const it=el("div","qitem"+(i.key===open?" open":"")); it.dataset.sid=i.sid; it.dataset.qid=i.q.id;
    if(i.key===open) questionOpen(it,pid,i);
    else{
      const line=el("button","qline",(i.from?`<span class="qfrom">${esc(i.from)}</span> `:"")+esc(firstLine(i.q.question)));
      line.type="button";
      line.addEventListener("click",()=>{ qopen[pid]=i.key; publish("ui:"+pid); });
      it.appendChild(line);
    }
    bar.appendChild(it);
  });
  return bar;
}
function firstLine(t){ return String(t).split("\n")[0]; }
function questionOpen(it,pid,i){
  const q=i.q, sid=i.sid, live=()=>sessOf(sid), isOpen=()=>qsOf(live()).some(k=>k.id===q.id);
  if(i.from) it.appendChild(el("div","qfrom",esc(i.from)));
  it.appendChild(el("div","qtext",esc(q.question)));
  if(q.recommendation) it.appendChild(el("div","rec","Recommends: "+esc(q.recommendation)));
  const qa=el("div","qa");
  if(q.recommendation) qa.appendChild(recButton(live(),q));
  const other=el("button","btn","Answer differently…"); other.type="button";
  other.addEventListener("click",()=>{ asking[i.key]=!asking[i.key]; publish("ui:"+pid); });
  const dis=el("button","btn","Dismiss"); dis.type="button"; dis.dataset.act="dismiss";
  dis.addEventListener("click",()=>{ const cur=live(); if(isOpen()) act(cur,"answer",{name:cur.name,id:q.id,dismiss:true},"Dismissed "+cur.name+"."); });
  qa.append(other,dis); it.appendChild(qa);
  if(asking[i.key]){
    const f=el("form","compose"), dk="a:"+i.key;
    const ta=el("textarea"); ta.rows=2; ta.placeholder="Your answer"; ta.name="answer";
    ta.value=drafts[dk]||""; ta.addEventListener("input",()=>{ drafts[dk]=ta.value; });
    const go=el("button","btn primary","Answer"); go.type="submit";
    f.append(ta,go);
    f.addEventListener("submit",async ev=>{
      ev.preventDefault();
      const text=ta.value.trim(); if(!text || !isOpen()) return;
      const cur=live();
      if(await act(cur,"answer",{name:cur.name,id:q.id,text},"Answered "+cur.name+".")){ delete asking[i.key]; delete drafts[dk]; publish("ui:"+pid); }
    });
    it.appendChild(f);
  }
}
// the latest reply carries the one copy button; it moves with the latest reply and no entry is redrawn for it
function syncReplyCopy(log){
  let last=null;
  [...log.children].forEach(c=>{ if(c._m && c.classList.contains("agent")) last=c; });
  [...log.children].forEach(c=>{
    if(!c._m || !c.classList.contains("agent")) return;
    const has=c.querySelector(":scope > .blockbar.foot");
    if(c!==last){ if(has) has.remove(); }
    else if(!has || has._m!==c._m){ if(has) has.remove(); const b=replyCopy(c._m); b._m=c._m; c.appendChild(b); }
  });
}
function buildLog(s,x){
  const log=el("div","log");
  syncKeyed(log,logWant(s,x)); syncReplyCopy(log);
  return log;
}
// reconcileLog makes the log's children match the data: an entry already there stays the same object, a new one is added, a
// gone one leaves. A pinned log follows its bottom; a log scrolled up keeps its first visible entry where it was.
function reconcileLog(o,s,x){
  const P=o.parts, log=P.log, id=o.el.dataset.id, shown=log.isConnected && log.clientHeight>0;
  let first=null, off=0;
  // outside a resize the live distance from the bottom is true; during one the flag from the last scroll event is
  const pin = shown && (resizing ? pinned[id]!==false : log.scrollHeight-log.scrollTop-log.clientHeight<=4);
  if(shown && !pin){
    const top=log.getBoundingClientRect().top;
    for(const c of log.children){ if(c.classList.contains("earlier")) continue; const r=c.getBoundingClientRect(); if(r.bottom>top+1){ first=c; off=r.top-top; break; } }
  }
  syncKeyed(log,logWant(s,x)); syncReplyCopy(log);
  if(!shown) return;
  if(pin) log.scrollTop=log.scrollHeight;
  else if(first && first.isConnected) log.scrollTop += first.getBoundingClientRect().top-log.getBoundingClientRect().top-off;
  if(pin) pinned[id]=true; else anchor[id]=readAnchor(log);
  jumpSync(o.el);
}
// an ended chat session takes a message, which resumes it; an ended terminal cannot resume
function composeOff(s,x){ return x.down||(x.ended && !!s.terminal)||x.attached; }
function composePh(s,x){ return x.down ? "unreachable" : x.ended && s.terminal ? "This session has ended" : x.attached ? "Terminal session active — switch to Terminal view" : x.ended ? "Reply to continue..." : "Message "+s.name; }
function buildCompose(s,x){
  const sid=s.id, live=()=>sessOf(sid), off=composeOff(s,x);
  const comp=el("form","compose grouped"); comp.dataset.sid=sid; comp.dataset.off=(off||busyAct[sid])?"1":"0";
  const ta=el("textarea"); ta.rows=1; ta.name="message"; ta.disabled=off;
  ta.placeholder = composePh(s,x);
  ta.value = drafts[sid]||"";
  const send=el("button","btn primary iconbtn"); send.type="submit"; send.title="Send"; send.setAttribute("aria-label","Send"); send.innerHTML=SEND_ICON;
  const er=el("div","imgerr"); er.setAttribute("role","alert");
  const ib=el("button","btn imgbtn iconbtn"); ib.type="button"; ib.title="Image"; ib.setAttribute("aria-label","Image"); ib.innerHTML=PLUS_ICON; ib.disabled=off;
  const fi=document.createElement("input"); fi.type="file"; fi.className="imgfile"; fi.hidden=true; fi.multiple=true; fi.accept=IMG_ACCEPT; fi.disabled=off;
  const crow=el("div","crow"); crow.append(ib,send);
  crow.addEventListener("mousedown",ev=>ev.preventDefault());
  comp.append(boxGrip(ta),er,ta,crow,fi);
  boxApply(ta,boxStored());
  requestAnimationFrame(()=>{ if(ta.isConnected) boxApply(ta,boxStored()); });
  fillCompose(comp,sid); comp._st=s.state;
  // a phone grows the box with its text up to 120px (page.css reads --ta-h)
  const grow=()=>{
    ta.style.removeProperty("--ta-h");
    if(ta.value && isNarrow()) ta.style.setProperty("--ta-h",Math.min(120,ta.scrollHeight+2)+"px");
  };
  grow();
  ta.addEventListener("input",()=>{ drafts[sid]=ta.value; draftSave(sid); grow(); fillCompose(comp,sid); });
  slashHintMount(comp,ta,sid);
  ta.addEventListener("paste",ev=>onPaste(live(),ev));
  ib.addEventListener("click",()=>fi.click());
  fi.addEventListener("change",()=>{ const fl=Array.from(fi.files||[]); fi.value=""; if(fl.length) addImages(live(),fl); });
  ta.addEventListener("keydown",ev=>{ if(ev.key==="Enter" && !ev.shiftKey && !ev.isComposing){ ev.preventDefault(); comp.requestSubmit(); } });
  comp.addEventListener("submit",async ev=>{
    ev.preventDefault();
    // a draft that starts with / goes as typed: the tool decides whether it is a command
    const s=live(), text=ta.value.trimStart().startsWith("/") ? ta.value : ta.value.trim(), list=(imgs[sid]||[]).slice();
    if(list.some(x=>x.state==="loading") || (!text.trim() && !list.length)) return;
    const params={name:s.name,text};
    if(list.length) params.images=list.map(x=>({name:x.name,data:x.data}));
    if(list.length){
      const js=JSON.stringify(params);
      // The relay's Go json.Marshal escapes < > & as \u00XX: 1 byte becomes 6.
      const est=new TextEncoder().encode(js).length+5*(js.match(/[<>&]/g)||[]).length+IMG_FRAME_MARGIN;
      if(est>IMG_FRAME_MAX){ imgErr[sid]="This message is too large to send: a message is at most 1 MiB with its images. Shorten the text or remove an image."; publish("ui:"+sid); paintImgs(sid); return; }
    }
    if(busyAct[sid]) return;
    delete imgErr[sid];
    ta.value=""; grow(); fillCompose(comp,sid);
    if(isNarrow()) ta.blur();
    startSend(s,text,list);
    OpThreads.sent(s,text);
    sumSent(sid);
  });
  return comp;
}
// The iOS host's Send, Attach and mic buttons act on a session's message box (not a question's answer form) that shows and is enabled:
// the one being typed in, else the last one typed in, else the zoomed pane's, else the first. Each does what that box's own button
// would, and nothing while it is disabled.
const MSG_FORM="form.compose[data-sid]";
let lastCompose=null;
ws.addEventListener("focusin",ev=>{ const c=ev.target.closest && ev.target.closest(MSG_FORM); if(c) lastCompose=c; });
const usableCompose=c=>!!c && ws.contains(c) && !document.documentElement.hasAttribute("data-mode") && c.getClientRects().length>0 &&
  !c.querySelector("textarea[name=message]").disabled;
function hostComposer(){
  const a=document.activeElement, z=zoom.startsWith("p:") ? paneEl(zoom) : null;
  return [a && a.closest && a.closest(MSG_FORM), lastCompose, z && z.querySelector(MSG_FORM), ...ws.querySelectorAll(MSG_FORM)].find(usableCompose) || null;
}
// With its rail up, the iOS host draws Attach, Send and the mic from the box in use: whether one shows, has text or images,
// offers dictation, the mic's state, and whether a pane is zoomed (for Back).
if(window.opHost && window.opHost.platform==="ios" && window.webkit && webkit.messageHandlers.opHost){
  let posted="", raf=0;
  const post=()=>{ raf=0;
    if(!document.documentElement.hasAttribute("data-rail")) return;
    const c=hostComposer(), mic=c && c.querySelector(".micbtn");
    const m={type:"composer",visible:!!c,
      hasText:!!c && (!!c.querySelector("textarea[name=message]").value.trim() || !!(imgs[c.dataset.sid]||[]).length),
      micAvailable:!!mic, micState:(mic && mic.dataset.state) || "idle",
      zoomed:!document.documentElement.hasAttribute("data-mode") && zoom!=="root",
      mode:MODE, sheet:!!document.querySelector('section.panel, dialog[open], [aria-modal="true"]')};
    // a host without the pulse flag drops a composer post whose mode it does not know
    if(MODE==="pulse" && window.opHost.pulse!==true) delete m.mode;
    const sig=JSON.stringify(m);
    if(sig!==posted){ posted=sig; webkit.messageHandlers.opHost.postMessage(m); }
  };
  const later=()=>{ if(!raf) raf=requestAnimationFrame(post); };
  new MutationObserver(later)
    .observe(document.documentElement,{subtree:true,childList:true,attributes:true,attributeFilter:["disabled","hidden","open","data-rail","data-mode","data-state"]});
  ws.addEventListener("input",later);
}
document.addEventListener("op-host-compose",ev=>{
  if(MODE_SET.has(ev.detail)) return setMode(ev.detail);
  if(ev.detail==="back") return zoomOut();
  const sel=ev.detail==="send" ? ":scope > .crow > button[type=submit]" : ev.detail==="attach" ? ".imgbtn" : ev.detail==="dictate" ? ".micbtn" : "";
  const comp=hostComposer();
  if(!sel || !comp) return;
  const b=comp.querySelector(sel);
  if(!b || b.disabled) return;
  if(ev.detail==="send") comp.requestSubmit(); else b.click();
});
// patchCompose sets disabled, placeholder and data-off and nothing else: the box keeps focus, caret, selection and text.
// A lead of an open topic on this node takes the owner's message through the topic's chief, which wakes it when it has ended.
function leadWakes(s){ return !!s && !!s.lead_of && s.node===LOCAL && TOP.ls.some(t=>t.id===s.lead_of && t.status==="open"); }
function patchCompose(comp,s,x){
  const off=composeOff(s,x), ta=comp.querySelector("textarea[name=message]");
  const ph = composePh(s,x);
  const dof=(off||busyAct[s.id])?"1":"0";
  const was=[ta.disabled,ta.placeholder,comp.dataset.off].join("|");
  if(ta.disabled!==off) ta.disabled=off;
  if(ta.placeholder!==ph) ta.placeholder=ph;
  if(comp.dataset.off!==dof) comp.dataset.off=dof;
  const ib=comp.querySelector(".imgbtn"), fi=comp.querySelector("input.imgfile");
  if(ib.disabled!==off) ib.disabled=off;
  if(fi.disabled!==off) fi.disabled=off;
  const er=comp.querySelector(":scope > .imgerr"), msg=imgErr[s.id]||"";
  if(er.textContent!==msg) er.textContent=msg;
  // typing keeps drafts equal to the box; a writer of drafts (Edit on a refused message) shows its text here
  const draft=drafts[s.id]||"";
  let changed = was!==[ta.disabled,ta.placeholder,comp.dataset.off].join("|");
  if(ta.value!==draft){ ta.value=draft; changed=true; }
  const tsig=(imgs[s.id]||[]).map(i=>i.key+i.state).join();
  if(comp._tsig!==tsig){ comp._tsig=tsig; changed=true; }
  if(changed) fillCompose(comp,s.id);
  // the command list marks rows by the session's state, so it follows a state change
  if(off){ const h=comp.querySelector("#slashhint"); if(h) h.remove(); }
  if(comp._st!==s.state){ comp._st=s.state; if(comp._hint && comp.querySelector("#slashhint")) comp._hint(); }
}
function patchChat(o,s,x,mode){
  const P=o.parts, w=barWant(s,x);
  syncKeyed(P.bar,w.bar);
  P.head=topicHead(s,P.bar,P);
  if(P.view==="tool" || P.view==="term"){
    syncKeyed(P.c,termQuestion(s,x),P.bar);
    // mount hands back the same view while it lives and a new one after it died, so a lost connection comes back on a refresh
    const cur=P.c.lastElementChild, m=OpTerminal.mount(s,{open:openStream,method:P.view==="term"?"attach":undefined});
    if(m!==cur) cur.replaceWith(m);
    return;
  }
  patchQbar(P,s,x);
  OpThreads.sync(P.c,s,x);
  sumSync(P,s);
  if(P.comp){ patchCompose(P.comp,s,x); syncKeyed(P.c,noteWant(s),P.comp); }
  // a ui write touches the log only for the answer box; a data write reconciles it
  if(mode!=="ui") reconcileLog(o,s,x);
}
// swapBody changes the view inside the pane's body. The chat view's parts (log, message box) are kept, detached, while the
// Terminal view shows, and come back as the same elements; the log's scroll is put back and the log reconciles with what
// arrived meanwhile.
function swapBody(o,b,s,x){
  const old=o.parts, back=chatView(s,x)==="chat";
  if(old && old.view==="chat"){ old.scroll=old.log.scrollTop; o.chatParts=old; }
  if(back && o.chatParts){
    const P=o.chatParts; o.chatParts=null;
    b.replaceChildren(P.c); o.parts=b._parts=P;
    P.log.scrollTop=P.scroll;
    patchChat(o,s,x,"data");
    return;
  }
  b.replaceChildren(); chatBody(b,s,x); o.parts=b._parts;
}
// updateSession brings session pane o up to date. The head and bar patch in place; a phone/desktop switch or a change of
// chief rebuilds the pane's content into its own element, and a change of view (chat or terminal) rebuilds the body alone.
function updateSession(o,mode){
  const p=o.p, e=o.el, s=sessOf(p.sid), x=chatCtx(s), view=chatView(s,x), hform=x.narrow+"|"+!!p.chief;
  if(!o.built || o.hform!==hform || !o.parts){
    const n=replacePaneEl(o);
    o.parts=n._body._parts; o.hform=hform; o.chatParts=null;
    focusRename(n._head);
  } else {
    const h=e.querySelector(":scope > .phead"), b=e.querySelector(":scope > .pbody");
    syncHead(h,p,s,x);
    if(o.parts.view!==view){
      swapBody(o,b,s,x);
      if(s.terminal || x.asTerm){ e.dataset.terminal="1"; shown.add(p.sid); } else delete e.dataset.terminal;
    } else patchChat(o,s,x,mode);
  }
  if(zoom===o.id && o.crumbL!==label(p)){ o.crumbL=label(p); refreshCrumbs(); }
}
// A terminal pane has no send box and no answer buttons: its keys go straight to the terminal.
// ---------- feedfold: routine clutter behind one row ----------
// Kinds that fold: inbound (a message from another session; its op-data blocks sit inside), summary (the context
// continuation), reminder, echo (a terminal command echo), notice (a task-notification the harness wrote as a turn).
// An expanded inbound row shows the whole block, wrapper tags included (m.raw). The browser key op-page-fold, {"expand":["inbound","all"]},
// sets which kinds start open.
const FOLD_KEY = "op-page-fold", FOLD_KINDS = ["inbound","summary","reminder","echo","notice"];
const ECHO_TAGS = ["<bash-input>","<bash-stdout>","<bash-stderr>","<local-command-stdout>","<local-command-stderr>","<local-command-caveat>"];
function foldStart(){
  const v=lsGet(FOLD_KEY), a=v && Array.isArray(v.expand) ? v.expand : [];
  return a.includes("all") ? new Set(FOLD_KINDS) : new Set(a.filter(k=>FOLD_KINDS.includes(k)));
}
function toggleSet(set,key){ if(set.delete(key)) return false; set.add(key); return true; }
function wireDisclosure(btn,set,key,render,flip){
  const paint=()=>{ const on=!!flip!==set.has(key); btn.setAttribute("aria-expanded",on?"true":"false"); render(on); };
  btn.addEventListener("click",()=>{ toggleSet(set,key); paint(); });
  paint();
}
function foldKind(m,s){
  if(m.kind!=="user") return "";
  const t=String(m.text||"").trimStart();
  if(!m.role || m.role==="operator" || m.role==="unverified"){
    if(t.startsWith("This session is being continued from a previous conversation")) return "summary";
    if(t.startsWith("<system-reminder>")) return "reminder";
    if(ECHO_TAGS.some(x=>t.startsWith(x))) return "echo";
    if(t.startsWith("<task-notification")) return "notice";
  }
  if(m.role==="monitor" || m.role==="external") return "inbound";
  if(m.role==="chief" || m.role==="worker" || m.role==="unverified"){
    const q=s.latest_question && s.latest_question.question;
    return q && m.text.includes(q) ? "" : "inbound";
  }
  return "";
}
const feedFlipped = new Set();   // "<session>:<n>" for a row the person tapped; it shows the opposite of its start
function foldedEntry(m,s,kind){
  const key=s.id+":"+m.n, w=el("div","feedfold"); w.dataset.n=m.n; w.dataset.kind=kind;
  const b=el("button","foldrow"); b.type="button";
  const bare=kind==="reminder"||kind==="echo" ? String(m.text||"").replace(/<\/?[a-z-]+>/g," ") : String(m.text||"");
  const sm=kind==="notice" ? /<summary>([\s\S]*?)<\/summary>/.exec(bare) : null;
  const first=(sm ? sm[1].trim() : bare.split("\n").map(x=>x.trim()).find(x=>x && !x.startsWith("<op-data-") && !x.startsWith("<task-notification")))||"";
  const who=kind==="inbound" ? (m.role==="external" ? (m.from ? "external · "+m.from : "external") : (m.from||m.role))+" · " : kind==="summary" ? "summary · " : kind==="reminder" ? "reminder · " : kind==="notice" ? "" : "terminal · ";
  b.textContent=who+first;
  b.title=first;
  const body=el("div","feedbody");
  wireDisclosure(b,feedFlipped,key,on=>{ body.replaceChildren(); if(on) body.appendChild(entryFull(m,s,true)); },foldStart().has(kind));
  w.append(b,body);
  return w;
}
// entrySender is who posted the message m of a topic window; null for a row that gets no avatar
function entrySender(m,s){
  if((m.kind!=="user" && m.kind!=="assistant") || m.parent || !pulseIsTopic(s)) return null;
  if(m.kind==="assistant") return pulseSender(s.id);
  const k=foldKind(m,s), from=m.from||"", bare=!from || from==="op" || from==="terminal" || m.role==="external";
  if(k && k!=="inbound") return null;
  return pulseSender(bare ? from : from.includes("/") ? pulseSid(from) : s.node+"/"+from,m.role);
}
function entry(m,s,plain){
  const k=foldKind(m,s), sender=plain ? null : entrySender(m,s), d=k ? foldedEntry(m,s,k) : entryFull(m,s);
  return sender ? pulseAvatar(d,sender) : d;
}
const rawOpen = new Set();   // "<session>:<n>" for a wrapped turn whose tags the person opened
// the send time: HH:MM today, date and HH:MM on an earlier day; the title holds the full local date and time
function msgTime(at){
  const t=new Date(at); if(!at || isNaN(t)) return "";
  const hm=t.toLocaleTimeString([],{hour:"2-digit",minute:"2-digit"});
  const today=t.toDateString()===new Date().toDateString();
  const sp=el("span","mtime"), i=document.createElement("i");
  i.textContent=today ? hm : t.toLocaleDateString([],{month:"short",day:"numeric",year:t.getFullYear()===new Date().getFullYear()?undefined:"numeric"})+" "+hm;
  sp.title=t.toLocaleString(); sp.appendChild(i);
  return sp.outerHTML;
}
function entryFull(m,s,raw){
  const withAssets=(d)=>{ const a=m.assets ? assetsBox(m.assets,s) : null; if(a) d.appendChild(a); return d; };
  if(m.kind==="asset") return withAssets(el("div","entry assetentry"));
  if(m.kind==="marker") return m.marker ? markerRow(m) : el("div","entry marker",esc(m.text));
  if(m.kind==="tool") return callLine(m,s);
  if(m.kind==="skill") return skillRow(m,s);
  if(m.kind==="result") return withAssets(el("div","tool fail",esc(m.text)));
  const d=el("div","msg "+(m.kind==="user"?"op":"agent"));
  stampRole(d,msgRole(m,s));
  let who;
  if(m.kind==="user") who = m.role==="chief" ? "chief of staff" : m.role==="worker" ? (m.from||"agent") : m.role==="external" ? (m.from ? "external · "+m.from : "external") : m.role==="unverified" ? "unverified" : m.role==="monitor" ? "op" : "you";
  else who = s.name;
  if(m.kind==="user"){
    const whole=raw && m.raw;
    d.innerHTML=`<div class="who">${esc(who)}${msgTime(m.at)}</div><div>${esc(whole ? m.raw : m.text)}</div>`;
    if(m.raw && !raw){
      const key=s.id+":"+m.n, tb=el("button","rawtoggle","&lt;/&gt;"); tb.type="button"; tb.title="Show the whole block, tags included";
      const txt=d.lastChild;
      wireDisclosure(tb,rawOpen,key,on=>{ txt.textContent=on?m.raw:m.text; linkRefs(txt,issueTpl(m,s)); });
      d.firstChild.appendChild(tb);
    } else linkRefs(d.lastChild,issueTpl(m,s));
  } else {
    const wh=el("div","who",esc(who)+msgTime(m.at));
    d.appendChild(wh);
    d.appendChild(agentText(m,s,wh));
    opVoice.mountSpeaker(d,m.text);
  }
  if(m.kind==="user" && m.quote && m.quote.post) d.appendChild(msgQuote(m.quote));
  if(m.kind==="user" && Array.isArray(m.images) && m.images.length) d.appendChild(entryImages(m.images,s));
  return withAssets(d);
}
// msgQuote is the passage a new post quoted, as plain text, and a link back to its source post
function msgQuote(q){
  const box=el("div","msgquote"), bq=el("blockquote"), link=el("button","quotelink");
  bq.textContent=String(q.text||"");
  link.type="button"; link.textContent="Quoted from "+(topicTitle(q.post)||q.post);
  link.addEventListener("click",()=>pulseOpenPost(q.post));
  box.append(bq,link);
  return box;
}
function streamingEntry(text,s){
  const d=el("div","msg agent streaming");
  stampRole(d,msgRole({kind:"assistant"},s));
  d.appendChild(el("div","who",esc(s.name)));
  d.appendChild(OpMarkdown.render(text).root);
  return pulseIsTopic(s) ? pulseAvatar(d,pulseSender(s.id)) : d;
}
function patchStreamingEntry(d,text,s){
  const av=d.querySelector(":scope > .avatar");
  if(!av && pulseIsTopic(s)) pulseAvatar(d,pulseSender(s.id)); else if(av && !pulseIsTopic(s)) av.remove();
  setText(d.querySelector(":scope > .who"),s.name);
  d.lastElementChild.replaceWith(OpMarkdown.render(text).root);
}

// the latest reply carries one copy button; it copies the reply as the agent wrote it
function replyCopy(m){
  const b=el("button","copybtn replycopy"); b.type="button"; b.setAttribute("aria-label","Copy reply as Markdown"); b.title="Copy reply as Markdown";
  b.addEventListener("click",()=>OpMarkdown.copy(b,m.text));
  const bar=el("div","blockbar foot"); bar.appendChild(b);
  return bar;
}
// topicHead keeps the header after a topic PM pane's bar and returns it; a pane that leads no topic has none.
function topicHead(s,bar,P){
  const rec=s.lead_of && TOP.ls.find(t=>t.id===s.lead_of);
  let h=P.head;
  if(!rec){ if(h) h.remove(); return null; }
  topBackstop();
  const tpl=REFS.urls[rec.project]||"", sig=[rec.title,rec.issue,rec.project,rec.status,rec.workflow,tpl].join("|");
  if(h && h.dataset.sig===sig) return h;
  if(!h){ h=el("details","topichead"); bar.after(h); }
  h.dataset.sig=sig;
  const t=el("div","th-title"), chips=el("div","th-chips");
  if(rec.issue){
    const a=el("a","issueref");
    a.textContent=(rec.project||"")+"#"+rec.issue;
    if(tpl){ a.href=issueHref(tpl,rec.issue); a.target="_blank"; a.rel="noopener"; }
    t.appendChild(a);
  }
  const title=rec.title||rec.id, ref=(rec.project||"")+"#"+rec.issue, rest=title.slice(ref.length);
  const n=el("span","th-name");
  n.textContent=rec.issue && title.slice(0,ref.length).toLowerCase()===ref.toLowerCase() && /^\s/.test(rest) && rest.trim() ? rest.trim() : title;
  t.appendChild(n);
  [rec.project,rec.status,rec.workflow,rec.issue?"":"no issue"].filter(Boolean).forEach(v=>{ const k=el("span","chip"); k.textContent=v; chips.appendChild(k); });
  const f=el("summary","th-fold"); f.innerHTML=JUMP_ICON;
  h.replaceChildren(f,t,chips);
  return h;
}
function issueTpl(m,s){
  const chief=s.id===chiefId();
  const topic=chief ? topModel(s).keys.get(m.n) : s.topic||s.lead_of;
  return !chief && s.project ? REFS.urls[s.project]||"" : topicTpl(topic);
}
// topicTpl is the issue template of the topic's project, the chief's for a topic without one
function topicTpl(id){
  const project=TOP.ls.find(t=>t.id===id)?.project;
  return project ? REFS.urls[project]||"" : REFS.chief;
}
const REF_BLOCK = "p,div,li,ul,ol,dl,dt,dd,table,tr,td,th,h1,h2,h3,h4,h5,h6,blockquote,pre,details,summary";
function linkRefs(root,tpl){
  const ado=tpl.includes("/_workitems/");
  const token=/(^|[^A-Za-z0-9_./#-])([A-Za-z0-9][A-Za-z0-9-]{0,40})?#([1-9][0-9]{0,6})(?![A-Za-z0-9_])/g;
  const walker=document.createTreeWalker(root,NodeFilter.SHOW_TEXT|NodeFilter.SHOW_ELEMENT), nodes=[];
  let block=null, line="";  // the text before n in its block, across inline elements, since the last line break
  for(let n=walker.nextNode();n;n=walker.nextNode()){
    if(n.nodeType===1){ if(n.matches("br,hr")) line=""; continue; }
    const b=n.parentElement.closest(REF_BLOCK);
    if(b!==block){ block=b; line=""; }
    if(!n.parentElement.closest("a,code,pre,.mdsrc")) nodes.push([n,line]);
    line+=n.data;
  }
  for(const [n,line] of nodes){
    const text=n.data, parts=document.createDocumentFragment();
    let end=0;
    for(const m of text.matchAll(token)){
      const key=m[2]&&m[2].toLowerCase(), known=key && Object.hasOwn(REFS.urls,key), start=m.index+m[1].length;
      const to=known ? REFS.urls[key] : !key || (ado && key==="ab") ? tpl : "";
      if(!to) continue;
      const before=text.slice(0,start);
      if(/https?:\/\/\S*$/i.test(before) || (ado && !key && /\b(pr|pull request)\s+$/i.test(line+before))) continue;
      const a=el("a","issueref");
      a.href=issueHref(to,m[3]);
      a.target="_blank"; a.rel="noopener noreferrer";
      a.textContent=m[0].slice(m[1].length);
      parts.append(text.slice(end,start),a);
      end=m.index+m[0].length;
    }
    if(end){ parts.append(text.slice(end)); n.replaceWith(parts); }
  }
}
// the agent's reply draws as Markdown; the Source button swaps in the exact text it sent (memory only, a reload forgets it)
const srcOn = new Set();  // "<pane id>/<entry n>" while its Source view is on
function agentText(m,s,who){
  const r = OpMarkdown.render(m.text);
  const root = r.root, key = s.id+"/"+m.n;
  if(r.mode==="html") linkRefs(root,issueTpl(m,s));
  const formatted = Array.from(root.childNodes);
  const show = on=>{
    if(on){ const pre=el("pre","mdsrc"); pre.textContent=m.text; root.replaceChildren(pre); }
    else root.replaceChildren(...formatted);
    root.dataset.view = on ? "source" : "formatted";
  };
  show(srcOn.has(key));
  if(r.mode==="html"){
    const b=el("button","srcbtn"); b.type="button";
    const label=()=>{ const on=srcOn.has(key); b.textContent=on?"Formatted":"Source"; b.setAttribute("aria-pressed",on?"true":"false"); };
    label();
    b.addEventListener("click",()=>{ show(toggleSet(srcOn,key)); label(); });
    who.appendChild(b);
    root.addEventListener("click",ev=>{ const d=root.closest(".msg"); if(d && isNarrow() && !ev.target.closest("a,button,.tablewrap") && !getSelection().toString()) d.toggleAttribute("data-tap"); });
  }
  return root;
}

// ---------- toolfold: runs of tool calls behind one row ----------
const foldOpen = new Set();     // "<session>:<first n of the run>" while a run is expanded
const callOpen = new Set();     // "<session>:<n>" while a call's detail is open
const callCache = new Map();    // "<session>:<n>" -> the node's answer for that call; a pending call is never kept
const foldKids = new Map();     // session id -> parent call id -> the entries made inside that call (legacy inline fallback)
const subagentOpen = new Set(); // "<session>:<id or n>" while a subagent panel is expanded
const subagentFull = new Set(); // "<session>:<id or n>" after tapping Show all
const subagentRaw = new Set();  // "<session>:<id or n>" while Prompt & raw result is expanded
const SUB_MAX_ITEMS = 12, SUB_MAX_CHARS = 4000;

function isSubagent(m,s,kids){
  if(m.kind!=="tool") return false;
  if(m.subagent) return true;
  const t=T[s.id];
  if(t && t.subagents && m.id && (m.id in t.subagents)) return true;
  if(kids && kids.length>0) return true;
  return m.tool==="Agent" || m.tool==="Task";
}
function subagentSummaryOf(m,s){
  const t=T[s.id];
  return (t && t.subagents && m.id && t.subagents[m.id]) || null;
}
function subagentTypeOf(m,s){
  const sum=subagentSummaryOf(m,s);
  return (sum && sum.type) || m.subagent || m.tool || "Agent";
}
function subagentDesc(m){
  const full=firstLine(m.text||"").trim();
  const pre=(m.tool||"")+":", stripped=m.tool && full.startsWith(pre) ? full.slice(pre.length).trim() : full;
  return {text:stripped||m.tool||"subagent",title:full||stripped};
}
function cutSubProse(text,max){
  if(text.length<=max) return text;
  let slice=text.slice(0,max);
  const nl=slice.lastIndexOf("\n");
  if(nl>max*0.6) slice=slice.slice(0,nl);
  return slice+"…";
}
// Two or more consecutive calls make a run; subagent calls break runs and render as their own panels.
function foldItems(entries,s,opts){
  opts=opts||{};
  const folded=!!opts.folded, kids=opts.kidsMap||new Map(), out=[];
  let run=[];
  let inside=()=>false;
  if(!folded && !opts.kidsMap){
    const ids=new Set(entries.filter(m=>m.kind==="tool" && m.id).map(m=>m.id));
    inside=m=>!!m.parent && ids.has(m.parent);
    entries.forEach(m=>{ if(inside(m)){ if(!kids.has(m.parent)) kids.set(m.parent,[]); kids.get(m.parent).push(m); } });
    foldKids.set(s.id,kids);
  }
  const kidsOf=m=>(!folded && m.id && kids.get(m.id))||[];
  const flush=()=>{ if(run.filter(m=>m.kind==="tool").length>1) out.push({run}); else run.forEach(m=>out.push({m})); run=[]; };
  entries.forEach(m=>{
    if(inside(m)) return;
    const mk=kidsOf(m);
    if(isSubagent(m,s,mk)){ flush(); out.push({sub:m,kids:mk}); return; }
    if((!folded && !opts.kidsMap && m.parent) || (m.kind==="tool" && !(m.assets && m.assets.length))) run.push(m);
    else { flush(); out.push({m}); }
  });
  flush();
  if(opts.trailing!==false && out.length && out[out.length-1].run) out[out.length-1].trailing=true;
  return out;
}
function branchWant(items,s,fs,q0,depth,subType){
  const w=[];
  items.forEach(it=>{
    if(it.sub){
      const m=it.sub, key="sub:"+m.n;
      w.push({
        key,
        sig:subagentSig(m,s,fs,q0,depth,it.kids),
        make:()=>subagentNode(m,s,depth,it.kids),
        update:el=>patchSubagent(el,m,s,depth,it.kids),
      });
    } else if(it.run){
      const busy=it.trailing && s.state==="busy";
      const calls=it.run.filter(m=>m.kind==="tool"), last=calls[calls.length-1];
      w.push({
        key:"r:"+it.run[0].n,
        sig:[s.name,busy?1:0,fs,q0&&q0.question,last&&last.n,last&&last.text,it.run.map(m=>entrySig(m,s,fs)).join(",")].join("|"),
        make:()=>foldNode(it,s),
        update:el=>patchFoldNode(el,it,s),
      });
    } else {
      const m=it.m;
      if(depth>0 && m.kind==="assistant"){
        const cut=it.cut;
        w.push({key:"m:"+m.n,sig:[entrySig(m,s,fs),subType,cut!=null?cut.length:-1].join("|"),make:()=>{ const d=subagentMsg(m,s,subType,cut); d._m=m; return d; }});
      } else {
        w.push({key:"m:"+m.n,sig:entrySig(m,s,fs),make:()=>{ const d=entry(m,s); d._m=m; return d; }});
      }
    }
  });
  return w;
}
function subagentMsg(m,s,subType,cut){
  const d=el("div","msg submsg");
  const wh=el("div","who",esc(subType||"subagent")+msgTime(m.at));
  d.appendChild(wh);
  const src=cut!=null ? Object.assign({},m,{text:cut}) : m;
  d.appendChild(agentText(src,s,wh));
  const a=m.assets ? assetsBox(m.assets,s) : null;
  if(a) d.appendChild(a);
  return d;
}
function subagentSig(m,s,fs,q0,depth,kids){
  const t=T[s.id], key=s.id+":"+(m.id||m.n), sum=subagentSummaryOf(m,s), folded=!!(t && t.folded);
  const open=subagentOpen.has(key), full=subagentFull.has(key), raw=subagentRaw.has(key);
  const sumPart=sum ? [sum.type,sum.calls,sum.total_calls,sum.entries,sum.bytes,sum.running?1:0,sum.last,sum.last_tool,sum.last_tool_n].join(",") : "";
  let bodyPart="";
  if(open){
    if(folded && m.id){
      const sub=t.subs && t.subs[m.id];
      const childSubs=sub ? sub.entries.filter(c=>isSubagent(c,s,[])).map(c=>subagentSig(c,s,fs,q0,depth+1,[])).join(";") : "";
      bodyPart=sub ? [sub.loaded?1:0,sub.first,sub.last,sub.entries.length,sub.hasEarlier?1:0,sub.early||"",sub.err||"",childSubs].join(",") : "0";
    } else {
      const kl=kids||[], km=foldKids.get(s.id)||new Map();
      const childSubs=depth<16 ? kl.filter(c=>isSubagent(c,s,km.get(c.id)||[])).map(c=>subagentSig(c,s,fs,q0,depth+1,km.get(c.id)||[])).join(";") : "";
      bodyPart="k:"+kl.length+":"+(kl.length?kl[kl.length-1].n:0)+":"+childSubs;
    }
  }
  return [m.n,m.id||"",m.subagent||"",m.text||"",m.result||"",m.resultFailed?1:0,sumPart,open?1:0,full?1:0,raw?1:0,s.state==="busy"?1:0,depth,fs,q0&&q0.question,bodyPart,REFS.rev,issueTpl(m,s)].join("|");
}
function subagentNode(m,s,depth,kids){
  const root=el("div","subagent");
  root.dataset.n=String(m.n);
  if(m.id) root.dataset.pid=m.id;
  root.dataset.depth=String(Math.min(depth,3));
  const head=el("button","subhead"); head.type="button"; head.setAttribute("aria-expanded","false");
  const typeEl=el("span","subtype"), descEl=el("span","subdesc"), countEl=el("span","subcount"), runEl=el("span","subrun","running…");
  head.append(typeEl,descEl,countEl,runEl);
  const result=el("div","callresult"), body=el("div","subbody");
  root.append(head,result,body);
  root._sub={head,typeEl,descEl,countEl,runEl,result,body,m,s,depth,kids};
  head.addEventListener("click",()=>{
    const st=root._sub, cur=sessOf(st.s.id), key=cur.id+":"+(st.m.id||st.m.n);
    if(subagentOpen.has(key)){ subagentOpen.delete(key); }
    else {
      subagentOpen.add(key);
      const t=T[cur.id];
      if(t && t.folded && st.m.id){
        queueSubagent(cur.id,st.m.id);
        refreshOpenSubagents(cur.id);
      }
    }
    patchSubagent(root,st.m,cur,st.depth,st.kids);
  });
  patchSubagent(root,m,s,depth,kids);
  return root;
}
function patchSubagent(root,m,s,depth,kids){
  const st=root._sub;
  st.m=m; st.s=s; st.depth=depth; st.kids=kids;
  root.dataset.depth=String(Math.min(depth,3));
  const t=T[s.id], folded=!!(t && t.folded), key=s.id+":"+(m.id||m.n);
  const sum=subagentSummaryOf(m,s), type=subagentTypeOf(m,s), desc=subagentDesc(m);
  setText(st.typeEl,type);
  setText(st.descEl,desc.text);
  st.descEl.title=desc.title;
  const nCalls=sum ? (sum.total_calls||sum.calls||0) : (kids||[]).filter(k=>k.kind==="tool").length;
  setText(st.countEl,nCalls ? (nCalls===1 ? "1 call" : nCalls+" calls") : "");
  st.countEl.hidden=!nCalls;
  st.runEl.hidden=!(sum && sum.running);
  setText(st.result,m.result||""); st.result.hidden=!m.result; st.result.classList.toggle("failed",!!m.resultFailed);
  const open=subagentOpen.has(key);
  st.head.setAttribute("aria-expanded",open?"true":"false");
  if(!open){
    if(st.body.childNodes.length) st.body.replaceChildren();
    return;
  }
  const bodyWant=[], fs=[...foldStart()].sort().join(), q0=s.latest_question;
  let childEntries=[];
  if(folded && m.id){
    const sub=t.subs && t.subs[m.id];
    if(sub && sub.hasEarlier){
      const es=sub.early||"";
      bodyWant.push({key:"subearlier",patch:true,sig:es,make:()=>earlierButton("earlier subearlier",es,()=>showEarlierSubagent(s.id,m.id))});
    }
    if(sub && sub.err && !sub.entries.length){
      bodyWant.push({key:"suberr",sig:sub.err,make:()=>el("div","tool",esc("conversation unavailable: "+sub.err))});
    } else if(!sub || (!sub.loaded && !sub.entries.length)){
      bodyWant.push({key:"subload",sig:"1",make:()=>el("div","tool","loading…")});
    } else {
      childEntries=sub.entries;
    }
  } else {
    childEntries=kids||[];
  }
  if(childEntries.length){
    const items=foldItems(childEntries,s,{folded,kidsMap:folded?null:(foldKids.get(s.id)||new Map())});
    let shown=items, truncated=false;
    if(!subagentFull.has(key)){
      shown=[]; let chars=0;
      for(let i=0;i<items.length;i++){
        const it=items[i];
        if(shown.length>0 && (shown.length>=SUB_MAX_ITEMS || chars>=SUB_MAX_CHARS)){ truncated=true; break; }
        if(it.m && it.m.kind==="assistant"){
          const txt=String(it.m.text||""), rem=SUB_MAX_CHARS-chars;
          if(txt.length>rem){
            const cut=cutSubProse(txt,Math.max(rem,shown.length===0?SUB_MAX_CHARS:0));
            shown.push(Object.assign({},it,{cut}));
            truncated=true;
            break;
          }
          chars+=txt.length;
        }
        shown.push(it);
      }
    }
    branchWant(shown,s,fs,q0,depth+1,type).forEach(x=>bodyWant.push(x));
    if(truncated){
      bodyWant.push({key:"submore",sig:"1",make:()=>{
        const b=el("button","submore","Show all…"); b.type="button";
        b.addEventListener("click",()=>{ subagentFull.add(key); patchSubagent(root,st.m,sessOf(st.s.id),st.depth,st.kids); });
        return b;
      }});
    }
  }
  const rawOn=subagentRaw.has(key);
  bodyWant.push({
    key:"subraw",
    sig:rawOn?"1":"0",
    make:()=>{
      const wrap=el("div","subraw-wrap"), btn=el("button","subraw","Prompt & raw result"), det=el("div","calldetail");
      btn.type="button";
      wrap._raw={btn,det};
      btn.addEventListener("click",()=>{ toggleSet(subagentRaw,key); patchSubRaw(wrap,st.m,sessOf(st.s.id),key); });
      wrap.append(btn,det);
      patchSubRaw(wrap,m,s,key);
      return wrap;
    },
    update:wrap=>patchSubRaw(wrap,m,s,key),
  });
  syncKeyed(st.body,bodyWant);
}
function patchSubRaw(wrap,m,s,key){
  const r=wrap._raw, on=subagentRaw.has(key);
  r.btn.setAttribute("aria-expanded",on?"true":"false");
  if(!on){ if(r.det.childNodes.length) r.det.replaceChildren(); return; }
  if(!r.det.childNodes.length) showCall(r.det,m,s,s.id+":"+m.n);
}
function foldNode(it,s){
  const key=s.id+":"+it.run[0].n, w=el("div","toolfold"); w.dataset.fold=key;
  const row=el("button","foldrow"); row.type="button";
  const list=el("div","foldlist");
  w._fold={key,row,list,it,s};
  row.addEventListener("click",()=>{ toggleSet(foldOpen,key); patchFoldNode(w,w._fold.it,sessOf(w._fold.s.id)); });
  w.append(row,list);
  patchFoldNode(w,it,s);
  return w;
}
function patchFoldNode(w,it,s){
  const f=w._fold; f.it=it; f.s=s;
  const calls=it.run.filter(m=>m.kind==="tool"), names=[];
  calls.forEach(m=>{ const n=m.tool||"tool"; if(!names.includes(n)) names.push(n); });
  const active=!!it.trailing && sessOf(s.id).state==="busy";
  const last=calls[calls.length-1];
  const latest=last ? firstLine(last.text||last.tool||"tool").trim().replace(/…$/,"") : "tool";
  const label=active ? calls.length+" tool calls · running "+latest+"…" : calls.length+" tool calls · "+names.join(", ");
  setText(f.row,label);
  f.row.title=label;
  w.dataset.active=active?"1":"0";
  const on=foldOpen.has(f.key);
  f.row.setAttribute("aria-expanded",on?"true":"false");
  const fs=[...foldStart()].sort().join();
  const shown=on ? it.run : [];
  syncKeyed(f.list,shown.map(m=>({
    key:"m:"+m.n,
    sig:entrySig(m,s,fs),
    make:()=>{ const d=m.kind==="tool" ? callLine(m,s) : entry(m,s); d._m=m; return d; },
  })));
}
// a loaded skill's text: one folded row with the skill's name; a tap shows the full text, as sent
const skillOpen = new Set();   // "<session>:<n>" while a skill row is expanded
function skillRow(m,s){
  const key=s.id+":"+m.n, w=el("div","skillwrap"); w.dataset.n=m.n;
  const b=mk("button","foldrow skillrow","skill · "+(m.tool||"skill")); b.type="button";
  const body=el("pre","skilltext");
  wireDisclosure(b,skillOpen,key,on=>{ body.hidden=!on; body.textContent=on?m.text:""; });
  w.append(b,body);
  return w;
}

// one call: a single line; a tap opens its command and result. A subagent call also holds what was made inside it.
function callLine(m,s){
  const key=s.id+":"+m.n, kids=(foldKids.get(s.id)||new Map()).get(m.id)||[];
  const w=el("div","callwrap"); w.dataset.n=m.n;
  const b=el("button","callline"); b.type="button";
  const nk=kids.filter(k=>k.kind==="tool").length;
  b.textContent=(m.text||m.tool||"tool")+(nk?" · "+nk+(nk===1?" call":" calls"):"");
  b.title=m.text||"";
  const body=el("div","calldetail");
  w.appendChild(b);
  if(m.result){ const r=mk("div","callresult"+(m.resultFailed?" failed":""),m.result); w.appendChild(r); }
  w.appendChild(body);
  const a=m.assets ? assetsBox(m.assets,s) : null; if(a) w.appendChild(a);
  wireDisclosure(b,callOpen,key,on=>{
    body.replaceChildren();
    if(!on) return;
    kids.forEach(k=>body.appendChild(k.kind==="tool" ? callLine(k,s) : entry(k,s)));
    const own=el("div","callown"); body.appendChild(own);
    showCall(own,m,sessOf(s.id),key);
  });
  return w;
}
function showCall(box,m,s,key){
  const r=callCache.get(key);
  if(r){ callDetail(box,r); return; }
  box.textContent="loading…";
  call(s.node,"transcript",{name:s.name,call:m.n}).then(res=>{
    const e=((res&&res.entries)||[]).find(x=>x.n===m.n);
    if(!e || e.input===undefined) return {note:"Details unavailable for this tool call."};
    if(!e.pending) callCache.set(key,e);
    return e;
  },err=>({note:"Details unavailable: "+((err&&err.message)||"request failed")})).then(r2=>callDetail(box,r2));
}
function callDetail(box,r){
  box.replaceChildren();
  if(r.note){ box.appendChild(el("div","callnote")).textContent=r.note; return; }
  if(r.failed) box.appendChild(el("span","callfailed")).textContent="failed";
  if(r.pending) box.appendChild(el("div","callnote")).textContent="running";
  [["Input",r.input],["Output",r.output]].forEach(([l,v])=>{
    box.appendChild(el("div","calllabel")).textContent=l;
    box.appendChild(el("pre","callpre")).textContent=v||"";
  });
}

// ---------- termtoggle: the Chat | Terminal toggle of a chat session ----------
// Terminal asks the node to attach the session as a follower, which moves it to its tool's terminal; Chat leaves
// the stream, and the node moves it back to its headless harness. The choice is per session and kept
// in this browser across reloads; a saved id attaches only once ps reports the session (a stub has no socket yet).
const TERM_KEY = "op-page-term";
const termOn = new Set((v=>Array.isArray(v) ? v.filter(x=>typeof x==="string" && /^[^/]+\/[^/]+$/.test(x)) : [])(lsGet(TERM_KEY))); // ids of the chat sessions showing their Terminal view
const termSeen = new Set(); // ids whose first non-stub, non-starting state was observed
function termSet(id,on){
  if(termOn.has(id)===on) return false;
  if(on) termOn.add(id); else termOn.delete(id);
  lsSet(TERM_KEY,termOn.size ? [...termOn] : null);
  return true;
}
function termViewOn(s,down,ended,gone){ return termOn.has(s.id) && !s.stub && !gone && !ended && !down; }
function termWhyNot(s,down,ended,gone){
  if(gone) return "This session is gone.";
  if(down) return "The node is unreachable.";
  if(ended) return "This session has ended; resume it to open its terminal.";
  if(s.stub) return "Waiting for the node to report this session.";
  return "";
}
function viewToggle(s,asTerm,down,ended,gone){
  const seg=el("span","seg"); seg.setAttribute("role","group"); seg.setAttribute("aria-label","View");
  const chat=el("button",null,"Chat"), tm=el("button",null,"Terminal");
  chat.type="button"; tm.type="button";
  chat.setAttribute("aria-pressed",asTerm?"false":"true"); tm.setAttribute("aria-pressed",asTerm?"true":"false");
  const why=termWhyNot(s,down,ended,gone);
  if(why && !asTerm){ tm.disabled=true; tm.title=why; }
  chat.addEventListener("click",()=>{ if(!termSet(s.id,false)) return; OpTerminal.drop(s.id); publish("ui:"+s.id); });
  tm.addEventListener("click",()=>{ if(termSet(s.id,true)) publish("ui:"+s.id); });
  seg.append(chat,tm);
  return seg;
}

// ---------- mockup: the mockup pane ----------
// A moved iframe reloads, so frames never move: each open mockup has one frame in the persistent #frames layer, beside #ws,
// and the pane's body holds an empty slot the frame is laid over. A layout, a redraw or a tile swap rebuilds slots, never frames.
// The iframe is sandboxed to scripts alone: no same-origin, so the mockup cannot reach the page, its socket or its storage.
const framesEl=document.getElementById("frames"), FRAMES=new Map();   // mockup id -> iframe
let framesHeld=0, framesRaf=0;
function newFrame(m){
  const f=document.createElement("iframe");
  f.className="mockup-frame"; f.dataset.mid=m.id; f.dataset.loads="0";
  f.setAttribute("sandbox","allow-scripts");
  f.setAttribute("referrerpolicy","no-referrer");
  f.setAttribute("allow","");
  f.addEventListener("load",()=>{ f.dataset.loads=String(+f.dataset.loads+1); f.dataset.loaded="1"; paneState(f); });
  f.dataset.loaded=""; f.src=m.url;
  framesEl.appendChild(f); FRAMES.set(m.id,f);
  return f;
}
function paneState(f){ const pe=paneEl("p:mockup:"+f.dataset.mid); if(pe) pe.dataset.state=f.dataset.loaded ? "loaded" : "loading"; }
function mockupBody(b,m){
  if(!m){ b.appendChild(el("div","empty-note","This mockup has closed.")); return; }
  const slot=el("div","mockup-slot"); slot.dataset.mid=m.id;
  b.appendChild(slot);
}
const slotsSeen=new WeakSet(), slotRO=new ResizeObserver(()=>scheduleFrames());
// syncFrames makes the layer match MOCKUPS, then lays each frame over its slot clipped to the workspace; a frame with
// no slot on screen is hidden and left alone, so it does not reload.
function syncFrames(){
  framesRaf && cancelAnimationFrame(framesRaf); framesRaf=0;
  OpTerminal.syncSlots(framesHeld>0);
  if(!MOCKUPS.length && !FRAMES.size) return;
  const ids=new Set(MOCKUPS.map(m=>m.id));
  FRAMES.forEach((f,id)=>{ if(!ids.has(id)){ f.remove(); FRAMES.delete(id); } });
  const wr=ws.getBoundingClientRect();
  MOCKUPS.forEach(m=>{
    const f=FRAMES.get(m.id)||newFrame(m);
    if(f.getAttribute("src")!==m.url){ f.dataset.loaded=""; f.src=m.url; }
    if(f.title!==m.title) f.title=m.title;
    const slot=ws.querySelector(`.mockup-slot[data-mid="${CSS.escape(m.id)}"]`);
    if(slot && !slotsSeen.has(slot)){ slotsSeen.add(slot); slotRO.observe(slot); }
    const r=slot && slot.getBoundingClientRect();
    const i=r && {l:Math.max(r.left,wr.left),t:Math.max(r.top,wr.top),r:Math.min(r.right,wr.right),b:Math.min(r.bottom,wr.bottom)};
    const on=!!(i && !framesHeld && i.r-i.l>0 && i.b-i.t>0);
    f.classList.toggle("off",!on);
    if(on){
      f.style.left=r.left+"px"; f.style.top=r.top+"px"; f.style.width=r.width+"px"; f.style.height=r.height+"px";
      f.style.clipPath=`inset(${i.t-r.top}px ${r.right-i.r}px ${r.bottom-i.b}px ${i.l-r.left}px)`;
    }
    paneState(f);
  });
}
function scheduleFrames(){ if(!framesRaf) framesRaf=requestAnimationFrame(()=>{ framesRaf=0; syncFrames(); }); }
// the workspace's size, its scroll and any pane's size or class (a gutter drag, a tile swap, a zoom) move a slot
new ResizeObserver(scheduleFrames).observe(ws);
new MutationObserver(scheduleFrames).observe(ws,{childList:true,subtree:true,attributes:true,attributeFilter:["style","class"]});
ws.addEventListener("scroll",scheduleFrames,true);
// the zoom animation moves the workspace's content: frames wait out the animation and are laid over their slots again at its end
function holdFrames(anim){ framesHeld++; syncFrames(); const done=()=>{ framesHeld--; syncFrames(); }; anim.finished.then(done,done); }
function mockupCard(m){
  const c=el("div","card mockup"); c.dataset.mid=m.id;
  c.addEventListener("click",ev=>{ if(!ev.target.closest("button") || ev.target.closest(".chead")) zoomTo("p:mockup:"+m.id,c); });
  fillMockupCard(c,m);
  return c;
}
function fillMockupCard(c,m){
  const sig=m.title; if(c._sig===sig) return; c._sig=sig;
  c.innerHTML=`<button class="chead"><span class="ct">${esc(m.title)}</span><span class="cs">Mockup</span></button>`;
}

// ---------- jump: the jump-to-latest button ----------
const JUMP_ICON='<svg viewBox="0 0 16 16" width="18" height="18" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 3.5 8 8l4.5-4.5M3.5 8 8 12.5 12.5 8"/></svg>';
// A zero-height anchor between the log and the composer: the button floats above the whole composer however tall it grows.
function jumpButton(sid){
  const w=el("div","jumpwrap"), b=el("button","jump",JUMP_ICON+'<span class="jbadge" hidden></span>');
  b.type="button"; b.hidden=true; b.dataset.sid=sid; b.title="Jump to latest"; b.setAttribute("aria-label","Jump to latest");
  b.addEventListener("click",()=>{ const log=w.parentNode.querySelector(":scope > .log"); if(log) log.scrollTop=log.scrollHeight; });
  w.appendChild(b); return w;
}

// ---------- threads: the chief's topic state ----------
// THR holds the chief's state per session: what the owner has seen of each topic, the sends the page made, and the model topModel builds.
const THR = {};   // chief session id -> {seen, mem, byN, mv, model, mk}
function thr(sid){ return THR[sid] || (THR[sid]={seen:{},mem:[],byN:{},mv:0,model:null,mk:""}); }
function thrLabel(key){
  const tt=topicTitle(key); if(tt) return tt;
  const r=S[key];
  return r ? (r.title||r.name) : key;
}
// an owner entry the page sent this load: matched by text and order, as matchPending does; null is no match, "" is General
function thrMemory(st,e){
  if(e.n in st.byN) return st.byN[e.n];
  const r=st.mem.find(g=>!g.used && e.n>g.base && g.norm===norm(e.text));
  if(!r) return null;
  r.used=true; st.byN[e.n]=r.thread;
  return r.thread;
}
function thrUnread(st,m,key){
  const seen=st.seen[key]||0;
  return (m.inb.get(key)||[]).filter(n=>n>seen).length;
}
const OpThreads = {
  live(s){ return !!s && s.id===chiefId(); },
  sync(c,s,x){
    if(!c) return;
    if(s.id!==chiefId()){ directSync(c,s,x); return; }
    if(hasChief()){ topWatch(); if(TOP.sig!==topSig()) TOP.refresh(); TOP.backstop(); }
    topicsMark(c,topModel(s));
    const comp=x.narrow && c.querySelector(":scope > form.compose");
    const to=comp && comp.querySelector(":scope > .composeto"); if(to) to.remove();
  },
  sent(s,text){
    if(!OpThreads.live(s)) return;
    const st=thr(s.id);
    st.mem.push({norm:norm(text),thread:"",base:(T[s.id]||{}).last||0,used:false}); st.mv++;
  },
};

// ---------- threads-phone: the direct-message label ----------
// A phone card other than the chief's names who the message goes to, and says what the chief will not see.
function directSync(c,s,x){
  const comp=c.querySelector(":scope > form.compose"); if(!comp) return;
  const to=comp.querySelector(":scope > .composeto"), note=comp.querySelector(":scope > .directnote");
  const cid=chiefId(), show=isNarrow() && !!cid && s.id!==cid;
  if(!show){ if(note) note.remove(); if(to && s.id!==cid && x.narrow) to.remove(); return; }
  const who=thrLabel(s.id);
  let t=to;
  if(!t){ t=el("div","composeto"); comp.insertBefore(t,comp.querySelector(":scope > .imgerr")||comp.firstChild); }
  setText(t,"Direct to "+who);
  let n=note;
  if(!n){ n=el("div","directnote"); t.after(n); }
  setText(n,"The chief does not see direct messages unless "+who+" reports them.");
}

// ---------- threads-re: the reply hint ----------
// The owner's entry carries the thread the page sent it from. Only an operator entry is believed; a worker's text names no thread.
function reOf(m){ return (!m.role || m.role==="operator") && typeof m.re==="string" ? m.re : ""; }

// ---------- threads-topics: the rail keyed by topic ----------
// Topic records drive the tree. Session windows keep their own transcripts; the aggregate log is retained for closed history.
const TOPIC_ID = /^(?:[0-9a-f]{8}-(?:[0-9a-f]{6}|[0-9a-f]{32})|[a-z0-9][a-z0-9-]{0,40}-[1-9][0-9]{0,8})$/;
function makePoller(init,{can,sig,load,onDone,pollWhen,retryUnready}){
  const st=Object.assign({ready:false,busy:false,again:false,sig:"",timer:0},init);
  async function refresh(){
    if(can && !can()) return;
    if(st.busy){ st.again=true; return; }
    st.busy=true; st.sig=sig();
    let ok=false;
    try{ await load(st); ok=true; }catch(e){}
    st.busy=false;
    if(ok) st.ready=true;
    if(onDone) onDone(st);
    if(st.again){ st.again=false; refresh(); }
  }
  function tick(){
    if(can && !can()) return;
    if((retryUnready && !st.ready && !st.busy) || st.sig!==sig()) refresh();
    backstop();
  }
  function backstop(){ if(!st.timer) st.timer=setInterval(()=>{ if(pollWhen()) refresh(); },10000); }
  st.refresh=refresh; st.tick=tick; st.backstop=backstop;
  return st;
}
const TOP = makePoller({ls:[], logs:{}, rev:0, subs:new Set()}, {
  can: ()=>!!chiefId() || MODE==="pulse" || Object.values(S).some(s=>!s.project && (s.topic||s.lead_of)),
  sig: topSig,
  load: async st=>{
    const r=await call(LOCAL,"topic.ls",{});
    st.ls=r && Array.isArray(r.topics) ? r.topics : [];
    const keys=[...st.ls.map(x=>x.id),"general"];
    if(chiefId() || MODE==="pulse" || wanted().some(id=>S[id] && S[id].lead_of)) for(const k of keys){ try{ await topLog(k); }catch(e){ /* a topic with no log yet reads as empty */ } }
  },
  onDone: st=>{ st.rev++; wanted().forEach(id=>publish("tx:"+id)); publish("topics"); },
  pollWhen: ()=>!!document.querySelector('.chat[data-topics="1"], .nodes[data-tree="topic"], .topichead, .sumbar, #modeview[data-mode="pulse"]'),
});
const topRefresh=()=>TOP.refresh(), topBackstop=()=>TOP.backstop();
function hasChief(){ const id=chiefId(); return !!id && !!S[id]; }
function topicTitle(key){ const r=TOP.ls.find(x=>x.id===key); return r ? (r.title||r.id) : ""; }
// what the page re-reads topic.ls on: any row's topic, each lead's state and last message, and the chief's last message
function topSig(){
  const cid=chiefId(), rows=Object.values(S).filter(s=>s.topic||s.lead_of)
    .map(s=>[s.id,s.topic||s.lead_of,s.project,s.lead_of ? s.state+"@"+(s.last_message_at||"") : ""].join("="));
  return rows.join(",")+"|"+(cid||"")+"|"+((cid && S[cid] && S[cid].last_message_at)||"");
}
function topWatch(){
  const check=()=>{ if(TOP.sig!==topSig()) topRefresh(); };
  if(!TOP.subs.has("sessions")){ TOP.subs.add("sessions"); subscribe("sessions",()=>{ topWatch(); check(); }); }
  Object.keys(S).forEach(id=>{ if(!TOP.subs.has(id)){ TOP.subs.add(id); subscribe("sess:"+id,check); } });
}
async function topLog(key){
// ---------- topic-log-rendering: completed worker answers ----------
  const L=TOP.logs[key] || (TOP.logs[key]={lines:[],last:0});
  for(;;){
    const r=await call(LOCAL,"topic.log",{id:key,after:L.last,limit:1000});
    const ls=r && Array.isArray(r.lines) ? r.lines : [];
    ls.forEach(l=>{ if(l.kind==="message" || l.kind==="tool" || l.kind==="event") L.lines.push(l); });
    if(ls.length) L.last=Math.max(L.last,ls[ls.length-1].n);
    if(ls.length<1000 && !(r && r.more)) return;
  }
// ---------- threads-topics: the rail keyed by topic ----------
}
function topicsMark(c,m){
  if(!hasChief()){ delete c.dataset.topics; delete c.dataset.tready; return; }
  if(c.dataset.topics!=="1") c.dataset.topics="1";
  if(TOP.ready && m.ready && c.dataset.tready!=="1") c.dataset.tready="1";
}
const topKey = v => typeof v==="string" && TOPIC_ID.test(v) ? v : "";
function topModel(s){
// ---------- topic-log-rendering: completed worker answers ----------
  const st=thr(s.id), t=T[s.id], es=t && Array.isArray(t.entries) ? t.entries : [];
  const mk=[es.length, es.length?es[0].n:0, es.length?es[es.length-1].n:0, st.mv, TOP.rev, "T"].join();
  if(st.model && st.mk===mk) return st.model;
  const keys=new Map(), inb=new Map();
  let burst=[], cur=null;
  es.forEach(e=>{
    if(e.kind!=="user"){
      if(burst.length){ cur=burst.every(b=>b && b===burst[0]) ? burst[0] : ""; burst=[]; }
      keys.set(e.n,cur||"general");
      return;
    }
    const owner=!e.role || e.role==="operator";
    let k="";
    if(owner){
      if(foldKind(e,s)){ keys.set(e.n,cur||"general"); return; }
      let tag=topKey(e.topic) || topKey(reOf(e)); if(!tag) tag=thrMemory(st,e);
      k = tag===null ? (!burst.length && cur ? cur : "") : topKey(tag);
    } else k=topKey(e.topic);
    burst.push(k); keys.set(e.n,k||"general");
    if(!owner){ const ck=k||"general"; if(!inb.has(ck)) inb.set(ck,[]); inb.get(ck).push(e.n); }
  });
  const m={keys,inb,lastN:es.length?es[es.length-1].n:0,ready:TOP.ready || (!!t && Array.isArray(t.entries) && !(t.err && !es.length))};
  st.model=m; st.mk=mk;
  return m;
}

// ---------- file: the file pane ----------
// Content comes from /files/<token>/<name>, which the node serves as inert text, an image or a PDF; text is drawn with textContent only.
const FILE_SRC=new Set();          // file ids whose Markdown shows as source
const FILE_TEXT_CAP=2<<20, FILE_BIN_SNIFF=8192;
const FILE_IMG=/\.(png|jpe?g|gif|webp|avif|ico|bmp|svg)$/i;
function fileSize(n){ return n<1024 ? n+" B" : n<1048576 ? (n/1024).toFixed(1)+" KiB" : (n/1048576).toFixed(1)+" MiB"; }
function fileBody(b,f,fid){
  const done=()=>{ const q=paneEl("p:file:"+fid); if(q) q.dataset.state="loaded"; };
  if(!f){ b.appendChild(el("div","empty-note","This file has closed.")); return; }
  if(/\.pdf$/i.test(f.name)){
    const fr=el("iframe","file-pdf"); fr.setAttribute("referrerpolicy","no-referrer"); fr.setAttribute("allow","");
    fr.addEventListener("load",done); fr.src=f.url; b.appendChild(fr); return;
  }
  if(FILE_IMG.test(f.name)){
    const im=el("img","file-img"); im.alt=f.name; im.addEventListener("load",done); im.addEventListener("error",done);
    im.src=f.url; b.appendChild(im); return;
  }
  const note=el("div","empty-note","Loading…"); b.appendChild(note);
  fetch(f.url,{credentials:"same-origin",cache:"no-store"}).then(async r=>{
    if(!r.ok) throw new Error(r.status===401 ? "This file link has ended. Tap ⟳ to reload." : "Cannot read the file ("+r.status+").");
    return r.text();
  }).then(text=>{
    const cur=fileOf(fid); if(!cur || cur.url!==f.url) return;
    b.replaceChildren();
    if(text.slice(0,FILE_BIN_SNIFF).includes("\u0000")){ b.appendChild(el("div","empty-note","Binary file · "+fileSize(f.size))); return; }
    if(/\.(md|markdown)$/i.test(f.name) && !FILE_SRC.has(fid) && window.OpMarkdown){
      const wrap=el("div","file-md msg"); wrap.appendChild(OpMarkdown.render(text,{maxChars:512*1024,maxNodes:20000}).root); b.appendChild(wrap); return;
    }
    b.appendChild(fileLines(text,f));
  }).catch(e=>{
    b.replaceChildren(el("div","empty-note")); b.firstChild.textContent=(e&&e.message)||"Cannot read the file.";
  }).finally(done);
}
// line-numbered text: the gutter is a separate column that cannot be selected
function fileLines(text,f){
  const cut=text.length>FILE_TEXT_CAP, shown=cut?text.slice(0,FILE_TEXT_CAP):text;
  const lines=shown.split("\n"); if(lines.length>1 && lines[lines.length-1]==="") lines.pop();
  const w=el("div","file-code");
  if(cut) w.appendChild(el("div","file-cut","Showing the first 2 MiB of "+fileSize(f.size)+"."));
  const g=el("div","file-gutter"), c=el("pre","file-text");
  g.setAttribute("aria-hidden","true");
  g.textContent=lines.map((_,i)=>i+1).join("\n");
  c.textContent=lines.join("\n");
  const row=el("div","file-rows"); row.append(g,c); w.appendChild(row);
  return w;
}
function fileCard(f){
  const c=el("div","card file"); c.dataset.fid=f.id;
  c.addEventListener("click",ev=>{ if(!ev.target.closest("button") || ev.target.closest(".chead")) zoomTo("p:file:"+f.id,c); });
  fillFileCard(c,f);
  return c;
}
function fillFileCard(c,f){
  const sig=f.name+"\n"+f.host+"\n"+f.path; if(c._sig===sig) return; c._sig=sig;
  c.innerHTML=`<button class="chead"><span class="ct">${esc(f.name)}</span><span class="cs">${esc(f.host===LOCAL?"File":f.host)}</span></button>`;
}
