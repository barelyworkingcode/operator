"use strict";
// ---------- image-paste: paste, thumbnails, scaling ----------
// The node is the authority on type, size and shape. The page checks only what saves a round trip
// and scales so that a screenshot fits the frame.
const IMG_TYPES=new Set(["image/png","image/jpeg","image/gif","image/webp"]);
const IMG_ACCEPT="image/png,image/jpeg,image/gif,image/webp";
const IMG_MAX=4, IMG_BUDGET=680000, IMG_LONG_EDGE=1568, IMG_MIN=60000, IMG_SIDE=8000, IMG_PIXELS=25000000, IMG_FLOOR=400;
const IMG_TYPE_MSG="Only PNG, JPEG, GIF and WebP images can be sent.";
const IMG_MANY_MSG="At most 4 images in one message.";
const IMG_FULL_MSG="That image is still too large after scaling, or there is no room left in this message. Remove an image first.";
const IMG_FRAME_MARGIN=4096;         // JSON framing, the method and the trace
const IMG_FRAME_MAX=1048576-16384;   // the WebSocket frame cap less a margin
const IMG_OLD_MSG="The text was delivered, but the node ignored the images: it runs an older op.";
const imgs={};            // pane id -> [{key,name,state,type,data,bytes,note,file,gone}] in paste order, not yet sent
const imgErr={};          // pane id -> the last refusal of an image
const imgChain={};        // pane id -> promise: files are read and scaled one after another, in paste order
let imgKey=0;

