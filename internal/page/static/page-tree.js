// ---------- tree: the Nodes pane by topic ----------
// With the node setting `topics` on, the Nodes pane has a By node | By topic switch. By topic lists the open topics, each with its
// member sessions, then the sessions in no topic. Membership comes only from this page's own view: the merged ps rows in S and
// the owner's topic.ls in TOP, including every row's `topic` binding on any node. The tree never calls topic.members or uses a worker view.
const TREE_KEY = "op-page-tree", TREE_OPEN_KEY = "op-page-tree-open", TREE_NONE = "none";
const TREE_MODES = new Set(["node","topic","goals"]);
const GOALS = {ls:[], ready:false, busy:false, again:false, sig:"", timer:0};
let treeModeCopy = "", treeOpenCopy = null;   // page-life copies for a localStorage that throws
const treeSubs = new Set();
let treeFind = "";   // the Closed search text, kept for the page's life

function treeMode(){
  try{ const v=localStorage.getItem(TREE_KEY); return TREE_MODES.has(v) ? v : "topic"; }catch(e){ return TREE_MODES.has(treeModeCopy) ? treeModeCopy : "topic"; }
}
function setTreeMode(m){
  const v=TREE_MODES.has(m) ? m : "topic";
  treeModeCopy=v;
  try{ localStorage.setItem(TREE_KEY,v); }catch(e){}
  if(v==="goals") goalsRefresh();
  publish("ui:nodes");
}
// the ids of the expanded rows; with nothing stored the No topic bucket is open and the topics are folded
function treeOpenSet(){
  let raw=null;
  try{ raw=localStorage.getItem(TREE_OPEN_KEY); }catch(e){ return new Set(treeOpenCopy||[TREE_NONE]); }
  try{ const a=raw===null ? [TREE_NONE] : JSON.parse(raw); return new Set(Array.isArray(a) ? a.filter(x=>typeof x==="string") : [TREE_NONE]); }catch(e){ return new Set([TREE_NONE]); }
}
function treeToggle(key){
  const set=treeOpenSet();
  if(!set.delete(key)) set.add(key);
  treeOpenCopy=[...set];
  try{ localStorage.setItem(TREE_OPEN_KEY,JSON.stringify(treeOpenCopy)); }catch(e){}
  publish("ui:nodes");
}

// topicTree groups the page's own rows by topic. A session is a member when its id is a participant, it is PM for the topic, or its
// ps row holds the topic on any node. Ended rows outside open topics go to Closed; the rest go to `none`, chief first. Open topics rank by: needs you, newest message, newest created.
function topicTree(){
  const at=v=>Date.parse(v)||0, rows=Object.values(S), listed=new Set();
  const members=rec=>rows.filter(s=>(rec.participants||[]).some(p=>p.session===s.id) || s.lead_of===rec.id || s.topic===rec.id);
  const rank=r=>[r.needs?1:0,at(r.rec.last_message_at),at(r.rec.created_at)];
  const open=TOP.ls.filter(r=>r.status!=="done").map(rec=>{
    const ms=members(rec); ms.forEach(s=>listed.add(s.id));
    return {rec,members:ms.sort((a,b)=>ORDER[a.state]-ORDER[b.state]),needs:!!rec.waiting_on_owner || ms.some(s=>!!s.latest_question)};
  }).sort((a,b)=>{ const x=rank(a), y=rank(b); return y[0]-x[0] || y[1]-x[1] || y[2]-x[2]; });
  const chief=chiefId();
  const ended=rows.filter(s=>!listed.has(s.id) && s.id!==chief && isEnded(s))
    .sort((a,b)=>ORDER[a.state]-ORDER[b.state]);
  const none=rows.filter(s=>!listed.has(s.id) && (s.id===chief || !isEnded(s)))
    .sort((a,b)=>(b.id===chief)-(a.id===chief) || ORDER[a.state]-ORDER[b.state]);
  const mon=new Date(); mon.setHours(0,0,0,0); mon.setDate(mon.getDate()-((mon.getDay()+6)%7));   // local-time Monday 00:00
  const lastMon=new Date(mon); lastMon.setDate(lastMon.getDate()-7);
  const closed={week:[],last:[],older:[]};
  TOP.ls.filter(r=>r.status==="done").sort((a,b)=>at(b.closed_at)-at(a.closed_at)).forEach(rec=>{
    const t=at(rec.closed_at), g=t>=mon.getTime() ? "week" : t>=lastMon.getTime() ? "last" : "older";
    closed[g].push({rec,members:members(rec),needs:false});
  });
  return {open,closed,none,ended};
}

