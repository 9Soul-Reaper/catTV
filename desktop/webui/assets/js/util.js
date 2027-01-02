// Small DOM + formatting helpers shared by the whole client. No framework:
// startup stays under 10ms and the whole UI bundle is < 90 KB gzipped.

export const $ = (sel, root = document) => root.querySelector(sel);
export const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));

export function esc(v) {
  return String(v ?? '')
    .replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;').replaceAll("'", '&#39;');
}

export function normTitle(s) {
  return String(s || '').toLowerCase().replace(/[^\p{L}\p{N}]+/gu, '');
}

// catTV brand mark: a little amber cat whose face is a tiny TV showing play.
// Shared by the sidebar brand, the boot screen and the logo icon.
export const MARK_BODY = '<rect width="64" height="64" rx="15" fill="#17110C"/><g fill="none" stroke="#F3A651" stroke-width="1.8" stroke-linecap="round" opacity=".9"><path d="M10.5 35.5 3 33"/><path d="M10.5 40.5 2.5 41"/><path d="M10.5 45.5 3.5 49"/><path d="M53.5 35.5 61 33"/><path d="M53.5 40.5 61.5 41"/><path d="M53.5 45.5 60.5 49"/></g><g fill="#F2A75E" stroke="#F2A75E" stroke-width="2.6" stroke-linejoin="round"><path d="M17.5 25.5 16 10.5 28 19.5Z"/><path d="M46.5 25.5 48 10.5 36 19.5Z"/></g><rect x="11.5" y="20" width="41" height="34" rx="14" fill="#F2A75E"/><rect x="19" y="26.5" width="26" height="21" rx="7" fill="#1A120B"/><path d="M29 32 38.5 37 29 42Z" fill="#FFC680" stroke="#FFC680" stroke-width="2.4" stroke-linejoin="round"/>';

