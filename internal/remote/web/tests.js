// Checks of the pure modules, shared by selftest.html (browser) and
// selftest.mjs (node: `node internal/remote/web/selftest.mjs`).

import {
  T, PROTO, MAX_PAYLOAD, encodeFrame, FrameReader, b64u, fromB64u, utf8, concat,
  newScreen, applyFrame, screenText, parseQR, machineURL, parseHashes, validHashes, mergeAddrs, newTermText,
} from './wire.js';
import { sasCode, newResumeKey, resumeSig } from './auth.js';
import { LANGS, TEXTS, tr, setLang, pickLang } from './i18n.js';
import { drawBoxRune, isBoxRune } from './boxdraw.js';
import { open, Conn } from './conn.js';
import { signThenSend } from './deliver.js';
import { placeMachine, pairConnUsable, pairReopen, PAIR_TTL, cleanThemes, themeChoice, migrateTheme, chromeFor, machineDetails, ago } from './machines.js';
import { Term, MAX_IMAGES, ImageLRU, shownImages, blend, wheelMessages, cellUnder, fitPan, selectedLines } from './term.js';
import { chromeVars, contrast, CHROME_DEFAULTS } from './chrome.js';
import { nextSessionKey, prevSessionKey, shortPath, waitText, agentBadge, agentClass, panePosition, blockedElsewhere, quickReplies, paneJobs, fmtIn, appLabel, chatAvailable, chatBlocks, isLong, usageView, readScale } from './ui.js';
import { mdTree, toDOM, stripDetailMarkers } from './md.js';
import { Downloads, mediaKind, sizeText } from './media.js';
import { bandBins, follow, drop } from './spectrum.js';
import { downsample, pcmToFloat, Player, Upsampler, RECORD_RATE, RECORD_MAX_MS, LIVE_CHUNK, Resampler, LiveRecord, hushed, HUSH_MS, partialShown, hasSound, carPhase, silentWav, Outbox, KEEP_MS, Quiet, QUIET_MS } from './voice.js';

const hex = b => Array.from(b, x => x.toString(16).padStart(2, '0')).join('');
const range = (a, n) => Uint8Array.from({ length: n }, (_, i) => a + i);
const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
// Nodes of a tree with that tag, wherever they are.
const byTag = (nodes, tag) => {
  const out = [];
  for (const n of nodes || []) {
    if (typeof n !== 'string') {
      if (n.tag === tag) out.push(n);
      out.push(...byTag(n.children, tag));
    }
  }
  return out;
};