function onPaste(s,ev){
  const cd=ev.clipboardData; if(!cd) return;
  if(Array.from(cd.types||[]).includes("text/plain")) return;
  let files=Array.from(cd.files||[]);
  if(!files.length) files=Array.from(cd.items||[]).filter(i=>i.kind==="file").map(i=>i.getAsFile()).filter(Boolean);
  if(!files.length) return;
  ev.preventDefault();
  addImages(s,files);
}
function addImages(s,files){
  delete imgErr[s.id];
  if(files.some(f=>!IMG_TYPES.has(f.type))){ imgErr[s.id]=IMG_TYPE_MSG; publish("ui:"+s.id); }
  files=files.filter(f=>IMG_TYPES.has(f.type));
  const list=imgs[s.id]||(imgs[s.id]=[]);
  if(files.length>IMG_MAX-list.length){ files=files.slice(0,IMG_MAX-list.length); imgErr[s.id]=IMG_MANY_MSG; publish("ui:"+s.id); }
  const items=files.map(f=>({key:++imgKey,name:f.name||"image",state:"loading",file:f}));
  list.push(...items);
  if(!list.length) delete imgs[s.id];
  paintImgs(s.id);
  imgChain[s.id]=(imgChain[s.id]||Promise.resolve()).then(async()=>{ for(const it of items) await prepareImage(s.id,it); });
}
async function prepareImage(sid,it){
  if(it.gone) return;
  try{
    const used=(imgs[sid]||[]).reduce((n,x)=>x!==it && x.state==="ready" ? n+x.bytes : n,0);
    const out=await fitImage(it.file,IMG_BUDGET-used);
    if(it.gone) return;
    if(!out){ dropImage(sid,it,IMG_FULL_MSG); return; }
    Object.assign(it,out,{state:"ready"}); delete it.file;
  }catch(e){ dropImage(sid,it,"That image could not be read."); return; }
  paintImgs(sid);
}
function dropImage(sid,it,why){
  it.gone=true; delete it.file;
  const list=(imgs[sid]||[]).filter(x=>x!==it);
  if(list.length) imgs[sid]=list; else delete imgs[sid];
  if(why){ imgErr[sid]=why; publish("ui:"+sid); }
  paintImgs(sid);
}
function dropSent(sid,sent){
  sent.forEach(x=>{ x.gone=true; });
  const rest=(imgs[sid]||[]).filter(x=>!sent.includes(x));
  if(rest.length) imgs[sid]=rest; else delete imgs[sid];
}
// fitImage answers {type,data,bytes[,note]} or null when the image cannot fit the room left.
// A file that fits goes unchanged; a file the page cannot decode also goes unchanged when it fits, and the node decides.
async function fitImage(file,left){
  let bmp=null;
  try{ bmp=await createImageBitmap(file); }catch(e){}
  try{
    const big=!!bmp && (Math.max(bmp.width,bmp.height)>IMG_SIDE || bmp.width*bmp.height>IMG_PIXELS);
    if(file.size<=left && !big) return {type:file.type,data:await b64Of(file),bytes:file.size};
    if(!bmp || left<IMG_MIN) return null;
    return await scaleImage(bmp,left);
  } finally { if(bmp && bmp.close) bmp.close(); }
}
// JPEG on white (a PNG's transparent pixels would turn black), quality 0.85, 0.7, 0.55, then the long edge less a quarter
async function scaleImage(bmp,left){
  const long=Math.max(bmp.width,bmp.height);
  for(let edge=Math.min(IMG_LONG_EDGE,long); edge===Math.min(IMG_LONG_EDGE,long) || edge>=IMG_FLOOR; edge=Math.floor(edge*0.75)){
    const k=edge/long, w=Math.max(1,Math.round(bmp.width*k)), h=Math.max(1,Math.round(bmp.height*k));
    const c=document.createElement("canvas"); c.width=w; c.height=h;
    const g=c.getContext("2d"); g.fillStyle="#fff"; g.fillRect(0,0,w,h); g.drawImage(bmp,0,0,w,h);
    for(const q of [0.85,0.7,0.55]){
      const blob=await new Promise(ok=>c.toBlob(ok,"image/jpeg",q));
      if(blob && blob.type==="image/jpeg" && blob.size<=left) return {type:"image/jpeg",data:await b64Of(blob),bytes:blob.size,note:`Scaled to ${w} x ${h} (JPEG) to fit.`};
    }
  }
  return null;
}
function b64Of(blob){
  return new Promise((ok,no)=>{
    const r=new FileReader();
    r.onload=()=>{ const u=String(r.result); ok(u.slice(u.indexOf(",")+1)); };
    r.onerror=()=>no(r.error);
    r.readAsDataURL(blob);
  });
}
// paintImgs redraws the thumbnails of one pane in place; a slow image finishing must not redraw the pane
function paintImgs(sid){
  ws.querySelectorAll("form.compose[data-sid]").forEach(f=>{ if(f.dataset.sid===sid) fillCompose(f,sid); });
}
// ---------- compose: the message box ----------
const PLUS_ICON='<svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M8 3v10M3 8h10"/></svg>';
const SEND_ICON='<svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M8 13V3M3.5 7.5 8 3l4.5 4.5"/></svg>';
// The box height is one pixel value for every session, in the browser's localStorage key op-page-box.
// No value means the default; a pane under 640px keeps sizing by its content and shows no handle.
const BOX_KEY="op-page-box", BOX_MIN=34, BOX_FRAC=0.6;
function boxStored(){ try{ const v=parseFloat(localStorage.getItem(BOX_KEY)); return v>0 ? v : 0; }catch(e){ return 0; } }
function boxStore(h){ try{ if(h) localStorage.setItem(BOX_KEY,String(Math.round(h))); else localStorage.removeItem(BOX_KEY); }catch(e){} }
function boxClamp(ta,h){
  const pn=ta.closest(".pane"), cap=pn ? Math.floor(pn.clientHeight*BOX_FRAC) : 0;
  return Math.max(BOX_MIN, cap ? Math.min(h,cap) : h);
}
function boxApply(ta,h){
  if(!h || isNarrow()){ ta.style.height=""; ta.style.maxHeight=""; return; }
  ta.style.height=boxClamp(ta,h)+"px"; ta.style.maxHeight="none";
}
function boxGrip(ta){
  const g=el("div","boxgrip"); g.title="Drag to resize the message box; double-click to reset"; g.setAttribute("aria-hidden","true");
  g.addEventListener("dblclick",()=>{ boxStore(0); ws.querySelectorAll("form.compose[data-sid] textarea").forEach(t=>boxApply(t,0)); });
  g.addEventListener("pointerdown",ev=>{
    if(ev.button || isNarrow()) return;
    ev.preventDefault();
    const y0=ev.clientY, h0=ta.getBoundingClientRect().height;
    g.setPointerCapture(ev.pointerId);
    gutterHeld=g;
    let done=false;
    const move=e=>{ const h=boxClamp(ta,h0+(y0-e.clientY)); boxStore(h); ws.querySelectorAll("form.compose[data-sid] textarea").forEach(t=>boxApply(t,h)); };
    const up=()=>{
      if(done) return;
      done=true;
      ["pointermove","pointerup","pointercancel","lostpointercapture"].forEach(n=>g.removeEventListener(n,n==="pointermove" ? move : up));
      if(gutterHeld===g) gutterHeld=null;
      flushDeferred();
    };
    g.addEventListener("pointermove",move); g.addEventListener("pointerup",up); g.addEventListener("pointercancel",up); g.addEventListener("lostpointercapture",up);
  });
  return g;
}
function fillCompose(f,sid){
  const list=imgs[sid]||[];
  f._tsig=list.map(i=>i.key+i.state).join();
  let th=f.querySelector(":scope > .thumbs");
  if(!list.length){ if(th) th.remove(); }
  else {
    if(!th){ th=el("div","thumbs"); f.prepend(th); }
    th.replaceChildren(...list.map(x=>thumbEl(x,sid)));
  }
  f.querySelector(":scope > .imgerr").textContent=imgErr[sid]||"";
  opVoice.mountMic(f.querySelector(":scope > .crow"),f.querySelector("textarea"));
  const sb=f.querySelector(":scope > .crow > button[type=submit]");
  const empty=!f.querySelector("textarea").value.trim() && !list.length;
  if(sb) sb.disabled = f.dataset.off==="1" || empty || list.some(x=>x.state==="loading");
}
// ---------- image-paste: thumbnails ----------
function thumbEl(it,sid){
  const d=el("div","thumb"); d.dataset.name=it.name; d.dataset.state=it.state;
  const im=document.createElement("img"); im.alt=it.name;
  if(it.state==="ready") im.src="data:"+it.type+";base64,"+it.data;
  const x=el("button","thumb-x","\u00d7"); x.type="button"; x.setAttribute("aria-label","Remove "+it.name);
  x.addEventListener("click",()=>{ delete imgErr[sid]; dropImage(sid,it); });
  d.append(im,x);
  if(it.note){ const n=el("span","thumb-note"); n.textContent=it.note; d.appendChild(n); }
  return d;
}