const ICONS = {
  home: '<path d="M3 10.7 12 3l9 7.7"/><path d="M5.2 9.6V21h13.6V9.6"/><path d="M9.5 21v-6.2h5V21"/>',
  compass: '<circle cx="12" cy="12" r="9"/><path d="m15.6 8.4-2.1 5.1-5.1 2.1 2.1-5.1 5.1-2.1Z"/>',
  bookmark: '<path d="M6.2 3.5h11.6a1 1 0 0 1 1 1V21l-6.8-3.9L5.2 21V4.5a1 1 0 0 1 1-1Z"/>',
  tv: '<rect x="3" y="6.8" width="18" height="12.2" rx="2.6"/><path d="m8.2 2.8 3.8 4 3.8-4"/>',
  layers: '<path d="m12 3 9 5-9 5-9-5 9-5Z"/><path d="m3 12 9 5 9-5"/><path d="m3 16 9 5 9-5"/>',
  sliders: '<path d="M4 6h9"/><path d="M18.5 6H20"/><circle cx="16" cy="6" r="2.2"/><path d="M4 12h2"/><circle cx="8.5" cy="12" r="2.2"/><path d="M11 12h9"/><path d="M4 18h7"/><circle cx="13.5" cy="18" r="2.2"/><path d="M16 18h4"/>',
  lock: '<rect x="5" y="10.5" width="14" height="10" rx="2.4"/><path d="M8 10.5V8a4 4 0 0 1 8 0v2.5"/><circle cx="12" cy="15.5" r="1.1" fill="currentColor" stroke="none"/>',
  unlock: '<rect x="5" y="10.5" width="14" height="10" rx="2.4"/><path d="M8 10.5V8a4 4 0 0 1 7.5-1.9"/>',
  pin: '<path d="M12 3.2v3.6"/><path d="M8.2 6.8h7.6l1.7 5.4H6.5l1.7-5.4Z"/><path d="M12 12.2V21"/>',
  'pin-off': '<path d="M12 3.2v3.6"/><path d="M8.2 6.8h7.6l1.7 5.4H6.5l1.7-5.4Z"/><path d="M12 12.2V21"/><path d="M4 4l16 16"/>',
  quality: '<path d="M4 6h16"/><path d="M4 12h10"/><path d="M4 18h7"/><path d="m15 14 3 3 3-3"/><path d="M18 17V9"/>',
  pip: '<rect x="3" y="5" width="18" height="14" rx="3"/><rect x="12" y="11" width="7" height="5.5" rx="1.4" fill="currentColor" stroke="none"/>',
  restore: '<rect x="4" y="4" width="16" height="16" rx="3"/><path d="M9 10H6.5V7.5"/><path d="M6.8 9.8 10 6.6"/><path d="m15 14-3 3"/><path d="M12 17h2.6v-2.6"/>',
  search: '<circle cx="11" cy="11" r="7"/><path d="m20 20-3.6-3.6"/>',
  'arrow-left': '<path d="M19 12H5"/><path d="m11 18-6-6 6-6"/>',
  'arrow-right': '<path d="M5 12h14"/><path d="m13 6 6 6-6 6"/>',
  'chevron-left': '<path d="m15 5-7 7 7 7"/>',
  'chevron-right': '<path d="m9 5 7 7-7 7"/>',
  'chevron-down': '<path d="m5 9 7 7 7-7"/>',
  'chevron-up': '<path d="m5 15 7-7 7 7"/>',
  play: '<path d="M8 5.2v13.6L19.2 12 8 5.2Z" fill="currentColor" stroke="none"/>',
  pause: '<rect x="6.2" y="5" width="4" height="14" rx="1.2" fill="currentColor" stroke="none"/><rect x="13.8" y="5" width="4" height="14" rx="1.2" fill="currentColor" stroke="none"/>',
  'skip-back': '<path d="M19 5.2v13.6L8.2 12 19 5.2Z" fill="currentColor" stroke="none"/><path d="M5 5v14"/>',
  'skip-forward': '<path d="M5 5.2v13.6L15.8 12 5 5.2Z" fill="currentColor" stroke="none"/><path d="M19 5v14"/>',
  volume: '<path d="M4 9.4v5.2h3.4L12 18.3V5.7L7.4 9.4H4Z"/><path d="M15.6 8.6a4.8 4.8 0 0 1 0 6.8"/><path d="M18.3 6a8.5 8.5 0 0 1 0 12"/>',
  'volume-1': '<path d="M4 9.4v5.2h3.4L12 18.3V5.7L7.4 9.4H4Z"/><path d="M15.6 8.6a4.8 4.8 0 0 1 0 6.8"/>',
  'volume-x': '<path d="M4 9.4v5.2h3.4L12 18.3V5.7L7.4 9.4H4Z"/><path d="m16 9.5 5 5"/><path d="m21 9.5-5 5"/>',
  maximize: '<path d="M8.5 3.5H5a1.5 1.5 0 0 0-1.5 1.5v3.5"/><path d="M15.5 3.5H19A1.5 1.5 0 0 1 20.5 5v3.5"/><path d="M8.5 20.5H5A1.5 1.5 0 0 1 3.5 19v-3.5"/><path d="M15.5 20.5H19a1.5 1.5 0 0 0 1.5-1.5v-3.5"/>',
  minimize: '<path d="M8.5 3.5V7A1.5 1.5 0 0 1 7 8.5H3.5"/><path d="M20.5 8.5H17A1.5 1.5 0 0 1 15.5 7V3.5"/><path d="M3.5 15.5H7A1.5 1.5 0 0 1 8.5 17v3.5"/><path d="M15.5 17a1.5 1.5 0 0 1 1.5-1.5h3.5"/>',
  captions: '<rect x="3" y="5" width="18" height="14" rx="2.6"/><path d="M7 10.6h4.2"/><path d="M13.2 10.6H17"/><path d="M7 14.2h6.4"/><path d="M15.4 14.2H17"/>',
  message: '<path d="M4 5.6h16a1.4 1.4 0 0 1 1.4 1.4v9.4a1.4 1.4 0 0 1-1.4 1.4H9.2L4.4 21v-3.2H4a1.4 1.4 0 0 1-1.4-1.4V7A1.4 1.4 0 0 1 4 5.6Z"/><path d="M7.5 10.5h9"/><path d="M7.5 14h5.5"/>',
  send: '<path d="M21 3 10.2 13.8"/><path d="m21 3-7 18-4.1-7.2L2.7 9.7 21 3Z"/>',
  shield: '<path d="M12 3 5 6v5.2c0 4.3 2.9 7.8 7 9.8 4.1-2 7-5.5 7-9.8V6l-7-3Z"/><path d="m9 12.1 2.2 2.2 4.2-4.4"/>',
  'shield-alert': '<path d="M12 3 5 6v5.2c0 4.3 2.9 7.8 7 9.8 4.1-2 7-5.5 7-9.8V6l-7-3Z"/><path d="M12 8v4.4"/><path d="M12 15.6v.1"/>',
  list: '<path d="M8.5 6h12"/><path d="M8.5 12h12"/><path d="M8.5 18h12"/><circle cx="4" cy="6" r="1.15" fill="currentColor" stroke="none"/><circle cx="4" cy="12" r="1.15" fill="currentColor" stroke="none"/><circle cx="4" cy="18" r="1.15" fill="currentColor" stroke="none"/>',
  refresh: '<path d="M20 11a8 8 0 0 0-14.6-4.3L3.5 9"/><path d="M3.5 4v5h5"/><path d="M4 13a8 8 0 0 0 14.6 4.3l1.9-2.3"/><path d="M20.5 20v-5h-5"/>',
  plus: '<path d="M12 5v14"/><path d="M5 12h14"/>',
  minus: '<path d="M5 12h14"/>',
  x: '<path d="m6 6 12 12"/><path d="M18 6 6 18"/>',
  check: '<path d="m5 12.5 4.5 4.5L19 7.5"/>',
  'check-circle': '<circle cx="12" cy="12" r="9"/><path d="m8 12.3 2.8 2.8L16.2 9.5"/>',
  trash: '<path d="M4 7h16"/><path d="M9 7V4.5h6V7"/><path d="M6.5 7 7.4 20h9.2L17.5 7"/><path d="M10 11v5"/><path d="M14 11v5"/>',
  info: '<circle cx="12" cy="12" r="9"/><path d="M12 11v5.5"/><path d="M12 7.6v.1"/>',
  alert: '<path d="M12 3 2.6 20h18.8L12 3Z"/><path d="M12 9.2v4.8"/><path d="M12 17v.1"/>',
  link: '<path d="M10 13.5a4.5 4.5 0 0 0 6.4.3l2.3-2.3a4.5 4.5 0 0 0-6.4-6.4l-1.3 1.3"/><path d="M14 10.5a4.5 4.5 0 0 0-6.4-.3l-2.3 2.3a4.5 4.5 0 0 0 6.4 6.4l1.3-1.3"/>',
  external: '<path d="M14 4h6v6"/><path d="M20 4 11 13"/><path d="M19 14v5a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 5 19V8a1.5 1.5 0 0 1 1.5-1.5H11"/>',
  download: '<path d="M12 4v11"/><path d="m7.5 11 4.5 4.5 4.5-4.5"/><path d="M5 20h14"/>',
  upload: '<path d="M12 16V5"/><path d="m7.5 9.2 4.5-4.5 4.5 4.5"/><path d="M5 20h14"/>',
  sun: '<circle cx="12" cy="12" r="4"/><path d="M12 2.8v2"/><path d="M12 19.2v2"/><path d="m4.9 4.9 1.4 1.4"/><path d="m17.7 17.7 1.4 1.4"/><path d="M2.8 12h2"/><path d="M19.2 12h2"/><path d="m4.9 19.1 1.4-1.4"/><path d="m17.7 6.3 1.4-1.4"/>',
  moon: '<path d="M20.2 14.2A8.3 8.3 0 0 1 9.8 3.8a8.4 8.4 0 1 0 10.4 10.4Z"/>',
  monitor: '<rect x="3" y="4.5" width="18" height="12.5" rx="2.2"/><path d="M8.5 20.5h7"/><path d="M12 17v3.5"/>',
  heart: '<path d="M12 20.6s-7.4-4.5-9.2-9.1A5.15 5.15 0 0 1 12 6.7a5.15 5.15 0 0 1 9.2 4.8c-1.8 4.6-9.2 9.1-9.2 9.1Z"/>',
  'heart-fill': '<path d="M12 20.6s-7.4-4.5-9.2-9.1A5.15 5.15 0 0 1 12 6.7a5.15 5.15 0 0 1 9.2 4.8c-1.8 4.6-9.2 9.1-9.2 9.1Z" fill="currentColor" stroke="none"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7.2V12l3.2 2"/>',
  film: '<rect x="3" y="4.5" width="18" height="15" rx="2.2"/><path d="M7.5 4.5v15"/><path d="M16.5 4.5v15"/><path d="M3 9.5h4.5"/><path d="M3 14.5h4.5"/><path d="M16.5 9.5H21"/><path d="M16.5 14.5H21"/>',
  wifi: '<path d="M3 9.5a13.4 13.4 0 0 1 18 0"/><path d="M6.5 13a8.2 8.2 0 0 1 11 0"/><path d="M9.8 16.4a3.2 3.2 0 0 1 4.4 0"/><circle cx="12" cy="19.4" r="1" fill="currentColor" stroke="none"/>',
  folder: '<path d="M3 7.5A2 2 0 0 1 5 5.5h4l2 2.2h8a2 2 0 0 1 2 2v7.8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7.5Z"/>',
  palette: '<path d="M12 3a9 9 0 1 0 0 18c1.3 0 2-.8 2-1.7 0-.8-.5-1.3-.5-2.1 0-.9.7-1.6 1.7-1.6h2A4 4 0 0 0 21 11.6C21 6.8 17 3 12 3Z"/><circle cx="7.8" cy="11.5" r="1.1" fill="currentColor" stroke="none"/><circle cx="10.3" cy="7.7" r="1.1" fill="currentColor" stroke="none"/><circle cx="14.7" cy="7.7" r="1.1" fill="currentColor" stroke="none"/><circle cx="17" cy="11.5" r="1.1" fill="currentColor" stroke="none"/>',
  database: '<ellipse cx="12" cy="5.5" rx="8" ry="3"/><path d="M4 5.5v6c0 1.7 3.6 3 8 3s8-1.3 8-3v-6"/><path d="M4 11.5v6c0 1.7 3.6 3 8 3s8-1.3 8-3v-6"/>',
  cache: '<rect x="4" y="4" width="16" height="16" rx="2.5"/><path d="M8 9h8"/><path d="M8 13h8"/><path d="M8 17h5"/>',
  trophy: '<path d="M8 4h8v5.5a4 4 0 0 1-8 0V4Z"/><path d="M8 5.5H5.2v1.2A3.2 3.2 0 0 0 8 9.8"/><path d="M16 5.5h2.8v1.2A3.2 3.2 0 0 1 16 9.8"/><path d="M12 13.5V17"/><path d="M8.2 20h7.6"/><path d="M9.6 17h4.8v3H9.6z"/>',
  flame: '<path d="M12 3c1 3.6 5 5.4 5 10a5 5 0 0 1-10 0c0-1.9.9-3.4 1.7-4.5.2 1.3.9 2.1 1.8 2.5-.5-3 .3-5.8 1.5-8Z"/>',
  sparkle: '<path d="M12 3l1.9 5.6L19.5 10l-5.6 1.9L12 17.5l-1.9-5.6L4.5 10l5.6-1.4L12 3Z"/><path d="M18.5 15.5l.8 2.2 2.2.8-2.2.8-.8 2.2-.8-2.2-2.2-.8 2.2-.8.8-2.2Z"/>',
  logo: '<rect width="64" height="64" rx="15" fill="#17110C"/><g fill="none" stroke="#F3A651" stroke-width="1.8" stroke-linecap="round" opacity=".9"><path d="M10.5 35.5 3 33"/><path d="M10.5 40.5 2.5 41"/><path d="M10.5 45.5 3.5 49"/><path d="M53.5 35.5 61 33"/><path d="M53.5 40.5 61.5 41"/><path d="M53.5 45.5 60.5 49"/></g><g fill="#F2A75E" stroke="#F2A75E" stroke-width="2.6" stroke-linejoin="round"><path d="M17.5 25.5 16 10.5 28 19.5Z"/><path d="M46.5 25.5 48 10.5 36 19.5Z"/></g><rect x="11.5" y="20" width="41" height="34" rx="14" fill="#F2A75E"/><rect x="19" y="26.5" width="26" height="21" rx="7" fill="#1A120B"/><path d="M29 32 38.5 37 29 42Z" fill="#FFC680" stroke="#FFC680" stroke-width="2.4" stroke-linejoin="round"/>',
};

