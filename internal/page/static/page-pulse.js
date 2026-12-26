"use strict";
// ---------- pulse: each topic of this node as a post card, + compose, and Activity across posts ----------
const PULSE_KEEP_MS = 7*86400000;   // a done post stays on Pulse this long after it closed
const PULSE_ACT_MAX = 200;
let pulseView = "feed";
let pulseOpen = "";                  // the lead-less post shown expanded
let pulseRoot = null;
const pulseForms = new Map();        // post id -> its reply form, kept so a redraw keeps the draft

const pulseAt = r => Date.parse(r.bumped_at || r.created_at) || 0;
// read marks live in this browser only, localStorage key op-page-pulse-read: {"<topic id>": "<bumped_at or created_at read>"}
const PULSE_READ_KEY = "op-page-pulse-read";
// archive marks live in this browser only, localStorage key op-page-pulse-archived: ["<topic id>", ...]
const PULSE_ARCHIVED_KEY = "op-page-pulse-archived";
const pulseArchivedIds = () => { const a=lsGet(PULSE_ARCHIVED_KEY,[]); return Array.isArray(a) ? a : []; };
const pulseArchived = id => pulseArchivedIds().includes(id);
function pulseArchive(id){ lsSet(PULSE_ARCHIVED_KEY,[...pulseArchivedIds().filter(x=>x!==id),id]); renderMode(); }
function pulseUnarchive(id){ lsSet(PULSE_ARCHIVED_KEY,pulseArchivedIds().filter(x=>x!==id)); renderMode(); }
let pulseReading = "", pulseReadRev = 0;  // the post opened from Pulse, marked read on return until a topic.ls begun after it lands
const pulseUnread = r => pulseAt(r) > (Date.parse((lsGet(PULSE_READ_KEY,{})||{})[r.id]) || 0);
function pulseMarkRead(id){
  const r=TOP.ls.find(x=>x.id===id); if(!r) return;
  const read=lsGet(PULSE_READ_KEY,{})||{};
  read[id]=r.bumped_at || r.created_at;
  lsSet(PULSE_READ_KEY,read);
}
function pulsePosts(){
  const cut=Date.now()-PULSE_KEEP_MS;
  return TOP.ls.filter(r=>r.status==="open" || (Date.parse(r.closed_at)||0)>=cut).sort((a,b)=>pulseAt(b)-pulseAt(a));
}
const pulsePostRow = r => ((TOP.logs[r.id]||{}).lines||[]).find(x=>x.kind==="message" && x.id==="post/"+r.id);
const pulsePostSender = r => { const l=pulsePostRow(r); return l && pulseSender(pulseSid(l.from||"")); };
function pulsePostText(r){
  const l=pulsePostRow(r);
  return l ? l.text : "";
}
// pulsePreview is the post's newest message row, a participant's with its label; a post with no rows reads the PM's last line
function pulsePreview(r){
  const rows=((TOP.logs[r.id]||{}).lines||[]).filter(l=>l.kind==="message"), l=rows[rows.length-1];
  if(!l){ const s=r.lead && S[leadSid(r)]; return (s && s.last_line) || pulsePostText(r); }
  const first=String(l.text||"").split("\n").map(x=>x.trim()).find(Boolean) || "";
  const from=pulseFrom(l);
  const lead=r.lead && (from===r.lead || from.endsWith("/"+r.lead));
  return from && !lead && l.id!=="post/"+r.id ? pulseLabel(from)+": "+first : first;
}
// the title of a new post: its first non-empty line, cut to 80 runes
function pulseTitle(text){
  const line=text.split("\n").map(l=>l.trim()).find(Boolean) || "";
  return [...line].slice(0,80).join("");
}

// pulseLead waits for TOP to name the post's lead, which the node records when the owner's send wakes it
function topDone(){ return new Promise(res=>{ const off=subscribe("topics",()=>{ off(); res(); }); TOP.refresh(); }); }
async function pulseLead(id){
  for(let i=0;i<3;i++){
    await topDone();
    const r=TOP.ls.find(x=>x.id===id);
    if(r && r.lead) return r.lead;
  }
  return "";
}

function pulseOpenPost(id){
  const r=TOP.ls.find(x=>x.id===id); if(!r) return;
  pulseMarkRead(id); pulseReading=id; pulseReadRev=0;
  if(r.lead){ openFromBoard(leadSid(r)); return; }
  pulseOpen=MODE==="pulse" && pulseView!=="activity" && pulseOpen===id ? "" : id;
  pulseView=pulseArchived(id) ? "archived" : "feed";
  if(MODE!=="pulse"){ setMode("pulse"); return; }
  renderMode();
}

