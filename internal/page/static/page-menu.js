// page-menu.js: the action slot, the session menu behind the pane's ✕ and the cancel tap.
// Loaded after page-head.js and before page-panes.js; the shared state and helpers are page-core's.
const cancelSeen = {};   // session id -> {cancel, sent}: what this page has seen of a cancel
let hmenu = null;        // {pid, btn, el, sig, rows, armed:{act}} while the menu is open

// ---------- slot: the action slot ----------
// One button for the turn: Cancel while it works, End session once a cancel went unanswered.
function actionSlot(s,ctx){
  const id=s.id, live=()=>sessOf(id);
  if(ctx.gone){
    if(SOLO) return null;
    const x=el("button","btn","Close pane"); x.dataset.act="close-pane";
    x.addEventListener("click",()=>closePane(id)); return x;
  }
  if(ctx.down || s.terminal) return null;
  const working = s.state==="busy" || s.state==="stalled";
  if(working && s.can_cancel===false) return null;
  if(working && !s.cancel){
    const x=el("button","btn cancel",ctx.narrow?"Cancel":"Cancel turn"); x.dataset.act="cancel";
    x.disabled=!!busyAct[id];
    x.addEventListener("click",()=>cancelTap(live())); return x;
  }
  if(working){
    const x=el("button","btn end","End session"); x.dataset.act="end-slot";
    x.disabled=!!busyAct[id];
    x.addEventListener("click",()=>{ const c=live(); act(c,"stop",{name:c.name},"Stopped "+c.name+"."); });
    return x;
  }
  return null;
}
// resumeReq is the call that brings an ended session back; the PM of a done topic reopens the topic instead, on this node only
function resumeReq(c){
  const rec=c.lead_of ? TOP.ls.find(r=>r.id===c.lead_of) : null;
  if(rec && rec.status==="done") return {node:LOCAL,method:"topic.reopen",params:{id:c.lead_of},rec};
  return {node:c.node,method:"resume",params:{name:c.name}};
}
// The page never waits on the call; the outcome comes back in the ps row.
function cancelTap(s){
  return act(s,"cancel",{name:s.name,wait:false},"",{hint:true,onOk:r=>{
    if(r && r.changed===false) toast("Nothing to cancel: the session is idle.");
    else (cancelSeen[s.id]||(cancelSeen[s.id]={cancel:!!s.cancel,sent:false})).sent=true;
  }});
}
// cancelWatch raises the toasts of a cancel this page watches. The pane's sess:<id> handler runs it once per change.
function cancelWatch(s){
  const has=!!s.cancel, w=cancelSeen[s.id];
  if(!w){ cancelSeen[s.id]={cancel:has,sent:false}; return; }
  if(has && !w.cancel) toast(CANCEL_LATE);
  w.cancel=has;
  if(w.sent && s.state!=="busy" && s.state!=="stalled"){
    w.sent=false;
    if(s.state==="idle" && s.reason==="cancelled") toast("Turn cancelled. The session is idle.");
  }
}

// ---------- markers: the transcript markers ----------
function markerClock(iso){
  const d=new Date(iso); if(isNaN(d)) return "";
  return String(d.getHours()).padStart(2,"0")+":"+String(d.getMinutes()).padStart(2,"0");
}
function markerRow(m){
  const k=m.marker, d=el("div","entry marker cut"), box=el("span"), line=el("div");
  if(k.command==="cancel"){
    d.dataset.marker="cancel-request";
    const by=el("span","by"); by.textContent=k.by||"you";
    line.append("cancel requested by ",by); const t=markerClock(k.at); if(t) line.append(" · "+t);
  } else {
    d.dataset.marker="cancel-outcome";
    line.textContent = k.cut==="tool_call" ? "turn cancelled · the tool call was interrupted"+(k.call?": "+k.call:"")
      : k.cut==="reply" ? "turn cancelled · the reply was cut" : "turn cancelled · the turn had finished";
  }
  box.appendChild(line);
  if(k.messages && k.messages.length){ const l2=el("div"); l2.textContent="Messages sent during the turn: "+k.messages.join(", "); box.appendChild(l2); }
  d.appendChild(box); return d;
}

