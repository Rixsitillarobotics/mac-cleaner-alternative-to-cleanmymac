'use strict';
const token = new URLSearchParams(location.search).get('t') || '';
const $ = id => document.getElementById(id);

// All text goes through text nodes: file names are untrusted.
function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k === 'style') Object.assign(el.style, v);
    else if (k === 'checked' || k === 'indeterminate' || k === 'disabled') el[k] = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  el.append(...kids.flat(Infinity).filter(x => x !== null && x !== undefined && x !== false));
  return el;
}

async function api(path, body) {
  const r = await fetch('/api/' + path, {
    method: body ? 'POST' : 'GET', headers: { 'X-Rinse-Token': token }, body: body && JSON.stringify(body),
  });
  const text = await r.text();
  let v;
  try { v = JSON.parse(text); } catch { throw new Error(text || 'Rinse did not answer'); }
  if (!r.ok) throw new Error(v.error);
  return v;
}

function size(n) {
  if (n >= 1e12) return (n / 1e12).toFixed(2) + ' TB';
  if (n >= 1e9) return (n / 1e9).toFixed(n < 1e10 ? 2 : 1) + ' GB';
  if (n >= 1e6) return (n / 1e6).toFixed(n < 1e7 ? 1 : 0) + ' MB';
  return n > 0 ? Math.max(1, Math.round(n / 1e3)) + ' KB' : '0 KB';
}
const count = (n, one, many) => n.toLocaleString() + ' ' + (n === 1 ? one : many || one + 's');
function ago(t) {
  const d = Math.floor((Date.now() - new Date(t)) / 864e5);
  if (d < 1) return 'today';
  if (d < 60) return count(d, 'day') + ' ago';
  return d < 730 ? count(Math.round(d / 30.4), 'month') + ' ago' : count(Math.floor(d / 365), 'year') + ' ago';
}
const sum = (l, f) => l.reduce((a, x) => a + f(x), 0);

const S = {
  page: 'clean', tab: 'map', info: { disk: { total: 0, free: 0 }, held: [], fullAccess: true, home: '' },
  jobs: {}, data: {}, picked: { clean: new Set(), files: new Set(), apps: new Set() },
  more: {}, map: null, app: null, health: null, open: new Set(), drawn: null,
};
const short = p => S.info.home && p.startsWith(S.info.home) ? '~' + p.slice(S.info.home.length) : p;

const pages = {
  clean: { title: 'Clean up', job: 'junk', icon: 'M14 4l6 6M12 6l6 6-7 8H6l-3-3zM9 9l6 6' },
  files: { title: 'Files', job: 'files', icon: 'M3 7a2 2 0 012-2h4l2 2h8a2 2 0 012 2v8a2 2 0 01-2 2H5a2 2 0 01-2-2z' },
  apps: { title: 'Apps', job: 'apps', icon: 'M4 4h6v6H4zM14 4h6v6h-6zM4 14h6v6H4zM14 14h6v6h-6z' },
  startup: { title: 'Startup', job: 'startup', icon: 'M12 3v8M7 6a8 8 0 1010 0' },
  health: { title: 'Health', icon: 'M3 12h4l3-7 4 14 3-7h4' },
  held: { title: 'Recently removed', icon: 'M4 5v5h5M4.5 10a8 8 0 11-.5 4' },
};
function svg(path, cls) {
  const NS = 'http://www.w3.org/2000/svg', el = document.createElementNS(NS, 'svg'), p = document.createElementNS(NS, 'path');
  el.setAttribute('viewBox', '0 0 24 24'); el.setAttribute('aria-hidden', 'true');
  if (cls) el.setAttribute('class', cls);
  p.setAttribute('d', path); el.append(p);
  return el;
}

// Every removable item on a page, once each.
function itemsOn(page) {
  const d = S.data, m = new Map();
  const add = l => (l || []).forEach(i => m.set(i.id, i));
  if (page === 'clean' && d.junk) d.junk.categories.forEach(c => add(c.items));
  if (page === 'files' && d.files) { add(d.files.large); add(d.files.projects); d.files.duplicates.forEach(g => add(g.items)); }
  if (page === 'apps' && d.apps) add(d.apps.orphans);
  return m;
}
function pickedOn(page) {
  const all = itemsOn(page);
  return [...(S.picked[page] || [])].map(id => all.get(id)).filter(Boolean);
}