// ---------- quote: a verbatim passage of one message row, sent with a new post ----------
let pulseQuoted = null;              // {post, n, text} shown above the new-post box
const pulseFlat = x => x.toLowerCase().replace(/[^\p{L}\p{N}]/gu,"");
function pulseCut(s){
  const enc=new TextEncoder();
  if(enc.encode(s).length<=4096) return s;
  let out="", n=0;
  for(const ch of s){ const b=enc.encode(ch).length; if(n+b>4096) break; out+=ch; n+=b; }
  return out;
}
// quoteOf is the verbatim part of rowText a selection stands for: the selection itself, or, when it crossed rendered
// Markdown, the whole paragraphs from the one holding its first line to the one holding its last.
function quoteOf(rowText, sel){
  const s=String(sel||"").trim();
  if(!s || !rowText) return "";
  if(rowText.includes(s)) return pulseCut(s);
  const paras=[], re=/[^\n]*\S[^\n]*(?:\n[^\n]*\S[^\n]*)*/g;
  for(let m; (m=re.exec(rowText));) paras.push({start:m.index,end:m.index+m[0].length,flat:pulseFlat(m[0])});
  const lines=s.split("\n"), first=pulseFlat(lines[0]), last=pulseFlat(lines[lines.length-1]);
  if(!first) return "";
  const i=paras.findIndex(p=>p.flat.includes(first)); if(i<0) return "";
  const j=paras.findIndex((p,k)=>k>=i && p.flat.includes(last)); if(j<0) return "";
  return pulseCut(rowText.slice(paras[i].start,paras[j].end));
}
// quoteFor walks the post's message rows newest first and quotes the first that holds the selection
function quoteFor(postID, sel){
  const rows=((TOP.logs[postID]||{}).lines||[]).filter(l=>l.kind==="message");
  for(let k=rows.length-1;k>=0;k--){
    const text=quoteOf(rows[k].text||"",sel);
    if(text) return {post:postID,n:rows[k].n,text};
  }
  return null;
}
// pulseQuotePost is the post a selection lies in: an expanded Pulse post, or one user or assistant entry of a lead's pane
function pulseQuotePost(node){
  const e=node && (node.nodeType===1 ? node : node.parentElement);
  if(!e) return "";
  const card=e.closest(".pcpost") && e.closest(".pulse-card[data-post]");
  if(card) return card.dataset.post;
  const msg=e.closest(".msg.op, .msg.agent"), pane=msg && msg.closest(".pane[data-id]");
  if(!pane || msg.classList.contains("streaming") || msg.classList.contains("submsg")) return "";
  const r=TOP.ls.find(x=>x.lead && leadSid(x)===pane.dataset.sid);
  return r ? r.id : "";
}
let pulsePop = null, pulsePopQuote = null;
function pulseSelChanged(){
  const sel=document.getSelection(), q=sel && sel.rangeCount && !sel.isCollapsed ? (()=>{
    const rg=sel.getRangeAt(0), post=pulseQuotePost(rg.commonAncestorContainer);
    return post ? quoteFor(post,sel.toString()) : null;
  })() : null;
  if(!q){ if(pulsePop) pulsePop.hidden=true; pulsePopQuote=null; return; }
  if(!pulsePop){
    pulsePop=el("button","btn pulsepop","Quote"); pulsePop.type="button"; pulsePop.dataset.act="pulse-quote";
    pulsePop.addEventListener("mousedown",ev=>ev.preventDefault());
    pulsePop.addEventListener("click",()=>{ const x=pulsePopQuote; pulsePop.hidden=true; if(x) pulseQuote(x); });
    document.body.appendChild(pulsePop);
  }
  const rect=sel.getRangeAt(0).getBoundingClientRect();
  pulsePop.style.top=Math.max(4,Math.min(rect.top-40,window.innerHeight-48))+"px";
  pulsePop.style.left=Math.max(4,Math.min(rect.left,window.innerWidth-90))+"px";
  pulsePopQuote=q; pulsePop.hidden=false;
}
document.addEventListener("selectionchange",pulseSelChanged);

// pulseQuote opens the new-post box on the Pulse feed with q as its quote; the typed draft stays
function pulseQuote(q){
  pulseQuoted=q; pulseView="feed";
  if(MODE!=="pulse") setMode("pulse"); else renderMode();
  const nf=pulseRoot.querySelector("form.pulsenew");
  nf.hidden=false; if(nf._names) nf._names();
  pulseQuotePreview(nf);
  nf.querySelector("textarea").focus();
}
function pulseQuotePreview(nf){
  const old=nf.querySelector(".pulsequote"); if(old) old.remove();
  if(!pulseQuoted) return;
  const pv=el("div","pulsequote"), x=el("button","iconbtn","✕");
  x.type="button"; x.dataset.act="pulse-unquote"; x.setAttribute("aria-label","Remove quote");
  x.addEventListener("click",()=>{ pulseQuoted=null; pulseQuotePreview(nf); });
  pv.append(el("div","pqhead",esc("Quoting "+(topicTitle(pulseQuoted.post)||pulseQuoted.post))),el("div","pqtext",esc(pulseQuoted.text)),x);
  nf.prepend(pv);
}

