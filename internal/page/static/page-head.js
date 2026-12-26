"use strict";
// ---------- pending: a send shows at once, in italics, until the harness echoes it ----------
// The transcript carries no message id, so an echo matches on the normalised text, the image count and the send order.
const norm=t=>String(t).trim().replace(/\r\n/g,"\n");
// ---------- send-params: the send request ----------
function paramsOf(p){
  const s=S[p.sid], o=leadWakes(s) ? {name:"chief",topic:s.lead_of,text:p.text} : {name:nameOfId(p.sid),text:p.text};
  if(p.images.length) o.images=p.images.map(x=>({name:x.name,data:x.data}));
  return o;
}
// ---------- pending: the unsent write, the pending rows and their echo ----------
function unsentWrite(){
  try{
    const o={};
    Object.keys(PEND).forEach(id=>{
      const a=PEND[id].filter(p=>!p.accepted && !(p.state==="failed" && p.why==="refused")).map(p=>({text:p.text,images:p.images.length}));
      if(a.length) o[id]=a;
    });
    if(Object.keys(o).length) sessionStorage.setItem(UNSENT_KEY,JSON.stringify(o)); else sessionStorage.removeItem(UNSENT_KEY);
  }catch(e){}
}
function restoreUnsent(){
  try{
    const raw=sessionStorage.getItem(UNSENT_KEY); sessionStorage.removeItem(UNSENT_KEY);
    const o=JSON.parse(raw); if(!o || typeof o!=="object") return;
    Object.keys(o).forEach(sid=>{
      const a=Array.isArray(o[sid]) ? o[sid].filter(r=>r && typeof r.text==="string") : [];
      if(!a.length) return;
      const text=a.map(r=>r.text).join("\n");
      drafts[sid]=drafts[sid] ? text+"\n"+drafts[sid] : text;
      unsentNote[sid]=a.some(r=>r.images>0) ? "images" : true;
    });
  }catch(e){}
}
function dropGonePending(node){
  let any=false;
  Object.keys(PEND).forEach(id=>{ if(nodeOfId(id)===node && !S[id]){ delete PEND[id]; any=true; publish("pend:"+id); } });
  if(any) unsentWrite();
}
// keepDraft: a Quick Capture send, which leaves the session's own message box as it is
function startSend(s,text,list,keepDraft){
  const worker=s.lead_of && !list.length && !keepDraft ? pulseRoute(s,text) : "";
  if(worker){ pulseSendWorker(s,worker,text); return; }
  const p={key:"p"+(++pendKey),sid:s.id,text,images:list.map(x=>({name:x.name,type:x.type,data:x.data,bytes:x.bytes})),nimg:list.length,
    state:"sending",why:"",reason:"",at:Date.now(),mid:"",accepted:false,psGen:0,base:(T[s.id]||{}).last||0,tries:0};
  if(!keepDraft){ delete drafts[s.id]; draftSave(s.id,true); delete unsentNote[s.id]; publish("ui:"+s.id); }
  dropSent(s.id,list);
  (PEND[s.id]||(PEND[s.id]=[])).push(p);
  unsentWrite();
  publish("pend:"+s.id);
  sendPending(s,p);
}
function pendLive(p){ return (PEND[p.sid]||[]).includes(p); }
async function sendPending(s,p){
  const my=++p.tries;
  try{
    let r;
    // an ended session is resumed once and sent to again
    try{ r=await call(s.node,"send",paramsOf(p)); }
    catch(e){
      if(!e || (e.code!=="session_exited" && e.code!=="session_dead")) throw e;
      const q=resumeReq(s);
      await call(q.node,q.method,q.params);
      if(my!==p.tries || !pendLive(p)) return;
      r=await call(s.node,"send",paramsOf(p));
    }
    if(my!==p.tries || !pendLive(p)) return;
    settleAnswer(s,p,r||{});
  }catch(e){
    if(my!==p.tries || !pendLive(p)) return;
    if(e && e.code==="closed"){ p.state="failed"; p.why="lost"; p.reason="connection lost"; }
    else { p.state="failed"; p.why="refused"; p.reason=refusalText(e); }
    unsentWrite();
  }
  publish("pend:"+s.id);
  loadPs(s.node); loadTranscript(s.id);
}
function settleAnswer(s,p,r){
  p.mid=typeof r.message_id==="string" ? r.message_id : "";
  p.accepted=true; p.psGen=psSeen[s.node]||0;
  p.nimg=(r.images||[]).length;
  p.state = r.queued===true || (typeof r.state_before==="string" && r.state_before!=="idle") ? "queued" : "processing";
  p.why=""; p.reason="";
  unsentWrite();
  if(p.images.length && p.images.length!==(r.images||[]).length) { imgErr[s.id]=IMG_OLD_MSG; publish("ui:"+s.id); }
}
function matchPending(s,fresh){
  const list=PEND[s.id]; if(!list || !list.length) return false;
  let moved=false;
  fresh.forEach(e=>{
    if(e.kind!=="user" || e.role!=="operator") return;
    const i=list.findIndex(p=>!(p.state==="failed" && p.why==="refused") && e.n>p.base && norm(e.text)===norm(p.text) && (e.images||[]).length===p.nimg);
    if(i<0) return;
    const p=list.splice(i,1)[0]; moved=true;
    (e.images||[]).forEach((x,k)=>{
      if(x && typeof x.id==="string" && p.images[k]) keepImage(s.id+"/"+x.id,{state:"ready",type:p.images[k].type,data:p.images[k].data});
    });
  });
  if(!list.length) delete PEND[s.id];
  if(moved){ unsentWrite(); publish("pend:"+s.id); }
  return moved;
}
// A harness that rewrote the text leaves no match: once the session is idle with nothing unanswered, the transcript is the truth.
function sweepPending(id){
  const list=PEND[id], cur=S[id]; if(!list || !cur) return false;
  if(cur.state!=="idle" || cur.unanswered) return false;
  const keep=list.filter(p=>!(p.accepted && (psSeen[cur.node]||0)>p.psGen));
  if(keep.length===list.length) return false;
  if(keep.length) PEND[id]=keep; else delete PEND[id];
  unsentWrite();
  publish("pend:"+id);
  return true;
}
function pendingEntry(p,s){
  const d=el("div","msg op pending");
  d.dataset.state=p.state; d.dataset.why=p.why; d.dataset.key=p.key;
  if(p.mid) d.dataset.mid=p.mid;
  const who=el("div","who"); who.append("you \u00b7 ");
  const ps=el("span","pstate"); ps.textContent=p.state; who.appendChild(ps);
  d.appendChild(who);
  if(p.text){ const t=el("div","ptext"); t.textContent=p.text; d.appendChild(t); }
  if(p.images.length){
    const box=el("div","imgs pimgs");
    p.images.forEach(x=>{
      const im=document.createElement("img"); im.className="pend-img"; im.alt=x.name||"image";
      im.src="data:"+x.type+";base64,"+x.data;
      box.appendChild(im);
    });
    d.appendChild(box);
  }
  if(p.state==="failed"){
    const er=el("div","perr"); er.setAttribute("role","alert"); er.textContent=p.reason; d.appendChild(er);
    const act=el("div","pact");
    const rb=el("button","btn","Retry"); rb.type="button"; rb.dataset.act="retry";
    rb.addEventListener("click",()=>retryPending(sessOf(s.id),p));
    const eb=el("button","btn","Edit"); eb.type="button"; eb.dataset.act="edit";
    eb.addEventListener("click",()=>editPending(sessOf(s.id),p));
    act.append(rb,eb); d.appendChild(act);
  }
  return pulseIsTopic(s) ? pulseAvatar(d,pulseSender("")) : d;
}
function retryPending(s,p){
  if(!pendLive(p)) return;
  p.state="sending"; p.why=""; p.reason=""; p.at=Date.now();
  unsentWrite();
  publish("pend:"+s.id);
  sendPending(s,p);
}
function editPending(s,p){
  const list=PEND[s.id]||[], i=list.indexOf(p); if(i<0) return;
  list.splice(i,1); if(!list.length) delete PEND[s.id];
  unsentWrite();
  const draft=drafts[s.id]||"";
  drafts[s.id]=draft.trim() ? p.text+"\n"+draft : p.text;
  if(p.images.length){
    if(!(imgs[s.id]||[]).length){ imgs[s.id]=p.images.map(x=>({key:++imgKey,name:x.name,state:"ready",type:x.type,data:x.data,bytes:x.bytes})); delete imgErr[s.id]; }
    else { imgErr[s.id]="The images of that message were not restored: the box already holds images."; publish("ui:"+s.id); }
  }
  publish("pend:"+s.id, "ui:"+s.id);
}
function pendTick(){
  const now=Date.now();
  let any=false; const failed=new Set();
  Object.keys(PEND).forEach(id=>PEND[id].forEach(p=>{
    if(p.state==="sending" && !p.accepted && now-p.at>=SEND_WAIT_MS){ p.state="failed"; p.why="silent"; p.reason="no answer from "+nodeOfId(id); any=true; failed.add(id); }
  }));
  if(any){ unsentWrite(); publish(...[...failed].map(id=>"pend:"+id)); }
}
// ---------- send-controls: the disarm of the End session tap ----------
function disarm(){ if(armed){ clearTimeout(armed.timer); const id=armed.id; armed=null; publish("ui:"+id); } }
// ---------- ring: the context ring ----------
// The node's ps row carries `context` (absent on an older node and on a terminal session).
// The detail of the head indicator (markButton) holds the context figure.
function ctxPct(p){ return p<1 ? "<1" : String(Math.round(p)); }
function ctxLevel(p){ return p>=90 ? "crit" : p>=70 ? "warn" : "ok"; }
const CTX_WORD={ok:"normal",warn:"high",crit:"critical"};
function ctxOf(s){
  const c=s.context;
  if(!c || typeof c!=="object" || s.terminal) return null;
  const used=+c.used||0, win=+c.window||0, pct=+c.percent||0, model=c.model||s.model||"";
  if(used>0 && win>0){ const level=ctxLevel(pct); return {state:"ring",used,win,pct,level,model}; }
  if(used===0 && !(s.turns>0)) return {state:"empty",used,win,pct:0,model};
  return {state:"none",used,win,pct:0,model};
}
function ctxText(x){
  const n=v=>v.toLocaleString("en-US");
  if(x.state==="empty") return "no turns yet";
  if(x.state==="none") return "This tool reports no context window.";
  return `${ctxPct(x.pct)}% used, ${CTX_WORD[x.level]}. ${n(x.used)} of ${n(x.win)} tokens.`+(x.model?" "+x.model:"");
}
function modelEffort(s){ return s.effort ? (s.model||"-")+" · "+s.effort : (s.model||""); }
function ctxTileText(s){ const x=ctxOf(s); return x && x.state==="ring" ? ctxPct(x.pct)+"% context" : ""; }