// ---- Frame ----
function drawNav() {
  $('nav').replaceChildren(...Object.entries(pages).map(([id, p]) =>
    h('button', { 'aria-current': S.page === id && 'page', onclick: () => go(id) }, svg(p.icon), p.title)));
}
// Clean up has its own Remove button beside the total, so it needs no footer.
function drawAction() {
  const l = S.page === 'clean' ? [] : pickedOn(S.page);
  $('action').hidden = !l.length;
  $('action').replaceChildren(h('span', { class: 'num' }, `${count(l.length, 'item')} ticked, ${size(sum(l, i => i.size))}`),
    h('button', { class: 'primary', onclick: () => confirmRemove(l) }, 'Remove ticked items'));
}
function draw() {
  const m = $('main'), y = S.drawn === S.page ? m.scrollTop : 0, ly = document.querySelector('.list')?.scrollTop || 0;
  drawNav(); drawAction();
  const kids = [views[S.page]()].flat(Infinity).filter(Boolean);
  m.replaceChildren(kids.length === 1 && kids[0].classList.contains('split') ? kids[0] : h('div', { class: 'page' }, kids));
  m.scrollTop = y;
  if (S.drawn === S.page && document.querySelector('.list')) document.querySelector('.list').scrollTop = ly;
  S.drawn = S.page;
}
function go(page) {
  S.page = page;
  draw();
  if (page === 'startup' && !S.data.startup && !S.jobs.startup) scan('startup');
  if (page === 'health') pollHealth();
}

function toast(text, label, act) {
  clearTimeout(toast.timer);
  $('toast').replaceChildren(h('span', {}, text), label ? h('button', { onclick: () => { $('toast').replaceChildren(); act(); } }, label) : '');
  toast.timer = setTimeout(() => $('toast').replaceChildren(), 9000);
}
const oops = e => toast(e.message);

// ---- Scanning ----
async function scan(kind) {
  if (S.jobs[kind]) return;
  S.jobs[kind] = { done: 0, total: 0, label: '' };
  draw();
  try {
    await api('scan/' + kind, {});
    for (;;) {
      const j = await api('job/' + kind);
      if (!j.running) {
        if (j.error && !/cancel/.test(j.error)) throw new Error(j.error);
        if (j.result) loaded(kind, j.result);
        break;
      }
      S.jobs[kind] = j;
      if (pages[S.page].job === kind) drawProgress(j);
      await new Promise(r => setTimeout(r, 250));
    }
    S.info = await api('state');
  } catch (e) { oops(e); }
  delete S.jobs[kind];
  draw();
}

function loaded(kind, data) {
  if (kind === 'junk') { data.categories = data.categories || []; S.picked.clean = new Set(data.categories.flatMap(c => c.items).filter(i => i.selected).map(i => i.id)); }
  if (kind === 'files') { S.picked.files = new Set(); S.map = null; loadMap(''); }
  if (kind === 'apps') { S.picked.apps = new Set(); S.app = null; }
  S.data[kind] = data;
}

function progressText(j) {
  if (j.total) return `${j.done.toLocaleString()} of ${j.total.toLocaleString()}`;
  return j.done ? count(j.done, 'file') + ' so far' : 'Starting';
}
function drawProgress(j) {
  const p = $('prog');
  if (!p) return;
  if (j.total) { p.max = j.total; p.value = j.done; } else p.removeAttribute('value');
  $('prog-n').textContent = progressText(j);
  $('prog-l').textContent = j.label || ' ';
}
const progress = kind => h('div', { class: 'progress' },
  h('span', { id: 'prog-n', class: 'num' }, progressText(S.jobs[kind])),
  h('progress', { id: 'prog', 'aria-label': 'Scan progress' }),
  h('p', { id: 'prog-l', class: 'dim' }, S.jobs[kind].label || ' '),
  kind === 'files' && h('p', { style: { marginTop: '12px' } }, h('button', { onclick: () => api('cancel/files', {}).catch(oops) }, 'Stop')));

const head = (title, text, button) => h('div', { class: 'head' }, h('div', {}, h('h1', {}, title), text && h('p', {}, text)), button);
function scanPage(kind, title, lead, button, body) {
  const busy = S.jobs[kind], data = S.data[kind];
  return [head(title, lead, data && !busy && h('button', { onclick: () => scan(kind) }, 'Scan again')),
    busy ? progress(kind) : data ? body(data) : h('button', { class: 'primary big', onclick: () => scan(kind) }, button)];
}