function pulseForm(label,place,go){
  const f=el("form","pulseform"), ta=el("textarea"), send=el("button","btn primary","Send"), alert=el("div","pulseerr");
  ta.name="pulse"; ta.rows=3; ta.placeholder=place; ta.setAttribute("aria-label",label);
  send.type="submit"; alert.setAttribute("role","alert");
  f.append(ta,send,alert);
  ta.addEventListener("keydown",ev=>{ if(ev.key==="Enter" && !ev.shiftKey && !ev.isComposing){ ev.preventDefault(); f.requestSubmit(); } });
  f.addEventListener("submit",async ev=>{
    ev.preventDefault();
    const text=ta.value.trim(); if(!text || send.disabled) return;
    send.disabled=ta.disabled=true; alert.textContent="";
    try{ await go(text); ta.value=""; ta.dispatchEvent(new Event("input")); }
    catch(err){ alert.textContent=[err.message,err.hint].filter(Boolean).join("\n"); }
    finally{ send.disabled=ta.disabled=false; }
  });
  return f;
}
// pulseAtProject gives the new-post box its @<project>: while the text is one @word it lists this node's projects that start
// with it (Tab or a tap fills one in), and a leading @<project> shows in the accent colour on a mirror behind the box.
// It answers the call that reads the project names again.
function pulseAtProject(f){
  const ta=f.querySelector("textarea"), hl=el("div","pulsehl"), list=el("div","slashhint pulseat"), wrap=el("div","pulsewrap");
  let names=[];
  hl.setAttribute("aria-hidden","true"); list.setAttribute("role","listbox"); list.setAttribute("aria-label","Projects"); list.hidden=true;
  ta.replaceWith(wrap); wrap.append(hl,ta); f.insertBefore(list,wrap);
  const paint=()=>{
    const m=/^@(\S+)/.exec(ta.value), head=m && names.includes(m[1]) ? m[0] : "";
    hl.replaceChildren(...(head ? [mk("span","pat",head)] : []), document.createTextNode(ta.value.slice(head.length)+"\n"));
    hl.scrollTop=ta.scrollTop;
    const w=/^@(\S*)$/.exec(ta.value), rows=w ? names.filter(n=>n.startsWith(w[1])) : [];
    list.replaceChildren(...rows.map(n=>{
      const b=mk("button","slashrow",n); b.type="button"; b.setAttribute("role","option"); b.dataset.project=n;
      b.addEventListener("mousedown",ev=>ev.preventDefault());
      b.addEventListener("click",()=>{ ta.value="@"+n+" "; ta.focus(); ta.setSelectionRange(ta.value.length,ta.value.length); paint(); });
      return b;
    }));
    list.hidden=!rows.length;
  };
  ta.addEventListener("input",paint);
  ta.addEventListener("scroll",()=>{ hl.scrollTop=ta.scrollTop; });
  ta.addEventListener("keydown",ev=>{
    const b=!list.hidden && list.querySelector("button");
    if(ev.key!=="Tab" || ev.shiftKey || ev.isComposing || !b) return;
    ev.preventDefault(); b.click();
  });
  return f._names=()=>call(LOCAL,"project.ls",{}).then(r=>{ names=(r.projects||[]).map(p=>p.name); paint(); },()=>paint());
}
function pulseReplyForm(id){
  let f=pulseForms.get(id);
  if(!f){
    f=pulseForm("Reply","Reply…",async text=>{
      await call(LOCAL,"send",{name:"chief",topic:id,text});
      pulseOpen=""; pulseForms.delete(id);
      const lead=await pulseLead(id);
      if(lead) openFromBoard(LOCAL+"/"+lead);
    });
    pulseForms.set(id,f);
  }
  return f;
}

