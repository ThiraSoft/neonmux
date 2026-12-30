// DOM helpers. Text from the daemon (session names, directories, agent
// messages, machine names) only ever goes through textContent.

import { tr } from './i18n.js';

export const $ = id => document.getElementById(id);

export function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined && text !== null) e.textContent = String(text);
  return e;
}

const SCREENS = ['home', 'pair', 'term'];

export function show(name) {
  for (const s of SCREENS) $(s).hidden = s !== name;
}

// notice shows a message with buttons; each action is {label, fn, primary}.
// The button handlers run inside the tap, so they may start WebAuthn.
// more is a second text with its own buttons, under the first.
export function notice(text, actions = [], more = null) {
  noticePart($('notice-text'), $('notice-actions'), text, actions);
  noticePart($('notice-text2'), $('notice-actions2'), more ? more.text : '', more ? more.actions : []);
  $('notice-text2').hidden = $('notice-actions2').hidden = !more;
  $('notice').hidden = false;
}

function noticePart(p, box, text, actions) {
  p.textContent = text;
  box.replaceChildren();
  for (const a of actions) {
    const b = el('button', a.primary ? 'primary' : '', a.label);
    b.type = 'button';
    b.addEventListener('click', () => { hideNotice(); a.fn(); });
    box.append(b);
  }
}

export function hideNotice() { $('notice').hidden = true; }

export function status(id, text) {
  const s = $(id);
  s.textContent = text || '';
  s.hidden = !text;
}

// ---- machine list: name, dot (result of the last real connection),
// details button, swipe left to forget

export function renderMachines(list, { onOpen, onForget, onDetails }) {
  const ul = $('machines');
  ul.replaceChildren();
  for (const m of list) {
    const li = el('li', 'machine');
    const forget = el('button', 'forget');
    forget.append(el('span', 'bin'), el('span', 'lbl', tr('Forget')));
    forget.addEventListener('click', () => onForget(m));
    const row = el('div', 'row');
    const r = m.reach;
    row.append(el('span', 'dot ' + (r ? (r.ok ? 'up' : 'down') : 'unknown')));
    const txt = el('div', 'txt');
    txt.append(el('div', 'name', m.name || '?'), el('div', 'sub', (m.addrs || []).join('  ')));
    row.append(txt);
    const info = el('button', 'info');
    info.type = 'button';
    info.setAttribute('aria-label', tr('Details'));
    info.addEventListener('click', e => { e.stopPropagation(); onDetails(m); });
    row.append(info);
    li.append(forget, row);
    swipe(li, row, () => onOpen(m));
    ul.append(li);
  }
}

// OPEN is how far an open row slides to show Forget (.machine --open in
// app.css). Past it the row follows the finger with resistance.
const OPEN = 104;

function swipe(li, row, onTap) {
  let x0 = null, y0 = 0, dx = 0, dir = '';
  const set = x => {
    row.style.transform = `translateX(${x}px)`;
    li.style.setProperty('--p', Math.min(1, -x / OPEN).toFixed(3));
  };
  row.addEventListener('touchstart', e => {
    x0 = e.touches[0].clientX; y0 = e.touches[0].clientY; dx = 0; dir = '';
  }, { passive: true });
  row.addEventListener('touchmove', e => {
    if (x0 === null) return;
    const mx = e.touches[0].clientX - x0, my = e.touches[0].clientY - y0;
    if (!dir && Math.hypot(mx, my) > 8) dir = Math.abs(mx) > Math.abs(my) ? 'x' : 'y';
    if (dir !== 'x') return;
    li.classList.add('dragging');
    dx = mx;
    let x = Math.min(0, mx + (li.classList.contains('open') ? -OPEN : 0));
    if (x < -OPEN) x = -OPEN - (-x - OPEN) / 3;
    set(x);
  }, { passive: true });
  row.addEventListener('touchend', () => {
    if (x0 === null) return;
    x0 = null;
    li.classList.remove('dragging');
    row.style.transform = '';
    li.style.removeProperty('--p');
    if (dir !== 'x') return;
    const open = li.classList.contains('open');
    li.classList.toggle('open', open ? dx < 40 : dx < -50);
  });
  row.addEventListener('click', () => {
    if (li.classList.contains('open')) { li.classList.remove('open'); return; }
    if (dir !== 'x') onTap();
  });
}

// renderDetails fills the details sheet with rows [label, value].
export function renderDetails(name, rows) {
  $('mdetail-title').textContent = name || '?';
  const dl = $('mdetail-rows');
  dl.replaceChildren();
  for (const [k, v] of rows) dl.append(el('dt', '', k), el('dd', '', v));
}