// ---------- cache-marker: the prompt cache marker ----------
// The node's ps row carries `cache` (and, for a cold-restart chief, `cold_due_at`; absent on an older node, Codex and a terminal session).
// The page counts down from expires_at on its own clock; the 1 s ticker never redraws.
const markOpen=new Map(), cacheInfo=new WeakMap();
const CACHE_TIER={"5m":"5 minutes","1h":"1 hour"};
const CACHE_WORD={green:"warm",yellow:"cooling",red:"ending"};
function cacheState(left,ttl){ return left*2>ttl ? "green" : left*6>=ttl ? "yellow" : left>0 ? "red" : "cold"; }
function cacheLeft(ms){
  const t=Math.max(0,Math.floor(ms/1000));
  if(t>=3600) return Math.floor(t/3600)+"h "+String(Math.floor(t%3600/60)).padStart(2,"0")+"m";
  if(t>=600) return Math.floor(t/60)+"m";
  return Math.floor(t/60)+":"+String(t%60).padStart(2,"0");
}
function cacheOf(s){
  const c=s.cache;
  if(!c || typeof c!=="object" || s.terminal) return null;
  const used=(s.context && +s.context.used)||0, read=Number.isFinite(+c.read_pct) && c.read_pct!=null ? +c.read_pct : null;
  if(!c.tier) return s.turns>0 ? null : {state:"empty"};
  const ttl=(+c.ttl_s||0)*1000, exp=Date.parse(c.expires_at);
  if(!CACHE_TIER[c.tier] || !(ttl>0) || !Number.isFinite(exp)) return null;
  const cold=Date.parse(s.cold_due_at);
  const x={tier:c.tier,ttl,exp,read,used,cold:Number.isFinite(cold)?cold:null};
  if(s.state==="busy" || s.state==="stalled") return Object.assign(x,{state:"busy"});
  const left=exp-Date.now();
  return Object.assign(x,{state:cacheState(left,ttl),left});
}
function cacheLabel(x,left){
  if(x.state==="empty") return "Prompt cache: no cache yet";
  if(x.state==="busy") return "Prompt cache in use.";
  const tier=" Tier "+CACHE_TIER[x.tier]+". Estimate.";
  return x.state==="cold" ? "Prompt cache cold."+tier : `Prompt cache ${CACHE_WORD[x.state]}, ${cacheLeft(left)} left.`+tier;
}
function cacheDetail(x,left){
  const n=v=>v.toLocaleString("en-US"), d=t=>`<div>${esc(t)}</div>`;
  if(x.state==="empty") return d("no cache yet");
  let h=d(x.state==="busy" ? "Cache in use" : x.state==="cold" ? "Cache cold" : `Cache ${CACHE_WORD[x.state]}, ${cacheLeft(left)} left`);
  h+=d("Tier: "+CACHE_TIER[x.tier]);
  if(x.state!=="busy"){
    if(x.read!=null) h+=d(`Last turn read ${x.read.toFixed(1)}% from the cache`);
    if((x.state==="red" || x.state==="cold") && x.used>0) h+=d(`The next turn rewrites about ${n(x.used)} tokens.`);
  }
  if(x.state!=="busy" && x.cold!=null) h+=d("Cold restart at "+new Date(x.cold).toLocaleTimeString([],{hour:"2-digit",minute:"2-digit"}));
  return h+d("Estimate: counted from the end of the last turn.");
}
function cacheText(state,left){
  return state==="busy" ? "cache in use" : state==="cold" ? "cache cold" : `cache ${CACHE_WORD[state]} ${cacheLeft(left)}`;
}
// "" for no marker or an empty one; a span the ticker moves when a countdown runs
function cacheSpan(s,cls){
  const x=cacheOf(s);
  if(!x || x.state==="empty") return "";
  const live=x.state!=="busy" ? ` data-cexp="${x.exp}" data-cttl="${x.ttl}"` : "";
  return `<span class="${cls}"${live}>${esc(cacheText(x.state,x.left))}</span>`;
}
// ---------- indicator: the head indicator and its detail ----------
// The text of the newest tool line in the pane's log; "" when the session ran none.
function lastToolText(s){
  const t=T[s.id], list=(t&&t.entries)||[];
  let bestN=0, best="";
  for(let i=list.length-1;i>=0;i--){
    if(list[i].kind==="tool" && list[i].text){ bestN=list[i].n||0; best=String(list[i].text); break; }
  }
  const subs=(t&&t.subagents)||null;
  if(subs){
    Object.values(subs).forEach(sub=>{
      if(sub && sub.last_tool && (sub.last_tool_n||0)>bestN){ bestN=sub.last_tool_n||0; best=String(sub.last_tool); }
    });
  }
  return best ? best.split("\n")[0].slice(0,120) : "";
}
function closeMarks(){
  markOpen.clear();
  document.querySelectorAll(".mark-detail:not([hidden])").forEach(d=>{
    d.hidden=true;
    const b=d.previousElementSibling;
    if(b && b.classList.contains("mark")) b.setAttribute("aria-expanded","false");
  });
}
document.addEventListener("pointerdown",ev=>{
  if(markOpen.size && !ev.target.closest(".mark,.mark-detail")) closeMarks();
});
function placeMark(b,d){
  if(!b.isConnected) return;
  const r=b.getBoundingClientRect(), w=d.offsetWidth;
  d.style.top=(r.bottom+4)+"px";
  d.style.left=Math.max(4,Math.min(r.right-w,window.innerWidth-w-8))+"px";
}
// The detail names each level in words: a full context and a cache about to end are different warnings.
function ctxDetail(x){
  const d=t=>`<div>${esc(t)}</div>`;
  if(x.state==="ring") return d(`Context ${ctxPct(x.pct)}% used · ${CTX_WORD[x.level]}`)+d(x.used.toLocaleString("en-US")+" of "+x.win.toLocaleString("en-US")+" tokens")+(x.model?d(x.model):"");
  return d(ctxText(x))+(x.state==="none"&&x.model?d(x.model):"");
}
function markLabel(st,cx,kx,left){
  const p=[st+"."];
  if(cx) p.push(cx.state==="ring" ? "Context "+ctxText(cx) : "Context: "+ctxText(cx));
  if(kx) p.push(cacheLabel(kx,left));
  return p.join(" ");
}
// One 44-unit drawing per state; every shape differs from the others, so colour is never the only signal.
// An idle session with no cache figure, or with the cache gone, draws the dotted empty ring.
const IND_RING='cx="22" cy="22" r="10" fill="none" stroke="currentColor"';
function indShape(st,drain){
  if(st==="idle") return drain>0 ? "arc" : "dotted";
  return {busy:"dashed",asked:"disc",exited:"bar",dead:"cross"}[st];
}
function indBand(st,drain){
  if(st!=="idle") return "";
  return !(drain>0) ? "grey" : drain<8 ? "gone" : drain<25 ? "low" : "ok";
}
// Outer context ring: r=19 track plus a fill of pct percent from the top; absent when the tool reports no context.
function ctxRingSvg(pct){
  if(pct===null || !(pct>=0)) return "";
  const f=Math.max(1,Math.min(100,Math.round(pct)));
  const R='cx="22" cy="22" r="19" fill="none" stroke-width="2.5"';
  return `<circle class="ctx-ring" ${R} stroke="currentColor" style="stroke:var(--ind-track)"/><circle class="ctx-fill" data-fill="${f}" ${R} stroke="currentColor" pathLength="100" stroke-dasharray="${f} 100" transform="rotate(-90 22 22)"/>`;
}
function indSvg(st,drain,pct){
  const shape=indShape(st,drain);
  const body={
    dashed:`<circle ${IND_RING} stroke-width="3.5" stroke-dasharray="5.5 2.35"/><circle cx="22" cy="22" r="3" fill="currentColor"/>`,
    arc:`<circle ${IND_RING} stroke-width="3.5" style="stroke:var(--ind-track)"/><circle ${IND_RING} stroke-width="3.5" stroke-linecap="round" pathLength="100" stroke-dasharray="${drain} 100" transform="rotate(-90 22 22)"/>`,
    dotted:`<circle ${IND_RING} stroke-width="2" stroke-dasharray="1.5 4" stroke-linecap="round"/>`,
    disc:`<circle cx="22" cy="22" r="11.5" stroke-width="2.5" stroke="currentColor" style="fill:var(--ind-askedbg)"/><text x="22" y="26.6" text-anchor="middle" font-size="13" font-weight="700" fill="currentColor" font-family="ui-sans-serif,system-ui">?</text>`,
    bar:`<circle ${IND_RING} stroke-width="2.5"/><path d="M17.5 22h9" stroke="currentColor" stroke-width="2.5" stroke-linecap="round"/>`,
    cross:`<circle ${IND_RING} stroke-width="2.5"/><path d="M18 18l8 8M26 18l-8 8" stroke="currentColor" stroke-width="2.5" stroke-linecap="round"/>`,
  }[shape];
  return `<svg viewBox="0 0 44 44" data-shape="${shape}" aria-hidden="true" focusable="false">${ctxRingSvg(pct)}${body}</svg>`;
}
// Cache time left over the cache lifetime, 0 to 100; null unless the session is idle with a countdown.
function drainOf(st,left,ttl){
  return st==="idle" && Number.isFinite(left) && ttl>0 ? Math.max(0,Math.min(100,Math.round(100*left/ttl))) : null;
}
// Sets drain and band, and redraws the shape when the drain changed; the 1 s ticker calls it too.
function paintInd(b,drain){
  const st=b.dataset.state, was=b.dataset.drain+"|"+b.dataset.pct;
  const pct=b.dataset.ctx==="ring" ? +b.dataset.pct : null;
  if(drain===null){ b.removeAttribute("data-drain"); b.style.removeProperty("--drain"); }
  else { b.dataset.drain=String(drain); b.style.setProperty("--drain",String(drain)); }
  const band=indBand(st,drain);
  if(band) b.dataset.band=band; else b.removeAttribute("data-band");
  if(b.firstChild && was===(drain===null?undefined:String(drain))+"|"+b.dataset.pct) return;
  b.innerHTML=indSvg(st,drain,pct);
}
function markButton(s){
  const cx=ctxOf(s), kx=cacheOf(s), st=indState(s);
  const b=el("button","mark"); b.type="button"; b.dataset.state=st;
  if(cx){
    b.dataset.ctx=cx.state;
    if(cx.state==="ring"){ b.dataset.pct=String(s.context.percent); b.dataset.level=cx.level; }
  }
  if(kx){
    b.dataset.cache=kx.state;
    if(kx.tier) b.dataset.tier=kx.tier;
    if(kx.state!=="empty" && kx.state!=="busy"){
      b.dataset.cexp=String(kx.exp); b.dataset.cttl=String(kx.ttl);
      if(kx.state!=="cold") b.dataset.left=String(Math.floor(kx.left/1000));
    }
  }
  b.setAttribute("aria-label",markLabel(st,cx,kx,kx&&kx.left));
  paintInd(b,drainOf(st,kx&&kx.left,kx&&kx.ttl));
  const d=el("div","mark-detail"); d.setAttribute("role","tooltip");
  const row=(label,cls)=>{
    const r=el("div","mrow"), v=el("span",cls||"");
    r.append(el("span","",esc(label)),v); d.append(r);
    return v;
  };
  let dc=null;
  if(kx){ dc=row("Cache","mark-cache"); dc.innerHTML=cacheDetail(kx,kx.left); }
  if(cx) row("Context","mark-ctx").innerHTML=ctxDetail(cx);
  if(s.model) row("Model").textContent=modelEffort(s);
  if(s.tool) row("Tool").textContent=toolLabel(s.tool,s.config);
  const lt=lastToolText(s);
  if(lt) row("Last tool").textContent=lt;
  if(!d.firstChild) d.append(el("div","",esc(stateWord(s))));
  if(kx) cacheInfo.set(b,{x:kx,cx,dc,sig:kx.state+"|"+(kx.state==="busy"||kx.state==="empty"?"":cacheLeft(kx.left))});
  const set=m=>{
    if(m) markOpen.set(s.id,m); else markOpen.delete(s.id);
    d.hidden=!m; b.setAttribute("aria-expanded",m?"true":"false");
    if(m) placeMark(b,d);
  };
  set(markOpen.get(s.id)||null);
  if(markOpen.has(s.id)) requestAnimationFrame(()=>{ if(!d.hidden) placeMark(b,d); });
  // a mouse click while hover shows the detail pins it; a tap or key press toggles
  b.addEventListener("click",ev=>{
    ev.stopPropagation();
    const m=markOpen.get(s.id);
    if(ev.pointerType==="mouse") set(m==="hover" ? "pinned" : m ? null : "pinned");
    else set(m ? null : "pinned");
  });
  b.addEventListener("dblclick",ev=>ev.stopPropagation());
  // a touch tap also fires mouse-compat events; only a real mouse hovers
  b.addEventListener("pointerenter",ev=>{ if(ev.pointerType==="mouse" && !markOpen.has(s.id)) set("hover"); });
  b.addEventListener("pointerleave",ev=>{ if(ev.pointerType==="mouse" && markOpen.get(s.id)==="hover") set(null); });
  return [b,d];
}
function cacheTick(){
  const now=Date.now();
  document.querySelectorAll("[data-cexp]").forEach(e=>{
    const exp=+e.dataset.cexp, ttl=+e.dataset.cttl;
    if(!(ttl>0) || !Number.isFinite(exp)) return;
    const left=exp-now, st=cacheState(left,ttl);
    const info=cacheInfo.get(e);
    if(!info){
      const t=cacheText(st,left);
      if(e.textContent!==t) e.textContent=t;
      return;
    }
    const sig=st+"|"+cacheLeft(left), secs=st==="cold" ? null : String(Math.floor(left/1000));
    if(e.dataset.cache!==st) e.dataset.cache=st;
    if(secs===null){ if(e.hasAttribute("data-left")) e.removeAttribute("data-left"); }
    else if(e.dataset.left!==secs) e.dataset.left=secs;
    if(info.sig!==sig){
      info.sig=sig;
      const x=Object.assign({},info.x,{state:st});
      e.setAttribute("aria-label",markLabel(e.dataset.state,info.cx,x,left));
      info.dc.innerHTML=cacheDetail(x,left);
    }
    paintInd(e,drainOf(e.dataset.state,left,ttl));
  });
}

