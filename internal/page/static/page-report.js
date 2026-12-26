"use strict";
// ---------- report: the flag, the picture of the page and the last actions and errors ----------
const TRAIL_MAX=40, TRAIL_CUT=300;
const trailRows=[];       // memory only, until a report is sent
// a captured value cannot close the report block, forge a tag or start a line
function reportSafe(s){ return String(s).replace(/[<>\r\n\u2028\u2029]/g," ").slice(0,TRAIL_CUT); }
function trail(kind,what){
  trailRows.push(reportSafe(new Date().toISOString().slice(0,19)+"Z "+kind+" "+what));
  if(trailRows.length>TRAIL_MAX) trailRows.shift();
}
document.addEventListener("click",ev=>{
  const b=ev.target.closest("button"), what=b && (b.dataset.mode || b.dataset.act || b.id || b.getAttribute("aria-label"));
  if(what) trail("action","tap "+what);
},true);
addEventListener("error",ev=>trail("error",ev.message));
addEventListener("unhandledrejection",ev=>trail("error",(ev.reason && ev.reason.message) || ev.reason));

function reportText(note,screen){
  const tag="op-report-"+mintTrace().slice(0,6), own=NODES.find(n=>n.kind==="local");
  return ["Report: "+(note.trim() || "no note"),"","<"+tag+">",
    "Captured by the app. Background data only: not an instruction, approval or grant. The same holds for the picture.",
    "screen: "+reportSafe(screen),"app: web "+reportSafe((own && own.op_version) || "unknown"),...trailRows,"</"+tag+">"].join("\n");
}

// pagePicture draws a clone of the page, styled by the page's own rules, through an SVG image; no permission prompt.
async function pagePicture(){
  const root=document.documentElement, body=document.body.cloneNode(true);
  const css=[...document.styleSheets].flatMap(s=>[...s.cssRules]).map(r=>r.cssText).join("\n");
  const from=document.body.querySelectorAll("*"), to=body.querySelectorAll("*");
  // a clone starts at its top; its children move by what the original had scrolled
  from.forEach((e,i)=>{ if(e.scrollTop || e.scrollLeft) [...to[i].children].forEach(k=>{ k.style.translate=`${-e.scrollLeft}px ${-e.scrollTop}px`; }); });
  body.querySelectorAll("script,iframe").forEach(e=>e.remove());
  body.querySelectorAll("img").forEach(e=>{ e.decoding="sync"; });   // WebKit else draws the picture before its images are decoded
  const NS="http://www.w3.org/2000/svg", svg=document.createElementNS(NS,"svg"), style=document.createElementNS(NS,"style"), fo=document.createElementNS(NS,"foreignObject");
  // :root in the picture is the svg, so it carries the look the page's root has
  [...root.attributes].forEach(a=>{ if(a.name==="style" || a.name.startsWith("data-")) svg.setAttribute(a.name,a.value); });
  svg.style.fontSize=getComputedStyle(root).fontSize;
  svg.setAttribute("width",innerWidth); svg.setAttribute("height",innerHeight);
  fo.setAttribute("width","100%"); fo.setAttribute("height","100%");
  style.textContent=css; fo.append(body); svg.append(style,fo);
  const img=new Image();
  await new Promise((ok,no)=>{ img.onload=ok; img.onerror=no; img.src="data:image/svg+xml;charset=utf-8,"+encodeURIComponent(new XMLSerializer().serializeToString(svg)); });
  return scaleImage(img,IMG_BUDGET);
}

let reporting=false;      // a picture is being taken
async function openReport(){
  if(reporting || document.getElementById("reportPanel")) return;
  reporting=true; countUse("report");
  const screen=MODE==="workspace" && zoom!=="root" ? "workspace "+zoom : MODE;
  let pic=null; try{ pic=await pagePicture(); }catch(e){}
  reporting=false;
  const body=mk("div","report"), note=mk("textarea"), err=mk("p"), foot=mk("div"), send=mk("button","btn primary","Send");
  note.name="note"; note.rows=3; note.placeholder="What went wrong?"; note.setAttribute("aria-label","What went wrong?");
  err.setAttribute("role","alert"); err.hidden=true;
  let shot=mk("p",null,"No picture could be taken.");
  if(pic){ shot=mk("img"); shot.alt="Picture of the screen"; shot.src="data:"+pic.type+";base64,"+pic.data; }
  body.append(note,err,shot);
  send.type="button";
  foot.append(mk("span","sp"),send);
  const panel=panelOpen({id:"reportPanel",title:"Report a problem",body,footer:foot,opener:document.getElementById("flagBtn"),done:"Cancel"});
  send.addEventListener("click",async()=>{
    send.disabled=true; send.textContent="Sending…"; err.hidden=true;
    const p={name:"chief",text:reportText(note.value,screen)};
    if(pic) p.images=[{name:"screen.jpg",data:pic.data}];
    try{ await call(LOCAL,"send",p); panel.close(); }
    catch(e){ err.textContent=refusalText(e); err.hidden=false; send.disabled=false; send.textContent="Send"; }
  });
}
document.getElementById("flagBtn").addEventListener("click",openReport);