const accessNotice = () => !S.info.fullAccess && h('div', { class: 'notice' },
  h('p', {}, 'macOS is hiding some folders from Rinse, including the Trash. Turn on Full Disk Access for Rinse, then reopen it, to include them.'),
  h('button', { onclick: () => api('settings/access', {}).catch(oops) }, 'Open settings'));

// ---- Rows ----
function toggle(page, ids, on) {
  ids.forEach(id => S.picked[page][on ? 'add' : 'delete'](id));
  // Keep the scroll position and focus: update in place.
  document.querySelectorAll('input[data-id]').forEach(b => { b.checked = S.picked[page].has(b.dataset.id); });
  document.querySelectorAll('input[data-group]').forEach(b => syncGroup(b, page));
  drawAction(); drawTotal();
}
function syncGroup(box, page) {
  const ids = box.dataset.group.split(','), n = ids.filter(i => S.picked[page].has(i)).length;
  box.checked = n === ids.length; box.indeterminate = n > 0 && n < ids.length;
}
function groupBox(page, items, label) {
  const b = h('input', { type: 'checkbox', 'data-group': items.map(i => i.id).join(','), 'aria-label': label, onchange: e => toggle(page, items.map(i => i.id), e.target.checked) });
  syncGroup(b, page);
  return b;
}
const reveal = path => h('button', { class: 'link', onclick: e => { e.preventDefault(); api('reveal', { path }).catch(() => toast('Finder could not show that file.')); } }, 'Show in Finder');

function row(page, i, opt = {}) {
  return h('label', { class: 'row' },
    h('input', { type: 'checkbox', 'data-id': i.id, checked: S.picked[page].has(i.id), onchange: e => toggle(page, [i.id], e.target.checked) }),
    h('div', { class: 'what' }, h('div', { class: 'name' }, i.name), h('div', { class: 'path', title: i.path }, short(i.path)),
      i.warning && h('div', { class: 'why warn' }, i.warning), i.note && h('div', { class: 'why' }, i.note)),
    opt.keep && h('span', { class: 'keep' }, 'Suggested to keep'),
    reveal(i.path), h('span', { class: 'when' }, ago(i.modified)), h('span', { class: 'num size' }, size(i.size)));
}
function limited(key, list, make, step = 100) {
  const n = S.more[key] || step;
  return [list.slice(0, n).map(make), list.length > n && h('button', { onclick: () => { S.more[key] = n + step; draw(); } }, `Show ${Math.min(step, list.length - n)} more of ${list.length.toLocaleString()}`)];
}

// ---- Pages ----
const chevron = () => svg('M9 5l7 7-7 7', 'chev');
const seg = (n, total, colour, cls) => { const i = h('i', { class: cls, style: { flex: `${n / (total || 1)} 1 0` } }); i.style.setProperty('--c', `var(${colour})`); return i; };

function startPage() {
  const { total, free } = S.info.disk, held = sum(S.info.held, b => b.size);
  return h('div', { class: 'start' },
    h('h1', { class: 'amount' }, `${size(free)} free`),
    h('p', { class: 'dim', style: { fontSize: '16px' } }, `of ${size(total)} on this Mac`),
    h('div', { class: 'strip', role: 'img', 'aria-label': `${size(total - free)} in use` }, seg(total - free, total, '--used'), seg(free, total, '--fill')),
    S.jobs.junk ? progress('junk') : [
      h('p', { class: 'say' }, 'Rinse looks for files your apps can do without, such as caches and logs. You see everything it finds before anything is removed, and you can put it back for a week afterwards.'),
      held > 0 && h('p', { class: 'say' }, `${size(held)} you removed earlier is still taking up space. You can delete it for good under Recently removed.`),
      h('button', { class: 'primary big', onclick: () => scan('junk') }, 'Find files to remove')]);
}
function totalBlock() {
  const cats = S.data.junk.categories, l = pickedOn('clean'), all = sum(cats, c => sum(c.items, i => i.size)), n = sum(l, i => i.size);
  const parts = cats.flatMap(c => {
    const t = sum(c.items, i => i.size), on = sum(c.items.filter(i => S.picked.clean.has(i.id)), i => i.size);
    return [on > 0 && seg(on, all, '--' + c.id), t > on && seg(t - on, all, '--' + c.id, 'off')];
  });
  return [h('div', { class: 'sum' },
    h('div', {}, h('h1', { class: 'amount' }, size(n)), h('p', { class: 'dim' }, `ticked to remove, out of ${size(all)} found`)),
    h('div', { class: 'do' }, h('button', { onclick: () => scan('junk') }, 'Scan again'),
      h('button', { class: 'primary big', disabled: !l.length, onclick: () => confirmRemove(pickedOn('clean')) }, 'Remove'))),
  h('div', { class: 'strip', role: 'img', 'aria-label': 'What was found, by kind. Pale parts are not ticked.' }, parts)];
}
function drawTotal() { const t = $('total'); if (t) t.replaceChildren(...totalBlock()); }