// ---------- age: message age ----------
// the time of the last line the session produced, counted from the page's own clock
function ageAt(s){
  if(!s || s.terminal || !s.last_message_at) return null;
  const ms=Date.parse(s.last_message_at);
  return Number.isFinite(ms) ? {ms,iso:new Date(ms).toISOString()} : null;
}
function ageSecs(ms,now){ return Math.max(0,Math.floor((now-ms)/1000)); }
function ageCompact(secs){
  return secs<60 ? secs+"s" : secs<3600 ? Math.floor(secs/60)+"m" : secs<86400 ? Math.floor(secs/3600)+"h" : Math.floor(secs/86400)+"d";
}
function ageWords(secs){
  const [n,u]=secs<60 ? [secs,"second"] : secs<3600 ? [Math.floor(secs/60),"minute"] : secs<86400 ? [Math.floor(secs/3600),"hour"] : [Math.floor(secs/86400),"day"];
  return n+" "+u+(n===1?"":"s");
}
function ageElement(s){
  const a=ageAt(s); if(!a) return null;
  const secs=ageSecs(a.ms,Date.now());
  const e=el("time","age"); e.dataset.aat=String(a.ms); e.setAttribute("datetime",a.iso);
  e.title="Last message "+new Date(a.ms).toLocaleString(undefined,{dateStyle:"medium",timeStyle:"medium"});
  e.textContent=ageCompact(secs)+" ago";
  e.setAttribute("aria-label","Last message "+ageWords(secs)+" ago");
  return e;
}
// "" when there is no age; a span the ticker rewrites as data-apre + compact + " ago"
function ageSpan(s,cls,pre){
  const a=ageAt(s); if(!a) return "";
  return `<span class="${cls}" data-aat="${a.ms}" data-apre="${esc(pre)}">${esc(pre+ageCompact(ageSecs(a.ms,Date.now()))+" ago")}</span>`;
}
function ageTick(){
  const now=Date.now();
  document.querySelectorAll("[data-aat]").forEach(e=>{
    const ms=+e.dataset.aat; if(!Number.isFinite(ms)) return;
    const secs=ageSecs(ms,now);
    const t=(e.dataset.apre||"")+ageCompact(secs)+" ago";
    if(e.textContent!==t) e.textContent=t;
    if(e.tagName==="TIME"){
      const l="Last message "+ageWords(secs)+" ago";
      if(e.getAttribute("aria-label")!==l) e.setAttribute("aria-label",l);
    }
  });
}
// ---------- clock: the one-second ticker ----------
let lastMinute=Math.floor(Date.now()/60000);
function clockTick(){
  cacheTick(); ageTick(); pendTick();
  const m=Math.floor(Date.now()/60000); if(m!==lastMinute){ lastMinute=m; publish("minute"); }
}
setInterval(clockTick,1000);
addEventListener("visibilitychange",()=>{ if(document.visibilityState==="visible") clockTick(); });

