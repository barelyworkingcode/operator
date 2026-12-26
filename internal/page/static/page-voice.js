"use strict";
// ---------- voice: mic, speaker, recorder, player ----------
// The page's node names a provider per interface in `services`; every job frame goes to that provider's node.
// Service output reaches the page only through a textarea's .value or an Audio object.
const opVoice=(()=>{
  const STT="stt/1", TTS="tts/1", RATE=16000;
  const INLINE_MAX=524288, PUT_MAX=393216, DEFAULT_REC_S=120, DEFAULT_TIMEOUT_S=300;
  const MIC_ICON='<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><rect x="9" y="3" width="6" height="11" rx="3"/><path d="M5 11a7 7 0 0 0 14 0M12 18v3"/></svg>';
  const SPK_ICON='<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 9v6h4l5 4V5L8 9z"/><path d="M16.5 8.5a5 5 0 0 1 0 7"/></svg>';
  let svc={};
  let asked=0, lastSig=null;
  const mics=[], speakers=[];
  let stopPlayer=null;

  // The iOS app's on-device dictation and speech: the page posts `voice` commands and the app answers with `op-host-stt` / `op-host-tts`.
  const hostVoice=()=>!!(window.opHost && window.opHost.voice===true && window.webkit && webkit.messageHandlers && webkit.messageHandlers.opHost);
  const hostPost=(command,text)=>webkit.messageHandlers.opHost.postMessage(text===undefined ? {type:"voice",command} : {type:"voice",command,text});
  let hostMic=null, hostSpk=null;
  const HOST_TTS_MAX=65536;

  const micOK=()=>!!(window.isSecureContext && navigator.mediaDevices && navigator.mediaDevices.getUserMedia);
  const errText=e=>(e && e.message) ? String(e.message) : "The service could not be reached.";
  const CANCELLED={cancelled:true};

  function b64enc(u8){
    let s="";
    for(let i=0;i<u8.length;i+=24576) s+=btoa(String.fromCharCode.apply(null,u8.subarray(i,i+24576)));
    return s;
  }
  function b64dec(s){
    const bin=atob(s||""), u=new Uint8Array(bin.length);
    for(let i=0;i<bin.length;i++) u[i]=bin.charCodeAt(i);
    return u;
  }
  function wav(chunks,total){
    const out=new Uint8Array(44+total*2), v=new DataView(out.buffer);
    const tag=(o,t)=>{ for(let i=0;i<4;i++) out[o+i]=t.charCodeAt(i); };
    tag(0,"RIFF"); v.setUint32(4,36+total*2,true); tag(8,"WAVE"); tag(12,"fmt ");
    v.setUint32(16,16,true); v.setUint16(20,1,true); v.setUint16(22,1,true);
    v.setUint32(24,RATE,true); v.setUint32(28,RATE*2,true); v.setUint16(32,2,true); v.setUint16(34,16,true);
    tag(36,"data"); v.setUint32(40,total*2,true);
    let o=44;
    chunks.forEach(c=>{ for(let i=0;i<c.length;i++,o+=2) v.setInt16(o,c[i],true); });
    return out;
  }

  // runJob submits bytes, follows the job to its end and returns {type, bytes}. ctl.cancel() ends it early.
  function newCtl(){
    const ctl={job:null,node:"",cancelled:false,cancel(){
      ctl.cancelled=true;
      if(ctl.job) call(ctl.node,"service.cancel",{job:ctl.job}).catch(()=>{});
    }};
    return ctl;
  }
  async function runJob(entry,iface,type,out,bytes,ctl){
    const node=entry.node; ctl.node=node;
    const limits=entry.limits||{};
    const deadline=Date.now()+((limits.timeout_s||DEFAULT_TIMEOUT_S)+30)*1000;
    const params={interface:iface,type,size:bytes.length};
    if(out) params.out=out;
    const inline=bytes.length<=INLINE_MAX;
    if(inline) params.data=b64enc(bytes);
    const sub=await call(node,"service.submit",params);
    ctl.job=sub.job;
    if(ctl.cancelled){ call(node,"service.cancel",{job:ctl.job}).catch(()=>{}); throw CANCELLED; }
    if(!inline){
      for(let off=0;off<bytes.length;off+=PUT_MAX){
        if(ctl.cancelled) throw CANCELLED;
        await call(node,"service.put",{job:ctl.job,offset:off,data:b64enc(bytes.subarray(off,off+PUT_MAX))});
      }
    }
    let after="", r;
    for(;;){
      if(ctl.cancelled) throw CANCELLED;
      if(Date.now()>deadline) throw {message:"The service took too long."};
      r=await call(node,"service.result",{job:ctl.job,wait_s:30,after,offset:0});
      if(ctl.cancelled) throw CANCELLED;
      if(r.state==="done"||r.state==="failed"||r.state==="expired") break;
      after=r.state;
    }
    if(r.state!=="done") throw {message:r.message||(r.state==="expired"?"The result expired.":"The service failed"+(r.reason?" ("+r.reason+")":"")+".")};
    const parts=[]; let got=0;
    for(;;){
      const d=b64dec(r.data); parts.push(d); got+=d.length;
      if(r.eof) break;
      if(!d.length) throw {message:"The result ended early."};
      if(ctl.cancelled) throw CANCELLED;
      if(Date.now()>deadline) throw {message:"The service took too long."};
      r=await call(node,"service.result",{job:ctl.job,wait_s:0,after:"",offset:got});
    }
    const all=new Uint8Array(got); let o=0;
    parts.forEach(p=>{ all.set(p,o); o+=p.length; });
    return {type:r.type||"",bytes:all};
  }

  function titleFor(entry,label){
    const note=entry.note?" "+entry.note:"";
    return entry.external ? label+": this audio or text leaves the tailnet."+note : (entry.note||label);
  }

  // ----- recorder -----
  async function startRecording(maxS,onFrames){
    const stream=await navigator.mediaDevices.getUserMedia({audio:true});
    let ctx;
    try{
      ctx=new (window.AudioContext||window.webkitAudioContext)();
      await ctx.audioWorklet.addModule("/static/recorder-worklet.js");
    }catch(e){ stream.getTracks().forEach(t=>t.stop()); if(ctx) ctx.close().catch(()=>{}); throw e; }
    let src, wn;
    try{
      src=ctx.createMediaStreamSource(stream);
      wn=new AudioWorkletNode(ctx,"op-recorder");
      src.connect(wn); wn.connect(ctx.destination);
    }catch(e){ stream.getTracks().forEach(t=>t.stop()); ctx.close().catch(()=>{}); throw e; }
    const step=ctx.sampleRate/RATE, chunks=[];
    let carry=new Float32Array(0), pos=0, total=0;
    wn.port.onmessage=ev=>{
      const x=ev.data, buf=new Float32Array(carry.length+x.length);
      buf.set(carry); buf.set(x,carry.length);
      const out=[];
      let i=pos;
      while(i+1<buf.length){
        const k=Math.floor(i), f=i-k, s=buf[k]*(1-f)+buf[k+1]*f;
        out.push(Math.max(-32768,Math.min(32767,Math.round(s*32767))));
        i+=step;
      }
      const k=Math.floor(i); carry=buf.slice(k); pos=i-k;
      if(out.length){ chunks.push(Int16Array.from(out)); total+=out.length; onFrames(total); }
    };
    let timer=null, stopped=false;
    const stop=()=>{
      if(stopped) return null;
      stopped=true; clearTimeout(timer);
      wn.port.onmessage=null;
      try{ src.disconnect(); wn.disconnect(); }catch(e){}
      stream.getTracks().forEach(t=>t.stop());
      ctx.close().catch(()=>{});
      return wav(chunks,total);
    };
    return {stop,setTimer(fn){ timer=setTimeout(fn,(maxS>0?maxS:DEFAULT_REC_S)*1000); }};
  }

  // ----- shared slot plumbing -----
  function prune(list){
    if(list.length<256) return;
    const now=Date.now();
    for(let i=list.length-1;i>=0;i--) if(!list[i].box.isConnected && now-list[i].t>5000) list.splice(i,1);
  }

  // ----- mic -----
  function micSync(s){
    const host=hostVoice(), entry=host ? {} : svc[STT];
    if(!entry || (!host && !micOK())){ if(s.btn){ if(s.rec) { try{ s.rec.stop(); }catch(e){} s.rec=null; } if(s.ctl) s.ctl.cancel(); s.btn.remove(); s.btn=null; } return; }
    if(!s.btn){
      const b=document.createElement("button");
      b.type="button"; b.className="btn imgbtn iconbtn micbtn"; b.dataset.state="idle"; b.setAttribute("aria-label","Dictate");
      b.innerHTML=MIC_ICON;
      b.addEventListener("click",()=>micTap(s));
      const send=s.box.querySelector("button[type=submit]");
      s.box.insertBefore(b,send);
      s.btn=b;
    }
    s.btn.classList.toggle("external",!!entry.external);
    s.btn.title=titleFor(entry,"Dictate");
  }
  function micError(s,msg){
    if(!s.err){
      s.err=document.createElement("div"); s.err.className="voiceerr"; s.err.setAttribute("role","alert");
      s.box.parentNode.insertBefore(s.err,s.box);
    }
    s.err.textContent=msg||"";
  }
  function micIdle(s){ if(s.btn){ s.btn.dataset.state="idle"; s.btn.removeAttribute("data-frames"); } s.ctl=null; s.rec=null; }
  function hostMicIdle(s){ if(hostMic===s) hostMic=null; if(s.btn) s.btn.dataset.state="idle"; }
  // The text this dictation wrote sits at [liveStart, liveStart+liveLen) of the box.
  function hostMicWrite(s,text){
    const ta=s.ta, v=ta.value, at=s.liveStart;
    const w=text && at>0 && !/\s/.test(v[at-1]) ? " "+text : text;
    ta.value=v.slice(0,at)+w+v.slice(at+s.liveLen);
    ta.setSelectionRange(at+w.length,at+w.length);
    s.liveLen=w.length; s.liveText=w;
    ta.dispatchEvent(new Event("input",{bubbles:true}));
  }
  function hostMicTap(s){
    const st=s.btn.dataset.state;
    if(st==="recording"){ hostPost("sttStop"); s.btn.dataset.state="working"; return; }
    if(st==="working"){
      hostPost("sttCancel");
      if(s.ta.value.slice(s.liveStart,s.liveStart+s.liveLen)===s.liveText) hostMicWrite(s,"");
      hostMicIdle(s);
      return;
    }
    micError(s,"");
    if(hostMic && hostMic!==s) hostMicIdle(hostMic);
    hostMic=s; s.liveStart=s.ta.selectionStart; s.liveLen=0; s.liveText="";
    hostPost("sttStart");
    micWatch();
    s.btn.dataset.state="recording";
  }
  document.addEventListener("op-host-stt",ev=>{
    const s=hostMic, d=ev.detail||{};
    if(!s||!s.btn) return;
    if(d.state==="error"){ micError(s,d.error); hostMicIdle(s); return; }
    if(d.state!=="recording" && d.state!=="done") return;
    if(s.ta.value.slice(s.liveStart,s.liveStart+s.liveLen)!==s.liveText){ hostPost("sttCancel"); hostMicIdle(s); return; }
    hostMicWrite(s,String(d.text||""));
    if(d.state==="done") hostMicIdle(s);
  });
  async function micTap(s){
    if(hostVoice()){ hostMicTap(s); return; }
    const b=s.btn, entry=svc[STT];
    if(!b||!entry) return;
    const st=b.dataset.state;
    if(st==="working"){ if(s.ctl) s.ctl.cancel(); micIdle(s); return; }
    if(st==="recording"){ micFinish(s,entry); return; }
    micError(s,"");
    b.dataset.state="recording"; b.dataset.frames="0";
    micWatch();
    const mine=s.run=(s.run||0)+1;
    try{
      const rec=await startRecording((entry.limits||{}).max_media_s,n=>{ if(s.btn) s.btn.dataset.frames=String(n); });
      if(s.run!==mine || !s.btn || s.btn.dataset.state!=="recording"){ rec.stop(); return; }
      s.rec=rec;
      rec.setTimer(()=>{ if(s.rec===rec) micFinish(s,svc[STT]||entry); });
    }catch(e){
      micIdle(s);
      micError(s,e && (e.name==="NotAllowedError"||e.name==="SecurityError") ? "Microphone permission was denied." : "The microphone could not start.");
    }
  }
  async function micFinish(s,entry){
    const rec=s.rec; if(!rec){ micIdle(s); return; }
    const data=rec.stop(); s.rec=null;
    if(!data || data.length<=44){ micIdle(s); micError(s,"Nothing was recorded."); return; }
    const ctl=s.ctl=newCtl();
    s.btn.dataset.state="working";
    try{
      const r=await runJob(entry,STT,"audio/wav","text/plain",data,ctl);
      if(ctl.cancelled) return;
      const text=new TextDecoder().decode(r.bytes).trim();
      const ta=s.ta;
      if(text){
        ta.value=!ta.value ? text : /\s$/.test(ta.value) ? ta.value+text : ta.value+" "+text;
        ta.dispatchEvent(new Event("input",{bubbles:true}));
      }
      micIdle(s);
    }catch(e){
      if(e===CANCELLED || ctl.cancelled) return;
      micIdle(s); micError(s,errText(e));
    }
  }
  // A pane redraw rebuilds the compose form while a recording or job runs, so the slot is kept by session id and
  // the new form adopts it: the live state follows the visible button and box.
  const micSlots=new Map();
  let watch=null;
  function micBusy(s){ return !!(s.rec||s.ctl||hostMic===s); }
  function micAbort(s){
    if(hostMic===s){ hostPost("sttCancel"); hostMic=null; }
    if(s.rec){ try{ s.rec.stop(); }catch(e){} s.rec=null; }
    if(s.ctl){ s.ctl.cancel(); s.ctl=null; }
    s.run=(s.run||0)+1;
  }
  function micWatch(){
    if(watch) return;
    watch=setInterval(()=>{
      let busy=false;
      micSlots.forEach((s,sid)=>{
        if(!micBusy(s)) return;
        if(!s.box.isConnected){ micAbort(s); micSlots.delete(sid); return; }
        busy=true;
      });
      if(!busy){ clearInterval(watch); watch=null; }
    },2000);
  }
  addEventListener("pagehide",()=>{ micSlots.forEach(micAbort); });
  function mountMic(box,ta){
    if(!box||!ta) return null;
    const sid=box.parentNode && box.parentNode.dataset ? box.parentNode.dataset.sid : "";
    let s=sid ? micSlots.get(sid) : null;
    if(s && s.box===box) return s.btn;
    if(s){
      if(s.btn) s.btn.remove();
      if(s.err) s.err.remove();
      const busy=s.btn && s.btn.dataset.state, frames=s.btn && s.btn.dataset.frames;
      s.box=box; s.ta=ta; s.btn=null; s.err=null;
      micSync(s);
      if(s.btn && busy && busy!=="idle"){ s.btn.dataset.state=busy; if(frames!==undefined) s.btn.dataset.frames=frames; }
    } else {
      s={box,ta,btn:null,err:null,ctl:null,rec:null,t:Date.now()};
      if(sid) micSlots.set(sid,s); else { prune(mics); mics.push(s); }
      micSync(s);
    }
    return s.btn;
  }

  // ----- speaker -----
  function spkSync(s){
    const host=hostVoice(), entry=host ? {} : svc[TTS], n=new TextEncoder().encode(s.text).length;
    const outType=entry && (entry.out||[]).find(t=>typeof t==="string" && t.startsWith("audio/"));
    const max=entry && (entry.limits||{}).max_input_bytes;
    const fits=host ? n<=HOST_TTS_MAX : entry && outType && n<=(max>0?max:INLINE_MAX);
    if(!fits){ if(s.btn){ if(s.stop) s.stop(); s.btn.remove(); s.btn=null; if(s.err) s.err.remove(); s.err=null; } return; }
    s.outType=outType;
    if(!s.btn){
      const b=document.createElement("button");
      b.type="button"; b.className="copybtn speakbtn"; b.dataset.state="idle"; b.setAttribute("aria-label","Read aloud");
      b.innerHTML=SPK_ICON;
      b.addEventListener("click",()=>spkTap(s));
      s.box.appendChild(b); s.btn=b;
    }
    s.btn.classList.toggle("external",!!entry.external);
    s.btn.title=titleFor(entry,"Read aloud");
  }
  function spkError(s,msg){
    if(s.err){ s.err.remove(); s.err=null; }
    if(!msg||!s.btn) return;
    s.err=document.createElement("span"); s.err.className="voicenote"; s.err.setAttribute("role","alert");
    s.err.textContent=msg;
    s.btn.after(s.err);
  }
  // Safari counts play() as user-initiated only inside the tap, and the job result arrives after it.
  // The tap starts a silent clip on the element; the result then swaps the source on the unlocked element.
  const SILENCE_B64="UklGRsQAAABXQVZFZm10IBAAAAABAAEAQB8AAIA+AAACABAAZGF0YaAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA";
  function unlockedAudio(){
    const bin=atob(SILENCE_B64), u8=new Uint8Array(bin.length);
    for(let i=0;i<bin.length;i++) u8[i]=bin.charCodeAt(i);
    const silence=URL.createObjectURL(new Blob([u8],{type:"audio/wav"}));
    const a=new Audio(silence);
    const p=a.play(); if(p && p.catch) p.catch(()=>{});
    return {a,silence};
  }
  function hostSpkIdle(s){ if(hostSpk===s) hostSpk=null; if(s.btn) s.btn.dataset.state="idle"; }
  function hostSpkTap(s){
    if(s.btn.dataset.state==="playing"){ hostPost("ttsStop"); hostSpkIdle(s); return; }
    spkError(s,"");
    if(hostSpk) hostSpkIdle(hostSpk);
    hostSpk=s; s.btn.dataset.state="playing";
    hostPost("ttsSpeak",s.text);
  }
  document.addEventListener("op-host-tts",ev=>{
    const s=hostSpk, d=ev.detail||{};
    if(!s) return;
    hostSpkIdle(s);
    if(d.state==="error") spkError(s,d.error);
  });
  async function spkTap(s){
    if(hostVoice()){ hostSpkTap(s); return; }
    const b=s.btn, entry=svc[TTS];
    if(!b||!entry) return;
    if(b.dataset.state!=="idle"){ if(s.stop) s.stop(); return; }
    if(stopPlayer) stopPlayer();
    spkError(s,"");
    const ctl=newCtl(); let url="";
    const un=unlockedAudio(); let audio=un.a;
    const stop=()=>{
      ctl.cancel();
      if(audio){ audio.pause(); audio.removeAttribute("src"); }
      if(url) URL.revokeObjectURL(url);
      URL.revokeObjectURL(un.silence);
      audio=null; url=""; s.stop=null; if(stopPlayer===stop) stopPlayer=null;
      if(s.btn) s.btn.dataset.state="idle";
    };
    s.stop=stop; stopPlayer=stop; b.dataset.state="working";
    try{
      const r=await runJob(entry,TTS,"text/plain",s.outType,new TextEncoder().encode(s.text),ctl);
      if(ctl.cancelled) return;
      url=URL.createObjectURL(new Blob([r.bytes],{type:s.outType}));
      audio.src=url; URL.revokeObjectURL(un.silence);
      audio.addEventListener("ended",()=>{ if(s.stop===stop) stop(); });
      audio.addEventListener("error",()=>{ if(s.stop===stop){ stop(); spkError(s,"The audio could not be played."); } });
      b.dataset.state="playing";
      await audio.play();
    }catch(e){
      if(e===CANCELLED || ctl.cancelled) return;
      if(s.stop===stop) stop();
      spkError(s,e && e.name==="NotAllowedError" ? "The browser blocked playback." : errText(e));
    }
  }
  function mountSpeaker(msgEl,text){
    if(!msgEl||typeof text!=="string"||!text) return null;
    const s={box:msgEl,text,btn:null,err:null,stop:null,t:Date.now()};
    prune(speakers); speakers.push(s);
    spkSync(s);
    return s.btn;
  }

  function setServices(list){
    svc={};
    (Array.isArray(list)?list:[]).forEach(e=>{ if(e && typeof e.interface==="string" && !svc[e.interface]) svc[e.interface]=e; });
    [mics,speakers].forEach(l=>{ for(let i=l.length-1;i>=0;i--) if(!l[i].box.isConnected && Date.now()-l[i].t>5000) l.splice(i,1); });
    mics.forEach(micSync); micSlots.forEach(micSync); speakers.forEach(spkSync);
  }
  // nodesChanged asks `services` when the online set or a node's roles differ from the last list seen.
  function nodesChanged(nodes){
    const sig=JSON.stringify((nodes||[]).filter(n=>n.online).map(n=>[n.name,n.roles||[]]).sort());
    if(sig===lastSig) return;
    lastSig=sig;
    const mine=++asked;
    call("","services",{}).then(r=>{ if(mine===asked) setServices((r&&r.services)||[]); })
      .catch(()=>{ if(mine===asked) lastSig=null; });
  }
  return {setServices,mountMic,mountSpeaker,nodesChanged};
})();