function kindRow(c) {
  const open = S.open.has(c.id);
  const key = h('span', { class: 'key' });
  key.style.setProperty('--c', `var(--${c.id})`);
  return h('section', { class: 'kind' },
    h('div', { class: 'top' }, groupBox('clean', c.items, 'Tick everything in ' + c.title),
      h('button', { 'aria-expanded': String(open), onclick: () => { S.open[open ? 'delete' : 'add'](c.id); draw(); } },
        key, h('span', { class: 'label' }, h('b', {}, c.title), h('span', {}, c.about)), h('span', { class: 'num total' }, size(sum(c.items, i => i.size))), chevron())),
    open && h('div', { class: 'inside' }, limited('c-' + c.id, c.items, i => row('clean', i), 40)));
}

const views = {
  clean: () => {
    if (!S.data.junk || S.jobs.junk) return startPage();
    const cats = S.data.junk.categories;
    if (!cats.length) return [head('Nothing to clean up', 'No caches, logs or old installers worth removing were found.', h('button', { onclick: () => scan('junk') }, 'Scan again')), accessNotice()];
    return [h('div', { id: 'total', class: 'sticky' }, totalBlock()), accessNotice(), cats.map(kindRow)];
  },

  files: () => scanPage('files', 'Files', 'See what fills your home folder. Files kept only in iCloud are skipped, so scanning never downloads anything.',
    'Scan my home folder', d => {
      const waste = sum(d.duplicates, g => g.size * (g.items.length - 1));
      const tabs = { map: 'Disk map', large: `Large files, ${d.large.length.toLocaleString()}`, dups: `Duplicates, ${size(waste)}`, projects: `Old projects, ${d.projects.length}` };
      return [h('div', { class: 'seg', role: 'group', 'aria-label': 'View' }, Object.entries(tabs).map(([id, t]) =>
        h('button', { 'aria-pressed': String(S.tab === id), onclick: () => { S.tab = id; draw(); } }, t))), h('div', {}, fileTabs[S.tab](d))];
    }),

  apps: () => {
    const d = S.data.apps;
    if (!d || S.jobs.apps || !(d.apps.length || d.orphans.length)) return scanPage('apps', 'Apps', 'Uninstall an app together with the settings, caches and data it keeps elsewhere on your Mac.', 'List my apps', () => h('p', {}, 'No removable apps were found.'));
    const pick = id => () => { S.app = id; draw(); };
    const chosen = d.apps.find(a => a.id === S.app) || (S.app === 'left' && d.orphans.length ? 'left' : null), shown = chosen || d.apps[0] || 'left';
    return h('div', { class: 'split' + (chosen ? ' chosen' : '') },
      h('div', { class: 'list' },
        d.apps.map(a => h('button', { 'aria-current': String(shown === a), onclick: pick(a.id) }, appIcon(a), h('span', { class: 'what' }, a.name), h('span', { class: 'num' }, size(a.total)))),
        h('div', { class: 'left' }, d.orphans.length > 0 && h('button', { 'aria-current': String(shown === 'left'), onclick: pick('left') }, h('span', { class: 'what' }, 'Leftovers of removed apps'), h('span', { class: 'num' }, size(sum(d.orphans, i => i.size)))),
          h('button', { onclick: () => scan('apps') }, 'Scan again'))),
      h('div', { class: 'detail' }, h('button', { class: 'back', onclick: pick(null) }, 'Back to all apps'), shown === 'left' ? leftovers(d) : appDetail(shown)));
  },

  startup: () => scanPage('startup', 'Startup', 'Background programs that other companies’ software starts for you. Switch one off and it stops now and stays off, until you switch it on again.',
    'List startup items', d => [
      h('div', { class: 'notice' }, h('p', {}, 'Apps that open at login are managed by macOS itself.'), h('button', { onclick: () => api('settings/login', {}).catch(oops) }, 'Open Login Items')),
      d.length ? d.map(startupRow) : h('p', {}, 'No background programs from other companies were found.')]),

  health: () => [head('Health', 'How your Mac is doing right now, updated every five seconds.'), S.health ? healthBody(S.health) : h('p', {}, 'Reading…')],

  held: () => [head('Recently removed', 'Items wait here for seven days and still take up space. Put them back if something misbehaves, or delete them to get the space now.'),
    !S.info.held.length && h('p', {}, 'Nothing is waiting here.'),
    S.info.held.map(b => h('section', { class: 'set' },
      h('div', { class: 'item' }, h('div', {}, h('h2', {}, `${size(b.size)}, ${count(b.entries.length, 'item')}`),
        h('p', { class: 'dim' }, `Removed ${ago(b.at)}. Deleted for good after ${new Date(b.expires).toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'long' })}.`)),
      h('button', { onclick: () => purge(b) }, 'Delete now'), h('button', { class: 'primary', onclick: () => restore(b.id) }, 'Put back')),
      limited('h-' + b.id, b.entries, e => h('div', { class: 'row' }, h('div', { class: 'what' }, h('div', { class: 'name' }, e.name), h('div', { class: 'path', title: e.original }, short(e.original))), h('span', { class: 'num size' }, size(e.size))), 8)))],
};