export function icon(name, size = 18, cls = '') {
  const inner = ICONS[name] || ICONS.info;
  const special = name === 'logo';
  return `<svg class="ico ${cls}" width="${size}" height="${size}" viewBox="${special ? '0 0 64 64' : '0 0 24 24'}" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">${inner}</svg>`;
}

export function brandMark(size = 28) {
  return `<svg width="${size}" height="${size}" viewBox="0 0 64 64" aria-hidden="true"><rect width="64" height="64" rx="15" fill="#17110C"/><g fill="none" stroke="#F3A651" stroke-width="1.8" stroke-linecap="round" opacity=".9"><path d="M10.5 35.5 3 33"/><path d="M10.5 40.5 2.5 41"/><path d="M10.5 45.5 3.5 49"/><path d="M53.5 35.5 61 33"/><path d="M53.5 40.5 61.5 41"/><path d="M53.5 45.5 60.5 49"/></g><g fill="#F2A75E" stroke="#F2A75E" stroke-width="2.6" stroke-linejoin="round"><path d="M17.5 25.5 16 10.5 28 19.5Z"/><path d="M46.5 25.5 48 10.5 36 19.5Z"/></g><rect x="11.5" y="20" width="41" height="34" rx="14" fill="#F2A75E"/><rect x="19" y="26.5" width="26" height="21" rx="7" fill="#1A120B"/><path d="M29 32 38.5 37 29 42Z" fill="#FFC680" stroke="#FFC680" stroke-width="2.4" stroke-linejoin="round"/></svg>`;
}

