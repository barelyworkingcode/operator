"use strict";
// ---------- new-session: new session ----------
// The page sends only a project name, or dir and tool.name, or a new project's name, dir and tool; the node decides everything else.
let lastPick="local";
const pickable=n=>n.online && !isDown(n.name);
// + New opens on the node picked last this page life while it can still start a session, else on local
function lastNode(){ const n=NODES.find(x=>x.name===lastPick); return n && pickable(n) ? lastPick : "local"; }
function openPicker(node){
  if(window.panelCloseAll) window.panelCloseAll();
  closePicker({focus:false});
  lastPick=node;
  const seq=++nsSeq;
  ns={node,state:"loading",tools:[],home:"",start:"",tool:"",config:"",dir:"",err:null,seq,projects:[],pick:"none",sel:"",q:"",np:{name:"",dir:"",tool:""},local:node==="local",ui:null};
  mountPicker();
  pickerDraw();
  // an older node answers project.ls with unknown_method; any refusal leaves the list empty and the folder section shows
// ---------- picker: the project cards ----------
  const n=NODES.find(x=>x.name===node), place=n&&n.kind==="container"&&n.parent?n.parent:node;
  const projects=call("local","project.ls",{}).then(r=>{
    const target=node==="local"?((r&&r.node)||""):node;
    return ((r&&r.projects)||[]).filter(p=>{
      if(p.allowed_hosts&&p.allowed_hosts.length&&!p.allowed_hosts.includes(place)) return false;
      return p.node ? (!!target && p.node===target) : (node==="local" || p.git===true);
    }).map(p=>({name:p.name,dir:p.dir,tool:p.tool,config:p.config,git:p.git,isolation:p.isolation,workers:p.workers}));
  },()=>[]);
// ---------- new-session: new session ----------
  Promise.all([call(node,"tools",{}),projects]).then(([r,list])=>{
    if(!ns||ns.seq!==seq) return;
    ns.tools=((r&&r.tools)||[]).filter(t=>t.status!=="missing"); ns.home=(r&&r.home)||""; ns.start=(r&&r.start)||"";
    ns.tool=ns.tools.length?ns.tools[0].name:""; ns.config=defaultConfig(ns.tool); ns.dir=toolDir(ns.tool); ns.np.tool=ns.tool;
    ns.projects=list; ns.pick=list.length?"project":"folder"; ns.sel=list.length?list[0].name:"";
    ns.state="ready"; pickerDraw();
  }).catch(e=>{
    if(!ns||ns.seq!==seq) return;
    ns.err=refusal(e); ns.state="error"; pickerDraw();
  });
}
// the folder a tool starts in: its recorded dir, else the node's start folder (never home: a tool there asks for Desktop and Photos)
// the configuration a tool starts with: its default, else the first; "" for a tool with none
function defaultConfig(name){ const t=ns.tools.find(x=>x.name===name), c=(t&&t.configs)||[]; return t&&t.default&&c.some(x=>x.name===t.default)?t.default:(c.length?c[0].name:""); }
function toolDir(name){ const t=ns.tools.find(x=>x.name===name); return (t&&t.dir)||ns.start; }
// ---------- refusal: how a refused call reads ----------
function refusal(e){ return {message:(e&&e.message)||"failed",hint:(e&&e.hint)||""}; }
function refusalText(e){ const r=refusal(e); return r.message+(r.hint?" · "+r.hint:""); }
function errBox(err){
  const d=el("div","nerr");
  d.append(el("div","msg",esc(err.message)));
  if(err.hint) d.append(el("div","hint",esc(err.hint)));
  return d;
}
// ---------- new-session: the new session form ----------
// The popup is built once per open and updated in place by pickerDraw, so typing, caret and focus survive a poll.
function mountPicker(){
  const node=ns.node;
  const back=el("div","pickback"); back.dataset.picker="";
  const f=el("form","newsess pick"); f.setAttribute("role","dialog"); f.setAttribute("aria-modal","true");
  f.setAttribute("aria-labelledby","pickTitle"); f.tabIndex=-1; f.dataset.node=node;
  const hd=el("div","pkhd"); const h=el("h2",null,"Start on "+esc(node)); h.id="pickTitle";
  const x=el("button","pkx","✕"); x.type="button"; x.dataset.act="close"; x.setAttribute("aria-label","Close");
  hd.append(h,x);
  const nodes=el("div","tools nodes-pick"); nodes.setAttribute("role","group"); nodes.setAttribute("aria-label","Node");
  NODES.filter(pickable).forEach(n=>{
    const b=el("button","tool pnode",esc(n.name)); b.type="button"; b.dataset.node=n.name;
    b.setAttribute("aria-pressed",String(n.name===node));
    b.addEventListener("click",()=>{ if(n.name!==node) openPicker(n.name); });
    nodes.appendChild(b);
  });
  const bd=el("div","pkbd");
  const loading=el("div","empty-note","Loading tools…");
  const main=el("div","pkmain"); main.hidden=true;
  const err=el("div","pkerr");
  bd.append(loading,main,err);
  const ft=el("div","pkft");
  const cancel=el("button","btn","Cancel"); cancel.type="button"; cancel.dataset.act="cancel";
  const go=el("button","btn primary","Start"); go.type="submit"; go.disabled=true;
  ft.append(cancel,go);
  f.append(hd,nodes,bd,ft); back.appendChild(f);
  document.body.appendChild(back);
  const hdr=document.querySelector("header.top"); if(hdr) hdr.inert=true;
  ws.inert=true;
  ns.ui={back,form:f,loading,main,err,go,built:false};
  const close=()=>closePicker();
  x.addEventListener("click",close); cancel.addEventListener("click",close);
  back.addEventListener("click",ev=>{ if(ev.target===back) closePicker(); });
  f.addEventListener("submit",ev=>{ ev.preventDefault(); submitPicker(); });
  f.focus();
}
// a chip row for the node's tools; set(name) marks the pressed one
function toolChips(cls,label,onPick){
  const tl=el("div","tools"); tl.setAttribute("role","group"); tl.setAttribute("aria-label",label);
  ns.tools.forEach(t=>{
    const b=el("button",cls,esc(t.name)+(t.terminal?` <span class="chip terminal">terminal</span>`:""));
    b.type="button"; b.dataset.tool=t.name;
    b.addEventListener("click",()=>{ if(ns.state==="ready") onPick(t.name); });
    tl.appendChild(b);
  });
  return tl;
}
function noToolsNote(){
  return el("div","empty-note",`No tools recorded on ${esc(ns.node)}.<div class="hint">from the controller: op tool add &lt;host&gt; &lt;tool&gt;, or on that machine: op tool add local &lt;tool&gt;</div>`);
}
function textField(name,label,ph,onInput){
  const i=el("input"); i.name=name; i.type="text"; i.placeholder=ph;
  i.autocomplete="off"; i.autocapitalize="off"; i.spellcheck=false; i.setAttribute("aria-label",label);
  i.addEventListener("input",()=>onInput(i.value));
  return i;
}
function setPick(p){ ns.pick=p; ns.err=null; pickerDraw(); }
function buildPickerBody(){
  const u=ns.ui, m=u.main;
  // projects section
  const sec=el("div","pksec");
  sec.append(el("div","lbl","Projects"));
  const q=el("input"); q.type="search"; q.name="q"; q.placeholder="Search projects…"; q.autocomplete="off"; q.spellcheck=false;
  q.setAttribute("aria-label","Search projects");
  q.addEventListener("input",()=>{ ns.q=q.value; pickerDraw(); });
  const grid=el("div","projs"); grid.setAttribute("role","group"); grid.setAttribute("aria-label","Project");
  const nomatch=el("div","empty-note","No project matches."); nomatch.dataset.nomatch=""; nomatch.hidden=true;
  const nc=el("button","proj newproj",`<span class="pname">New project…</span><span class="pdir">name, folder, tool</span>`);
  nc.type="button"; nc.dataset.newproject=""; nc.addEventListener("click",()=>{ if(ns.state==="ready") setPick("new"); });
  const nf=el("div","newfields");
  const pn=textField("pname","Project name","name",v=>{ ns.np.name=v; pickerDraw(); });
  const pd=textField("pdir","Project folder","~/folder or /absolute/path",v=>{ ns.np.dir=v; pickerDraw(); });
  const pchips=ns.tools.length?toolChips("ptool","Project tool",t=>{ ns.np.tool=t; pickerDraw(); }):noToolsNote();
  nf.append(pn,pd,pchips);
  sec.append(q,grid,nomatch,nc,nf);
  // folder section
  const fsec=el("div","pksec");
  const flbl=el("div","lbl","Or just a folder");
  const fchips=ns.tools.length?toolChips("tool","Tool",t=>{ if(ns.dir===toolDir(ns.tool)) ns.dir=toolDir(t); ns.tool=t; ns.config=defaultConfig(t); ns.pick="folder"; ns.err=null; pickerDraw(); }):noToolsNote();
  const dir=textField("dir","Folder","Folder on "+ns.node,v=>{ ns.dir=v; ns.pick="folder"; ns.err=null; pickerDraw(); });
  dir.addEventListener("focus",()=>{ if(ns.state==="ready" && ns.pick!=="folder"){ ns.pick="folder"; ns.err=null; pickerDraw(); } });
  const cfgs=el("div","tools cfgs"); cfgs.setAttribute("role","group"); cfgs.setAttribute("aria-label","Configuration");
  const cfgSecrets=el("div","hint"); cfgSecrets.dataset.cfgsecrets="";
  fsec.append(flbl,fchips,cfgs,cfgSecrets,dir);
  m.append(sec,fsec);
  Object.assign(u,{built:true,sec,q,grid,nomatch,nc,nf,pn,pd,pchips,flbl,fchips,cfgs,cfgSecrets,dir,cards:null});
}
// ---------- picker: the project cards ----------
function pickerCards(){
  const u=ns.ui;
  if(u.cards && u.cards.length===ns.projects.length) return;
  u.grid.textContent="";
  u.cards=ns.projects.map(p=>{
    const b=el("button","proj",`<span class="pname">${esc(p.name)}</span><span class="pbadges">${p.isolation==="vm"?'<i class="piso" title="runs in its own VM">VM</i>':""}${p.workers?`<i class="pworkers" title="project worker mode">${esc(p.workers)}</i>`:""}<i class="ptool">${esc(toolLabel(p.tool||"",p.config))}</i></span><span class="pdir">${esc(p.dir)}</span>`);
    b.type="button"; b.dataset.project=p.name;
    b.addEventListener("click",()=>{ if(ns.state!=="ready") return; ns.sel=p.name; setPick("project"); });
    u.grid.appendChild(b);
    return b;
  });
}
// ---------- new-session: the new session form ----------
function pickerDraw(){
  const u=ns&&ns.ui; if(!u) return;
  const st=ns.state, ready=st==="ready"||st==="starting"||st==="saving", busy=st!=="ready";
  if(ready && !u.built) buildPickerBody();
  u.form.dataset.state=st; u.form.dataset.pick=ns.pick;
  u.loading.hidden=st!=="loading"; u.main.hidden=!ready;
  u.err.textContent=""; if(ns.err) u.err.appendChild(errBox(ns.err));
  if(!ready){ u.go.disabled=true; return; }
  pickerCards();
  const hasProj=ns.projects.length>0, showSec=hasProj||ns.local, q=ns.q.trim().toLowerCase();
  u.sec.hidden=!showSec; u.flbl.hidden=!showSec; u.q.hidden=!hasProj; u.nc.hidden=!ns.local;
  let shown=0;
  u.cards.forEach((b,i)=>{
    const name=ns.projects[i].name, hit=!q||name.toLowerCase().includes(q);
    b.hidden=!hit; if(hit) shown++;
    b.setAttribute("aria-pressed",String(ns.pick==="project"&&ns.sel===name)); b.disabled=busy;
  });
  // a selected card the search hides leaves nothing selected, and clearing the search does not bring it back
  if(ns.pick==="project"){
    const i=ns.projects.findIndex(p=>p.name===ns.sel);
    if(i<0 || u.cards[i].hidden){ ns.pick="none"; u.form.dataset.pick="none"; if(i>=0) u.cards[i].setAttribute("aria-pressed","false"); }
  }
  u.nomatch.hidden=!(hasProj&&q&&shown===0);
  u.nc.setAttribute("aria-pressed",String(ns.pick==="new")); u.nc.disabled=busy;
  u.nf.hidden=!(ns.local&&ns.pick==="new");
  if(u.pn.value!==ns.np.name) u.pn.value=ns.np.name;
  if(u.pd.value!==ns.np.dir) u.pd.value=ns.np.dir;
  if(u.q.value!==ns.q) u.q.value=ns.q;
  if(u.dir.value!==ns.dir) u.dir.value=ns.dir;
  u.pn.disabled=u.pd.disabled=u.q.disabled=u.dir.disabled=busy;
  u.pchips.querySelectorAll("button.ptool").forEach(b=>{ b.setAttribute("aria-pressed",String(ns.np.tool===b.dataset.tool)); b.disabled=busy; });
  u.fchips.querySelectorAll("button.tool").forEach(b=>{ b.setAttribute("aria-pressed",String(ns.tool===b.dataset.tool)); b.disabled=busy; });
  drawConfigs(u,busy);
  const label=ns.pick==="project"?"Start "+ns.sel:ns.pick==="new"?"Create project":"Start";
  if(u.go.textContent!==label) u.go.textContent=label;
  u.go.disabled=busy || ns.pick==="none"
    || (ns.pick==="folder" && (!ns.tool||!ns.dir.trim()))
    || (ns.pick==="new" && (!ns.np.name.trim()||!ns.np.dir.trim()||!ns.np.tool));
}
// one choice per configuration of the chosen tool, the default preselected; the chosen one's secret names, never values
function drawConfigs(u,busy){
  const t=ns.tools.find(x=>x.name===ns.tool), list=(t&&t.configs)||[];
  const key=ns.tool+"\n"+list.map(c=>c.name).join("\n");
  if(u.cfgsKey!==key){
    u.cfgsKey=key; u.cfgs.textContent="";
    list.forEach(c=>{
      const b=el("button","tool",esc(c.name)+(c.name===t.default?` <span class="chip">default</span>`:""));
      b.type="button"; b.dataset.config=c.name; b.setAttribute("role","radio");
      b.addEventListener("click",()=>{ if(ns.state==="ready"){ ns.config=c.name; ns.pick="folder"; ns.err=null; pickerDraw(); } });
      u.cfgs.appendChild(b);
    });
  }
  u.cfgs.hidden=!list.length;
  u.cfgs.querySelectorAll("button").forEach(b=>{ const on=ns.config===b.dataset.config; b.setAttribute("aria-checked",String(on)); b.setAttribute("aria-pressed",String(on)); b.disabled=busy; });
  const cur=list.find(c=>c.name===ns.config), sec=(cur&&cur.secrets)||[];
  u.cfgSecrets.hidden=!sec.length;
  u.cfgSecrets.textContent=sec.length?ns.config+" needs these bound secrets: "+sec.join(", "):"";
}
function submitPicker(){
  if(!ns || ns.state!=="ready") return;
  if(ns.pick==="project" && ns.sel) startProject(ns.sel);
  else if(ns.pick==="folder") startSess();
  else if(ns.pick==="new") createProject();
}
function closePicker(opts){
  const cur=ns, u=cur&&cur.ui;
  if(!cur) return;
  ns=null;
  if(u){
    u.back.remove();
    const hdr=document.querySelector("header.top"); if(hdr) hdr.inert=false;
    ws.inert=false;
    if(!opts||opts.focus!==false){
      const b=[...document.querySelectorAll("button.newsess")].find(x=>x.getAttribute("aria-label")==="New session on "+cur.node && x.offsetParent);
      const nb=b||document.querySelector('[data-act="new-session"]'); if(nb) nb.focus();
    }
  }
}
// Escape closes the popup and stops there: page.js would otherwise zoom out, also from inside a field
window.addEventListener("keydown",ev=>{
  if(ev.key!=="Escape" || !ns || !ns.ui) return;
  ev.preventDefault(); ev.stopPropagation(); closePicker();
},true);
async function createProject(){
  if(!ns || ns.state!=="ready") return;
  const cur=ns, node=cur.node, p={name:cur.np.name.trim(),dir:cur.np.dir.trim(),tool:cur.np.tool};
  cur.state="saving"; cur.err=null; pickerDraw();
  try{
    await call(node,"project.put",{project:p,create:true});
    if(ns!==cur) return;
    cur.projects.push({name:p.name,dir:p.dir,tool:p.tool});
    cur.pick="project"; cur.sel=p.name; cur.q=""; cur.np={name:"",dir:"",tool:cur.tool};
    cur.state="ready"; pickerDraw();
  }catch(e){
    if(ns!==cur) return;
    cur.state="ready"; cur.err=refusal(e); pickerDraw();
  }
}
async function startProject(name){
  if(!ns || ns.state!=="ready") return;
  const cur=ns, node=cur.node;
  cur.state="starting"; cur.err=null; pickerDraw();
  try{
    const r=await call(node,"start",{project:name});
    if(ns===cur) closePicker({focus:false});
    await loadPs(node);
    if(r && r.name) openPane((r.host||node)+"/"+r.name);
  }catch(e){
    if(ns!==cur) return;
    cur.state="ready"; cur.err=refusal(e); pickerDraw();
  }
}
async function startSess(){
  if(!ns || ns.state!=="ready" || !ns.tool || !ns.dir.trim()) return;
  const cur=ns, node=cur.node;
  cur.state="starting"; cur.err=null; pickerDraw();
  try{
    const r=await call(node,"start",{dir:cur.dir.trim(),tool:cur.config?{name:cur.tool,config:cur.config}:{name:cur.tool}});
    if(ns===cur) closePicker({focus:false});
    await loadPs(node);
    if(r && r.name) openPane((r.host||node)+"/"+r.name);
  }catch(e){
    if(ns!==cur) return;
    cur.state="ready"; cur.err=refusal(e); pickerDraw();
  }
}