const legendKey = (c, t) => { const e = h('span', {}, t); e.style.setProperty('--c', `var(${c})`); return e; };
const fileTabs = {
  map: () => {
    const m = S.map;
    if (!m) return h('p', {}, 'Drawing the map…');
    const parts = m.path ? m.path.split('/') : [];
    return [h('div', { class: 'crumbs' },
      ['Home', ...parts].map((p, i, a) => [i > 0 && h('span', { class: 'dim', 'aria-hidden': 'true' }, '/'),
        i === a.length - 1 ? h('b', {}, p) : h('button', { class: 'link', onclick: () => loadMap(parts.slice(0, i).join('/')) }, p)]),
      h('span', { class: 'num' }, `${size(m.size)} in ${count(m.files, 'file')}`)),
    treemap(m),
    h('div', { class: 'keys' }, legendKey('--folder', 'Folder, click to look inside'), legendKey('--file', 'File, click to show in Finder'), m.entries.some(e => e.kind === 'rest') && legendKey('--rest', 'Everything smaller'))];
  },
  large: d => [h('p', { class: 'say' }, 'Files of 50 MB or more, outside your Library and photo library.'),
    d.large.length ? limited('large', d.large, i => row('files', i)) : h('p', {}, 'No files that large were found.')],
  dups: d => [h('p', { class: 'say' }, 'Files of 1 MB or more with exactly the same contents. At least one copy is always kept. Copies made in Finder may already share space, so you can get back less than shown.'),
    d.duplicates.length ? [h('p', { style: { marginBottom: '20px' } }, h('button', { onclick: () => toggle('files', d.duplicates.flatMap(g => g.items.slice(1).map(i => i.id)), true) }, 'Tick every extra copy')),
      limited('dups', d.duplicates, g => h('section', { class: 'set' }, h('div', { class: 'top' }, h('h2', {}, g.items[0].name), h('span', { class: 'num dim' }, `${g.items.length} copies, ${size(g.size)} each`)), g.items.map((i, n) => row('files', i, { keep: n === 0 }))), 40)]
      : h('p', {}, 'No duplicates were found.')],
  projects: d => [h('p', { class: 'say' }, 'Downloaded packages and build output in projects you have not changed for 60 days. Your source code is not touched.'),
    d.projects.length ? limited('proj', d.projects, i => row('files', i)) : h('p', {}, 'No old project folders were found.')],
};

const appIcon = (a, big) => a.icon ? h('img', { class: 'icon' + (big ? ' large' : ''), src: a.icon, alt: '' }) : h('span', { class: 'icon' + (big ? ' large' : ''), 'aria-hidden': 'true' }, a.name[0]);
const leftovers = d => [head('Leftovers of removed apps', 'No app from the same maker is installed, and nothing here has changed for 90 days. Check the names before ticking: command-line tools and apps kept outside Applications can look like leftovers.'),
  h('label', { class: 'row' }, groupBox('apps', d.orphans, 'Tick all leftovers'), 'Tick all'), limited('orph', d.orphans, i => row('apps', i), 30)];