export function fmtTime(sec) {
  if (!Number.isFinite(sec) || sec < 0) return '0:00';
  sec = Math.floor(sec);
  const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60), s = sec % 60;
  const p = n => String(n).padStart(2, '0');
  return h > 0 ? `${h}:${p(m)}:${p(s)}` : `${m}:${p(s)}`;
}

export function fmtRelative(ms) {
  if (!ms) return '';
  const diff = Math.max(0, Date.now() - ms);
  const min = Math.floor(diff / 60000);
  if (min < 1) return '刚刚';
  if (min < 60) return `${min} 分钟前`;
  const h = Math.floor(min / 60);
  if (h < 24) return `${h} 小时前`;
  const d = Math.floor(h / 24);
  if (d < 30) return `${d} 天前`;
  const dt = new Date(ms);
  return `${dt.getMonth() + 1} 月 ${dt.getDate()} 日`;
}

export function fmtDate(ms) {
  const d = new Date(ms);
  const p = n => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

export function fmtBytes(n) {
  if (!n) return '0 B';
  const u = ['B', 'KB', 'MB', 'GB'];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return `${n.toFixed(i === 0 ? 0 : 1)} ${u[i]}`;
}

export function fmtCount(n) {
  if (!n) return '0';
  if (n >= 10000) return `${(n / 10000).toFixed(n >= 100000 ? 0 : 1)} 万`;
  if (n >= 1000) return `${(n / 1000).toFixed(1)}k`;
  return String(n);
}

export function debounce(fn, ms = 180) {
  let t = 0;
  return (...args) => { clearTimeout(t); t = setTimeout(() => fn(...args), ms); };
}

export function throttle(fn, ms = 200) {
  let last = 0, timer = 0, lastArgs = null;
  return (...args) => {
    const now = Date.now();
    if (now - last >= ms) { last = now; fn(...args); }
    else { lastArgs = args; clearTimeout(timer); timer = setTimeout(() => { last = now; fn(...lastArgs); }, ms - (now - last)); }
  };
}

export function regExpEscape(s) {
  return String(s).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

// ---------- Toasts ----------
export function toast(msg, type = 'info', ms = 2600) {
  const root = $('#toast-root');
  if (!root) return;
  const el = document.createElement('div');
  el.className = `toast ${type}`;
  const ic = type === 'ok' ? 'check-circle' : type === 'warn' || type === 'err' ? 'alert' : 'info';
  el.innerHTML = `${icon(ic, 16)}<span>${esc(msg)}</span>`;
  root.appendChild(el);
  while (root.children.length > 3) root.firstElementChild.remove();
  setTimeout(() => {
    el.classList.add('is-out');
    setTimeout(() => el.remove(), 230);
  }, ms);
}

// ---------- Modals ----------
let modalStack = [];
let modalSeq = 0;

export function openModal({ title = '', body = '', footer = '', width = 480, dismissable = true, onMount = null, onClose = null, className = '' }) {
  const root = $('#modal-root');
  const id = `modal-${++modalSeq}`;
  const wrap = document.createElement('div');
  wrap.className = 'modal-backdrop';
  wrap.innerHTML = `
    <div class="modal glass-strong ${className}" style="width:min(${width}px,100%)" role="dialog" aria-modal="true" aria-labelledby="${id}-t">
      <div class="modal-head">
        <div class="modal-title" id="${id}-t">${esc(title)}</div>
        <button class="icon-btn" data-modal-close aria-label="关闭">${icon('x', 18)}</button>
      </div>
      <div class="modal-body">${body}</div>
      ${footer ? `<div class="modal-foot">${footer}</div>` : ''}
    </div>`;
  const prevFocus = document.activeElement;
  let closed = false;
  const openedAt = performance.now();
  const close = () => {
    if (closed) return;
    closed = true;
    wrap.remove();
    modalStack = modalStack.filter(x => x !== close);
    // Every close path (X button, Escape, backdrop click, programmatic)
    // funnels through here, so promise-based dialogs always settle exactly
    // once and never leave a dead full-screen backdrop behind.
    if (typeof onClose === 'function') { try { onClose(); } catch {} }
    if (prevFocus && prevFocus.isConnected && prevFocus.focus) { try { prevFocus.focus({ preventScroll: true }); } catch {} }
  };
  wrap.addEventListener('mousedown', e => {
    // A quick second click of a double-click on the trigger button lands on
    // this backdrop the moment the dialog appears. Ignore clicks during the
    // first 350ms so the dialog cannot be dismissed before it is seen.
    if (e.target === wrap && dismissable && performance.now() - openedAt > 350) close();
  });
  wrap.querySelector('[data-modal-close]')?.addEventListener('click', close);
  root.appendChild(wrap);
  modalStack.push(close);
  const modalEl = wrap.querySelector('.modal');
  if (onMount) onMount(modalEl, close);
  requestAnimationFrame(() => {
    const f = modalEl.querySelector('[autofocus], input, button.btn-primary, button');
    if (f && !modalEl.contains(document.activeElement)) { try { f.focus({ preventScroll: true }); } catch {} }
  });
  return { el: modalEl, close, wrap };
}

export function hasOpenModal() { return modalStack.length > 0; }

// Escape closes the top-most modal before the player or router sees the key.
document.addEventListener('keydown', e => {
  if (e.key === 'Escape' && modalStack.length) {
    e.preventDefault();
    e.stopPropagation();
    modalStack[modalStack.length - 1]();
  }
}, true);

export function closeTopModal() {
  if (modalStack.length) { modalStack[modalStack.length - 1](); return true; }
  return false;
}

export function confirmDialog({ title = '请确认', text = '', okText = '确定', cancelText = '取消', danger = false } = {}) {
  return new Promise(resolve => {
    let done = false;
    const finish = v => { if (!done) { done = true; resolve(v); } };
    // dismissable + onClose: clicking the backdrop, the X button or pressing
    // Escape all close the dialog AND resolve(false). Previously only the two
    // footer buttons resolved the promise; a backdrop click resolved false
    // without closing, leaving an invisible full-screen backdrop that
    // swallowed every later click (close button, settings, etc.).
    openModal({
      title,
      width: 420,
      // Confirmation dialogs must be answered explicitly: clicking the dimmed
      // backdrop used to cancel them, and a double-click on the trigger made
      // the dialog vanish right after opening (the "clear history does
      // nothing" report). Cancel via ×, Esc or the cancel button instead.
      dismissable: false,
      body: `<div style="line-height:1.8;color:var(--ink-2)">${text}</div>`,
      footer: `<button class="btn btn-ghost btn-sm" data-cancel>${esc(cancelText)}</button>
               <button class="btn ${danger ? 'btn-danger' : 'btn-primary'} btn-sm" data-ok>${esc(okText)}</button>`,
      onClose: () => finish(false),
      onMount(el, close) {
        el.querySelector('[data-cancel]').addEventListener('click', () => { finish(false); close(); });
        el.querySelector('[data-ok]').addEventListener('click', () => { finish(true); close(); });
      },
    });
  });
}

// Copy helper used by source links.
export async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    toast('已复制到剪贴板', 'ok', 1600);
  } catch {
    toast('复制失败，请手动选择文本', 'warn');
  }
}