// the switch and the New topic form sit above the list; they are built once and patched
function patchTreeHead(b,w){
  let h=b.querySelector(":scope > .treesw");
  if(!hasChief()){ if(h) h.remove(); return; }
  if(!h){
    h=el("div","treesw");
    const sw=el("div","seg"); sw.setAttribute("role","group"); sw.setAttribute("aria-label","Group sessions");
    [["node","By node"],["topic","By topic"],["goals","Goals"]].forEach(([m,t])=>{
      const x=el("button","",t); x.type="button"; x.dataset.act="tree-mode"; x.dataset.mode=m;
      x.addEventListener("click",()=>setTreeMode(m)); sw.appendChild(x);
    });
    const nb=el("button","btn","+ New topic"); nb.type="button"; nb.dataset.act="tree-topic-new";
    const form=el("form","treenew"), input=el("input"), alert=el("div");
    input.type="text"; input.setAttribute("aria-label","Topic title"); input.placeholder="Topic title";
    alert.setAttribute("role","alert"); form.hidden=true; form.append(input,alert);
    nb.addEventListener("click",()=>{ alert.textContent=""; form.hidden=false; input.focus(); });
    input.addEventListener("keydown",e=>{ if(e.key==="Escape"){ e.preventDefault(); e.stopPropagation(); form.hidden=true; nb.focus(); } });
    form.addEventListener("submit",async e=>{
      e.preventDefault();
      const title=input.value.trim(); if(!title || nb.disabled) return;
      nb.disabled=input.disabled=true; alert.textContent="";
      try{
        const rec=await call(LOCAL,"topic.new",{title,lead:true});
        if(rec.lead) openPane(LOCAL+"/"+rec.lead); else openTopic(rec.id);
        input.value=""; form.hidden=true; topRefresh();
      }catch(err){ alert.textContent=[err.message,err.hint].filter(Boolean).join("\n"); }
      finally{ nb.disabled=input.disabled=false; if(!form.hidden) input.focus(); }
    });
    h.append(sw,nb,form);
    w.before(h);
  }
  const m=treeMode(), gb=h.querySelector('[data-act="tree-mode"][data-mode="goals"]');
  goalsTick();
  h.querySelectorAll("[data-act=tree-mode]").forEach(x=>x.setAttribute("aria-pressed",String(x.dataset.mode===m)));
  if(gb){
    let c=gb.querySelector(".gcount");
    if(GOALS.ready && GOALS.ls.length){ if(!c){ c=el("span","gcount"); gb.appendChild(c); } setText(c,String(GOALS.ls.length)); }
    else if(c) c.remove();
  }
  h.querySelector("[data-act=tree-topic-new]").hidden=m!=="topic";
  if(m!=="topic") h.querySelector(".treenew").hidden=true;
}