// ---------- images: images in the transcript ----------
// The node's `image` method answers one stored image at a time; the page keeps the last 32 answers.
const IMG_KEEP=32, IMG_PARALLEL=2;
const imgCache=new Map();   // "pane id/image id" -> {state:"ready",type,data} | {state:"error"}
const imgWant=new Set();    // keys queued or in flight
const imgQueue=[];
let imgActive=0;
function entryImages(list,s){
  const box=el("div","imgs");
  list.forEach(x=>{
    const id=x && typeof x.id==="string" && /^m-[0-9]{6}-[1-4]$/.test(x.id) ? x.id : "";
    const im=document.createElement("img"); im.className="entry-img";
    im.alt=x && typeof x.name==="string" ? x.name : "image";
    im.dataset.sid=s.id; im.dataset.id=id;
    box.appendChild(im);
    if(id && !imgCache.has(s.id+"/"+id)) wantImage(s,id);
    paintEntryImg(im);
  });
  return box;
}
function paintEntryImg(im){
  const rec=im.dataset.id ? imgCache.get(im.dataset.sid+"/"+im.dataset.id) : {state:"error"};
  const note=im.nextSibling && im.nextSibling.className==="entry-img-note" ? im.nextSibling : null;
  if(rec && rec.state==="ready"){
    im.dataset.state="ready"; im.src="data:"+rec.type+";base64,"+rec.data;
    if(note) note.remove();
  } else if(rec){
    im.dataset.state="error"; im.removeAttribute("src");
    if(!note){ const n=el("span","entry-img-note"); n.textContent="[image unavailable]"; im.after(n); }
  } else im.dataset.state="loading";
}
function wantImage(s,id){
  const key=s.id+"/"+id;
  if(imgWant.has(key)) return;
  imgWant.add(key); imgQueue.push({key,node:s.node,name:s.name,id}); pumpImages();
}
function pumpImages(){
  while(imgActive<IMG_PARALLEL && imgQueue.length){
    const q=imgQueue.shift(); imgActive++;
    call(q.node,"image",{name:q.name,id:q.id}).then(r=>{
      const ok=r && IMG_TYPES.has(r.type) && typeof r.data==="string" && r.data.length%4===0 && /^[A-Za-z0-9+/]+={0,2}$/.test(r.data);
      keepImage(q.key, ok ? {state:"ready",type:r.type,data:r.data} : {state:"error"});
    }).catch(e=>{
      if(!(e && e.code==="closed")) keepImage(q.key,{state:"error"});
    }).finally(()=>{ imgWant.delete(q.key); imgActive--; paintEntryImgs(q.key); pumpImages(); });
  }
}
function keepImage(key,rec){
  imgCache.delete(key); imgCache.set(key,rec);
  while(imgCache.size>IMG_KEEP) imgCache.delete(imgCache.keys().next().value);
}
function paintEntryImgs(key){
  document.querySelectorAll("img.entry-img").forEach(im=>{ if(im.dataset.sid+"/"+im.dataset.id===key) paintEntryImg(im); });
}

