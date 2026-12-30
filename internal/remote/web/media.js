// The files of the conversation in the reading view: the images, sounds,
// videos and documents the agent sent or linked. They come over the wire
// piece by piece (media.go), each piece asked for, and are shown from memory.

import { tr } from './i18n.js';
import { T, fromB64u } from './wire.js';

const WINDOW = 4;            // pieces asked ahead, per download
const ACTIVE = 3;            // downloads at once (the daemon queues 32 pieces)
const KEEP = 150 << 20;      // bytes of files kept in memory

// Downloads fetches files through send(type, msg).
export class Downloads {
  constructor(send) {
    this.send = send;
    this.req = 0;
    this.active = new Map(); // req -> download
    this.waiting = [];
  }

  // get fetches a file of an entry: {promise of a Blob, cancel}. The promise
  // is rejected with an Error whose message is the daemon's word, 'changed',
  // 'lost' or 'cancelled'. first passes it in front of those waiting.
  get({ entry, file, preview = false }, onProgress = null, first = false) {
    const d = { entry, file, preview, onProgress, req: 0, step: 0, size: 0, ver: '', type: '', next: 0, got: 0, parts: new Map() };
    const promise = new Promise((resolve, reject) => { d.resolve = resolve; d.reject = reject; });
    if (first) this.waiting.unshift(d); else this.waiting.push(d);
    this.pump();
    return { promise, cancel: () => this.fail(d, 'cancelled') };
  }

  pump() {
    while (this.active.size < ACTIVE && this.waiting.length) {
      const d = this.waiting.shift();
      this.req = (this.req + 1) >>> 0;
      d.req = this.req;
      this.active.set(d.req, d);
      this.ask(d, 0); // alone: it tells the size
    }
  }

  ask(d, offset) {
    const m = { req: d.req, entry: d.entry, file: d.file, offset };
    if (d.preview) m.preview = true;
    this.send(T.Media, m);
  }

  chunk(m) {
    const d = m && this.active.get(m.req);
    if (!d) return; // given up
    if (m.error) { this.fail(d, String(m.error)); return; }
    let data;
    try { data = fromB64u(m.data || ''); } catch { this.fail(d, 'failed'); return; }
    if (!d.parts.size) {
      if (m.offset !== 0 || !Number.isSafeInteger(m.size) || m.size < 0) { this.fail(d, 'failed'); return; }
      Object.assign(d, { step: data.length, size: m.size, ver: m.ver, type: m.type || '', next: data.length });
    } else if (m.ver !== d.ver || m.size !== d.size) {
      this.fail(d, 'changed');
      return;
    }
    if (d.parts.has(m.offset)) return;
    if (data.length !== Math.min(d.step, d.size - m.offset) || (!data.length && d.size)) { this.fail(d, 'failed'); return; }
    d.parts.set(m.offset, data);
    d.got += data.length;
    if (d.onProgress) d.onProgress(d.got, d.size);
    if (d.got >= d.size) {
      this.active.delete(d.req);
      const parts = [...d.parts.keys()].sort((a, b) => a - b).map(o => d.parts.get(o));
      d.resolve(new Blob(parts, { type: d.type }));
      this.pump();
      return;
    }
    while (d.next < d.size && (d.next - d.got) / d.step < WINDOW) {
      const at = d.next;
      d.next += d.step;
      this.ask(d, at);
    }
  }

  fail(d, why) {
    const i = this.waiting.indexOf(d);
    if (i >= 0) this.waiting.splice(i, 1);
    else if (this.active.get(d.req) === d) this.active.delete(d.req);
    else return; // over already
    d.reject(new Error(why));
    this.pump();
  }

  // reset gives everything up: the connection is gone.
  reset() {
    const all = [...this.waiting, ...this.active.values()];
    this.waiting = [];
    this.active.clear();
    for (const d of all) d.reject(new Error('lost'));
  }
}