function goalsSig(){
  const cid=chiefId(), s=cid && S[cid];
  return (cid||"")+"|"+((s && s.last_message_at)||"")+"|"+((s && s.turns)||0);
}
async function goalsRefresh(){
  if(!hasChief()) return;
  if(GOALS.busy){ GOALS.again=true; return; }
  GOALS.busy=true; GOALS.sig=goalsSig();
  const prev=JSON.stringify([GOALS.ready,GOALS.ls]);
  try{
    const r=await call(LOCAL,"goal.ls",{});
    GOALS.ls=r && Array.isArray(r.goals) ? r.goals : [];
    GOALS.ready=true;
  }catch(e){}
  GOALS.busy=false;
  if(JSON.stringify([GOALS.ready,GOALS.ls])!==prev) publish("ui:nodes");
  if(GOALS.again){ GOALS.again=false; goalsRefresh(); }
}
function goalsTick(){
  if(!hasChief()) return;
  if((!GOALS.ready && !GOALS.busy) || GOALS.sig!==goalsSig()) goalsRefresh();
  if(!GOALS.timer) GOALS.timer=setInterval(()=>{ if(!document.hidden && hasChief() && document.querySelector(".treesw")) goalsRefresh(); },10000);
}
function goalRow(g){
  const row=el("div","grow"), head=el("div","ghead"), age=el("span","gage",g.created_at ? esc(agoShort(g.created_at)) : "");
  row.dataset.goal=g.id;
  if(g.created_at) age.title=g.created_at;
  head.append(el("span","gid",esc(g.id)),age);
  row.append(head,el("div","gtext",esc(g.text)));
  return row;
}
function patchGoalsView(b){
  let w=b.querySelector(":scope > .nodes");
  if(!w){ w=el("div","nodes"); b.prepend(w); }
  patchTreeHead(b,w);
  w.dataset.tree="goals"; delete w.dataset.tready; delete w.dataset.rev;
  goalsTick();
  if(GOALS.ready) w.dataset.gready="1"; else delete w.dataset.gready;
  const box=w.querySelector(":scope > .treeneeds"); if(box) box.remove();
  const want=[];
  if(GOALS.ready && !GOALS.ls.length) want.push({key:"gempty",sig:"",make:()=>el("div","empty-note","No active goals")});
  else if(GOALS.ready) GOALS.ls.forEach(g=>want.push({key:"g:"+g.id,sig:JSON.stringify([g.id,g.text,g.created_at]),make:()=>goalRow(g)}));
  syncKeyed(w,want);
  patchUsage(b,w);
}

function patchNeedsSection(b,groups){
  const w=b.querySelector(":scope > .nodes");
  let box=w.querySelector(":scope > .treeneeds");
  if(!hasChief()){ if(box) box.remove(); return; }
  treeTopics(chiefId());
  if(!box){ box=el("div","treeneeds"); }
  w.prepend(box);
  const rows=groups.open.filter(r=>r.needs);
  box.hidden=!rows.length;
  const want=[{key:"title",sig:"",make:()=>el("div","tneedshead","Needs you")}];
  rows.forEach(r=>want.push({key:r.rec.id,sig:JSON.stringify([r.rec.title,r.members.length]),make:()=>{
    const row=el("div","trow needs"); row.dataset.topic=r.rec.id;
    const name=el("button","ttitle"); name.type="button"; name.dataset.act="tree-open";
    name.textContent=r.rec.title||r.rec.id;
    name.addEventListener("click",()=>openTopic(r.rec.id));
    row.appendChild(name); return row;
  }}));
  syncKeyed(box,want);
}