// ---- theme pickers (home screen and session sheet): "Follow the
// desktop", then the app's themes

export function renderThemes(selectId, rowId, themes, current) {
  const sel = $(selectId);
  const opts = [el('option', '', tr('Follow the desktop'))];
  opts[0].value = '';
  for (const t of themes) {
    const o = el('option', '', t.label);
    o.value = t.name;
    opts.push(o);
  }
  sel.replaceChildren(...opts);
  sel.value = current;
  $(rowId).hidden = !themes.length;
}

// ---- session list: garage mark, agent state badge, blocked agents first

// shortPath writes a home directory as ~.
export function shortPath(p) {
  return typeof p === 'string' ? p.replace(/^\/(?:home|Users)\/[^/]+(?=\/|$)/, '~') : '';
}

// waitText says how long an agent has been waiting since an ISO date, or ''.
export function waitText(since, now) {
  const t = Date.parse(since);
  if (!Number.isFinite(t) || t <= 0) return '';
  const min = Math.floor((now - t) / 60000);
  if (min < 1) return tr('just now');
  if (min < 60) return tr('{n} min', { n: min });
  const h = Math.floor(min / 60);
  return h < 48 ? tr('{n} h', { n: h }) : tr('{n} d', { n: Math.floor(h / 24) });
}

const agentKind = a => tr({ permission: 'permission', question: 'question', auth: 'login' }[a.kind] || 'waiting');

export function agentBadge(a, now = Date.now()) {
  if (!a || typeof a !== 'object') return null;
  const msg = typeof a.msg === 'string' ? a.msg : '';
  switch (a.state) {
    case 'blocked': {
      const k = agentKind(a);
      const wait = waitText(a.since, now);
      return { text: (wait ? wait + ' · ' : '') + (msg ? k + ': ' + msg : k), cls: 'blocked' };
    }
    case 'working': return { text: msg || tr('working'), cls: 'working' };
    case 'done': return { text: msg || tr('done'), cls: 'done' };
    case 'error': return { text: msg || tr('error'), cls: 'error' };
    default: return { text: tr('ready'), cls: 'idle' };
  }
}

export function sortedSessions(list) {
  if (!Array.isArray(list)) return [];
  const blocked = s => (s && s.agent && s.agent.state === 'blocked' ? 0 : 1);
  return list.map((s, i) => [s, i]).sort((a, b) => blocked(a[0]) - blocked(b[0]) || a[1] - b[1]).map(x => x[0]);
}

// agentClass is the state of an agent as a class of the title's dot.
export function agentClass(a) {
  const s = a && a.state;
  return ['blocked', 'working', 'done', 'error'].includes(s) ? s : a ? 'idle' : '';
}

// panePosition says where current is in the order of the double tap, as
// "2/3", or '' with a single terminal.
export function panePosition(list, current) {
  const sorted = sortedSessions(list);
  const i = sorted.findIndex(s => s && s.key === current);
  return i < 0 || sorted.length < 2 ? '' : `${i + 1}/${sorted.length}`;
}

// blockedElsewhere is the banner above the terminal: the first agent waiting
// in another terminal, and how many more do. null when there is none.
export function blockedElsewhere(list, current) {
  const others = sortedSessions(list).filter(s => s && s.key !== current && s.agent && s.agent.state === 'blocked');
  if (!others.length) return null;
  const s = others[0];
  const more = others.length > 1 ? ` (+${others.length - 1})` : '';
  return { key: s.key, text: tr('{name} is waiting: {kind}{more}', { name: s.name || tr('A terminal'), kind: agentKind(s.agent), more }) };
}

const MAX_REPLY = 22; // characters of a reply button