// mediaKind says how a file of that type shows.
export function mediaKind(type) {
  if (/^image\/(png|jpeg|gif|webp)$/.test(type)) return 'image';
  if (/^video\//.test(type)) return 'video';
  if (/^audio\//.test(type)) return 'audio';
  return 'file';
}

export function sizeText(n) {
  if (n < 1000) return `${n} B`;
  if (n < 1e6) return tr('{n} KB', { n: Math.round(n / 1e3) });
  return tr('{n} MB', { n: (n / 1e6).toFixed(n < 1e7 ? 1 : 0) });
}

export const mediaError = why => tr({
  gone: 'No longer on the machine',
  'too big': 'Too big for the phone',
  lost: 'Connection lost, tap to try again',
  changed: 'The file changed, tap to try again',
}[why] || 'Could not be read, tap to try again');

// placeBlocks makes nodes the children of parent. One already there is not
// moved: a video taken off the page, even for an instant, may stop.
export function placeBlocks(parent, nodes) {
  const keep = new Set(nodes);
  for (const c of Array.from(parent.childNodes)) if (!keep.has(c)) c.remove();
  let at = parent.firstChild;
  for (const n of nodes) {
    if (n === at) at = at.nextSibling;
    else parent.insertBefore(n, at);
  }
}

const el = (tag, cls, ...children) => {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (tag === 'button') e.type = 'button';
  e.append(...children);
  return e;
};

// pointTo gives an element the address of a file in memory, and no other: the
// only place here that sets one (TestWebNoDOMSinks).
function pointTo(e, url) {
  if (!url.startsWith('blob:')) throw new Error('not a file in memory');
  if (e.tagName === 'A') e.href = url;
  else e.src = url;
}

const ICONS = {
  play: 'M8 5v14l11-7z',
  file: 'M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8zM14 3v5h5',
  share: 'M12 15V4M8 7l4-4 4 4M6 11H5v9h14v-9h-1',
};

function icon(name) {
  const ns = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(ns, 'svg');
  for (const [k, v] of [['viewBox', '0 0 24 24'], ['fill', name === 'play' ? 'currentColor' : 'none'], ['stroke', 'currentColor'],
    ['stroke-width', '2'], ['stroke-linecap', 'round'], ['stroke-linejoin', 'round'], ['aria-hidden', 'true']]) svg.setAttribute(k, v);
  const path = document.createElementNS(ns, 'path');
  path.setAttribute('d', ICONS[name]);
  svg.append(path);
  return svg;
}

// share opens the phone's share sheet on a file, or saves it where there is
// none. In a tap only.
async function share(blob, name) {
  const f = new File([blob], name, { type: blob.type });
  if (navigator.canShare && navigator.canShare({ files: [f] })) {
    try {
      await navigator.share({ files: [f] });
      return;
    } catch (e) {
      if (e && e.name === 'AbortError') return; // closed by the user
    }
  }
  const url = URL.createObjectURL(blob);
  const a = el('a');
  pointTo(a, url);
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 60000);
}

// MediaView builds the tiles. root is what scrolls; resized(change) runs a
// change of height, for the thread to stay at its end.
export class MediaView {
  constructor({ send, root, viewer, resized }) {
    this.down = new Downloads(send);
    this.root = root;
    this.viewer = viewer;
    this.resized = resized;
    this.nodes = new Map(); // entry id -> {sig, node, tiles}
    this.blobs = new Map(); // key -> {blob, url, tile}, the oldest first
    // An image is fetched once it comes near the screen.
    this.near = new IntersectionObserver(list => {
      for (const e of list) if (e.isIntersecting) { this.near.unobserve(e.target); e.target.load(); }
    }, { root, rootMargin: '100% 0px' });
    // One sound at a time.
    root.addEventListener('play', e => {
      for (const m of root.querySelectorAll('audio, video')) if (m !== e.target) m.pause();
    }, true);
    viewer.querySelector('.viewer-close').addEventListener('click', () => this.closeViewer());
    viewer.querySelector('.viewer-share').append(icon('share'));
    viewer.querySelector('.viewer-share').addEventListener('click', () => { if (this.viewed) share(this.viewed.blob, this.viewed.name); });
    viewer.querySelector('img').addEventListener('click', e => this.zoom(e));
  }

  // block is the node of a media block, the same one from call to call.
  block(b) {
    const sig = JSON.stringify([b.text, b.files]);
    const had = this.nodes.get(b.id);
    if (had && had.sig === sig) return had.node;
    if (had) this.forget(b.id);
    const node = el('div', 'msg media');
    if (b.text) node.append(el('p', 'caption', b.text));
    const tiles = b.files.map((f, i) => this.tile(b.id, i, f));
    node.append(...tiles);
    this.nodes.set(b.id, { sig, node, tiles });
    return node;
  }

  // strip is the node of the images an agent looked at: one line of thumbnails
  // that scrolls sideways and stays at its last one. Those already there keep
  // their tile.
  strip(b) {
    let had = this.nodes.get(b.id);
    if (!had) {
      const node = el('div', 'msg media seen');
      node.setAttribute('role', 'group');
      node.setAttribute('aria-label', tr('Images the agent looked at'));
      had = { node, tiles: [], byKey: new Map() };
      this.nodes.set(b.id, had);
    }
    const { node } = had;
    const atEnd = !node.isConnected || node.scrollLeft + node.clientWidth >= node.scrollWidth - 8;
    const byKey = new Map();
    for (const { entry, file, f } of b.images) {
      const key = `${entry}/${file}`;
      byKey.set(key, had.byKey.get(key) || (f.gone ? this.goneTile(f) : this.imageTile(entry, file, f, true)));
    }
    const added = [...byKey.keys()].some(k => !had.byKey.has(k));
    for (const [key, t] of had.byKey) if (!byKey.has(key)) this.drop(t);
    had.byKey = byKey;
    had.tiles = [...byKey.values()];
    placeBlocks(node, had.tiles);
    if (added && atEnd) requestAnimationFrame(() => { node.scrollLeft = node.scrollWidth; });
    return node;
  }

  // prune forgets the blocks no longer in the conversation.
  prune(ids) {
    for (const id of [...this.nodes.keys()]) if (!ids.has(id)) this.forget(id);
  }

  forget(id) {
    for (const t of this.nodes.get(id).tiles) this.drop(t);
    this.nodes.delete(id);
  }

  drop(t) {
    this.near.unobserve(t);
    if (t.job) t.job.cancel();
    const m = t.querySelector('audio, video');
    if (m) m.pause();
  }

  clear() {
    this.prune(new Set());
    this.closeViewer();
  }

  // fetch gives a file from memory, else from the machine.
  fetch(tile, entry, file, preview, onProgress) {
    const key = `${entry}/${file}/${preview ? 'p' : 'f'}`;
    const had = this.blobs.get(key);
    if (had) {
      this.blobs.delete(key);
      had.tile = tile;
      this.blobs.set(key, had);
      return { promise: Promise.resolve(had), cancel() {} };
    }
    const job = this.down.get({ entry, file, preview }, onProgress, !preview);
    return {
      cancel: job.cancel,
      promise: job.promise.then(blob => {
        const b = { blob, url: URL.createObjectURL(blob), tile };
        this.blobs.set(key, b);
        this.trim(key);
        return b;
      }),
    };
  }

  // trim drops the oldest files over KEEP; the tile of one goes back to its
  // button. What plays or shows as an image stays.
  trim(added) {
    let total = 0;
    for (const b of this.blobs.values()) total += b.blob.size;
    for (const [key, b] of [...this.blobs]) {
      if (total <= KEEP) return;
      const player = b.tile.querySelector('audio, video');
      if (key === added || (b.tile.isConnected && (!b.tile.reset || (player && !player.paused)))) continue;
      if (b.tile.reset) b.tile.reset();
      URL.revokeObjectURL(b.url);
      this.blobs.delete(key);
      total -= b.blob.size;
    }
  }

  tile(entry, i, f) {
    const kind = mediaKind(f.type);
    if (f.gone) return this.goneTile(f);
    return kind === 'image' ? this.imageTile(entry, i, f) : this.fileTile(entry, i, f, kind);
  }

  goneTile(f) {
    return el('div', 'media-file gone', icon('file'), el('span', 'media-text', el('b', '', f.name), el('small', '', mediaError('gone'))));
  }

  // small makes a thumbnail, of the size the page gives it.
  imageTile(entry, i, f, small = false) {
    const btn = el('button', 'media-img loading');
    btn.setAttribute('aria-label', f.name);
    const shape = (w, h) => {
      if (small) return;
      btn.style.aspectRatio = `${w} / ${h}`;
      btn.style.width = `min(100%, ${w}px, ${(55 * w / h).toFixed(2)}vh)`;
    };
    if (f.w > 0 && f.h > 0) shape(f.w, f.h);
    let shown = null;
    const failed = why => {
      if (why === 'cancelled') return;
      btn.classList.remove('loading');
      btn.classList.add('failed');
      btn.replaceChildren(el('b', '', f.name), el('small', '', mediaError(why)));
    };
    btn.load = () => {
      btn.classList.remove('failed');
      btn.classList.add('loading');
      btn.replaceChildren();
      btn.job = this.fetch(btn, entry, i, true);
      btn.job.promise.then(b => {
        const img = el('img');
        img.alt = f.name;
        img.onload = () => this.resized(() => {
          shape(img.naturalWidth, img.naturalHeight);
          btn.classList.remove('loading');
          btn.replaceChildren(img);
          shown = b;
        });
        img.onerror = () => failed('failed');
        pointTo(img, b.url);
      }, e => failed(e.message));
    };
    btn.addEventListener('click', () => {
      if (shown) this.view(btn, entry, i, f, shown);
      else if (btn.classList.contains('failed')) btn.load();
    });
    this.near.observe(btn);
    return btn;
  }

  fileTile(entry, i, f, kind) {
    const tile = el('div', 'media-file');
    const note = el('small', '');
    const fill = el('i');
    const go = el('button', 'media-go', icon(kind === 'file' ? 'file' : 'play'),
      el('span', 'media-text', el('b', '', f.name), note), el('span', 'media-bar', fill));
    tile.reset = () => this.resized(() => {
      tile.job = null;
      tile.classList.remove('busy');
      note.textContent = sizeText(f.size);
      fill.style.width = '0';
      go.onclick = start;
      tile.replaceChildren(go);
    });
    const ready = b => this.resized(() => {
      tile.job = null;
      tile.classList.remove('busy');
      const send = el('button', 'media-share', icon('share'));
      send.setAttribute('aria-label', tr('Share'));
      send.onclick = () => share(b.blob, f.name);
      const asFile = text => {
        note.textContent = text;
        go.onclick = () => share(b.blob, f.name);
        tile.replaceChildren(go);
      };
      if (kind === 'file') { asFile(tr('Ready, tap to open')); return; }
      const player = el(kind);
      player.controls = true;
      player.preload = 'metadata';
      if (kind === 'video') {
        player.playsInline = true;
        player.onloadedmetadata = () => this.resized(() => {
          if (player.videoWidth) player.style.aspectRatio = `${player.videoWidth} / ${player.videoHeight}`;
        });
      }
      player.onerror = () => { if (tile.contains(player)) this.resized(() => asFile(tr('Not playable here, tap to open'))); };
      pointTo(player, b.url);
      tile.replaceChildren(player, el('div', 'media-under', el('small', '', f.name), send));
      // A long download outlives the tap: then the player's own button starts it.
      const p = player.play();
      if (p) p.catch(() => {});
    });
    const start = () => {
      tile.classList.add('busy');
      note.textContent = `0 / ${sizeText(f.size)}`;
      tile.job = this.fetch(tile, entry, i, false, (got, size) => {
        note.textContent = tr('{got} / {size}, tap to cancel', { got: sizeText(got), size: sizeText(size) });
        fill.style.width = `${100 * got / Math.max(1, size)}%`;
      });
      go.onclick = tile.job.cancel;
      tile.job.promise.then(ready, e => {
        tile.reset();
        if (e.message !== 'cancelled') note.textContent = mediaError(e.message);
      });
    };
    tile.reset();
    return tile;
  }

  // view shows an image over everything: its preview at once, then the file.
  view(tile, entry, i, f, b) {
    const v = this.viewer;
    const img = v.querySelector('img');
    const note = v.querySelector('.viewer-note');
    const put = x => { this.viewed = { blob: x.blob, name: f.name }; pointTo(img, x.url); };
    this.closeViewer();
    v.querySelector('.viewer-name').textContent = f.name;
    note.textContent = '';
    put(b);
    v.hidden = false;
    if (b.blob.size === f.size) return; // the preview is the file
    const job = this.viewJob = this.fetch(tile, entry, i, false, (got, size) => {
      note.textContent = `${Math.floor(100 * got / Math.max(1, size))}%`;
    });
    job.promise.then(x => {
      if (this.viewJob !== job) return;
      note.textContent = '';
      put(x);
    }, e => { if (this.viewJob === job) note.textContent = e.message === 'cancelled' ? '' : tr('Reduced image'); });
  }

  // zoom goes from the whole image to a large one around the tap, and back.
  zoom(e) {
    const img = e.currentTarget;
    const box = img.parentElement;
    const r = img.getBoundingClientRect();
    if (img.classList.toggle('zoomed')) {
      const x = (e.clientX - r.left) / r.width, y = (e.clientY - r.top) / r.height;
      img.style.width = `${Math.max(r.width * 2.5, img.naturalWidth / (window.devicePixelRatio || 1))}px`;
      const z = img.getBoundingClientRect(), c = box.getBoundingClientRect();
      box.scrollLeft = x * z.width - c.width / 2;
      box.scrollTop = y * z.height - c.height / 2;
    } else img.style.width = '';
  }

  closeViewer() {
    const job = this.viewJob;
    this.viewJob = null;
    if (job) job.cancel();
    this.viewed = null;
    this.viewer.hidden = true;
    const img = this.viewer.querySelector('img');
    img.classList.remove('zoomed');
    img.style.width = '';
    img.removeAttribute('src');
  }
}