// ---------- assets: images and files a session names (the node's `asset` method) ----------
// An answer is JSON. An image shows only as an <img> with a data: URL of one of four exact types; every other file is a
// chip, and a download is a Blob typed application/octet-stream. Nothing from the node reaches markup: names and notes
// go in through textContent and setAttribute.
const AS_KEEP=16, AS_PARALLEL=2, AS_BAD_KEEP=256, AS_ID=/^a[0-9]+-[0-9]+$/, AS_B64=/^[A-Za-z0-9+/]+={0,2}$/;
const AS_STATES=new Set(["ok","missing","too_large","refused","forbidden"]);
const AS_IMG_EXT=/\.(png|jpe?g|gif|webp)$/i;
const assetOk=new Map();      // "pane id/asset id" -> record of an ok answer; the last AS_KEEP
const assetBad=new Map();     // the last answer that was not ok, shown until the next ask; never stops an ask
const assetWant=new Set();    // keys queued or in flight
const assetQueue=[];
const assetDl=new Set();      // keys with a download in flight
const assetCycle={};          // pane id -> counts each transcript load and ps event; a non-ok record is asked again once per count
const assetBlocked={};        // pane id -> true after a forbidden answer, until reload
let assetActive=0, assetZoom=null;
const assetObs=typeof IntersectionObserver==="function" ? new IntersectionObserver(entries=>{
  entries.forEach(e=>{
    assetObs.unobserve(e.target);
    if(e.isIntersecting && e.target.isConnected) assetSeen(e.target);
  });
},{rootMargin:"300px"}) : null;

