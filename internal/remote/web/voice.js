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
  return new Resampler(from, to).push(f32);
}

// Resampler brings a stream to another rate: pieces of any size go in, and the
// output is the same samples as for the whole stream at once. Output i averages
// the input from i * step to (i + 1) * step, a sample cut by an end counting for
// its part (whole samples only would shake the pitch at 44.1 kHz); it is made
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
        const a = i * this.step, b = (i + 1) * this.step;
        if (b > this.total) break;
        let sum = 0;
        for (let j = Math.floor(a); j < b; j++) sum += this.buf[j - this.base] * (Math.min(b, j + 1) - Math.max(a, j));
        x = sum / this.step;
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

// HUSH_MS without speech, once something was understood, sends the recording.
export const HUSH_MS = 4000;

// Hush says when a recording is over: words were understood, then neither the
// microphone's level nor new words showed speech for HUSH_MS. The level alone
// would take a slammed door for a message; the words alone come late on a busy
// machine, and would cut someone still talking. It counts in samples received,
// so a microphone that stalls ends nothing.
export class Hush {
  constructor(rate) {
    this.rate = rate;
    this.size = Math.round(rate / 20); // a level every 50 ms
    this.sum = 0;
    this.fill = 0;
    this.levels = []; // of the last 3 s: the quietest is the noise around
    this.at = 0; // samples heard
    this.last = 0; // where speech was last noticed
    this.text = '';
  }

  // words takes the text understood so far.
  words(text) {
    text = text.trim();
    if (!text || text === this.text) return;
    this.text = text;
    this.last = this.at;
  }

  // push takes a block from the microphone and says whether to send now.
  push(f32) {
    for (let i = 0; i < f32.length; i++) {
      this.sum += f32[i] * f32[i];
      this.at++;
      if (++this.fill < this.size) continue;
      const level = Math.sqrt(this.sum / this.size);
      this.sum = this.fill = 0;
      this.levels.push(level);
      if (this.levels.length > 60) this.levels.shift();
      // A voice stands well above a steady noise (an engine, a fan).
      if (level > Math.max(0.001, 3 * Math.min(...this.levels))) this.last = this.at;
    }
    return !!this.text && this.at - this.last >= this.rate * HUSH_MS / 1000;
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

// Upsampler brings a sentence that comes in pieces to the context's own rate,
// each piece going on from the last. Left to the browser, every piece is
// converted alone and the joins click, five times a second.
export class Upsampler {
  constructor(from, to) {
    this.from = from;
    this.to = to;
    this.made = 0; // samples given so far
    this.base = 0; // index in the sentence of buf[0]
    this.buf = new Float32Array(0); // the last sample received, still needed
  }

  // push returns what the samples f32 make possible.
  push(f32) {
    const buf = new Float32Array(this.buf.length + f32.length);
    buf.set(this.buf);
    buf.set(f32, this.buf.length);
    const { from, to, base } = this;
    const last = base + buf.length - 1; // needs a neighbour: not reached yet
    const n = Math.max(0, Math.ceil(last * to / from) - this.made);
    const out = new Float32Array(n);
    for (let i = 0; i < n; i++) {
      const num = (this.made + i) * from;
      const at = Math.floor(num / to), t = (num % to) / to;
      const a = buf[at - base];
      out[i] = a + (buf[at - base + 1] - a) * t;
    }
    this.made += n;
    const keep = Math.max(0, Math.min(buf.length - 1, Math.floor(this.made * from / to) - base));
    this.buf = buf.slice(keep);
    this.base += keep;
    return out;
  }
}

// LEAD is how long speech waits before it starts from silence, in seconds: the
// pieces do not come evenly (the voice service pauses about 0.3 s after its
// first ones, the network adds its own), and without it that is heard as a cut.
const LEAD = 0.4;

// Player plays the daemon's Audio messages back to back on the context's
// clock. Each sentence has its seq; stop drops everything received so far.
export class Player {
  constructor(ctx) {
    this.ctx = ctx;
    this.items = []; // { seq, buf, node, at } scheduled, in order
    this.up = null; // the Upsampler of the sentence coming
    this.at = 0; // when the last scheduled buffer ends
    this.dropTo = 0; // Audio with a seq up to this one is late: dropped
    this.lastSeq = 0;
    this.ended = new Set(); // sentences whose End came
    this.held = null; // messages kept while the microphone listens
    this.tap = null; // an AnalyserNode that hears what plays, for the spectrum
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
    this.up = null;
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
    const rate = this.ctx.sampleRate || m.rate;
    if (!this.up || this.up.seq !== m.seq || this.up.from !== m.rate) {
      this.up = new Upsampler(m.rate, rate);
      this.up.seq = m.seq;
    }
    const f = this.up.push(pcmToFloat(data));
    if (!f.length) return;
    const buf = this.ctx.createBuffer(1, f.length, rate);
    buf.copyToChannel(f, 0);
    this.schedule({ seq: m.seq, buf });
  }

  schedule(it) {
    const now = this.ctx.currentTime;
    // On a whole sample, or the joins are heard.
    const rate = this.ctx.sampleRate || 48000;
    const at = this.at > now ? this.at : Math.ceil((now + LEAD) * rate) / rate;
    const src = this.ctx.createBufferSource();
    src.buffer = it.buf;
    src.connect(this.ctx.destination);
    if (this.tap) src.connect(this.tap);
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
    this.tap = null; // an AnalyserNode that hears the microphone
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
    if (this.tap) this.input.connect(this.tap);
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
