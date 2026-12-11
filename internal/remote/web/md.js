// Markdown of an agent's answer (the daemon sends it as text) turned into a
// tree of plain nodes, then into DOM elements. The markdown comes from the
// network: it never reaches the page as HTML. A node is a string (text) or
// { tag, attrs, children }; toDOM builds the elements with createElement and
// setAttribute only, no HTML string anywhere.

import markdownit from './vendor/markdown-it.mjs';

// html false: raw HTML in the markdown stays text; linkify off so no URL is
// turned into a link on its own.
const md = markdownit({ html: false, linkify: false, breaks: false });

// Block tokens that open and close a node, by token type without their
// _open/_close suffix. Their tag comes from the token (token.tag).
const BLOCKS = new Set([
  'heading', 'paragraph', 'bullet_list', 'ordered_list', 'list_item', 'blockquote',
  'table', 'thead', 'tbody', 'tr', 'th', 'td',
]);

// Inline tokens that open and close a node.
const INLINE = new Map([
  ['strong', 'strong'], ['em', 'em'], ['s', 's'], ['link', 'a'],
]);

// The first word of a fence's info, kept for the class of the code element:
// only letters, digits, _, + and -.
const langClass = info => {
  const w = (info || '').trim().split(/\s+/)[0].replace(/[^A-Za-z0-9_+-]/g, '');
  return w ? { class: 'lang-' + w } : {};
};

// Only http(s) links get an href; any other scheme shows its text alone.
const safeHref = href => (/^https?:\/\//i.test(href || '') ? { href } : {});

const node = (tag, attrs, children) => ({ tag, attrs: attrs || {}, children: children || [] });

// walk appends the nodes of one level of tokens to out. Tokens that open a
// node push onto stack (the top of the stack being where the next node goes),
// tokens that close it pop. Any other token is ignored, but its children are
// still walked.
function walk(tokens, out, stack) {
  for (const t of tokens) {
    const type = t.type;
    // A tight list's paragraphs are hidden: their text goes straight into
    // the item, as markdown-it's own renderer does.
    if ((type === 'paragraph_open' || type === 'paragraph_close') && t.hidden) continue;
    if (type.endsWith('_open')) {
      const base = type.slice(0, -'_open'.length);
      if (base === 'inline') {
        // An inline run: its children go straight into the current node.
        walk(t.children || [], out, stack);
        continue;
      }
      if (BLOCKS.has(base)) {
        stack.push({ n: node(t.tag), kids: [] });
        continue;
      }
      if (INLINE.has(base)) {
        const attrs = base === 'link' ? safeHref(t.attrGet('href')) : {};
        stack.push({ n: node(INLINE.get(base), attrs), kids: [] });
        continue;
      }
      walk(t.children || [], out, stack);
      continue;
    }
    if (type.endsWith('_close')) {
      const base = type.slice(0, -'_close'.length);
      if (BLOCKS.has(base) || INLINE.has(base)) {
        const top = stack.pop();
        if (top) {
          top.n.children = top.kids;
          emit(out, stack, top.n);
        }
      }
      continue;
    }
    switch (type) {
      case 'hr':
        emit(out, stack, node('hr'));
        break;
      case 'fence':
      case 'code_block':
        emit(out, stack, node('pre', {}, [node('code', langClass(t.info), [t.content])]));
        break;
      case 'text':
        if (t.content) emit(out, stack, t.content);
        break;
      case 'code_inline':
        emit(out, stack, node('code', {}, [t.content]));
        break;
      case 'softbreak':
        emit(out, stack, ' ');
        break;
      case 'hardbreak':
        emit(out, stack, node('br'));
        break;
      case 'image':
        // No image element: its alt text, as text.
        emit(out, stack, t.content || '');
        break;
      case 'html_inline':
      case 'html_block':
        // Cannot happen with html false; shown as text anyway.
        emit(out, stack, t.content || '');
        break;
      default:
        if (t.children) walk(t.children, out, stack);
    }
  }
}

// emit puts one node where the tokens say it belongs: inside the node being
// built, else at the end of out.
function emit(out, stack, n) {
  const top = stack[stack.length - 1];
  if (top) top.kids.push(n); else out.push(n);
}

// stripDetailMarkers drops the lines <!-- details --> and <!-- /details -->
// that the car mode's agent writes around what is only to be read: with
// html off, they would show as text.
export function stripDetailMarkers(src) {
  return src.split('\n').filter(l => !/^\s*<!-- \/?details -->\s*$/.test(l)).join('\n');
}

// mdTree turns markdown into a list of nodes.
export function mdTree(src) {
  const out = [];
  walk(md.parse(stripDetailMarkers(String(src == null ? '' : src)), {}), out, []);
  return out;
}

// The only attributes toDOM applies, whatever a node holds.
const ATTRS = new Set(['href', 'class']);

// toDOM turns nodes into a DocumentFragment of doc: strings become text
// nodes, objects elements with their attributes set one by one. A link with
// an href opens in a new tab, without a referrer.
export function toDOM(nodes, doc = document) {
  const frag = doc.createDocumentFragment();
  const build = (list, parent) => {
    for (const n of list || []) {
      if (typeof n === 'string') {
        parent.appendChild(doc.createTextNode(n));
        continue;
      }
      const el = doc.createElement(n.tag);
      for (const k of Object.keys(n.attrs || {})) {
        if (ATTRS.has(k)) el.setAttribute(k, String(n.attrs[k]));
      }
      if (n.tag === 'a' && n.attrs && n.attrs.href !== undefined) {
        el.setAttribute('rel', 'noopener noreferrer');
        el.setAttribute('target', '_blank');
      }
      build(n.children, el);
      parent.appendChild(el);
    }
  };
  build(nodes, frag);
  return frag;
}