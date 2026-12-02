// ---------- slashhint: the command list above the message box ----------
// Typing / as the first character lists a Claude session's tool commands; the composer sends the line as typed.
// The table comes from the node's slash --list, once per session for the life of the page; a failed call shows no row.
const slashTable = {};   // session id -> the commands, or a promise of them
const SLASH_WORD = /^\/[a-z-]*$/;

function slashTableOf(s){
  if(!slashTable[s.id]){
    slashTable[s.id] = call(s.node,"slash",{name:s.name,list:true})
      .then(r=>{ slashTable[s.id]=r&&r.adapter==="claude-stream-json" ? (r.commands||[]).filter(c=>c.source!=="op") : []; return slashTable[s.id]; })
      .catch(()=>{ delete slashTable[s.id]; return null; });
  }
  return Promise.resolve(slashTable[s.id]);
}
function slashUsage(c){
  return c.args==="required" ? "/"+c.name+" <"+(c.arg||"arg")+">" : c.args==="optional" ? "/"+c.name+" ["+(c.arg||"arg")+"]" : "/"+c.name;
}
// Rows whose name starts with the typed word; op's rows first, then the tool's.
function slashMatches(list,text){
  if(!SLASH_WORD.test(text)) return [];
  const w=text.slice(1);
  const hit=c=>c.name.startsWith(w);
  return list.filter(c=>c.source==="op"&&hit(c)).concat(list.filter(c=>c.source!=="op"&&hit(c)));
}
function slashHintRow(c,s,fill){
  const op=c.source==="op", off=!op && s.state!=="idle";
  const b=el("button","slashrow"); b.type="button"; b.setAttribute("role","option");
  b.dataset.slash=c.name; b.dataset.source=op?"op":"tool";
  if(off) b.setAttribute("aria-disabled","true");
  const u=el("span","su"); u.textContent=slashUsage(c);
  const m=el("span","sm"); m.textContent=c.summary+(off?" (when idle)":"");
  const chip=el("span","chip"); chip.textContent=op?"op":(s.tool||"tool");
  b.append(u,m,chip);
  b.addEventListener("mousedown",ev=>ev.preventDefault());
  b.addEventListener("click",()=>{ if(!off) fill(c); });
  return b;
}
// slashHintMount wires the hint row to a message box; the form is built once, so it runs once.
function slashHintMount(comp,ta,sid){
  let seq=0;
  const fill=c=>{
    ta.value="/"+c.name+(c.args==="none"?"":" ");
    drafts[sid]=ta.value; fillCompose(comp,sid);
    ta.focus(); ta.setSelectionRange(ta.value.length,ta.value.length);
    update();
  };
  const drop=()=>{ const h=comp.querySelector("#slashhint"); if(h) h.remove(); };
  async function update(){
    const mine=++seq, text=ta.value;
    if(!SLASH_WORD.test(text)){ drop(); return; }
    const list=await slashTableOf(sessOf(sid));
    if(mine!==seq || !comp.isConnected) return;
    const rows=list?slashMatches(list,ta.value):[];
    if(!rows.length){ drop(); return; }
    let h=comp.querySelector("#slashhint");
    if(!h){ h=el("div","slashhint"); h.id="slashhint"; h.setAttribute("role","listbox"); h.setAttribute("aria-label","Commands"); comp.insertBefore(h,ta); }
    const s=sessOf(sid); h.replaceChildren(...rows.map(c=>slashHintRow(c,s,fill)));
  }
  comp._hint=update;
  ta.addEventListener("input",update);
  ta.addEventListener("keydown",ev=>{
    if(ev.key!=="Tab" || ev.shiftKey || ev.isComposing) return;
    const first=comp.querySelector('#slashhint button[data-slash]:not([aria-disabled])');
    if(!first) return;
    ev.preventDefault();
    first.click();
  });
  if(ta.value) update();
}