// ---------- menu: the session menu ----------
function menuRowsFor(s,chief){
  const down=isDown(s.node), ended=isEnded(s), gone=!!s.gone, rows=[];
  if(!chief && !SOLO) rows.push({act:"close-pane",label:"Close pane",note:ended?"Closes this pane. The session stays in the list under Nodes.":"The session keeps running. Open it again from Nodes."});
  if(isNarrow() && !s.terminal){
    const asTerm=termViewOn(s,down,ended,gone), why=termWhyNot(s,down,ended,gone);
    const row={act:"view",label:asTerm?"Chat":"Terminal",note:asTerm?"Back to the conversation.":"Shows the session's terminal."};
    if(why && !asTerm){ row.disabled=why; row.note=why; }
    rows.push(row);
  }
  if(document.documentElement.dataset.host==="macos" && !chief && !SOLO) rows.push({act:"host-window",label:"Open in window",note:"Opens this session in its own window."});
  if(document.documentElement.dataset.host==="ios" && !gone && !down && !ended && !s.terminal) rows.push({act:"host-voice",label:"Voice chat",note:"Talk with this session hands-free."});
  if(document.documentElement.dataset.host==="ios") rows.push({act:"capture",label:"Quick capture",note:"Sends a line to your inbox session."});
  if(!gone && !down){
    if(!chief) rows.push({act:"rename",label:"Rename",note:"Gives the session a title."});
    if(!ended) rows.push({act:"end",label:"End session",note:s.terminal?"Ends the tool. A terminal session cannot resume.":"Stops the tool and what it started. A message brings it back."});
    rows.push({act:"delete",label:"Delete session",note:ended?"Removes it from the list.":"Ends it and removes it from the list.",armLabel:"Delete session?",armNote:"Tap again to delete it"});
  }
  return rows;
}
function disarmMenu(){
  if(!hmenu || !hmenu.armed) return;
  hmenu.armed=null; paintMenu();
}
function closePaneMenu(){
  if(!hmenu) return;
  hmenu.el.remove(); if(hmenu.btn.isConnected) hmenu.btn.setAttribute("aria-expanded","false");
  hmenu=null;
}
function paintMenu(){
  hmenu.rows.forEach(({row,b})=>{
    const hot=!!hmenu.armed && hmenu.armed.act===row.act;
    if(hot) b.dataset.armed="1"; else delete b.dataset.armed;
    b.classList.toggle("armed",hot);
    b.textContent="";
    if(hot){ b.append(row.armLabel+" "); b.appendChild(el("small","",esc(row.armNote))); }
    else { b.append(row.label); if(row.note) b.appendChild(el("small","",esc(row.note))); }
  });
}
function placeMenu(){
  if(!hmenu || !hmenu.btn.isConnected) return;
  const r=hmenu.btn.getBoundingClientRect(), w=hmenu.el.offsetWidth;
  hmenu.el.style.top=(r.bottom+4)+"px";
  hmenu.el.style.left=Math.max(8,Math.min(r.right-w,innerWidth-w-8))+"px";
}
function menuTap(s0,row){
  const s=sessOf(s0.id);
  if(row.act==="close-pane"){ closePaneMenu(); closePane(s.id); return; }
  if(row.act==="rename"){ closePaneMenu(); startRename(s); return; }
  if(row.act==="host-window"){ closePaneMenu(); webkit.messageHandlers.opHost.postMessage({type:"openWindow",session:s.id}); return; }
  if(row.act==="host-voice"){ closePaneMenu(); webkit.messageHandlers.opHost.postMessage({type:"openVoice",session:s.id}); return; }
  if(row.act==="capture"){ closePaneMenu(); openCapture(); return; }
  if(row.act==="view"){
    closePaneMenu();
    if(termSet(s.id,false)) OpTerminal.drop(s.id); else termSet(s.id,true);
    publish("ui:"+s.id); return;
  }
  if(row.act==="end"){ closePaneMenu(); act(s,"stop",{name:s.name},"Stopped "+s.name+"."); return; }
  if(hmenu.armed && hmenu.armed.act===row.act){
    closePaneMenu();
    if(clearable(s)) clearOne(s);
    else deleteSession(s);
    return;
  }
  disarmMenu();
  hmenu.armed={act:row.act};
  paintMenu();
}
function buildMenu(s,chief,rows){
  const m=hmenu.el; m.textContent=""; hmenu.rows=[];
  m.appendChild(el("div","mtitle",esc(s.id)));
  rows.forEach(row=>{
    const b=el("button",row.act==="close-pane"||row.act==="rename"||row.act==="view"||row.act==="host-window"||row.act==="host-voice"||row.act==="capture"?"":"danger"); b.type="button"; if(row.disabled){ b.disabled=true; b.title=row.disabled; } b.setAttribute("role","menuitem"); b.dataset.act=row.act;
    b.addEventListener("click",ev=>{ ev.stopPropagation(); menuTap(s,row); });
    m.appendChild(b); hmenu.rows.push({row,b});
  });
  paintMenu();
}
function openMenu(p,s,btn){
  const m=el("div","hmenu"); m.id="hmenu"; m.setAttribute("role","menu");
  hmenu={pid:p.id,btn,el:m,sig:"",rows:[],armed:null};
  const rows=menuRowsFor(s,!!p.chief); hmenu.sig=rows.map(r=>r.act).join();
  buildMenu(s,!!p.chief,rows);
  document.body.appendChild(m);
  btn.setAttribute("aria-expanded","true"); placeMenu(); requestAnimationFrame(placeMenu);
}
// syncMenu hands the open menu of pane p the rows its session has now. With the same actions it updates the buttons
// in place, so focus and an armed row stay (the view row flips from a disabled Terminal to Chat this way).
function syncMenu(p,s){
  if(!hmenu || hmenu.pid!==p.id) return;
  const rows=menuRowsFor(s,!!p.chief), sig=rows.map(r=>r.act).join();
  if(sig!==hmenu.sig){ hmenu.sig=sig; buildMenu(s,!!p.chief,rows); }
  else {
    hmenu.rows.forEach((e,i)=>{ e.row=rows[i]; e.b.disabled=!!rows[i].disabled; if(rows[i].disabled) e.b.title=rows[i].disabled; else e.b.removeAttribute("title"); });
    paintMenu();
  }
  requestAnimationFrame(placeMenu);
}
// ---------- panex: the ⋯ and ✕ buttons of a pane ----------
// paneMenuButton is the ⋯ of every session pane. A patch of the head hands the open menu its new button.
function paneMenuButton(p,s){
  const chief=!!p.chief;
  const x=el("button","iconbtn","⋯"); x.type="button";
  x.dataset.act="pane-menu"; x.title="Session menu"; x.setAttribute("aria-label","Session menu");
  x.setAttribute("aria-haspopup","menu");
  const mine=!!hmenu && hmenu.pid===p.id;
  x.setAttribute("aria-expanded",mine?"true":"false");
  if(mine){
    hmenu.btn=x;
    const rows=menuRowsFor(s,chief), sig=rows.map(r=>r.act).join();
    if(sig!==hmenu.sig){ hmenu.sig=sig; buildMenu(s,chief,rows); }
    requestAnimationFrame(placeMenu);
  }
  x.addEventListener("click",ev=>{
    ev.stopPropagation();
    const was=!!hmenu && hmenu.pid===p.id;
    closePaneMenu();
    if(!was) openMenu(p,sessOf(p.sid),x);
  });
  return x;
}
// paneCloseButton is the ✕ of a session pane: a short press hides the pane, a press held HOLD_MS opens the same menu as the ⋯.
// The click that ends a hold is swallowed so the pane stays.
const HOLD_MS = 500;
function paneCloseButton(p,s,more){
  const x=el("button","iconbtn","✕"); x.type="button";
  x.dataset.act="pane-close"; x.hidden=!!SOLO;x.title="Hold for more"; x.setAttribute("aria-label","Close pane. Hold for more");
  let timer=0, held=false;
  const stop=()=>{ clearTimeout(timer); timer=0; };
  x.addEventListener("pointerdown",ev=>{
    if(ev.pointerType==="mouse" && ev.button!==0) return;
    held=false; stop();
    timer=setTimeout(()=>{
      timer=0;
      // a patch may have replaced this ✕ mid-press; the new head has the live ⋯ and the old ✕ never sees the release
      if(!x.isConnected) return;
      held=true; closePaneMenu(); openMenu(p,sessOf(p.sid),more);
    },HOLD_MS);
  });
  ["pointerup","pointercancel","pointerleave"].forEach(t=>x.addEventListener(t,stop));
  x.addEventListener("contextmenu",ev=>ev.preventDefault());
  x.addEventListener("click",ev=>{
    ev.stopPropagation();
    if(held){ held=false; return; }
    closePaneMenu(); closePane(sessOf(p.sid).id);
  });
  return x;
}
document.addEventListener("pointerdown",ev=>{
  if(hmenu && !hmenu.el.contains(ev.target) && !hmenu.btn.contains(ev.target)) closePaneMenu();
},true);
document.addEventListener("keydown",ev=>{
  if(hmenu && ev.key==="Escape"){ ev.preventDefault(); ev.stopPropagation(); closePaneMenu(); }
},true);
