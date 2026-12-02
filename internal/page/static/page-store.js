// ---------- store: topics a writer marks dirty, one flush per animation frame ----------
// A writer calls publish(...topics) at the write; a pane subscribes to the topics it reads. settled() is the test signal.
const subs = new Map();      // topic -> Set of fn(topic, opts)
const dirty = new Map();     // topic -> opts merged from each publish since the last flush
let flushRaf = 0, waiting = [];
function subscribe(topic, fn){
  if(!subs.has(topic)) subs.set(topic, new Set());
  subs.get(topic).add(fn);
  return ()=>{ const set=subs.get(topic); if(set){ set.delete(fn); if(!set.size) subs.delete(topic); } };
}
// publish(...topics) takes strings; a trailing object is options ({prepend}, {reset}) handed to the subscribers
function publish(...topics){
  const opts = topics.length && typeof topics[topics.length-1]==="object" ? topics.pop() : null;
  topics.forEach(t=>dirty.set(t, Object.assign(dirty.get(t)||{}, opts)));
  if(topics.length && !flushRaf) flushRaf=requestAnimationFrame(flushStore);
}
function flushStore(){
  flushRaf=0;
  const batch=dirty.size ? new Map(dirty) : null;
  dirty.clear();
  if(batch) batch.forEach((opts,topic)=>{
    const set=subs.get(topic); if(!set) return;
    [...set].forEach(fn=>{ try{ fn(topic,opts); }catch(e){ console.error("store subscriber for "+topic+" failed:",e); } });
  });
  // a subscriber may publish again; that schedules its own frame, and settled() waits for it
  if(!dirty.size && !flushRaf){ const w=waiting; waiting=[]; w.forEach(r=>r()); }
}
// settled resolves after a flush that leaves nothing dirty; with nothing pending it resolves at once
function settled(){
  if(!dirty.size && !flushRaf) return Promise.resolve();
  return new Promise(r=>waiting.push(r));
}