// ---------- pane-head: indicator states, rename and the pane ----------
function indState(s){
  if(s.state==="dead") return "dead";
  if(s.state==="exited") return "exited";
  if(s.latest_question) return "asked";
  if(s.state==="busy" || s.state==="stalled") return "busy";
  return "idle";
}
function stateWord(s){ return s.gone ? "gone" : isDown(s.node) ? "unreachable" : s.state==="stalled" ? "stalled" : s.state==="idle" && s.reason==="cancelled" ? "idle · cancelled" : stateLabel(s.state); }
// "idle · 43s ago"; a busy session shows the word alone
function stateLine(s){
  const e=el("small","pstate"); e.dataset.state=indState(s);
  e.title=noteOf(s); e.append(stateWord(s));
  const a = indState(s)!=="busy" && !s.gone ? ageElement(s) : null;
  if(a){ e.append(" · "); e.appendChild(a); }
  return e;
}
function startRename(s){
  const prev=renaming && renaming.id;
  renaming={id:s.id,text:s.title||"",err:"",open:true};
  publish("ui:"+s.id);
  if(prev && prev!==s.id) publish("ui:"+prev);   // a box open in another pane closes
}
function stopRename(){ const id=renaming&&renaming.id; renaming=null; if(id) publish("ui:"+id); }
async function saveRename(s){
  const r=renaming; if(!r || r.id!==s.id) return;
  const title=r.text.trim();
  if(!title || title===(s.title||"")) return stopRename();
  try{
    const res=await call(s.node,"rename",{name:s.name,title});
    if(S[s.id]) S[s.id].title=res.title;
    renaming=null;
  }catch(e){ if(renaming===r) r.err=refusalText(e); }
  publish("ui:"+s.id,"sess:"+s.id); refreshCrumbs(); loadPs(s.node);
}
// The title is plain text: a tap or a drag that starts on it never renames. Rename is a row of the ⋯ menu.
function titleEl(s,chief){
  const t=el("span","ptitle"); t.textContent=titleOf(s,chief);
  if(isNarrow()){ t.textContent=""; t.append(el("span","ptname",esc(titleOf(s,chief)))); t.appendChild(stateLine(s)); }
  return t;
}
// The edit box is built once when rename opens and kept while it is open; an error from the node patches its message alone.
function renameForm(s){
  const id=s.id, f=el("form","renameform");
  const i=el("input","renameinput"); i.type="text"; i.value=renaming.text; i.setAttribute("aria-label","Session title");
  i.addEventListener("input",()=>{ renaming.text=i.value; });
  i.addEventListener("keydown",ev=>{ if(ev.key==="Escape"){ ev.preventDefault(); ev.stopPropagation(); stopRename(); } });
  i.addEventListener("dblclick",ev=>ev.stopPropagation());
  i.addEventListener("click",ev=>ev.stopPropagation());
  f.addEventListener("submit",ev=>{ ev.preventDefault(); saveRename(sessOf(id)); });
  f.append(i);
  return f;
}
function paintRenameErr(f){
  let m=f.querySelector(".renameerr");
  if(!renaming || !renaming.err){ if(m) m.remove(); return; }
  if(!m){ m=el("span","renameerr"); m.setAttribute("role","alert"); f.append(m); }
  if(m.textContent!==renaming.err) m.textContent=renaming.err;
}
// the breadcrumb of the zoomed pane follows a rename at once
function refreshCrumbs(){ const path=find(tree(),zoom); if(path) crumbs(path); }
// what the mark shows apart from the clock: a tick rewrites the countdown in place
function markSig(s){
  const cx=ctxOf(s), kx=cacheOf(s);
  return JSON.stringify([indState(s),cx&&[cx.state,cx.level,s.context&&s.context.percent],kx&&[kx.state,kx.tier,kx.exp,kx.ttl],s.model,s.effort,s.tool,s.config,lastToolText(s),stateWord(s)]);
}
// headWant lists the parts of a session head in order. A part whose sig held stays as it is; the rename box,
// the menu button and the close button are made once.
function headWant(h,p,s,x){
  const chief=!!p.chief, narrow=x.narrow, w=[];
  if(!chief && !narrow) w.push({key:"grip",sig:"",make:()=>el("span","grip")});
  const ms=markSig(s); let pair=null; const mk=()=>pair||(pair=markButton(s));
  w.push({key:"mark",sig:ms,make:()=>mk()[0]},{key:"markd",sig:ms,make:()=>mk()[1]});
  if(renaming && renaming.id===s.id && !chief) w.push({key:"title",sig:"rename",make:()=>renameForm(s)});
  else w.push({key:"title",sig:JSON.stringify([titleOf(s,chief),narrow&&[stateWord(s),indState(s),noteOf(s),s.last_message_at,!!s.terminal,!!s.gone]]),make:()=>titleEl(s,chief)});
  if(narrow){
    const slot=actionSlot(s,x);
    if(slot){ slot.classList.add("hact"); w.push({key:"slot",sig:slot.outerHTML,make:()=>slot}); }
  } else {
    if(ageAt(s)) w.push({key:"age",sig:s.last_message_at,make:()=>ageElement(s)});
    w.push({key:"meta",sig:s.node+"/"+s.name,make:()=>el("span","pmeta",esc(s.node+"/"+s.name))});
    w.push({key:"sp",sig:"",make:()=>el("span","sp")});
    if(s.tool) w.push({key:"tool",sig:toolLabel(s.tool,s.config),make:()=>el("span","chip",esc(toolLabel(s.tool,s.config)))});
    if(modelEffort(s)) w.push({key:"model",sig:modelEffort(s),make:()=>el("span","chip",esc(modelEffort(s)))});
  }
  w.push({key:"more",sig:"",make:()=>paneMenuButton(p,s)});
  if(!chief) w.push({key:"close",sig:"",make:()=>paneCloseButton(p,s,h.querySelector(':scope > [data-act="pane-menu"]'))});
  return w;
}
// a rename box that just opened takes the focus once it is on screen
function focusRename(h){
  const i=h.isConnected && renaming && renaming.open && h.querySelector(":scope > .renameform input");
  if(i){ renaming.open=false; i.focus(); i.select(); }
}
// syncHead patches the head of session pane o in place: the focused part, an open rename box and an open menu stay.
function syncHead(h,p,s,x){
  if(h.parentElement) stampRole(h.parentElement,p.kind==="session" ? roleOf(s) : "");
  const fa=document.activeElement, fk=fa && h.contains(fa) ? [...h.children].find(c=>c===fa||c.contains(fa)) : null, fkey=fk && fk._k;
  syncKeyed(h,headWant(h,p,s,x));
  if(!p.chief && !x.narrow) h.setAttribute("aria-label",titleOf(s,false)+" pane");
  syncMenu(p,s);
  const f=h.querySelector(":scope > .renameform");
  if(f) paintRenameErr(f);
  focusRename(h);
  if(fkey && !h.contains(document.activeElement)){ const n=[...h.children].find(c=>c._k===fkey); if(n && n.focus) n.focus(); }
}

