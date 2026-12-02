"use strict";
// Mixes the microphone to mono and posts Float32 chunks of about 2048 frames to the page, which resamples.
class OpRecorder extends AudioWorkletProcessor {
  constructor(){ super(); this.buf=new Float32Array(2048); this.n=0; }
  process(inputs){
    const ch=inputs[0];
    if(!ch || !ch.length) return true;
    const len=ch[0].length;
    for(let i=0;i<len;i++){
      let v=0;
      for(let c=0;c<ch.length;c++) v+=ch[c][i];
      this.buf[this.n++]=v/ch.length;
      if(this.n===this.buf.length){ this.port.postMessage(this.buf); this.buf=new Float32Array(2048); this.n=0; }
    }
    return true;
  }
}
registerProcessor("op-recorder",OpRecorder);