// the tree reads TOP, which the chief card refreshes; mounted alone it starts the same watch, backstop and refresh
function treeTopics(chief){
  topWatch();
  if(chief && !treeSubs.has(chief)){ treeSubs.add(chief); subscribe("tx:"+chief,()=>publish("ui:nodes")); }
  if(TOP.sig!==topSig()) topRefresh();
  topBackstop();
}
// canMarkDone: every open topic. Closing is explicit and stops the PM and the workers; a topic with anything running asks first (the first tap arms, see topicDetail). Mark done is only ever a click.
function canMarkDone(rec){ return rec.status==="open"; }
// a row button that calls a topic method on this node, then refreshes; a failure shows on the row and frees the button
// armLabel set: the first tap only changes the label; a second tap sends. The arm is the topic id in topicArm, so a redraw of the row keeps it; it ends on the second tap, on arming another topic, or on a tap anywhere else
let topicArm=null;
document.addEventListener("click",ev=>{
  if(!topicArm) return;
  const b=ev.target.closest && ev.target.closest('[data-act="tree-done"]');
  if(b && b.closest("[data-topic]").dataset.topic===topicArm) return;
  topicArm=null;
  document.querySelectorAll('[data-act="tree-done"][data-armed]').forEach(unarmDone);
});
function unarmDone(btn){ delete btn.dataset.armed; btn.textContent=btn.dataset.label; btn.removeAttribute("aria-label"); }
function armDone(btn,armLabel){
  btn.dataset.label=btn.textContent; btn.dataset.armed="1"; btn.textContent=armLabel;
  btn.setAttribute("aria-label","Stops the PM and workers and marks the topic done. Tap again to confirm.");
}
function topicAction(row,btn,method,id,armLabel){
  if(armLabel && topicArm===id) armDone(btn,armLabel);
  btn.addEventListener("click",async()=>{
    if(btn.disabled) return;
    if(armLabel){
      if(topicArm!==id){
        document.querySelectorAll('[data-act="tree-done"][data-armed]').forEach(unarmDone);
        topicArm=id; armDone(btn,armLabel); return;
      }
      topicArm=null; unarmDone(btn);
    }
    btn.disabled=true;
    let al=row.querySelector(":scope > [role=alert]");
    if(!al){ al=el("div","talert"); al.setAttribute("role","alert"); row.appendChild(al); }
    al.textContent="";
    try{ await call(LOCAL,method,{id}); topRefresh(); }
    catch(err){ al.textContent=[err.message,err.hint].filter(Boolean).join("\n"); btn.disabled=false; }
  });
}
function pmRunning(rec){
  if(Object.values(S).some(s=>(s.lead_of===rec.id || s.topic===rec.id) && !isEnded(s))) return true;
  return (rec.participants||[]).some(p=>S[p.session] && !isEnded(S[p.session]));
}
// topicUnread is the chief pane's own unread count for a topic: the inbound chief-transcript entries stamped with it above the
// chief's seen mark. 0 when there is no chief or its transcript is not loaded.
function topicUnread(id){
  const cid=chiefId(); if(!cid) return 0;
  const s=sessOf(cid), t=T[s.id];
  if(!t || !Array.isArray(t.entries)) return 0;
  return thrUnread(thr(cid), topModel(s), id);
}
function topicLight(r){
  if(r.needs) return "needs-you";
  const live=r.members.filter(s=>!isEnded(s));
  return !live.length ? "exited" : live.some(s=>s.state==="busy") ? "busy" : "idle";
}
function topicLastReport(r){
  const lines=(TOP.logs[r.rec.id]||{}).lines||[];
  for(let i=lines.length-1;i>=0;i--) if(lines[i].kind==="message") return lines[i].text||"";
  return "no report yet";
}
function topicDetail(r){
  const detail=el("div","tdetail"), live=r.members.filter(s=>!isEnded(s)), question=r.members.find(s=>s.latest_question);
  const working=!live.length ? "parked" : live.some(s=>s.state==="busy") ? "working" : "idle";
  const waits=r.rec.waiting_on_owner ? "you" : question ? (question.name||question.id) : "nothing";
  const workers=r.members.filter(s=>s.lead_of!==r.rec.id).length;
  [["State",r.rec.status+" · "+working],["Sessions",r.members.length+" sessions · "+workers+" workers"],
    ["Last report",topicLastReport(r)],["Waits on",waits]].forEach(([label,value])=>{
    const line=el("div","tdetail-row");
    line.append(el("span","tdetail-label",esc(label)),el("span",label==="Last report"?"treport":"",esc(value)));
    detail.appendChild(line);
  });
  const actions=el("div","tdetail-actions"), id=r.rec.id;
  if(canMarkDone(r.rec)){
    const db=el("button","tbtn","Mark done"); db.type="button"; db.dataset.act="tree-done";
    topicAction(detail,db,"topic.done",id,pmRunning(r.rec)?"Stop PM and workers and mark done?":""); actions.appendChild(db);
  }
  const open=el("button","tbtn","Open"); open.type="button"; open.dataset.act="tree-open";
  open.addEventListener("click",()=>openTopic(id)); actions.appendChild(open);
  detail.appendChild(actions);
  return detail;
}
function topicRow(r,expanded){
  const row=el("div","trow topen"+(r.needs?" needs":"")), id=r.rec.id, title=r.rec.title||id;
  row.dataset.topic=id;
  const caret=el("button","light-btn tlight"); caret.type="button"; caret.dataset.act="tree-toggle"; caret.setAttribute("aria-expanded",String(expanded));
  caret.setAttribute("aria-label",(expanded?"Fold ":"Expand ")+title);
  caret.appendChild(el("span","light "+topicLight(r)));
  caret.addEventListener("click",()=>treeToggle(id));
  const name=el("button","ttitle",`<span class="tn" title="${esc(title)}">${esc(title)}</span>`); name.type="button"; name.dataset.act="tree-open";
  name.addEventListener("click",()=>openTopic(id));
  row.append(caret,name,el("span","tcount",String(r.members.length)));
  const n=topicUnread(id);
  if(n>0){ const u=el("span","tunread",String(n)); u.dataset.count=String(n); row.appendChild(u); }
  if(r.needs) row.appendChild(el("span","tasks","asks you"));
  if(expanded) row.appendChild(topicDetail(r));
  return row;
}
function closedTopicRow(r){
  const id=r.rec.id, title=r.rec.title||id;
  const row=el("div","trow tclosed"); row.dataset.topic=id; row.dataset.closed="1";
  const name=el("button","ttitle",`<span class="tn" title="${esc(title)}">${esc(title)}</span>`); name.type="button"; name.dataset.act="tree-open";
  name.addEventListener("click",()=>openTopic(id));
  row.append(name);
  return row;
}
// a Closed header or sub-header; its stored key is flipped from the default (Closed, Older and Ended folded, This week and Last week open)
function closedHead(key,label,n,isOpen,ready){
  const row=el("div","trow tgroup"+((key==="closed" || key==="node-completed")?" treeclosed":"")); row.dataset.group=key;
  if(ready) row.dataset.ready="1";
  const caret=el("button","tcaret"); caret.type="button"; caret.dataset.act="tree-toggle"; caret.setAttribute("aria-expanded",String(isOpen));
  caret.setAttribute("aria-label",(isOpen?"Fold ":"Expand ")+label);
  caret.addEventListener("click",()=>treeToggle("flip:"+key));
  row.append(caret,el("span","ttitle",`<span class="tn">${esc(label)}</span>`),el("span","tcount",String(n)));
  return row;
}
function closedSearchRow(ready){
  const row=el("div","treesearch"), input=el("input");
  if(ready) row.dataset.ready="1";
  input.type="search"; input.placeholder="Search closed topics"; input.setAttribute("aria-label","Search closed topics"); input.value=treeFind;
  input.addEventListener("input",()=>{ treeFind=input.value; publish("ui:nodes"); });
  row.appendChild(input);
  return row;
}
function noTopicRow(n,expanded){
  const row=el("div","trow tnone"); row.dataset.topic=TREE_NONE;
  const caret=el("button","tcaret"); caret.type="button"; caret.dataset.act="tree-toggle"; caret.setAttribute("aria-expanded",String(expanded));
  caret.setAttribute("aria-label",(expanded?"Fold ":"Expand ")+"No topic");
  caret.addEventListener("click",()=>treeToggle(TREE_NONE));
  row.append(caret,el("span","ttitle",`<span class="tn">No topic</span>`),el("span","tcount",String(n)));
  return row;
}
// a member row is the Node list's own session row with the node's name in front of its details
function memberRow(s,chief){
  const r=sessRow(s,chief), d=r.querySelector(".sdet");
  if(d) d.prepend(el("span","ntag",esc(s.node)));
  return r;
}
function patchTopicTree(b){
  let w=b.querySelector(":scope > .nodes");
  if(!w){ w=el("div","nodes"); b.prepend(w); }
  patchTreeHead(b,w);
  w.dataset.tree="topic";
  const chief=chiefId();
  treeTopics(chief);
  if(TOP.ready) w.dataset.tready="1"; else delete w.dataset.tready;
  delete w.dataset.gready;
  w.dataset.rev=String(TOP.rev);
  const want=[], expanded=treeOpenSet(), groups=topicTree();
  if(!NODES.length) want.push({key:"loading",sig:"",make:()=>el("div","empty-note","Loading nodes…")});
  const ended=Object.values(S).filter(clearable);
  if(ended.length) want.push({key:"clear",sig:"",make:()=>clearEndedBtn(ended.length)});
  const memberWant=(prefix,s)=>({key:prefix+s.id,sig:JSON.stringify([s,open.includes(s.id),s.id===chief,swiped===s.id,!!busyAct[s.id],isDown(s.node)]),make:()=>memberRow(s,chief)});
  groups.open.forEach(r=>{
    const x=expanded.has(r.rec.id);
    want.push({key:"t:"+r.rec.id,sig:JSON.stringify([r.rec.title,r.rec.id,r.needs,r.members.length,x,canMarkDone(r.rec),pmRunning(r.rec),topicUnread(r.rec.id),topicLight(r),r.rec.waiting_on_owner,topicLastReport(r),r.rec.status,r.members.map(s=>[s.id,s.name,s.lead_of,s.latest_question,s.state])]),make:()=>topicRow(r,x)});
    if(x) r.members.forEach(s=>want.push(memberWant("m:"+r.rec.id+":",s)));
  });
  if(groups.none.length){
    const x=expanded.has(TREE_NONE);
    want.push({key:"t:none",sig:JSON.stringify([groups.none.length,x]),make:()=>noTopicRow(groups.none.length,x)});
    if(x) groups.none.forEach(s=>want.push(memberWant("m:none:",s)));
  }
  const total=groups.closed.week.length+groups.closed.last.length+groups.closed.older.length+groups.ended.length;
  if(total){
    const q=treeFind.trim().toLowerCase(), ready=!!TOP.ready;
    const isOpen=(key,def)=>expanded.has("flip:"+key)!==def;
    const hit=g=>q ? groups.closed[g].filter(r=>(r.rec.title||r.rec.id).toLowerCase().includes(q)) : groups.closed[g];
    const shown={week:hit("week"),last:hit("last"),older:hit("older")};
    const gOpen=q ? true : isOpen("closed",false);
    want.push({key:"closed",sig:JSON.stringify([total,gOpen,ready]),make:()=>closedHead("closed","Closed ("+total+")",total,gOpen,ready)});
    if(gOpen){
      want.push({key:"closed-search",sig:String(ready),make:()=>closedSearchRow(ready)});
      [["week","This week",true],["last","Last week",true],["older","Older",false]].forEach(([g,label,def])=>{
        if(q && !shown[g].length) return;
        const x=q ? true : isOpen(g,def);
        want.push({key:"cg:"+g,sig:JSON.stringify([shown[g].length,x]),make:()=>closedHead("closed:"+g,label,shown[g].length,x,false)});
        if(x) shown[g].forEach(r=>want.push({key:"c:"+r.rec.id,sig:JSON.stringify([r.rec.title]),make:()=>closedTopicRow(r)}));
      });
      if(!q && groups.ended.length){
        const x=isOpen("closed:ended",false), n=groups.ended.length;
        want.push({key:"cg:ended",sig:JSON.stringify([n,x]),make:()=>closedHead("closed:ended","Ended",n,x,false)});
        if(x) groups.ended.forEach(s=>want.push(memberWant("m:ended:",s)));
      }
    }
  }
  const rf=refusedPart(); if(rf) want.push({key:"refused",sig:rf.outerHTML,make:()=>rf});
  syncKeyed(w,want);
  syncClearEnded(w,ended.length);
  patchNeedsSection(b,groups);
  patchUsage(b,w);
}