// the clock (ageTick) keeps the inner span's age current; the <time> holds the exact moment
function pulseTime(cls,label,iso){
  const t=el("time",cls), ms=Date.parse(iso)||0, pre=label ? label+" " : "", a=el("span",null,esc(pre+ageCompact(ageSecs(ms,Date.now()))+" ago"));
  a.dataset.aat=String(ms); a.dataset.apre=pre;
  t.dateTime=iso; t.title=new Date(ms).toLocaleString(); t.appendChild(a);
  return t;
}
function pulseCard(r){
  const c=el("article","pulse-card"), b=el("button","pcmain"), head=el("div","pchead"), times=el("div","pctimes");
  c.dataset.post=r.id; c.dataset.status=r.status;
  if(pulseUnread(r)) c.dataset.unread="true";
  b.type="button";
  const s=r.lead && S[leadSid(r)];
  if(s) head.appendChild(el("span","light "+lightOf(eff(s))));
  head.appendChild(el("span","pctitle",esc(r.title||r.id)));
  if(r.status==="done") head.appendChild(el("span","pcdone","✓ Done"));
  times.appendChild(pulseTime("pccreated","Posted",r.created_at));
  if(r.bumped_at) times.appendChild(pulseTime("pcupdated","Updated",r.bumped_at));
  b.append(head,el("div","pcpreview",esc(pulsePreview(r))),times);
  b.addEventListener("click",()=>pulseOpenPost(r.id));
  c.appendChild(b);
  const ab=el("button","btn pcarch"), un=pulseView==="archived";
  ab.type="button"; ab.dataset.act=un ? "pulse-unarchive" : "pulse-archive"; ab.textContent=un ? "Unarchive" : "Archive";
  ab.addEventListener("click",()=>un ? pulseUnarchive(r.id) : pulseArchive(r.id));
  c.appendChild(ab);
  if(!r.lead && pulseOpen===r.id){
    const post=el("div","pcpost msg"), row=pulsePostRow(r);
    post.appendChild(OpMarkdown.render(pulsePostText(r)).root);
    linkRefs(post,topicTpl(r.id));
    c.appendChild(post);
    if(row){
      pulseAvatar(post,pulsePostSender(r));
      const qb=el("button","btn pcquote","Quote"); qb.type="button"; qb.dataset.act="pulse-quote-post";
      qb.addEventListener("click",()=>pulseQuote({post:r.id,n:row.n,text:quoteOf(row.text,row.text)}));
      c.appendChild(qb);
    }
    c.appendChild(pulseReplyForm(r.id));
  }
  return c;
}

function pulseAuthor(r,l){
  if(!l.from || l.from==="operator") return "you";
  if(r.lead && (l.from_session===r.lead || l.from.endsWith("/"+r.lead))) return "Chief";
  return l.from;
}
function pulseActivity(){
  const rows=[];
  pulsePosts().forEach(r=>((TOP.logs[r.id]||{}).lines||[]).forEach(l=>{ if(l.kind==="message") rows.push({r,l}); }));
  rows.sort((a,b)=>(Date.parse(b.l.time)||0)-(Date.parse(a.l.time)||0) || b.l.n-a.l.n);
  return rows.slice(0,PULSE_ACT_MAX);
}
function pulseActRow({r,l}){
  const b=el("button","pulse-act");
  b.type="button"; b.dataset.post=r.id; b.dataset.n=String(l.n);
  const first=String(l.text||"").split("\n").map(x=>x.trim()).find(Boolean) || "";
  b.append(
    pulseTime("patime","",l.time),
    el("span","pattitle",esc(r.title||r.id)),
    el("span","pawho",esc(pulseAuthor(r,l))),
    el("span","patext",esc(first)),
  );
  b.addEventListener("click",()=>pulseOpenPost(r.id));
  return b;
}

function buildPulse(){
  const root=el("div","pulse"), head=el("div","mghead"), sw=el("div","seg pvsw");
  sw.setAttribute("role","group"); sw.setAttribute("aria-label","Pulse view");
  [["feed","Posts","pulse-feed"],["activity","Activity","pulse-activity"],["archived","Archived","pulse-archived"]].forEach(([v,t,act])=>{
    const b=el("button","",esc(t)); b.type="button"; b.dataset.act=act; b.dataset.pview=v;
    b.addEventListener("click",()=>{ pulseView=v; renderMode(); });
    sw.appendChild(b);
  });
  const nb=el("button","tplus","+"); nb.type="button"; nb.dataset.act="pulse-new";
  nb.title="New post"; nb.setAttribute("aria-label","New post");
  // the post shows at once, in the pending-message style, while topic.new runs; a refusal brings the box back with the draft
  const pend=el("div","pulsepend");
  const nf=pulseForm("New post","What is on your mind?",async text=>{
    const args={title:pulseTitle(text),brief:text,lead:true};
    if(pulseQuoted) args.quote={post:pulseQuoted.post,n:pulseQuoted.n,text:pulseQuoted.text};
    const msg=el("div","msg op pending"), work=el("div","who");
    work.append(el("span","light busy")," Chief is working");
    msg.append(mk("div","ptext",text),work);
    nf.hidden=true; pend.replaceChildren(msg);
    let rec;
    try{ rec=await call(LOCAL,"topic.new",args); }
    catch(err){ nf.hidden=false; throw err; }
    finally{ pend.replaceChildren(); }
    pulseQuoted=null; pulseQuotePreview(nf);
    nf.hidden=true; topRefresh();
    if(rec.lead) openFromBoard(leadSid(rec));
  });
  nf.classList.add("pulsenew"); nf.hidden=true;
  const names=pulseAtProject(nf);
  nb.addEventListener("click",()=>{ nf.hidden=!nf.hidden; if(!nf.hidden){ names(); nf.querySelector("textarea").focus(); } });
  head.append(sw,nb);
  root.append(head,nf,pend,el("div","pulselist"),el("div","pulseacts"));
  return root;
}

