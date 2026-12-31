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
  more: {}, map: null, openApp: null, health: null,
};
const short = p => S.info.home && p.startsWith(S.info.home) ? '~' + p.slice(S.info.home.length) : p;

const pages = {
  clean: { title: 'Clean up', job: 'junk' }, files: { title: 'Files', job: 'files' },
  apps: { title: 'Apps', job: 'apps' }, startup: { title: 'Startup items', job: 'startup' },
  health: { title: 'Health' }, held: { title: 'Held items' },
};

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
function drawLedger() {
  const { total, free } = S.info.disk, held = sum(S.info.held, b => b.size), pick = sum(pickedOn(S.page), i => i.size);
  const used = Math.max(0, total - free - held - pick);
  const w = n => ({ width: (total ? n / total * 100 : 0) + '%' });
  const key = (c, label, n) => h('span', { style: {}, class: 'num' }, label + ' ', h('b', {}, size(n)));
  const legend = h('div', { class: 'legend' }, key('', 'In use', used), pick > 0 && key('', 'Ticked to remove', pick), held > 0 && key('', 'Held for undo', held), key('', 'Free', free));
  const colours = ['--used', pick > 0 && '--accent', held > 0 && '--held', '--free'].filter(Boolean);
  [...legend.children].forEach((el, i) => el.style.setProperty('--c', `var(${colours[i]})`));
  $('ledger').replaceChildren(h('div', { class: 'bar' }, h('i', { class: 'used', style: w(used) }), h('i', { class: 'pick', style: w(pick) }), h('i', { class: 'held', style: w(held) })), legend);
}

function drawNav() {
  const found = {
    clean: S.data.junk && size(sum([...itemsOn('clean').values()], i => i.size)),
    apps: S.data.apps && String(S.data.apps.apps.length),
    startup: S.data.startup && String(S.data.startup.length),
    held: S.info.held.length ? size(sum(S.info.held, b => b.size)) : '',
  };
  $('nav').replaceChildren(...Object.entries(pages).map(([id, p]) =>
    h('button', { 'aria-current': S.page === id && 'page', onclick: () => go(id) }, p.title, h('span', { class: 'num' }, found[id] || ''))));
}

function drawAction() {
  const l = pickedOn(S.page);
  $('action').hidden = !l.length;
  $('action').replaceChildren(h('span', { class: 'num' }, `${count(l.length, 'item')} ticked, ${size(sum(l, i => i.size))}`),
    h('button', { class: 'primary', onclick: () => confirmRemove(l) }, 'Remove ticked items'));
}
const chrome = () => { drawLedger(); drawNav(); drawAction(); };