// ---------- topic-open: a topic's lead is an ordinary worker session ----------
// topicPM is the topic's lead row on this page; for a done topic only while the PM is still listed
function topicPM(id){
  const rec=TOP.ls.find(r=>r.id===id);
  const live=Object.keys(S).find(sid=>S[sid].lead_of===id);
  if(live) return live;
  if(rec && rec.lead){
    const cid=LOCAL+"/"+rec.lead;
    return rec.status==="done" ? (S[cid] ? cid : "") : cid;
  }
  return "";
}
// newestEndedMember is the done topic's most recently ended member still listed on this page
function newestEndedMember(rec){
  const names=new Set((rec.participants||[]).map(p=>String(p.session).split("/").pop()));
  const ms=Object.values(S).filter(s=>s.node===LOCAL && isEnded(s) && names.has(s.id.slice(LOCAL.length+1)));
  if(!ms.length) return "";
  ms.sort((a,b)=>(Date.parse(b.since)||0)-(Date.parse(a.since)||0));
  return ms[0].id;
}
// openTopic opens the topic's lead in the normal worker window; a done topic opens its PM read-only, else its newest ended member
function openTopic(id){
  if(!hasChief() || typeof id!=="string" || !TOPIC_ID.test(id)) return;
  const chief=chiefId();
  if(chief){ thr(chief).seen[id]=topModel(sessOf(chief)).lastN; publish("ui:nodes"); }
  const rec=TOP.ls.find(r=>r.id===id);
  const done=rec && rec.status==="done";
  const cid=topicPM(id);
  if(cid && (!done || S[cid])){ openPane(cid); return; }
  if(done){
    const m=newestEndedMember(rec);
    if(m){ openPane(m); return; }
    toast("This closed topic has no session history on the page. Read it with: op topic log "+id);
    return;
  }
  toast("This topic has no PM to open. Read it with: op topic log "+id);
}