// quickReplies finds on the screen what a waiting agent can be answered with:
// the numbered menu closest to the bottom ("❯ 1. Yes", "  2. No"), else a
// "(y/n)". Each entry is what the button shows and the text it sends. A menu
// needs no enter. Nothing is guessed: no menu on screen, no buttons.
export function quickReplies(agent, text) {
  if (!agent || agent.state !== 'blocked' || typeof text !== 'string') return [];
  const lines = text.split('\n').slice(-24);
  const item = /^[\s│|]*(?:[❯>›▶]\s*)?(\d)[.)]\s+(\S.*?)[\s│|]*$/;
  for (let i = lines.length - 1; i >= 0; i--) {
    const m = item.exec(lines[i]);
    if (!m) continue;
    // The last item of a menu: walk up to its first.
    const found = [{ n: Number(m[1]), label: m[2] }];
    for (let j = i - 1; j >= 0 && found[0].n > 1; j--) {
      const u = item.exec(lines[j]);
      if (!u) continue; // a long item may wrap over several lines
      if (Number(u[1]) !== found[0].n - 1) break;
      found.unshift({ n: Number(u[1]), label: u[2] });
    }
    if (found.length < 2 || found[0].n !== 1) break;
    return found.slice(0, 6).map(f => ({
      label: `${f.n} ${f.label.length > MAX_REPLY ? f.label.slice(0, MAX_REPLY - 1) + '…' : f.label}`,
      send: String(f.n),
    }));
  }
  const tail = lines.slice(-6).join('\n');
  if (/[(\[]\s*y(es)?\s*\/\s*n(o)?\s*[)\]]/i.test(tail)) {
    return [{ label: 'y', send: 'y\n' }, { label: 'n', send: 'n\n' }];
  }
  return [];
}

// paneJobs splits the scheduled jobs into those of the pane key (mine) and
// the others, each in the machine's order: the next one first.
export function paneJobs(jobs, key) {
  const all = Array.isArray(jobs) ? jobs : [];
  return {
    mine: all.filter(j => j && j.pane === key),
    others: all.filter(j => j && j.pane !== key),
  };
}

// fmtIn is a countdown as the machine writes it: 45s, 12m, 1h05m.
export function fmtIn(sec) {
  const s = Math.max(0, Math.floor(sec));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  const h = Math.floor(s / 3600);
  const m = Math.floor(s / 60) % 60;
  return m ? `${h}h${String(m).padStart(2, '0')}m` : `${h}h`;
}

// appLabel names the agent a usage limit came from.
// chatAvailable says whether the phone can read the conversation of the
// agent in that terminal: the daemon names it in the session's chat.
export function chatAvailable(sessions, key) {
  const s = (sessions || []).find(x => x && x.key === key);
  return !!(s && typeof s.chat === 'string' && s.chat);
}

// chatBlocks groups a chat's entries for the reading view: the tool calls
// in a row make one line of their names, the rest one block each. A user
// message still queued keeps queued: true. Files (media) are a block of their
// own, so that their node can stay while the text around is drawn again. The
// images an agent looked at (seen) between two messages make one strip, under
// the line of its tool calls.
export function chatBlocks(entries) {
  const out = [];
  let tools = null, seen = null; // of the work under way, since the last message
  for (const e of entries || []) {
    if (!e || typeof e.text !== 'string') continue;
    if (e.role === 'tool') {
      if (tools) tools.names.push(e.text);
      else {
        tools = { role: 'tool', id: e.id, names: [e.text] };
        out.splice(seen ? out.length - 1 : out.length, 0, tools);
      }
      continue;
    }
    const files = e.media && Array.isArray(e.media.files) ? e.media.files.filter(f => f && typeof f.name === 'string') : [];
    if (e.role === 'seen') {
      if (!files.length) continue;
      if (!seen) out.push(seen = { role: 'seen', id: e.id, images: [] });
      files.forEach((f, file) => seen.images.push({ entry: e.id, file, f }));
      continue;
    }
    tools = seen = null;
    const media = { role: 'media', id: e.id, text: '', files };
    if (e.role === 'media') {
      if (files.length) out.push({ ...media, text: e.text });
      continue;
    }
    const b = { role: e.role === 'user' ? 'user' : 'assistant', id: e.id, text: e.text };
    // A message still in the agent's queue: shown dimmed, it can be sent now.
    if (b.role === 'user' && e.queued === true) b.queued = true;
    out.push(b);
    // The files a message links to come under it.
    if (files.length) out.push(media);
  }
  return out;
}

// isLong says whether a message takes more than about a phone's screen: it can
// then be folded.
export function isLong(text) {
  return text.length > 1200 || text.split('\n').length > 30;
}

const pct = n => Math.round(Math.max(0, Math.min(100, n)));
const usageLevel = used => (used >= 90 ? 'ko' : used >= 75 ? 'warn' : '');

// windowName names a usage limit after its length in minutes.
function windowName(min) {
  if (min === 10080) return tr('Week');
  if (min % 1440 === 0) return tr('{n} days', { n: min / 1440 });
  return min % 60 === 0 ? tr('{n} hours', { n: min / 60 }) : tr('{n} minutes', { n: min });
}

