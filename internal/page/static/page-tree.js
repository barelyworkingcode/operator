// ---------- tree: the Nodes pane by topic ----------
// With the node setting `topics` on, the Nodes pane has a By node | By topic switch. By topic lists the open topics, each with its
// member sessions, then the sessions in no topic. Membership comes only from this page's own view: the merged ps rows in S and
// the owner's topic.ls in TOP, including every row's `topic` binding on any node. The tree never calls topic.members or uses a worker view.
const TREE_KEY = "op-page-tree", TREE_OPEN_KEY = "op-page-tree-open", TREE_NONE = "none";
const TREE_MODES = new Set(["node","topic","goals"]);
const GOALS = makePoller({ls:[]}, {
  can: hasChief,
  sig: goalsSig,
  load: async st=>{
    st._prev=JSON.stringify([st.ready,st.ls]);
    const r=await call(LOCAL,"goal.ls",{});
    st.ls=r && Array.isArray(r.goals) ? r.goals : [];
  },
  onDone: st=>{ if(JSON.stringify([st.ready,st.ls])!==st._prev) publish("ui:nodes"); },
  pollWhen: ()=>!document.hidden && hasChief() && !!document.querySelector(".treesw"),
  retryUnready: true,
});
let treeModeCopy = "", treeOpenCopy = null;   // page-life copies for a localStorage that throws
const treeSubs = new Set();
let treeFind = "";   // the Closed search text, kept for the page's life

function treeMode(){
  const v=lsGet(TREE_KEY,treeModeCopy,true); return TREE_MODES.has(v) ? v : "topic";
}
function setTreeMode(m){
  const v=TREE_MODES.has(m) ? m : "topic";
  treeModeCopy=v;
  lsSet(TREE_KEY,v,true);
  if(v==="goals") GOALS.refresh();
  publish("ui:nodes");
}
// the ids of the expanded rows; with nothing stored the No topic bucket is open and the topics are folded
function treeOpenSet(){
  const a=lsGet(TREE_OPEN_KEY,treeOpenCopy||[TREE_NONE]);
  return new Set(Array.isArray(a) ? a.filter(x=>typeof x==="string") : [TREE_NONE]);
}
function treeToggle(key){
  const set=treeOpenSet();
  toggleSet(set,key);
  treeOpenCopy=[...set];
  lsSet(TREE_OPEN_KEY,treeOpenCopy);
  publish("ui:nodes");
}

