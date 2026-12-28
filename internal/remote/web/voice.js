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

// HUSH_MS of silence after the last word sends the recording.
export const HUSH_MS = 4000;

// hushed says whether a partial status ends the recording. Its silence is
// counted by the model in the sound it heard: noises do not shorten it, and a
// transcription that is late counts nothing until it catches up.
export function hushed(msg) {
  return typeof msg.text === 'string' && !!msg.text.trim() && msg.silence >= HUSH_MS;
}

// QUIET_MS without a voice ends the recording on the phone itself. Longer
// than HUSH_MS: the daemon, which knows words from noise, goes first; this is
// for when it cannot be heard.
export const QUIET_MS = 5000;

const QUIET_FRAME_MS = 50;
const QUIET_FLOOR = 100;       // frames the background noise is taken from (5 s)
const QUIET_RATIO = 2.5;       // a voice is this much louder than the noise
const QUIET_LEVEL = 0.004;     // and at least this loud
const QUIET_SKIP = 8;          // frames ignored first: the sound of the opening
const QUIET_VOICE = 3;         // frames in a row that make a voice, not a click

// Quiet follows the level of the microphone (at rate) and says when a voice
// was heard, then nothing for QUIET_MS. Loud, uneven noise can keep it from
// ever saying so.
export class Quiet {
  constructor(rate) {
    this.size = Math.round(rate * QUIET_FRAME_MS / 1000);
    this.sum = 0;
    this.n = 0;
    this.frames = 0;
    this.levels = [];  // of the last QUIET_FLOOR frames
    this.run = 0;      // loud frames in a row
    this.voice = -1;   // the last frame with a voice
  }

  // push takes a block of samples; true: the recording is over.
  push(f32) {
    for (let i = 0; i < f32.length; i++) {
      this.sum += f32[i] * f32[i];
      if (++this.n === this.size) this.frame(Math.sqrt(this.sum / this.n));
    }
    return this.voice >= 0 && (this.frames - this.voice) * QUIET_FRAME_MS >= QUIET_MS;
  }