function appDetail(a) {
  a.pick = a.pick || new Set(a.extras.filter(x => x.selected).map(x => x.id));
  const chosen = () => a.extras.filter(x => a.pick.has(x.id));
  const facts = [a.version && 'Version ' + a.version, a.lastUsed && 'last opened ' + ago(a.lastUsed)].filter(Boolean).join(', ');
  const amount = h('p', { class: 'num dim' });
  const label = () => { amount.textContent = `Frees ${size(a.size + sum(chosen(), x => x.size))}`; };
  label();
  return [h('div', { class: 'who' }, appIcon(a, true), h('div', {}, h('h1', {}, a.name), facts && h('p', { class: 'dim' }, facts), amount),
    h('button', { class: 'primary big', disabled: a.running, onclick: () => confirmRemove([a, ...chosen()], 'Uninstall ' + a.name) }, 'Uninstall')),
  a.running && h('div', { class: 'notice' }, h('p', {}, `${a.name} is open. Quit it, then scan again.`), h('button', { onclick: () => scan('apps') }, 'Scan again')),
  h('h2', { style: { margin: '0 8px 6px' } }, 'What will be removed'),
  h('div', { class: 'row' }, h('input', { type: 'checkbox', checked: true, disabled: true, 'aria-label': 'The app itself' }), h('div', { class: 'what' }, h('div', { class: 'name' }, 'The app itself'), h('div', { class: 'path' }, short(a.path))), h('span', { class: 'num size' }, size(a.size))),
  a.extras.map(x => h('label', { class: 'row' },
    h('input', { type: 'checkbox', checked: a.pick.has(x.id), onchange: e => { a.pick[e.target.checked ? 'add' : 'delete'](x.id); label(); } }),
    h('div', { class: 'what' }, h('div', { class: 'name' }, placeName(x.path)), h('div', { class: 'path', title: x.path }, short(x.path)), x.warning && h('div', { class: 'why warn' }, x.warning)), reveal(x.path), h('span', { class: 'num size' }, size(x.size))))];
}
// Library folder names mean little to most people, so say what they hold.
function placeName(p) {
  const f = p.slice(S.info.home.length).split('/')[2];
  return { 'Application Support': 'App data', Caches: 'Cache', Containers: 'App data', 'Group Containers': 'Data shared between its apps', Preferences: 'Settings', 'Saved Application State': 'Open windows from last time', HTTPStorages: 'Web data', WebKit: 'Web data', Cookies: 'Cookies', Logs: 'Logs', LaunchAgents: 'Startup item', 'Application Scripts': 'Scripts' }[f] || f;
}

function startupRow(s) {
  const maker = s.signer === 'none' ? h('span', { class: 'warn' }, 'Not signed, so its maker cannot be confirmed.') : s.signer ? 'Made by ' + s.signer + '.' : '';
  return h('div', { class: 'item' }, h('div', {}, h('h2', {}, s.label),
    s.missing ? h('p', { class: 'warn' }, 'The app it belonged to is gone, so this no longer does anything.') : h('p', {}, maker),
    h('p', { class: 'dim' }, short(s.program || s.path))),
  s.canSet ? h('button', { class: 'switch', role: 'switch', 'aria-checked': String(s.enabled), 'aria-label': s.label, onclick: async e => {
    e.target.disabled = true;
    try { await api('startup', { id: s.id, on: !s.enabled }); toast(`${s.label} is ${s.enabled ? 'off' : 'on'}.`); await scan('startup'); } catch (x) { oops(x); draw(); }
  } }) : h('span', { class: 'dim' }, 'Needs an administrator'));
}