// ---------- actions ----------
// auto: the chief asked for the pane, not the owner
function openPane(id,auto){
  if(!auto) countUse("open.session");
  if(MODE!=="workspace") setMode("workspace");
  sideOpen=false;
  if(id===chiefId()){ zoomTo("p:"+id); return; }
  if(!open.includes(id)){ open.push(id); save(); }
  loadTranscript(id);
  if(isNarrow()){ zoom="p:"+id; return layout(); }
  if(zoom!=="root" && !find(find(tree(),zoom).at(-1),"p:"+id)) zoom="root";
  layout(); flash("p:"+id);
}
// clearable: an ended terminal session on a reachable node; the node enforces the same rule
function clearable(s){ return !!s && !!s.terminal && !s.gone && isEnded(s) && !isDown(s.node); }
let clearing=false;
function dropCleared(s){ open=open.filter(x=>x!==s.id); save(); publish("layout","ui:nodes","sess:"+s.id,"sessions"); delete S[s.id]; delete T[s.id]; termSet(s.id,false); if(zoom==="p:"+s.id||!find(tree(),zoom)) zoom="root"; }
function clearOne(s){
  return act(s,"clear",{name:s.name},"Cleared "+s.id+".",{hint:true,noTx:true,onOk:()=>dropCleared(s)});
}
async function clearEnded(){
  if(clearing) return;
  const rows=Object.values(S).filter(clearable);
  if(!rows.length) return;
  clearing=true; publish("ui:nodes");
  const res=await Promise.all(rows.map(s=>call(s.node,"clear",{name:s.name}).then(()=>null,e=>e||{})));
  let n=0, bad=[];
  res.forEach((e,i)=>{ if(e===null){ n++; dropCleared(rows[i]); } else bad.push(e); });
  toast(bad.length?"Cleared "+n+"; "+bad.length+" refused: "+refusalText(bad[0]):"Cleared "+n+".");
  clearing=false; publish("ui:nodes");
  new Set(rows.map(s=>s.node)).forEach(loadPs);
}
// the session id of a pane id; "" for a file or mockup pane
function paneSid(pid){ return /^p:(file|mockup):/.test(pid) ? "" : pid.slice(2); }
function draggable(pid){
  const x=pid.slice(2);
  if(x.startsWith("file:")) return !!fileOf(x.slice(5));
  if(x.startsWith("mockup:")) return !!mockupOf(x.slice(7));
  return open.includes(x) && x!==chiefId();
}
// swap two panes of the sessions area and keep open in the new session order; each split whose leaf set changes takes its stored sizes to its new key. No layout.
function swapOpen(a,b){
  const ids=areaPanes().map(p=>p.id), i=ids.indexOf(a), j=ids.indexOf(b);
  if(i<0 || j<0 || i===j) return false;
  const before=splitKeys();
  [ids[i],ids[j]]=[ids[j],ids[i]]; paneOrder=ids;
  const ss=ids.map(paneSid).filter(Boolean); let k=0;
  open=open.map(x=>ss.includes(x) ? ss[k++] : x); save();
  const after=splitKeys(), m=loadSizes(), moved={};
  Object.keys(before).forEach(id=>{
    const o=before[id], n=after[id];
    if(n===undefined || n===o) return;
    if(m[o]!==undefined) moved[n]=m[o]; else delete m[n];
    delete m[o];
  });
  storeSizes(Object.assign(m,moved));
  ws.dataset.swaps=String(+ws.dataset.swaps+1);
  return true;
}
function splitKeys(){ const m={}; (function walk(n){ if(!n.kids) return; m[n.id]=sizeKey(n); n.kids.forEach(walk); })(baseTree()); return m; }
function commitSwap(a,b){
  if(!swapOpen(a,b)) return;
  const name=pid=>paneSid(pid)||label(areaPanes().find(p=>p.id===pid)||{});
  toast("Swapped "+name(a)+" and "+name(b)+".");
  layout();
}
// the session pane next to sid in open order: its id; undefined past either end; null when it is not rendered now
function neighbour(sid,dir){
  const order=open.filter(id=>id!==chiefId()), k=order.indexOf(sid)+dir;
  if(order.indexOf(sid)<0 || k<0 || k>=order.length) return undefined;
  const id=order[k];
  const shownNow=[...ws.querySelectorAll(".pane[data-kind=session][data-id], .tile[data-id]")].some(n=>n.dataset.id==="p:"+id);
  return shownNow ? id : null;
}
// Alt+Up and Alt+Down on a focused session header or tile swap it with the previous or next session pane
function paneKey(ev){
  if(paneDrag || isNarrow() || !ev.altKey || ev.ctrlKey || ev.metaKey || ev.shiftKey) return;
  const dir=ev.key==="ArrowUp" ? -1 : ev.key==="ArrowDown" ? 1 : 0;
  const t=ev.target;
  if(!dir || !t.classList || !(t.classList.contains("phead") || t.classList.contains("tile"))) return;
  const pe=t.classList.contains("tile") ? t : t.closest(".pane[data-id]");
  const sid=pe && paneSid(pe.dataset.id);
  if(!sid || !draggable("p:"+sid)) return;
  ev.preventDefault();
  const n=neighbour(sid,dir);
  if(n===undefined) toast(dir<0 ? "Already the first pane." : "Already the last pane.");
  else if(n) commitSwap("p:"+sid,"p:"+n);
}
ws.addEventListener("keydown",paneKey);