function pane(p){
  const e = el("section","pane"); e.dataset.id=p.id; e.dataset.kind=p.kind; if(p.sid) e.dataset.sid=p.sid;
  const h = el("div","phead");
  const s = p.sid && sessOf(p.sid);
  const sx = p.kind==="session" ? chatCtx(s,p.chief) : null;
  stampRole(e,p.kind==="session" ? roleOf(s) : "");
  if(sx && (s.terminal || sx.asTerm)){ e.dataset.terminal="1"; shown.add(p.sid); }
  if(sx) syncHead(h,p,s,sx);
  else h.innerHTML = `<span class="ptitle">${esc(label(p))}</span><span class="sp"></span>`;
  if(p.kind==="nodes") h.appendChild(pinButton());
  if(p.kind==="mockup"){ e.dataset.state="loading"; mockupHead(h,p); }
  if(p.kind==="file"){ e.dataset.state="loading"; fileHead(h,p); }
  h.title = TAP+" to zoom";
  if((p.kind==="file" || p.kind==="mockup") && !isNarrow()){ h.prepend(el("span","grip")); h.title = TAP+" to zoom · drag to swap"; }
  if(p.kind==="session" && !p.chief && !isNarrow()){
    h.title = TAP+" to zoom · drag to swap";
    h.tabIndex=0; h.setAttribute("role","group");
    h.setAttribute("aria-label",titleOf(s,false)+" pane");
    h.setAttribute("aria-keyshortcuts","Alt+ArrowUp Alt+ArrowDown");
  }
  h.addEventListener("dblclick",()=>zoom===p.id?zoomOut():zoomTo(p.id,e));
  // iOS sends no dblclick for a touch double tap, so two touch taps within 350 ms on the bare header zoom it.
  let lastTap=-1e9;
  h.addEventListener("pointerup",ev=>{
    if(ev.pointerType!=="touch" || ev.target.closest('button,input,a,.mark-detail')) return;
    if(ev.timeStamp-lastTap<350){ lastTap=-1e9; zoomTo(p.id,e); } else lastTap=ev.timeStamp;
  });
  const b = el("div","pbody");
  if(INPLACE.has(p.kind)) patchBody(p.kind,b);
  else if(p.kind==="session") chatBody(b,s,sx);
  else if(p.kind==="mockup") mockupBody(b,mockupOf(p.mid));
  else if(p.kind==="file") fileBody(b,fileOf(p.fid),p.fid);
  else b.appendChild(el("div","empty-note","Open a session from Nodes"));
  e.append(h,b); e._head=h; e._body=b; return e;
}
function pinButton(){
  const b=el("button","iconbtn pinbtn",`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 3h6l-1 6 4 4H6l4-4zM12 13v8"/></svg>`);
  b.type="button"; b.dataset.act="pane-pin";
  const paint=()=>{ const on=sidePinned(); b.setAttribute("aria-pressed",String(on)); b.title=on?"Unpin: fold the Overview away":"Pin the Overview"; b.setAttribute("aria-label",b.title); };
  paint();
  b.addEventListener("click",ev=>{ ev.stopPropagation(); setPinned(!sidePinned()); paint(); });
  return b;
}
// Reload asks the node for a fresh token (the old one ends) and points the frame at the new url; close ends the pane on every device.
function mockupHead(h,p){
  const re=el("button","iconbtn","⟳");
  re.dataset.act="mockup-reload"; re.title="Reload mockup"; re.setAttribute("aria-label","Reload mockup");
  re.addEventListener("click",async ev=>{
    ev.stopPropagation();
    try{
      const r=await call("","mockups",{renew:p.mid});
      const m=mockupOf(p.mid); if(m) m.url=r.url;
      const f=FRAMES.get(p.mid);
      if(f){ f.dataset.loaded=""; paneState(f); f.src=r.url; }
    }catch(e){ toast((e&&e.message)||"failed"); }
  });
  const x=el("button","iconbtn","✕");
  x.dataset.act="mockup-close"; x.title="Close mockup"; x.setAttribute("aria-label","Close mockup");
  x.addEventListener("click",async ev=>{
    ev.stopPropagation();
    try{ await call("","mockups",{close:p.mid}); }catch(e){ toast((e&&e.message)||"failed"); }
  });
  h.append(re,x);
}

