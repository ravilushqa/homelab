// Microphone to 8 kHz PCM16 frames of 20 ms. The AudioContext runs at 8 kHz.
class Mic extends AudioWorkletProcessor {
  buf = new Int16Array(160); n = 0;
  process([input]) {
    for (const s of input[0] ?? []) {
      this.buf[this.n++] = Math.max(-1, Math.min(1, s)) * 32767;
      if (this.n === 160) { this.port.postMessage(this.buf.slice().buffer); this.n = 0; }
    }
    return true;
  }
}
registerProcessor("mic", Mic);
