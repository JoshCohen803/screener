(function () {
'use strict';
const $ = s => document.querySelector(s);
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const store = {
  get(k, d) { try { const v = localStorage.getItem(k); return v === null ? d : JSON.parse(v); } catch (e) { return d; } },
  set(k, v) { try { localStorage.setItem(k, JSON.stringify(v)); } catch (e) {} }
};

{ const st0 = store.get('ps-style', ''); if (st0 === 'studio' || st0 === 'tiles' || st0 === 'desk') document.documentElement.dataset.style = st0; }

/* ---------------- state ---------------- */
const PANELS = { lines: 'Lines', devices: 'Devices', details: 'Call Details', chat: 'Chat', log: 'Call Log', directory: 'Saved Callers', clock: 'Clock' };
const DESK_LAYOUT = { zones: { L1: { tabs: ['lines'], active: 'lines' }, L2: { tabs: ['devices'], active: 'devices' }, R1: { tabs: ['details', 'log', 'directory'], active: 'details' }, R2: { tabs: ['chat', 'clock'], active: 'chat' } }, colL: 72, rowL: 76, rowR: 54, locked: false };
const DOCKED_LAYOUT = { zones: { L1: { tabs: ['lines'], active: 'lines' }, L2: { tabs: ['devices'], active: 'devices' }, R1: { tabs: ['details'], active: 'details' }, R2: { tabs: ['chat', 'log', 'directory', 'clock'], active: 'chat' } }, colL: 42, rowL: 64, rowR: 62, locked: true };
const DEFAULT_LAYOUT = { zones: { L1: { tabs: ['lines'], active: 'lines' }, L2: { tabs: ['devices'], active: 'devices' }, R1: { tabs: ['details'], active: 'details' }, R2: { tabs: ['chat', 'log', 'directory', 'clock'], active: 'chat' } }, colL: 42, rowL: 64, rowR: 62, locked: false };
const S = {
  snap: null, offset: 0, session: null,
  dev: store.get('ps-dev', 'handset'),
  sel: 0, dropArmed: false, seenAlert: 0, firstSnap: true, chat: [], chatUnread: 0,
  layout: fixLayout(store.get('ps-layout', null))
};
function fixLayout(l) {
  if (!l || !l.zones) return JSON.parse(JSON.stringify(DEFAULT_LAYOUT));
  const seen = new Set();
  for (const z of ['L1', 'L2', 'R1', 'R2']) {
    l.zones[z] = l.zones[z] || { tabs: [], active: null };
    l.zones[z].tabs = l.zones[z].tabs.filter(p => PANELS[p] && !seen.has(p) && seen.add(p));
  }
  for (const p of Object.keys(PANELS)) if (!seen.has(p)) l.zones.R2.tabs.push(p);
  return l;
}
const serverNow = () => Date.now() + S.offset;
const devName = { handset: 'Handset', device1: 'Device 1' };

/* ---------------- server calls ---------------- */
async function api(path, body) {
  const opt = body === undefined ? {} : { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-PS': '1' }, body: JSON.stringify(body) };
  let r;
  try { r = await fetch(path, opt); } catch (e) { throw new Error('Can\'t reach Screener.'); }
  let data = {};
  try { data = await r.json(); } catch (e) {}
  if (r.status === 401 && path.indexOf('/api/admin/') !== 0) { checkSession(); }
  if (!r.ok) throw new Error(data.error || ('Error ' + r.status));
  return data;
}
async function act(path, body, okMsg) {
  try { await api(path, body); if (okMsg) toast(okMsg); return true; } catch (e) { toast(e.message, true); return false; }
}

let tt;
/* a message that stays until someone closes it (for example, why an outgoing call failed) */
function note(m) {
  let box = $('#notes');
  if (!box) { box = document.createElement('div'); box.id = 'notes'; box.className = 'failnotes'; box.setAttribute('role', 'alert'); document.body.appendChild(box); }
  const n = document.createElement('div'); n.className = 'failnote';
  n.innerHTML = `<span></span><button class="failnote-x" title="Close" aria-label="Close message">×</button>`;
  n.firstChild.textContent = m;
  n.querySelector('button').onclick = () => n.remove();
  box.appendChild(n);
  while (box.children.length > 4) box.firstChild.remove();
}
const FAIL_SHOW_MS = 10 * 60 * 1000; // a failed call's note stays on its line this long
const failedNow = l => l.state === 'idle' && l.failed && serverNow() - l.failedAt < FAIL_SHOW_MS;
function toast(m, bad) {
  const t = $('#toast'); t.textContent = m; t.hidden = false; t.style.background = bad ? 'var(--ban)' : ''; t.style.color = bad ? '#fff' : '';
  clearTimeout(tt); tt = setTimeout(() => t.hidden = true, bad ? 5000 : 2600);
}

/* ---------------- session / login ---------------- */
async function checkSession() {
  try { S.session = await api('/api/session'); } catch (e) { setTimeout(checkSession, 3000); return; }
  applyAccent(S.session.accent || ''); applyStyle(S.session.style || ''); applyLogo(S.session.logoVer || 0);
  renderUserPill(); applyDock();
  if (S.session.setup) { stopLive(); if (!$('#setupForm')) showSetup(); return; }
  if (!S.session.screenOK) { stopLive(); if (!$('#loginForm')) showLogin(); return; }
  $('#loginHost').innerHTML = '';
  connect();
}
/* ---- docked mode: the window keeper on this PC docks the window to the top of the screen ---- */
const DOCK_SIZES = [['small', 'Small'], ['medium', 'Medium'], ['large', 'Large']];
function applyDock() {
  const ss = S.session || {};
  const b = $('#tb-dock');
  // Always shown on this PC. Docking itself needs the window opened from the Screener shortcut.
  b.hidden = !(ss.local && ss.screenOK);
  b.classList.toggle('on', !!ss.dock);
  b.classList.toggle('off', !ss.dockable);
  b.title = !ss.dockable ? 'Docking isn\'t ready in this window (click for how to fix)'
    : ss.dock ? 'Docked to the top of the screen (click to undock or change size)' : 'Dock to the top of the screen';
  // Compact view only in the docked (short) window, not in other browser windows on this PC.
  const compact = !!(ss.local && ss.dock && ss.screenOK) && window.innerHeight < 480;
  if (compact === !!S.compact) return;
  if (compact) { S.layoutBeforeDock = S.layout; S.compact = true; S.layout = JSON.parse(JSON.stringify(DOCKED_LAYOUT)); }
  else { S.compact = false; S.layout = S.layoutBeforeDock || fixLayout(store.get('ps-layout', null)); S.layoutBeforeDock = null; }
  document.documentElement.classList.toggle('compact', compact);
  renderDock();
}
async function setDock(d) {
  try { const r = await api('/api/dock', { dock: d }); S.session.dock = r.dock; applyDock(); toast(d ? 'Docked to the top of the screen' : 'Undocked'); } catch (e) { toast(e.message, true); }
}
function openDockMenu() {
  const cur = (S.session || {}).dock || '';
  if (!(S.session || {}).dockable) {
    openMenu($('#tb-dock'), [
      { label: 'Docking isn\'t ready in this window. To fix: close every Screener window, then open Screener from the desktop shortcut.' },
      ...(cur ? ['-', { label: 'Undock', run: () => setDock('') }] : [])
    ]);
    return;
  }
  openMenu($('#tb-dock'), [
    ...DOCK_SIZES.map(([k, nm]) => ({ label: (cur === k ? '✓ ' : '') + (cur ? 'Size: ' : 'Dock to top: ') + nm, run: () => setDock(k) })),
    ...(cur ? ['-', { label: 'Undock', run: () => setDock('') }] : [])
  ]);
}
async function pollDock() {
  const ss = S.session;
  if (ss && ss.local && ss.screenOK) {
    try { const r = await api('/api/dock'); ss.dock = r.dock; ss.dockable = r.dockable; applyDock(); } catch (e) {}
  }
}
setInterval(pollDock, 4000);
window.addEventListener('resize', () => applyDock());

function renderUserPill() {
  const ss = S.session || {}, pill = $('#userPill');
  pill.hidden = !ss.user;
  if (ss.user) pill.textContent = ss.user + ' · ' + roleName(ss.role);
}
function roleName(r) { return r === 'admin' ? 'Admin' : r === 'host' ? 'Host' : 'Screener'; }
function showLogin() {
  const last = store.get('ps-user', '');
  const lv = (S.session && S.session.logoVer) || 0;
  $('#loginHost').innerHTML = `<div class="login"><form class="card" id="loginForm">${lv ? `<img class="login-logo" src="${logoURL(lv)}" alt="Station logo" onerror="this.remove()">` : ''}<h1><img src="icon.svg" alt="" class="lmark">Screener</h1>
    <div class="field"><label for="luser">Username</label><input type="text" id="luser" autocomplete="username" autocapitalize="off" spellcheck="false" value="${esc(last)}"></div>
    <div class="field"><label for="lpw">Password</label><input type="password" id="lpw" autocomplete="current-password"></div>
    <div class="err-text" id="lerr" role="alert"></div><button class="btn primary">Sign in</button>
    <p class="small muted" style="margin:0">Ask the Admin for a login. Forgot your password? The Admin can set a new one in Tools &gt; Admin &gt; Users.</p></form></div>`;
  (last ? $('#lpw') : $('#luser')).focus();
  $('#loginForm').onsubmit = async e => {
    e.preventDefault();
    const user = $('#luser').value.trim();
    if (!user) { $('#lerr').textContent = 'Type your username.'; return; }
    try { await api('/api/login', { user, password: $('#lpw').value }); store.set('ps-user', user); checkSession(); } catch (err) { $('#lerr').textContent = err.message; $('#lpw').value = ''; $('#lpw').focus(); }
  };
}
function showSetup() {
  const local = S.session && S.session.local;
  $('#loginHost').innerHTML = `<div class="login"><form class="card" id="setupForm"><h1><img src="icon.svg" alt="" class="lmark">Set up Screener</h1>
    ${local ? `<p class="small" style="margin:0">Choose the password for the built-in <b>admin</b> login. You'll use it to add everyone else's logins (Tools &gt; Admin &gt; Users).</p>
    <div class="field"><label>Username</label><input type="text" value="admin" disabled></div>
    <div class="field"><label for="sp1">Password</label><input type="password" id="sp1" autocomplete="new-password"></div>
    <div class="field"><label for="sp2">Type it again</label><input type="password" id="sp2" autocomplete="new-password"></div>
    <div class="err-text" id="serr" role="alert"></div><button class="btn primary">Save and sign in</button>`
    : '<p style="margin:0">Screener isn\'t set up yet. Open Screener on the Screener PC itself to set the admin password.</p>'}</form></div>`;
  if (!local) return;
  $('#sp1').focus();
  $('#setupForm').onsubmit = async e => {
    e.preventDefault();
    if ($('#sp1').value !== $('#sp2').value) { $('#serr').textContent = 'The two passwords don\'t match.'; return; }
    try { await api('/api/admin/setup', { password: $('#sp1').value }); store.set('ps-user', 'admin'); checkSession(); } catch (err) { $('#serr').textContent = err.message; }
  };
}
function stopLive() { if (es) { es.close(); es = null; } lastMsg = 0; }
async function signOut() { await api('/api/logout', {}).catch(() => {}); location.reload(); }
$('#userPill').onclick = () => openMenu($('#userPill'), [
  { label: (S.session.user || '') + ' (' + roleName(S.session.role) + ')', disabled: true },
  '-',
  { label: 'Change my password...', run: () => openMyPassword() },
  { label: 'Sign out', run: () => signOut() }
]);

/* ---------------- live updates ---------------- */
let es = null, esTimer = null, lastMsg = 0;
function connect() {
  if (es) es.close();
  api('/api/chat').then(list => { S.chat = list || []; PR.chat && PR.chat(); }).catch(() => {});
  loadDir().then(() => renderPanels());
  es = new EventSource('/api/events');
  es.onmessage = ev => {
    lastMsg = Date.now();
    const snap = JSON.parse(ev.data);
    S.offset = snap.now - Date.now();
    // Heartbeats repeat the last snapshot with a new clock: nothing to redraw.
    const key = ev.data.replace(/"now":\d+,?/, '');
    if (!S.disconnected && key === S.snapKey) return;
    S.snapKey = key;
    S.snap = snap;
    applyAccent(snap.accent || ''); applyStyle(snap.style || ''); applyLogo(snap.logoVer || 0);
    S.disconnected = false;
    for (const a of snap.alerts || []) {
      if (a.id > S.seenAlert) { if (!S.firstSnap) (a.sticky ? note : toast)(a.text, true); S.seenAlert = a.id; }
    }
    S.firstSnap = false;
    render();
  };
  es.addEventListener('chat', ev => { addChat(JSON.parse(ev.data), true); });
  es.onerror = () => {
    S.disconnected = true; renderBanners();
    es.close();
    clearTimeout(esTimer); esTimer = setTimeout(checkSession, 2000);
  };
}
setInterval(() => { if (es && lastMsg && Date.now() - lastMsg > 45000) { S.disconnected = true; renderBanners(); connect(); } }, 10000);

/* ---------------- rendering ---------------- */
// Replaces an element's contents only when the HTML is different. Rebuilding
// unchanged lists makes the browser redo layout and restarts the ring flash.
function setHTML(el, html) {
  if (el._html === html) return false;
  el.innerHTML = html; el._html = html;
  return true;
}
function fmt(ms) {
  if (!ms) return '';
  const s = Math.max(0, Math.floor((serverNow() - ms) / 1000));
  const h = Math.floor(s / 3600), m = Math.floor(s % 3600 / 60), sec = s % 60;
  return (h ? h + ':' + String(m).padStart(2, '0') : m) + ':' + String(sec).padStart(2, '0');
}
function stateText(l) {
  if (l.state === 'idle') return l.notSetUp ? 'Not set up' : (l.closed ? 'Closed' : (failedNow(l) ? 'Call failed' : ''));
  return { ringing: 'Ringing', dialing: 'Dialing', held: 'Held', connected: 'Connected · ' + (devName[l.device] || '') }[l.state] || l.state;
}
function lineCls(l) {
  if (l.state === 'connected') return l.device === 'device1' ? 'live' : 'hs';
  if (l.state === 'ringing') return 'ring';
  if (l.state === 'held') return 'hold';
  if (l.state === 'dialing') return 'dialing';
  return 'idle' + (l.notSetUp ? ' closed' : (l.closed ? ' uclosed' : (failedNow(l) ? ' failed' : '')));
}
const L = n => (S.snap && S.snap.lines || []).find(l => l.n === n);

function render() {
  renderToolbar();
  renderBanners();
  renderPanels();
}
function renderToolbar() {
  const s = S.snap; if (!s) return;
  const chip = $('#sipChip');
  chip.textContent = s.sipSummary || 'SIP';
  chip.classList.toggle('ok', !!s.sipOk);
  chip.classList.toggle('bad', !s.sipOk && !s.phonesOff);
  renderUserPill();
  renderLinesBadge();
}
function renderBanners() {
  const s = S.snap; const b = [];
  if (S.disconnected) b.push(['err', 'Lost contact with Screener. Reconnecting...']);
  if (s) {
    if (s.phonesOff) b.push(['info', 'Phones off']);
    else if (s.engineState !== 'running') b.push([s.engineState === 'starting' ? 'info' : 'warn', s.engineDetail || ('Phone system: ' + s.engineState)]);
  }
  setHTML($('#banners'), b.map(([k, t]) => `<div class="banner ${k} wrap">${esc(t)}</div>`).join(''));
}

/* ---- dock ---- */
function zoneOf(p) { return Object.keys(S.layout.zones).find(z => S.layout.zones[z].tabs.includes(p)); }
function saveLayout() { if (!S.compact) store.set('ps-layout', S.layout); }
function applySplits() {
  const d = $('#dock');
  d.style.setProperty('--colL', S.layout.colL + '%');
  d.style.setProperty('--rowL', S.layout.rowL + '%');
  d.style.setProperty('--rowR', S.layout.rowR + '%');
  d.classList.toggle('locked', !!S.layout.locked);
}
function renderDock() {
  applySplits();
  for (const [z, zs] of Object.entries(S.layout.zones)) {
    const el = $('#z-' + z);
    if (!zs.tabs.includes(zs.active)) zs.active = zs.tabs[0] || null;
    el.innerHTML = `<div class="ztabs" role="tablist">${zs.tabs.map(p => `<div class="zt" role="tab" tabindex="0" data-ptab="${p}" aria-selected="${zs.active === p}"><span class="grip" aria-hidden="true">⋮⋮</span><span>${PANELS[p]}</span></div>`).join('')}</div>
      <div class="zbody">${zs.active ? `<div class="pb" id="p-${zs.active}"></div>` : '<div class="zempty">Drag a panel tab here</div>'}</div>`;
  }
  document.querySelectorAll('[data-ptab]').forEach(t => {
    t.addEventListener('pointerdown', e => startTabDrag(e, t.dataset.ptab));
    t.addEventListener('keydown', e => { if (e.key === 'Enter' || e.key === ' ') activate(t.dataset.ptab); });
  });
  S.detailsKey = null;
  renderPanels();
}
function activate(p) { S.layout.zones[zoneOf(p)].active = p; saveLayout(); renderDock(); }
function renderPanels() {
  for (const zs of Object.values(S.layout.zones)) if (zs.active && PR[zs.active]) PR[zs.active]();
}
function startTabDrag(e, p) {
  const sx = e.clientX, sy = e.clientY; let ghost = null, over = null;
  const move = ev => {
    if (S.layout.locked) return;
    if (!ghost && Math.hypot(ev.clientX - sx, ev.clientY - sy) < 8) return;
    if (!ghost) { ghost = document.createElement('div'); ghost.className = 'ghost'; ghost.textContent = 'Move ' + PANELS[p]; document.body.appendChild(ghost); }
    ghost.style.left = ev.clientX + 'px'; ghost.style.top = ev.clientY + 'px';
    const z = document.elementFromPoint(ev.clientX, ev.clientY)?.closest('.zone');
    document.querySelectorAll('.zone').forEach(x => x.classList.toggle('drop-target', x === z)); over = z;
  };
  const up = () => {
    window.removeEventListener('pointermove', move); window.removeEventListener('pointerup', up);
    document.querySelectorAll('.zone').forEach(x => x.classList.remove('drop-target'));
    if (!ghost) { activate(p); return; }
    ghost.remove();
    if (over) {
      const to = over.id.slice(2), from = zoneOf(p);
      if (to !== from) { S.layout.zones[from].tabs = S.layout.zones[from].tabs.filter(x => x !== p); S.layout.zones[to].tabs.push(p); }
      S.layout.zones[to].active = p; saveLayout(); renderDock();
    }
  };
  window.addEventListener('pointermove', move); window.addEventListener('pointerup', up);
}
document.querySelectorAll('[data-split]').forEach(sp => sp.addEventListener('pointerdown', e => {
  if (S.layout.locked) return;
  e.preventDefault(); sp.classList.add('active'); const dock = $('#dock'); const key = sp.dataset.split;
  const col = key === 'colL' ? null : sp.parentElement;
  const move = ev => {
    if (key === 'colL') { const r = dock.getBoundingClientRect(); S.layout.colL = Math.min(75, Math.max(22, (ev.clientX - r.left) / r.width * 100)); }
    else { const r = col.getBoundingClientRect(); S.layout[key] = Math.min(85, Math.max(15, (ev.clientY - r.top) / r.height * 100)); }
    applySplits();
  };
  const up = () => { sp.classList.remove('active'); saveLayout(); window.removeEventListener('pointermove', move); window.removeEventListener('pointerup', up); };
  window.addEventListener('pointermove', move); window.addEventListener('pointerup', up);
}));

/* ---- panels ---- */
const PR = {};
PR.lines = () => {
  const p = $('#p-lines'); if (!p || !S.snap) return;
  const lines = S.snap.lines || [];
  if (!lines.length) { setHTML(p, '<div class="zempty">No lines</div>'); return; }
  const changed = setHTML(p, `<div class="lines" style="--rows:${Math.ceil(lines.length / 2)}">${lines.map(l => {
    const mid = l.state === 'idle'
      ? `<span class="lbl ${l.closed ? 'muted' : ''}">${esc(l.label)}</span>`
      : `<span class="who">${l.queue ? `<span class="qtag">NEXT ${l.queue}</span>` : ''}${esc(l.name || l.label)}${l.test ? '<span class="tag">TEST</span>' : ''}${flagTag(l.flag)}${l.calls ? `<span class="ctag" title="Earlier calls from this number">${ordinal(l.calls + 1)} call</span>` : ''}</span><span class="sub">${esc(l.location || l.point || '')}</span><span class="loc">${esc(l.location || '')}</span><span class="cmt">${esc(l.point || '')}</span>`;
    const icons = lineIcons() ? `<span class="ldev">${[['handset', icoHs, 'Handset'], ['device1', icoBoard, 'Device 1']].filter(([d]) => d !== 'device1' || !S.session || S.session.device1 !== false).map(([d, ico, nm]) => (l.state === 'ringing' || l.state === 'held' || l.state === 'connected') ? `<span class="ldv ${l.state === 'connected' && l.device === d ? 'on' : ''}" role="button" tabindex="0" data-mv="${l.n}:${d}" title="${l.state === 'connected' && l.device === d ? 'Hold' : 'Put on ' + nm}" aria-label="Line ${l.n}: ${nm}">${ico}</span>` : `<span class="ldv off" aria-hidden="true" title="${nm} (when this line has a call)">${ico}</span>`).join('')}</span>` : '';
    return `<button class="lb ${lineCls(l)} ${S.sel === l.n ? 'sel' : ''} ${lineIcons() ? 'withdev' : ''}" id="line-${l.n}" data-line="${l.n}" aria-label="Line ${l.n} ${esc(l.label)} ${esc(stateText(l))}"${failedNow(l) ? ` title="Call to ${esc(l.failedNumber)} failed: ${esc(l.failed)}"` : ''}>
      <span class="n">${l.n}</span><span class="mid">${mid}</span>${icons}
      <span class="info"><span class="r1"><span>${esc(stateText(l))}</span><span class="mono tm"></span></span><span class="r2">${esc(failedNow(l) ? l.failedNumber : l.number)}</span></span>
    </button>`;
  }).join('')}</div>`);
  updateTimers();
  if (!changed) return;
  p.querySelectorAll('[data-mv]').forEach(x => {
    const go = e => { e.stopPropagation(); e.preventDefault(); if (S.dropArmed) return; const [n, d] = x.dataset.mv.split(':'); S.sel = +n; act('/api/line/click', { n: +n, device: d, move: true }); };
    x.onclick = go; x.onkeydown = e => { if (e.key === 'Enter' || e.key === ' ') go(e); };
  });
  p.querySelectorAll('[data-line]').forEach(b => {
    b.onclick = () => clickLine(+b.dataset.line);
    b.oncontextmenu = e => { e.preventDefault(); lineMenu(+b.dataset.line, e); };
  });
};
const icoHold = '<svg viewBox="0 0 24 24"><rect x="6" y="5" width="4" height="14" rx="1"/><rect x="14" y="5" width="4" height="14" rx="1"/></svg>';
const icoX = '<svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6L6 18"/></svg>';
const icoHs = '<svg viewBox="0 0 24 24"><path d="M4 14v-2a8 8 0 0 1 16 0v2"/><rect x="3" y="14" width="4" height="6" rx="1.5"/><rect x="17" y="14" width="4" height="6" rx="1.5"/></svg>';
const icoBoard = '<svg viewBox="0 0 24 24"><path d="M6 3v18M12 3v18M18 3v18"/><rect x="4" y="13" width="4" height="3" rx=".5"/><rect x="10" y="6" width="4" height="3" rx=".5"/><rect x="16" y="10" width="4" height="3" rx=".5"/></svg>';
PR.devices = () => {
  const p = $('#p-devices'); if (!p || !S.snap) return;
  const changed = setHTML(p, `<div class="devices">${(S.snap.devices || []).map(d => {
    const ons = (d.lines || []).map(n => L(n)).filter(Boolean);
    const on = ons[0];
    const busy = on ? (d.id === 'device1' ? 'busy-live' : 'busy-hs') : '';
    const sub = on ? ons.map(o => 'Line ' + o.n + ': ' + esc(o.name || o.number)).join('<br>') : `<span class="dot ${d.ok ? 'ok' : ''}"></span>${esc(d.status)}`;
    const noD1 = d.id === 'device1' && S.session && S.session.device1 === false;
    const act2 = `<span class="dvact"><button type="button" class="dva" data-dhold="${d.id}" ${on && !noD1 ? '' : 'disabled'} title="Put ${esc(d.name)} callers on hold">${icoHold}<span>Hold</span></button><button type="button" class="dva" data-ddrop="${d.id}" ${on && !noD1 ? '' : 'disabled'} title="Drop ${esc(d.name)} callers">${icoX}<span>Drop</span></button></span>`;
    return `<div class="dvw"><button class="dv ${busy} ${S.dev === d.id ? 'selected' : ''}" data-dev="${d.id}" aria-pressed="${S.dev === d.id}">
      <span class="ico">${d.id === 'handset' ? icoHs : icoBoard}</span>
      <span class="body"><span class="t">${esc(d.name)}</span><span class="s">${sub}</span></span>
      <span class="pick">${S.dev === d.id ? '● Active' : ''}</span></button>${act2}</div>`;
  }).join('')}</div>`);
  if (!changed) return;
  p.querySelectorAll('[data-dev]').forEach(b => b.onclick = () => selectDev(b.dataset.dev));
  p.querySelectorAll('[data-dhold]').forEach(b => b.onclick = () => {
    const d = (S.snap.devices || []).find(x => x.id === b.dataset.dhold); if (!d) return;
    for (const n of d.lines || []) { const l = L(n); if (l && l.state === 'connected' && l.device === d.id) act('/api/line/click', { n, device: d.id }); }
  });
  p.querySelectorAll('[data-ddrop]').forEach(b => b.onclick = () => act('/api/drop', { device: b.dataset.ddrop }, 'Dropped'));
};
PR.clock = () => {
  const p = $('#p-clock'); if (!p) return;
  if (!$('#bigclock')) p.innerHTML = '<div class="bigclock" id="bigclock">--:--:--</div>';
  tick();
};
PR.details = () => {
  const p = $('#p-details'); if (!p || !S.snap) return;
  const l = L(S.sel);
  const key = l ? [l.n, l.callStart, l.state, l.flag, l.note].join(':') : 'none';
  if (S.detailsKey === key && p.firstChild) {
    // Same call: refresh fields nobody is typing in.
    for (const [id, k] of [['d-name', 'name'], ['d-point', 'point'], ['d-loc', 'location']]) {
      const el = document.getElementById(id);
      if (el && document.activeElement !== el && !el.dataset.dirty) el.value = l[k] || '';
    }
    return;
  }
  S.detailsKey = key;
  if (!l) { p.innerHTML = '<div class="zempty"></div>'; return; }
  const ro = l.state === 'idle' ? 'disabled' : '';
  p.innerHTML = `<div class="cd-head"><b>Call Details - Line ${l.n}</b><span class="callstart">${l.state === 'idle' ? '' : 'Call start ' + new Date(l.callStart).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', second: '2-digit' }) + ' · ' + esc(l.label)}</span></div>
  ${failedNow(l) ? `<div class="cd-flag cd-fail"><b>Call to ${esc(l.failedNumber)} failed.</b> ${esc(l.failed)}</div>` : ''}
  ${l.state !== 'idle' && (l.flag || l.note || l.calls) ? `<div class="cd-flag">${flagTag(l.flag)} ${l.calls ? `<b>${ordinal(l.calls + 1)} call</b> from this number.` : ''} ${esc(l.note || '')}</div>` : ''}
  <div class="details">
    <div class="field span2"><label for="d-name">Name</label><input type="text" id="d-name" maxlength="80" value="${esc(l.name)}" ${ro}></div>
    <div class="btns"><button class="btn" id="d-dial">Dial</button>${l.number && l.state !== 'idle' ? `<button class="btn primary" id="d-save">${S.dirMap && S.dirMap[numKey(l.number)] ? 'Update saved caller' : 'Save caller'}</button><button class="btn" id="d-dir">Flag / block</button>` : ''}${l.notSetUp ? '' : `<button class="btn" id="d-open">${l.closed ? 'Open line' : 'Close line'}</button>`}</div>
    <div class="field"><label for="d-loc">Location</label><input type="text" id="d-loc" maxlength="80" value="${esc(l.location)}" ${ro}></div>
    <div class="field"><label for="d-num">Number</label><input type="text" id="d-num" class="mono" value="${esc(l.number)}" readonly></div>
    <div class="field span2"><label for="d-point">Point</label><textarea id="d-point" rows="2" maxlength="400" ${ro}>${esc(l.point)}</textarea></div>
  </div>`;
  let timer;
  const send = () => { clearTimeout(timer); timer = setTimeout(async () => {
    const body = { n: l.n, name: $('#d-name').value, point: $('#d-point').value, location: $('#d-loc').value };
    try { await api('/api/details', body); ['d-name', 'd-point', 'd-loc'].forEach(i => { const el = document.getElementById(i); if (el) delete el.dataset.dirty; }); } catch (e) { toast(e.message, true); }
  }, 400); };
  ['d-name', 'd-point', 'd-loc'].forEach(id => $('#' + id).addEventListener('input', e => { e.target.dataset.dirty = '1'; send(); }));
  if ($('#d-dir')) $('#d-dir').onclick = () => openDirEntry(dirFor(l));
  if ($('#d-save')) $('#d-save').onclick = async () => {
    const old = S.dirMap && S.dirMap[numKey(l.number)];
    const entry = { number: l.number, name: $('#d-name').value, location: $('#d-loc').value, flag: old ? old.flag : (l.flag || ''), blocked: old ? old.blocked : false, note: $('#d-point').value || (old ? old.note : '') };
    try { clearTimeout(timer); await api('/api/details', { n: l.n, name: entry.name, point: $('#d-point').value, location: entry.location }); await api('/api/directory', { action: 'save', entry, oldNumber: old ? old.number : '' }); await loadDir(); toast('Saved: ' + (entry.name || l.number) + ' will show up next time this number calls'); const sb = $('#d-save'); if (sb) sb.textContent = 'Update saved caller'; renderPanels(); } catch (e) { toast(e.message, true); }
  };
  $('#d-dial').onclick = () => openMakeCall(l.state === 'idle' ? '' : l.number, l.state === 'idle' ? l.n : 0);
  if ($('#d-open')) $('#d-open').onclick = () => setLineOpen(l.n, l.closed);
};

PR.chat = () => {
  const p = $('#p-chat'); if (!p) return;
  if (!$('#chatForm')) {
    p.innerHTML = '<div class="chat"><div class="msgs" id="chatMsgs" aria-live="polite"></div><form id="chatForm"><input type="text" id="chatIn" maxlength="500" autocomplete="off" aria-label="Message"><button class="btn primary">Send</button></form></div>';
    $('#chatForm').onsubmit = async e => {
      e.preventDefault(); const i = $('#chatIn'); const t = i.value.trim(); if (!t) return;
      i.value = ''; if (!(await act('/api/chat', { text: t }))) i.value = t;
    };
  }
  const me = myName();
  const box = $('#chatMsgs');
  const atEnd = box.scrollHeight - box.scrollTop - box.clientHeight < 30;
  const changed = setHTML(box, S.chat.map(m => `<div class="msg ${m.from === me ? 'me' : ''}"><span class="who">${esc(m.from)} · ${new Date(m.at).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })}</span>${esc(m.text)}</div>`).join(''));
  if (changed && (atEnd || S.chatJump)) box.scrollTop = box.scrollHeight;
  S.chatJump = false;
};
function myName() {
  const ss = S.session || {};
  return ss.user || 'Screen';
}
function addChat(m, live) {
  if (S.chat.find(x => x.id === m.id)) return;
  S.chat.push(m); if (S.chat.length > 300) S.chat.shift();
  const z = zoneOf('chat');
  const shown = z && S.layout.zones[z].active === 'chat';
  if (live && m.from !== myName() && !shown) toast(m.from + ': ' + m.text);
  S.chatJump = m.from === myName();
  if (PR.chat) PR.chat();
}

PR.log = () => {
  const p = $('#p-log'); if (!p) return;
  if (!$('#logQ')) {
    p.innerHTML = `<div class="plist"><div class="pbar"><input type="search" id="logQ" placeholder="Filter: name, place or number" aria-label="Filter call log"><button class="btn" id="logR">Refresh</button></div><div class="pbody" id="logBody"></div></div>`;
    let t; $('#logQ').oninput = () => { clearTimeout(t); t = setTimeout(() => fetchLog(true), 250); };
    $('#logR').onclick = () => fetchLog(true);
  }
  fetchLog(false);
};
async function fetchLog(force) {
  const key = (S.snap && S.snap.lines || []).map(l => l.state === 'idle' ? '' : l.n + ':' + l.callStart).join(',');
  if (!force && S.logKey === key && S.logRows) return drawLog();
  S.logKey = key;
  try { S.logRows = await api('/api/history?limit=300&q=' + encodeURIComponent(($('#logQ') || {}).value || '')); } catch (e) { S.logRows = []; }
  drawLog();
}
function drawLog() {
  const b = $('#logBody'); if (!b) return;
  const rows = S.logRows || [];
  const changed = setHTML(b, rows.length ? `<table class="ptable"><tbody>${rows.map((r, i) => {
    const d = S.dirMap && S.dirMap[numKey(r.number)];
    return `<tr><td class="small muted nowrap">${esc(r.time.slice(5, 16))}</td><td><b>${esc(r.name || (d && d.name) || '')}</b>${flagTag(d && d.flag)}<div class="small muted">${esc(r.location)} · ${esc(r.direction === 'out' ? 'called out' : r.ended)}${r.seconds ? ' · ' + fmtSec(r.seconds) : ''}</div></td><td class="mono small nowrap">${esc(r.number)}</td><td class="nowrap"><button class="btn sm" data-cb="${i}">Call back</button> <button class="btn sm" data-fl="${i}" aria-label="Save / flag caller">★</button></td></tr>`;
  }).join('')}</tbody></table>` : '<div class="zempty">No calls yet</div>');
  if (!changed) return;
  b.querySelectorAll('[data-cb]').forEach(x => x.onclick = () => openMakeCall(rows[+x.dataset.cb].number));
  b.querySelectorAll('[data-fl]').forEach(x => x.onclick = () => { const r = rows[+x.dataset.fl]; openDirEntry(S.dirMap && S.dirMap[numKey(r.number)] || { number: r.number, name: r.name, location: r.location }); });
}
function fmtSec(n) { return Math.floor(n / 60) + ':' + String(n % 60).padStart(2, '0'); }
PR.directory = () => {
  const p = $('#p-directory'); if (!p) return;
  if (!$('#dirQ')) {
    p.innerHTML = `<div class="plist"><div class="pbar"><input type="search" id="dirQ" placeholder="Search saved callers" aria-label="Search saved callers"><button class="btn primary" id="dirAdd">Add</button></div><div class="pbody" id="dirBody"></div></div>`;
    $('#dirQ').oninput = drawDir;
    $('#dirAdd').onclick = () => openDirEntry({});
    loadDir().then(drawDir);
  }
  drawDir();
};
function drawDir() {
  const b = $('#dirBody'); if (!b) return;
  const q = ($('#dirQ').value || '').toLowerCase().trim();
  const rows = (S.dir || []).filter(d => !q || (d.name + ' ' + d.location + ' ' + d.number + ' ' + d.flag + ' ' + d.note).toLowerCase().includes(q));
  const changed = setHTML(b, rows.length ? `<table class="ptable"><tbody>${rows.map((d, i) => `<tr><td><b>${esc(d.name || '(no name)')}</b>${flagTag(d.flag)}${d.blocked ? '<span class="ftag f-Banned">BLOCKED</span>' : ''}<div class="small muted">${esc([d.location, d.note].filter(Boolean).join(' · '))}</div></td><td class="mono small nowrap">${esc(d.number)}</td><td class="nowrap"><button class="btn sm" data-dd="${i}">Dial</button> <button class="btn sm" data-de="${i}">Edit</button></td></tr>`).join('')}</tbody></table>` : `<div class="zempty">${q ? 'No match' : 'No saved callers yet. Type a name in Call Details and it is saved when the call ends.'}</div>`);
  if (!changed) return;
  b.querySelectorAll('[data-dd]').forEach(x => x.onclick = () => openMakeCall(rows[+x.dataset.dd].number));
  b.querySelectorAll('[data-de]').forEach(x => x.onclick = () => openDirEntry(rows[+x.dataset.de]));
}

/* ---------------- actions ---------------- */
function selectDev(d) {
  if (S.dropArmed) { armDrop(false); act('/api/drop', { device: d }); return; }
  S.dev = d; store.set('ps-dev', d); PR.devices();
}
function clickLine(n) {
  if (S.dropArmed) { armDrop(false); dropLine(n); return; }
  S.sel = n;
  const l = L(n); if (!l) return;
  renderPanels();
  if (l.state === 'idle') { if (!l.notSetUp) openMakeCall('', n); else toast('Line ' + n + ' isn\'t set up.'); return; }
  if (l.state === 'dialing') { toast('Still dialing. Drag Drop call onto the line to cancel.'); return; }
  act('/api/line/click', { n, device: S.dev });
}
function setLineOpen(n, open) { act('/api/line/open', { n, open }, (open ? 'Opened' : 'Closed') + ' line ' + n); }
function lineMenu(n, e) {
  const l = L(n); if (!l) return;
  const fake = { getBoundingClientRect: () => ({ left: e.clientX, bottom: e.clientY }) };
  const waiting = l.state === 'ringing' || l.state === 'held';
  const items = [];
  if (waiting) items.push(l.queue ? { label: 'Remove from Next', run: () => act('/api/line/queue', { n, on: false }) } : { label: 'Add to Next', run: () => act('/api/line/queue', { n, on: true }, 'Line ' + n + ' added to Next') });
  if (l.number && l.state !== 'idle') items.push({ label: 'Save / flag caller...', run: () => openDirEntry(dirFor(l)) });
  if (!l.notSetUp) items.push({ label: l.closed ? 'Open line ' + n : 'Close line ' + n, run: () => setLineOpen(n, l.closed) });
  const ag = acctGroups((S.snap && S.snap.lines) || []).find(y => y.id === l.providerId);
  if (ag && ag.nums.length > 1) {
    if (ag.closed < ag.nums.length) items.push({ label: 'Close all ' + ag.name + ' lines (' + ag.nums[0] + '-' + ag.nums[ag.nums.length - 1] + ')', run: () => act('/api/account/open', { id: ag.id, open: false }, ag.name + ' closed: new callers get busy') });
    if (ag.closed > 0) items.push({ label: 'Open all ' + ag.name + ' lines', run: () => act('/api/account/open', { id: ag.id, open: true }, ag.name + ' open') });
  }
  if (items.length) openMenu(fake, items);
}
// Account bar above the lines: one button per SIP account to open or close all its lines.
function acctGroups(lines) {
  const g = [];
  for (const l of lines) {
    if (l.notSetUp || !l.providerId) continue;
    let x = g.find(y => y.id === l.providerId);
    if (!x) g.push(x = { id: l.providerId, name: l.providerName || l.label, nums: [], closed: 0 });
    x.nums.push(l.n); if (l.closed) x.closed++;
  }
  return g;
}
function rangeText(nums) { return nums.length === 1 ? 'line ' + nums[0] : 'lines ' + nums[0] + '-' + nums[nums.length - 1]; }
// Toolbar "Lines" menu: open or close all lines, or each SIP account's lines (ticked = open).
async function setAccounts(groups, open) {
  let ok = true;
  for (const x of groups) { try { await api('/api/account/open', { id: x.id, open }); } catch (e) { ok = false; toast(e.message, true); } }
  return ok;
}
function openLinesMenu() {
  const g = acctGroups((S.snap && S.snap.lines) || []);
  if (!g.length) { toast('No SIP accounts with lines yet.'); return; }
  const anyClosed = g.some(x => x.closed), anyOpen = g.some(x => x.closed < x.nums.length);
  const items = [
    { label: 'Open all lines', disabled: !anyClosed, run: async () => { if (await setAccounts(g, true)) toast('All lines open'); } },
    { label: 'Close all lines', disabled: !anyOpen, run: async () => { if (await setAccounts(g, false)) toast('All lines closed: new callers get busy'); } },
    '-'
  ];
  for (const x of g) {
    const open = x.closed === 0, part = x.closed > 0 && x.closed < x.nums.length;
    items.push({ label: (open ? '☑ ' : part ? '◩ ' : '☐ ') + x.name + ' (' + rangeText(x.nums) + ')' + (part ? ', ' + x.closed + ' closed' : ''),
      run: () => act('/api/account/open', { id: x.id, open: !open }, open ? x.name + ' closed: new callers get busy' : x.name + ' open') });
  }
  openMenu($('#tb-lines'), items);
}
$('#tb-lines').onclick = () => openLinesMenu();
function renderLinesBadge() {
  const ls = ((S.snap && S.snap.lines) || []).filter(l => !l.notSetUp);
  const n = ls.filter(l => l.closed).length, b = $('#tb-lines-badge');
  b.hidden = !n; b.textContent = n === ls.length && n ? 'all closed' : n + ' closed';
}
const FLAGS = ['', 'Regular', 'Prize winner', 'Alert', 'Banned'];
function flagTag(f) { return f ? `<span class="ftag f-${f.replace(/\s+/g, '')}">${esc(f.toUpperCase())}</span>` : ''; }
function ordinal(n) { const s = ['th', 'st', 'nd', 'rd'], v = n % 100; return n + (s[(v - 20) % 10] || s[v] || s[0]); }
function dirFor(l) { return S.dirMap && S.dirMap[numKey(l.number)] || { number: l.number, name: l.name === 'TEST CALL' ? '' : (l.name || ''), location: l.location || '', flag: l.flag || '', blocked: false, note: l.note || '' }; }
function numKey(n) { let k = String(n || '').replace(/\D/g, ''); if (k.length === 11 && k[0] === '1') k = k.slice(1); return k; }
function lineIcons() { return store.get('ps-line-icons', true) !== false; }
function nextBump() { return !!store.get('ps-next-bump', false); }
async function loadDir() { try { const d = await api('/api/directory'); S.dir = d; S.dirMap = Object.fromEntries(d.map(x => [numKey(x.number), x])); } catch (e) {} }
function openDirEntry(en) {
  const old = en.number && S.dirMap && S.dirMap[numKey(en.number)] ? en.number : '';
  modal(old ? 'Saved caller' : 'Save a caller', `<div class="form">
      <label for="de-num">Number</label><input type="text" id="de-num" class="mono" maxlength="40" value="${esc(en.number || '')}">
      <label for="de-name">Name</label><input type="text" id="de-name" maxlength="80" value="${esc(en.name || '')}">
      <label for="de-loc">Location</label><input type="text" id="de-loc" maxlength="80" value="${esc(en.location || '')}">
      <label for="de-flag">Flag</label><select id="de-flag">${FLAGS.map(f => `<option value="${esc(f)}" ${f === (en.flag || '') ? 'selected' : ''}>${f || '(none)'}</option>`).join('')}</select>
      <span></span><label class="chk"><input type="checkbox" id="de-block" ${en.blocked ? 'checked' : ''}> Block: calls from this number get a busy signal</label>
      <label for="de-note">Note</label><input type="text" id="de-note" maxlength="300" value="${esc(en.note || '')}">
    </div><div class="err-text" id="de-err"></div>`,
    `${old ? '<button class="btn danger" id="de-del">Remove</button>' : ''}<button class="btn" data-close>Cancel</button><button class="btn primary" id="de-go">Save</button>`);
  $('#de-go').onclick = async () => {
    const entry = { number: $('#de-num').value, name: $('#de-name').value, location: $('#de-loc').value, flag: $('#de-flag').value, blocked: $('#de-block').checked, note: $('#de-note').value };
    try { await api('/api/directory', { action: 'save', entry, oldNumber: old }); closeModal(); toast('Caller saved'); await loadDir(); renderPanels(); } catch (e) { $('#de-err').textContent = e.message; }
  };
  if ($('#de-del')) $('#de-del').onclick = async () => { try { await api('/api/directory', { action: 'delete', entry: { number: old } }); closeModal(); toast('Removed from Saved Callers'); await loadDir(); renderPanels(); } catch (e) { $('#de-err').textContent = e.message; } };
}
function dropLine(n) {
  const l = L(n);
  if (!l || l.state === 'idle') { toast('Line ' + n + ' has no call.'); return; }
  act('/api/drop', { n }, 'Dropped line ' + n);
}
function armDrop(on) {
  S.dropArmed = on; document.body.classList.toggle('drop-armed', on);
  document.querySelectorAll('[data-dropper]').forEach(b => b.setAttribute('aria-pressed', on));

}
document.addEventListener('keydown', e => { if (e.key === 'Escape') { if (S.dropArmed) armDrop(false); closeMenu(); } });
function bindDropper(el) {
  el.addEventListener('pointerdown', e => {
    e.preventDefault(); const sx = e.clientX, sy = e.clientY; let ghost = null, over = null;
    const target = ev => { const t = document.elementFromPoint(ev.clientX, ev.clientY); return t && (t.closest('[data-line]') || t.closest('[data-dev]')); };
    const move = ev => {
      if (!ghost && Math.hypot(ev.clientX - sx, ev.clientY - sy) < 6) return;
      if (!ghost) { ghost = document.createElement('div'); ghost.className = 'ghost drop'; ghost.textContent = 'Drop call'; document.body.appendChild(ghost); }
      ghost.style.left = ev.clientX + 'px'; ghost.style.top = ev.clientY + 'px';
      const t = target(ev); if (over && over !== t) over.classList.remove('drop-hover'); if (t) t.classList.add('drop-hover'); over = t;
    };
    const up = () => {
      window.removeEventListener('pointermove', move); window.removeEventListener('pointerup', up);
      if (!ghost) { armDrop(!S.dropArmed); return; }
      ghost.remove(); if (!over) return; over.classList.remove('drop-hover');
      if (over.dataset.line) dropLine(+over.dataset.line);
      else act('/api/drop', { device: over.dataset.dev });
    };
    window.addEventListener('pointermove', move); window.addEventListener('pointerup', up);
  });
}
bindDropper($('#tb-drop'));
$('#tb-answer').onclick = () => act('/api/answer', { device: S.dev });
$('#tb-next').onclick = () => act('/api/next', { bump: nextBump() });
$('#tb-make').onclick = () => openMakeCall('', 0);
$('#sipChip').onclick = () => openStatus();
function canControl() {
  const ss = S.session || {};
  return !!ss.host;
}
$('#tb-dock').onclick = () => openDockMenu();
$('#tb-power').onclick = () => {
  const s = S.snap || {}; const ok = canControl(); const hint = ok ? '' : 'Host or Admin';
  openMenu($('#tb-power'), [
    { label: s.phonesOff ? 'Phones are off' : 'Phone system: ' + (s.engineState || '...'), disabled: true },
    '-',
    { label: 'Reconnect (calls stay up)', disabled: !ok || s.phonesOff || s.engineState !== 'running', hint, run: () => act('/api/control/reconnect', {}, 'Reconnecting the SIP accounts...') },
    { label: 'Restart phone system...', disabled: !ok || s.phonesOff, hint, run: () => openRestart() },
    s.phonesOff ? { label: 'Phones on...', disabled: !ok, hint, run: () => switchMode(false) } : { label: 'Stop: phones off...', disabled: !ok, hint, run: () => switchMode(true) }
  ], true);
};

/* ---------------- menus ---------------- */
function closeMenu() { $('#menuHost').innerHTML = ''; }
document.addEventListener('pointerdown', e => { if (e.button === 0 && !e.target.closest('.menu') && !e.target.closest('#tb-tools') && !e.target.closest('#tb-power') && !e.target.closest('#tb-dock') && !e.target.closest('#userPill') && !e.target.closest('#tb-lines')) closeMenu(); });
function openMenu(anchor, items) {
  const r = anchor.getBoundingClientRect();
  const host = $('#menuHost');
  const rail = document.documentElement.dataset.style === 'tiles' && anchor.closest && anchor.closest('.toolbar') && !anchor.closest('.tb-right');
  const mx = rail ? r.right + 6 : Math.min(r.left, window.innerWidth - 260), my = rail ? Math.min(r.top, window.innerHeight - 320) : r.bottom + 4;
  host.innerHTML = `<div class="menu" role="menu" style="left:${mx}px;top:${my}px">${items.map((it, i) =>
    it === '-' ? '<hr>' : it.sub ? `<div class="sub">${it.sub.map((s, j) => `<button role="menuitem" data-mi="${i}.${j}" ${s.disabled ? 'disabled' : ''}>${esc(s.label)}${s.hint ? `<span class="lock">${esc(s.hint)}</span>` : ''}</button>`).join('')}</div>`
      : `<button role="menuitem" data-mi="${i}" ${it.disabled ? 'disabled' : ''}>${esc(it.label)}${it.hint ? `<span class="lock">${esc(it.hint)}</span>` : ''}</button>`).join('')}</div>`;
  host.querySelectorAll('[data-mi]').forEach(b => b.onclick = () => {
    const [i, j] = b.dataset.mi.split('.').map(Number);
    const it = j === undefined ? items[i] : items[i].sub[j];
    closeMenu(); it.run && it.run();
  });
}
$('#tb-tools').onclick = () => {
  const admin = S.session && S.session.admin;
  const locked = S.snap && S.snap.audioLocked;
  const off = S.snap && S.snap.phonesOff;
  const need = admin ? '' : 'locked';
  const lk = locked ? 'a caller is on Device 1' : need;
  openMenu($('#tb-tools'), [
    ...(admin ? [{ label: 'Admin', disabled: true },
    { sub: [
      { label: 'General settings...', disabled: !admin, hint: need, run: () => openGeneral() },
      { label: 'SIP Account settings...', disabled: !admin || locked, hint: lk, run: () => openSIP() },
      { label: 'Audio settings...', disabled: !admin || locked, hint: lk, run: () => openAudio() },
      { label: 'Check audio connections...', disabled: !admin, hint: need, run: () => openAudioCheck() },
      { label: 'Line test...', disabled: !admin, hint: need, run: () => openLineTest() },
      { label: 'Users...', disabled: !admin, hint: need, run: () => openUsers() },
      { label: 'Config/log files...', disabled: !admin, hint: need, run: () => openLogs() },
      { label: 'Settings backup...', disabled: !admin, hint: need, run: () => openBackup() },
      { label: 'Updates...', disabled: !admin, hint: need, run: () => openUpdates() },
      { label: 'Look and accent colour...', disabled: !admin, hint: need, run: () => openAccent() },
      { label: 'Station logo...', disabled: !admin, hint: need, run: () => openLogo() }
    ] }, '-'] : []),
    { label: 'Restart phone system...', disabled: off || !canControl(), hint: canControl() ? '' : 'Host or Admin', run: () => openRestart() },
    off ? { label: 'Phones on...', disabled: !canControl(), run: () => switchMode(false) } : { label: 'Phones off...', disabled: !canControl(), run: () => switchMode(true) },
    '-',
    { label: S.layout.locked ? 'Unlock docking' : 'Lock docking', run: () => { S.layout.locked = !S.layout.locked; saveLayout(); renderDock(); } },
    { label: (lineIcons() ? '✓ ' : '') + 'Device buttons on each line', run: () => { store.set('ps-line-icons', !lineIcons()); renderPanels(); } },
    { label: (nextBump() ? '✓ ' : '') + 'Next puts Device 1 callers on hold', run: () => { store.set('ps-next-bump', !nextBump()); toast(nextBump() ? 'Next will put callers already on Device 1 on hold' : 'Next will add the caller to Device 1 with the others'); } },
    { label: 'Reset layout', run: () => { S.layout = JSON.parse(JSON.stringify(S.styleShown === 'desk' ? DESK_LAYOUT : DEFAULT_LAYOUT)); saveLayout(); renderDock(); } },
    { label: 'Change my password...', run: () => openMyPassword() },
    { label: 'Sign out (' + myName() + ')', run: () => signOut() },
    { label: 'About...', run: () => openAbout() }
  ]);
};

/* ---------------- accent colour ---------------- */
const ACCENT_DEFAULT = '#2458c6';
function hexToHsl(h) {
  const r = parseInt(h.slice(1, 3), 16) / 255, g = parseInt(h.slice(3, 5), 16) / 255, b = parseInt(h.slice(5, 7), 16) / 255;
  const mx = Math.max(r, g, b), mn = Math.min(r, g, b), l = (mx + mn) / 2, d = mx - mn;
  let hh = 0, ss = 0;
  if (d) {
    ss = d / (1 - Math.abs(2 * l - 1));
    hh = mx === r ? ((g - b) / d) % 6 : mx === g ? (b - r) / d + 2 : (r - g) / d + 4;
    hh = (hh * 60 + 360) % 360;
  }
  return [hh, ss, l];
}
function hslToHex(h, s, l) {
  const c = (1 - Math.abs(2 * l - 1)) * s, x = c * (1 - Math.abs((h / 60) % 2 - 1)), m = l - c / 2;
  const [r, g, b] = h < 60 ? [c, x, 0] : h < 120 ? [x, c, 0] : h < 180 ? [0, c, x] : h < 240 ? [0, x, c] : h < 300 ? [x, 0, c] : [c, 0, x];
  return '#' + [r, g, b].map(v => Math.round((v + m) * 255).toString(16).padStart(2, '0')).join('');
}
function lum(hex) {
  const f = i => { const v = parseInt(hex.slice(i, i + 2), 16) / 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); };
  return 0.2126 * f(1) + 0.7152 * f(3) + 0.0722 * f(5);
}
// The accent colour drives buttons, tabs, highlights and the toolbar. Line state colours
// (ringing, on air, hold, handset) never change.
function accentVars(hex) {
  const [h, s] = hexToHsl(hex);
  const cl = (v, a, b) => Math.min(b, Math.max(a, v));
  let acc = hex, [, , l] = hexToHsl(hex);
  for (let ll = l; lum(acc) > 0.18 && ll > 0.05; ll -= 0.02) acc = hslToHex(h, s, ll); // white text stays readable
  const lightV = { '--accent': acc, '--accent-soft': hslToHex(h, cl(s, 0, 0.7), 0.93), '--on-accent': '#ffffff',
    '--brand': hslToHex(h, cl(s, 0, 0.68), 0.28), '--brand-2': hslToHex(h, cl(s, 0, 0.66), 0.36) };
  const darkV = { '--accent': hslToHex(h, cl(s, 0, 1), cl(l, 0.62, 0.75)), '--accent-soft': hslToHex(h, cl(s, 0, 0.42), 0.19), '--on-accent': '#0c1117',
    '--brand': hslToHex(h, cl(s, 0, 0.62), 0.22), '--brand-2': hslToHex(h, cl(s, 0, 0.6), 0.29) };
  const css = v => Object.entries(v).map(([k, x]) => k + ':' + x).join(';');
  return `:root{${css(lightV)}}@media (prefers-color-scheme: dark){:root:not([data-theme="light"]){${css(darkV)}}}:root[data-theme="dark"]{${css(darkV)}}`;
}
function logoURL(v) { return '/api/logo?v=' + v; }
function applyLogo(v) {
  if (S.logoShown === v) return;
  S.logoShown = v;
  const img = $('#stationLogo');
  if (!v) { img.hidden = true; img.removeAttribute('src'); return; }
  img.onerror = () => { img.hidden = true; };
  img.onload = () => { img.hidden = false; };
  img.src = logoURL(v);
}
function openLogo() {
  const v = (S.snap && S.snap.logoVer) || 0;
  modal('Station logo', `<p class="small" style="margin:0 0 10px">Shown at the top right of every screen and on the sign-in page.</p>
    <div class="logo-prev" id="lg-prev">${v ? `<img src="${logoURL(v)}" alt="Current logo">` : '<span class="muted small">No logo yet</span>'}</div>
    <div class="note info small" style="margin:10px 0"><b>Recommended:</b> a PNG with a transparent background, about <b>400 × 120 pixels</b> (wide, not tall). It's shown about 40 pixels tall. PNG, JPG or WebP, up to 1 MB.</div>
    <input type="file" id="lg-file" accept="image/png,image/jpeg,image/webp"><div class="err-text" id="lg-err"></div>`,
    `${v ? '<button class="btn danger" id="lg-del">Remove logo</button>' : ''}<button class="btn" data-close>Close</button><button class="btn primary" id="lg-go" disabled>Save</button>`);
  let data = '';
  $('#lg-file').onchange = e => {
    const f = e.target.files[0]; $('#lg-err').textContent = ''; data = ''; $('#lg-go').disabled = true;
    if (!f) return;
    if (f.size > 1024 * 1024) { $('#lg-err').textContent = 'That picture is over 1 MB. Use a smaller one.'; return; }
    const rd = new FileReader();
    rd.onload = () => {
      data = String(rd.result);
      const im = new Image();
      im.onload = () => {
        $('#lg-prev').innerHTML = ''; $('#lg-prev').appendChild(im);
        const ratio = im.naturalWidth / im.naturalHeight;
        $('#lg-err').textContent = im.naturalHeight < 60 ? 'This picture is small (' + im.naturalWidth + ' × ' + im.naturalHeight + '), so it may look blurry.' : ratio > 6 ? 'This picture is very wide, so it will be shown small.' : '';
        $('#lg-go').disabled = false;
      };
      im.onerror = () => { $('#lg-err').textContent = 'That file isn\'t a picture Screener can show.'; };
      im.alt = 'New logo'; im.src = data;
    };
    rd.readAsDataURL(f);
  };
  $('#lg-go').onclick = async () => { try { await api('/api/admin/logo', { data }); closeModal(); toast('Logo saved'); } catch (e) { $('#lg-err').textContent = e.message; } };
  if ($('#lg-del')) $('#lg-del').onclick = async () => { try { await api('/api/admin/logo', { data: '' }); closeModal(); toast('Logo removed'); } catch (e) { $('#lg-err').textContent = e.message; } };
}
function applyStyle(st) {
  st = st === 'studio' || st === 'tiles' || st === 'desk' ? st : '';
  if (S.styleShown === st) return;
  const prev = S.styleShown === undefined ? store.get('ps-style', '') : S.styleShown;
  S.styleShown = st;
  // The Desk look has its own panel layout. Keep the old layout and put it back when leaving Desk.
  const setReal = l => { if (S.compact) { S.layoutBeforeDock = l; store.set('ps-layout', l); } else { S.layout = l; saveLayout(); setTimeout(renderDock); } };
  if (st === 'desk' && prev !== 'desk') {
    try { store.set('ps-layout-prev', S.compact ? S.layoutBeforeDock : S.layout); } catch (e) {}
    setReal(JSON.parse(JSON.stringify(DESK_LAYOUT)));
  } else if (prev === 'desk' && st !== 'desk') {
    setReal(fixLayout(store.get('ps-layout-prev', null)));
  }
  if (st) document.documentElement.dataset.style = st; else delete document.documentElement.dataset.style;
  try { store.set('ps-style', st); } catch (e) {}
}
function applyAccent(hex) {
  hex = /^#[0-9a-f]{6}$/i.test(hex || '') ? hex.toLowerCase() : '';
  if (S.accentShown === hex) return;
  S.accentShown = hex;
  let st = document.getElementById('accent-css');
  if (!hex) { if (st) st.remove(); return; }
  if (!st) { st = document.createElement('style'); st.id = 'accent-css'; document.head.appendChild(st); }
  st.textContent = accentVars(hex);
}
function openAccent() {
  const saved = (S.snap && S.snap.accent) || '';
  const savedStyle = (S.snap && S.snap.style) || '';
  let style = savedStyle;
  let cur = saved || ACCENT_DEFAULT;
  let [h, sat, l] = hexToHsl(cur);
  const swatches = ['#2458c6', '#0b7fab', '#0f8a7e', '#2f8a3a', '#7a8a10', '#c27c0e', '#c4501a', '#c0262d', '#b8236e', '#7b3fc4', '#4b4fc4', '#4a5563'];
  modal('Look and accent colour', `<div class="style-pick" role="group" aria-label="Screen style">
      <button type="button" data-style="" aria-pressed="${style === ''}"><span class="sw classic"><i></i><i></i></span><b>Classic</b><span class="small muted">Light or dark (follows Windows), solid colour lines.</span></button>
      <button type="button" data-style="studio" aria-pressed="${style === 'studio'}"><span class="sw studio"><i></i><i></i></span><b>Studio</b><span class="small muted">Dark console look, lines with a coloured edge.</span></button>
      <button type="button" data-style="tiles" aria-pressed="${style === 'tiles'}"><span class="sw tiles"><i></i><i></i><i></i></span><b>Tiles</b><span class="small muted">Tool rail on the left, big clock, lines as large tiles. Bold signage type.</span></button>
      <button type="button" data-style="desk" aria-pressed="${style === 'desk'}"><span class="sw desk"><i></i><i></i><i></i></span><b>Desk</b><span class="small muted">Dark grey, two columns of lines, Hold and Drop under each device, big clock.</span></button>
    </div>
    <p class="small muted" style="margin:0 0 10px">The look and accent colour change on every screen. Line colours (ringing, on air, hold) keep their meaning.</p>
    <div class="acc-wrap">
      <div class="acc-wheel" id="acc-wheel" role="slider" tabindex="0" aria-label="Colour wheel: arrow keys change the colour" aria-valuetext=""><canvas id="acc-cv" width="440" height="440"></canvas><span class="acc-dot" id="acc-dot"></span></div>
      <div class="acc-side">
        <div class="acc-prev" id="acc-prev"><span class="btn primary" style="pointer-events:none">Button</span><span class="acc-tb">Toolbar</span></div>
        <label for="acc-l" class="small">Brightness</label><input type="range" id="acc-l" min="20" max="70" value="${Math.round(l * 100)}">
        <label for="acc-hex" class="small">Colour code</label><input type="text" id="acc-hex" class="mono" maxlength="7" value="${cur}">
        <div class="acc-sw">${swatches.map(c => `<button type="button" class="acc-s" data-c="${c}" style="background:${c}" aria-label="Colour ${c}"></button>`).join('')}</div>
      </div>
    </div><div class="err-text" id="acc-err"></div>`,
    '<button class="btn" id="acc-reset">Standard blue</button><button class="btn" id="acc-cancel">Cancel</button><button class="btn primary" id="acc-go">Save</button>', true);
  const cv = $('#acc-cv'), ctx = cv.getContext('2d'), R = cv.width / 2;
  const img = ctx.createImageData(cv.width, cv.height);
  for (let y = 0; y < cv.height; y++) for (let x = 0; x < cv.width; x++) {
    const dx = x - R, dy = y - R, d = Math.hypot(dx, dy) / R, i = (y * cv.width + x) * 4;
    if (d > 1) { img.data[i + 3] = 0; continue; }
    const hx = hslToHex((Math.atan2(dy, dx) * 180 / Math.PI + 360) % 360, d, 0.5);
    img.data[i] = parseInt(hx.slice(1, 3), 16); img.data[i + 1] = parseInt(hx.slice(3, 5), 16); img.data[i + 2] = parseInt(hx.slice(5, 7), 16);
    img.data[i + 3] = d > 0.985 ? Math.round((1 - d) / 0.015 * 255) : 255;
  }
  ctx.putImageData(img, 0, 0);
  const show = (fromHex) => {
    if (!fromHex) cur = hslToHex(h, sat, l);
    applyAccent(cur);
    $('#acc-hex').value = cur; $('#acc-l').value = Math.round(l * 100);
    const a = h * Math.PI / 180, dot = $('#acc-dot');
    dot.style.left = (50 + Math.cos(a) * sat * 50) + '%'; dot.style.top = (50 + Math.sin(a) * sat * 50) + '%';
    dot.style.background = cur;
    $('#acc-wheel').setAttribute('aria-valuetext', cur);
  };
  const setHex = hx => { cur = hx.toLowerCase(); [h, sat, l] = hexToHsl(cur); l = Math.min(0.7, Math.max(0.2, l)); show(true); };
  const pick = e => {
    const r = cv.getBoundingClientRect(), dx = e.clientX - r.left - r.width / 2, dy = e.clientY - r.top - r.height / 2;
    h = (Math.atan2(dy, dx) * 180 / Math.PI + 360) % 360; sat = Math.min(1, Math.hypot(dx, dy) / (r.width / 2)); show();
  };
  const wh = $('#acc-wheel');
  wh.addEventListener('pointerdown', e => { wh.setPointerCapture(e.pointerId); pick(e); wh.onpointermove = pick; });
  wh.addEventListener('pointerup', () => { wh.onpointermove = null; });
  wh.addEventListener('keydown', e => {
    const k = { ArrowLeft: [-5, 0], ArrowRight: [5, 0], ArrowUp: [0, 0.05], ArrowDown: [0, -0.05] }[e.key];
    if (!k) return; e.preventDefault(); h = (h + k[0] + 360) % 360; sat = Math.min(1, Math.max(0, sat + k[1])); show();
  });
  $('#acc-l').oninput = e => { l = +e.target.value / 100; show(); };
  $('#acc-hex').onchange = e => { const v = e.target.value.trim(); if (/^#?[0-9a-f]{6}$/i.test(v)) setHex(v[0] === '#' ? v : '#' + v); else $('#acc-err').textContent = 'Use a code like #2458c6.'; };
  document.querySelectorAll('.acc-s').forEach(b => b.onclick = () => setHex(b.dataset.c));
  document.querySelectorAll('.style-pick [data-style]').forEach(b => b.onclick = () => {
    style = b.dataset.style; applyStyle(style);
    document.querySelectorAll('.style-pick [data-style]').forEach(x => x.setAttribute('aria-pressed', x === b));
  });
  const revert = () => { applyAccent(saved); applyStyle(savedStyle); };
  $('#acc-cancel').onclick = () => { revert(); closeModal(); };
  const save = async v => {
    try {
      await api('/api/admin/settings', { section: 'accent', data: { accent: v } });
      await api('/api/admin/settings', { section: 'style', data: { style } });
      if (S.snap) { S.snap.accent = v; S.snap.style = style; }
      applyAccent(v); applyStyle(style); closeModal(); toast('Look saved');
    } catch (e) { $('#acc-err').textContent = e.message; }
  };
  $('#acc-go').onclick = () => save(cur === ACCENT_DEFAULT ? '' : cur);
  $('#acc-reset').onclick = () => { setHex(ACCENT_DEFAULT); };
  const host = $('#modalHost'); const obs = new MutationObserver(() => { if (!$('#acc-wheel')) { obs.disconnect(); applyAccent((S.snap && S.snap.accent) || ''); applyStyle((S.snap && S.snap.style) || ''); } }); obs.observe(host, { childList: true, subtree: true });
  show(true);
}

/* ---------------- modals ---------------- */
function modal(title, body, buttons, big) {
  const host = $('#modalHost');
  host.innerHTML = `<div class="scrim"><div class="modal ${big ? 'big' : ''}" role="dialog" aria-modal="true" aria-label="${esc(title)}">
    <div class="mh"><h3>${esc(title)}</h3><button class="x" aria-label="Close" data-close>×</button></div>
    <div class="mb">${body}</div>
    <div class="mf">${buttons || '<button class="btn" data-close>Close</button>'}</div></div></div>`;
  host.querySelectorAll('[data-close]').forEach(b => b.onclick = closeModal);
  host.querySelector('.scrim').addEventListener('keydown', e => { if (e.key === 'Escape') closeModal(); });
  const f = host.querySelector('input:not([disabled]),select,textarea'); if (f) setTimeout(() => f.focus(), 30);
  return host.querySelector('.modal');
}
function closeModal() { $('#modalHost').innerHTML = ''; }

function openMakeCall(number, n) {
  const lines = (S.snap && S.snap.lines || []).filter(l => l.state === 'idle' && !l.notSetUp);
  if (!lines.length) { toast('No free line to call out on.', true); return; }
  if (!n || !lines.find(l => l.n === n)) n = lines[0].n;
  const m = modal('Make call', `
    <div class="field"><label for="mc-num">Number</label><input type="text" id="mc-num" class="mono" inputmode="tel" autocomplete="off" value="${esc(number)}"></div>
    <div class="dialpad">${['1', '2', '3', '4', '5', '6', '7', '8', '9', '*', '0', '#'].map(k => `<button type="button" data-k="${k}">${k}</button>`).join('')}</div>
    <div class="field"><label for="mc-line">Line</label><select id="mc-line">${lines.map(l => `<option value="${l.n}" ${l.n === n ? 'selected' : ''}>Line ${l.n} · ${esc(l.label)}</option>`).join('')}</select></div>
    <div class="field"><label>Goes to</label><div class="ro">${esc(devName[S.dev])}</div></div>`,
    '<button class="btn" data-close>Cancel</button><button class="btn primary" id="mc-go">Dial</button>');
  m.querySelectorAll('[data-k]').forEach(b => b.onclick = () => { const i = $('#mc-num'); i.value += b.dataset.k; i.focus(); });
  const go = async () => {
    const ok = await act('/api/makecall', { n: +$('#mc-line').value, number: $('#mc-num').value, device: S.dev });
    if (ok) { S.sel = +$('#mc-line').value; closeModal(); toast('Dialing...'); }
  };
  $('#mc-go').onclick = go;
  $('#mc-num').addEventListener('keydown', e => { if (e.key === 'Enter') go(); });
}

function openStatus() {
  const s = S.snap; if (!s) return;
  const pill = (t, ok) => `<span class="pill ${ok ? 'ok' : 'bad'}">${esc(t)}</span>`;
  modal('Phone system status', `
    <div class="kv"><span>Phone system</span><span>${esc(s.phonesOff ? 'Phones off' : s.engineState)}${s.engineDetail ? ' · ' + esc(s.engineDetail) : ''}</span>
    ${(s.providers || []).map(p => `<span>${esc(p.name)}</span><span>${pill(p.status, p.ok)}</span>`).join('')}
    ${(s.devices || []).map(d => `<span>${esc(d.name)}</span><span>${pill(d.status, d.ok)}</span>`).join('')}
    <span>Version</span><span>${esc(s.version)}</span></div>
    ${(s.recoveries || []).length ? `<div class="section-t">Fixed automatically</div><div class="small">${s.recoveries.slice().reverse().map(esc).join('<br>')}</div>` : ''}`,
    '<button class="btn" data-close>Close</button><button class="btn primary" id="st-restart">Restart phone system...</button>');
  $('#st-restart').onclick = () => openRestart();
}

function openRestart() {
  const n = (S.snap && S.snap.lines || []).filter(l => l.state !== 'idle').length;
  if (!canControl()) { toast('Only a Host or Admin login can restart the phone system.', true); return; }
  modal('Restart phone system', `${n ? `<div class="note lock"><b>${n} call${n > 1 ? 's' : ''} on the lines will be cut off.</b></div>` : '<div class="note info">No calls on the lines.</div>'}`,
    `<button class="btn" data-close>Cancel</button><button class="btn ${n ? 'danger' : 'primary'}" id="rs-go">Restart now</button>`);
  $('#rs-go').onclick = async () => { if (await act('/api/control/restart', {}, 'Restarting the phone system...')) closeModal(); };
}

async function refreshSession() { try { S.session = await api('/api/session'); } catch (e) {} renderToolbar(); }

async function openUsers() {
  let d; try { d = await api('/api/admin/users'); } catch (e) { toast(e.message, true); return; }
  const me = (S.session.user || '').toLowerCase();
  modal('Users', `<p class="small muted" style="margin:0 0 8px">Everyone signs in with their own username and password. The username is their name in chat.
      <b>Screener</b>: lines, call details, chat, Call Log, Saved Callers. <b>Host</b>: also turns the phones off or restarts them. <b>Admin</b>: everything, including Admin settings.</p>
    <table class="ptable"><tbody>${d.users.map((u, i) => `<tr><td><b>${esc(u.name)}</b>${u.builtin ? ' <span class="small muted">(built in)</span>' : ''}${u.name.toLowerCase() === me ? ' <span class="small muted">(you)</span>' : ''}</td><td>${roleName(u.role)}</td>
      <td class="nowrap" style="text-align:right"><button class="btn sm" data-ue="${i}">Edit</button></td></tr>`).join('')}</tbody></table>
    <label class="chk" style="margin-top:12px"><input type="checkbox" id="u-d1" ${d.screenerDevice1 ? 'checked' : ''}> Screener logins can put callers on Device 1 (on air)</label>
    <div class="err-text" id="u-err"></div>`,
    '<button class="btn" data-close>Close</button><button class="btn primary" id="u-add">Add user</button>', true);
  $('#u-d1').onchange = async e => { try { await api('/api/admin/users', { action: 'options', screenerDevice1: e.target.checked }); await refreshSession(); toast('Saved'); } catch (err) { $('#u-err').textContent = err.message; } };
  $('#u-add').onclick = () => openUser(null);
  document.querySelectorAll('[data-ue]').forEach(b => b.onclick = () => openUser(d.users[+b.dataset.ue]));
}
function openUser(u) {
  const roles = ['screener', 'host', 'admin'];
  modal(u ? 'Edit user' : 'Add user', `<div class="form">
      <label for="ue-name">Username</label><input type="text" id="ue-name" maxlength="30" autocomplete="off" value="${esc(u ? u.name : '')}" ${u && u.builtin ? 'disabled' : ''}>
      <label for="ue-role">Role</label><select id="ue-role" ${u && u.builtin ? 'disabled' : ''}>${roles.map(r => `<option value="${r}" ${(u ? u.role : 'screener') === r ? 'selected' : ''}>${roleName(r)}</option>`).join('')}</select>
      <label for="ue-pw1">${u ? 'New password' : 'Password'}</label><input type="password" id="ue-pw1" autocomplete="new-password" ${u ? 'placeholder="(leave blank to keep)"' : ''}>
      <label for="ue-pw2">Type it again</label><input type="password" id="ue-pw2" autocomplete="new-password">
    </div>${u ? '<p class="small muted" style="margin:8px 0 0">Changing the password or role signs this person out on every screen.</p>' : ''}<div class="err-text" id="ue-err"></div>`,
    `${u && !u.builtin ? '<button class="btn danger" id="ue-del">Remove</button>' : ''}<button class="btn" id="ue-back">Cancel</button><button class="btn primary" id="ue-go">Save</button>`);
  $('#ue-back').onclick = () => openUsers();
  $('#ue-go').onclick = async () => {
    const pw = $('#ue-pw1').value;
    if (pw !== $('#ue-pw2').value) { $('#ue-err').textContent = 'The two passwords don\'t match.'; return; }
    if (!u && !pw) { $('#ue-err').textContent = 'Choose a password.'; return; }
    try {
      await api('/api/admin/users', u ? { action: 'edit', oldName: u.name, name: $('#ue-name').value, role: u.builtin ? '' : $('#ue-role').value, password: pw }
        : { action: 'add', name: $('#ue-name').value, role: $('#ue-role').value, password: pw });
      toast(u ? 'User saved' : 'User added'); await refreshSession(); openUsers();
    } catch (e) { $('#ue-err').textContent = e.message; }
  };
  if ($('#ue-del')) $('#ue-del').onclick = async () => {
    if ($('#ue-del').dataset.sure !== '1') { $('#ue-del').dataset.sure = '1'; $('#ue-del').textContent = 'Click again to remove ' + u.name; return; }
    try { await api('/api/admin/users', { action: 'delete', oldName: u.name }); toast('Removed ' + u.name); openUsers(); } catch (e) { $('#ue-err').textContent = e.message; }
  };
  $(u ? '#ue-pw1' : '#ue-name').focus();
}
function openMyPassword() {
  modal('Change my password', `<div class="form">
      <label for="mp0">Current password</label><input type="password" id="mp0" autocomplete="current-password">
      <label for="mp1">New password</label><input type="password" id="mp1" autocomplete="new-password">
      <label for="mp2">Type it again</label><input type="password" id="mp2" autocomplete="new-password">
    </div><p class="small muted" style="margin:8px 0 0">Other screens where you're signed in will ask you to sign in again.</p><div class="err-text" id="mp-err"></div>`,
    '<button class="btn" data-close>Cancel</button><button class="btn primary" id="mp-go">Save</button>');
  $('#mp0').focus();
  $('#mp-go').onclick = async () => {
    if ($('#mp1').value !== $('#mp2').value) { $('#mp-err').textContent = 'The two new passwords don\'t match.'; return; }
    try { await api('/api/password', { old: $('#mp0').value, new: $('#mp1').value }); closeModal(); toast('Password changed'); } catch (e) { $('#mp-err').textContent = e.message; }
  };
}

function openAbout() {
  modal('About Screener', `<p style="margin:0"><b>Screener</b> ${esc(S.snap ? S.snap.version : '')}<br>Phone engine: FreeSWITCH 1.10.12 (open source, MPL 1.1).</p>`);
}

async function switchMode(off) {
  const n = (S.snap && S.snap.lines || []).filter(l => l.state !== 'idle').length;
  if (off) {
    modal('Phones off', n ? `<div class="note lock"><b>${n} call(s) will be cut off.</b></div>` : '<div class="note info">No calls on the lines.</div>',
      '<button class="btn" data-close>Cancel</button><button class="btn danger" id="sw-go">Phones off</button>');
  } else {
    modal('Phones on', '<div class="note info">Close any other phone software using the same SIP ports first.</div>',
      '<button class="btn" data-close>Cancel</button><button class="btn primary" id="sw-go">Phones on</button>');
  }
  $('#sw-go').onclick = async () => { if (await act('/api/control/phones-off', { on: off })) closeModal(); };
}

/* ---- settings windows ---- */
function tabsModal(title, tabs, onSave) {
  const m = modal(title, `<div class="settabs" role="tablist">${tabs.map((t, i) => `<button class="tab" role="tab" data-st="${i}" aria-selected="${i === 0}">${esc(t.name)}</button>`).join('')}</div><div id="st-body"></div><div class="err-text" id="st-err"></div>`,
    '<button class="btn" data-close>Cancel</button><button class="btn primary" id="st-save">Save</button>', true);
  m.querySelector('.mb').style.paddingTop = '0';
  const bodies = tabs.map(t => { const d = document.createElement('div'); d.className = 'form'; d.style.paddingTop = '14px'; d.innerHTML = t.html; return d; });
  const show = i => { $('#st-body').innerHTML = ''; $('#st-body').appendChild(bodies[i]); m.querySelectorAll('[data-st]').forEach(b => b.setAttribute('aria-selected', +b.dataset.st === i)); tabs[i].init && tabs[i].init(bodies[i]); };
  m.querySelectorAll('[data-st]').forEach(b => b.onclick = () => show(+b.dataset.st));
  show(0);
  $('#st-save').onclick = async () => {
    $('#st-err').textContent = '';
    try { await onSave(bodies); } catch (e) { $('#st-err').textContent = e.message; }
  };
  return bodies;
}
const fld = (label, id, val, type, extra) => `<label for="${id}">${esc(label)}</label><input type="${type || 'text'}" id="${id}" value="${esc(val)}" ${extra || ''}>`;
const chk = (label, id, on) => `<span></span><label class="chk"><input type="checkbox" id="${id}" ${on ? 'checked' : ''}> ${esc(label)}</label>`;
const sec = t => `<div class="section-t full">${esc(t)}</div>`;
const val = (root, id) => root.querySelector('#' + id).value;
const ck = (root, id) => root.querySelector('#' + id).checked;
const num = (root, id) => parseInt(val(root, id), 10) || 0;

async function afterSave(r) {
  closeModal();
  if (r && r.needsRestart) {
    const n = r.activeCalls || 0;
    modal('Restart phone system?', n ? `<div class="note lock"><b>Restarting now cuts off ${n} call(s).</b></div>` : '<div class="note info">Saved. The change takes effect after a restart.</div>',
      `<button class="btn" data-close>Later</button><button class="btn primary" id="as-go">Restart now</button>`);
    $('#as-go').onclick = async () => { if (await act('/api/control/restart', {}, 'Restarting the phone system...')) closeModal(); };
  } else toast('Settings saved');
}
async function getSettings() {
  try { return await api('/api/admin/settings'); } catch (e) { toast(e.message, true); if (/locked/i.test(e.message)) refreshSession(); return null; }
}

async function openGeneral() {
  const s = await getSettings(); if (!s) return;
  const L = s.location, H = s.handset;
  tabsModal('Settings', [
    { name: 'Location', html: `
      ${fld('Country code', 'lo-cc', L.countryCode)}${fld('International access code', 'lo-ic', L.internationalCode)}
      ${fld('Long distance code', 'lo-ld', L.longDistanceCode)}${fld('Local area code', 'lo-ac', L.localAreaCode)}
      ${fld('Minimum digits for location lookup', 'lo-md', L.minDigits, 'number', 'min="3" max="15"')}
      ${fld('Interpret these numbers as caller number withheld', 'lo-wh', L.withheldNumbers, 'text', 'placeholder="comma separated"')}
` },
    { name: 'Handset', html: `
      ${chk('Handset enabled', 'hs-en', H.enabled)}${chk('Auto answer', 'hs-aa', H.autoAnswer)}
      <label for="hs-user">User @ domain</label><div style="display:flex;gap:6px;align-items:center"><input type="text" id="hs-user" value="${esc(H.user)}"> @ <input type="text" id="hs-dom" value="${esc(H.domain)}" placeholder="(any)"></div>
      ${fld('Password', 'hs-pw', '', 'password', `placeholder="${s.handsetHasPassword ? '(saved, leave blank to keep)' : '(none)'}" autocomplete="new-password"`)}
      ${s.handsetHasPassword ? chk('Remove the saved handset password', 'hs-clr', false) : ''}
      ${fld('Local port', 'hs-port', H.localPort, 'number')}
      ${fld('External IP Address', 'hs-ext', H.externalIp, 'text', 'placeholder="(blank)"')}
      <label>Registration</label><div class="ro">${esc((S.snap.devices || []).find(d => d.id === 'handset')?.status || '')}</div>` },
    { name: 'Screener', html: `
      ${fld('Screen port (web)', 'g-port', s.webPort, 'number')}
      ${fld('Keep log files for (days)', 'g-days', s.logDays, 'number')}
      ${chk('Save callers automatically: when a call ends, the name, location and point typed in Call Details are saved to that number', 'g-auto', s.autoSaveCallers !== false)}` }
  ], async b => {
    const [lo, hs, g] = b;
    await api('/api/admin/settings', { section: 'location', data: { countryCode: val(lo, 'lo-cc'), internationalCode: val(lo, 'lo-ic'), longDistanceCode: val(lo, 'lo-ld'), localAreaCode: val(lo, 'lo-ac'), minDigits: num(lo, 'lo-md'), withheldNumbers: val(lo, 'lo-wh') } });
    const hsData = { enabled: ck(hs, 'hs-en'), autoAnswer: ck(hs, 'hs-aa'), user: val(hs, 'hs-user'), domain: val(hs, 'hs-dom'), password: val(hs, 'hs-pw'), clearPassword: !!(hs.querySelector('#hs-clr') && ck(hs, 'hs-clr')), localPort: num(hs, 'hs-port'), externalIp: val(hs, 'hs-ext') };
    const changed = JSON.stringify([hsData.enabled, hsData.autoAnswer, hsData.user, hsData.domain, hsData.localPort, hsData.externalIp]) !== JSON.stringify([H.enabled, H.autoAnswer, H.user, H.domain, H.localPort, H.externalIp]) || hsData.password || hsData.clearPassword;
    let r = null;
    if (changed) r = await api('/api/admin/settings', { section: 'handset', data: hsData });
    const newPort = num(g, 'g-port');
    await api('/api/admin/settings', { section: 'general', data: { webPort: newPort, logDays: num(g, 'g-days'), autoSaveCallers: ck(g, 'g-auto') } });
    if (newPort !== s.webPort) { closeModal(); modal('Screen port changed', `<p style="margin:0">http://${esc(location.hostname)}:${newPort}/</p>`); return; }
    afterSave(r);
  });
}

async function openSIP() {
  const s = await getSettings(); if (!s) return;
  const status = id => ((S.snap && S.snap.providers) || []).find(p => p.id === id)?.status || '';
  const total = s.providers.reduce((n, p) => n + (p.enabled ? p.lines : 0), 0);
  const m = modal('SIP Account settings', `
    <div class="settabs" role="tablist"><button class="tab" role="tab" data-t="0" aria-selected="true">Accounts</button><button class="tab" role="tab" data-t="1" aria-selected="false">NAT/Firewall</button></div>
    <div id="sip-t0" style="padding-top:14px">
      <div class="acct">${s.providers.map(p => `<div><div class="nm">${esc(p.name)}</div><div class="sub">${p.lines} line${p.lines === 1 ? '' : 's'} · ${esc(p.enabled ? (status(p.id) || (p.server && p.username ? '' : 'Not set up')) : 'Disabled')}</div></div>
        <button class="btn" data-edit="${esc(p.id)}">Edit</button><button class="btn" data-rm="${esc(p.id)}">Remove</button>`).join('') || '<div class="muted">No accounts</div>'}</div>
      <div style="margin-top:14px"><button class="btn primary" id="sip-add" ${total >= 12 ? 'disabled' : ''}>Add account</button> <span class="small muted">${total} of 12 lines</span></div>
    </div>
    <div id="sip-t1" class="form" style="padding-top:14px" hidden>
      ${fld('Local SIP port', 'n-port', s.audio.localSipPort, 'number')}
      ${fld('This PC\'s network address', 'n-ip', s.audio.localIp, 'text', 'placeholder="automatic"')}
      ${fld('External IP Address', 'n-ext', s.audio.externalIp, 'text', 'placeholder="(blank)"')}
      <span></span><div><button class="btn primary" id="nat-save">Save</button></div>
    </div><div class="err-text" id="sip-err"></div>`, null, true);
  m.querySelectorAll('[data-t]').forEach(b => b.onclick = () => {
    m.querySelectorAll('[data-t]').forEach(x => x.setAttribute('aria-selected', x === b));
    $('#sip-t0').hidden = b.dataset.t !== '0'; $('#sip-t1').hidden = b.dataset.t !== '1';
  });
  const err = e => { $('#sip-err').textContent = e.message; };
  $('#sip-add').onclick = () => openAddAccount();
  m.querySelectorAll('[data-edit]').forEach(b => b.onclick = () => openEditAccount(s, s.providers.find(p => p.id === b.dataset.edit)));
  m.querySelectorAll('[data-rm]').forEach(b => b.onclick = () => {
    const p = s.providers.find(x => x.id === b.dataset.rm);
    modal('Remove ' + p.name, `<div class="note lock">Remove the account "${esc(p.name)}" and its ${p.lines} line${p.lines === 1 ? '' : 's'}?</div><div class="err-text" id="rm-err"></div>`,
      '<button class="btn" data-close>Cancel</button><button class="btn danger" id="rm-go">Remove</button>');
    $('#rm-go').onclick = async () => { try { afterSave(await api('/api/admin/settings', { section: 'sip-remove', data: { id: p.id } })); } catch (e) { $('#rm-err').textContent = e.message; } };
  });
  $('#nat-save').onclick = async () => {
    const r = $('#sip-t1');
    try { afterSave(await api('/api/admin/settings', { section: 'nat', data: { localSipPort: num(r, 'n-port'), localIp: val(r, 'n-ip'), externalIp: val(r, 'n-ext') } })); } catch (e) { err(e); }
  };
}
function openAddAccount() {
  modal('Add account', `<div class="form">${fld('Account name', 'aa-name', '', 'text', 'maxlength="40" autocomplete="off"')}${fld('Lines', 'aa-lines', 1, 'number', 'min="1" max="12"')}</div><div class="err-text" id="aa-err"></div>`,
    '<button class="btn" data-close>Cancel</button><button class="btn primary" id="aa-go">Add</button>');
  $('#aa-go').onclick = async () => {
    try {
      await api('/api/admin/settings', { section: 'sip-add', data: { name: $('#aa-name').value, lines: +$('#aa-lines').value } });
      const s = await getSettings(); if (!s) return;
      openEditAccount(s, s.providers[s.providers.length - 1]);
    } catch (e) { $('#aa-err').textContent = e.message; }
  };
}
function openEditAccount(s, p) {
  if (!p) return;
  tabsModal(p.name, [{ name: 'Account', html: `
    ${sec('Display')}
    ${chk('Enabled', 'p-en', p.enabled)}
    ${fld('Account name', 'p-name', p.name)}
    ${fld('Lines', 'p-lines', p.lines, 'number', 'min="1" max="12"')}
    ${fld('Line label', 'p-label', p.lineLabel)}
    ${sec('SIP Server')}
    ${fld('Server (registrar)', 'p-server', p.server)}
    ${fld('User name', 'p-user', p.username, 'text', 'autocomplete="off"')}
    ${fld('Auth user name', 'p-auth', p.authUser, 'text', 'placeholder="(same as user name)" autocomplete="off"')}
    ${fld('Password', 'p-pw', '', 'password', `autocomplete="new-password" placeholder="${p.hasPassword ? '(saved, leave blank to keep)' : ''}"`)}
    ${fld('Domain / realm', 'p-domain', p.domain, 'text', 'placeholder="(same as server)"')}
    ${fld('Outbound proxy', 'p-proxy', p.proxy, 'text', 'placeholder="(none)"')}
    ${chk('Register', 'p-reg', p.register)}
    ${fld('Register every (seconds)', 'p-regs', p.registerSecs, 'number')}
    ${fld('Caller ID number for outgoing calls', 'p-cid', p.callerId, 'text', 'placeholder="(provider default)"')}
    ${fld('This number (DID)', 'p-did', p.phoneNumber, 'text', 'placeholder="(optional)"')}
    ${sec('Number Rules')}
    ${chk('Add a 1 to 10-digit numbers when dialing out', 'p-add1', p.addOneTo10Digits)}
    ${chk('Strip +1 from incoming numbers', 'p-strip', p.stripPlusOneInbound)}` }], async b => {
    const r = b[0];
    afterSave(await api('/api/admin/settings', { section: 'sip-edit', data: { id: p.id, enabled: ck(r, 'p-en'), lines: num(r, 'p-lines'), lineLabel: val(r, 'p-label'), name: val(r, 'p-name'),
      server: val(r, 'p-server'), username: val(r, 'p-user'), authUser: val(r, 'p-auth'), password: val(r, 'p-pw'), domain: val(r, 'p-domain'), proxy: val(r, 'p-proxy'),
      register: ck(r, 'p-reg'), registerSecs: num(r, 'p-regs'), callerId: val(r, 'p-cid'), phoneNumber: val(r, 'p-did'), maxJitterMs: p.maxJitterMs,
      addOneTo10Digits: ck(r, 'p-add1'), stripPlusOneInbound: ck(r, 'p-strip') } }));
  });
}

async function openAudio() {
  const s = await getSettings(); if (!s) return;
  const a = s.audio;
  const chkRes = await api('/api/admin/audiocheck').catch(() => ({ devices: [] }));
  const devs = chkRes.devices || [];
  const pick = (id, cur, input) => {
    const names = [...new Set(devs.filter(d => input ? d.inputs > 0 : d.outputs > 0).map(d => d.name))];
    if (cur && !names.includes(cur)) names.unshift(cur);
    if (!devs.length) return `<input type="text" id="${id}" value="${esc(cur)}">`;
    // A real dropdown: a text box with suggestions only shows names matching what's already typed.
    return `<select id="${id}">${cur ? '' : '<option value="" selected>(choose)</option>'}${names.map(n => `<option value="${esc(n)}" ${n === cur ? 'selected' : ''}>${esc(n)}</option>`).join('')}</select>`;
  };
  tabsModal('Audio settings', [{ name: 'Devices', html: `
    ${sec('Device 1')}
    ${chk('Device 1 enabled', 'a-en', a.device1.enabled)}
    <label for="a-out">Output channel (to the console)</label>${pick('a-out', a.device1.output, false)}
    <label for="a-in">Input channel (mix-minus)</label>${pick('a-in', a.device1.input, true)}
    ${sec('Music on Hold')}
    <label for="a-moh">Music on Hold input (program)</label>${pick('a-moh', a.musicOnHold, true)}
    ${sec('Audio')}
    <label for="a-pkt">Send packet size</label><select id="a-pkt">${[10, 20, 30, 40].map(v => `<option ${v === a.packetMs ? 'selected' : ''}>${v}</option>`).join('')}</select>
    <label>Audio port range</label><div style="display:flex;gap:6px;align-items:center"><input type="number" id="a-r1" value="${a.rtpPortStart}"> to <input type="number" id="a-r2" value="${a.rtpPortEnd}"></div>
    ${devs.length ? '' : `<div class="note full">${esc(chkRes.error || 'Phones off: no device list.')}</div>`}` }],
  async b => {
    const r = b[0];
    afterSave(await api('/api/admin/settings', { section: 'audio', data: { device1: { enabled: ck(r, 'a-en'), output: val(r, 'a-out'), input: val(r, 'a-in') }, musicOnHold: val(r, 'a-moh'), packetMs: +val(r, 'a-pkt'), rtpPortStart: num(r, 'a-r1'), rtpPortEnd: num(r, 'a-r2') } }));
  });
}

async function openAudioCheck() {
  let c;
  try { c = await api('/api/admin/audiocheck'); } catch (e) { toast(e.message, true); return; }
  modal('Check audio connections', `
    ${c.error ? `<div class="note">${esc(c.error)}</div>` : ''}
    <div class="kv"><span>Device 1</span><span>${esc(c.device1 || '-')}</span><span>Music on Hold</span><span>${esc(c.moh || '-')}</span></div>
    <div class="tablewrap"><table class="devtable"><thead><tr><th>#</th><th>Windows sound device</th><th>Type</th><th>In</th><th>Out</th></tr></thead><tbody>
    ${(c.devices || []).map(d => `<tr><td class="mono">${d.id}</td><td>${esc(d.name)}</td><td>${esc(d.hostApi)}</td><td>${d.inputs}</td><td>${d.outputs}</td></tr>`).join('') || '<tr><td colspan="5" class="muted">No devices listed.</td></tr>'}
    </tbody></table></div>`, null, true);
}

async function openLogs() {
  let r;
  try { r = await api('/api/admin/logs'); } catch (e) { toast(e.message, true); return; }
  modal('Config/log files', `
    <div class="kv"><span>Folder</span><span class="mono">${esc(r.folder)}</span></div>
    <div style="display:flex;gap:8px;flex-wrap:wrap"><a class="btn primary" href="/api/admin/logs.zip?days=3" download>Download last 3 days (zip)</a><a class="btn" href="/api/admin/logs.zip?days=14" download>Last 14 days</a></div>
    <div class="tablewrap" style="max-height:260px"><table><thead><tr><th>File</th><th>Changed</th><th>Size</th></tr></thead><tbody>
    ${(r.files || []).slice(0, 60).map(f => `<tr><td class="mono">${esc(f.name)}</td><td>${esc(f.mod)}</td><td>${Math.ceil(f.size / 1024)} KB</td></tr>`).join('')}
    </tbody></table></div>`, null, true);
}


async function openLineTest() {
  const m = modal('Line test', `<p style="margin:0 0 10px">Rings one test call on a free line and checks, in about 20 seconds:</p>
    <ol style="margin:0 0 10px;padding-left:20px"><li>On hold: does the caller hear program?</li><li>On Device 1: does the caller hear the mix-minus, without hearing themselves?</li></ol>
    <div class="note info">The test caller beeps on Device 1's output for about 8 seconds. Listen in cue or preview, and keep that fader off the air.</div>
    <div id="lt-out"></div><div class="err-text" id="lt-err"></div>`,
    '<button class="btn" data-close>Close</button><button class="btn primary" id="lt-go">Run line test</button>');
  $('#lt-go').onclick = async () => {
    const b = $('#lt-go'); b.disabled = true; b.textContent = 'Testing...'; $('#lt-err').textContent = ''; $('#lt-out').innerHTML = '';
    try {
      const r = await api('/api/admin/linetest', {});
      const word = (st, db) => st === 'ok' ? `<span class="pill ok">Heard audio</span> <span class="small muted">${db} dB</span>` : st === 'silent' ? '<span class="pill bad">Silent</span>' : '<span class="pill bad">Not set up</span>';
      $('#lt-out').innerHTML = `<div class="kv" style="margin-top:12px">
        <span>Account / line</span><span>${esc(r.account)} · line ${r.line}</span>
        <span>On hold</span><span>${word(r.hold, r.holdDb)}</span>
        <span>On Device 1</span><span>${word(r.device1, r.device1Db)}</span>
        <span>Echo</span><span>${r.echo ? '<span class="pill bad">Caller hears themselves</span>' : '<span class="pill ok">None found</span>'}</span>
        <span>Recording</span><span><audio controls preload="none" src="/api/admin/testrecordings?name=${encodeURIComponent(r.recording)}"></audio></span></div>
        ${r.notes.length ? `<div class="note lock" style="margin-top:10px">${r.notes.map(esc).join('<br>')}</div>` : '<div class="note info" style="margin-top:10px">All good. Did you hear the beeps on Device 1? If yes, the line works both ways.</div>'}`;
    } catch (e) { $('#lt-err').textContent = e.message; }
    b.disabled = false; b.textContent = 'Run again';
  };
}

async function openUpdates() {
  let st; try { st = await api('/api/admin/updates'); } catch (e) { toast(e.message, true); return; }
  const last = st.last ? `<div class="note ${st.last.ok ? 'info' : 'lock'}">Last update (${esc(st.last.time)}): ${esc(st.last.message)}</div>` : '';
  modal('Updates', `<div class="kv"><span>Installed</span><span><b>${esc(st.version)}</b></span><span>Source</span><span class="mono small">${esc(st.source ? 'github.com/' + st.source : '(none)')}</span></div>
    ${last}
    <p class="small muted" style="margin:10px 0">Screener only contacts GitHub when you click Check. Updating keeps all settings, SIP accounts, call history, saved callers and logs. Screener restarts during an update (about 30 seconds) and cuts off any calls.</p>
    <div class="section-t">Go back</div>
    ${st.saved.length ? `<div style="display:flex;gap:10px;align-items:center;flex-wrap:wrap;margin:4px 0 6px"><button class="btn primary" data-restore="${esc(st.saved[0])}">Go back to ${esc(st.saved[0])} (previous version)</button><span class="small muted">Saved on this PC, no download needed.</span></div>
      ${st.saved.slice(1).map(v => `<div style="display:flex;gap:8px;align-items:center;margin:4px 0"><span class="small">Also saved: ${esc(v)}</span><button class="btn sm" data-restore="${esc(v)}">Go back to ${esc(v)}</button></div>`).join('')}`
      : '<p class="small muted" style="margin:4px 0">No earlier version is saved on this PC yet (one is saved each time you update). Older versions from Check for updates can also be installed with "Go back to this".</p>'}
    <div style="margin-top:12px"><button class="btn primary" id="up-check">Check for updates</button></div>
    <div id="up-list"></div><div class="err-text" id="up-err"></div>`, null, true);
  const run = async (action, version) => {
    const calls = (S.snap && S.snap.lines || []).filter(l => l.state !== 'idle').length;
    const verb = action === 'install' ? 'Install ' + version : 'Go back to ' + version;
    if (!confirm(verb + '?' + (calls ? '\n\n' + calls + ' call(s) on the lines will be CUT OFF.' : '') + '\n\nScreener restarts for about 30 seconds.')) return;
    $('#up-err').textContent = ''; $('#up-list').innerHTML = `<div class="note info">${esc(verb)}: downloading and checking... Don't close Screener.</div>`;
    try {
      await api('/api/admin/updates', { action, version, cutCalls: true });
      $('#up-list').innerHTML = '<div class="note info">Checked. Screener is restarting with the new version. This screen reconnects by itself; you may need to unlock Admin again.</div>';
    } catch (e) { $('#up-list').innerHTML = ''; $('#up-err').textContent = e.message; }
  };
  document.querySelectorAll('[data-restore]').forEach(b => b.onclick = () => run('restore', b.dataset.restore));
  $('#up-check').onclick = async () => {
    $('#up-err').textContent = ''; $('#up-list').innerHTML = '<div class="small muted">Checking GitHub...</div>';
    try {
      const r = await api('/api/admin/updates', { action: 'check' });
      const rels = r.releases || [];
      $('#up-list').innerHTML = rels.length ? `<div class="tablewrap" style="max-height:320px;margin-top:10px"><table><tbody>${rels.map((x, i) => `<tr><td><b>${esc(x.version)}</b>${x.prerelease ? ' <span class="small muted">(test)</span>' : ''}<div class="small muted">${esc(x.date)}</div></td>
        <td class="small" style="white-space:pre-wrap">${esc((x.notes || '').slice(0, 600))}${x.why ? `<div class="muted">${esc(x.why)}</div>` : ''}</td>
        <td class="nowrap">${x.installed ? '<span class="pill ok">Installed</span>' : x.usable ? `<button class="btn sm ${cmpV(x.version, st.version) > 0 ? 'primary' : ''}" data-inst="${i}">${cmpV(x.version, st.version) > 0 ? 'Install' : 'Go back to this'}</button>` : ''}</td></tr>`).join('')}</tbody></table></div>` : '<div class="small muted">No releases found.</div>';
      document.querySelectorAll('[data-inst]').forEach(b => b.onclick = () => run('install', rels[+b.dataset.inst].version));
    } catch (e) { $('#up-list').innerHTML = ''; $('#up-err').textContent = e.message; }
  };
}
function cmpV(a, b) { const x = a.split('.').map(Number), y = b.split('.').map(Number); for (let i = 0; i < 3; i++) if (x[i] !== y[i]) return x[i] > y[i] ? 1 : -1; return 0; }

function openBackup() {
  modal('Settings backup', `<div class="section-t">Save a backup</div>
    <p class="small muted" style="margin:0 0 8px">One file with all settings, SIP accounts and saved callers. Keep it off this PC (USB stick or shared drive).</p>
    <div class="form">
      <label for="bk-pw">Backup password</label><input type="password" id="bk-pw" autocomplete="new-password" placeholder="(optional) needed to include SIP logins">
      <span></span><label class="chk"><input type="checkbox" id="bk-hist"> Include call history</label>
      <span></span><div><button class="btn primary" id="bk-go">Download backup</button></div>
    </div>
    <div class="section-t" style="margin-top:16px">Restore from a backup</div>
    <p class="small muted" style="margin:0 0 8px">This PC's Admin, Host and Screener passwords stay as they are. The phone system restarts.</p>
    <div class="form"><label for="rs-file">Backup file</label><input type="file" id="rs-file" accept=".json,application/json"></div>
    <div id="rs-sum"></div><div class="err-text" id="bk-err"></div>`, null, true);
  $('#bk-go').onclick = async () => {
    $('#bk-err').textContent = '';
    try {
      const res = await fetch('/api/admin/backup', { method: 'POST', headers: { 'X-PS': '1', 'Content-Type': 'application/json' }, body: JSON.stringify({ password: $('#bk-pw').value, history: $('#bk-hist').checked }) });
      if (!res.ok) throw new Error((await res.json().catch(() => ({}))).error || 'Backup failed');
      const blob = await res.blob(); const a = document.createElement('a');
      a.href = URL.createObjectURL(blob); a.download = 'screener-backup-' + new Date().toISOString().slice(0, 10) + '.json';
      document.body.appendChild(a); a.click(); a.remove(); setTimeout(() => URL.revokeObjectURL(a.href), 5000);
      toast($('#bk-pw').value ? 'Backup saved (with SIP logins)' : 'Backup saved (without SIP logins)');
    } catch (e) { $('#bk-err').textContent = e.message; }
  };
  let data = '';
  $('#rs-file').onchange = async () => {
    $('#bk-err').textContent = ''; $('#rs-sum').innerHTML = '';
    const f = $('#rs-file').files[0]; if (!f) return;
    data = await f.text();
    try {
      const sm = await api('/api/admin/restore', { action: 'preview', data });
      $('#rs-sum').innerHTML = `<div class="kv" style="margin-top:10px"><span>Made</span><span>${esc(sm.created)} · ${esc(sm.app)}</span>
        <span>SIP accounts</span><span>${esc(sm.accounts.join(', ') || '(none)')}</span>
        <span>SIP logins</span><span>${sm.hasLogins ? 'Included (needs the backup password)' : 'Not included: accounts with the same name keep this PC\'s logins'}</span></div>
        <div class="form" style="margin-top:8px">
        ${sm.hasLogins ? '<label for="rs-pw">Backup password</label><input type="password" id="rs-pw" autocomplete="off" placeholder="(blank = keep this PC\'s logins)">' : ''}
        <span></span><label class="chk"><input type="checkbox" id="rs-dir" ${sm.directory ? 'checked' : 'disabled'}> Replace saved callers (${sm.directory} entries)</label>
        <span></span><label class="chk"><input type="checkbox" id="rs-hist" ${sm.history ? '' : 'disabled'}> Replace the call history (${sm.history} calls)</label>
        <span></span><div><button class="btn danger" id="rs-go">Restore</button></div></div>`;
      $('#rs-go').onclick = async () => {
        const calls = (S.snap && S.snap.lines || []).filter(l => l.state !== 'idle').length;
        if (!confirm('Restore these settings?' + (calls ? '\n\n' + calls + ' call(s) on the lines will be CUT OFF.' : '') + '\n\nThe phone system restarts.')) return;
        try {
          await api('/api/admin/restore', { action: 'apply', data, password: ($('#rs-pw') || {}).value || '', directory: $('#rs-dir').checked, history: $('#rs-hist').checked, cutCalls: true });
          closeModal(); toast('Settings restored. The phone system is restarting.'); loadDir();
        } catch (e) { $('#bk-err').textContent = e.message; }
      };
    } catch (e) { $('#bk-err').textContent = e.message; }
  };
}

/* ---------------- clock ---------------- */
function updateTimers() {
  if (S.snap) for (const l of S.snap.lines || []) {
    const el = document.getElementById('line-' + l.n); if (!el) continue;
    const tm = el.querySelector('.tm'); if (!tm) continue;
    const t = l.state === 'idle' ? '' : fmt(l.stateSince) + ' / ' + fmt(l.callStart);
    if (tm.textContent !== t) tm.textContent = t;
  }
}
function tick() {
  updateTimers();
  // A failed call's note goes away after a while with no new snapshot: redraw then.
  const fsig = S.snap ? (S.snap.lines || []).map(l => failedNow(l) ? 1 : 0).join('') : '';
  if (S.failSig !== undefined && fsig !== S.failSig) renderPanels();
  S.failSig = fsig;
  const c = new Date();
  $('#tbClock').textContent = c.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
  const bc = $('#bigclock'); if (bc) bc.textContent = c.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', second: '2-digit' });
  if (S.styleShown === 'desk') {
    $('#dcTime').textContent = c.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', second: '2-digit' });
    $('#dcDate').textContent = c.toLocaleDateString([], { weekday: 'short', month: 'short', day: 'numeric' });
  }
}
setInterval(tick, 1000);

/* ---------------- start ---------------- */
renderDock();
checkSession();
})();
