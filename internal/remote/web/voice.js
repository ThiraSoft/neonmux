// The car mode of the reading view: the microphone recorded as 16 kHz WAV,
// the agent's speech played as it comes, the screen kept on. The daemon
// does the listening and the speaking (internal/remote/voice*.go): the page
// only records and plays. The pure functions at the top are tested by
// tests.js; the classes need a browser.

import { fromB64u } from './wire.js';

// The rate the daemon wants recordings at, and their longest length.
export const RECORD_RATE = 16000;
export const RECORD_MAX_MS = 60000;

// downsample averages f32 (at rate from) down to rate to, as 16-bit samples.
export function downsample(f32, from, to) {
  const step = from / to;
  const n = Math.floor(f32.length / step);
  const out = new Int16Array(n);
  for (let i = 0; i < n; i++) {
    const a = Math.floor(i * step), b = Math.min(f32.length, Math.floor((i + 1) * step));
    let sum = 0;
    for (let j = a; j < b; j++) sum += f32[j];
    const v = Math.round((sum / Math.max(1, b - a)) * 32767);
    out[i] = Math.max(-32767, Math.min(32767, v));
  }
  return out;
}

// wavFile wraps 16-bit mono samples in a WAV file.
export function wavFile(pcm, rate) {
  const out = new Uint8Array(44 + pcm.length * 2);
  const v = new DataView(out.buffer);
  const text = (o, s) => { for (let i = 0; i < s.length; i++) out[o + i] = s.charCodeAt(i); };
  text(0, 'RIFF');
  v.setUint32(4, 36 + pcm.length * 2, true);
  text(8, 'WAVE');
  text(12, 'fmt ');
  v.setUint32(16, 16, true);
  v.setUint16(20, 1, true); // PCM
  v.setUint16(22, 1, true); // mono
  v.setUint32(24, rate, true);
  v.setUint32(28, rate * 2, true);
  v.setUint16(32, 2, true);
  v.setUint16(34, 16, true);
  text(36, 'data');
  v.setUint32(40, pcm.length * 2, true);
  for (let i = 0; i < pcm.length; i++) v.setInt16(44 + i * 2, pcm[i], true);
  return out;
}

// recordChunks cuts a file in pieces of at most max bytes, one at least.
export function recordChunks(wav, max = 256 * 1024) {
  const out = [];
  for (let i = 0; i < wav.length; i += max) out.push(wav.subarray(i, i + max));
  return out.length ? out : [wav];
}

// pcmToFloat reads 16-bit little-endian samples as floats in [-1, 1).
export function pcmToFloat(bytes) {
  const n = bytes.length >> 1;
  const out = new Float32Array(n);
  const v = new DataView(bytes.buffer, bytes.byteOffset, n * 2);
  for (let i = 0; i < n; i++) out[i] = v.getInt16(i * 2, true) / 32768;
  return out;
}

// Player plays the daemon's Audio messages back to back on the context's
// clock. Each sentence has its seq; stop drops everything received so far.
export class Player {
  constructor(ctx) {
    this.ctx = ctx;
    this.items = []; // { seq, buf, node, at } scheduled, in order
    this.at = 0; // when the last scheduled buffer ends
    this.dropTo = 0; // Audio with a seq up to this one is late: dropped
    this.lastSeq = 0;
    this.ended = new Set(); // sentences whose End came
    this.held = null; // messages kept while the microphone listens
  }

  // speaking says whether something is playing or scheduled: by the clock,
  // since a source may never fire its ended event (iOS, after the
  // microphone took the audio session).
  get speaking() {
    const now = this.ctx.currentTime;
    this.items = this.items.filter(it => it.at + it.buf.duration > now);
    return this.items.length > 0;
  }

  // reset forgets the sentences numbered so far: each car mode (a new
  // follower in the daemon) numbers its own from 1.
  reset() {
    this.stop();
    this.dropTo = 0;
    this.lastSeq = 0;
    this.ended.clear();
  }

  push(m) {
    if (!m || typeof m.seq !== 'number' || m.seq <= this.dropTo) return;
    this.lastSeq = Math.max(this.lastSeq, m.seq);
    if (this.held) { this.held.push(m); return; }
    if (m.end) this.ended.add(m.seq);
    let data;
    try { data = fromB64u(m.data || ''); } catch { return; }
    if (data.length < 2 || !(m.rate > 0)) return;
    const f = pcmToFloat(data);
    const buf = this.ctx.createBuffer(1, f.length, m.rate);
    buf.copyToChannel(f, 0);
    this.schedule({ seq: m.seq, buf });
  }