function draw() {
  chrome();
  $('main').replaceChildren(...[views[S.page]()].flat(Infinity).filter(Boolean));
}
function go(page) {
  S.page = page;
  draw();
  $('main').scrollTop = 0;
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
  if (kind === 'apps') { S.picked.apps = new Set(); S.openApp = null; }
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

function scanPage(kind, title, lead, button, body) {
  const busy = S.jobs[kind], data = S.data[kind];
  return [
    h('div', { class: 'head' }, h('div', {}, h('h1', {}, title), h('p', { class: 'lead' }, lead)),
      data && !busy && h('button', { onclick: () => scan(kind) }, 'Scan again')),
    busy ? progress(kind) : data ? body(data) : h('button', { class: 'primary', onclick: () => scan(kind) }, button),
  ];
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
  chrome();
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
const views = {
  clean: () => scanPage('junk', 'Clean up',
    'Finds files that apps can rebuild, tells you what each one is, and ticks only the ones that are safe to lose. Removed items are held for a week so you can put them back.',
    'Scan for files to clean', d => [accessNotice(),
      !d.categories.length && h('p', {}, 'Nothing worth removing was found.'),
      d.categories.map(c => h('section', { class: 'group' },
        h('div', { class: 'top' }, groupBox('clean', c.items, 'Tick everything in ' + c.title), h('h2', {}, c.title), h('span', { class: 'num' }, size(sum(c.items, i => i.size)))),
        h('p', { class: 'about' }, c.about), limited('c-' + c.id, c.items, i => row('clean', i), 12)))]),

  files: () => scanPage('files', 'Files',
    'Shows where the space in your home folder goes. Files that live only in iCloud are skipped, so scanning never downloads anything.',
    'Scan my home folder', d => {
      const waste = sum(d.duplicates, g => g.size * (g.items.length - 1));
      const tabs = { map: 'Disk map', large: `Large files (${d.large.length.toLocaleString()})`, dups: `Duplicates (${size(waste)})`, projects: `Old projects (${d.projects.length})` };
      return [h('div', { class: 'tabs', role: 'tablist' }, Object.entries(tabs).map(([id, t]) =>
        h('button', { role: 'tab', 'aria-selected': String(S.tab === id), onclick: () => { S.tab = id; draw(); } }, t))), h('div', {}, fileTabs[S.tab](d))];
    }),

  apps: () => scanPage('apps', 'Apps',
    'Uninstall an app together with the settings, caches and data it keeps elsewhere on your Mac. Apps that come with macOS are not listed.',
    'List my apps', d => [
      d.apps.map(appRow), !d.apps.length && h('p', {}, 'No removable apps were found.'),
      d.orphans.length > 0 && h('section', { class: 'group', style: { marginTop: '28px' } },
        h('div', { class: 'top' }, groupBox('apps', d.orphans, 'Tick all leftovers'), h('h2', {}, 'Left behind by apps you no longer have'), h('span', { class: 'num' }, size(sum(d.orphans, i => i.size)))),
        h('p', { class: 'about' }, 'No app from the same maker is installed, and nothing here has changed for 90 days. Check the names before ticking: command-line tools and apps kept outside the Applications folder can look like leftovers.'),
        limited('orph', d.orphans, i => row('apps', i), 30))]),

  startup: () => scanPage('startup', 'Startup items',
    'Background programs that third-party software starts for you. Turning one off stops it now and at the next login, and you can turn it on again here.',
    'List startup items', d => [
      h('div', { class: 'notice' }, h('p', {}, 'Apps that open at login are managed by macOS in System Settings.'), h('button', { onclick: () => api('settings/login', {}).catch(oops) }, 'Open Login Items')),
      d.length ? h('table', {}, h('thead', {}, h('tr', {}, ['Item', 'Made by', 'Runs for', ''].map(t => h('th', {}, t)))),
        h('tbody', {}, d.map(startupRow))) : h('p', {}, 'No third-party background items were found.')]),

  health: () => [h('h1', {}, 'Health'), h('p', { class: 'lead' }, 'How your Mac is doing right now.'), S.health ? healthBody(S.health) : h('p', {}, 'Reading…')],

  held: () => [h('h1', {}, 'Held items'),
    h('p', { class: 'lead' }, 'Removed items wait here for seven days and still take up space. Put them back if something misbehaves, or delete them now to get the space straight away.'),
    !S.info.held.length && h('p', {}, 'Nothing is being held.'),
    S.info.held.map(b => h('section', { class: 'group' },
      h('div', { class: 'top' }, h('h2', {}, `${count(b.entries.length, 'item')}, ${size(b.size)}`),
        h('button', { onclick: () => restore(b.id) }, 'Put back'), h('button', { onclick: () => purge(b) }, 'Delete now')),
      h('p', { class: 'dim' }, `Removed ${ago(b.at)}. Deleted automatically after ${new Date(b.expires).toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'long' })}.`),
      limited('h-' + b.id, b.entries, e => h('div', { class: 'row', style: { paddingLeft: '0' } }, h('div', { class: 'what' }, h('div', { class: 'name' }, e.name), h('div', { class: 'path', title: e.original }, short(e.original))), h('span', { class: 'num size' }, size(e.size))), 8)))],
};

const fileTabs = {
  map: () => {
    const m = S.map;
    if (!m) return h('p', {}, 'Drawing the map…');
    const parts = m.path ? m.path.split('/') : [];
    return [h('div', { class: 'crumbs' },
      ['Home', ...parts].map((p, i, a) => [i > 0 && h('span', { class: 'dim', 'aria-hidden': 'true' }, '/'),
        i === a.length - 1 ? h('span', {}, p) : h('button', { class: 'link', onclick: () => loadMap(parts.slice(0, i).join('/')) }, p)]),
      h('span', { class: 'num dim', style: { marginLeft: 'auto', fontWeight: '400' } }, `${size(m.size)} in ${count(m.files, 'file')}`)),
    treemap(m),
    h('p', { class: 'dim', style: { marginTop: '8px' } }, 'Click a folder to look inside it, or a file to show it in Finder.')];
  },
  large: d => [h('p', { class: 'lead' }, 'Files of 50 MB or more, outside your Library and photo library.'),
    d.large.length ? limited('large', d.large, i => row('files', i)) : h('p', {}, 'No files that large were found.')],
  dups: d => [h('p', { class: 'lead' }, 'Files of 1 MB or more whose contents match exactly. Rinse always keeps at least one copy in each set. Copies made with Finder on the same disk may already share space, so you can get back less than shown.'),
    d.duplicates.length ? [h('p', { style: { marginBottom: '14px' } }, h('button', { onclick: () => toggle('files', d.duplicates.flatMap(g => g.items.slice(1).map(i => i.id)), true) }, 'Tick every extra copy')),
      limited('dups', d.duplicates, g => h('section', { class: 'group' }, h('div', { class: 'top' }, h('h2', {}, g.items[0].name), h('span', { class: 'num' }, `${g.items.length} copies, ${size(g.size)} each`)), g.items.map((i, n) => row('files', i, { keep: n === 0 }))), 40)]
      : h('p', {}, 'No duplicates were found.')],
  projects: d => [h('p', { class: 'lead' }, 'Downloaded packages and build output in projects whose own files have not changed for 60 days. Your source code is not touched.'),
    d.projects.length ? limited('proj', d.projects, i => row('files', i)) : h('p', {}, 'No old project folders were found.')],
};

function appRow(a) {
  const open = S.openApp === a.id;
  const facts = [a.version && 'Version ' + a.version, a.lastUsed ? 'Last opened ' + ago(a.lastUsed) : '', a.running ? 'Open now' : ''].filter(Boolean).join(', ');
  const box = h('div', { class: 'app' },
    h('button', { 'aria-expanded': String(open), onclick: () => { S.openApp = open ? null : a.id; draw(); } },
      a.icon ? h('img', { src: a.icon, alt: '' }) : h('span', { class: 'noicon', 'aria-hidden': 'true' }, a.name[0]),
      h('span', { class: 'what' }, h('div', {}, a.name), h('div', { class: 'dim', style: { fontSize: '12.5px' } }, facts)),
      h('span', { class: 'num' }, size(a.total))));
  if (!open) return box;
  a.pick = a.pick || new Set(a.extras.filter(x => x.selected).map(x => x.id));
  const go = h('button', { class: 'primary', disabled: a.running, onclick: () => confirmRemove([a, ...a.extras.filter(x => a.pick.has(x.id))], 'Uninstall ' + a.name) });
  const label = () => { go.textContent = `Uninstall ${a.name} (${size(a.size + sum(a.extras.filter(x => a.pick.has(x.id)), x => x.size))})`; };
  label();
  box.append(h('div', { class: 'open' },
    h('div', { class: 'row' }, h('div', { class: 'what' }, 'The app itself', h('div', { class: 'path' }, short(a.path))), reveal(a.path), h('span', { class: 'num size' }, size(a.size))),
    a.extras.map(x => h('label', { class: 'row' },
      h('input', { type: 'checkbox', checked: a.pick.has(x.id), onchange: e => { a.pick[e.target.checked ? 'add' : 'delete'](x.id); label(); } }),
      h('div', { class: 'what' }, h('div', { class: 'path', title: x.path }, short(x.path)), x.warning && h('div', { class: 'why warn' }, x.warning)), reveal(x.path), h('span', { class: 'num size' }, size(x.size)))),
    h('div', { class: 'do' }, go, a.running && h('span', { class: 'warn' }, `Quit ${a.name} first, then scan again.`))));
  return box;
}

function startupRow(s) {
  const maker = s.missing ? h('span', { class: 'warn' }, 'Program is missing') : s.signer === 'none' ? h('span', { class: 'warn' }, 'Unsigned') : s.signer || 'Unknown';
  return h('tr', {}, h('td', {}, h('div', {}, s.label), h('div', { class: 'dim', style: { fontSize: '12px' } }, short(s.program || s.path)),
    s.missing && h('div', { class: 'dim', style: { fontSize: '12.5px' } }, 'The app it belonged to is gone, so this does nothing useful.')),
  h('td', {}, maker), h('td', {}, { you: 'You', everyone: 'All users', system: 'The system' }[s.scope]),
  h('td', { class: 'r' }, s.canSet ? h('button', { onclick: async e => {
    e.target.disabled = true;
    try { await api('startup', { id: s.id, on: !s.enabled }); toast(`${s.label} is ${s.enabled ? 'off' : 'on'}.`); await scan('startup'); } catch (x) { oops(x); draw(); }
  } }, s.enabled ? 'Turn off' : 'Turn on') : h('span', { class: 'dim' }, s.enabled ? 'Needs an administrator' : 'Off')));
}

function healthBody(x) {
  const p = { 1: ['Normal', 'Your Mac has enough memory for what is open.'], 2: ['Under pressure', 'Closing one of the apps below would help.'], 4: ['Critical', 'Your Mac is short of memory. Close one of the apps below.'] }[x.pressure];
  const fact = (k, v, note) => [h('dt', {}, k), h('dd', {}, v, note && h('p', {}, note))];
  const up = Math.floor((Date.now() - new Date(x.boot)) / 864e5);
  return [h('dl', { class: 'facts' },
    fact('Disk', `${size(x.disk.free)} free of ${size(x.disk.total)}`, x.disk.free / x.disk.total < .1 && 'Less than a tenth is free. macOS needs room for updates and memory swap.'),
    x.memTotal > 0 && fact('Memory', `${p ? p[0] + ', ' : ''}${size(x.memUsed)} in use of ${Math.round(x.memTotal / 2 ** 30)} GB`, p && p[1]),
    x.swapUsed > 0 && fact('Swap', size(x.swapUsed)),
    x.cores > 0 && fact('Processor', `${Math.min(100, Math.round(x.load / x.cores * 100))}% busy over the last minute`),
    x.hasBattery && fact('Battery', `${x.capacity ? x.capacity + '% of its original capacity, ' : ''}${count(x.cycles, 'charge cycle')}`, x.capacity > 0 && x.capacity < 80 && 'Below 80%, Apple recommends service.'),
    new Date(x.boot).getFullYear() > 2000 && fact('Running since', up < 1 ? 'today' : count(up, 'day') + ' ago', up > 30 && 'A restart clears many slowdowns.')),
  h('h2', {}, 'Using the most memory'),
  h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'App'), h('th', { class: 'r' }, 'Processor'), h('th', { class: 'r' }, 'Memory'))),
    h('tbody', {}, x.procs.map(q => h('tr', {}, h('td', {}, q.name), h('td', { class: 'r num' }, q.cpu.toFixed(1) + '%'), h('td', { class: 'r num' }, size(q.mem)))))),
  h('p', { class: 'dim', style: { marginTop: '16px', maxWidth: '68ch' } }, 'Rinse has no “free up memory” button. macOS already gives idle memory to whichever app asks, and forcing it empty makes apps reload what they had.')];
}
async function pollHealth() {
  if (pollHealth.on) return;
  pollHealth.on = true;
  while (S.page === 'health') {
    try { S.health = await api('health'); if (S.page === 'health') { const y = $('main').scrollTop; draw(); $('main').scrollTop = y; } } catch (e) { oops(e); }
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
  const W = Math.min(940, $('main').clientWidth - (innerWidth > 700 ? 56 : 32)), H = innerWidth > 700 ? 440 : 380;
  if (!list.length) return h('p', {}, 'This folder is empty.');
  for (const r of squarify(list, 0, 0, W, H)) {
    const share = r.e.size / m.size, dir = r.e.kind === 'dir', path = (m.path ? m.path + '/' : '') + r.e.name;
    const shade = r.e.kind === 'rest' ? 4 : share > .2 ? 1 : share > .06 ? 2 : 3;
    box.append(h('button', {
      title: `${r.e.name}, ${size(r.e.size)}`, 'aria-label': `${r.e.name}, ${size(r.e.size)}`,
      style: { left: r.x / W * 100 + '%', top: r.y + 'px', width: r.w / W * 100 + '%', height: r.h + 'px', background: `var(--m${shade})`, padding: r.w < 40 || r.h < 24 ? '0' : '' },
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
    ...(rest.length ? [radio('hold', true, 'Hold for seven days', 'You can put everything back. The space is freed when the week is up, or sooner if you say so.'),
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
  const said = [r.held && `${size(r.held)} is held for seven days.`, r.freed && `${size(r.freed)} was deleted.`].filter(Boolean).join(' ') || 'Nothing was removed.';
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
    toast(r.failed.length ? `${count(r.failed.length, 'item')} could not be put back and is still held.` : `${count(r.removed.length, 'item')} put back.`);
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
setInterval(() => api('state').then(i => { S.info = i; drawLedger(); }).catch(() => {}), 60000);
refresh();