export async function run(log) {
  setLang('en'); // the texts checked below
  let pass = 0, fail = 0;
  const check = (name, ok, detail) => {
    if (ok) pass++; else fail++;
    log(ok, name + (ok || detail === undefined ? '' : ': ' + detail));
  };
  const throws = f => { try { f(); return false; } catch { return true; } };

  // ---- frames
  const samples = {
    [T.Hello]: { proto: PROTO },
    [T.Pair]: { token: b64u(range(0, 16)), reg: { cred_id: 'AQ', pub_key: 'Ag', auth_data: 'Aw', client_data: 'BA', name: 'iPhone' }, session_pub: 'BQ' },
    [T.Auth]: { assertion: { cred_id: 'AQ', auth_data: 'Ag', client_data: 'Aw', sig: 'BA' }, session_pub: 'BQ' },
    [T.Resume]: { id: '00ff', sig: b64u(range(1, 64)) },
    [T.List]: null,
    [T.Watch]: { key: 's1' },
    [T.Size]: { cols: 80, rows: 24 },
    [T.Scroll]: { offset: 5 },
    [T.Text]: { text: 'héllo 🎉\nworld', enter: true },
    [T.Keys]: { names: ['escape', 'ctrl+c'] },
    [T.Unwatch]: null,
    [T.Challenge]: { proto: 1, nonce: b64u(range(0, 32)), name: 'arch' },
    [T.PairCode]: { code: '483657' },
    [T.Authed]: { device_id: 'd', resume_id: 'r', hashes: [{ nb: 1, na: 2, h: b64u(range(0x20, 32)) }] },
    [T.Sessions]: { list: [{ key: 'k', name: '<b>x</b>', cwd: '/', garage: true, agent: { state: 'blocked', kind: 'question', msg: 'ok?', since: '2026-10-23T00:00:00Z' } }] },
    [T.Theme]: { fg: [1, 2, 3], bg: [4, 5, 6], cursor: [7, 8, 9], ansi: Array.from({ length: 16 }, (_, i) => [i, i, i]) },
    [T.Frame]: { cols: 4, rows: 2, offset: 0, hist: 0, cx: 0, cy: 0, cursor: true, full: true, lines: [[0, [['ab', 0xffffff, -1, 1]]], [1, null]] },
    [T.Exited]: {},
    [T.Error]: { msg: 'proto', min: 1, max: 1 },
    [T.Wheel]: { steps: -3, x: 4, y: 7 },
    [T.SetTheme]: { name: 'synthwave' },
    [T.NewTerm]: null,
    [T.NewTermDone]: { key: '0123456789abcdef' },
    [T.Voice]: { pane: 'k1', on: true, skip: true },
    [T.Record]: { id: 3, seq: 0, data: b64u(range(0, 8)), last: true },
    [T.Audio]: { seq: 1, rate: 24000, data: b64u(range(0, 4)), end: false },
    [T.VoiceStop]: { seq: 3 },
    [T.VoiceStatus]: { kind: 'heard', text: 'bonjour' },
  };
  for (const [type, msg] of Object.entries(samples)) {
    const f = encodeFrame(+type, msg);
    const r = new FrameReader();
    const got = [];
    for (let i = 0; i < f.length; i += 3) got.push(...r.push(f.subarray(i, i + 3)));
    check(`frame round trip type ${type}`, got.length === 1 && got[0].type === +type && same(got[0].msg, msg),
      JSON.stringify(got));
  }
  {
    const f = encodeFrame(T.Size, { cols: 80, rows: 24 });
    const body = utf8('{"cols":80,"rows":24}');
    check('frame header is type u8 | length u32 LE', hex(f.subarray(0, 5)) === '07' + hex([body.length, 0, 0, 0]) && hex(f.subarray(5)) === hex(body));
    const two = concat(encodeFrame(T.List), encodeFrame(T.Watch, { key: 'a' }));
    const got = new FrameReader().push(two);
    check('two frames in one chunk', got.length === 2 && got[0].type === T.List && got[0].msg === null && got[1].msg.key === 'a');
    const big = new Uint8Array(5); big[0] = T.Frame; new DataView(big.buffer).setUint32(1, MAX_PAYLOAD + 1, true);
    check('payload over 1 MiB refused', throws(() => new FrameReader().push(big)));
    // A full-size frame in small chunks: linear, not one copy per chunk.
    const huge = encodeFrame(T.Frame, { pad: 'x'.repeat(MAX_PAYLOAD - 20) });
    const fr = new FrameReader();
    const t0 = Date.now();
    let n = 0;
    for (let i = 0; i < huge.length; i += 8) n += fr.push(huge.subarray(i, i + 8)).length;
    const ms = Date.now() - t0;
    check('1 MiB frame in 8-byte chunks reassembled fast', n === 1 && ms < 500, ms + ' ms');
    const mixed = concat(encodeFrame(T.List), huge, encodeFrame(T.Exited, {}));
    const fr2 = new FrameReader();
    const got2 = [];
    for (let i = 0; i < mixed.length; i += 777) got2.push(...fr2.push(mixed.subarray(i, i + 777)));
    check('frames around a big one', got2.length === 3 && got2[1].msg.pad.length === MAX_PAYLOAD - 20 && got2[2].type === T.Exited);
  }

  // ---- base64url
  check('b64u empty', b64u(new Uint8Array(0)) === '');
  check('b64u url alphabet, no padding', b64u(Uint8Array.of(0xfb, 0xff)) === '-_8');
  check('fromB64u unpadded', hex(fromB64u('-_8')) === 'fbff');
  check('fromB64u padded', hex(fromB64u('-_8=')) === 'fbff');
  check('fromB64u refuses +/', throws(() => fromB64u('+/8')));
  check('fromB64u refuses junk', throws(() => fromB64u('a b')));
  {
    const rnd = globalThis.crypto.getRandomValues(new Uint8Array(257));
    check('b64u round trip', hex(fromB64u(b64u(rnd))) === hex(rnd));
  }

  // ---- SAS code: Go vector of pair_test.go
  {
    const code = await sasCode(range(0x00, 16), range(0x20, 32), utf8('pub'));
    check('SASCode vector equals Go (483657)', code === '483657', code);
  }

  // ---- resume key
  {
    const k = await newResumeKey();
    const nonce = range(9, 32);
    const sig = await resumeSig(k.key, nonce);
    const ok = await globalThis.crypto.subtle.verify({ name: 'ECDSA', hash: 'SHA-256' }, k.publicKey, sig,
      concat(utf8('nmx-resume-v1'), nonce));
    check('resume signature is raw r||s (64 bytes) and verifies', sig.length === 64 && ok, sig.length);
    check('resume public key is P-256 SPKI', k.spki.length === 91 && k.spki[0] === 0x30, k.spki.length);
    check('resume private key not extractable', k.key.extractable === false);
  }

  // ---- frames applied to the screen
  {
    const s = newScreen();
    const d1 = applyFrame(s, { cols: 10, rows: 3, offset: 0, hist: 7, cx: 2, cy: 0, cursor: true, full: true,
      lines: [[0, [['abc', 0xff0000, -1, 1]]], [1, [['x', 0xffffff, 0x000080, 32]]], [2, null]] });
    check('full frame: every row dirty', d1.size === 3);
    check('full frame: lines', screenText(s) === 'abc\nx' && s.lines[0][0].fg === 0xff0000 && s.lines[0][0].attr === 1 && s.lines[1][0].bg === 0x80 && s.lines[2].length === 0,
      JSON.stringify(s.lines));
    const d2 = applyFrame(s, { cols: 10, rows: 3, offset: 0, hist: 7, cx: 3, cy: 2, cursor: true, full: false,
      lines: [[1, [['yz', 0xffffff, -1, 0]]]] });
    check('partial frame: only that line changes', screenText(s) === 'abc\nyz' && s.lines[0][0].text === 'abc',
      JSON.stringify(s.lines));
    check('partial frame: dirty = changed line and cursor rows', same([...d2].sort(), [0, 1, 2]), JSON.stringify([...d2]));
    applyFrame(s, { cols: 10, rows: 3, cx: 0, cy: 0, full: false, lines: [[5, [['out', 0, -1, 0]]], [1, [[1, 2, 3, 4]]], 'junk'] });
    check('malformed lines ignored', screenText(s) === 'abc' && s.lines[1].length === 0, JSON.stringify(s.lines));
    applyFrame(s, { cols: 10, rows: 2, full: true, lines: [[0, [['n', 0, -1, 0]]]] });
    check('full frame after a resize', s.rows === 2 && s.lines.length === 2 && screenText(s) === 'n');
  }

  // ---- scrolling a full-screen program (Claude Code): Wheel, not Scroll
  {
    const s = newScreen();
    applyFrame(s, { cols: 80, rows: 24, full: true, alt: true, mouse: true, lines: [] });
    check('frame alt and mouse kept', s.alt === true && s.mouse === true);
    applyFrame(s, { cols: 80, rows: 24, full: false, lines: [] });
    check('frame without alt and mouse clears them', s.alt === false && s.mouse === false);
    check('wheel: nothing for no step', wheelMessages(0, 1, 2).length === 0);
    check('wheel: one message under the cap', same(wheelMessages(-3, 1, 2), [{ steps: -3, x: 1, y: 2 }]));
    const many = wheelMessages(23, 0, 0);
    check('wheel: split in messages of at most 10 steps', same(many.map(m => m.steps), [10, 10, 3]), JSON.stringify(many));
    const view = { left: 0, top: 0, panX: 0, panY: 0, scale: 0.5, cw: 20, ch: 40, cols: 80, rows: 24 };
    check('wheel: cell under the finger', same(cellUnder(25, 30, view), { x: 2, y: 1 }), JSON.stringify(cellUnder(25, 30, view)));
    check('wheel: cell clamped to the screen', same(cellUnder(-50, 1e6, view), { x: 0, y: 23 }) && same(cellUnder(1e6, -1, view), { x: 79, y: 0 }));
    const zoomed = { ...view, left: 10, top: 100, panX: -40, panY: -20, scale: 1 };
    check('wheel: cell under the finger when zoomed and panned', same(cellUnder(10 + 30, 100 + 30, zoomed), { x: 3, y: 1 }),
      JSON.stringify(cellUnder(40, 130, zoomed)));
  }

  // ---- QR payload (remote.go qrPayload)
  {
    const j = { n: 'arch', a: ['192.168.1.2', '100.64.0.1', 'fd7a:115c:a1e0::1'], p: 8007, h: b64u(range(0x20, 32)), t: b64u(range(0, 16)) };
    const q = parseQR('nmx1:' + b64u(utf8(JSON.stringify(j))));
    check('QR payload parsed', q.name === 'arch' && q.addrs.length === 3 && q.port === 8007 && q.hash.length === 32 && q.token.length === 16);
    check('QR without prefix refused', throws(() => parseQR(b64u(utf8(JSON.stringify(j))))));
    const qr = o => 'nmx1:' + b64u(utf8(JSON.stringify(o)));
    const bad = { ...j, a: ['evil.example/x?', '1.2.3.4@x'] };
    check('QR with only bad addresses refused', throws(() => parseQR(qr(bad))));
    const hostile = ['8.8.8.8', '127.0.0.1', '172.32.0.1', '172.15.255.255', '100.128.0.1', '100.63.0.1', '010.0.0.1',
      '10.0.0.256', '10.0.0', '10.0.0.1.2', ':::::', '::', '2001:db8::1', 'fd7a:115c:a1e0::1%eth0',
      'fd7a:115c:a1e0:0:0:0:0:0:1', 'fd7a:115c:a1e0::1::2', '::ffff:10.0.0.1', 'fd7a:115c:a1e1::1', 'fd7a:115c:a1e0:12345::1',
      'fd7a:115c:a1e0::g', 10, null, { x: 1 }];
    const kept = parseQR(qr({ ...j, a: [...hostile, '10.1.2.3'] })).addrs;
    check('QR keeps only private addresses', same(kept, ['10.1.2.3']), JSON.stringify(kept));
    for (const a of ['10.0.0.1', '172.16.0.1', '172.31.255.255', '192.168.0.1', '100.64.0.1', '100.127.255.255', 'fd7a:115c:a1e0::1', 'FD7A:115C:A1E0:1:2:3:4:5']) {
      check('QR accepts ' + a, same(parseQR(qr({ ...j, a: [a] })).addrs, [a]));
    }
    check('Authed addresses come first', same(mergeAddrs(['10.0.0.2', '10.0.0.1'], ['10.0.0.1', '10.0.0.9']), ['10.0.0.2', '10.0.0.1', '10.0.0.9']));
    check('Authed addresses are checked', same(mergeAddrs(['8.8.8.8', 'evil.example', 7], ['10.0.0.1']), ['10.0.0.1']));
    check('no Authed addresses keeps the known ones', same(mergeAddrs(undefined, ['10.0.0.1']), ['10.0.0.1']));
    check('merged addresses stay bounded', mergeAddrs(Array.from({ length: 20 }, (_, i) => '10.0.1.' + i), ['10.0.0.1']).length === 8);
    const many = Array.from({ length: 20 }, (_, i) => '10.0.0.' + (i + 1));
    check('QR keeps at most 8 addresses', parseQR(qr({ ...j, a: many })).addrs.length === 8);
    for (const [what, o] of [['port 0', { p: 0 }], ['port 65536', { p: 65536 }], ['port as string', { p: '8007' }],
      ['31-byte hash', { h: b64u(range(0, 31)) }], ['33-byte hash', { h: b64u(range(0, 33)) }],
      ['15-byte token', { t: b64u(range(0, 15)) }], ['17-byte token', { t: b64u(range(0, 17)) }], ['hash not base64url', { h: '<script>' }]]) {
      check('QR refuses ' + what, throws(() => parseQR(qr({ ...j, ...o }))));
    }
    check('QR refuses a JSON null', throws(() => parseQR('nmx1:' + b64u(utf8('null')))));
    check('QR name capped at 64', Array.from(parseQR(qr({ ...j, n: '🎉'.repeat(100) })).name).length === 64);
    check('QR name not a string', parseQR(qr({ ...j, n: { a: 1 } })).name === '');
    check('machine URL v4', machineURL('192.168.1.2', 8007) === 'https://192.168.1.2:8007/nmx');
    check('machine URL v6', machineURL('fd7a:115c:a1e0::1', 8007) === 'https://[fd7a:115c:a1e0::1]:8007/nmx');
    const hs = parseHashes([{ nb: 100, na: 200, h: b64u(range(0, 32)) }, { nb: 150, na: 300, h: b64u(range(1, 32)) }, { nb: 1, na: 2, h: 'AA' }]);
    check('cert hashes parsed', hs.length === 2);
    check('cert hashes valid now', validHashes(hs, 160).length === 2 && validHashes(hs, 250).length === 1 && validHashes(hs, 300).length === 0);
  }

  // ---- box drawing covers both ranges, inside the cell
  for (const [w, h] of [[8, 17], [21, 44]]) {
    const missing = [];
    for (let cp = 0x2500; cp <= 0x259f; cp++) {
      const ops = [];
      let outside = false;
      const ctx = {
        globalAlpha: 1, fillStyle: '#fff', strokeStyle: '', lineWidth: 1,
        fillRect(x, y, fw, fh) {
          ops.push('fill');
          if (x < 100 || y < 200 || x + fw > 100 + w || y + fh > 200 + h || fw <= 0 || fh <= 0) outside = true;
        },
        stroke() { ops.push('stroke'); },
        save() {}, restore() {}, beginPath() {}, rect() {}, clip() {}, arc() {}, moveTo() {}, lineTo() {},
      };
      const ok = isBoxRune(cp) && drawBoxRune(ctx, cp, 100, 200, w, h);
      if (!ok || !ops.length || outside) missing.push(cp.toString(16));
    }
    check(`boxdraw covers U+2500..U+259F in ${w}x${h}`, missing.length === 0, missing.join(' '));
  }
  check('boxdraw leaves other runes to the font', !isBoxRune(0x25a0) && !isBoxRune(0x24ff) && !drawBoxRune({}, 0x41, 0, 0, 8, 16));

  // ---- faint box runes: opaque, color blended (no darker joins)
  {
    const calls = [];
    const g = {
      globalAlpha: 1, fillStyle: '#000000', font: '', textBaseline: '',
      fillRect(x, y, w, h) { calls.push({ alpha: this.globalAlpha, color: this.fillStyle, x }); },
      fillText() {}, save() {}, restore() {}, beginPath() {}, rect() {}, clip() {}, arc() {}, stroke() {}, moveTo() {}, lineTo() {},
    };
    const t = Object.create(Term.prototype);
    Object.assign(t, { g, cw: 10, ch: 20, base: 15, lineW: 1, px: 13, theme: { fg: 0xffffff, bg: 0x000000, cursor: 0xff0000 } });
    t.screen = newScreen();
    applyFrame(t.screen, { cols: 4, rows: 1, cursor: false, full: true, lines: [[0, [['┼┼', 0xffffff, -1, 16]]]] });
    t.drawLine(0);
    const box = calls.filter(c => c.x >= 0 && c.color !== '#000000');
    const want = '#' + blend(0xffffff, 0x000000, 0.55).toString(16).padStart(6, '0');
    check('faint box runes drawn opaque in the blended color', box.length > 0 && box.every(c => c.alpha === 1 && c.color === want),
      JSON.stringify(box.slice(0, 3)));
    check('blend', blend(0xffffff, 0x000000, 0.55) === 0x8c8c8c && blend(0x123456, 0x123456, 0.3) === 0x123456);
  }

  // ---- kitty graphics: ImgRect relu, image absente -> rien dessiné sans erreur, puis dessinée à réception
  {
    const s = newScreen();
    // ImgRect: [id, gen, x, y, w, h, sx, sy, sw, sh]
    const f = {
      cols: 10, rows: 5, full: true, lines: [],
      imgs: [[1, 2, 1.5, 2.0, 3.0, 4.0, 10, 20, 100, 200]],
    };
    applyFrame(s, f);
    check('ImgRect relu', Array.isArray(s.imgs) && s.imgs.length === 1 &&
      s.imgs[0].id === 1 && s.imgs[0].gen === 2 && s.imgs[0].x === 1.5 && s.imgs[0].y === 2.0 &&
      s.imgs[0].w === 3.0 && s.imgs[0].h === 4.0 && s.imgs[0].sx === 10 && s.imgs[0].sy === 20 &&
      s.imgs[0].sw === 100 && s.imgs[0].sh === 200);

    const draws = [];
    const g = {
      globalAlpha: 1, fillStyle: '#000000', font: '', textBaseline: '',
      fillRect() {}, fillText() {}, save() {}, restore() {}, beginPath() {}, rect() {}, clip() {},
      drawImage(img, sx, sy, sw, sh, dx, dy, dw, dh) {
        draws.push({ img, sx, sy, sw, sh, dx, dy, dw, dh });
      },
    };
    const t = Object.create(Term.prototype);
    Object.assign(t, {
      g, grid: { width: 100, height: 100 }, canvas: { width: 100, height: 100 },
      cw: 10, ch: 20, base: 15, lineW: 1, px: 13,
      theme: { fg: 0xffffff, bg: 0x000000, cursor: 0xff0000 },
      screen: newScreen(), key: 's1',
      imgCache: new Map(), imgLRU: new ImageLRU(), imgView: null,
      present() {},
    });

    // Image absente -> rien dessiné sans erreur
    t.setFrame(f);
    check('image absente: rien dessiné sans erreur', draws.length === 0);

    // Puis dessinée à réception, sources mises à l'échelle du bitmap reçu
    // (ici deux fois plus petit que la taille de référence 100x200).
    const mkBmp = (w, h) => ({ width: w, height: h, closed: false, close() { this.closed = true; } });
    const fakeBmp = mkBmp(50, 100);
    t.decodeImage = () => Promise.resolve(fakeBmp);
    await t.setImage({ key: 's1', view: 1, id: 1, gen: 2, w: 100, h: 200, data: 'AAAA' });
    check('image dessinée à réception', draws.length === 1 && draws[0].img === fakeBmp &&
      draws[0].sx === 5 && draws[0].sy === 10 && draws[0].sw === 50 && draws[0].sh === 100 &&
      draws[0].dx === 15 && draws[0].dy === 40 && draws[0].dw === 30 && draws[0].dh === 80,
      JSON.stringify(draws[0]));

    // Une image qui sort de la trame est gardée : à son retour elle est
    // redessinée sans que le démon la renvoie.
    t.setFrame({ cols: 10, rows: 5, full: true, lines: [], imgs: [] });
    draws.length = 0;
    t.setFrame(f);
    check('image gardée hors trame', !fakeBmp.closed && draws.length === 1 && draws[0].img === fakeBmp);

    // Une nouvelle vue du démon repart de zéro.
    const v2 = mkBmp(100, 200);
    t.decodeImage = () => Promise.resolve(v2);
    await t.setImage({ key: 's1', view: 2, id: 9, gen: 1, w: 100, h: 200, data: 'AAAA' });
    check('nouvelle vue repart de zéro', fakeBmp.closed && t.imgCache.size === 1 && t.imgCache.has('9:1'));

    // Un décodage qui finit après un changement de session est jeté.
    let finish;
    const late = mkBmp(100, 200);
    t.decodeImage = () => new Promise(res => { finish = res; });
    const p = t.setImage({ key: 's1', view: 2, id: 1, gen: 2, w: 100, h: 200, data: 'AAAA' });
    t.setSession('s2');
    finish(late);
    await p;
    check('décodage tardif jeté', late.closed && v2.closed && t.imgCache.size === 0);

    // Une image d'une autre session n'est même pas décodée.
    let decoded = 0;
    t.decodeImage = () => { decoded++; return Promise.resolve(mkBmp(1, 1)); };
    await t.setImage({ key: 's1', view: 2, id: 1, gen: 2, w: 100, h: 200, data: 'AAAA' });
    check('image d\'une autre session ignorée', decoded === 0 && t.imgCache.size === 0);

    // Le cache est borné : les bitmaps évincés sont fermés. Une trame qui
    // montre plus d'images que le cache n'en dessine que les MAX_IMAGES
    // dernières.
    const many = [];
    for (let i = 1; i <= MAX_IMAGES + 3; i++) many.push([i, 1, 0, 0, 1, 1, 0, 0, 1, 1]);
    t.setFrame({ cols: 10, rows: 5, full: true, lines: [], imgs: many });
    const bmps = [];
    t.decodeImage = () => { const b = mkBmp(1, 1); bmps.push(b); return Promise.resolve(b); };
    for (let i = 4; i <= MAX_IMAGES + 3; i++) await t.setImage({ key: 's2', view: 1, id: i, gen: 1, w: 1, h: 1, data: 'AAAA' });
    for (let i = 1; i <= 3; i++) await t.setImage({ key: 's2', view: 1, id: i, gen: 1, w: 1, h: 1, data: 'AAAA' });
    check('cache d\'images borné', t.imgCache.size === MAX_IMAGES &&
      bmps.filter(b => b.closed).length === 3, `${t.imgCache.size} kept, ${bmps.filter(b => b.closed).length} closed`);
    draws.length = 0;
    t.drawImages();
    check('au-delà du cache, seules les dernières dessinées', draws.length === MAX_IMAGES - 3,
      `${draws.length} drawn`);
    t.setSession('s3');
    check('changement de session ferme tout', t.imgCache.size === 0 && bmps.every(b => b.closed));

    // Même suite d'événements que TestPhoneLRUSequence côté Go.
    {
      const l = new ImageLRU();
      for (let id = 1; id <= 16; id++) l.add(`${id}:1`);
      const rects = ids => ids.map(id => ({ id, gen: 1 }));
      const frame = imgs => { for (const k of shownImages(imgs)) l.touch(k); };
      frame(rects([3, 1, 3]));
      l.add('17:1');
      const ids = Array.from({ length: 20 }, (_, i) => 101 + i);
      frame(rects(ids));
      const sh = shownImages(rects(ids));
      check('LRU: même séquence que le démon', MAX_IMAGES === 16 && sh.length === 16 && sh[0] === '105:1' &&
        same(l.keys.map(k => +k.split(':')[0]), [17, 1, 3, 16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4]),
        JSON.stringify(l.keys));
    }

    // ImgRect invalides rejetés
    const bad = [[1, 1, 0, 0, 1, 1, -1, 0, 1, 1], [1, 1, 0, 0, 1, 1, 0, 0, 0, 1], [1, 1, 0, 0, -1, 1, 0, 0, 1, 1],
      [1, -1, 0, 0, 1, 1, 0, 0, 1, 1], [1, 1, 0, 0, 1, 1, 0, 0, 1.5, 1]];
    const sb = newScreen();
    applyFrame(sb, { cols: 10, rows: 5, full: true, lines: [], imgs: bad });
    check('ImgRect invalides rejetés', sb.imgs.length === 0, JSON.stringify(sb.imgs));
  }

  // ---- a new terminal from the phone: the daemon's refusals in words
  check('new terminal busy', newTermText('new terminal: busy') === 'A terminal is already being opened');
  check('new terminal too many', newTermText('new terminal: too many') === 'Too many new terminals, wait a minute');
  check('new terminal failed', newTermText('new terminal: failed') === 'Could not open a terminal');
  check('other errors are not about a new terminal', newTermText('session not found') === null && newTermText(undefined) === null);

  // ---- keyboard up: the band is shorter than the grid, the cursor row
  // stays in view
  {
    check('fitPan: grid fits, no pan', fitPan(-50, 500, 600, 480, 500) === 0);
    check('fitPan: cursor below the band, shifted up just enough', fitPan(0, 1000, 600, 900, 920) === -320);
    check('fitPan: cursor above the band, shifted down', fitPan(-320, 1000, 600, 100, 120) === -100);
    check('fitPan: cursor in view, pan kept', fitPan(-200, 1000, 600, 400, 420) === -200);
    check('fitPan: never past the grid', fitPan(0, 1000, 600, 1100, 1120) === -400 && fitPan(-900, 1000, 600, 10, 30) === -10);
    const t = Object.create(Term.prototype);
    Object.assign(t, { grid: { width: 800, height: 1000 }, canvas: { width: 800, height: 600 }, zoom: 1, panX: 0, panY: 0, ch: 20,
      screen: { rows: 50, cy: 47, offset: 0, cursor: true } });
    t.clampPan();
    check('keyboard up: the cursor row is the band\'s last', t.panY === 600 - 48 * 20, t.panY);
    t.canvas.height = 1200;
    t.clampPan();
    check('keyboard down: the grid back at the top', t.panY === 0, t.panY);
    t.canvas.height = 600;
    t.screen = { rows: 50, cy: 2, offset: 0, cursor: true };
    t.panY = 0;
    t.clampPan();
    check('keyboard up, cursor near the top: no shift', t.panY === 0, t.panY);
  }

  // ---- session order and cycling through panes
  {
    const list = [
      { key: 'p1', name: 'pane 1' },
      { key: 'p2', name: 'pane 2' },
      { key: 'p3', name: 'pane 3' },
    ];
    check('nextSessionKey: step to next', nextSessionKey(list, 'p1') === 'p2');
    check('nextSessionKey: step to last', nextSessionKey(list, 'p2') === 'p3');
    check('nextSessionKey: wraps around', nextSessionKey(list, 'p3') === 'p1');
    check('nextSessionKey: unknown key selects first', nextSessionKey(list, 'unknown') === 'p1');
    check('nextSessionKey: single session returns null', nextSessionKey([{ key: 'p1' }], 'p1') === null);
    check('nextSessionKey: empty list returns null', nextSessionKey([], 'p1') === null);

    check('prevSessionKey: step to prev', prevSessionKey(list, 'p3') === 'p2');
    check('prevSessionKey: step to first', prevSessionKey(list, 'p2') === 'p1');
    check('prevSessionKey: wraps around to last', prevSessionKey(list, 'p1') === 'p3');
    check('prevSessionKey: unknown key selects last', prevSessionKey(list, 'unknown') === 'p3');
    check('prevSessionKey: single session returns null', prevSessionKey([{ key: 'p1' }], 'p1') === null);
    check('prevSessionKey: empty list returns null', prevSessionKey([], 'p1') === null);

    const withBlocked = [
      { key: 'p1', name: 'pane 1' },
      { key: 'p2', name: 'pane 2', agent: { state: 'blocked' } },
    ];
    check('nextSessionKey: blocked agent pane is first', nextSessionKey(withBlocked, 'p2') === 'p1');
    check('nextSessionKey: second pane wraps to blocked', nextSessionKey(withBlocked, 'p1') === 'p2');
    check('prevSessionKey: blocked agent wraps to second pane', prevSessionKey(withBlocked, 'p2') === 'p1');
    check('prevSessionKey: second pane goes to blocked agent', prevSessionKey(withBlocked, 'p1') === 'p2');
  }

  // ---- the interface follows the theme (Theme message -> CSS variables)
  {
    const ansi = Array.from({ length: 16 }, (_, i) => [i * 10, 100 + i, 200 - i]);
    const v = chromeVars({ fg: [216, 220, 255], bg: [11, 10, 26], cursor: [255, 46, 136], ansi });
    const hexOK = v && Object.values(v).every(x => /^#[0-9a-f]{6}$/.test(x));
    check('chrome: every variable a #rrggbb color', hexOK, JSON.stringify(v));
    check('chrome: same variables as the defaults', v && same(Object.keys(v).sort(), Object.keys(CHROME_DEFAULTS).sort()), JSON.stringify(v && Object.keys(v)));
    check('chrome: background, text, accent from the theme', v && v['--bg'] === '#0b0a1a' && v['--fg'] === '#d8dcff' && v['--pink'] === '#ff2e88');
    check('chrome: second accent and states from the base colors', v && v['--cyan'] === '#3c6ac2' && v['--ko'] === '#0a65c7' && v['--ok'] === '#1466c6' && v['--warn'] === '#1e67c5',
      JSON.stringify(v));
    check('chrome: panel, border and dim text between background and text',
      v && v['--panel'] !== v['--bg'] && v['--line'] !== v['--panel'] && v['--dim'] !== v['--fg'] && v['--dim'] !== v['--bg']);
    const acc = chromeVars({ fg: [216, 220, 255], bg: [11, 10, 26], cursor: [1, 2, 3], ansi, accent: [198, 255, 0], accent2: [224, 64, 251] });
    check('chrome: the accents of the theme, not its cursor and cyan', acc && acc['--pink'] === '#c6ff00' && acc['--cyan'] === '#e040fb', JSON.stringify(acc));
    check('chrome: text on the accent follows the accent', acc && contrast(acc['--on-pink'], acc['--pink']) >= 4.5, acc && acc['--on-pink']);
    const base = { fg: [216, 220, 255], bg: [11, 10, 26] };
    for (const cur of [[255, 255, 255], [0, 0, 0], [119, 119, 119], [255, 46, 136], [54, 249, 246], [0, 229, 255]]) {
      const w = chromeVars({ ...base, cursor: cur });
      check(`chrome: text on the accent ${cur} readable`, w && contrast(w['--on-pink'], w['--pink']) >= 4.5, w && w['--on-pink']);
    }
    const noAnsi = chromeVars({ ...base, cursor: [1, 2, 3] });
    check('chrome: without base colors, the default accents', noAnsi && noAnsi['--cyan'] === CHROME_DEFAULTS['--cyan'] && noAnsi['--ko'] === CHROME_DEFAULTS['--ko']);
    for (const [what, t] of [['no theme', null], ['a string', 'red'], ['fg not a triple', { ...base, cursor: [1, 2, 3], fg: [1, 2] }],
      ['a value over 255', { ...base, cursor: [256, 0, 0] }], ['a negative value', { ...base, cursor: [-1, 0, 0] }],
      ['a float', { ...base, cursor: [1.5, 0, 0] }], ['CSS in a value', { ...base, cursor: ['red;x', 0, 0] }],
      ['bg missing', { fg: [1, 2, 3], cursor: [1, 2, 3] }]]) {
      check('chrome refuses ' + what, chromeVars(t) === null);
    }
    const badAnsi = chromeVars({ ...base, cursor: [1, 2, 3], ansi: [['x', 1, 2]] });
    check('chrome: malformed base colors fall back to the defaults', badAnsi && badAnsi['--cyan'] === CHROME_DEFAULTS['--cyan']);
    check('chrome: dots match states in chromatic theme', v && v['--dot-up'] === v['--ok'] && v['--dot-down'] === v['--ko']);
    const monoAnsi = Array.from({ length: 16 }, () => [150, 150, 150]);
    const monoV = chromeVars({ fg: [200, 200, 200], bg: [20, 20, 20], cursor: [240, 240, 240], ansi: monoAnsi });
    check('chrome: mono theme keeps dots chromatic',
      monoV && monoV['--ok'] === '#969696' && monoV['--dot-up'] === CHROME_DEFAULTS['--dot-up'] && monoV['--dot-down'] === CHROME_DEFAULTS['--dot-down']);
  }

  // ---- the phone's theme: one choice for the app, themes from /themes.json
  {
    const pal = (fg, bg, cursor) => ({ fg, bg, cursor, ansi: Array.from({ length: 16 }, (_, i) => [i, i, i]) });
    const raw = [
      { name: 'acid', label: 'Acid', ...pal([1, 2, 3], [4, 5, 6], [7, 8, 9]) },
      { name: 'synthwave', label: "Synthwave '84", ...pal([244, 233, 255], [26, 16, 41], [54, 249, 246]) },
      { name: 'nolabel', ...pal([1, 1, 1], [2, 2, 2], [3, 3, 3]) },
      { name: 'badcolor', label: 'Bad', ...pal([1, 2, 300], [0, 0, 0], [0, 0, 0]) },
      { name: 'nocolor', label: 'None' },
      { name: 3, ...pal([1, 1, 1], [2, 2, 2], [3, 3, 3]) }, null, 'x', { name: '', label: 'empty', ...pal([1, 1, 1], [2, 2, 2], [3, 3, 3]) },
    ];
    const list = cleanThemes(raw);
    check('themes.json cleaned: names, labels, valid colors only', same(list.map(t => [t.name, t.label]), [['acid', 'Acid'], ['synthwave', "Synthwave '84"], ['nolabel', 'nolabel']]),
      JSON.stringify(list.map(t => t.name)));
    check('themes keep their palette', same(list[1].bg, [26, 16, 41]) && list[1].ansi.length === 16);
    check('themes: not a list gives none', same(cleanThemes(undefined), []) && same(cleanThemes({}), []));
    check('themes: at most 64', cleanThemes(Array.from({ length: 100 }, (_, i) => ({ name: 't' + i, ...pal([1, 1, 1], [2, 2, 2], [3, 3, 3]) }))).length === 64);
    check('theme choice kept when it exists', themeChoice('synthwave', list) === 'synthwave');
    check('theme choice: unknown follows the desktop', themeChoice('gone', list) === '');
    check('theme choice: none follows the desktop', themeChoice(undefined, list) === '' && themeChoice('', list) === '');

    const machines = [{ id: 'a', used: 5, theme: 'acid' }, { id: 'b', used: 9, theme: 'synthwave' }, { id: 'c', theme: 'nolabel' }];
    check('migration: the most recently used machine\'s choice', migrateTheme(undefined, machines) === 'synthwave');
    check('migration: a global choice wins, "" included', migrateTheme('acid', machines) === 'acid' && migrateTheme('', machines) === '');
    check('migration: nothing to take follows the desktop', migrateTheme(undefined, []) === '' && migrateTheme(undefined, [{ id: 'a', used: 1 }]) === '' &&
      migrateTheme(undefined, [{ id: 'a', used: 1, theme: 42 }]) === '');

    const seen = pal([10, 10, 10], [20, 20, 20], [30, 30, 30]);
    check('chrome of a chosen theme, without a connection', chromeFor('synthwave', list, seen)['--bg'] === '#1a1029');
    check('chrome following the desktop: the last colors seen', chromeFor('', list, seen)['--bg'] === '#141414');
    check('chrome: unknown choice follows the desktop', chromeFor('gone', list, seen)['--bg'] === '#141414');
    check('chrome: nothing seen, nothing chosen: none (defaults)', chromeFor('', list, null) === null);
  }

  // ---- a machine paired again
  {
    const list = [{ id: 'a', name: 'arch', addrs: ['10.0.0.1', '100.64.0.1'] }, { id: 'b', name: 'mac', addrs: ['192.168.1.5'] }];
    check('re-pair: same name, overlapping addresses replaces', same(placeMachine(list, 'arch', ['100.64.0.1']), { id: 'a', name: 'arch' }));
    check('re-pair: same name, other addresses keeps both', same(placeMachine(list, 'arch', ['192.168.9.9']), { id: null, name: 'arch (2)' }));
    check('re-pair: suffix skips taken names', same(placeMachine([...list, { id: 'c', name: 'arch (2)', addrs: [] }], 'arch', ['10.9.9.9']), { id: null, name: 'arch (3)' }));
    check('re-pair: new name is new', same(placeMachine(list, 'nas', ['10.0.0.1']), { id: null, name: 'nas' }));
  }

  // ---- details sheet
  {
    const t = 1_800_000_000_000;
    check('ago: minutes', ago(t - 5 * 60000, t) === '5 min ago');
    check('ago: days', ago(t - 3 * 86400000, t) === '3 d ago');
    const rows = machineDetails({
      name: 'arch', addrs: ['100.64.0.1', '192.168.1.2'], port: 4433, lastAddr: '100.64.0.1',
      used: t - 7200000, reach: { ok: false, at: t - 60000 }, hashes: [{ na: t / 1000 - 10 }],
    }, t);
    const get = k => (rows.find(r => r[0] === k) || [])[1];
    check('details: addresses one per line', get('Addresses') === '100.64.0.1\n192.168.1.2');
    check('details: failed connection', get('Last connection') === 'failed, 1 min ago');
    check('details: expired certificate', /^expired /.test(get('Certificate') || ''));
    check('details: old record leaves fields out', machineDetails({ name: 'x' }, t).length === 0);
  }

  // ---- pairing survives a slow passkey creation
  {
    const t0 = 1e12;
    const open1 = { closed: false };
    check('pairing connection usable after 61 s', pairConnUsable(open1, t0, t0 + 61000));
    check('pairing connection unusable near the token expiry', !pairConnUsable(open1, t0, t0 + PAIR_TTL - 5000));
    check('pairing connection unusable once closed', !pairConnUsable({ closed: true }, t0, t0 + 1000) && !pairConnUsable(null, t0, t0));
    check('PAIR_TTL is 5 minutes (pair.go pairingTTL)', PAIR_TTL === 5 * 60 * 1000);
    // The daemon cuts a connection that has not authenticated after 60 s:
    // while the name is typed, the app opens a new one, until the token
    // is about to expire, and never once the passkey creation started.
    const cut = { closed: true };
    check('pairing connection reopened when cut while the name is typed', pairReopen({ state: 'ready', conn: cut }, cut, t0, t0 + 61000));
    check('pairing connection not reopened near the token expiry', !pairReopen({ state: 'ready', conn: cut }, cut, t0, t0 + PAIR_TTL - 5000));
    check('pairing connection not reopened during the passkey creation', !pairReopen({ state: 'creating', conn: cut }, cut, t0, t0 + 61000));
    check('pairing connection not reopened once replaced or cancelled',
      !pairReopen({ state: 'ready', conn: { closed: false } }, cut, t0, t0 + 61000) && !pairReopen({ state: 'ready', conn: cut, cancelled: true }, cut, t0, t0 + 61000));

    const never = new Promise(() => {});
    const fakeConn = writeOK => {
      let endSession;
      const wt = { closed: new Promise(r => { endSession = r; }), close() {} };
      const stream = {
        readable: { getReader: () => ({ read: () => never }) },
        writable: { getWriter: () => ({ write: () => (writeOK ? Promise.resolve() : Promise.reject(new Error('stop sending'))) }) },
      };
      return { conn: new Conn(wt, stream, '10.0.0.1'), endSession };
    };
    let { conn } = fakeConn(false);
    const okSend = await conn.send(T.Pair, { token: 'x' });
    check('send reports a failed write and closes', okSend === false && conn.closed === true);
    ({ conn } = fakeConn(true));
    check('send reports a written frame', (await conn.send(T.List)) === true);
    let ended;
    ({ conn, endSession: ended } = fakeConn(true));
    const t1 = Date.now();
    const waiting = conn.recv(PAIR_TTL).then(() => 'message', () => 'rejected');
    const doneSeen = conn.done ? conn.done.then(() => true) : Promise.resolve(false);
    ended();
    const [how, done] = await Promise.all([waiting, doneSeen]);
    check('session end rejects a waiting recv at once and resolves done', how === 'rejected' && done && Date.now() - t1 < 1000, how);
  }

  // ---- closing ends the wire stream at once, then the session: the daemon
  // frees the phone's slot without waiting for Safari's late session close
  {
    const calls = [];
    const never = new Promise(() => {});
    const wt = { closed: never, close() { calls.push('wt.close'); } };
    const stream = {
      readable: { getReader: () => ({ read: () => never, cancel: async () => { calls.push('reader.cancel'); } }) },
      writable: { getWriter: () => ({ write: async () => {}, close: async () => { calls.push('writer.close'); } }) },
    };
    const c = new Conn(wt, stream, '10.0.0.1');
    c.close();
    c.close();
    check('close: stream ended (FIN, read cancelled) before the session, once',
      same(calls, ['writer.close', 'reader.cancel', 'wt.close']), JSON.stringify(calls));
  }

  // ---- a Face ID signature survives its connection
  {
    const never = new Promise(() => {});
    // A session iOS killed under the Face ID sheet: writes never settle.
    const deadWT = { closed: never, close() {} };
    const deadStream = {
      readable: { getReader: () => ({ read: () => never }) },
      writable: { getWriter: () => ({ write: () => never }) },
    };
    const dead = new Conn(deadWT, deadStream, '10.0.0.1');
    dead.sendTimeout = 150;
    const t0 = Date.now();
    const ok = await Promise.race([dead.send(T.Pair, { token: 'x' }), new Promise(r => setTimeout(() => r('hung'), 2000))]);
    check('send on a dead session gives false within the timeout', ok === false && Date.now() - t0 < 1000 && dead.closed, String(ok));
    check('send timeout is 3 s by default', new Conn(deadWT, deadStream, 'x').sendTimeout === 3000);

    // Fake connection recording what it sends.
    const fake = (alive, inbox = []) => ({
      closed: !alive, sent: [], inbox,
      async send(type, msg) { if (this.closed) return false; this.sent.push([type, msg]); return true; },
      async recv() { if (!this.inbox.length) throw new Error('closed'); return this.inbox.shift(); },
      close() { this.closed = true; },
    });
    let creates = 0;
    const reg = { credId: 'c', pubKey: 'p' };
    const first = fake(false);
    const second = fake(true, [{ type: T.Challenge, msg: { proto: 1, nonce: 'AA', name: 'arch' } }]);
    let reconnects = 0;
    const out = await signThenSend(
      async () => { creates++; return reg; },
      r => ({ token: 't', reg: r, session_pub: 's' }),
      T.Pair, () => first, async () => { reconnects++; return second; },
    ).catch(e => ({ conn: null, error: String(e) }));
    check('pair: dead connection, the old registration goes on a new one, no second passkey',
      creates === 1 && reconnects === 1 && out.conn === second && second.sent.length === 2 &&
      second.sent[0][0] === T.Hello && second.sent[1][0] === T.Pair && second.sent[1][1].reg === reg,
      JSON.stringify({ creates, reconnects, error: out.error, sent: second.sent.map(x => x[0]) }));

    const live = fake(true);
    creates = 0; reconnects = 0;
    const out2 = await signThenSend(async () => { creates++; return reg; }, r => ({ reg: r }), T.Auth, () => live,
      async () => { reconnects++; return fake(true); });
    check('auth: live connection, no reconnect', out2.conn === live && reconnects === 0 && live.sent[0][0] === T.Auth);

    let err = null;
    await signThenSend(async () => reg, r => ({ reg: r }), T.Auth, () => fake(false), async () => fake(false)).catch(e => { err = e; });
    check('both connections dead: one reconnect, then an error', err !== null);
  }

  // ---- addresses tried one at a time, never two transports alive
  {
    const saved = globalThis.WebTransport;
    let alive = 0, maxAlive = 0;
    const urls = [];
    const plan = {}; // host -> {ms, ok}
    const never = new Promise(() => {});
    class FakeWT {
      constructor(url) {
        urls.push(url);
        alive++;
        maxAlive = Math.max(maxAlive, alive);
        this.open = true;
        let close;
        this.closed = new Promise(r => { close = r; });
        this.close = () => { if (this.open) { this.open = false; alive--; close(); } };
        const p = plan[new URL(url).hostname] || { ms: -1 };
        this.ready = p.ms < 0 ? never : new Promise((res, rej) => setTimeout(() => (p.ok ? res() : rej(new Error('refused'))), p.ms));
        const stream = {
          readable: { getReader: () => ({ read: () => never }) },
          writable: { getWriter: () => ({ write: async () => {} }) },
        };
        this.incomingBidirectionalStreams = { getReader: () => ({ read: async () => ({ value: stream, done: false }), releaseLock() {} }) };
      }
    }
    globalThis.WebTransport = FakeWT;
    try {
      const h = [range(0, 32)];
      // The slow preferred address still wins; the fast one never starts.
      plan['10.0.0.1'] = { ms: 400, ok: true };
      plan['10.0.0.2'] = { ms: 5, ok: true };
      let c = await open(['10.0.0.2', '10.0.0.1'], 8007, h, { preferred: '10.0.0.1', timeout: 1000 });
      check('open: preferred address first, one transport at a time', c.addr === '10.0.0.1' && maxAlive === 1 && urls.length === 1,
        JSON.stringify({ addr: c.addr, maxAlive, urls }));
      c.close();
      // A dead address times out and is closed before the next one starts.
      urls.length = 0; maxAlive = alive = 0;
      plan['10.0.0.3'] = { ms: -1 };
      plan['10.0.0.4'] = { ms: 400, ok: false };
      plan['10.0.0.5'] = { ms: 5, ok: true };
      c = await open(['10.0.0.3', '10.0.0.4', '10.0.0.5'], 8007, h, { timeout: 100 });
      check('open: failed tries closed before the next', c.addr === '10.0.0.5' && maxAlive === 1 && urls.length === 3,
        JSON.stringify({ addr: c.addr, maxAlive, urls }));
      c.close();
      urls.length = 0; maxAlive = alive = 0;
      let err = null;
      await open(['10.0.0.3', '10.0.0.4'], 8007, h, { timeout: 50 }).catch(e => { err = e; });
      check('open: unreachable when every address fails', err && err.message === 'unreachable' && alive === 0 && maxAlive === 1);
    } finally {
      globalThis.WebTransport = saved;
    }
  }

  // ---- the terminal screen's helpers
  {
    check('shortPath: home', shortPath('/home/ricardo/dev/neonmux') === '~/dev/neonmux');
    check('shortPath: macOS home alone', shortPath('/Users/r') === '~');
    check('shortPath: elsewhere', shortPath('/etc/homework') === '/etc/homework' && shortPath('/homes/a') === '/homes/a');

    const t = Date.parse('2026-11-01T12:00:00Z');
    check('waitText', waitText('2026-11-01T11:59:40Z', t) === 'just now' && waitText('2026-11-01T11:48:00Z', t) === '12 min'
      && waitText('2026-11-01T09:00:00Z', t) === '3 h' && waitText('2026-10-20T12:00:00Z', t) === '12 d');
    check('waitText: nonsense', waitText('', t) === '' && waitText(undefined, t) === '' && waitText('0001-01-01T00:00:00Z', t) === '');
    const waiting = { state: 'blocked', kind: 'permission', msg: 'rm', since: '2026-11-01T11:48:00Z' };
    check('agentBadge: how long, first', agentBadge(waiting, t).text === '12 min · permission: rm');

    const list = [
      { key: 'a', name: 'shell' },
      { key: 'b', name: 'claude', agent: waiting },
      { key: 'c', name: 'build', agent: { state: 'blocked', kind: 'question' } },
    ];
    check('panePosition follows the double tap order', panePosition(list, 'b') === '1/3' && panePosition(list, 'a') === '3/3');
    check('panePosition: alone or unknown', panePosition([list[0]], 'a') === '' && panePosition(list, 'z') === '');
    check('agentClass', agentClass(waiting) === 'blocked' && agentClass({ state: 'x' }) === 'idle' && agentClass(null) === '');
    const b = blockedElsewhere(list, 'a');
    check('banner: first waiting, and how many more', b.key === 'b' && b.text === 'claude is waiting: permission (+1)', JSON.stringify(b));
    check('banner: not for the terminal on screen', blockedElsewhere(list, 'b').key === 'c');
    check('banner: nobody waiting', blockedElsewhere([list[0]], 'z') === null);

    const menu = 'Do you want to proceed?\n❯ 1. Yes\n  2. Yes, and don\'t ask again for rm commands in this project\n  3. No, and tell Claude what to do differently\n';
    const r = quickReplies(waiting, menu);
    check('quick replies: the menu', same(r.map(x => x.send), ['1', '2', '3']) && r[0].label === '1 Yes' && r[1].label.length <= 24, JSON.stringify(r));
    check('quick replies: in a box', same(quickReplies(waiting, '│ ❯ 1. Yes  │\n│   2. No   │').map(x => x.label), ['1 Yes', '2 No']));
    check('quick replies: the last menu, not an older list', same(quickReplies(waiting, '1. old\n2. list\ntext\n1. Yes\n2. No').map(x => x.label), ['1 Yes', '2 No']));
    check('quick replies: a menu that wraps', same(quickReplies(waiting, '1. Yes\n2. A long one\n   going on\n3. No').map(x => x.send), ['1', '2', '3']));
    check('quick replies: a lone numbered line is no menu', same(quickReplies(waiting, 'Step\n1. Install it'), []));
    check('quick replies: a list that starts past 1 is no menu', same(quickReplies(waiting, '4. a\n5. b'), []));
    check('quick replies: y/n', same(quickReplies(waiting, 'Overwrite? (y/n)').map(x => x.send), ['y\n', 'n\n']));
    check('quick replies: nothing to go on', same(quickReplies(waiting, 'What should I do?'), []));
    check('quick replies: only while waiting', same(quickReplies({ state: 'working' }, menu), []) && same(quickReplies(null, menu), []));

    check('selection: either way round', selectedLines(['a', 'b', 'c'], 2, 1) === 'b\nc' && selectedLines(['a', 'b'], 0, 0) === 'a');
    check('selection: past the last line of text', selectedLines(['a'], 0, 5) === 'a' && selectedLines(['a', '', 'b', ''], 0, 3) === 'a\n\nb');

    // ---- scheduled commands
    const jobs = [{ id: 'a', pane: 'k1' }, { id: 'b', pane: 'k2' }, { id: 'c', pane: 'k1' }];
    const pj = paneJobs(jobs, 'k1');
    check('schedule: the pane\'s jobs first, in the machine\'s order', pj.mine.map(j => j.id).join() === 'a,c' && pj.others.map(j => j.id).join() === 'b');
    check('schedule: no list, no jobs', paneJobs(undefined, 'k1').mine.length === 0);
    check('schedule: countdown', fmtIn(42.7) === '42s' && fmtIn(600) === '10m' && fmtIn(3900) === '1h05m' && fmtIn(7200) === '2h' && fmtIn(-5) === '0s');
    check('schedule: agent names', appLabel('claude') === 'Claude' && appLabel('agy') === 'Antigravity' && appLabel('x') === 'Agent');
  }

  // ---- the reading view
  {
    const list = [{ key: 'a', chat: 'claude' }, { key: 'b' }, { key: 'c', chat: '' }];
    check('reading: a chat to read', chatAvailable(list, 'a') && !chatAvailable(list, 'b') && !chatAvailable(list, 'c') && !chatAvailable(list, 'z') && !chatAvailable(undefined, 'a'));
    const blocks = chatBlocks([
      { id: '1', role: 'user', text: 'go' }, { id: '2', role: 'tool', text: 'Read' }, { id: '3', role: 'tool', text: 'Bash' },
      { id: '4', role: 'assistant', text: 'done' }, { id: '5', role: 'tool', text: 'Edit' }, null, { id: '6', role: 'user' },
    ]);
    check('reading: tool calls in a row make one line', same(blocks, [
      { role: 'user', id: '1', text: 'go' }, { role: 'tool', id: '2', names: ['Read', 'Bash'] },
      { role: 'assistant', id: '4', text: 'done' }, { role: 'tool', id: '5', names: ['Edit'] },
    ]), JSON.stringify(blocks));
    const u = usageView({ context_left: 71.6, context_size: 1000000, at: 400, windows: [
      { minutes: 300, used: 12.4, resets_at: 4600 }, { minutes: 10080, used: 81, resets_at: 1000 + 3 * 86400 }] }, false, 1000);
    check('usage: the corner shows the most used limit', u.pill === '81%' && u.level === 'warn' && u.note === 'Limits as told 10m ago', JSON.stringify(u));
    check('usage: one row each', same(u.rows.map(r => [r.name, r.value, r.sub]), [
      ['Context window', '72% left', 'of 1M tokens'], ['5 hours', '12% used', 'resets in 1h'], ['Week', '81% used', 'resets in 3 days']]), JSON.stringify(u.rows));
    check('usage: context alone, nothing, not set up', usageView({ context_left: 40 }, false, 0).pill === 'ctx 60%' &&
      usageView(undefined, false, 0) === null && usageView({}, false, 0) === null && usageView(null, true, 0).setup === true);
    const q = chatBlocks([{ id: 'q', role: 'user', text: 'wait', queued: true }, { id: 'a', role: 'assistant', text: 'x', queued: true }]);
    check('reading: a queued user message stays queued, nothing else does', same(q, [
      { role: 'user', id: 'q', text: 'wait', queued: true }, { role: 'assistant', id: 'a', text: 'x' },
    ]), JSON.stringify(q));
  }

  // ---- files of the conversation
  {
    const files = [{ name: 'a.png', type: 'image/png', size: 3 }];
    const m = chatBlocks([{ id: 's', role: 'media', text: 'two', media: { files } }, { id: 'a', role: 'assistant', text: 'x', media: { files } },
      { id: 'e', role: 'media', text: 'none' }]);
    check('media: files sent, files linked under their message', same(m, [
      { role: 'media', id: 's', text: 'two', files }, { role: 'assistant', id: 'a', text: 'x' }, { role: 'media', id: 'a', text: '', files },
    ]), JSON.stringify(m));
    const [a, b] = [{ name: 'a.png', type: 'image/png' }, { name: 'b.png', type: 'image/png' }];
    const s = chatBlocks([{ id: '1', role: 'tool', text: 'Read' }, { id: '2', role: 'seen', text: '', media: { files: [a, b] } },
      { id: '3', role: 'tool', text: 'Bash' }, { id: '4', role: 'seen', text: '', media: { files: [b] } }, { id: '5', role: 'assistant', text: 'x' },
      { id: '6', role: 'seen', text: '', media: { files: [a] } }, { id: '7', role: 'tool', text: 'Edit' }]);
    check('media: images looked at make one strip between two messages', same(s, [
      { role: 'tool', id: '1', names: ['Read', 'Bash'] },
      { role: 'seen', id: '2', images: [{ entry: '2', file: 0, f: a }, { entry: '2', file: 1, f: b }, { entry: '4', file: 0, f: b }] },
      { role: 'assistant', id: '5', text: 'x' }, { role: 'tool', id: '7', names: ['Edit'] }, { role: 'seen', id: '6', images: [{ entry: '6', file: 0, f: a }] },
    ]), JSON.stringify(s));
    check('media: kinds', same(['image/png', 'image/heic', 'video/mp4', 'audio/wav', 'application/pdf', ''].map(mediaKind),
      ['image', 'file', 'video', 'audio', 'file', 'file']));
    check('media: sizes', same([5, 2100, 3600000, 38536871].map(sizeText), ['5 B', '2 KB', '3.6 MB', '39 MB']));

    const src = range(0, 100);
    const answer = (q, over = {}) => ({ req: q.req, offset: q.offset, size: 100, type: 'image/png', ver: 'v', data: b64u(src.subarray(q.offset, q.offset + 10)), ...over });
    const why = p => p.then(() => 'ok', e => e.message);
    let asked = [];
    const dl = new Downloads((type, msg) => { if (type === T.Media) asked.push(msg); });
    const one = dl.get({ entry: 'e', file: 0 });
    check('media: the first piece is asked alone', asked.length === 1 && asked[0].offset === 0);
    let most = 0;
    while (asked.length) {
      most = Math.max(most, asked.length);
      dl.chunk(answer(asked.pop())); // the last asked answers first
    }
    const blob = await one.promise;
    check('media: pieces in any order make the file', same([...new Uint8Array(await blob.arrayBuffer())], [...src]) && blob.type === 'image/png');
    check('media: four pieces asked ahead', most === 4, String(most));

    const four = [0, 1, 2, 3].map(file => dl.get({ entry: 'e', file }));
    check('media: three downloads at once', asked.length === 3);
    four[0].cancel();
    check('media: one given up lets the next in', await why(four[0].promise) === 'cancelled' && asked.length === 4);
    dl.chunk(answer(asked[0])); // late, for the one given up
    check('media: a late piece is ignored', asked.length === 4);
    const q = asked[1];
    dl.chunk(answer(q));
    dl.chunk(answer({ req: q.req, offset: 10 }, { ver: 'w' }));
    check('media: a file rewritten meanwhile fails', await why(four[1].promise) === 'changed');
    dl.chunk({ req: asked[2].req, error: 'gone' });
    check('media: a deleted file says so', await why(four[2].promise) === 'gone');
    dl.reset();
    check('media: a lost connection ends the rest', await why(four[3].promise) === 'lost' && dl.active.size === 0);
    asked = [];
    const empty = dl.get({ entry: 'e', file: 0 });
    dl.chunk({ req: asked[0].req, offset: 0, size: 0, ver: 'v', data: '' });
    check('media: an empty file', (await empty.promise).size === 0);
  }

  // ---- markdown
  {
    check('markdown: a heading', same(mdTree('# T'), [{ tag: 'h1', attrs: {}, children: ['T'] }]));
    check('markdown: bold and inline code in a paragraph',
      same(mdTree('a **b** `c`'), [{ tag: 'p', attrs: {}, children: ['a ', { tag: 'strong', attrs: {}, children: ['b'] }, ' ', { tag: 'code', attrs: {}, children: ['c'] }] }]),
      JSON.stringify(mdTree('a **b** `c`')));
    check('markdown: a fenced block, its language as a class',
      same(mdTree('```go\nx := 1\n```'), [{ tag: 'pre', attrs: {}, children: [{ tag: 'code', attrs: { class: 'lang-go' }, children: ['x := 1\n'] }] }]),
      JSON.stringify(mdTree('```go\nx := 1\n```')));
    const raw = mdTree('<b>x</b>');
    check('markdown: HTML stays text', JSON.stringify(raw).includes('<b>x</b>') && byTag(raw, 'b').length === 0, JSON.stringify(raw));
    const js = mdTree('[x](javascript:alert(1))');
    check('markdown: no href on a link that is not http(s)', byTag(js, 'a').every(a => !a.attrs.href), JSON.stringify(js));
    const ok = byTag(mdTree('[x](https://e.org)'), 'a');
    check('markdown: an http link keeps its href', ok.length === 1 && same(ok[0].attrs, { href: 'https://e.org' }) && same(ok[0].children, ['x']), JSON.stringify(ok));
    const ftp = byTag(mdTree('[x](ftp://e.org)'), 'a');
    check('markdown: another scheme shows its text alone', ftp.length === 1 && same(ftp[0].attrs, {}), JSON.stringify(ftp));
    const img = mdTree('![alt](https://e.org/i.png)');
    check('markdown: an image becomes its alt text', byTag(img, 'img').length === 0 && JSON.stringify(img).includes('alt'), JSON.stringify(img));
    const table = mdTree('| a | b |\n|---|---|\n| 1 | 2 |');
    const cells = (tag, text) => byTag(table, tag).map(c => c.children.join()).join() === text;
    check('markdown: a table, header and rows', byTag(table, 'table').length === 1 && byTag(table, 'thead').length === 1 &&
      byTag(table, 'tbody').length === 1 && cells('th', 'a,b') && cells('td', '1,2'), JSON.stringify(table));
    check('markdown: a soft break is a space', same(mdTree('l1\nl2'), [{ tag: 'p', attrs: {}, children: ['l1', ' ', 'l2'] }]), JSON.stringify(mdTree('l1\nl2')));
    check('markdown: a tight list holds its text without paragraphs',
      same(mdTree('- a\n- **b**'), [{ tag: 'ul', attrs: {}, children: [{ tag: 'li', attrs: {}, children: ['a'] }, { tag: 'li', attrs: {}, children: [{ tag: 'strong', attrs: {}, children: ['b'] }] }] }]),
      JSON.stringify(mdTree('- a\n- **b**')));
    check('markdown: two spaces end the line with a br', byTag(mdTree('a  \nb'), 'br').length === 1, JSON.stringify(mdTree('a  \nb')));

    // The smallest document toDOM can build in.
    const fake = {
      createElement(tag) { return { tagName: tag, attrs: {}, children: [], setAttribute(k, v) { this.attrs[k] = v; }, appendChild(c) { this.children.push(c); } }; },
      createTextNode(text) { return { text }; },
      createDocumentFragment() { return { children: [], appendChild(c) { this.children.push(c); } }; },
    };
    const frag = toDOM(mdTree('[x](https://e.org) [y](ftp://e.org)'), fake);
    const p = frag.children.find(c => c.tagName === 'p');
    const links = p ? p.children.filter(c => c.tagName === 'a') : [];
    check('markdown: toDOM builds the elements, only https gets an href', links.length === 2 &&
      links[0].attrs.href === 'https://e.org' && links[0].attrs.rel === 'noopener noreferrer' && links[0].attrs.target === '_blank' &&
      links[1].attrs.href === undefined, JSON.stringify(links.map(l => l.attrs)));
  }

  check('read scale up', readScale(1, 1) === 1.15);
  check('read scale clamps', readScale(1.6, 1) === 1.6 && readScale(0.85, -1) === 0.85);
  check('read scale bad value', readScale(NaN, 0) === 1 && readScale(undefined, 1) === 1.15);
  check('downsample 48k to 16k', downsample(new Float32Array([0, .5, 1, -1, -1, -1]), 48000, 16000).join() === '16384,-32767');
  {
    const bins = bandBins(18, 48000, 2048);
    check('spectrum: every band has its bins, in order, within the FFT',
      bins.length === 18 && bins.every(([a, b], i) => a >= 1 && b >= a && b < 1024 && (!i || a >= bins[i - 1][0])), JSON.stringify(bins));
    check('spectrum: a microphone at 16 kHz stays within its FFT', bandBins(18, 16000, 2048).every(([a, b]) => a <= b && b < 1024));
    const up = follow(0, 1, 0.03), down = 1 - follow(1, 0, 0.03);
    check('spectrum: a bar rises faster than it falls, never past its aim', up > down && up < 1 && down > 0);
    check('spectrum: a peak falls slowly, held up by its bar', drop(1, 0, 0.1) > 0.9 && drop(0.5, 0.8, 0.1) === 0.8 && drop(0.01, 0, 1) === 0);
  }
  for (const to of [48000, 44100, 24000, 16000]) {
    const wave = Float32Array.from({ length: 5000 }, (_, i) => Math.sin(i * 0.1));
    const whole = new Upsampler(24000, to).push(wave);
    const u = new Upsampler(24000, to), cut = [];
    for (const [a, b] of [[0, 1], [1, 700], [700, 703], [703, 5000]]) cut.push(...u.push(wave.slice(a, b)));
    check(`upsampler to ${to}: the pieces give the same samples as the whole`,
      Math.abs(whole.length - 4999 * to / 24000) <= 1 && cut.length === whole.length && whole.every((v, i) => v === cut[i]), `${cut.length} ${whole.length}`);
    check(`upsampler to ${to}: the wave keeps its shape`, whole.every((v, i) => Math.abs(v - Math.sin(i * 24000 / to * 0.1)) < 0.003));
  }
  check('downsample clips', downsample(new Float32Array([2, 2, 2]), 48000, 16000).join() === '32767');
  check('pcm to float', pcmToFloat(new Uint8Array([0xff, 0x7f, 0x00, 0x80])).join() === String([32767 / 32768, -1]));
  check('pcm to float odd byte', pcmToFloat(new Uint8Array([0, 0, 1])).length === 1);
  check('detail markers hidden', stripDetailMarkers('a\n<!-- details -->\nb\n <!-- /details --> \nc') === 'a\nb\nc');
  check('detail markers in the tree', !JSON.stringify(mdTree('a\n\n<!-- details -->\n\nb')).includes('details'));
  {
    // A Player on a fake AudioContext: what it schedules, what it drops.
    const ctx = {
      currentTime: 0, destination: {},
      createBuffer(ch, n, rate) { return { duration: n / rate, copyToChannel() {} }; },
      createBufferSource() { return { connect() {}, start() {}, stop() {}, onended: null }; },
    };
    const pcm = b64u(new Uint8Array(480));
    const p = new Player(ctx);
    for (let seq = 1; seq <= 5; seq++) p.push({ seq, rate: 24000, data: pcm, end: true });
    p.stop();
    p.reset(); // a new car mode: a new follower counts from 1 again
    p.push({ seq: 1, rate: 24000, data: pcm, end: true });
    check('player: a new car mode plays from seq 1 again', p.items.length === 1, String(p.items.length));

    const g = new Player(ctx);
    ctx.currentTime = 5;
    g.push({ seq: 1, rate: 24000, data: pcm });
    g.push({ seq: 1, rate: 24000, data: pcm });
    check('player: speech starts with some advance, its pieces back to back',
      g.items[0].at >= 5.3 && g.items[1].at === g.items[0].at + g.items[0].buf.duration, g.items.map(i => i.at).join());
    ctx.currentTime = 0;

    const q = new Player(ctx);
    q.push({ seq: 1, rate: 24000, data: pcm });
    q.hold(); // the microphone listens
    q.stop(7); // the daemon cancelled sentence 7, a piece of it still on the way
    q.push({ seq: 7, rate: 24000, data: pcm });
    q.release();
    check('player: a cancelled sentence never plays', q.items.length === 0, String(q.items.length));
    q.push({ seq: 8, rate: 24000, data: pcm });
    check('player: the next sentence plays', q.items.length === 1);

    const r = new Player(ctx);
    r.hold();
    r.push({ seq: 3, rate: 24000, data: pcm });
    r.stop();
    r.release();
    r.push({ seq: 3, rate: 24000, data: pcm });
    check('player: held pieces count as received', r.items.length === 0);
    // iOS can leave a source without its ended event (the audio session
    // taken by the microphone): past its end, it is not speaking any more.
    const t = new Player(ctx);
    t.push({ seq: 1, rate: 24000, data: pcm, end: true });
    const was = t.speaking;
    ctx.currentTime = 10;
    check('player: not speaking once the audio is over', was && !t.speaking);
    ctx.currentTime = 0;
  }
  {
    check('language: the choice, else the phone, else English', pickLang('fr', ['en-US']) === 'fr' && pickLang('', ['de-DE', 'fr-CA']) === 'fr'
      && pickLang('', ['de']) === 'en' && pickLang('constructor', undefined) === 'en');
    setLang('fr');
    check('language: names go in the text', tr('{name} is not reachable', { name: 'golem $& {n}' }) === 'golem $& {n} est injoignable');
    check('language: a text without translation stays', tr('zzz') === 'zzz' && tr('toString') === 'toString');
    setLang('en');
    // The same {names} on both sides, and nothing empty.
    const names = s => (s.match(/\{\w+\}/g) || []).sort().join();
    const bad = Object.keys(TEXTS).filter(l => !LANGS[l] || Object.entries(TEXTS[l]).some(([k, v]) => !v || names(k) !== names(v)));
    check('language: translations keep the names', !bad.length, bad.join());
  }
  check('fold: only long messages', !isLong('short') && isLong('x'.repeat(1201)) && isLong('a\n'.repeat(31)));
  {
    // Seconds until Quiet ends a sound made of [seconds, level] parts, over a
    // steady noise; -1 if it never does.
    const ends = (parts, noise) => {
      const q = new Quiet(16000);
      let t = 0;
      for (const [s, level] of parts) {
        for (let i = 0; i < s * 100; i++, t += 0.01) {
          if (q.push(Float32Array.from({ length: 160 }, (_, k) => (k % 2 ? 1 : -1) * (level + noise)))) return t;
        }
      }
      return -1;
    };
    const near = (a, b) => Math.abs(a - b) < 0.2;
    const wait = QUIET_MS / 1000;
    check('quiet: ends after a voice and the silence', near(ends([[1, 0], [2, 0.1], [9, 0]], 0), 3 + wait));
    check('quiet: over a steady noise too', near(ends([[1, 0], [2, 0.1], [9, 0]], 0.02), 3 + wait));
    check('quiet: a pause to think goes on', ends([[1, 0], [1, 0.1], [4, 0], [1, 0.1], [4, 0]], 0.01) === -1);
    check('quiet: waits for a voice', ends([[0.3, 0.2], [20, 0]], 0.01) === -1);
    check('quiet: a click is not a voice', near(ends([[1, 0], [1, 0.1], [2, 0], [0.08, 0.3], [9, 0]], 0.01), 2 + wait));
  }
  {
    const o = new Outbox();
    const item = (ref, more) => ({ ref, machine: 'm', pane: 'k', pieces: [], at: 0, sent: 0, text: '', cut: false, ...more });
    const a = item('a', { sent: 4 }), b = item('b', { cut: true });
    o.add(a);
    o.add(b);
    check('outbox: one at a time, in order', o.next('m', 'k') === null && o.next('m', 'other') === null);
    check('outbox: the answer finds its message', o.answered(4) === a && o.answered(9) === null && o.answered() === a);
    check('outbox: busy until the text', o.busy());
    a.text = 'bonjour';
    a.typing = true;
    check('outbox: a text on its way holds the next', !o.busy() && o.next('m', 'k') === null);
    check('outbox: understood, it waits to be typed', o.answered(4) === null && o.byRef('a') === a);
    o.cut();
    check('outbox: a lost connection puts it back', o.next('m', 'k') === a && a.cut && !a.typing);
    check('outbox: too old, dropped', o.expire(KEEP_MS - 1) === 0 && o.expire(KEEP_MS) === 2 && !o.items.length);
  }
  {
    const w = silentWav(), v = new DataView(w.buffer);
    check('silent wav', String.fromCharCode(...w.subarray(0, 4)) === 'RIFF' && v.getUint32(4, true) === w.length - 8
      && v.getUint32(40, true) === w.length - 44 && w.subarray(44).every(b => b === 0));
  }
  check('record rate and chunk', RECORD_RATE === 24000 && LIVE_CHUNK === 6000 && RECORD_MAX_MS === 60000);
  {
    // The resampler cut in any pieces gives the same samples as all at once.
    let seed = 7;
    const rnd = () => { seed = (seed * 1103515245 + 12345) % 2147483648; return seed / 1073741824 - 1; };
    const all = Float32Array.from({ length: 10000 }, rnd);
    for (const from of [48000, 44100]) {
      const whole = downsample(all, from, 24000).join();
      for (const size of [1, 127, 4096]) {
        const r = new Resampler(from, 24000);
        const out = [];
        for (let i = 0; i < all.length; i += size) out.push(...r.push(all.subarray(i, i + size)));
        check(`resampler chunked = whole (${from}, ${size})`, out.join() === whole, `${out.length} vs ${whole.split(',').length}`);
      }
    }
  }
  {
    // Below 24 kHz (a Bluetooth headset may give 16 kHz) it interpolates.
    const tone = new Resampler(44100, 24000).push(Float32Array.from({ length: 4410 }, (_, i) => 0.5 * Math.sin(2 * Math.PI * 440 * i / 44100)));
    // A steady tone satisfies x[i+1] - 2cos(w)x[i] + x[i-1] = 0.
    const k = 2 * Math.cos(2 * Math.PI * 440 / 24000);
    let rough = 0;
    for (let i = 1; i < tone.length - 1; i++) rough = Math.max(rough, Math.abs(tone[i + 1] - k * tone[i] + tone[i - 1]));
    check('resampler: a tone at 44.1 kHz stays clean', rough < 150, String(rough));

    const r = new Resampler(16000, 24000);
    const flat = r.push(new Float32Array(12).fill(0.5));
    check('resampler up keeps a steady level', flat.length >= 16 && flat.every(v => v === 16384), flat.join());
    const ramp = Float32Array.from({ length: 1000 }, (_, i) => Math.sin(i / 7) * 0.8);
    const whole = new Resampler(16000, 24000).push(ramp).join();
    const c = new Resampler(16000, 24000);
    const out = [];
    for (let i = 0; i < ramp.length; i += 3) out.push(...c.push(ramp.subarray(i, i + 3)));
    check('resampler up chunked = whole', out.join() === whole);
    const mid = new Resampler(16000, 24000).push(Float32Array.from([0, 0.6, 0.6]));
    check('resampler up interpolates', mid[0] === 0 && mid[1] === Math.round(0.4 * 32767), mid.join());
  }
  {
    const sent = [];
    const lr = new LiveRecord(48000, p => sent.push(p));
    lr.push(new Float32Array(30000));
    check('live record chunks', sent.length === 2 && sent[0].seq === 1 && sent[1].seq === 2 &&
      sent.every(p => p.data.length === 12000 && !p.last), JSON.stringify(sent.map(p => [p.seq, p.data.length, p.last])));
    lr.end();
    check('live record end sends the rest', sent.length === 3 && sent[2].seq === 3 && sent[2].data.length === 6000 && sent[2].last === true);
    const s16 = [];
    const one = new LiveRecord(24000, p => s16.push(p));
    one.push(new Float32Array([0.5, -1]));
    one.end();
    const v = new DataView(s16[0].data.buffer, s16[0].data.byteOffset);
    check('live record is s16le', s16[0].data.length === 4 && v.getInt16(0, true) === 16384 && v.getInt16(2, true) === -32767);
  }
  {
    const sent = [];
    const lr = new LiveRecord(48000, p => sent.push(p));
    for (let i = 0; i < 61; i++) lr.push(new Float32Array(48000));
    lr.end();
    const total = sent.reduce((k, p) => k + p.data.length, 0);
    check('live record capped at 60 s', total === 60 * 24000 * 2 && sent[sent.length - 1].last === true, String(total));
  }
  {
    const sent = [];
    const lr = new LiveRecord(48000, p => sent.push(p));
    lr.end();
    check('live record end empty', sent.length === 1 && sent[0].seq === 1 && sent[0].data.length === 0 && sent[0].last === true);
  }
  check('hushed: 4 s of silence after a word', HUSH_MS === 4000 && hushed({ text: 'bonjour', silence: 4000 }) &&
    !hushed({ text: 'bonjour', silence: 3920 }) && !hushed({ text: 'bonjour' }) && !hushed({ text: ' ', silence: 9000 }) && !hushed({ silence: 9000 }));
  check('partial shown only while listening or sending', partialShown({ recording: true }) && partialShown({ sending: true }) &&
    !partialShown({}) && !partialShown({ recording: false, sending: false }));
  check('has sound', !hasSound(new Float32Array(128)) && hasSound(Float32Array.from([0, 0, -0.001])) &&
    !hasSound(Float32Array.from([1e-6, -1e-6])) && !hasSound(new Float32Array(0)));
  check('car phase waits for the microphone', carPhase({ recording: true, speaking: true }) === 'waking' &&
    carPhase({ recording: true, hearing: true }) === 'listening');
  check('car phase', carPhase({ recording: true, hearing: true, speaking: true }) === 'listening' &&
    carPhase({ sending: true, speaking: true }) === 'sending' &&
    carPhase({ speaking: true, agent: 'working' }) === 'speaking' &&
    carPhase({ agent: 'working' }) === '' &&
    carPhase({ agent: 'idle' }) === '' && carPhase({}) === '');
  return { pass, fail };
}