// ---------- swipedelete: swipe a session row left on the Node list to delete it ----------
// The node's kill stops a running session itself; the chief row never gets the button.
let swiped=null;
function swipeRow(s,row,isChief){
  if(isChief) return row;
  const wrap=el("div","swrap"+(swiped===s.id?" swiped":"")); wrap.dataset.swipe=s.id;
  const del=el("button","sdel","Delete"); del.type="button"; del.dataset.act="delete-session";
  del.setAttribute("aria-label","Delete "+titleOf(s,false)); del.disabled=!!busyAct[s.id]||isDown(s.node);
  const sid=s.id;
  del.addEventListener("click",ev=>{ ev.stopPropagation(); deleteSession(sessOf(sid)); });
  wrap.append(row,del);
  let x0=null,y0=0;
  wrap.addEventListener("touchstart",ev=>{ const t=ev.touches[0]; x0=t.clientX; y0=t.clientY; },{passive:true});
  wrap.addEventListener("touchend",ev=>{
    if(x0===null) return;
    const t=ev.changedTouches[0], dx=t.clientX-x0, dy=t.clientY-y0; x0=null;
    if(Math.abs(dx)<30 || Math.abs(dx)<Math.abs(dy)*1.5) return;
    const want = dx<0 ? s.id : null;
    if(swiped===want) return;
    swiped=want; ev.preventDefault(); publish("ui:nodes");
  });
  return wrap;
}
document.addEventListener("pointerdown",ev=>{
  if(swiped && !(ev.target.closest && ev.target.closest(".swrap.swiped"))){ swiped=null; publish("ui:nodes"); }
});
function deleteSession(s){
  return act(s,"kill",{name:s.name},"Deleted "+s.id+".",{hint:true,noTx:true,onOk:()=>{ swiped=null; dropCleared(s); }});
}
// ---------- swap: swapping panes by drag ----------
let swallowClick=false;
function paneEl(pid){ return [...ws.querySelectorAll(".pane[data-id], .tile[data-id]")].find(n=>n.dataset.id===pid)||null; }
// a source or target that left open, went gone, or ended since the pointer went down
function dragStale(d){
  const bad=(pid,ended0)=>{ const sid=paneSid(pid); if(!sid || !open.includes(sid)) return !draggable(pid); const s=sessOf(sid); return !!s.gone || (isEnded(s) && !ended0); };
  if(bad(d.pid,d.ended0)) return true;
  return !!d.over && (!d.over.isConnected || bad(d.over.dataset.id,d.overEnded0));
}
function dragDown(ev){
  if(isNarrow() || !ev.isPrimary || (ev.pointerType==="mouse" && ev.button)) return;
  const h=ev.target.closest(".phead"), t=ev.target.closest(".tile");
  let src=null;
  if(h && !ev.target.closest("button,.mark-detail")) src=h.closest(".pane[data-id]");
  else if(!h && t) src=t;
  const pid=src && src.dataset.id;
  if(!pid || !draggable(pid)) return;
  dropDrag();
  const sid=paneSid(pid);
  paneDrag={sid,pid,pointerId:ev.pointerId,x0:ev.clientX,y0:ev.clientY,on:false,over:null,ghost:null,ended0:!!sid && isEnded(sessOf(sid)),overEnded0:false};
}
function startDrag(ev){
  const d=paneDrag, src=paneEl(d.pid);
  if(!src || dragStale(d)){ endDrag(false); return; }
  d.on=true;
  ws.dataset.drag="on"; document.body.classList.add("swapping");
  src.classList.add("swap-src");
  try{ src.setPointerCapture(ev.pointerId); }catch(e){}
  const sel=getSelection(); if(sel) sel.removeAllRanges();
  const g=el("div","dragghost"); g.setAttribute("aria-hidden","true");
  g.style.position="fixed"; g.style.pointerEvents="none";
  g.textContent=(src.querySelector(".ptitle")||src.querySelector(".tname")||{}).textContent||d.pid;
  document.body.appendChild(g); d.ghost=g;
}
function overTarget(ev){
  const d=paneDrag;
  const n=document.elementFromPoint(ev.clientX,ev.clientY);
  const pe=n && ws.contains(n) ? n.closest(".pane[data-id], .tile[data-id]") : null;
  const pid=pe && pe.dataset.id;
  const ok=!!pid && pid!==d.pid && draggable(pid);
  const next=ok ? pe : null;
  if(next===d.over) return;
  if(d.over) d.over.classList.remove("swap-target");
  d.over=next;
  if(next){ next.classList.add("swap-target"); const sid=paneSid(pid); d.overEnded0=!!sid && isEnded(sessOf(sid)); }
}
function moveDrag(ev){
  const d=paneDrag;
  if(!d || ev.pointerId!==d.pointerId) return;
  if(!d.on){
    if(Math.hypot(ev.clientX-d.x0,ev.clientY-d.y0)<DRAG_PX) return;
    startDrag(ev);
    if(!paneDrag) return;
  }
  ev.preventDefault();
  d.ghost.style.left=(ev.clientX-d.ghost.offsetWidth/2)+"px";
  d.ghost.style.top=(ev.clientY-d.ghost.offsetHeight/2)+"px";
  overTarget(ev);
}
function upDrag(ev){
  const d=paneDrag;
  if(!d || ev.pointerId!==d.pointerId) return;
  if(d.on){ overTarget(ev); swallowClick=true; setTimeout(()=>{ swallowClick=false; },0); if(!tearOff(d,ev)) endDrag(true); }
  else endDrag(false);
}
// A release more than TEAR_PX outside the window hands the pane to the Mac host as a window of its own: a session pane
// closes here; a preview, open on every device, only leaves this workspace until the host's #p= route returns it.
const TEAR_PX = 24;
function tearOff(d,ev){
  const out=ev.clientX<-TEAR_PX || ev.clientX>innerWidth+TEAR_PX || ev.clientY<-TEAR_PX || ev.clientY>innerHeight+TEAR_PX;
  const pv=d.sid ? "" : d.pid.slice(2);
  if(!(d.sid || (HOST4 && PREVIEW_ID.test(pv))) || !HOST3 || SOLO || !out || dragStale(d)) return false;
  dropDrag();
  if(d.sid){
    webkit.messageHandlers.opHost.postMessage({type:"openWindow",session:d.sid,x:ev.clientX,y:ev.clientY});
    closePane(d.sid);
  } else {
    webkit.messageHandlers.opHost.postMessage({type:"openWindow",preview:pv,x:ev.clientX,y:ev.clientY});
    AWAY.add(d.pid); layout();
  }
  return true;
}
// clean up the drag state; nothing is drawn or flushed
function dropDrag(){
  const d=paneDrag; if(!d) return;
  paneDrag=null;
  if(d.ghost) d.ghost.remove();
  ws.querySelectorAll(".swap-src,.swap-target").forEach(n=>n.classList.remove("swap-src","swap-target"));
  delete ws.dataset.drag;
  document.body.classList.remove("swapping");
}
function endDrag(commit){
  const d=paneDrag; if(!d) return;
  const to=commit && d.on && d.over && !dragStale(d) ? d.over.dataset.id : null;
  dropDrag();
  if(to) commitSwap(d.pid,to); else flushDeferred();
}
ws.addEventListener("pointerdown",dragDown);
addEventListener("pointermove",moveDrag);
addEventListener("pointerup",upDrag);
addEventListener("pointercancel",()=>endDrag(false));
addEventListener("blur",()=>endDrag(false));
addEventListener("contextmenu",()=>endDrag(false),true);
// the click that follows a drag must not zoom a tile; the next pointerdown starts a fresh click
addEventListener("pointerdown",()=>{ swallowClick=false; },true);
addEventListener("click",ev=>{ if(swallowClick){ swallowClick=false; ev.preventDefault(); ev.stopPropagation(); } },true);
document.addEventListener("selectstart",ev=>{ if(paneDrag) ev.preventDefault(); });