function healthBody(x) {
  const p = { 1: 'There is enough for everything that is open.', 2: 'Memory is getting short. Closing an app below would help.', 4: 'Your Mac is short of memory. Close one of the apps below.' }[x.pressure];
  const gauge = (name, share, text, note) => h('section', { class: 'gauge' }, h('h2', {}, name), h('p', {}, text),
    share !== null && h('div', { class: 'meter' }, h('i', { style: { width: Math.min(100, share * 100) + '%' } })), note && h('p', { class: 'dim' }, note));
  const up = Math.floor((Date.now() - new Date(x.boot)) / 864e5), busy = Math.min(1, x.load / (x.cores || 1));
  return [
    gauge('Disk', 1 - x.disk.free / (x.disk.total || 1), `${size(x.disk.free)} free of ${size(x.disk.total)}`, x.disk.free / x.disk.total < .1 && 'Less than a tenth is free. macOS needs room for updates and memory swap.'),
    x.memTotal > 0 && gauge('Memory', x.memUsed / x.memTotal, `${size(x.memUsed)} in use of ${Math.round(x.memTotal / 2 ** 30)} GB${x.swapUsed > 0 ? `, plus ${size(x.swapUsed)} swapped to disk` : ''}`, p),
    x.cores > 0 && gauge('Processor', busy, `${Math.round(busy * 100)}% busy over the last minute`),
    x.hasBattery && gauge('Battery', x.capacity ? x.capacity / 100 : null, `${x.capacity ? `Holds ${x.capacity}% of what it did when new, after ` : ''}${count(x.cycles, 'charge cycle')}`, x.capacity > 0 && x.capacity < 80 && 'Below 80%, Apple recommends service.'),
    new Date(x.boot).getFullYear() > 2000 && gauge('Last restart', null, up < 1 ? 'Today' : count(up, 'day') + ' ago', up > 30 && 'A restart clears many slowdowns.'),
    h('h2', { style: { marginTop: '28px' } }, 'Using the most memory'),
    h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'App'), h('th', { class: 'r' }, 'Processor'), h('th', { class: 'r' }, 'Memory'))),
      h('tbody', {}, x.procs.map(q => h('tr', {}, h('td', {}, q.name), h('td', { class: 'r num' }, q.cpu.toFixed(1) + '%'), h('td', { class: 'r num' }, size(q.mem)))))),
    h('p', { class: 'dim', style: { marginTop: '16px', maxWidth: '68ch' } }, 'Rinse has no “free up memory” button. macOS already gives idle memory to whichever app asks, and forcing it empty makes apps reload what they had.')];
}
async function pollHealth() {
  if (pollHealth.on) return;
  pollHealth.on = true;
  while (S.page === 'health') {
    try { S.health = await api('health'); if (S.page === 'health') { draw(); } } catch (e) { oops(e); }
    await new Promise(r => setTimeout(r, 5000));
  }
  pollHealth.on = false;
}

// ---- Map ----
async function loadMap(path) {
  try { S.map = await api('map?path=' + encodeURIComponent(path)); if (S.page === 'files') draw(); } catch (e) { oops(e); }
}
function squarify(list, x, y, w, ht) {
  const out = [], total = sum(list, e => e.size);
  let rest = list.map(e => ({ e, a: e.size / total * w * ht }));
  while (rest.length) {
    const side = Math.min(w, ht);
    let n = 1, best = Infinity, area = 0;
    for (let i = 1; i <= rest.length; i++) {
      const s = area + rest[i - 1].a, worst = Math.max(side * side * rest[0].a / (s * s), s * s / (side * side * rest[i - 1].a));
      if (worst > best) break;
      best = worst; n = i; area = s;
    }
    const strip = area / side;
    let at = 0;
    for (const r of rest.slice(0, n)) {
      const len = r.a / strip;
      out.push(w >= ht ? { e: r.e, x, y: y + at, w: strip, h: len } : { e: r.e, x: x + at, y, w: len, h: strip });
      at += len;
    }
    if (w >= ht) { x += strip; w -= strip; } else { y += strip; ht -= strip; }
    rest = rest.slice(n);
  }
  return out;
}
function treemap(m) {
  const list = m.entries.filter(e => e.size > 0).sort((a, b) => b.size - a.size), box = h('div', { class: 'map' });
  const W = Math.min(800, $('main').clientWidth - (innerWidth > 700 ? 60 : 36)), H = 430;
  if (!list.length) return h('p', {}, 'This folder is empty.');
  for (const r of squarify(list, 0, 0, W, H)) {
    const dir = r.e.kind === 'dir', path = (m.path ? m.path + '/' : '') + r.e.name;
    box.append(h('button', {
      class: r.e.kind,
      title: `${r.e.name}, ${size(r.e.size)}`, 'aria-label': `${r.e.name}, ${size(r.e.size)}`,
      style: { left: r.x / W * 100 + '%', top: r.y + 'px', width: r.w / W * 100 + '%', height: r.h + 'px', padding: r.w < 40 || r.h < 24 ? '0' : '' },
      onclick: () => dir ? loadMap(path) : r.e.kind === 'file' && api('reveal', { path }).catch(() => toast('Finder could not show that file.')),
    }, r.w > 54 && r.h > 24 && h('b', {}, r.e.name), r.w > 54 && r.h > 42 && h('span', { class: 'num' }, size(r.e.size))));
  }
  return box;
}

