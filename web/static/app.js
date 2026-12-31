'use strict';
const items = () => [...document.querySelectorAll('[data-item]')];

// Esc from a capture comes back to its tile; a grid or list starts at its first entry.
const hash = decodeURIComponent(location.hash.slice(1));
if (hash === 'tag') document.querySelector('input[name=add]')?.focus();
else (document.getElementById(hash) || items()[0])?.focus();

// go is the way off the page: it waits for the running saves, so that none is lost.
let saving = 0, next = '';
const batch = new Set(); // the captures of the running saves
function wait(url) {
  next = url;
  document.body.classList.toggle('waiting', !!url);
}
function go(url) {
  if (saving) wait(url);
  else location.href = url;
}

document.addEventListener('click', e => {
  if (e.target.matches('#message button')) return e.target.parentElement.remove();
  const link = e.target.closest('a[href]');
  // With a modifier the link opens elsewhere and this page stays.
  if (!link || e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
  e.preventDefault();
  go(link.href);
});
addEventListener('beforeunload', e => { if (saving) e.preventDefault(); });

// #message has one line for each capture whose save went wrong, named as in its path.
const message = document.getElementById('message');
const nameOf = ctx => decodeURIComponent(ctx.request.action.replace(/^\/(rating|tags)\//, ''));
const lineOf = name => message.querySelector(`[data-for="${CSS.escape(name)}"]`);
const drop = name => lineOf(name)?.remove();

document.addEventListener('htmx:config:request', e => {
  saving++;
  batch.add(nameOf(e.detail.ctx));
  // What is typed while a tag is being saved replaces it instead of joining it.
  if (e.detail.ctx.request.body.has('add')) document.querySelector('input[name=add]').select();
});
// An answer about a capture replaces what was said about it before.
document.addEventListener('htmx:before:swap', e => drop(nameOf(e.detail.ctx)));
document.addEventListener('htmx:finally:request', ({ detail: { ctx } }) => {
  if (ctx.status !== 'swapped') {
    const name = nameOf(ctx);
    drop(name);
    const line = document.createElement('p');
    line.dataset.for = name;
    line.textContent = `${name}: no answer from the server; reload to see what is saved. `;
    line.append(Object.assign(document.createElement('button'), { type: 'button', textContent: '×', ariaLabel: 'dismiss' }));
    message.append(line);
  } else if (ctx.response.status < 400) {
    const input = document.querySelector('input[name=add]');
    if (input && input.value === ctx.request.body.get('add')) input.value = '';
  }
  if (--saving) return;
  // The waiting link is followed only if there is nothing to read about these saves.
  const url = next, quiet = ![...batch].some(lineOf);
  wait('');
  batch.clear();
  if (url && quiet) location.href = url;
});

// move goes to the neighbouring entry; up and down keep the column of a grid.
function move(dx, dy) {
  const all = items();
  const at = all.indexOf(document.activeElement.closest('.tile, li')?.querySelector('[data-item]'));
  if (at < 0) return all[0]?.focus();
  if (dx) return all[at + dx]?.focus();
  const from = all[at].getBoundingClientRect();
  const rows = all.map(el => [el, el.getBoundingClientRect()])
    .filter(([, r]) => (r.top - from.top) * dy > 1)
    .sort(([, a], [, b]) => Math.abs(a.top - from.top) - Math.abs(b.top - from.top) ||
      Math.abs(a.left - from.left) - Math.abs(b.left - from.left));
  rows[0]?.[0].focus();
}

document.addEventListener('keydown', e => {
  if (e.ctrlKey || e.metaKey || e.altKey) return;
  if (e.target.matches('input, select, textarea')) {
    if (e.key === 'Escape') e.target.blur();
    return;
  }
  const viewer = document.querySelector('.viewer');
  const capture = document.activeElement.closest('[data-capture]') || viewer;
  const click = selector => document.querySelector(selector)?.click();
  const arrows = { ArrowLeft: 'h', ArrowRight: 'l', ArrowUp: 'k', ArrowDown: 'j' };
  switch (arrows[e.key] || e.key) {
    case 'h': viewer ? click('a[rel=prev]') : move(-1, 0); break;
    case 'l': viewer ? click('a[rel=next]') : move(1, 0); break;
    case 'k': if (viewer) return; move(0, -1); break;
    case 'j': if (viewer) return; move(0, 1); break;
    case 'Escape': click('a[rel=up]'); break;
    case '0': case '1': case '2': case 'x':
      capture?.querySelector(`button[name=rating][value="${e.key === 'x' ? '' : e.key}"]`)?.click();
      break;
    case 't': {
      const input = capture?.querySelector('input[name=add]');
      if (input) input.focus();
      else {
        const link = capture?.querySelector('a[data-item][href]');
        if (link) go(link.href + '#tag');
      }
      break;
    }
    default: return;
  }
  e.preventDefault();
});