// usageView is what the reading view shows of the agent's usage (a Chat's
// usage and usage_setup) at now, in seconds: the corner's text, the most used
// of the account's limits, and one row per limit. null: nothing to show.
export function usageView(usage, setup, now) {
  if (setup) return { pill: '%', level: '', rows: [], setup: true, note: '' };
  if (!usage || typeof usage !== 'object') return null;
  const num = v => typeof v === 'number' && Number.isFinite(v);
  const rows = [];
  if (num(usage.context_left)) {
    const left = pct(usage.context_left);
    const size = num(usage.context_size) && usage.context_size > 0 ? usage.context_size : 0;
    rows.push({
      name: tr('Context window'), value: tr('{n}% left', { n: left }), used: 100 - left, bar: left, level: usageLevel(100 - left),
      sub: size ? tr('of {n} tokens', { n: size >= 1e6 ? +(size / 1e6).toFixed(1) + 'M' : Math.round(size / 1000) + 'k' }) : '',
    });
  }
  const wins = (Array.isArray(usage.windows) ? usage.windows : []).filter(w => w && num(w.used) && num(w.minutes));
  for (const w of wins) {
    const used = pct(w.used);
    const left = num(w.resets_at) ? w.resets_at - now : 0;
    rows.push({
      name: windowName(w.minutes), value: tr('{n}% used', { n: used }), used, bar: used, level: usageLevel(used),
      sub: left > 0 ? tr('resets in {in}', { in: left >= 172800 ? tr('{n} days', { n: Math.floor(left / 86400) }) : fmtIn(left) }) : tr('window over, nothing used since'),
    });
  }
  if (!rows.length) return null;
  const top = wins.length ? Math.max(...wins.map(w => pct(w.used))) : null;
  const age = wins.length && num(usage.at) && usage.at > 0 ? now - usage.at : 0;
  return {
    pill: top === null ? `ctx ${rows[0].used}%` : `${top}%`,
    level: usageLevel(top === null ? rows[0].used : top),
    rows, setup: false,
    note: age >= 60 ? tr('Limits as told {in} ago', { in: fmtIn(age) }) : '',
  };
}

export function appLabel(app) {
  return { claude: 'Claude', agy: 'Antigravity' }[app] || 'Agent';
}

export function nextSessionKey(list, current) {
  const sorted = sortedSessions(list);
  if (sorted.length <= 1) return null;
  const idx = sorted.findIndex(s => s && s.key === current);
  const next = sorted[(idx + 1) % sorted.length];
  return (next && next.key) || null;
}

export function prevSessionKey(list, current) {
  const sorted = sortedSessions(list);
  if (sorted.length <= 1) return null;
  const idx = sorted.findIndex(s => s && s.key === current);
  const prevIdx = idx <= 0 ? sorted.length - 1 : idx - 1;
  const prev = sorted[prevIdx];
  return (prev && prev.key) || null;
}

// onNew, when set, adds a "New terminal" entry first; pending: one is
// being opened.
export function renderSessions(list, current, onPick, onNew, pending) {
  const ul = $('sessions');
  ul.replaceChildren();
  if (onNew) {
    const li = el('li', 'session new' + (pending ? ' pending' : ''));
    li.append(el('div', 'name', pending ? tr('Opening a terminal…') : tr('+ New terminal')));
    li.addEventListener('click', () => { if (!pending) onNew(); });
    ul.append(li);
  }
  const sorted = sortedSessions(list);
  for (const s of sorted) {
    const li = el('li', 'session' + (s.key === current ? ' current' : ''));
    const head = el('div', 'head');
    if (s.garage) head.append(el('span', 'garage', tr('garage')));
    head.append(el('span', 'name', s.name || s.key));
    li.append(head);
    if (s.cwd) li.append(el('div', 'sub', shortPath(s.cwd)));
    const b = agentBadge(s.agent);
    if (b) li.append(el('div', 'badge ' + b.cls, b.text));
    li.addEventListener('click', () => onPick(s.key));
    ul.append(li);
  }
}

// The text sizes of the reading view, as a factor of the default size.
const READ_SCALES = [0.85, 1, 1.15, 1.3, 1.45, 1.6];

// readScale moves the reading view's text size one notch up (1), down (-1) or
// not at all (0), within READ_SCALES; a value it does not know counts as 1.
export function readScale(current, step) {
  let i = READ_SCALES.indexOf(current);
  if (i < 0) i = 1;
  return READ_SCALES[Math.max(0, Math.min(READ_SCALES.length - 1, i + step))];
}