function renderPulse(mv){
  if(!pulseRoot) pulseRoot=buildPulse();
  if(mv.firstElementChild!==pulseRoot || mv.childElementCount!==1) mv.replaceChildren(pulseRoot);
  TOP.tick();
  if(pulseReading){
    if(!pulseReadRev){ pulseReadRev=TOP.rev+(TOP.busy?2:1); TOP.refresh(); }
    pulseMarkRead(pulseReading);
    if(TOP.rev>=pulseReadRev) pulseReading="";
  }
  pulseRoot.querySelectorAll("[data-pview]").forEach(b=>b.setAttribute("aria-pressed",String(b.dataset.pview===pulseView)));
  const list=pulseRoot.querySelector(".pulselist"), acts=pulseRoot.querySelector(".pulseacts");
  list.hidden=pulseView==="activity"; acts.hidden=pulseView!=="activity";
  if(pulseView!=="activity"){
    const arch=pulseView==="archived", ids=pulseArchivedIds();
    const posts=pulsePosts().filter(r=>ids.includes(r.id)===arch), want=posts.map(r=>{
      const s=r.lead && S[leadSid(r)];
      const sig=JSON.stringify([r.title,r.status,r.lead,r.created_at,r.bumped_at,pulsePreview(r),s && eff(s),pulseOpen===r.id,pulseUnread(r),pulseView,!r.lead && pulseOpen===r.id && pulsePostSender(r),REFS.rev]);
      return {key:"p:"+r.id,sig,make:()=>pulseCard(r)};
    });
    if(!posts.length) want.push({key:"empty",sig:String(TOP.ready)+pulseView,make:()=>el("div","tempty",arch ? "No archived posts" : TOP.ready ? "No posts yet. Tap + to write one." : "Loading posts…")});
    syncKeyed(list,want);
  } else {
    const rows=pulseActivity(), want=rows.map(x=>({key:"a:"+x.r.id+"/"+x.l.n,sig:x.r.title||"",make:()=>pulseActRow(x)}));
    if(!rows.length) want.push({key:"empty",sig:"",make:()=>el("div","tempty","No activity yet")});
    syncKeyed(acts,want);
  }
}

subscribe("topics",()=>{ if(MODE==="pulse") renderMode(); });