// ---------- file pane header ----------
// The title is the file name, the subtitle <host>:<path> (just the path for this node); Reload renews the link, which ends the old one, and close ends the pane on every device.
function fileHead(h,p){
  const f=fileOf(p.fid);
  h.innerHTML=`<span class="ptitle">${esc(f?f.name:"File")}</span><span class="psub"></span><span class="sp"></span>`;
  if(f){
    const sub=h.querySelector(".psub"), full=f.host===LOCAL ? f.path : f.host+":"+f.path;
    sub.textContent=full; sub.title=full;
    if(/\.(md|markdown)$/i.test(f.name)){
      const t=el("button","iconbtn filesrc",FILE_SRC.has(p.fid)?"Rendered":"Source");
      t.dataset.act="file-source"; t.title="Toggle the source"; t.setAttribute("aria-label","Toggle the source");
      t.addEventListener("click",ev=>{
        ev.stopPropagation();
        if(FILE_SRC.has(p.fid)) FILE_SRC.delete(p.fid); else FILE_SRC.add(p.fid);
        t.textContent=FILE_SRC.has(p.fid)?"Rendered":"Source";
        const pe=paneEl(p.id), b=pe&&pe.querySelector(":scope > .pbody");
        if(b){ b.replaceChildren(); fileBody(b,fileOf(p.fid),p.fid); }
      });
      h.appendChild(t);
    }
  }
  const re=el("button","iconbtn","⟳");
  re.dataset.act="file-reload"; re.title="Reload file"; re.setAttribute("aria-label","Reload file");
  re.addEventListener("click",async ev=>{
    ev.stopPropagation();
    try{ await call("","files",{renew:p.fid}); }catch(e){ toast((e&&e.message)||"failed"); }
  });
  const x=el("button","iconbtn","✕");
  x.dataset.act="file-close"; x.title="Close file"; x.setAttribute("aria-label","Close file");
  x.addEventListener("click",async ev=>{
    ev.stopPropagation();
    try{ await call("","files",{close:p.fid}); }catch(e){ toast((e&&e.message)||"failed"); }
  });
  h.append(re,x);
}
