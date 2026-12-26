"use strict";
// ---------- keys: close, zoom, step keys and the crumbs ----------
function closePane(id){
  const ord=phoneOrder();
  open=open.filter(x=>x!==id); save(); delete T[id]; termSet(id,false);
  if(zoom==="p:"+id && isNarrow()){
    const i=ord.indexOf(id), c=chiefId(), next=i>=0&&i+1<ord.length ? ord[i+1] : (c&&c!==id ? c : null);
    if(next && find(tree(),"p:"+next)){ zoom="p:"+next; zprev=null; } else zoom="root";
  } else if(zoom==="p:"+id || !find(tree(),zoom)) zoom="root";
  layout(); toast("Pane closed. "+id+" keeps running.");
}
// Esc undoes the last zoom-in when that was an ancestor, else goes up one level; a deep split tree makes one level per Esc tedious
let zprev=null;
const TOUCH=matchMedia("(pointer:coarse)").matches, TAP=TOUCH?"Double-tap":"Double-click";
// a pane rebuilds its content into its own el, so a header listener may hold a spare; the live one is the registry's
function zoomTo(id,fromEl){ if(id===zoom) return; const f=fromEl && !fromEl.isConnected ? paneEl(id) : fromEl; const r=f?f.getBoundingClientRect():null; zprev=zoom; zoom=id; layout(r); }
function isNarrow(){ return matchMedia("(max-width:640px)").matches; }
function step(dir){
  const ord=phoneOrder(), i=ord.indexOf(zoom.slice(2)), j=i+dir;
  if(i<0 || j<0 || j>=ord.length) return;
  zoom="p:"+ord[j]; zprev=null; layout();
  if(!opPrefs.reduceMotion())
    holdFrames(ws.firstChild.animate([{transform:`translateX(${dir*30}%)`,opacity:0},{transform:"none",opacity:1}],{duration:200,easing:"cubic-bezier(.2,.7,.2,1)"}));
}
// ---------- swipe: the deck swipe ----------
let sx=0, sy=0, swiping=false;
ws.addEventListener("touchstart",e=>{
  swiping = isNarrow() && zoom.startsWith("p:") && !e.target.closest("textarea,input,pre,.tablewrap");
  sx=e.touches[0].clientX; sy=e.touches[0].clientY;
},{passive:true});
ws.addEventListener("touchend",e=>{
  if(!swiping) return; swiping=false;
  const dx=e.changedTouches[0].clientX-sx, dy=e.changedTouches[0].clientY-sy;
  if(Math.abs(dx)>60 && Math.abs(dx)>Math.abs(dy)*1.5) step(dx<0?1:-1);
},{passive:true});
// ---------- keys: the step keys and the Keys panel ----------
// Ctrl+, Ctrl+. and Ctrl+/ step to the previous or next session and up to the list, in the single-pane view only.
// The bindings are the browser's localStorage key op-page-keys: {"prev":",","next":".","up":"/"}, each a single character.
const KEYS_KEY = "op-page-keys", KEY_DEFAULTS = {prev:",",next:".",up:"/"}, KEY_NAMES = {prev:"Previous session",next:"Next session",up:"Up to the list"};
function loadKeys(){
  const k=Object.assign({},KEY_DEFAULTS), v=lsGet(KEYS_KEY);
  if(v && typeof v==="object" && !Array.isArray(v)){
    const c=Object.assign({},k);
    for(const a in KEY_DEFAULTS) if(typeof v[a]==="string" && [...v[a]].length===1 && v[a]!==" ") c[a]=v[a].toLowerCase();
    if(new Set(Object.values(c)).size===3) return c;
  }
  return k;
}
let stepKeys=loadKeys(), keyCapture=null;
function keyLabel(a){ const c=stepKeys[a]; return "Ctrl+"+(c.length===1 ? c.toUpperCase() : c); }
function stepKeyHandler(ev){
  if(keyCapture || ev.isComposing || ev.keyCode===229) return;
  if(!ev.ctrlKey || ev.shiftKey || ev.altKey || ev.metaKey) return;
  const a=Object.keys(stepKeys).find(n=>stepKeys[n]===String(ev.key).toLowerCase());
  if(!a || !isNarrow() || !zoom.startsWith("p:")) return;
  if(document.activeElement && document.activeElement.closest("#ws .term[data-term=live]")) return;
  const boxed=document.activeElement && document.activeElement.tagName==="TEXTAREA" && ws.contains(document.activeElement);
  const before=zoom;
  if(a==="up"){ zoom="root"; zprev=null; layout(); backToMode(); }
  else step(a==="prev" ? -1 : 1);
  if(zoom===before) return;
  ev.preventDefault();
  if(boxed && a!=="up"){ const ta=ws.querySelector("form.compose textarea:not([disabled])"); if(ta) ta.focus(); }
}
addEventListener("keydown",stepKeyHandler,true);
function setStepKey(a,c){
  const n=Object.assign({},stepKeys,{[a]:c});
  if(new Set(Object.values(n)).size<3) return false;
  stepKeys=n;
  lsSet(KEYS_KEY,n);
  return true;
}
// Listens on the window, not the button: WebKit does not focus a clicked button.
function captureKeyHandler(ev){
  const a=keyCapture;
  if(!a || ["Control","Shift","Alt","Meta"].includes(ev.key)) return;
  ev.preventDefault(); ev.stopPropagation();
  if(ev.key==="Escape"){ keyCapture=null; return keysRedraw(); }
  const c=String(ev.key).toLowerCase();
  if(!ev.ctrlKey || ev.shiftKey || ev.altKey || ev.metaKey || [...c].length!==1 || c===" ") return toast("Press Ctrl with one character key.");
  if(!setStepKey(a,c)) return toast(keyLabel(Object.keys(stepKeys).find(n=>stepKeys[n]===c))+" is already in use.");
  keyCapture=null; keysRedraw(); refreshCrumbs();
}
addEventListener("keydown",captureKeyHandler,true);
let keysRedraw=()=>{};
function keysPanel(){
  let p=document.getElementById("keysPanel");
  if(p){ p.remove(); keyCapture=null; return; }
  p=el("div","keyspanel"); p.id="keysPanel"; p.setAttribute("role","group"); p.setAttribute("aria-label","Session keys");
  const draw=()=>{
    p.replaceChildren(el("div","kh","Keys on a narrow screen (Ctrl + a key)"));
    for(const a of Object.keys(KEY_DEFAULTS)){
      const row=el("div","krow"), b=el("button","tbtn",keyCapture===a ? "Press a key…" : keyLabel(a));
      b.type="button"; b.dataset.keyAction=a; b.dataset.key=stepKeys[a];
      b.setAttribute("aria-label",KEY_NAMES[a]+": "+keyLabel(a));
      b.addEventListener("click",()=>{ keyCapture=keyCapture===a ? null : a; draw(); });
      row.append(el("span","kn",KEY_NAMES[a]),b); p.appendChild(row);
    }
    const r=el("button","tbtn","Reset"); r.type="button"; r.dataset.keyAction="reset";
    r.addEventListener("click",()=>{ stepKeys=Object.assign({},KEY_DEFAULTS); lsSet(KEYS_KEY,null); keyCapture=null; draw(); refreshCrumbs(); });
    p.appendChild(r);
  };
  keysRedraw=draw; draw();
  document.body.appendChild(p);
}
function zoomOut(){ if(zoom==="root") return; if(isNarrow()){ zoom="root"; zprev=null; layout(); return backToMode(); } const p=find(tree(),zoom); const back=zprev && p.slice(0,-1).some(t=>t.id===zprev); zoom = back ? zprev : p.length>1 ? p[p.length-2].id : "root"; zprev=null; layout(); backToMode(); }
function crumbs(path){
  const c=document.getElementById("crumbs"); c.replaceChildren();
  if(isNarrow() && path.length>1){
    const back=el("button","back","‹ Sessions"); back.title="All sessions ("+keyLabel("up")+")"; back.addEventListener("click",()=>{ zoom="root"; zprev=null; layout(); backToMode(); });
    c.appendChild(back);
    const ord=phoneOrder(), i=ord.indexOf(zoom.slice(2));
    if(i>=0 && ord.length>1){
      const pager=el("span","pager");
      const prev=el("button","pg","‹"), next=el("button","pg","›");
      prev.setAttribute("aria-label","Previous session"); next.setAttribute("aria-label","Next session");
      prev.title="Previous session ("+keyLabel("prev")+")"; next.title="Next session ("+keyLabel("next")+")";
      prev.disabled=i===0; next.disabled=i===ord.length-1;
      prev.addEventListener("click",()=>step(-1)); next.addEventListener("click",()=>step(1));
      pager.append(prev, el("span","pgn",`${i+1} / ${ord.length}`), next);
      c.appendChild(pager);
    }
    return;
  }
  path.forEach((t,i)=>{
    if(i) c.appendChild(el("span","sep","›"));
    const b=el("button",null,esc(label(t))); if(i===path.length-1) b.setAttribute("aria-current","true");
    b.addEventListener("click",()=>{ zoom=t.id; zprev=null; if(t.id==="root") setMode("workspace"); layout(); }); c.appendChild(b);
  });
}
function fly(root,from){
  if(opPrefs.reduceMotion()) return;
  const to=ws.getBoundingClientRect();
  holdFrames(root.animate([{transform:`translate(${from.left-to.left}px,${from.top-to.top}px) scale(${from.width/to.width},${from.height/to.height})`,opacity:.6},{transform:"none",opacity:1}],{duration:220,easing:"cubic-bezier(.2,.7,.2,1)"}));
}
function flash(id){ const e=ws.querySelector(`[data-id="${CSS.escape(id)}"]`); if(e) e.animate([{boxShadow:"0 0 0 2px var(--accent)"},{boxShadow:"0 0 0 0 transparent"}],{duration:900}); }
let tt; function toast(m){ const t=document.getElementById("toast"); t.textContent=m; t.classList.add("show"); clearTimeout(tt); tt=setTimeout(()=>t.classList.remove("show"),2200); }