  frame(level) {
    this.sum = this.n = 0;
    if (++this.frames <= QUIET_SKIP) return;
    this.levels.push(level);
    if (this.levels.length > QUIET_FLOOR) this.levels.shift();
    const loud = level > QUIET_LEVEL && level > QUIET_RATIO * Math.min(...this.levels);
    this.run = loud ? this.run + 1 : 0;
    if (this.run >= QUIET_VOICE) this.voice = this.frames;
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

// CHIMES are the notes (Hz) that tell the state of the microphone without the
// screen: it hears you, it closed and the message goes, nothing was sent; and
// without network, it closed and the message is kept, the kept message went.
export const CHIMES = {
  open: [660, 990], close: [990, 660], failed: [220, 220],
  kept: [990, 660, 440], sent: [660, 880, 1320],
};

// A note swells and fades along half a cosine: a straight or short ramp
// clicks. The next one starts while it fades.
const NOTE = 0.15, SWELL = 0.03, FADE = 0.07;
const curve = (from, to) => Float32Array.from({ length: 64 }, (_, i) => from + (to - from) * (1 - Math.cos(Math.PI * i / 63)) / 2);

// chime plays one of them on ctx, wait seconds from now (none at all, and a
// note would start in its middle). It returns when it is over, in ms.
export function chime(ctx, name, wait = 0.04) {
  if (!ctx || ctx.state !== 'running') return 0;
  let at = ctx.currentTime + wait;
  const notes = CHIMES[name];
  notes.forEach((f, i) => {
    const osc = ctx.createOscillator(), gain = ctx.createGain();
    osc.frequency.value = f;
    gain.gain.value = 0;
    gain.gain.setValueCurveAtTime(curve(0, 0.22), at, SWELL);
    gain.gain.setValueCurveAtTime(curve(0.22, 0), at + NOTE - FADE, FADE);
    osc.connect(gain);
    gain.connect(ctx.destination);
    osc.start(at);
    osc.stop(at + NOTE + 0.02);
    // The same note twice stays two notes.
    at += notes[i + 1] === f ? NOTE : NOTE - FADE / 2;
  });
  return Math.ceil((at + FADE / 2 - ctx.currentTime) * 1000);
}

// KEEP_MS is how long a message waits for the network: older, it would reach
// an agent that moved on. Shorter than typedKeep in voice.go.
export const KEEP_MS = 10 * 60000;

// Outbox holds the messages said until the daemon has typed them, in order.
// An item is { ref, machine, pane, pieces, at } with, as it goes: sent (the
// number of the recording on the connection of now, 0 when it waits), text
// (what the daemon understood), typing (that text is on its way), begun (the
// daemon had some of it: it may know the rest) and cut (it lost a connection
// on its way).
export class Outbox {
  constructor() { this.items = []; }

  add(it) { this.items.push(it); }
  has(it) { return this.items.includes(it); }
  remove(it) { this.items = this.items.filter(x => x !== it); }
  clear() { this.items = []; }

  // cut: the connection is gone, with the answers it owed.
  cut() {
    for (const it of this.items) if (it.sent || it.typing) { it.sent = 0; it.typing = false; it.cut = true; }
  }

  // busy says whether the daemon owes the text of a recording.
  busy() { return this.items.some(it => it.sent && !it.text); }

  // expire drops the messages too old to be sent, and counts them.
  expire(now) {
    const n = this.items.length;
    this.items = this.items.filter(it => it.sent || it.typing || now - it.at < KEEP_MS);
    return n - this.items.length;
  }

  // next is the message to send now to pane, null if there is none or one is
  // on its way: they arrive in the order they were said.
  next(machine, pane) {
    const it = this.items.find(x => x.machine === machine && x.pane === pane);
    if (!it) return null;
    return (it.text ? it.typing : it.sent) ? null : it;
  }

  // answered is the item recording id is about. A daemon that does not name
  // it means the first one on its way.
  answered(id) {
    return this.items.find(it => it.sent && !it.text && (!id || it.sent === id)) || null;
  }

  byRef(ref) { return this.items.find(it => it.ref === ref) || null; }
}

// silentWav is one second of silence, as a WAV file.
export function silentWav() {
  const rate = 8000, bytes = new Uint8Array(44 + rate * 2), v = new DataView(bytes.buffer);
  const str = (at, s) => { for (let i = 0; i < s.length; i++) bytes[at + i] = s.charCodeAt(i); };
  str(0, 'RIFF');
  v.setUint32(4, bytes.length - 8, true);
  str(8, 'WAVEfmt ');
  v.setUint32(16, 16, true); // size of this block
  v.setUint16(20, 1, true); // PCM
  v.setUint16(22, 1, true); // mono
  v.setUint32(24, rate, true);
  v.setUint32(28, rate * 2, true);
  v.setUint16(32, 2, true);
  v.setUint16(34, 16, true);
  str(36, 'data');
  v.setUint32(40, rate * 2, true);
  return bytes;
}

// PRESS_GAP_MS: a headset may send play and pause for a single press.
const PRESS_GAP_MS = 400;
const PRESS_ACTIONS = ['play', 'pause', 'togglemicrophone'];

// HeadsetButton calls onPress for each press on the play/pause button of a
// headset or a car kit. The system gives that button to the page that plays
// media, and Web Audio alone does not count: a silent element loops while on.
export class HeadsetButton {
  constructor(onPress) {
    this.onPress = onPress;
    this.session = navigator.mediaSession || null;
    this.loop = null;
    this.active = false;
    this.last = -Infinity;
  }

  on() {
    if (!this.session) return;
    this.active = true;
    if (!this.loop) {
      this.loop = new Audio(URL.createObjectURL(new Blob([silentWav()], { type: 'audio/wav' })));
      this.loop.loop = true;
    }
    if (window.MediaMetadata) this.session.metadata = new MediaMetadata({ title: 'neonmux' });
    this.handlers(() => this.press());
    this.keep();
  }

  off() {
    if (!this.active) return;
    this.active = false;
    this.handlers(null);
    this.loop.pause();
    this.session.metadata = null;
    this.session.playbackState = 'none';
  }

  handlers(fn) {
    for (const a of PRESS_ACTIONS) {
      try { this.session.setActionHandler(a, fn); } catch { /* unknown to this browser */ }
    }
  }

  // keep starts the loop again if the system paused it (the microphone took
  // the sound, another app did). Refused outside a tap: the next one does it.
  keep() {
    if (!this.active || document.hidden) return;
    if (this.loop.paused) this.loop.play().catch(() => {});
    this.session.playbackState = 'playing';
  }

  // pause gives the button back while the app is not on screen.
  pause() {
    if (!this.active) return;
    this.loop.pause();
    this.session.playbackState = 'paused';
  }

  press() {
    const now = performance.now();
    if (now - this.last >= PRESS_GAP_MS) {
      this.last = now;
      this.onPress();
    }
    this.keep();
  }
}

// Recorder captures the microphone as floats at the context's rate.
export class Recorder {
  constructor(ctx) {
    this.ctx = ctx;
    this.stream = null;
    this.node = null;
    this.tap = null; // an AnalyserNode that hears the microphone
    this.closing = null; // the microphone stop() has yet to close
  }

  // start calls onSamples(block) with each block of floats the worklet sends.
  async start(onSamples) {
    if (!this.ctx.nmxWorklet) {
      this.ctx.nmxWorklet = this.ctx.audioWorklet.addModule('/voice-worklet.js');
    }
    await this.ctx.nmxWorklet;
    this.close(false);
    audioSession('play-and-record');
    this.stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true } });
    this.input = this.ctx.createMediaStreamSource(this.stream);
    this.node = new AudioWorkletNode(this.ctx, 'nmx-capture');
    this.node.port.onmessage = e => onSamples(e.data);
    this.input.connect(this.node);
    if (this.tap) this.input.connect(this.tap);
    this.node.connect(this.ctx.destination); // silent: pulls the worklet
  }

  // stop ends the capture. The microphone itself closes after ms, for a
  // chime to end first: iOS changes its audio mode then, and cuts or clicks
  // what plays. then is called once it is closed.
  stop(after = 0, then = null) {
    if (this.node) { this.node.port.onmessage = null; this.node.disconnect(); }
    if (this.input) this.input.disconnect();
    const stream = this.stream;
    this.node = this.input = this.stream = null;
    this.close(false);
    this.closing = { stream, then, timer: after ? setTimeout(() => this.close(), after) : 0 };
    if (!after) this.close();
  }

  // close closes the microphone stop() left open. Without playback, another
  // recording is about to begin.
  close(playback = true) {
    const c = this.closing;
    if (!c) return;
    this.closing = null;
    clearTimeout(c.timer);
    if (c.stream) for (const t of c.stream.getTracks()) t.stop();
    if (!playback) return;
    audioSession('playback'); // the replies sound as media again
    if (c.then) c.then();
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