  schedule(it) {
    const at = Math.max(this.ctx.currentTime + 0.03, this.at);
    const src = this.ctx.createBufferSource();
    src.buffer = it.buf;
    src.connect(this.ctx.destination);
    src.onended = () => { this.items = this.items.filter(x => x !== it); };
    src.start(at);
    it.node = src;
    it.at = at;
    this.at = at + it.buf.duration;
    this.items.push(it);
  }

  // stop silences everything and drops what was sent until now, and up to
  // seq when the daemon names the sentence it cancelled (a piece of it may
  // still be on the way).
  stop(seq = 0) {
    for (const it of this.items) { it.node.onended = null; try { it.node.stop(); } catch { /* not started */ } }
    this.items = [];
    this.at = 0;
    this.dropTo = Math.max(this.dropTo, this.lastSeq, seq);
    if (this.held) this.held = [];
  }

  // skip drops the sentence being heard and plays the next ones at once. It
  // says whether the daemon is still sending that sentence (it must skip it
  // too) or already moved on.
  skip() {
    if (!this.items.length) return false;
    const seq = this.items[0].seq;
    const rest = this.items.filter(it => it.seq !== seq);
    for (const it of this.items) { it.node.onended = null; try { it.node.stop(); } catch { /* not started */ } }
    this.items = [];
    this.at = 0;
    this.dropTo = Math.max(this.dropTo, seq);
    for (const it of rest) this.schedule({ seq: it.seq, buf: it.buf });
    return !this.ended.has(seq);
  }

  // hold keeps what comes while the microphone listens; release plays it.
  hold() { this.held = this.held || []; }
  release() {
    const list = this.held || [];
    this.held = null;
    for (const m of list) if (m.seq > this.dropTo) this.push(m);
  }
}

// Recorder captures the microphone as floats at the context's rate.
export class Recorder {
  constructor(ctx) {
    this.ctx = ctx;
    this.parts = [];
    this.stream = null;
    this.node = null;
  }

  async start() {
    if (!this.ctx.nmxWorklet) {
      this.ctx.nmxWorklet = this.ctx.audioWorklet.addModule('/voice-worklet.js');
    }
    await this.ctx.nmxWorklet;
    this.stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true } });
    this.parts = [];
    this.input = this.ctx.createMediaStreamSource(this.stream);
    this.node = new AudioWorkletNode(this.ctx, 'nmx-capture');
    this.node.port.onmessage = e => this.parts.push(e.data);
    this.input.connect(this.node);
    this.node.connect(this.ctx.destination); // silent: pulls the worklet
  }

  // stop ends the capture and returns the samples.
  stop() {
    if (this.node) { this.node.port.onmessage = null; this.node.disconnect(); }
    if (this.input) this.input.disconnect();
    if (this.stream) for (const t of this.stream.getTracks()) t.stop();
    this.node = this.input = this.stream = null;
    const n = this.parts.reduce((k, p) => k + p.length, 0);
    const out = new Float32Array(n);
    let o = 0;
    for (const p of this.parts) { out.set(p, o); o += p.length; }
    this.parts = [];
    return out;
  }
}

// Awake keeps the screen on while wanted, asking again when the page comes
// back to the front (the lock falls when it hides).
export class Awake {
  constructor() {
    this.want = false;
    this.lock = null;
    document.addEventListener('visibilitychange', () => {
      if (this.want && document.visibilityState === 'visible') this.on();
    });
  }

  async on() {
    this.want = true;
    if (!navigator.wakeLock || (this.lock && !this.lock.released)) return;
    try { this.lock = await navigator.wakeLock.request('screen'); } catch { /* refused: the screen may sleep */ }
  }

  off() {
    this.want = false;
    if (this.lock) this.lock.release().catch(() => {});
    this.lock = null;
  }
}

// recordWAV turns the microphone's samples (at rate) into the file sent.
// It holds at most RECORD_MAX_MS: the capture starts a little before the
// timer that ends it, and the daemon refuses a longer file.
export function recordWAV(samples, rate) {
  const pcm = downsample(samples, rate, RECORD_RATE);
  return wavFile(pcm.subarray(0, RECORD_RATE * RECORD_MAX_MS / 1000), RECORD_RATE);
}

// carPhase is what the car mode shows it is doing, most urgent first:
// listening to the microphone, sending a recording (until the daemon says
// what it understood), playing speech, or waiting while the agent works.
export function carPhase({ recording, sending, speaking, agent } = {}) {
  if (recording) return 'listening';
  if (sending) return 'sending';
  if (speaking) return 'speaking';
  if (agent === 'working') return 'thinking';
  return '';
}