// ---------- refused: the Refused list under Nodes ----------
const REFUSED_MS = 10000;
let REFUSED = null, refusedAt = 0, refusedBusy = false;
// refusedLines folds the newest-first list into one line per caller and outcome. A lone entry reads as
// "caller tried op method target"; a group reads "caller xN method, method". Groups sit by their newest entry.
function refusedLines(list){
  const groups=new Map();
  list.forEach(r=>{
    const k=(r.caller||"")+"\u0000"+r.outcome;
    if(!groups.has(k)) groups.set(k,{caller:r.caller||"unknown",shadow:r.outcome==="would_refuse",at:r.at,items:[]});
    groups.get(k).items.push(r);
  });
  return [...groups.values()].map(g=>{
    const tag=g.shadow?" (shadow)":"", one=g.items[0];
    const key="r:"+g.caller, n=g.items.length;
    if(n===1) return {at:g.at,key,n,text:g.caller+" tried op "+one.method+(one.target?" "+one.target:"")+tag};
    const methods=[...new Set(g.items.map(r=>r.method))];
    return {at:g.at,key,n,text:g.caller+" x"+n+" "+methods.join(", ")+tag};
  });
}
// refusedPart draws what the node last said, or null when it said nothing; the Nodes pane replaces the part when its text changes.
// A refusal expected by design (refusalKind) is left out: op node refusals and the log keep it.
// The Nodes pane's timer asks again when the copy is old (startRefusedTimer); the answer reaches the pane through "refused".
function refusedPart(){
  const shown=(REFUSED||[]).filter(r=>refusalKind(r)!=="expected");
  if(!shown.length) return null;
  const box=el("div","refused"); box.dataset.part="refused";
  box.appendChild(el("div","rlabel","Refused"));
  refusedLines(shown).forEach(g=>{
    box.appendChild(el("div","rline",`<span class="rtext">${esc(g.text)}</span><span class="rwhen">${esc(agoShort(g.at))}</span>`));
  });
  return box;
}
async function loadRefused(){
  refusedBusy=true; refusedAt=Date.now();
  try{
    const r=await call(LOCAL,"refusals",{});
    const sig=()=>JSON.stringify([needsYouItems(),fyiCounts()]), was=sig(), wasRefused=JSON.stringify(REFUSED);
    REFUSED=(r&&r.refusals)||[];
    if(JSON.stringify(REFUSED)!==wasRefused) publish("refused");
    if(sig()!==was) publish("needs");
  }catch(e){} finally{ refusedBusy=false; }
}