// ---------- usagepane: the quota windows of each tool that reports them, under Nodes ----------
let USAGE=null;
// The node reads on its own slow timer and sends an event only when a reading changes, so an idle page asks for nothing.
function startUsage(){
  const my=gen;
  call("","usage",{follow:true},ev=>{
    if(my!==gen) return;
    const tools=(ev&&ev.tools)||[], j=JSON.stringify(tools);
    if(USAGE && USAGE.json===j) return;
    USAGE={json:j,tools};
    publish("usage");
  }).catch(()=>{}).then(()=>{
    // the relay's link to the node can close under the follow while this socket stays open; resync never runs then
    if(my===gen && sock && sock.readyState===1) setTimeout(()=>{ if(my===gen && sock && sock.readyState===1) startUsage(); },5000);
  });
}
function usageResets(at){
  if(!at) return "";
  const ms=at*1000-Date.now();
  if(ms<=0) return "resets now";
  if(ms<864e5){ const m=Math.round(ms/60000); return "resets in "+Math.floor(m/60)+" h "+(m%60)+" m"; }
  const d=new Date(at*1000);
  return "resets "+d.toLocaleDateString(undefined,{month:"short",day:"numeric"})+", "+d.toLocaleTimeString(undefined,{hour:"numeric"}).toLowerCase();
}
// a window's length in minutes from the name the node sends; 0 when unknown
function usageMins(n){ const m=/^(\d+)_min$/.exec(n); return m ? +m[1] : /^five_hour$|5h$/.test(n) ? 300 : /^seven_day$|weekly$/.test(n) ? 10080 : 0; }
// usagePace projects the burn so far to the reset; null for a five-hour window, when the reset is unknown or past, or before a tenth of the window or 15% use
function usagePace(w,mins,now){
  const span=mins*60, left=(w.resets_at||0)-now/1000, el=Math.min(1,1-left/span);
  if(!span||mins===300||left<=0||el<.1||w.used<15) return null;
  const proj=w.used/el, k=w.used>=100||proj>120 ? "out" : proj<=95 ? "clean" : "tight";
  const unit=mins<1440?"hr":"day", per=unit==="hr"?3600:86400, rate=w.used/(el*span);
  let pill=k==="clean"?"":"Tight";
  if(k==="out"){ const out=new Date(now+(100-w.used)/rate*1000); pill=w.used>=100?"At limit":"Out "+(out-now<864e5?out.toLocaleTimeString(undefined,{hour:"numeric",minute:"2-digit"}).toLowerCase():out.toLocaleDateString(undefined,{weekday:"short"})); }
  return {k,pill,elapsed:Math.round(el*100),burn:Math.round(rate*per),left:Math.round(Math.max(0,100-w.used)/(left/per)),unit};
}
const usageOpen=new Set();
function usageBody(b){
  if(!USAGE) return;
  const box=el("div","usage"); box.dataset.part="usage";
  box.appendChild(el("div","ulabel","Usage"));
  USAGE.tools.forEach(t=>{
    const label=t.label||t.tool;
    const sec=el("div","utool"); sec.dataset.tool=t.tool;
    const wins=t.windows||[];
    const at=t.taken_at?new Date(t.taken_at*1000):null;
    const when=at?"updated "+(at.toDateString()===new Date().toDateString()?"":at.toLocaleDateString(undefined,{month:"short",day:"numeric"})+", ")+at.toLocaleTimeString(undefined,{hour:"2-digit",minute:"2-digit",hour12:false}):"";
    sec.appendChild(el("div","uhead",`<span class="uname">${esc(label)}</span>${wins.length&&when?`<span class="uwhen">${esc(when)}</span>`:""}${wins.length&&t.stale?`<span class="ustale">stale</span>`:""}`));
    if(!wins.length) sec.appendChild(el("div","unone","No usage reading from this tool."));
    wins.forEach(w=>{
      const l=w.label||w.name;
      const pct=Math.max(0,Math.min(100,Math.round(w.used)));
      const p=t.stale?null:usagePace(w,usageMins(w.name),Date.now()), key=t.tool+"|"+l, open=!!p&&usageOpen.has(key);
      const lvl=p?{clean:"ok",tight:"warn",out:"crit"}[p.k]:w.used>=90?"crit":w.used>=70?"warn":"ok";
      const row=el("div","uwin"); row.dataset.window=l;
      if(p){ row.dataset.pace=p.k; row.setAttribute("aria-expanded",open); row.addEventListener("click",()=>{ toggleSet(usageOpen,key); publish("usage"); }); }
      row.innerHTML=`<span class="ul">${esc(l)}</span><span class="ubar ${lvl}" role="progressbar" aria-label="${esc(label+" "+l)}" aria-valuemin="0" aria-valuemax="100" aria-valuenow="${pct}"><i style="width:${pct}%"></i></span><span class="up">${pct}%</span>${w.resets_at?`<span class="ur">${esc(usageResets(w.resets_at))}${p&&p.pill?`<span class="upace">${esc(p.pill)}</span>`:""}</span>`:""}${open?`<div class="udrawer"><span>Elapsed ${p.elapsed}%</span><span>Burn ${p.burn}%/${p.unit}</span><span>Left ${p.left}%/${p.unit}</span></div>`:""}`;
      sec.appendChild(row);
    });
    box.appendChild(sec);
  });
  b.appendChild(box);
}