// ---------- participants: the post's rows the PM never saw, drawn in its pane ----------
const partWork = new Map();          // "<pane id>:<row n>" -> {entries, err} of an expanded [...]; open while present
// pulseSid is the page id of a session a topic names "<node>/<name>": the page calls its own node local, and lists each peer by name
function pulseSid(q){
  const i=String(q).indexOf("/");
  return i<0 || NODES.some(x=>x.name===q.slice(0,i) && x.kind!=="local") ? q : LOCAL+q.slice(i);
}
// pulseFrom is the page id of a row's sending session, "" for the owner
const pulseFrom = l => l.from && l.from!=="operator" ? pulseSid(l.from_session||l.from) : "";
// pulseAgent is the agent of the session with a page id: its row's, or once the row is gone, the one a topic recorded
function pulseAgent(id){
  if(S[id]) return S[id].agent;
  const p=TOP.ls.flatMap(r=>r.participants||[]).find(p=>p.agent && pulseSid(p.session)===id);
  return p && p.agent;
}
function pulseLabel(id){
  return pulseAgent(pulseSid(id)) || String(id).slice(String(id).indexOf("/")+1);
}
// pulseIsTopic: s leads a topic, so its pane is a topic window
const pulseIsTopic = s => !!s.lead_of || TOP.ls.some(r=>r.lead && leadSid(r)===s.id);
const AVATAR_FILLS = ["#7A4FD6","#1A7A48","#B0305F","#8A5A2B","#0F6E78"];
// pulseSender is who the avatar of a row stands for; an external device names itself, so its name never reads as the owner or a session;
// a bare "op" or "terminal" is the node's own mark, while "<node>/op" is a session of that name
function pulseSender(id,role){
  const ext=role==="external", s=ext ? null : S[id], n=ext ? id : id.slice(id.indexOf("/")+1), gray="#636366";
  if(!ext){
    if(n==="operator" || (!id && !role)) return {name:"operator",label:"you",fill:gray};
    if(role==="monitor" || id==="op") return {name:"Notice",label:"Notice",fill:gray};
    if(role==="unverified" || id==="terminal") return {name:"Terminal",label:"Terminal",fill:gray};
    if(role==="chief" || (s && s.role==="chief") || pulseIsTopic(s||{id})) return {name:"Chief",label:"Chief",fill:"#0B62C4"};
  }
  const name=(!ext && pulseAgent(id)) || n;
  if(pulseInitial(name)==="?") return {name,label:"Unknown",fill:gray};
  const sum=Array.from(name.toLowerCase()).reduce((a,c)=>a+c.codePointAt(0),0);
  return {name,label:name,fill:AVATAR_FILLS[sum%AVATAR_FILLS.length]};
}
const pulseInitial = name => (/[\p{L}\p{N}]/u.exec(name.toUpperCase())||["?"])[0];
function pulseAvatar(d,sender){
  const a=mk("span","avatar",pulseInitial(sender.name));
  a.setAttribute("role","img"); a.setAttribute("aria-label",sender.label); a.title=sender.label;
  a.style.setProperty("--av",sender.fill);
  d.prepend(a);
  return d;
}
// pulseNamesPM: v is the PM s, as a row names it (bare in from_session, qualified elsewhere)
const pulseNamesPM = (s,v) => !!v && (v===s.name || v===s.id || v.endsWith("/"+s.name));
function pulseParts(s){
  const id=s.lead_of;
  return ((TOP.logs[id]||{}).lines||[]).filter(l=>l.kind==="message" && l.id!=="post/"+id &&
    !pulseNamesPM(s,l.from) && !pulseNamesPM(s,l.from_session) && !pulseNamesPM(s,l.to_session));
}
// pulseInterleave puts the participant rows among a lead pane's keyed entries by time; rows older than the first entry stay out
function pulseInterleave(s,t,items){
  const es=t.entries||[], first=es.length ? Date.parse(es[0].at)||0 : 0;
  const rows=pulseParts(s).filter(l=>(Date.parse(l.time)||0)>=first);
  if(!rows.length) return items;
  const at=new Map(es.map(m=>[m.n,Date.parse(m.at)||0])), out=[];
  let k=0;
  items.forEach(it=>{
    const ti=at.get(+String(it.key).split(":")[1]);
    while(ti && k<rows.length && (Date.parse(rows[k].time)||0)<ti) out.push(pulsePartItem(s,rows[k++]));
    out.push(it);
  });
  while(k<rows.length) out.push(pulsePartItem(s,rows[k++]));
  return out;
}
function pulsePartItem(s,l){
  const from=pulseFrom(l), sender=pulseSender(from);
  if(sender.name==="Chief") sender.label=pulseLabel(from);
  const sig=JSON.stringify([l.text,from && pulseLabel(from),l.to_session && pulseLabel(l.to_session),l.entries,sender,REFS.rev]);
  return {key:"part:"+l.n,sig,make:()=>pulseAvatar(pulsePartRow(s,l,from),sender)};
}
function pulsePartRow(s,l,from){
  const d=el("div","msg part"), who=el("div","who"), key=s.id+":"+l.n;
  d.dataset.row=String(l.n);
  if(from){
    const b=mk("button","partbadge",pulseLabel(from)); b.type="button";
    b.addEventListener("click",()=>openFromBoard(from));
    who.appendChild(b);
  } else who.appendChild(mk("span","partbadge you","you"));
  if(l.to_session && l.to_session!=="operator") who.appendChild(mk("span","partto","→ "+pulseLabel(l.to_session)));
  const full=l.text||"", cs=Array.from(full), text=el("div","parttext");
  d.append(who,text);
  if(cs.length>500){
    let open=false;
    const tg=mk("button","partmore"); tg.type="button"; tg.dataset.act="part-full";
    // a number the cut may have shortened is dropped, so it cannot link to another issue
    const draw=()=>{ text.replaceChildren(OpMarkdown.render(open ? full : cs.slice(0,500).join("").replace(/#\d+$/,"")+"…").root); linkRefs(text,topicTpl(s.lead_of)); tg.textContent=open ? "Show less" : "Show more"; };
    tg.addEventListener("click",()=>{ open=!open; draw(); });
    d.append(tg);
    draw();
  } else { text.appendChild(OpMarkdown.render(full).root); linkRefs(text,topicTpl(s.lead_of)); }
  if(l.entries && from){
    const more=mk("button","partmore","[...]"), work=el("div","partwork");
    more.type="button"; more.dataset.act="part-more";
    const draw=()=>{
      const w=partWork.get(key);
      work.hidden=!w; work.replaceChildren();
      if(!w) return;
      if(w.err) work.appendChild(mk("div","tool fail",w.err));
      const ws=S[from] || {id:from,name:from.slice(from.indexOf("/")+1),node:from.slice(0,from.indexOf("/"))};
      (w.entries||[]).forEach(m=>work.appendChild(entry(m,ws,true)));
    };
    more.addEventListener("click",async()=>{
      if(partWork.has(key)){ partWork.delete(key); draw(); return; }
      const {first,last}=l.entries, w={entries:[]};
      partWork.set(key,w);
      try{
        const r=await call(from.slice(0,from.indexOf("/")),"transcript",{name:from.slice(from.indexOf("/")+1),before:last+1,limit:Math.min(last-first+1,1000)});
        w.entries=(r && r.entries)||[];
      }catch(e){ w.err=refusalText(e); }
      if(partWork.get(key)===w) draw();
    });
    d.append(more,work);
    draw();
  }
  return d;
}
// pulseRoute is the worker a lead pane's text goes to: its first word is @<name or agent> of a participant other than the PM
function pulseRoute(s,text){
  const m=/^@(\S+)/.exec(text), r=m && TOP.ls.find(t=>t.id===s.lead_of);
  if(!r) return "";
  const x=m[1].toLowerCase();
  const p=(r.participants||[]).find(p=>!pulseNamesPM(s,p.session) &&
    (p.session.slice(p.session.indexOf("/")+1).toLowerCase()===x || ((S[pulseSid(p.session)]||{}).agent||"").toLowerCase()===x));
  return p ? pulseSid(p.session) : "";
}
// pulseSendWorker sends the owner's text to a worker of the post, resuming it once when it has ended
async function pulseSendWorker(s,worker,text){
  const node=worker.slice(0,worker.indexOf("/")), name=worker.slice(worker.indexOf("/")+1);
  try{
    try{ await call(node,"send",{name,text}); }
    catch(e){
      if(!e || e.code!=="session_exited") throw e;
      await call(node,"resume",{name});
      await call(node,"send",{name,text});
    }
    delete drafts[s.id]; draftSave(s.id,true); delete imgErr[s.id];
  }catch(e){
    drafts[s.id]=text; imgErr[s.id]=refusalText(e);
  }
  publish("ui:"+s.id); topRefresh();
}

// ---------- summary: a lead's thread opened from Pulse as one short line for each message between the lead and its workers ----------
// dismissed notes live in this browser only, localStorage key op-page-sum-dismissed: ["none", "off:<project>"]
const SUM_NOTE_KEY = "op-page-sum-dismissed";
const SUM_NOTES = {none:"Summaries are not set up on this node.", off:"Summaries are off for this project.", down:"The summarizer is not answering."};
const SUM = new Map();               // pane id -> {view: "" until an answer or a reply picks it, res, busy, redo}
// sumTopic is the topic of a pane that shows the bar: a lead's, opened from Pulse
const sumTopic = sid => returnMode==="pulse" && SUM.has(sid) ? TOP.ls.find(r=>r.lead && leadSid(r)===sid) : undefined;
const sumOK = st => !!st.res && st.res.state==="ok";
const sumMissing = st => sumOK(st) && st.res.lines.some(l=>!l.text);
const sumDismissed = () => { const a=lsGet(SUM_NOTE_KEY,[]); return Array.isArray(a) ? a : []; };
function sumOpen(sid){ SUM.set(sid,{view:"",res:null,busy:false,redo:false}); sumAsk(sid); publish("ui:"+sid); }
// each call makes at most one line, so it asks again while one is missing
async function sumAsk(sid){
  if(returnMode!=="pulse"){ SUM.delete(sid); publish("ui:"+sid); return; }
  const st=SUM.get(sid), rec=sumTopic(sid);
  if(!rec || st.busy) return;
  const p={id:rec.id}; if(st.redo) p.redo=true;
  let ok=false;
  st.busy=true; st.redo=false;
  try{
    st.res=await call(LOCAL,"topic.summary",p); ok=true;
    if(!st.view && sumOK(st)) st.view=st.res.lines.some(l=>l.from) ? "summary" : "thread";
  }catch(e){ if(!st.res) st.res={state:"",lines:[]}; }
  st.busy=false;
  publish("ui:"+sid);
  if(SUM.get(sid)===st && (st.redo || (ok && sumMissing(st)))) sumAsk(sid);
}
function sumSent(sid){ const st=SUM.get(sid); if(st){ st.view="thread"; publish("ui:"+sid); } }
function sumBar(sid){
  const bar=el("div","sumbar"), sw=el("div","seg");
  sw.setAttribute("role","group"); sw.setAttribute("aria-label","Topic view");
  [["summary","Summary"],["thread","Full thread"]].forEach(([v,t])=>{
    const b=mk("button","",t); b.type="button"; b.dataset.act="sum-view"; b.dataset.sview=v;
    b.addEventListener("click",()=>{ const st=SUM.get(sid); if(st){ st.view=v; publish("ui:"+sid); } });
    sw.appendChild(b);
  });
  const redo=mk("button","btn","Regenerate"), note=mk("span","sumnote"), dis=mk("button","btn","Dismiss");
  redo.type=dis.type="button"; redo.dataset.act="sum-redo"; dis.dataset.act="sum-dismiss"; note.setAttribute("role","status");
  redo.addEventListener("click",()=>{
    const st=SUM.get(sid); if(!st || !sumOK(st)) return;
    st.res={state:"ok",lines:st.res.lines.map(l=>l.from ? {...l,text:""} : l)};
    st.redo=true; sumAsk(sid); publish("ui:"+sid);
  });
  dis.addEventListener("click",()=>{ lsSet(SUM_NOTE_KEY,[...new Set([...sumDismissed(),bar.dataset.note])]); publish("ui:"+sid); });
  bar.append(sw,redo,note,dis);
  return bar;
}
// sumSync draws the bar and the summary of pane s, or takes them away; the log stays in the pane, hidden under the summary
function sumSync(P,s){
  const rec=sumTopic(s.id), was=P.c.dataset.sum==="1";
  let on=false;
  if(!rec){ if(P.sumbar){ P.sumbar.remove(); P.sumview.remove(); P.sumbar=P.sumview=null; } }
  else {
    const st=SUM.get(s.id);
    if(!P.sumbar){ P.sumbar=sumBar(s.id); P.sumview=el("div","sumview"); P.log.before(P.sumbar,P.sumview); }
    const state=st.res ? st.res.state : "", bar=P.sumbar, key=state==="off" ? "off:"+rec.project : state;
    on=st.view!=="thread" && (!st.res || (sumOK(st) && st.view==="summary"));
    bar.dataset.note=key;
    bar.hidden=state!=="down" && sumDismissed().includes(key);
    setText(bar.querySelector(".sumnote"),SUM_NOTES[state]||"");
    bar.querySelector('[data-act="sum-dismiss"]').hidden=state!=="none" && state!=="off";
    bar.querySelector('[data-act="sum-redo"]').disabled=!sumOK(st) || sumMissing(st) || st.redo;
    bar.querySelectorAll("[data-sview]").forEach(b=>{
      b.setAttribute("aria-pressed",String((b.dataset.sview==="summary")===on));
      b.disabled=b.dataset.sview==="summary" && !!st.res && !sumOK(st);
    });
    if(on) sumDraw(P.sumview,st,rec);
  }
  if(on!==was){
    if(on) P.c.dataset.sum="1"; else delete P.c.dataset.sum;
    if(on) P.sumview.scrollTop=P.sumview.scrollHeight;
    else { P.log.scrollTop=P.log.scrollHeight; pinned["p:"+s.id]=true; }
  }
}
function sumDraw(v,st,rec){
  const rows=(TOP.logs[rec.id]||{}).lines||[], pin=v.scrollHeight-v.scrollTop-v.clientHeight<=4;
  const working=Object.values(S).some(x=>(x.id===leadSid(rec) || x.topic===rec.id) && (x.state==="busy" || x.state==="starting"));
  const want=[{key:"label",sig:"",make:()=>mk("div","sumlabel","Summary")}];
  (st.res ? st.res.lines : []).filter(l=>l.text).forEach(l=>{
    const row=l.from ? rows.find(x=>x.n===l.n) : null, sender=l.from ? pulseSender(pulseFrom(row||l)) : null;
    want.push({key:"n:"+l.n,sig:JSON.stringify([l.text,sender,!!row]),make:()=>sumLine(l,row,sender)});
  });
  if(!st.res || sumMissing(st) || working) want.push({key:"busy",sig:"",make:()=>{ const b=mk("div","sumbusy","\u23F3"); b.setAttribute("role","img"); b.setAttribute("aria-label","In progress"); return b; }});
  syncKeyed(v,want);
  if(pin) v.scrollTop=v.scrollHeight;
}
function sumLine(l,row,sender){
  const d=el(sender ? "details" : "div","sumrow"), b=el(sender ? "summary" : "div",sender ? "sumline" : "sumline fixed");
  b.dataset.n=String(l.n);
  b.appendChild(mk("span","sumtext",l.text));
  d.appendChild(b);
  if(sender){ pulseAvatar(b,sender); d.appendChild(mk("div","sumfull",row ? row.text : "")); }
  return d;
}
["topics","ui:mode"].forEach(k=>subscribe(k,()=>SUM.forEach((st,sid)=>sumAsk(sid))));
