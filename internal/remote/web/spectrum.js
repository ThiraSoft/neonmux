// The voices of the car mode, drawn as bars on both sides of the microphone,
// low notes next to it. Two colors of the theme: --pink is you, --cyan is the
// agent. Whoever speaks is in front; behind, the other color holds each bar's
// peak a moment and falls slowly. Nothing moves in silence, and the loop stops.
// The functions at the top are tested by tests.js; the class needs a browser.

const LOW = 110, HIGH = 5600; // Hz: what a voice fills
const PITCH = 8, BAR = 4; // px, from a bar to the next, and its width

// bandBins shares the bins of an FFT between n bands, evenly to the ear: the
// first and last bin of each, one bin at least.
export function bandBins(n, sampleRate, fftSize) {
  const top = fftSize / 2 - 1;
  const bin = i => (LOW * (HIGH / LOW) ** (i / n)) * fftSize / sampleRate;
  return Array.from({ length: n }, (_, i) => {
    const a = Math.min(top, Math.max(1, Math.round(bin(i))));
    return [a, Math.min(top, Math.max(a, Math.round(bin(i + 1)) - 1))];
  });
}

// follow moves v toward to in dt seconds: fast up, slower down.
export function follow(v, to, dt, up = 0.03, down = 0.13) {
  return to + (v - to) * Math.exp(-dt / (to > v ? up : down));
}

// drop lets a peak fall: held up by the bar under it, else down by rate a second.
export function drop(peak, v, dt, rate = 0.75) {
  return Math.max(v, peak - rate * dt, 0);
}

export class Spectrum {
  // source() gives { node, who }: the AnalyserNode to draw, or null, and who
  // speaks, 'you', 'agent' or ''.
  constructor(canvas, source) {
    this.cv = canvas;
    this.g = canvas.getContext('2d');
    this.source = source;
    this.bars = [];
    this.peaks = [];
    this.top = 0; // the loudest band lately: the bars are drawn against it
    this.who = '';
    this.raf = 0;
    this.still = matchMedia('(prefers-reduced-motion: reduce)');
    this.frame = this.frame.bind(this);
    new ResizeObserver(() => this.wake()).observe(canvas);
    // The theme lives on :root (chrome.js applyChrome).
    new MutationObserver(() => this.wake()).observe(document.documentElement, { attributes: true, attributeFilter: ['style'] });
  }

  // wake draws until it is quiet again.
  wake() {
    if (this.raf) return;
    this.last = 0;
    this.raf = requestAnimationFrame(this.frame);
  }

  frame(now) {
    this.raf = 0;
    const w = this.cv.clientWidth, h = this.cv.clientHeight;
    if (!w || !h) return; // the panel is closed
    const dpr = Math.min(3, window.devicePixelRatio || 1);
    if (this.cv.width !== Math.round(w * dpr) || this.cv.height !== Math.round(h * dpr)) {
      this.cv.width = Math.round(w * dpr);
      this.cv.height = Math.round(h * dpr);
    }
    const dt = this.last ? Math.min(0.1, (now - this.last) / 1000) : 1 / 60;
    this.last = now;
    const { node, who } = this.source();
    if (who) this.who = who;
    const gap = 56; // from the center to the first bar: the microphone and its ring
    const n = Math.max(1, Math.floor((w / 2 - gap) / PITCH));
    if (this.bars.length !== n) { this.bars = Array(n).fill(0); this.peaks = Array(n).fill(0); this.bins = null; }
    const live = who && !this.still.matches ? node : null;
    this.listen(live, n, dt);

    const css = getComputedStyle(this.cv);
    const you = css.getPropertyValue('--pink'), agent = css.getPropertyValue('--cyan');
    const front = this.who === 'you' ? you : agent, back = this.who === 'you' ? agent : you;
    const g = this.g;
    g.setTransform(dpr, 0, 0, dpr, 0, 0);
    g.clearRect(0, 0, w, h);
    const rest = css.getPropertyValue('--line');
    let moving = !!live;
    for (let i = 0; i < n; i++) {
      const x = gap + i * PITCH + (PITCH - BAR) / 2;
      const fade = 1 - 0.7 * (i / n) ** 2; // the ends melt into the panel
      const v = this.bars[i], p = this.peaks[i];
      if (p > 0.01) moving = true;
      this.bar(x, 0, rest, 1);
      if (p > 0.02) this.bar(x, p, back, 0.5 * fade);
      if (v > 0.02) this.bar(x, v, front, fade);
    }
    if (moving) this.raf = requestAnimationFrame(this.frame);
  }

  // bar draws one bar and its mirror, v from 0 (a dot) to 1 (full height).
  bar(x, v, color, alpha) {
    const w = this.cv.clientWidth, h = this.cv.clientHeight;
    const tall = BAR + v * (h - BAR);
    const g = this.g;
    g.globalAlpha = alpha;
    g.fillStyle = color;
    g.beginPath();
    for (const left of [w / 2 + x, w / 2 - x - BAR]) {
      const top = (h - tall) / 2, r = BAR / 2;
      g.moveTo(left, top + r);
      g.arc(left + r, top + r, r, Math.PI, 0);
      g.arc(left + r, top + tall - r, r, 0, Math.PI);
      g.closePath();
    }
    g.fill();
  }

  listen(node, n, dt) {
    let loud = 0;
    if (node) {
      if (this.node !== node || !this.bins) {
        this.node = node;
        this.data = new Float32Array(node.frequencyBinCount);
        this.bins = bandBins(n, node.context.sampleRate, node.fftSize);
      }
      node.getFloatFrequencyData(this.data);
    }
    const heard = this.bars.map((_, i) => {
      if (!node) return 0;
      let db = -200;
      for (let b = this.bins[i][0]; b <= this.bins[i][1]; b++) db = Math.max(db, this.data[b]);
      // The high notes of a voice are weaker: lifted, or half the bars sleep.
      const a = 10 ** ((db + 14 * i / n) / 20);
      loud = Math.max(loud, a);
      return a;
    });
    // Against the loudest of the last seconds, never against mere noise.
    this.top = Math.max(0.006, loud, this.top * 0.5 ** (dt / 3));
    for (let i = 0; i < n; i++) {
      this.bars[i] = follow(this.bars[i], Math.min(1, (heard[i] / this.top) ** 0.65), dt);
      if (this.bars[i] < 0.004) this.bars[i] = 0;
      this.peaks[i] = drop(this.peaks[i], this.bars[i], dt);
    }
  }
}