function assetSize(n){ n=Number(n); if(!(n>=0)) return "?"; return n<1024 ? n+" B" : Math.round(n/1024)+" KB"; }
function assetRec(key){ return assetOk.get(key) || assetBad.get(key) || null; }
function assetNote(rec){
  switch(rec.state){
    case "missing": return "Missing: the file is gone.";
    case "too_large": return "Too large to open here ("+assetSize(rec.bytes)+"). The page opens files up to 700 KB.";
    case "refused": return "Not available: the node does not serve this file.";
    case "forbidden": return "No right to read this file.";
    case "error": return "Unavailable.";
  }
  return "";
}
function assetFileName(s,fallback){
  let n=String(s||"").replace(/[\u0000-\u001f\u007f-\u009f‪-‮⁦-⁩\\\/:*?"<>|]/g,"_").replace(/^[.\s]+/,"").replace(/[.\s]+$/,"");
  if(n.length>100) n=n.slice(0,100);
  return n || fallback || "asset";
}
// assetStore turns one node answer into a record; the page decides the state, never the node's text
function assetStore(key,cycle,r,wasDownload){
  let rec;
  if(!r || typeof r!=="object") rec={state:"error"};
  else {
    const state=AS_STATES.has(r.state) ? r.state : "error";
    rec={state,bytes:typeof r.bytes==="number"?r.bytes:0,type:typeof r.type==="string"?r.type.slice(0,100):"",
      file:typeof r.file==="string"?r.file:"",why:typeof r.why==="string"?r.why.slice(0,300):"",inline:false,data:""};
    if(state==="ok" && r.inline===true){
      if(IMG_TYPES.has(r.type) && typeof r.data==="string" && r.data.length%4===0 && AS_B64.test(r.data)){ rec.inline=true; rec.data=r.data; }
      else rec={state:"error"};
    }
  }
  rec.cycle=cycle;
  assetOk.delete(key); assetBad.delete(key);
  if(rec.state==="ok"){
    assetOk.set(key,rec);
    while(assetOk.size>AS_KEEP) assetOk.delete(assetOk.keys().next().value);
  } else {
    assetBad.set(key,rec);
    while(assetBad.size>AS_BAD_KEEP) assetBad.delete(assetBad.keys().next().value);
  }
  return rec;
}
function assetsBox(list,s){
  if(s.terminal || !Array.isArray(list) || !list.length) return null;
  const box=el("div","assets");
  list.forEach(x=>{
    const id=x && typeof x.id==="string" && AS_ID.test(x.id) ? x.id : "";
    const name=x && typeof x.name==="string" && x.name ? x.name.slice(0,100) : "asset";
    box.appendChild(buildAsset(s.id,id,name,true));
  });
  return box;
}
// buildAsset draws one asset from its record. observe is true for a node new to the page, false for a repaint in place.
function buildAsset(sid,id,name,observe){
  const s=S[sid];
  const rec=id ? assetRec(sid+"/"+id) : {state:"error",cycle:0};
  let node;
  if(rec && rec.state==="ok" && rec.inline) node=assetImg(rec);
  else if(rec && rec.state==="ok") node=assetChip(rec,"ok",sid+"/"+id);
  else if(rec) node=assetChip(rec,rec.state,sid+"/"+id);
  else if(AS_IMG_EXT.test(name)) node=assetImg(null);
  else node=assetChip(null,"idle",sid+"/"+id);
  if(!rec && (!s || isDown(s.node))) node=assetChip({state:"error"},"error",sid+"/"+id);
  node.dataset.sid=sid; node.dataset.id=id; node.dataset.name=name;
  if(node.tagName==="IMG") node.alt=name;
  else node.querySelector(".chip-name").textContent=name;
  const dl=node.querySelector(".chip-dl");
  if(dl) dl.setAttribute("aria-label","Download "+name);
  if(observe && id && assetObs && node.dataset.state!=="ready" && !(rec && rec.state==="ok")) assetObs.observe(node);
  else if(observe && id && !assetObs && !rec) assetSeen(node);
  return node;
}
function assetImg(rec){
  const im=document.createElement("img");
  im.className="asset-img"; im.tabIndex=0; im.setAttribute("role","button");
  if(rec){
    im.dataset.state="ready"; im.src="data:"+rec.type+";base64,"+rec.data;
    im.addEventListener("click",()=>openAssetZoom(im));
    im.addEventListener("keydown",e=>{ if(e.key==="Enter"||e.key===" "){ e.preventDefault(); openAssetZoom(im); } });
  } else im.dataset.state="idle";
  return im;
}
function assetChip(rec,state,key){
  if(!AS_STATES.has(state) && state!=="idle" && state!=="loading") state="error";
  const c=el("div","asset-chip"); c.dataset.state=state;
  const nm=document.createElement("span"); nm.className="chip-name"; c.appendChild(nm);
  const meta=document.createElement("span"); meta.className="chip-meta"; c.appendChild(meta);
  if(rec && rec.why) c.setAttribute("title",rec.why);
  if(state==="ok"){
    if(rec) meta.textContent=assetSize(rec.bytes)+" · "+(rec.type||"unknown");
    const b=document.createElement("button"); b.type="button"; b.className="chip-dl"; b.textContent="Download";
    b.disabled=assetDl.has(key);
    b.addEventListener("click",()=>downloadAsset(c));
    c.appendChild(b);
  } else if(rec){
    const n=document.createElement("span"); n.className="chip-note"; n.textContent=assetNote(rec); c.appendChild(n);
  }
  return c;
}
function assetRepaint(sid,id){
  document.querySelectorAll(".assets [data-sid]").forEach(n=>{
    if(n.dataset.sid!==sid || n.dataset.id!==id) return;
    const fresh=buildAsset(sid,id,n.dataset.name,false);
    const hadFocus=document.activeElement===n;
    n.replaceWith(fresh);
    if(hadFocus) fresh.focus();
  });
}
// assetSeen runs when an asset nears the screen: it asks unless it holds an ok answer or a non-ok one already asked this cycle
function assetSeen(n){
  const sid=n.dataset.sid, id=n.dataset.id, s=S[sid];
  if(!s || !id || s.terminal) return;
  const key=sid+"/"+id, rec=assetRec(key);
  if(rec && (rec.state==="ok" || rec.cycle>=(assetCycle[sid]||0))) return;
  if(assetWant.has(key)) return;
  if(isDown(s.node)){ assetStore(key,assetCycle[sid]||0,null); assetRepaint(sid,id); return; }
  if(assetBlocked[sid]){ assetStore(key,assetCycle[sid]||0,{state:"forbidden"}); assetRepaint(sid,id); return; }
  if(!rec) n.dataset.state="loading";
  assetWant.add(key); assetQueue.push({key,sid,id,node:s.node,name:s.name,cycle:assetCycle[sid]||0}); pumpAssets();
}
function pumpAssets(){
  while(assetActive<AS_PARALLEL && assetQueue.length){
    const q=assetQueue.shift(); assetActive++;
    call(q.node,"asset",{name:q.name,id:q.id}).then(r=>{
      assetStore(q.key,q.cycle,r);
    }).catch(e=>{
      if(e && e.code==="forbidden"){ assetBlocked[q.sid]=true; assetStore(q.key,q.cycle,{state:"forbidden"}); }
      else assetStore(q.key,q.cycle,null);
    }).finally(()=>{ assetWant.delete(q.key); assetActive--; assetRepaint(q.sid,q.id); pumpAssets(); });
  }
}
// assetAgain notes a transcript load or a ps event of one pane and offers every not-ok asset on screen to the observer again
function assetAgain(sid){
  assetCycle[sid]=(assetCycle[sid]||0)+1;
  if(!assetObs) return;
  document.querySelectorAll(".assets [data-sid]").forEach(n=>{
    if(n.dataset.sid!==sid || !n.isConnected) return;
    const rec=n.dataset.id ? assetRec(sid+"/"+n.dataset.id) : null;
    if(!rec || rec.state!=="ok") assetObs.observe(n);
  });
}
function downloadAsset(chip){
  const sid=chip.dataset.sid, id=chip.dataset.id, s=S[sid], key=sid+"/"+id;
  if(!s || !id || assetDl.has(key)) return;
  assetDl.add(key); assetRepaint(sid,id);
  call(s.node,"asset",{name:s.name,id,download:true}).then(r=>{
    if(!r || r.state!=="ok" || typeof r.data!=="string" || r.data.length%4!==0 || !AS_B64.test(r.data)) throw {code:"failed"};
    const bin=atob(r.data), bytes=new Uint8Array(bin.length);
    for(let i=0;i<bin.length;i++) bytes[i]=bin.charCodeAt(i);
    const blob=new Blob([bytes],{type:"application/octet-stream"});
    const url=URL.createObjectURL(blob);
    const a=document.createElement("a");
    a.href=url; a.download=assetFileName(r.file, assetFileName(chip.dataset.name,"asset"));
    a.rel="noopener"; a.style.display="none";
    document.body.appendChild(a); a.click(); a.remove();
    setTimeout(()=>URL.revokeObjectURL(url),0);
  }).catch(e=>{
    if(e && e.code==="forbidden"){ assetBlocked[sid]=true; assetStore(key,assetCycle[sid]||0,{state:"forbidden"}); }
  }).finally(()=>{ assetDl.delete(key); assetRepaint(sid,id); });
}
function openAssetZoom(th){
  if(th.dataset.state!=="ready") return;
  closeAssetZoom();
  const z=el("div","zoom"); z.setAttribute("role","dialog"); z.setAttribute("aria-modal","true"); z.setAttribute("aria-label",th.dataset.name||"image");
  const im=document.createElement("img"); im.className="zoom-img"; im.src=th.src; im.alt=th.alt;
  const x=document.createElement("button"); x.type="button"; x.className="zoom-x"; x.setAttribute("aria-label","Close"); x.textContent="×";
  x.addEventListener("click",closeAssetZoom);
  z.addEventListener("click",e=>{ if(e.target===z) closeAssetZoom(); });
  z.append(im,x);
  document.body.appendChild(z);
  assetZoom={z,sid:th.dataset.sid,id:th.dataset.id};
  x.focus();
}
function closeAssetZoom(){
  if(!assetZoom) return;
  const {z,sid,id}=assetZoom; assetZoom=null;
  z.remove();
  const back=Array.from(document.querySelectorAll("img.asset-img")).find(n=>n.dataset.sid===sid && n.dataset.id===id);
  if(back) back.focus();
}
// capture phase, so Esc closes the zoom before any pane handler sees it
addEventListener("keydown",e=>{
  if(!assetZoom) return;
  if(e.key==="Escape"){ e.preventDefault(); e.stopPropagation(); closeAssetZoom(); }
  else if(e.key==="Tab"){ e.preventDefault(); assetZoom.z.querySelector(".zoom-x").focus(); }
},true);