// ---- Removing ----
function confirmRemove(items, title) {
  const d = $('dialog'), final = items.filter(i => i.forever), rest = items.filter(i => !i.forever), total = sum(items, i => i.size);
  const radio = (v, on, name, text) => h('label', {}, h('input', { type: 'radio', name: 'how', value: v, checked: on }), h('div', {}, name, h('p', {}, text)));
  const button = h('button', { class: 'primary', onclick: async () => {
    const now = !!d.querySelector('input[value=now]:checked');
    button.disabled = true;
    try { finish(await api('remove', { ids: items.map(i => i.id), now }), items); d.close(); } catch (e) { d.close(); oops(e); refresh(); }
  } }, 'Remove');
  d.replaceChildren(h('h1', {}, title || `Remove ${count(items.length, 'item')}, ${size(total)}`),
    ...(rest.length ? [radio('hold', true, 'Keep for seven days', 'You can put everything back from Recently removed. The space is freed after the week, or whenever you choose.'),
      radio('now', false, 'Delete now', 'Frees the space straight away. This cannot be undone.')] : []),
    final.length ? h('p', { class: 'warn' }, `${count(final.length, 'item')} from the Trash will be deleted for good.`) : '',
    h('div', { class: 'do' }, h('button', { onclick: () => d.close() }, 'Cancel'), button));
  d.showModal();
}

function forget(ids) {
  const gone = new Set(ids), left = i => !gone.has(i.id), d = S.data;
  if (d.junk) d.junk.categories = d.junk.categories.map(c => ({ ...c, items: c.items.filter(left) })).filter(c => c.items.length);
  if (d.files) {
    d.files.large = d.files.large.filter(left); d.files.projects = d.files.projects.filter(left);
    d.files.duplicates = d.files.duplicates.map(g => ({ ...g, items: g.items.filter(left) })).filter(g => g.items.length > 1);
  }
  if (d.apps) { d.apps.apps = d.apps.apps.filter(left); d.apps.apps.forEach(a => { a.extras = a.extras.filter(left); }); d.apps.orphans = d.apps.orphans.filter(left); }
  Object.values(S.picked).forEach(s => ids.forEach(id => s.delete(id)));
}
async function refresh() { try { S.info = await api('state'); } catch (e) { oops(e); } draw(); }

async function finish(r, items) {
  forget(r.removed);
  await refresh();
  const said = [r.held && `${size(r.held)} is in Recently removed for seven days.`, r.freed && `${size(r.freed)} was deleted.`].filter(Boolean).join(' ') || 'Nothing was removed.';
  if (r.batch) toast(said, 'Undo', () => restore(r.batch)); else toast(said);
  if (r.failed.length) {
    const d = $('dialog');
    d.close();
    d.replaceChildren(h('h1', {}, `${count(r.failed.length, 'item')} could not be removed`),
      h('ul', {}, r.failed.map(f => h('li', {}, h('div', {}, f.name), h('div', { class: 'dim' }, f.reason)))),
      h('div', { class: 'do' }, h('button', { class: 'primary', onclick: () => d.close() }, 'Close')));
    d.showModal();
  }
}
async function restore(id) {
  try {
    const r = await api('restore', { id });
    // Old results no longer match the disk.
    S.data = { startup: S.data.startup }; Object.values(S.picked).forEach(s => s.clear());
    await refresh();
    toast(r.failed.length ? `${count(r.failed.length, 'item')} could not be put back and is still in Recently removed.` : `${count(r.removed.length, 'item')} put back.`);
  } catch (e) { oops(e); }
}
function purge(b) {
  const d = $('dialog');
  d.replaceChildren(h('h1', {}, `Delete ${size(b.size)} for good?`), h('p', {}, 'These items can no longer be put back.'),
    h('div', { class: 'do' }, h('button', { onclick: () => d.close() }, 'Cancel'), h('button', { class: 'primary', onclick: async () => {
      d.close();
      try { const r = await api('purge', { id: b.id }); await refresh(); toast(`${size(r.freed)} was deleted.`); } catch (e) { oops(e); refresh(); }
    } }, 'Delete now')));
  d.showModal();
}

let resizing;
addEventListener('resize', () => { clearTimeout(resizing); resizing = setTimeout(() => S.page === 'files' && S.tab === 'map' && S.map && draw(), 150); });
setInterval(() => api('state').then(i => { S.info = i; }).catch(() => {}), 60000);
refresh();
