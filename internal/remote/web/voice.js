// The car mode of the reading view: the microphone sent live as 24 kHz PCM,
// the agent's speech played as it comes, the screen kept on. The daemon
// does the listening and the speaking (internal/remote/voice*.go): the page
// only records and plays. The pure functions at the top are tested by
// tests.js; the classes need a browser.

import { fromB64u } from './wire.js';

// The rate the daemon wants the microphone at, and the longest recording.
export const RECORD_RATE = 24000;
export const RECORD_MAX_MS = 60000;
// The microphone goes to the daemon in pieces of LIVE_CHUNK samples (250 ms).
export const LIVE_CHUNK = 6000;
const RECORD_SAMPLES = RECORD_RATE * RECORD_MAX_MS / 1000;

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

// Resampler is downsample for a stream: pieces of any size go in, and the
// output is the same samples as downsample over the whole stream. Output i
// averages the input [floor(i * step), floor((i + 1) * step)); it is made
// once that window has arrived. Below the target rate (step < 1) it
// interpolates linearly instead.
export class Resampler {
  constructor(from, to) {
    this.step = from / to;
    this.buf = new Float32Array(0); // input not consumed yet
    this.base = 0; // absolute index of buf[0]
    this.total = 0; // input samples received so far
    this.made = 0; // outputs produced so far
  }

  push(f32) {
    const next = new Float32Array(this.buf.length + f32.length);
    next.set(this.buf);
    next.set(f32, this.buf.length);
    this.buf = next;
    this.total += f32.length;
    const out = [];
    for (;;) {
      const i = this.made;
      let x;
      if (this.step < 1) {
        // Fewer samples in than out (a 16 kHz Bluetooth microphone): a
        // window would often be empty, so interpolate between neighbours.
        const p = i * this.step, a = Math.floor(p);
        if (a + 1 >= this.total) break;
        const x0 = this.buf[a - this.base], x1 = this.buf[a + 1 - this.base];
        x = x0 + (x1 - x0) * (p - a);
      } else {
        const a = Math.floor(i * this.step), b = Math.floor((i + 1) * this.step);
        if (b > this.total) break;
        let sum = 0;
        for (let j = a; j < b; j++) sum += this.buf[j - this.base];
        x = sum / Math.max(1, b - a);
      }
      const v = Math.round(x * 32767);
      out.push(Math.max(-32767, Math.min(32767, v)));
      this.made++;
    }
    // The next window starts at floor(made * step): what came before is spent.
    const keep = Math.floor(this.made * this.step) - this.base;
    if (keep > 0) {
      this.buf = this.buf.slice(keep);
      this.base += keep;
    }
    return Int16Array.from(out);
  }
}

// LiveRecord sends the microphone (at rate) to the daemon as it is spoken:
// 16-bit little-endian pieces of LIVE_CHUNK samples at RECORD_RATE, numbered
// from 1. It sends at most RECORD_MAX_MS in all; the rest is dropped. end
// sends what is left, flagged last.
export class LiveRecord {
  constructor(rate, send) {
    this.resampler = new Resampler(rate, RECORD_RATE);
    this.send = send;
    this.chunk = new Int16Array(LIVE_CHUNK);
    this.fill = 0; // samples waiting in chunk
    this.taken = 0; // samples accepted so far, at most RECORD_SAMPLES
    this.seq = 0;
    this.done = false;
  }

  push(f32) {
    if (this.done || this.taken >= RECORD_SAMPLES) return;
    let out = this.resampler.push(f32);
    if (out.length > RECORD_SAMPLES - this.taken) out = out.subarray(0, RECORD_SAMPLES - this.taken);
    this.taken += out.length;
    for (let at = 0; at < out.length;) {
      const n = Math.min(LIVE_CHUNK - this.fill, out.length - at);
      this.chunk.set(out.subarray(at, at + n), this.fill);
      this.fill += n;
      at += n;
      if (this.fill === LIVE_CHUNK) this.flush(false);
    }
  }

  end() {
    if (this.done) return;
    this.done = true;
    this.flush(true);
  }

  flush(last) {
    const data = new Uint8Array(this.fill * 2);
    const v = new DataView(data.buffer);
    for (let i = 0; i < this.fill; i++) v.setInt16(i * 2, this.chunk[i], true);
    this.fill = 0;
    this.send({ seq: ++this.seq, data, last });
  }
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

// audioSession sets the page's audio session type where the browser has one
// (Safari, iOS 16.4 and later). Left at play-and-record once the microphone
// served, iOS plays everything as a phone call: voice processing, muffled
// sound, the call icon on the volume. Other browsers: nothing to do.
export function audioSession(type) {
  try { if (navigator.audioSession) navigator.audioSession.type = type; } catch { /* refused: keep the current one */ }
}

// Recorder captures the microphone as floats at the context's rate.
export class Recorder {
  constructor(ctx) {
    this.ctx = ctx;
    this.stream = null;
    this.node = null;
  }

  // start calls onSamples(block) with each block of floats the worklet sends.
  async start(onSamples) {
    if (!this.ctx.nmxWorklet) {
      this.ctx.nmxWorklet = this.ctx.audioWorklet.addModule('/voice-worklet.js');
    }
    await this.ctx.nmxWorklet;
    audioSession('play-and-record');
    this.stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true } });
    this.input = this.ctx.createMediaStreamSource(this.stream);
    this.node = new AudioWorkletNode(this.ctx, 'nmx-capture');
    this.node.port.onmessage = e => onSamples(e.data);
    this.input.connect(this.node);
    this.node.connect(this.ctx.destination); // silent: pulls the worklet
  }

  // stop ends the capture.
  stop() {
    if (this.node) { this.node.port.onmessage = null; this.node.disconnect(); }
    if (this.input) this.input.disconnect();
    if (this.stream) for (const t of this.stream.getTracks()) t.stop();
    this.node = this.input = this.stream = null;
    audioSession('playback'); // the replies sound as media again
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

// partialShown says whether the live transcription line is shown: only while
// the microphone listens or the recording is being sent.
export function partialShown({ recording, sending } = {}) {
  return !!(recording || sending);
}

// hasSound says whether a block from the microphone holds anything but
// silence: one sample at least that is not zero once made 16-bit. iOS takes
// a while to open the microphone and sends zeros meanwhile.
export function hasSound(f32) {
  for (let i = 0; i < f32.length; i++) if (Math.abs(f32[i]) * 32767 >= 0.5) return true;
  return false;
}

// carPhase is what the car mode shows on its microphone, most urgent first:
// waking (tapped, the microphone not sending sound yet), listening (sound
// comes: only then does it turn pink, so words said before are not lost),
// sending a recording (until the daemon says what it understood), or
// playing speech. The agent at work is not shown there: on the microphone
// it would look busy.
export function carPhase({ recording, hearing, sending, speaking } = {}) {
  if (recording) return hearing ? 'listening' : 'waking';
  if (sending) return 'sending';
  if (speaking) return 'speaking';
  return '';
}