// ---------- asks: the owner's asks ----------
let ASKS = [], asksAt = 0, asksBusy = false;
// The app's web view refuses WebAuthn; its socket already carries the owner's proof, so there Allow answers on it, as Deny does.
const IN_APP = !!window.opHost;
const askPasskey = {};   // ask id -> true when this host name holds a passkey; set by the options probe
const b64e = b => btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g,"-").replace(/\//g,"_").replace(/=+$/,"");
const b64d = s => Uint8Array.from(atob(s.replace(/-/g,"+").replace(/_/g,"/")), c=>c.charCodeAt(0));
async function askPost(path, body){
  const r=await fetch(path,{method:"POST",body:body&&JSON.stringify(body)});
  const j=await r.json();
  if(!r.ok) throw new Error(j.error||"the node refused ("+r.status+")");
  return j;
}
// asksBody draws one card per pending ask of this node into b (mk sets textContent, never markup).
function asksBody(b){
  ASKS.forEach(a=>{
    const card=el("div","ask"); card.dataset.part="ask"; card.dataset.askId=a.id;
    card.appendChild(mk("div","alabel","Asks to run"));
    card.appendChild(mk("div","asession",a.session));
    if(a.topic) card.appendChild(mk("div","atopic","Topic: "+(topicTitle(a.topic)||a.topic)));
    card.appendChild(mk("div","acmd",a.command));
    card.appendChild(mk("div","aeffect",a.effect));
    const row=el("div","abtns");
    const allow=mk("button","aallow","Allow"), deny=mk("button","adeny","Deny");
    allow.dataset.act="allow"; deny.dataset.act="deny";
    const fallback=()=>{ allow.replaceWith(mk("span","acli","op owner approve "+a.id)); };
    if(!IN_APP && (askPasskey[a.id]===false || !window.PublicKeyCredential)) fallback();
    else if(!IN_APP && askPasskey[a.id]===undefined){
      askPasskey[a.id]=null;
      askPost("/asks/"+a.id+"/options").then(o=>{ askPasskey[a.id]=(o.allowCredentials||[]).length>0; if(!askPasskey[a.id]) fallback(); }).catch(()=>{ askPasskey[a.id]=undefined; });
    }
    allow.addEventListener("click",async()=>{
      allow.disabled=deny.disabled=true;
      try{
        if(IN_APP){ await call(LOCAL,"approve",{id:a.id,kind:"yes"}); toast("Allowed."); loadAsks(); return; }
        const o=await askPost("/asks/"+a.id+"/options");
        if(!(o.allowCredentials||[]).length){ askPasskey[a.id]=false; fallback(); deny.disabled=false; return; }
        const c=await navigator.credentials.get({publicKey:{challenge:b64d(o.challenge),rpId:o.rpId,userVerification:"preferred",
          allowCredentials:o.allowCredentials.map(x=>({type:x.type,id:b64d(x.id)}))}});
        await askPost("/asks/"+a.id+"/finish",{id:c.id,clientDataJSON:b64e(c.response.clientDataJSON),authenticatorData:b64e(c.response.authenticatorData),
          signature:b64e(c.response.signature),algorithm:-7});
        toast("Allowed.");
      }catch(e){ toast("Not allowed: "+((e&&e.message)||"failed")); }
      loadAsks();
    });
    deny.addEventListener("click",async()=>{
      allow.disabled=deny.disabled=true;
      try{ await call(LOCAL,"approve",{id:a.id,kind:"no"}); toast("Denied."); }catch(e){ toast((e&&e.message)||"failed"); }
      loadAsks();
    });
    row.appendChild(allow); row.appendChild(deny); card.appendChild(row);
    b.appendChild(card);
  });
}
// showAskCard brings an ask's card into view and focuses its first live button.
function showAskCard(id){
  const card=[...asksBar().querySelectorAll('[data-part="ask"]')].find(c=>c.dataset.askId===id);
  if(!card) return;
  card.scrollIntoView({block:"nearest"});
  const b=card.querySelector("button:not(:disabled)");
  if(b) b.focus();
}
// The cards sit in a bar of their own, so the owner sees an ask whichever pane is open.
const ASKS_MS = 5000;
function asksBar(){
  let bar=document.getElementById("asks");
  if(!bar){
    bar=el("div","askbar"); bar.id="asks"; document.body.appendChild(bar);
    // --askbar-h lets a view start below the fixed bar
    new ResizeObserver(()=>document.documentElement.style.setProperty("--askbar-h",bar.offsetHeight+"px")).observe(bar);
  }
  return bar;
}
async function loadAsks(){
  asksBusy=true; asksAt=Date.now();
  try{
    const r=await call(LOCAL,"asks",{});
    const was=JSON.stringify(needsYouItems());
    ASKS=(r&&r.asks)||[];
    const bar=asksBar();
    bar.replaceChildren();
    asksBody(bar);
    if(JSON.stringify(needsYouItems())!==was) publish("needs");
  }catch(e){} finally{ asksBusy=false; }
}
loadAsks();
setInterval(()=>{ if(!asksBusy && !document.hidden) loadAsks(); }, ASKS_MS);

// ---------- needsyou: the Needs you strip at the top of the Status pane ----------
// The strip lists only what the owner can act on, one action line each: an owner ask, a session's question, a parked
// session (last line starts PARKED) and an open refusal. A refusal is expected by design when its caller is a worker or a
// chief, and the page leaves it out. A refusal is handled when the node stamped handled_at; it is only counted, in the FYI line.
function refusalKind(r){
  if(/^(worker|chief)(\s|$)/.test(r.caller||"")) return "expected";
  return r.handled_at ? "handled" : "open";
}
function liveRefusals(){ return (REFUSED||[]).filter(r=>r.outcome!=="would_refuse"); }
function fyiCounts(){
  const c={handled:0};
  liveRefusals().forEach(r=>{ if(refusalKind(r)==="handled") c.handled++; });
  return c;
}
// Dismissals live in the browser's localStorage key op-page-needs-dismissed: {"<key>":{"s":"<stamp>","at":<ms>}}, the newest 100.
// Blocked storage keeps them for the page's life.
const DISMISS_KEY="op-page-needs-dismissed";
let dismissedMem=null;
function dismissedGet(){
  if(dismissedMem) return dismissedMem;
  const v=lsGet(DISMISS_KEY); return v && typeof v==="object" ? v : {};
}
function dismissedSet(key,stamp){
  const d=dismissedGet(); d[key]={s:stamp,at:Date.now()};
  const keep=Object.entries(d).sort((a,b)=>b[1].at-a[1].at).slice(0,100), out={};
  keep.forEach(([k,v])=>out[k]=v);
  dismissedMem=out;
  if(lsSet(DISMISS_KEY,out)) dismissedMem=null;
}
// a refusal stamp is "<newest at>|<count>": the line returns when the newest at is later or the count is higher
function dismissedNow(i){
  const d=dismissedGet()[i.key];
  if(!d) return false;
  if(i.kind!=="refusal") return d.s===i.stamp;
  const [at,n]=String(d.s).split("|"), [nat,nn]=i.stamp.split("|");
  return !(nat>at || Number(nn)>Number(n));
}
function needsYouItems(){
  const items=[];
  ASKS.forEach(a=>items.push({kind:"ask",askId:a.id,text:"Allow or deny: "+a.session+" asks to run "+a.command}));
  Object.values(S).filter(s=>!isDown(s.node) && !isEnded(s)).forEach(s=>{
    const qs=s.questions||(s.latest_question?[s.latest_question]:[]), last=s.last_line||"";
    if(qs.length) qs.forEach(q=>items.push({kind:"question",sid:s.id,qid:q.id,key:"q:"+s.id+":"+q.id,text:"Answer "+titleOf(s,s.id===chiefId())+": "+q.question}));
    else if(/^PARKED\b/.test(last)) items.push({kind:"parked",sid:s.id,key:"p:"+s.id,stamp:last,text:"Resume or stop "+titleOf(s,s.id===chiefId())+": "+last});
  });
  refusedLines(liveRefusals().filter(r=>refusalKind(r)==="open")).forEach(g=>
    items.push({kind:"refusal",key:g.key,stamp:g.at+"|"+g.n,text:"Sign in (op owner login), then retry: "+g.text}));
  return items.filter(i=>i.kind==="ask" || !dismissedNow(i));
}
// patchNeedsYou keeps the strip under the counts box: lines are keyed by session and text, so a line that stays is not touched.
// The FYI line sits right under the strip, or under the counts box when the strip is absent.
function patchNeedsYou(b,after){
  const items=needsYouItems();
  let box=b.querySelector(":scope > .needsyou");
  if(!items.length){ if(box) box.remove(); box=null; }
  else{
    if(!box){
      box=el("div","needsyou"); box.dataset.part="needsyou";
      box.appendChild(el("div","nylabel","Needs you"));
      after.after(box);
    }
    const seen={};
    const want=items.map(i=>{
      const k=(i.sid||"")+"\n"+(i.qid||"")+"\n"+i.text, n=seen[k]=(seen[k]||0)+1;
      return {key:k+"\n"+n,sig:"",make:()=>{
        const row=el("div","nyrow"); row.dataset.kind=i.kind; if(i.qid) row.dataset.qid=i.qid;
        const line=el(i.sid?"button":"div","nyline",esc(i.text));
        if(i.sid) line.addEventListener("click",()=>openPane(i.sid));
        row.appendChild(line);
        if(i.kind!=="ask"){
          const x=el("button","nyx","×"); x.setAttribute("aria-label","Dismiss");
          x.addEventListener("click",()=>{
            if(i.kind==="question"){ const s=S[i.sid]; if(s) act(s,"answer",{name:s.name,id:i.qid,dismiss:true},"Dismissed "+s.name+"."); return; }
            dismissedSet(i.key,i.stamp); publish("needs");
          });
          row.appendChild(x);
        }
        return row;
      }};
    });
    syncKeyed(box,want,box.firstChild);
  }
  const c=fyiCounts();
  let fyi=b.querySelector(":scope > .nyfyi");
  if(c.handled===0){ if(fyi) fyi.remove(); return; }
  if(!fyi){
    fyi=el("button","nyfyi"); fyi.dataset.part="fyi";
    fyi.addEventListener("click",()=>zoomTo("p:nodes"));
  }
  fyi.dataset.handled=String(c.handled);
  setText(fyi,"FYI: "+c.handled+" refusals handled");
  const anchor=box||after;
  if(fyi.previousSibling!==anchor) anchor.after(fyi);
}