// ---------- text: text helpers ----------
function esc(s){ return String(s).replace(/[&<>"']/g,c=>({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[c])); }

document.getElementById("outBtn").addEventListener("click",zoomOut);
addEventListener("keydown",e=>{
  if(e.key==="Escape" && paneDrag){ e.preventDefault(); endDrag(false); return; }
  if(e.key==="Escape" && typeof MODE!=="undefined" && MODE!=="workspace"){
    if(!/TEXTAREA|INPUT/.test(document.activeElement.tagName) && !document.querySelector("dialog[open]")){ e.preventDefault(); setMode("workspace"); }
    return;
  }
  if(e.key==="Escape" && !/TEXTAREA|INPUT/.test(document.activeElement.tagName)) zoomOut();
});
// the observer also fires once on observe(); a size layout() already drew needs no second draw
function sizeChanged(){ resizing=true; clearTimeout(rt); rt=setTimeout(()=>{ rt=0; if(ws.clientWidth+"x"+ws.clientHeight!==drawn && !barOnly()){ if(dragBusy()) deferred=true; else layout(); } else resizing=false; layoutPulse(); },120); layoutPulse(); }
// a phone's address bar showing or hiding changes only the height, by under 100 px; a zoomed mockup keeps its frame then
function barOnly(){
  const m=/^(\d+)x(\d+)$/.exec(drawn);
  if(!m || !zoom.startsWith("p:mockup:") || +m[1]!==ws.clientWidth || Math.abs(+m[2]-ws.clientHeight)>=100) return false;
  drawn=ws.clientWidth+"x"+ws.clientHeight; return true;
}
new ResizeObserver(sizeChanged).observe(ws);
// the window's resize event runs before the scroll events the reflow causes; the observer runs after them
addEventListener("resize",sizeChanged);
// #s=<node>/<session> opens that pane; it waits for the node's ps before giving up. #p=<preview id> returns a torn-off preview.
function clearHash(){ history.replaceState(null,"",location.pathname+location.search); }
function openFromHash(){
  const p=/^#p=(.+)$/.exec(location.hash);
  if(p){ let id=""; try{ id=decodeURIComponent(p[1]); }catch(e){} clearHash(); if(PREVIEW_ID.test(id) && AWAY.delete("p:"+id)) layout(); return; }
  const m=/^#s=(.+)$/.exec(location.hash); if(!m) return;
  let id; try{ id=decodeURIComponent(m[1]); }catch(e){ clearHash(); return; }
  if(!id.includes("/")){ clearHash(); return; }
  hashWait=id;
  openPending();
}
let hashWait=null;
function openPending(){
  if(!hashWait || !(S[hashWait]||loaded[nodeOfId(hashWait)])) return;
  const id=hashWait; hashWait=null; openPane(id); clearHash();
  if(HOST3 && !SOLO && paneEl("p:"+id)) document.dispatchEvent(new CustomEvent("op-pane-opened",{detail:id}));
}
addEventListener("hashchange",openFromHash);
document.addEventListener("opmarkdown",()=>{ publish("markdown"); });
restoreUnsent();
layout();
connect();
openFromHash();
// The Mac host takes the window background and appearance from the page's look.
if(window.opHost && window.webkit && webkit.messageHandlers.opHost){
  const postTheme=()=>{
    const r=document.documentElement;
    let c=getComputedStyle(r).getPropertyValue("--bg").trim().toLowerCase();
    if(/^#[0-9a-f]{3}$/.test(c)) c="#"+c.slice(1).replace(/./g,"$&$&");
    if(/^#[0-9a-f]{6}$/.test(c)) webkit.messageHandlers.opHost.postMessage({type:"themeChanged",backdrop:c,dark:r.hasAttribute("data-dark")});
  };
  document.addEventListener("op-prefs",postTheme);
  matchMedia("(prefers-color-scheme: dark)").addEventListener("change",postTheme);
  postTheme();
}