// topicTree groups the page's own rows by topic. A session is a member when its id is a participant, it is PM for the topic, or its
// ps row holds the topic on any node. Ended rows outside open topics go to Closed; the rest go to `none`, chief first.
// Open topics rank by state (needs-you, stalled, busy, idle, exited), then newest message, then newest created.
const TOPIC_RANK={"needs-you":0,stalled:1,busy:2,idle:3,exited:4};
function topicLight(r){
  if(r.needs) return "needs-you";
  const live=r.members.filter(s=>!isEnded(s));
  if(!live.length) return "exited";
  if(live.some(s=>s.state==="stalled")) return "stalled";
  if(live.some(s=>s.state==="busy")) return "busy";
  return "idle";
}
function topicTree(){
  const at=v=>Date.parse(v)||0, rows=Object.values(S), listed=new Set();
  const members=rec=>rows.filter(s=>(rec.participants||[]).some(p=>p.session===s.id) || s.lead_of===rec.id || s.topic===rec.id);
  const open=TOP.ls.filter(r=>r.status!=="done").map(rec=>{
    const ms=members(rec); ms.forEach(s=>listed.add(s.id));
    const r={rec,members:ms.sort((a,b)=>ORDER[a.state]-ORDER[b.state]),needs:!!rec.waiting_on_owner || ms.some(s=>!!s.latest_question)};
    r.light=topicLight(r);
    return r;
  }).sort((a,b)=>TOPIC_RANK[a.light]-TOPIC_RANK[b.light] || at(b.rec.last_message_at)-at(a.rec.last_message_at) || at(b.rec.created_at)-at(a.rec.created_at));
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
    const nb=el("button","tplus","+"); nb.type="button"; nb.dataset.act="tree-topic-new";
    nb.setAttribute("aria-label","New topic"); nb.title="New topic";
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
  GOALS.tick();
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
  GOALS.tick();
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
function topicStateWord(st){ return st==="needs-you" ? "needs you" : stateLabel(st); }
function topicLead(r){
  return r.members.find(s=>s.lead_of===r.rec.id) || (r.rec.lead && r.members.find(s=>s.name===r.rec.lead)) || null;
}
function topicAgeIso(r){
  if(r.rec.last_message_at) return r.rec.last_message_at;
  let best="", bestMs=0;
  r.members.forEach(s=>{ const iso=s.last_message_at||s.since||"", ms=Date.parse(iso)||0; if(ms>bestMs){ bestMs=ms; best=iso; } });
  return best || r.rec.created_at || "";
}
function topicWorkersSummary(r,lead){
  const ws=r.members.filter(s=>s!==lead);
  if(!ws.length) return "no workers";
  const live=ws.filter(s=>!isEnded(s));
  const st=live.filter(s=>eff(s)==="stalled").length;
  const busy=live.filter(s=>eff(s)==="busy").length;
  const parts=[ws.length+(ws.length===1?" worker":" workers")];
  if(st) parts.push(st+" stalled");
  if(busy) parts.push(busy+" busy");
  if(!live.length) parts.push("all ended");
  return parts.join(" · ");
}
function topicLastLine(r,lead){
  if(lead && lead.last_line) return lead.last_line;
  const m=r.members.find(s=>s.last_line);
  return m ? m.last_line : "";
}
function topicDetail(r){
  const detail=el("div","tdetail"), actions=el("div","tdetail-actions"), id=r.rec.id;
  if(canMarkDone(r.rec)){
    const db=el("button","tbtn","Mark done"); db.type="button"; db.dataset.act="tree-done";
    topicAction(detail,db,"topic.done",id,pmRunning(r.rec)?"Stop PM and workers and mark done?":""); actions.appendChild(db);
  }
  const openBtn=el("button","tbtn","Open"); openBtn.type="button"; openBtn.dataset.act="tree-open";
  openBtn.addEventListener("click",()=>openTopic(id)); actions.appendChild(openBtn);
  detail.appendChild(actions);
  return detail;
}
function topicRow(r,expanded){
  const st=r.light||topicLight(r), id=r.rec.id, title=r.rec.title||id, lead=topicLead(r);
  const row=el("div","trow topen"+(st==="needs-you"?" needs":""));
  row.dataset.topic=id; row.setAttribute("aria-expanded",String(expanded));
  row.addEventListener("click",ev=>{ if(ev.target.closest("a,button")) return; treeToggle(id); });
  const light=el("span","tlight",`<span class="light ${st}" title="${esc(topicStateWord(st))}"></span>`);
  light.dataset.act="tree-toggle"; light.setAttribute("aria-expanded",String(expanded));
  const name=el("button","ttitle",`<span class="tn" title="${esc(title)}">${esc(title)}</span>`);
  name.type="button"; name.dataset.act="tree-open";
  name.addEventListener("click",()=>openTopic(id));
  const right=el("span","tright"), n=topicUnread(id);
  if(n>0){ const u=el("span","tunread",String(n)); u.dataset.count=String(n); right.appendChild(u); }
  right.appendChild(el("span","tage",esc(agoShort(topicAgeIso(r)))));
  let iss="";
  if(r.rec.issue){
    const ref=(r.rec.project||"")+"#"+r.rec.issue, repo=r.rec.project && REFS.repos[r.rec.project] || "";
    iss=repo ? `<a class="tiss" href="https://github.com/${esc(repo)}/issues/${esc(r.rec.issue)}" target="_blank" rel="noopener">${esc(ref)}</a>` : `<span class="tiss">${esc(ref)}</span>`;
  }
  const meta=el("div","tmeta ell",[iss,esc("PM "+(lead?topicStateWord(eff(lead)):"none")),esc(topicWorkersSummary(r,lead))].filter(Boolean).join(" · "));
  let third;
  if(st==="needs-you"){
    const asker=r.members.find(s=>s.latest_question);
    const askText=(asker && asker.latest_question && asker.latest_question.question) || topicLastLine(r,lead) || "Needs your answer";
    third=el("div","taskrow");
    third.appendChild(el("span","task ell",`<b>Asks you:</b> ${esc(firstLine(askText))}`));
    const ans=el("button","tans","Answer"); ans.type="button"; ans.dataset.act="tree-answer";
    ans.addEventListener("click",()=>{ if(asker) openPane(asker.id); else openTopic(id); });
    third.appendChild(ans);
  } else {
    third=el("div","tlast ell",esc(firstLine(topicLastLine(r,lead))));
  }
  row.append(light,name,right,meta,third);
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
function closedHead(key,label,n,isOpen,ready,unit){
  const isTop=key==="closed" || key==="node-completed";
  const row=el("div","trow tgroup"+(isTop?" treeclosed":"")+(unit?" tsub":"")); row.dataset.group=key;
  if(ready) row.dataset.ready="1";
  const caret=treeCaret("tcaret",label,isOpen,"flip:"+key);
  if(unit){
    const noun=n===1 ? unit : unit+"s";
    row.append(caret,el("span","tsublbl",`${esc(label)} <span class="tsubn">· ${n} ${noun}</span>`));
  } else {
    row.append(caret,el("span","ttitle",`<span class="tn">${esc(label)}</span>`),el("span","tcount",String(n)));
  }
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
  const row=el("div","trow tsub tnone"); row.dataset.topic=TREE_NONE;
  const caret=treeCaret("tcaret","No topic",expanded,TREE_NONE);
  row.append(caret,el("span","tsublbl",`No topic <span class="tsubn">· ${n} ${n===1?"session":"sessions"}</span>`));
  return row;
}
function topicMemberRow(s,chief,topicId){
  const st=eff(s), ttl=titleOf(s,s.id===chief), age=agoShort(s.last_message_at||s.since);
  const r=el("button","srow "+(topicId?"mem":"tnone-row")+(open.includes(s.id)||s.id===chief?" open":""));
  r.type="button"; r.dataset.sid=s.id;
  if(topicId){
    const who=s.lead_of===topicId ? "PM" : s.role==="chief" ? "" : s.role || "";
    r.innerHTML=`<span class="light ${lightOf(st)}" title="${esc(stateLabel(st))}"></span>`+
      `<span class="mname ell" title="${esc(ttl)}">${who?`<span class="mrole">${esc(who)}</span> · `:""}${esc(ttl)} <span class="mnode">· ${esc(s.node)}</span></span>`+
      `<span class="mage">${esc(topicStateWord(st)+(age?" "+age:""))}</span>`+
      (s.last_line?`<span class="mll ell">${esc(firstLine(s.last_line))}</span>`:"");
  } else {
    r.innerHTML=`<span class="light ${lightOf(st)}" title="${esc(stateLabel(st))}"></span>`+
      `<span class="st ell" title="${esc(ttl)}">${esc(ttl)}</span><span class="tage">${esc(age)}</span>`+
      `<span class="tmeta ell">${esc(topicStateWord(st)+" · "+s.node)}</span>`;
  }
  r.addEventListener("click",()=>{ if(swiped===s.id){ swiped=null; publish("ui:nodes"); return; } openPane(s.id); });
  return swipeRow(s,r,s.id===chief);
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
  const nb=w.querySelector(":scope > .treeneeds"); if(nb) nb.remove();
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
  const sessSig=s=>JSON.stringify([s,open.includes(s.id),s.id===chief,swiped===s.id,!!busyAct[s.id],isDown(s.node),agoShort(s.last_message_at||s.since)]);
  const memberWant=(prefix,s)=>({key:prefix+s.id,sig:sessSig(s),make:()=>memberRow(s,chief)});
  groups.open.forEach(r=>{
    const x=expanded.has(r.rec.id), repo=r.rec.project && REFS.repos[r.rec.project] || "";
    want.push({key:"t:"+r.rec.id,sig:JSON.stringify([r.rec.title,r.rec.id,r.rec.issue,r.rec.project,repo,r.needs,r.light,x,canMarkDone(r.rec),pmRunning(r.rec),topicUnread(r.rec.id),r.rec.waiting_on_owner,r.rec.status,agoShort(topicAgeIso(r)),r.members.map(s=>[s.id,s.name,s.lead_of,s.role,eff(s),s.last_line,s.latest_question&&s.latest_question.question])]),make:()=>topicRow(r,x)});
    if(x) r.members.forEach(s=>want.push({key:"m:"+r.rec.id+":"+s.id,sig:sessSig(s),make:()=>topicMemberRow(s,chief,r.rec.id)}));
  });
  if(groups.none.length){
    const x=expanded.has(TREE_NONE);
    want.push({key:"t:none",sig:JSON.stringify([groups.none.length,x]),make:()=>noTopicRow(groups.none.length,x)});
    if(x) groups.none.forEach(s=>want.push({key:"m:none:"+s.id,sig:sessSig(s),make:()=>topicMemberRow(s,chief,"")}));
  }
  const total=groups.closed.week.length+groups.closed.last.length+groups.closed.older.length+groups.ended.length;
  if(total){
    const q=treeFind.trim().toLowerCase(), ready=!!TOP.ready;
    const isOpen=(key,def)=>expanded.has("flip:"+key)!==def;
    const hit=g=>q ? groups.closed[g].filter(r=>(r.rec.title||r.rec.id).toLowerCase().includes(q)) : groups.closed[g];
    const shown={week:hit("week"),last:hit("last"),older:hit("older")};
    const gOpen=q ? true : isOpen("closed",false);
    want.push({key:"closed",sig:JSON.stringify([total,gOpen,ready]),make:()=>closedHead("closed","Closed",total,gOpen,ready,"topic")});
    if(gOpen){
      want.push({key:"closed-search",sig:String(ready),make:()=>closedSearchRow(ready)});
      [["week","This week",true],["last","Last week",true],["older","Older",false]].forEach(([g,label,def])=>{
        if(q && !shown[g].length) return;
        const x=q ? true : isOpen(g,def);
        want.push({key:"cg:"+g,sig:JSON.stringify([shown[g].length,x]),make:()=>closedHead("closed:"+g,label,shown[g].length,x,false,"topic")});
        if(x) shown[g].forEach(r=>want.push({key:"c:"+r.rec.id,sig:JSON.stringify([r.rec.title]),make:()=>closedTopicRow(r)}));
      });
      if(!q && groups.ended.length){
        const x=isOpen("closed:ended",false), n=groups.ended.length;
        want.push({key:"cg:ended",sig:JSON.stringify([n,x]),make:()=>closedHead("closed:ended","Ended",n,x,false,"session")});
        if(x) groups.ended.forEach(s=>want.push(memberWant("m:ended:",s)));
      }
    }
  }
  const rf=refusedPart(); if(rf) want.push({key:"refused",sig:rf.outerHTML,make:()=>rf});
  syncKeyed(w,want);
  syncClearEnded(w,ended.length);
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
