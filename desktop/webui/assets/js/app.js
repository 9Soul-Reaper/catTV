// catTV — desktop client controller. Vanilla ES modules, zero build step.
// Design rule: no neon, no purple gradients, restrained blur, editorial warmth.

import {
  $, $$, esc, icon, brandMark, fmtTime, fmtRelative, fmtDate, fmtBytes, fmtCount,
  toast, openModal, confirmDialog, debounce, normTitle,
} from './util.js';
import { api, imageURL, posterURL, backdropURL, playableURL } from './api.js';
import { Player } from './player.js';

const APP_VERSION = '2.0.0';
const ACCENTS = ['cinnabar', 'pine', 'indigo', 'ochre'];
const LANGS = [
  { id: 'zh-cn', label: '简体中文' },
  { id: 'zh-tw', label: '繁体中文' },
  { id: 'en', label: 'English' },
];

const S = {
  boot: null,
  version: APP_VERSION,
  webview2: '',
  dataDir: '',
  windowMode: false,
  sources: [],
  configs: [],
  sourceStatus: {},
  settings: null,
  library: { favorites: [], history: {}, searches: [] },
  subtitleKeyConfigured: false,
  danmakuKeyConfigured: false,
  preset: null,
  presetPollTimer: 0,
  dmPending: null,
  home: { sections: [], loading: true, loadedBuiltin: false, loadedFull: false, heroIndex: 0, error: '', refreshing: false, kicked: false, reStaleTimer: 0, reStaleDone: false, pending: false, retryCount: 0, retryTimer: 0 },
  route: { name: 'home', params: {} },
  routeSeq: 0,
  search: null,
  searchSeq: 0,
  browse: { seq: 0 },
  anime: { seq: 0, key: '', source: 'all', cat: '', data: null, loading: false, loadingMore: false, error: '', page: '1' },
  ranks: { data: null, loading: false, error: '', board: 'hot', seq: 0 },
  live: { data: null, loading: false, error: '', group: '全部', filter: '', seq: 0, limit: 300, visible: [] },
  libraryTab: 'history',
  detail: { seq: 0, loading: true, error: '', data: null, source: '', id: '', alternatives: [], lineIndex: 0 },
  items: new Map(),
  detailCache: new Map(),
  sourcesTab: 'cms',
  suggest: { open: false, items: [], cursor: -1 },
  heroTimer: 0,
  savedTimer: 0,
  health: null,
  busy: false,
  lastFocusSearch: false,
  update: { checking: false, info: null },
};

function clamp(v, a, b) { return Math.max(a, Math.min(b, v)); }

function deepMerge(target, patch) {
  const out = { ...(target || {}) };
  for (const [k, v] of Object.entries(patch || {})) {
    if (v && typeof v === 'object' && !Array.isArray(v) && out[k] && typeof out[k] === 'object' && !Array.isArray(out[k])) {
      out[k] = deepMerge(out[k], v);
    } else {
      out[k] = Array.isArray(v) ? [...v] : v;
    }
  }
  return out;
}

function normalizeSettings(s) {
  const def = {
    theme: 'dark', accent: 'cinnabar', glass: 1, reduceMotion: false, searchTimeoutMs: 2200, concurrency: 40,
    adWarning: { enabled: true, seconds: 8, intervalMin: 10 },
    subtitle: { auto: true, autoDownload: true, languages: ['zh-cn', 'zh-tw', 'en'], apiKey: '', threshold: 55, userAgent: 'catTV/1.0' },
    danmaku: {
      enabled: true, opacity: 0.86, fontSize: 24, speed: 1, scroll: true, top: true, bottom: true,
      blockWords: [], bilibili: true, dandanAppId: '', dandanAppSecret: '', customUrl: '',
    },
    player: { speed: 1, autoNext: true, volume: 0.9 },
    skip: { enabled: true, introSec: 90, outroSec: 60, auto: false, smart: true },
  };
  const out = deepMerge(def, s || {});
  // The whole search stream is bounded by 1.5–3 s. Migrate old 4.5 s+ values
  // (the former default / select options) so an upgrade is fast immediately.
  const t = Number(out.searchTimeoutMs);
  out.searchTimeoutMs = (t >= 1500 && t <= 3000) ? Math.round(t) : 2200;
  const sk = out.skip || {};
  out.skip = {
    enabled: sk.enabled !== false,
    introSec: clamp(Math.round(Number(sk.introSec) || 0), 0, 600),
    outroSec: clamp(Math.round(Number(sk.outroSec) || 0), 0, 600),
    auto: !!sk.auto,
    smart: sk.smart !== false,
  };
  return out;
}

function normalizeLibrary(lib) {
  const l = lib || {};
  return {
    favorites: Array.isArray(l.favorites) ? l.favorites : [],
    history: l.history && typeof l.history === 'object' ? l.history : {},
    searches: Array.isArray(l.searches) ? l.searches : [],
  };
}

// ---------- Player wiring ----------
const player = new Player({
  getSettings: () => S.settings,
  isSubtitleConfigured: () => !!S.subtitleKeyConfigured,
  onPersistHistory: (entry, sync) => persistHistoryEntry(entry, sync),
  onResolveAlternative: async (alt) => {
    const d = await api.detail(alt.source, alt.vodId || alt.id);
    S.detailCache.set(`${alt.source}:${alt.vodId}`, { at: Date.now(), data: d }); trimDetailCache();
    return d;
  },
  onClose: () => {
    if (S.route.name === 'home') renderHomeView(true);
    else if (S.route.name === 'library') renderLibraryView();
    else if (S.route.name === 'detail' && S.detail.data) renderDetail(true);
  },
  onOpenSettings: (section) => {
    navigate('/settings');
    setTimeout(() => {
      const el = $(section === 'danmaku' ? '#sec-danmaku' : '#sec-subtitle');
      if (el) el.scrollIntoView({ block: 'start', behavior: 'smooth' });
    }, 140);
  },
  onDanmakuSettings: (patch) => saveDanmakuPatch(patch),
  onVolume: debounce((v) => { S.settings.player.volume = v; api.saveSettings({ player: { volume: v } }).catch(() => {}); }, 500),
});

// Native Picture-in-Picture bridge (Android): MainActivity calls this when the
// activity enters or leaves PiP so the page can switch to its video-only layout.
window.__catPip = (inPip) => { try { player.setPip(!!inPip); } catch {} };

// Danmaku display/send preferences are updated locally at once so the engine
// reacts in the same frame, then persisted with a short debounce.
function saveDanmakuPatch(patch) {
  S.settings = deepMerge(S.settings, { danmaku: patch });
  S.dmPending = deepMerge(S.dmPending || {}, patch);
  clearTimeout(saveDanmakuPatch.timer);
  saveDanmakuPatch.timer = setTimeout(async () => {
    const send = S.dmPending || {};
    S.dmPending = null;
    try {
      const res = await api.saveSettings({ danmaku: send });
      if (res?.settings) S.settings = deepMerge(S.settings, res.settings);
      if (typeof res?.danmakuKeyConfigured === 'boolean') S.danmakuKeyConfigured = res.danmakuKeyConfigured;
      showSavedTip();
    } catch (e) { toast(e.message || '保存弹幕设置失败', 'err'); }
  }, 320);
}

function persistHistoryEntry(entry, sync) {
  try {
    const e = { ...entry, updatedAt: Date.now() };
    if (!e.item || !e.item.id) return;
    S.library.history[e.item.id] = e;
    api.saveHistory(e, sync).catch(() => {});
  } catch {}
}

// ---------- Appearance ----------
function resolvedTheme() {
  const t = S.settings?.theme || 'dark';
  if (t === 'dark' || t === 'light') return t;
  return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

function applyAppearance() {
  const st = S.settings;
  if (!st) return;
  const theme = resolvedTheme();
  document.documentElement.dataset.theme = theme;
  const accent = ACCENTS.includes(st.accent) ? st.accent : 'cinnabar';
  document.documentElement.dataset.accent = accent;
  const glass = clamp(Number(st.glass) || 1, 0, 1.6);
  document.documentElement.style.setProperty('--glass-scale', String(glass));
  document.body.classList.toggle('reduce-motion', !!st.reduceMotion);
  try {
    localStorage.setItem('mj-theme', st.theme);
    localStorage.setItem('mj-accent', accent);
    localStorage.setItem('mj-glass', String(glass));
  } catch {}
  const tq = $('#theme-quick');
  if (tq) { tq.innerHTML = icon(theme === 'dark' ? 'sun' : 'moon', 18); tq.title = theme === 'dark' ? '切换到浅色' : '切换到深色'; }
}

// ---------- Shell ----------
function buildShell() {
  const railBtn = (nav, route, ic, label) => `<button class="rail-btn" data-nav="${nav}" data-action="nav" data-route="${route}" title="${label}">${icon(ic, 21)}<span>${label}</span></button>`;
  const app = $('#app');
  app.innerHTML = `
    <header class="titlebar glass" id="titlebar">
      <div class="brand" data-action="nav" data-route="/" title="catTV · 首页">${brandMark(28)}<div class="brand-text"><span class="brand-word">catTV</span><span class="brand-en">MEOW CINEMA</span></div></div>
      <div class="history-nav">
        <button class="icon-btn" data-action="back" title="后退">${icon('arrow-left', 18)}</button>
        <button class="icon-btn" data-action="forward" title="前进">${icon('arrow-right', 18)}</button>
      </div>
      <div class="search-slot" id="search-slot">
        <div class="searchbox">${icon('search', 17)}<input id="global-search" type="text" placeholder="搜索片名、导演或年份…" autocomplete="off" spellcheck="false" aria-label="搜索片名"><kbd>Ctrl K</kbd></div>
        <div class="suggest glass-strong is-hidden" id="search-suggest" role="listbox"></div>
      </div>
      <div class="titlebar-spacer" data-drag-zone></div>
      <button class="source-pill" id="source-pill" data-action="nav" data-route="/sources" title="片源管理"></button>
      <div class="window-controls">
        <button class="win-btn" data-action="win-min" title="最小化">${icon('minus', 15)}</button>
        <button class="win-btn" id="win-max-btn" data-action="win-max" title="最大化">${icon('maximize', 12)}</button>
        <button class="win-btn win-close" data-action="win-close" title="关闭">${icon('x', 15)}</button>
      </div>
    </header>
    <div class="app-body">
      <aside class="rail glass" id="rail">
        ${railBtn('home', '/', 'home', '首页')}
        ${railBtn('anime', '/anime', 'sparkle', '看番')}
        ${railBtn('discover', '/discover', 'compass', '发现')}
        ${railBtn('ranks', '/ranks', 'trophy', '榜单')}
        ${railBtn('library', '/library', 'bookmark', '片单')}
        ${railBtn('live', '/live', 'tv', '直播')}
        ${railBtn('sources', '/sources', 'layers', '片源')}
        ${railBtn('settings', '/settings', 'sliders', '设置')}
        <div class="rail-spacer"></div>
        <div class="rail-foot"><button class="icon-btn" id="theme-quick" data-action="theme-quick" title="切换明暗">${icon('moon', 18)}</button></div>
      </aside>
      <main class="content" id="content" tabindex="-1"></main>
    </div>`;
  updateSourcePill();
  applyAppearance();
}

function updateSourcePill() {
  const el = $('#source-pill'); if (!el) return;
  const enabled = S.sources.filter(s => s.enabled !== false);
  const vodCount = enabled.filter(s => s.kind !== 'm3u').length;
  const liveCount = enabled.filter(s => s.kind === 'm3u').length;
  const ready = enabled.filter(s => s.state === 'ready').length;
  const errs = enabled.filter(s => s.state === 'error').length;
  const dot = !enabled.length ? 'idle' : errs && !ready ? 'err' : (ready > 0 ? 'ok' : 'idle');
  const liveText = liveCount ? ` · ${liveCount} 直播` : '';
  el.innerHTML = `<span class="dot ${dot}"></span><span class="sp-text">${vodCount} 个影视源${liveText}${ready ? ` · ${ready} 在线` : ''}</span>`;
  el.title = enabled.map(s => `${s.name}：${stateLabel(s)}`).join('\n') || '片源管理';
}

function stateLabel(s) {
  if (!s) return '未知';
  if (s.enabled === false) return '已停用';
  switch (s.state) {
    case 'ready': return `${s.latencyMs || 0}ms`;
    case 'slow': return `较慢 ${s.latencyMs || 0}ms`;
    case 'error': return `失败${s.error ? '：' + s.error : ''}`;
    case 'down': return '已熔断 · 自动切换';
    default: return '待检测';
  }
}

function applySources(list) {
  if (!Array.isArray(list)) return;
  S.sources = list;
  S.sourceStatus = {};
  for (const s of list) S.sourceStatus[s.key] = s;
  updateSourcePill();
}

function hideBoot() {
  const boot = $('#boot'), app = $('#app');
  if (app) { app.classList.remove('is-hidden'); app.setAttribute('aria-hidden', 'false'); }
  if (boot) { boot.classList.add('is-done'); setTimeout(() => boot.remove(), 420); }
}

// ---------- Router ----------
function parseHash() {
  const raw = (location.hash || '#/').replace(/^#/, '') || '/';
  const [pathPart, queryPart = ''] = raw.split('?');
  const seg = pathPart.split('/').filter(Boolean).map(s => { try { return decodeURIComponent(s); } catch { return s; } });
  const params = {};
  for (const [k, v] of new URLSearchParams(queryPart)) params[k] = v;
  const name = seg[0] || 'home';
  if (name === 'detail') { params.source = seg[1] || 'mujian'; params.id = seg[2] || ''; }
  return { name, params };
}

function navigate(route) {
  const target = '#' + (route.startsWith('/') ? route : '/' + route);
  if (location.hash === target) { handleRoute(); return; }
  location.hash = target;
}

function updateChromeForRoute(route) {
  $$('.rail-btn').forEach(b => b.classList.toggle('is-active', b.dataset.nav === route.name));
  const input = $('#global-search');
  if (input) {
    const q = route.name === 'search' ? (route.params.q || '') : '';
    input.value = q;
    $('#search-slot')?.classList.toggle('has-query', !!q);
    hideSuggest();
  }
}

async function handleRoute() {
  const content = $('#content'); if (!content) return;
  clearInterval(S.heroTimer);
  const route = parseHash();
  S.route = route;
  const seq = ++S.routeSeq;
  updateChromeForRoute(route);
  content.scrollTop = 0;

  switch (route.name) {
    case 'home':
      if (!S.home.kicked) {
        // First paint is the skeleton; /api/home is requested immediately and
        // re-renders once the cross-source shelves arrive.
        S.home.kicked = true;
        S.home.loading = true;
        renderHomeView();
        loadHomeFull(false);
      } else {
        renderHomeView();
      }
      break;
    case 'anime': renderAnime(); break;
    case 'discover': renderDiscover(); break;
    case 'ranks': renderRanks(); break;
    case 'search': renderSearchView(); break;
    case 'detail': loadDetail(route.params.source, route.params.id); break;
    case 'library': renderLibraryView(); break;
    case 'live': renderLive(); break;
    case 'sources': renderSources(); break;
    case 'settings': renderSettings(); break;
    default: navigate('/'); break;
  }
}

// ---------- Data loading ----------
async function loadHomeBuiltin() {
  S.home.loading = true;
  try {
    const res = await api.home({ builtin: true });
    S.home.sections = res.sections || [];
    S.home.error = '';
    S.home.loadedBuiltin = true;
    applySources(res.sources);
  } catch (e) {
    S.home.error = e.message || '首页加载失败';
  } finally {
    // Keep the skeleton up until the remote shelves arrive, so the first
    // paint never flashes an empty state while sources are still loading.
    S.home.loading = S.home.sections.length === 0 && S.sources.some(s => s.enabled !== false && s.kind === 'cms');
  }
}

async function loadHomeFull(refresh = false) {
  const hasRemote = S.sources.some(s => s.enabled !== false && s.kind === 'cms');
  if (!hasRemote && !refresh) {
    S.home.loading = false;
    S.home.pending = false;
    S.home.loadedFull = true;
    if (S.route.name === 'home') renderHomeView(true);
    return;
  }
  if (S.home.refreshing) return;
  S.home.refreshing = true;
  if (refresh) { S.home.retryCount = 0; S.home.noMoreRetry = false; }
  try {
    const res = await api.home({ refresh });
    const secs = Array.isArray(res.sections) ? res.sections : [];
    // Never wipe shelves that already rendered just because a poll came back empty.
    if (secs.length) {
      S.home.sections = secs;
      S.home.retryCount = 0;
    } else if (!S.home.sections.length) {
      S.home.sections = [];
    }
    S.home.error = '';
    S.home.loadedFull = true;
    applySources(res.sources);
    // Sources are enabled but none answered yet (cold start, slow upstream):
    // keep the skeleton up and retry shortly instead of flashing the
    // "片单还是空的 · 去添加片源" empty state, which looked like the app was broken.
    const stillEmpty = !S.home.sections.length;
    if (stillEmpty && S.sources.some(s => s.enabled !== false && s.kind === 'cms') && !S.home.noMoreRetry) {
      S.home.pending = true;
      S.home.retryCount = (S.home.retryCount || 0) + 1;
      if (S.home.retryCount <= 6) scheduleHomeRetry();
      else { S.home.pending = false; S.home.noMoreRetry = true; }
    } else if (!stillEmpty) {
      S.home.pending = false;
    }
    // Cached shelves arrive instantly; when the server says they are stale it
    // is already revalidating upstream — pull the fresh copy a moment later
    // (once per session, so a permanently dead source cannot cause polling).
    if (res.stale && !refresh && !S.home.reStaleDone) {
      S.home.reStaleDone = true;
      S.home.reStaleTimer = setTimeout(() => {
        S.home.reStaleTimer = 0;
        if (S.route.name === 'home') loadHomeFull(false);
      }, 3500);
    }
  } catch (e) {
    S.home.error = e.message || '首页加载失败';
    if (refresh) toast(S.home.error, 'warn');
  } finally {
    S.home.refreshing = false;
    S.home.loading = false;
    if (S.route.name === 'home') renderHomeView(true);
  }
}

// Retries a home fetch that came back empty while sources were still warming
// up (1.2s, 1.8s, 2.4s … up to 6 tries). Runs even if the user navigated
// away, so coming back to the home page shows the shelves immediately.
function scheduleHomeRetry() {
  if (S.home.retryTimer) return;
  const delay = 1200 + Math.max(0, (S.home.retryCount || 1) - 1) * 600;
  S.home.retryTimer = setTimeout(() => {
    S.home.retryTimer = 0;
    loadHomeFull(false);
  }, delay);
}

// ---------- Built-in source pack sync ----------
function watchPresetSync(manual = false) {
  if (S.presetPollTimer) return; // an existing poll closes over its own mode
  const tick = async () => {
    let res;
    try { res = await api.presetStatus(); } catch (e) {
      S.presetPollTimer = 0;
      if (manual) toast(e.message || '读取源仓同步状态失败', 'err');
      return;
    }
    const prev = S.preset || {};
    S.preset = res.status || S.preset || {};
    if (res.sources) applySources(res.sources);
    if (S.preset.state === 'running') {
      if (S.route.name === 'sources') paintPresetCard();
      S.presetPollTimer = setTimeout(tick, 1300);
      return;
    }
    S.presetPollTimer = 0;
    const changed = manual || !prev.syncedAt || prev.syncedAt !== S.preset.syncedAt || prev.state === 'running';
    if (S.preset.state === 'done') {
      if (changed) {
        await refreshSourceConfigs();
        updateSourcePill();
        loadHomeFull(true);
        if (S.route.name === 'home') renderHomeView(true);
        if (S.route.name === 'live') { S.live.data = null; S.live.error = ''; S.live.limit = 300; renderLive(); }
        if (S.route.name === 'discover') { S.browse.key = ''; S.browse.data = null; renderDiscover(); }
        if (S.route.name === 'anime') { S.anime.key = ''; S.anime.data = null; renderAnime(); }
        if (!manual) toast(`源仓已实测更新：${S.preset.totalPresetVod || 0} 个点播源、${S.preset.totalPresetAnime || 0} 个番剧源、${S.preset.totalPresetLive || 0} 个直播源 ${S.preset.backupVod ? `· ${S.preset.backupVod} 个备用` : ''}`.trim(), 'ok', 4200);
      }
      if (S.route.name === 'sources') { paintPresetCard(); paintSourceList(); }
    } else {
      if (S.route.name === 'sources') paintPresetCard();
      if (S.preset.state === 'error' && manual) toast('源仓同步失败：' + (S.preset.lastError || '网络不可用'), 'warn', 3600);
    }
  };
  S.presetPollTimer = setTimeout(tick, 260);
}

// Audit watcher: POST /api/presets/audit starts a background pass and the
// status gains a fresh auditedAt when it finishes. Poll until that timestamp
// moves, then refresh sources and shelves (new/slower sources were swapped).
async function watchPresetAudit() {
  if (S.auditBusy) return;
  const before = S.preset?.auditedAt || 0;
  S.auditBusy = true;
  if (S.route.name === 'sources') paintPresetCard();
  try {
    await api.presetAudit();
    toast('正在巡检启用的片源：失效或过慢的会自动换成健康源…', 'info', 2800);
  } catch (e) {
    S.auditBusy = false;
    if (S.route.name === 'sources') paintPresetCard();
    toast(e.message || '启动巡检失败', 'err');
    return;
  }
  const started = Date.now();
  const tick = async () => {
    let res = null;
    try { res = await api.presetStatus(); } catch { /* transient */ }
    if (res) {
      S.preset = res.status || S.preset || {};
      if (res.sources) applySources(res.sources);
    }
    const finished = (S.preset?.auditedAt || 0) !== before;
    if (finished || Date.now() - started > 45000) {
      S.auditBusy = false;
      if (finished) {
        await refreshSourceConfigs();
        updateSourcePill();
        loadHomeFull(true);
        if (S.route.name === 'sources') { paintPresetCard(); paintSourceList(); }
        if (S.route.name === 'home') renderHomeView(true);
        if (S.route.name === 'anime') { S.anime.key = ''; S.anime.data = null; renderAnime(); }
        const line = (S.preset?.details || [])[0] || '巡检完成';
        toast(line, 'ok', 5000);
      } else {
        if (S.route.name === 'sources') paintPresetCard();
        toast('巡检仍在进行，稍后回到片源页查看结果', 'info', 3200);
      }
      return;
    }
    if (S.route.name === 'sources') paintPresetCard();
    setTimeout(tick, 1400);
  };
  setTimeout(tick, 1200);
}

function paintPresetCard() {
  const box = $('#preset-card');
  if (!box) return;
  const st = S.preset || {};
  const running = st.state === 'running';
  const done = st.state === 'done';
  const err = st.state === 'error';
  let meta = '', details = '', badge = '';
  if (running) {
    badge = '<span class="pill pill-accent"><span class="spin-dot"></span> 实测中</span>';
    meta = `正在逐个实测候选片源（搜索命中 + 直链校验）并筛选直播列表…<br>失效候选会被自动淘汰，健康源全部默认启用（同一资源库的镜像线路只在故障时接管，不重复请求）。`;
  } else if (done) {
    badge = '<span class="pill pill-accent">已就绪</span>';
    meta = `已启用 <b>${st.totalPresetVod || 0}</b> 个点播源 · <b>${st.totalPresetAnime || 0}</b> 个番剧源${st.backupVod ? ` · <b>${st.backupVod}</b> 个备用` : ''} · <b>${st.totalPresetLive || 0}</b> 个直播源${st.syncedAt ? ` · 上次实测 ${esc(fmtRelative(st.syncedAt * 1000))}` : ''}${st.auditedAt ? ` · 最近巡检 ${esc(fmtRelative(st.auditedAt * 1000))}` : ''}<br>只收录实测可用且含直链的站点；失效或过慢的源会被自动停用并换成健康源（启动后 12 小时自动巡检一次，也可手动巡检）。`;
  } else if (err) {
    badge = '<span class="pill" style="color:var(--err)">本次未通过</span>';
    meta = `本轮实测没有完成：${esc(st.lastError || '网络不可用')}。现有片源保持不变，随时可以重试。`;
  } else {
    meta = '首次启动会自动实测并筛选公开片源与直播列表；也可以现在手动开始。';
  }
  if ((st.details || []).length) {
    details = `<div class="preset-details"><details><summary>同步详情（${st.details.length} 条）</summary><ul>${st.details.slice(0, 20).map(d => `<li>${esc(d)}</li>`).join('')}</ul></details></div>`;
  }
  const btnLabel = running ? '同步中…' : done || err ? '重新同步' : '立即同步';
  box.innerHTML = `<div class="preset-card">
    <div class="preset-icon">${icon('database', 19)}</div>
    <div class="preset-main">
      <div class="preset-title">内置源仓 ${badge}</div>
      <div class="preset-meta">${meta}</div>
      ${details}
    </div>
    <div class="preset-actions">
      <button class="btn btn-primary btn-sm" data-action="presets-sync" ${running ? 'disabled' : ''}>${icon('refresh', 14)} ${btnLabel}</button>
      <button class="btn btn-ghost btn-sm" data-action="presets-audit" ${running || S.auditBusy ? 'disabled' : ''} title="检测当前启用的片源，失效或过慢的自动换成健康源">${icon('wifi', 14)} ${S.auditBusy ? '巡检中…' : '巡检换源'}</button>
      <span class="hint">${done ? '可随时重新实测或巡检' : '后台进行，不阻塞使用'}</span>
    </div>
  </div>`;
}

// Poster images fade in once decoded; a failed request falls back to the
// generated placeholder that already sits behind the image.
document.addEventListener('load', (e) => {
  const el = e.target;
  if (el && el.tagName === 'IMG' && el.closest && el.closest('.poster') && !el.dataset.fade) {
    el.dataset.fade = '1';
    requestAnimationFrame(() => el.classList.add('is-loaded'));
  }
}, true);
document.addEventListener('error', (e) => {
  const el = e.target;
  if (el && el.tagName === 'IMG' && el.closest && el.closest('.poster')) el.remove();
}, true);

function registerItem(item) {
  if (!item || !item.id) return;
  S.items.set(item.id, item);
  // Keep the lookup map bounded so a long browsing session does not hold
  // thousands of poster descriptions in the WebView heap.
  if (S.items.size > 900) {
    const extra = S.items.size - 700;
    let i = 0;
    for (const k of S.items.keys()) { if (i++ >= extra) break; S.items.delete(k); }
  }
}

function trimDetailCache() {
  while (S.detailCache.size > 36) {
    const k = S.detailCache.keys().next().value;
    if (k === undefined) break;
    S.detailCache.delete(k);
  }
}

function registerItems(items) {
  for (const it of items || []) registerItem(it);
}

async function getDetail(source, id, { force = false } = {}) {
  const key = `${source}:${id}`;
  const cached = S.detailCache.get(key);
  if (!force && cached && Date.now() - cached.at < 120000) return cached.data;
  const d = await api.detail(source, id);
  S.detailCache.set(key, { at: Date.now(), data: d });
  trimDetailCache();
  registerItem(d);
  // Warm the first playable manifest while the user is still reading the page.
  prefetchFirstStream(d);
  return d;
}

function findAlternatives(detail) {
  if (!detail) return [];
  const key = normTitle(detail.title);
  const out = [];
  const seen = new Set();
  const add = it => {
    if (!it) return;
    const k = `${it.source}:${it.vodId || it.id}`;
    if (seen.has(k)) return;
    seen.add(k);
    out.push(it);
  };
  add({ ...detail, vodId: detail.vodId || detail.id });
  const group = S.search?.groups?.find(g => g.key === key);
  if (group) group.items.forEach(add);
  return out;
}

// ---------- Deferred image loader ----------
// Chromium (WebView2 / Android WebView alike) allows only 6 concurrent
// HTTP/1.1 connections per origin. A home page with 30+ posters used to open
// dozens of /api/image requests at once and starve /api/search, /api/detail
// and /api/related behind them, so pages felt slow and searches could hang
// for seconds. Every non-critical image carries data-src and is loaded
// through this two-lane queue: posters/backdrops (high lane, max 2) load
// first; cast portraits (low lane, max 1) trickle in only while the high
// lane is idle, since each portrait can trigger a slow Baike/douban lookup.
// At most 3 connections are used by images, leaving 3 for API traffic.
const IMG_QUEUE = { hi: [], lo: [], activeHi: 0, activeLo: 0, maxHi: 2, maxLo: 1, timeoutMs: 6000 };
let _imgIO = null, _imgMO = null;

function loadQueuedImg(img) {
  if (!img || !img.isConnected) return;
  const url = img.dataset.src;
  if (!url) return;
  const low = img.dataset.imgLow === '1';
  if (low) IMG_QUEUE.activeLo++; else IMG_QUEUE.activeHi++;
  let done = false;
  const finish = ok => {
    if (done) return;
    done = true;
    clearTimeout(timer);
    if (low) IMG_QUEUE.activeLo = Math.max(0, IMG_QUEUE.activeLo - 1);
    else IMG_QUEUE.activeHi = Math.max(0, IMG_QUEUE.activeHi - 1);
    img.removeAttribute('data-img-loading');
    if (!ok) { try { img.dispatchEvent(new Event('error')); } catch {} }
    pumpImageQueue();
  };
  const timer = setTimeout(() => {
    try { img.removeAttribute('src'); img.removeAttribute('data-src'); } catch {}
    finish(false);
  }, IMG_QUEUE.timeoutMs);
  img.addEventListener('load', () => finish(true), { once: true });
  img.addEventListener('error', () => finish(false), { once: true });
  img.setAttribute('data-img-loading', '1');
  img.src = url;
}

function pumpImageQueue() {
  while (IMG_QUEUE.activeHi < IMG_QUEUE.maxHi && IMG_QUEUE.hi.length) {
    loadQueuedImg(IMG_QUEUE.hi.shift());
  }
  // Low-lane (cast portraits) only starts when no poster is waiting.
  while (IMG_QUEUE.hi.length === 0 && IMG_QUEUE.activeLo < IMG_QUEUE.maxLo && IMG_QUEUE.lo.length) {
    loadQueuedImg(IMG_QUEUE.lo.shift());
  }
}

function observeDeferredImg(img) {
  if (!img || img.dataset.imgWatched) return;
  img.dataset.imgWatched = '1';
  if (_imgIO) _imgIO.observe(img);
  else {
    (img.dataset.imgLow === '1' ? IMG_QUEUE.lo : IMG_QUEUE.hi).push(img);
    pumpImageQueue();
  }
}

function queueDeferredImages(root) {
  if (!root || root.nodeType !== 1) return;
  if (root.matches && root.matches('img[data-src]')) observeDeferredImg(root);
  if (root.querySelectorAll) root.querySelectorAll('img[data-src]').forEach(observeDeferredImg);
}

function initImageQueue() {
  if (_imgIO || !('IntersectionObserver' in window)) return;
  _imgIO = new IntersectionObserver(entries => {
    for (const e of entries) {
      if (!e.isIntersecting) continue;
      _imgIO.unobserve(e.target);
      const img = e.target;
      if (img.isConnected && img.dataset.src) {
        (img.dataset.imgLow === '1' ? IMG_QUEUE.lo : IMG_QUEUE.hi).push(img);
        pumpImageQueue();
      }
    }
  }, { rootMargin: '320px 0px' });
  _imgMO = new MutationObserver(muts => {
    for (const m of muts) {
      for (const n of m.addedNodes) if (n.nodeType === 1) queueDeferredImages(n);
    }
  });
  _imgMO.observe(document.body, { childList: true, subtree: true });
  queueDeferredImages(document.body);
}

// ---------- Home ----------
function bgStyle(url) {
  return url ? `style="background-image:url(&quot;${esc(url)}&quot;)"` : '';
}

function posterCard(item, opts = {}) {
  if (!item) return '';
  registerItem(item);
  const poster = posterURL(item);
  const title = item.title || '未命名';
  const meta = [item.year, item.type, item.area].filter(Boolean).join(' · ') || item.sourceName || '';
  return `<div class="poster-card" data-action="open-detail" data-source="${esc(item.source || 'mujian')}" data-id="${esc(item.vodId || '')}" role="button" tabindex="0">
    <div class="poster">
      <div class="poster-fallback"><span>${esc(title)}</span><small>${esc(item.sourceName || 'catTV')}</small></div>
      ${poster ? `<img loading="lazy" decoding="async" data-src="${esc(poster)}" alt="${esc(title)}">` : ''}
      ${item.remarks ? `<span class="poster-badge">${esc(item.remarks)}</span>` : ''}
      ${opts.count > 1 ? `<span class="poster-count">${opts.count} 个片源</span>` : ''}
      ${opts.reason ? `<span class="poster-reason">${esc(opts.reason)}</span>` : ''}
      <div class="poster-play"><span>${icon('play', 18)}</span></div>
      ${opts.progress != null ? `<div class="poster-progress"><i style="width:${Math.round(clamp(opts.progress, 0, 1) * 100)}%"></i></div>` : ''}
    </div>
    <div class="poster-meta">
      <div class="poster-name" title="${esc(title)}">${esc(title)}</div>
      <div class="poster-sub">${esc(meta)}</div>
    </div>
  </div>`;
}

function skeletonCards(n = 6) {
  return Array.from({ length: n }, () => `<div class="poster-card is-skeleton"><div class="poster"></div><div class="poster-meta"><div class="poster-name">&nbsp;</div><div class="poster-sub">&nbsp;</div></div></div>`).join('');
}

function historyList() {
  return Object.values(S.library.history || {})
    .filter(e => e && e.item && e.duration > 0 && e.position > 2)
    .sort((a, b) => (b.updatedAt || 0) - (a.updatedAt || 0));
}

function continueCard(h) {
  const item = h.item || {};
  registerItem(item);
  const pct = h.duration > 0 ? clamp(h.position / h.duration, 0, 1) : 0;
  const bg = backdropURL(item) || posterURL(item);
  return `<div class="continue-card" data-action="resume" data-id="${esc(item.id)}" role="button" tabindex="0">
    <div class="continue-thumb">${bg ? `<img class="bg-img" decoding="async" data-src="${esc(bg)}" alt="">` : ''}</div>
    <button class="continue-remove" data-action="hist-remove" data-id="${esc(item.id)}" title="移除观看记录">${icon('x', 14)}</button>
    <div class="continue-play">${icon('play', 15)}</div>
    <div class="continue-info">
      <div class="continue-title">${esc(item.title || '未命名')}</div>
      <div class="continue-sub">${esc([h.episodeName, `${fmtTime(h.position)} / ${fmtTime(h.duration)}`, item.sourceName].filter(Boolean).join(' · '))}</div>
    </div>
    <div class="continue-progress"><i style="width:${Math.round(pct * 100)}%"></i></div>
  </div>`;
}

function featuredSection() {
  const secs = S.home.sections || [];
  return secs.find(s => s.style === 'hero' && s.items?.length) || secs.find(s => s.items?.length) || null;
}

const HERO_INTERVAL = 7500;
let _heroSwitchTimer = 0;

function heroSlideMarkup(it, eyebrow, wide) {
  return `
    <div class="hero-bg">${backdropURL(it) ? `<img class="bg-img" decoding="async" data-src="${esc(backdropURL(it))}" alt="">` : ''}</div>
    <div class="hero-shade"></div>
    <span class="hero-badge pill pill-glass">${icon('flame', 13)} 正在热播</span>
    ${posterURL(it) ? `<div class="hero-poster"><img class="bg-img" decoding="async" data-src="${esc(posterURL(it))}" alt=""></div>` : ''}
    <div class="hero-content">
      <div class="hero-eyebrow">${esc(it.sourceName || '片源')} · ${esc(eyebrow)}</div>
      <h1 class="hero-title">${esc(it.title || '')}</h1>
      ${it.originalTitle ? `<div class="hero-zh">${esc(it.originalTitle)}</div>` : ''}
      <p class="hero-tagline">${esc(it.description || '')}</p>
      <div class="hero-meta">
        ${it.year ? `<span>${esc(it.year)}</span><span class="sep">/</span>` : ''}
        ${it.type ? `<span>${esc(it.type)}</span>` : ''}
        ${it.duration ? `<span class="sep">/</span><span>${esc(it.duration)}</span>` : ''}
        ${Number(it.score) >= 6 ? `<span class="pill">评分 ${esc(it.score)}</span>` : ''}
        ${it.remarks ? `<span class="pill">${esc(it.remarks)}</span>` : ''}
      </div>
      <div class="hero-actions">
        <button class="btn btn-primary btn-lg" data-action="play-item" data-source="${esc(it.source)}" data-id="${esc(it.vodId)}">${icon('play', 18)} 立即播放</button>
        <button class="btn-hero-glass" data-action="open-detail" data-source="${esc(it.source)}" data-id="${esc(it.vodId)}">${icon('info', 17)} 查看详情</button>
      </div>
    </div>`;
}

function heroMarkup(items, sectionTitle = '') {
  const idx = clamp(S.home.heroIndex, 0, items.length - 1);
  S.home.heroIndex = idx;
  const it = items[idx]; registerItem(it);
  const eyebrow = sectionTitle || '今日精选';
  const wide = !!(it.backdrop && backdropURL(it) !== posterURL(it));
  const dots = items.map((_, i) => `<button class="hero-dot ${i === idx ? 'is-active' : ''}" data-action="hero-dot" data-idx="${i}" aria-label="第 ${i + 1} 部精选" title="第 ${i + 1} 部精选"><i></i></button>`).join('');
  const pager = items.length > 1
    ? `<div class="hero-pager">
        <button class="hero-arrow prev" data-action="hero-prev" aria-label="上一部" title="上一部">${icon('chevron-left', 18)}</button>
        <div class="hero-dots" role="tablist">${dots}</div>
        <button class="hero-arrow next" data-action="hero-next" aria-label="下一部" title="下一部">${icon('chevron-right', 18)}</button>
      </div>`
    : `<div class="hero-dots">${dots}</div>`;
  return `<section class="hero ${wide ? '' : 'is-portrait'} ${posterURL(it) ? 'has-poster' : ''}" id="home-hero" data-idx="${idx}" data-total="${items.length}" style="--hero-interval:${HERO_INTERVAL}ms" aria-label="${esc(eyebrow)}">
    <div class="hero-slide" id="hero-slide">${heroSlideMarkup(it, eyebrow, wide)}</div>
    ${pager}
  </section>`;
}

function preloadHeroNext(items, idx) {
  if (!items || items.length < 2) return;
  const nxt = items[(idx + 1) % items.length];
  const u = backdropURL(nxt);
  if (!u) return;
  setTimeout(() => {
    if (S.route.name !== 'home') return;
    try { const im = new Image(); im.decoding = 'async'; im.src = u; } catch {}
  }, 420);
}

// switchHero swaps the slide inside #home-hero with a short fade/slide instead
// of replacing the whole section (which flashed the poster and reset focus).
function switchHero(nextIdx, dir = 1) {
  const items = (featuredSection()?.items || []).slice(0, 6);
  if (items.length < 2) return;
  const hero = $('#home-hero');
  const idx = ((nextIdx % items.length) + items.length) % items.length;
  if (!hero) { S.home.heroIndex = idx; renderHomeView(true); return; }
  if (idx === S.home.heroIndex && hero.dataset.idx === String(idx)) return;
  S.home.heroIndex = idx;
  const eyebrow = S.home.heroTitle || '今日精选';
  const it = items[idx]; registerItem(it);
  const wide = !!(it.backdrop && backdropURL(it) !== posterURL(it));
  const slide = hero.querySelector('#hero-slide');
  clearTimeout(_heroSwitchTimer);
  hero.dataset.dir = dir >= 0 ? 'next' : 'prev';
  if (slide) slide.classList.add('is-leaving');
  hero.classList.add('is-switching');
  _heroSwitchTimer = setTimeout(() => {
    const h2 = $('#home-hero');
    const s2 = h2?.querySelector('#hero-slide');
    if (!h2 || !s2 || S.route.name !== 'home') return;
    h2.classList.remove('is-switching');
    h2.className = `hero ${wide ? '' : 'is-portrait'} ${posterURL(it) ? 'has-poster' : ''}`;
    h2.classList.toggle('is-switching', true);
    s2.innerHTML = heroSlideMarkup(it, eyebrow, wide);
    s2.classList.remove('is-leaving');
    s2.classList.add('is-entering');
    h2.dataset.idx = String(idx);
    h2.querySelectorAll('.hero-dot').forEach((d, i) => d.classList.toggle('is-active', i === idx));
    requestAnimationFrame(() => h2.classList.remove('is-switching'));
    setTimeout(() => { s2.classList.remove('is-entering'); h2.classList.remove('is-switching'); }, 620);
    preloadHeroNext(items, idx);
  }, 150);
}

// ---------- Horizontal shelves: arrows + mouse drag ----------
function updateShelfArrows(wrap) {
  if (!wrap) return;
  const row = wrap.querySelector('.shelf-row, .continue-row');
  if (!row) return;
  const max = row.scrollWidth - row.clientWidth;
  const prev = wrap.querySelector('.shelf-arrow.prev');
  const next = wrap.querySelector('.shelf-arrow.next');
  if (prev) prev.classList.toggle('is-hidden', row.scrollLeft <= 4);
  if (next) next.classList.toggle('is-hidden', max <= 4 || row.scrollLeft >= max - 4);
}
function refreshShelfArrows() { $$('.shelf-wrap').forEach(updateShelfArrows); }

// Broken posters/logo images collapse gracefully without inline handlers
// (the page ships a strict CSP, so on* attributes are unavailable).
document.addEventListener('error', e => {
  const el = e.target;
  if (!el || el.tagName !== 'IMG') return;
  const p = el.parentElement;
  if (p && p.classList && p.classList.contains('live-logo') && p.dataset && p.dataset.fallback) {
    p.textContent = p.dataset.fallback;
  }
  el.remove();
}, true);

(() => {
  // Scroll events do not bubble, so listen in the capture phase.
  document.addEventListener('scroll', e => {
    const row = e.target;
    if (row && row.classList && (row.classList.contains('shelf-row') || row.classList.contains('continue-row'))) {
      const wrap = row.closest('.shelf-wrap');
      if (wrap) updateShelfArrows(wrap);
    }
  }, true);

  let resizeTimer = 0;
  window.addEventListener('resize', () => {
    clearTimeout(resizeTimer);
    resizeTimer = setTimeout(refreshShelfArrows, 80);
  });

  // Mouse drag-to-scroll for desktop: swipe a shelf like a touch screen.
  let drag = null;
  document.addEventListener('pointerdown', e => {
    if (e.pointerType === 'touch' || e.button !== 0) return;
    if (e.target.closest('.shelf-arrow')) return;
    const row = e.target.closest('.shelf-row, .continue-row');
    if (!row || row.scrollWidth <= row.clientWidth + 4) return;
    drag = { row, startX: e.clientX, startLeft: row.scrollLeft, moved: false, id: e.pointerId };
  });
  document.addEventListener('pointermove', e => {
    if (!drag || e.pointerId !== drag.id) return;
    const dx = e.clientX - drag.startX;
    if (!drag.moved && Math.abs(dx) < 6) return;
    if (!drag.moved) { drag.moved = true; drag.row.classList.add('is-dragging'); }
    drag.row.scrollLeft = drag.startLeft - dx;
    if (e.cancelable) e.preventDefault();
  }, { passive: false });
  const endDrag = e => {
    if (!drag || (e && e.pointerId !== undefined && e.pointerId !== drag.id)) return;
    const d = drag; drag = null;
    d.row.classList.remove('is-dragging');
    if (d.moved) {
      const kill = ev => { ev.stopPropagation(); ev.preventDefault(); };
      window.addEventListener('click', kill, true);
      setTimeout(() => window.removeEventListener('click', kill, true), 30);
    }
  };
  document.addEventListener('pointerup', endDrag);
  document.addEventListener('pointercancel', endDrag);
  document.addEventListener('dragstart', e => {
    if (e.target.closest && e.target.closest('.shelf-row, .continue-row')) e.preventDefault();
  });
})();

function renderHomeView(preserveScroll = false) {
  const content = $('#content'); if (!content || S.route.name !== 'home') return;
  const scroll = content.scrollTop;
  const sections = S.home.sections || [];
  const featured = featuredSection();
  const heroItems = (featured?.items || []).slice(0, 6);
  const heroTitle = featured?.title || '今日精选';
  S.home.heroTitle = heroTitle;
  const shelves = sections.filter(s => s !== featured && s.items?.length);
  const hist = historyList();

  let html = `<div class="view">`;
  if ((S.home.loading || S.home.pending) && !sections.length) {
    html += `<div class="hero" style="background:var(--surface-sunken)"></div>`;
        html += `<div class="section"><div class="section-head"><div><div class="section-title">正在整理片单…</div></div></div><div class="poster-grid">${skeletonCards(6)}</div></div>`;
  } else if (S.home.error && !sections.length) {
    html += `<div class="empty-state"><div class="empty-icon">${icon('alert', 24)}</div><h3>首页暂时没有内容</h3><p>${esc(S.home.error)}</p><button class="btn btn-primary" data-action="home-refresh">${icon('refresh', 16)} 重新加载</button></div>`;
  } else {
    if (heroItems.length) html += heroMarkup(heroItems, heroTitle);
    if (heroItems.length) {
      html += `<div id="home-continue">${hist.length ? renderContinueSection(hist) : ''}</div>`;
      for (const sec of shelves) {
        const items = (sec.items || []).slice(0, 18);
        const more = sec.cat
          ? `<button class="section-link" data-action="discover-cat" data-source="all" data-cat="${esc(sec.cat)}">查看全部 ${icon('chevron-right', 14)}</button>`
          : `<button class="section-link" data-action="discover-source" data-source="${esc(sec.source)}">查看全部 ${icon('chevron-right', 14)}</button>`;
        html += `<section class="section">
          <div class="section-head">
            <div><div class="section-title">${esc(sec.title || '推荐')}</div>${sec.subtitle ? `<div class="section-sub">${esc(sec.subtitle)}</div>` : ''}</div>
            ${more}
          </div>
          <div class="shelf-wrap">
            <button class="shelf-arrow prev is-hidden" data-action="shelf-scroll" data-dir="-1" aria-label="向左滑动" title="向左">${icon('chevron-left', 20)}</button>
            <div class="shelf-row">${items.map(it => posterCard(it, { count: 0 })).join('')}</div>
            <button class="shelf-arrow next" data-action="shelf-scroll" data-dir="1" aria-label="向右滑动" title="向右">${icon('chevron-right', 20)}</button>
          </div>
        </section>`;
      }
      if (!hist.length) {
        // A quiet hint for first-run users on how continue-watching works.
        html += `<div class="section-sub" style="margin:2px 6px 0">看过的影片会自动出现在这里，方便接着看。</div>`;
      }
      html += renderSourceStrip();
    } else {
      const enabledCms = (S.sources || []).filter(s => s.enabled !== false && s.kind === 'cms').length;
      if (enabledCms > 0) {
        // Sources exist but none answered: never tell the user to "add a source".
        html += `<div class="empty-state"><div class="empty-icon">${icon('film', 24)}</div><h3>片源这次没有返回内容</h3><p>已启用 ${enabledCms} 个点播源，但它们这次都没有响应（可能较慢或暂时不可用）。稍等片刻会自动重试，也可以手动刷新或去片源页检查。</p><div style="display:flex;gap:8px;flex-wrap:wrap;justify-content:center"><button class="btn btn-primary" data-action="home-refresh">${icon('refresh', 16)} 重新加载</button><button class="btn btn-ghost" data-action="nav" data-route="/sources">查看片源</button></div></div>`;
      } else if (S.preset?.state === 'running') {
        // First launch on a new device: sources are still being probed. Show
        // progress instead of the "片单还是空的" empty state.
        html += `<div class="empty-state"><div class="empty-icon is-spin">${icon('refresh', 24)}</div><h3>正在实测片源…</h3><p>首次启动会逐个检查内置片源能否正常搜到影片与播放直链，通常十几秒到一分钟。完成后首页内容会自动出现。</p></div>`;
      } else if (S.preset?.state === 'error') {
        html += `<div class="empty-state"><div class="empty-icon">${icon('alert', 24)}</div><h3>片源同步没有完成</h3><p>${esc(S.preset?.lastError || '网络较慢或暂时不可用，稍后重试即可。')}</p><div style="display:flex;gap:8px;flex-wrap:wrap;justify-content:center"><button class="btn btn-primary" data-action="presets-sync">${icon('refresh', 16)} 重新同步片源</button><button class="btn btn-ghost" data-action="nav" data-route="/sources">手动添加片源</button></div></div>`;
      } else {
        html += `<div class="empty-state"><div class="empty-icon">${icon('film', 24)}</div><h3>片单还是空的</h3><p>导入一个 Apple CMS 片源或 TVBox 配置，catTV会把它们汇总到首页。</p><button class="btn btn-primary" data-action="nav" data-route="/sources">${icon('plus', 16)} 去添加片源</button></div>`;
      }
    }
  }
  html += `</div>`;
  content.innerHTML = html;
  if (preserveScroll) content.scrollTop = scroll; else content.scrollTop = 0;
  requestAnimationFrame(() => $$('.shelf-wrap', content).forEach(updateShelfArrows));
  startHeroTimer();
  if (heroItems.length > 1) preloadHeroNext(heroItems, S.home.heroIndex);
}

function renderContinueSection(hist) {
  return `<section class="section">
    <div class="section-head">
      <div><div class="section-title">继续观看</div><div class="section-sub">上次停下的位置，已经替你记好</div></div>
      <button class="section-link" data-action="nav" data-route="/library">全部片单 ${icon('chevron-right', 14)}</button>
    </div>
    <div class="shelf-wrap">
      <button class="shelf-arrow prev is-hidden" data-action="shelf-scroll" data-dir="-1" aria-label="向左滑动" title="向左">${icon('chevron-left', 20)}</button>
      <div class="continue-row">${hist.slice(0, 10).map(continueCard).join('')}</div>
      <button class="shelf-arrow next" data-action="shelf-scroll" data-dir="1" aria-label="向右滑动" title="向右">${icon('chevron-right', 20)}</button>
    </div>
  </section>`;
}

function renderSourceStrip() {
  const enabled = S.sources.filter(s => s.enabled !== false);
  const chips = enabled.map(s => `<span class="health-item" title="${esc(s.error || stateLabel(s))}"><span class="dot ${s.state === 'ready' ? 'ok' : s.state === 'slow' ? 'slow' : s.state === 'error' ? 'err' : 'idle'}"></span><b>${esc(s.name)}</b>${s.kind === 'builtin' ? '<em>内置</em>' : `<em>${esc(stateLabel(s))}</em>`}</span>`).join('');
  return `<div class="source-strip">
    <span class="strip-title">${icon('wifi', 15)} 片源状态</span>
    ${chips}
    <span class="spacer"></span>
    <button class="section-link" data-action="home-refresh" title="重新拉取片源首页">${icon('refresh', 14)} 刷新片源</button>
    <button class="section-link" data-action="nav" data-route="/sources">管理片源 ${icon('chevron-right', 14)}</button>
  </div>`;
}

function startHeroTimer() {
  clearInterval(S.heroTimer);
  if (S.settings?.reduceMotion) return;
  if (S.route.name !== 'home') return;
  S.heroTimer = setInterval(() => {
    const items = (featuredSection()?.items || []).slice(0, 6);
    if (items.length < 2 || S.route.name !== 'home' || player.isOpen || document.hidden) return;
    if ($('#home-hero')?.matches(':hover')) return;
    switchHero(S.home.heroIndex + 1, 1);
  }, HERO_INTERVAL);
}

// ---------- Search ----------
function renderSearchView() {
  const content = $('#content'); if (!content) return;
  const q = (S.route.params.q || '').trim();
  content.innerHTML = `<div class="view search-view">
    <div class="page-head">
      <div>
        <div class="eyebrow">SEARCH</div>
        <div class="page-title" id="search-title">${q ? `“${esc(q)}” 的搜索结果` : '找一部片'}</div>
        <div class="page-sub">${q ? '所有片源同时查询，先返回的结果先展示；输入演员名也能直接找到作品。' : '输入片名或演员名并按回车，catTV会并行查询全部已启用片源；先返回的结果会立刻出现。'}</div>
      </div>
    </div>
    <div id="search-body"></div>
  </div>`;
  if (!q) {
    S.search = null;
    renderSearchIdle();
    return;
  }
  if (S.search && S.search.q === q && (S.search.loading || S.search.done)) {
    updateSearchBody();
    return;
  }
  startSearch(q);
}

function renderSearchIdle() {
  const body = $('#search-body'); if (!body) return;
  const hist = S.library.searches || [];
  const featured = (featuredSection()?.items || []).slice(0, 8);
  const suggestions = [];
  const seen = new Set();
  for (const it of featured) { if (!seen.has(it.title)) { seen.add(it.title); suggestions.push(it); } }
  let html = `<div class="search-history-block">`;
  if (hist.length) {
    html += `<div>
      <div class="history-block-title"><span>最近搜索</span><button class="section-link" data-action="clear-searches">清空搜索记录</button></div>
      <div class="chips-wrap" style="margin-top:10px">${hist.map(s => `<button class="chip" data-action="search-do" data-q="${esc(s)}">${icon('clock', 13)} ${esc(s)}</button>`).join('')}</div>
    </div>`;
  }
  if (suggestions.length) {
    html += `<div>
      <div class="history-block-title"><span>试试这些</span></div>
      <div class="chips-wrap" style="margin-top:10px">${suggestions.map(it => `<button class="chip" data-action="search-do" data-q="${esc(it.title)}">${icon('compass', 13)} ${esc(it.title)}</button>`).join('')}</div>
    </div>`;
  }
  html += `<div class="source-strip" style="margin-top:6px">
      <span class="strip-title">${icon('layers', 15)} 当前参与搜索的片源</span>
      ${S.sources.filter(s => s.enabled !== false && s.searchable).map(s => `<span class="health-item"><span class="dot ${s.state === 'ready' ? 'ok' : 'idle'}"></span><b>${esc(s.name)}</b></span>`).join('')}
      <span class="spacer"></span>
      <button class="section-link" data-action="nav" data-route="/sources">管理片源 ${icon('chevron-right', 14)}</button>
    </div>
  </div>`;
  body.innerHTML = html;
}

function startSearch(q) {
  const prev = S.search;
  if (prev?.controller) { try { prev.controller.abort(); } catch {} }
  const st = {
    q, seq: ++S.searchSeq, groups: [], map: new Map(), statuses: {},
    loading: true, done: false, error: '', controller: new AbortController(),
  };
  for (const s of S.sources.filter(s => s.enabled !== false && s.searchable)) {
    st.statuses[s.key] = { state: s.builtin ? 'waiting' : 'waiting', name: s.name, count: 0, latency: 0, error: '', builtin: !!s.builtin };
  }
  S.search = st;
  updateSearchBody();
  api.streamSearch(q, {
    signal: st.controller.signal,
    onEvent: evt => { if (S.search !== st) return; handleSearchEvent(st, evt); },
  }).then(() => {
    if (S.search !== st) return;
    finishSearch(st);
  }).catch(err => {
    if (S.search !== st || err?.name === 'AbortError') return;
    st.loading = false; st.error = err.message || '搜索失败';
    finishSearch(st);
  });
}

function finishSearch(st) {
  st.loading = false;
  st.done = true;
  for (const k of Object.keys(st.statuses)) {
    if (st.statuses[k].state === 'waiting') st.statuses[k].state = 'timeout';
  }
  // Push q into local history for the idle view next time.
  const list = [st.q, ...(S.library.searches || []).filter(x => x.toLowerCase() !== st.q.toLowerCase())].slice(0, 12);
  S.library.searches = list;
  if (S.search === st) updateSearchBody();
}

// How well a result title matches what the user typed: exact > prefix >
// substring > partial reverse match. Without this a page full of
// "狂飙之XXX" micro-dramas buries the actual show 《狂飙》.
function searchTitleRank(title, q) {
  const t = normTitle(title || ''), n = normTitle(q || '');
  if (!n || !t) return 0;
  if (t === n) return 100;
  if (t.startsWith(n)) return 70;
  if (t.includes(n)) return 40;
  if (t.length >= 2 && n.includes(t)) return 20;
  return 0;
}

function addSearchItem(st, item, personHit = false) {
  if (!item || !item.title) return;
  registerItem(item);
  const gkey = normTitle(item.title) || item.title;
  let g = st.map.get(gkey);
  if (!g) {
    g = { key: gkey, title: item.title, year: item.year || '', type: item.type || '', posterItem: item, items: [], sources: [] };
    st.map.set(gkey, g); st.groups.push(g);
  }
  if (personHit) g.personHit = true;
  if (!g.items.some(x => x.id === item.id)) {
    g.items.push(item);
    if (!g.sources.some(x => x.source === item.source)) g.sources.push({ source: item.source, sourceName: item.sourceName || item.source, item });
  }
}

function resortSearch(st) {
  // Relevance first (exact / prefix / substring), then person credits
  // (on a name query every title ranks 0, so its works come first), then
  // cross-source coverage.
  st.groups.sort((a, b) =>
    (searchTitleRank(b.title, st.q) - searchTitleRank(a.title, st.q)) ||
    (Number(!!b.personHit) - Number(!!a.personHit)) ||
    (b.sources.length - a.sources.length) ||
    (Number(b.sources.some(s => s.source === 'mujian')) - Number(a.sources.some(s => s.source === 'mujian'))) ||
    String(a.title || '').localeCompare(String(b.title || ''), 'zh'));
}

function handleSearchEvent(st, evt) {
  if (!evt) return;
  if (evt.type === 'done') { finishSearch(st); return; }
  if (evt.type !== 'result') return;
  const key = evt.source;
  if (!key) return;
  const items = Array.isArray(evt.items) ? evt.items : [];
  const phase = evt.phase || 'fast';
  // Instant local shelf: titles already known from the home pool, streamed
  // before any catalogue answers. It never appears as a source chip.
  if (key === 'local') {
    if (!items.length) return;
    for (const item of items) addSearchItem(st, item, false);
    st.localCount = (st.localCount || 0) + items.length;
    resortSearch(st);
    scheduleSearchBodyUpdate();
    return;
  }
  // Person credits stream on their own pseudo-source so they never pollute
  // the per-source status chips.
  if (key === 'person' || phase === 'person') {
    if (!items.length) return;
    if (!st.person) st.person = { count: 0 };
    for (const item of items) addSearchItem(st, item, true);
    st.person.count += items.length;
    resortSearch(st);
    scheduleSearchBodyUpdate();
    return;
  }
  const prev = st.statuses[key];
  const more = phase === 'more' && prev && prev.state === 'done';
  st.statuses[key] = {
    state: more ? 'done' : (evt.error && !items.length ? 'error' : 'done'),
    name: evt.sourceName || prev?.name || key,
    count: (more ? (prev.count || 0) : 0) + items.length,
    latency: evt.latencyMs || prev?.latency || 0,
    error: more ? '' : (evt.error || ''),
  };
  for (const item of items) addSearchItem(st, item, false);
  resortSearch(st);
  scheduleSearchBodyUpdate();
}

// Multiple source results (and cache replays) usually arrive in the same
// frame; rebuilding the whole result grid per event made a cached answer take
// hundreds of milliseconds. Coalesce redraws to one per animation frame.
let _searchBodyRaf = 0;
function scheduleSearchBodyUpdate() {
  if (_searchBodyRaf) return;
  _searchBodyRaf = requestAnimationFrame(() => {
    _searchBodyRaf = 0;
    updateSearchBody();
  });
}

function updateSearchBody() {
  const body = $('#search-body'); if (!body || S.route.name !== 'search') return;
  const st = S.search;
  if (!st) { renderSearchIdle(); return; }
  const content = $('#content');
  const scroll = content.scrollTop;
  const entries = Object.entries(st.statuses);
  const doneSources = entries.filter(([, s]) => s.state === 'done' && s.count > 0).length;
  const personGroups = st.groups.filter(g => g.personHit);
  const personMode = !!st.person && personGroups.length > 0;
  const chip = ([, s]) => {
    if (s.state === 'waiting') return `<span class="status-chip is-active"><span class="dot wait"></span>${esc(s.name)} <em>搜索中</em></span>`;
    if (s.state === 'error') return `<span class="status-chip is-error" title="${esc(s.error)}"><span class="dot err"></span>${esc(s.name)} <em>失败</em></span>`;
    if (s.state === 'timeout') return `<span class="status-chip" title="在超时时间内没有返回"><span class="dot idle"></span>${esc(s.name)} <em>超时</em></span>`;
    return `<span class="status-chip"><span class="dot ${s.latency > 2600 ? 'slow' : 'ok'}"></span>${esc(s.name)} <em>${s.count} 条 · ${s.latency}ms</em></span>`;
  };
  let chips = '';
  if (entries.length) {
    if (entries.length <= 8) {
      chips = entries.map(chip).join('');
      if (personMode) chips += `<span class="status-chip"><span class="dot ok"></span>演员作品 <em>${personGroups.length} 部</em></span>`;
    } else {
      const weight = ([, s]) => s.state === 'done' && s.count > 0 ? 0 : s.state === 'waiting' ? 1 : s.state === 'done' ? 2 : s.state === 'timeout' ? 3 : 4;
      const sorted = entries.slice().sort((a, b) => weight(a) - weight(b) || (b[1].count || 0) - (a[1].count || 0) || ((b[1].builtin ? 1 : 0) - (a[1].builtin ? 1 : 0)));
      const shown = sorted.slice(0, 5);
      const waiting = entries.filter(([, s]) => s.state === 'waiting').length;
      const failed = entries.filter(([, s]) => s.state === 'error' || s.state === 'timeout').length;
      const zero = entries.filter(([, s]) => s.state === 'done' && !s.count).length;
      const lead = personMode ? `演员作品 ${personGroups.length} 部 · 片源命中 ${doneSources}` : `有结果 ${doneSources}`;
      chips = `<span class="status-chip ${st.loading ? 'is-active' : ''}">${st.loading ? '<span class="dot wait"></span>' : '<span class="dot ok"></span>'}并行搜索 ${entries.length} 个源 <em>${lead}${zero ? ` · 无结果 ${zero}` : ''}${failed ? ` · 失败/超时 ${failed}` : ''}${waiting ? ` · 进行中 ${waiting}` : ''}</em></span>`
        + shown.map(chip).join('')
        + (entries.length > shown.length ? `<span class="status-chip" title="完整状态可在片源管理查看">… 另有 ${entries.length - shown.length} 个源</span>` : '');
    }
  }

  let html = `<div class="search-status">${chips || '<span class="status-chip"><span class="dot idle"></span>没有可搜索的片源</span>'}</div>`;
  if (st.error) html += `<div class="inline-error">${icon('alert', 16)} ${esc(st.error)} <span class="spacer"></span><button class="section-link" data-action="search-retry">重试</button></div>`;

  if (st.groups.length) {
    if (personMode) {
      html += `<div class="result-summary person-summary">${icon('user', 14)} 找到 <b>${personGroups.length}</b> 部与「<b>${esc(st.q)}</b>」相关的作品${st.loading ? ' · 仍在搜索其他片源…' : ''}</div>`;
    } else if (st.loading && doneSources === 0) {
      html += `<div class="result-summary">已找到 <b>${st.groups.length}</b> 部相关影片 · 正在向 ${entries.length} 个片源确认…</div>`;
    } else if (!st.loading && doneSources === 0) {
      html += `<div class="result-summary">找到 <b>${st.groups.length}</b> 部相关影片 · 片源本次均超时，暂由本地速览给出</div>`;
    } else {
      html += `<div class="result-summary">找到 <b>${st.groups.length}</b> 部相关影片，来自 <b>${doneSources}</b> 个片源${st.loading ? ' · 仍在搜索其他片源…' : ''}</div>`;
    }
    html += `<div class="poster-grid">${st.groups.map(g => {
      const primary = g.items[0];
      return posterCard(primary, { count: g.sources.length, reason: g.personHit ? '出演作品' : '' });
    }).join('')}</div>`;
  } else if (st.loading) {
    html += `<div class="poster-grid">${skeletonCards(6)}</div>`;
  } else if (!st.error) {
    html += `<div class="empty-state"><div class="empty-icon">${icon('search', 24)}</div><h3>没有找到 “${esc(st.q)}”</h3><p>片名可以更短一些，或者确认片源已经启用。不同片源收录的译名可能不同，试试原名或集数关键词。</p><div style="display:flex;gap:8px"><button class="btn btn-primary btn-sm" data-action="nav" data-route="/sources">${icon('plus', 15)} 导入更多片源</button><button class="btn btn-ghost btn-sm" data-action="search-retry">重新搜索</button></div></div>`;
  }
  body.innerHTML = html;
  content.scrollTop = scroll;
}

// ---------- Discover ----------
const FALLBACK_CATS = [
  { id: 'all', name: '全部' }, { id: 'movie', name: '电影' }, { id: 'series', name: '电视剧' },
  { id: 'anime', name: '动漫' }, { id: 'variety', name: '综艺' }, { id: 'doc', name: '纪录片' },
  { id: 'short', name: '短剧' }, { id: 'action', name: '动作' }, { id: 'comedy', name: '喜剧' },
  { id: 'romance', name: '爱情' }, { id: 'scifi', name: '科幻' }, { id: 'suspense', name: '悬疑' },
  { id: 'crime', name: '犯罪' }, { id: 'horror', name: '恐怖' }, { id: 'war', name: '战争' },
  { id: 'fantasy', name: '奇幻' }, { id: 'animation', name: '动画电影' },
];

function discoverSource() {
  const src = S.route.params.source || 'all';
  return (src === 'mujian' || src === 'unified') ? 'all' : src;
}

function renderDiscover() {
  const content = $('#content'); if (!content) return;
  const source = discoverSource();
  const cat = S.route.params.cat || '';
  const key = `${source}|${cat}`;
  if (S.browse.key !== key) {
    const prevSeq = S.browse.seq || 0;
    S.browse = { key, source, cat, data: null, cats: S.browse.cats || [], loading: true, loadingMore: false, error: '', seq: prevSeq + 1, page: '1' };
    content.scrollTop = 0;
    paintDiscover(false);
    fetchBrowse(false);
  } else {
    paintDiscover(false);
  }
}

async function fetchBrowse(append) {
  const b = S.browse;
  const seq = b.seq;
  const page = append ? String(Number(b.page || '1') + 1) : '1';
  if (append) { b.loadingMore = true; paintDiscover(true); }
  else { b.loading = true; b.error = ''; paintDiscover(false); }
  try {
    const res = await api.browse({ source: b.source, cat: b.cat, page });
    if (b.seq !== S.browse.seq) return;
    registerItems(res.items || []);
    if (Array.isArray(res.categories) && res.categories.length) b.cats = res.categories;
    if (append && b.data) {
      const ids = new Set((b.data.items || []).map(i => i.id));
      b.data.items = [...(b.data.items || []), ...(res.items || []).filter(i => !ids.has(i.id))];
      b.data.hasMore = !!res.hasMore;
    } else {
      b.data = res;
    }
    b.page = page;
    b.loading = false; b.loadingMore = false; b.error = '';
    const st = S.sourceStatus[b.source];
    if (st) { st.state = 'ready'; st.latencyMs = res.latencyMs || st.latencyMs || 0; }
  } catch (e) {
    if (b.seq !== S.browse.seq) return;
    // The selected source disappeared (e.g. auto failover replaced it): fall
    // back to the unified browser once instead of showing a dead end.
    if (b.source !== 'all' && !append && /片源/.test(e.message || '')) {
      S.route.params.source = 'all';
      b.source = 'all';
      b.key = `all|${b.cat}`;
      fetchBrowse(false);
      return;
    }
    b.loading = false; b.loadingMore = false;
    b.error = e.message || '加载失败';
  }
  paintDiscover(true);
}

function paintDiscover(preserveScroll) {
  const content = $('#content'); if (!content || S.route.name !== 'discover') return;
  const b = S.browse;
  const scroll = content.scrollTop;
  const sources = S.sources.filter(s => s.kind === 'cms' && s.enabled !== false);
  const cats = (b.cats?.length ? b.cats : FALLBACK_CATS);
  const sourceChips = [
    `<button class="chip ${b.source === 'all' ? 'is-active' : ''}" data-action="discover-source" data-source="all">${icon('layers', 13)} 全部片源</button>`,
    ...sources.map(s => {
      const state = S.sourceStatus[s.key] || s;
      const dot = !state ? 'idle' : state.state === 'ready' ? 'ok' : state.state === 'slow' ? 'slow' : state.state === 'error' || state.state === 'down' ? 'err' : 'idle';
      return `<button class="chip ${s.key === b.source ? 'is-active' : ''}" data-action="discover-source" data-source="${esc(s.key)}"><span class="dot ${dot}"></span>${esc(s.name || s.key)}</button>`;
    }),
  ].join('');
  const curCat = b.cat || 'all';
  const catChips = cats.map(c => `<button class="chip ${curCat === c.id ? 'is-active' : ''}" data-action="discover-cat" data-cat="${esc(c.id)}">${esc(c.name)}</button>`).join('');
  const catName = cats.find(c => c.id === curCat)?.name || '全部';
  const sourceName = b.source === 'all' ? '全部片源' : (S.sources.find(s => s.key === b.source)?.name || '该片源');

  let grid = '';
  if (b.loading && !b.data) {
    grid = `<div class="poster-grid">${skeletonCards(12)}</div>`;
  } else if (b.error && !b.data) {
    grid = `<div class="empty-state"><div class="empty-icon">${icon('alert', 24)}</div><h3>这个分类暂时没有加载出来</h3><p>${esc(b.error)}</p><div style="display:flex;gap:8px;margin-top:8px"><button class="btn btn-primary btn-sm" data-action="browse-retry">${icon('refresh', 15)} 重试</button><button class="btn btn-ghost btn-sm" data-action="discover-source" data-source="all">看全部片源</button></div></div>`;
  } else if (b.data) {
    const items = b.data.items || [];
    if (items.length) {
      grid = `<div class="poster-grid">${items.map(it => posterCard(it)).join('')}</div>`;
      if (b.data.hasMore) grid += `<div class="load-more"><button class="btn btn-ghost" data-action="browse-more" ${b.loadingMore ? 'disabled' : ''}>${b.loadingMore ? '正在加载…' : '加载更多'}</button></div>`;
      else grid += `<div class="load-more"><span class="section-sub">已经到底了 · ${esc(sourceName)} · ${esc(catName)} 共 ${items.length} 部</span></div>`;
    } else {
      grid = `<div class="empty-state"><div class="empty-icon">${icon('film', 24)}</div><h3>这个分类暂时是空的</h3><p>「${esc(catName)}」在 ${esc(sourceName)} 里没有内容，换一个分类或切换片源看看。</p></div>`;
    }
  }
  content.innerHTML = `<div class="view">
    <div class="page-head">
      <div><div class="eyebrow">DISCOVER</div><div class="page-title">发现</div></div>
      <div class="page-actions">
        <button class="btn btn-ghost btn-sm" data-action="nav" data-route="/anime">${icon('sparkle', 15)} 看番</button>
        <button class="btn btn-ghost btn-sm" data-action="nav" data-route="/ranks">${icon('trophy', 15)} 排行榜</button>
        <button class="icon-btn" data-action="browse-refresh" title="刷新">${icon('refresh', 18)}</button>
      </div>
    </div>
    <div class="filter-bar">
      <div class="filter-row"><span class="filter-label">片源</span><div class="filter-scroll">${sourceChips}</div></div>
      <div class="filter-row"><span class="filter-label">分类</span><div class="filter-scroll">${catChips}</div></div>
    </div>
    <div id="browse-grid">${grid}</div>
  </div>`;
  content.scrollTop = preserveScroll ? scroll : 0;
}

// ---------- Anime hub (看番) ----------
const ANIME_CATS = [
  { id: 'anime', name: '全部番剧' },
  { id: 'anime_jp', name: '日韩动漫' },
  { id: 'anime_cn', name: '国产动漫' },
  { id: 'anime_west', name: '欧美动漫' },
  { id: 'anime_hk', name: '港台动漫' },
  { id: 'anime_movie', name: '剧场版' },
];

function animeURL(source, cat) {
  const q = new URLSearchParams();
  if (source && source !== 'all') q.set('source', source);
  if (cat && cat !== 'anime') q.set('cat', cat);
  const qs = q.toString();
  return '/anime' + (qs ? `?${qs}` : '');
}

function renderAnime() {
  const content = $('#content'); if (!content) return;
  const source = S.route.params.source || 'all';
  const cat = ANIME_CATS.some(c => c.id === S.route.params.cat) ? S.route.params.cat : 'anime';
  const key = `${source}|${cat}`;
  if (!S.configs.length) refreshSourceConfigs().then(ok => { if (ok && S.route.name === 'anime') paintAnime(true); });
  if (S.anime.key !== key || !S.anime.data) {
    S.anime = { seq: (S.anime.seq || 0) + 1, key, source, cat, data: null, loading: true, loadingMore: false, error: '', page: '1', retried: false };
    content.scrollTop = 0;
    paintAnime(false);
    fetchAnime(false);
  } else {
    paintAnime(false);
  }
}

async function fetchAnime(append) {
  const a = S.anime;
  const seq = a.seq;
  const page = append ? String(Number(a.page || '1') + 1) : '1';
  if (append) { a.loadingMore = true; paintAnime(true); }
  else { a.loading = true; a.error = ''; paintAnime(false); }
  try {
    const res = await api.browse({ source: a.source, cat: a.cat, page });
    if (seq !== S.anime.seq) return;
    registerItems(res.items || []);
    if (append && a.data) {
      const ids = new Set((a.data.items || []).map(i => i.id));
      a.data.items = [...(a.data.items || []), ...(res.items || []).filter(i => !ids.has(i.id))];
      a.data.hasMore = !!res.hasMore;
    } else {
      a.data = res;
    }
    a.page = page; a.loading = false; a.loadingMore = false; a.error = '';
  } catch (e) {
    if (seq !== S.anime.seq) return;
    // A cold first visit can catch every source during its start-up burst;
    // retry once quietly before showing the error card.
    if (!append && !a.retried) {
      a.retried = true;
      setTimeout(() => {
        if (a.seq !== S.anime.seq || S.route.name !== 'anime') return;
        fetchAnime(false);
      }, 900);
      return;
    }
    a.loading = false; a.loadingMore = false; a.error = e.message || '加载失败';
  }
  paintAnime(true);
}

function paintAnime(preserveScroll) {
  const content = $('#content'); if (!content || S.route.name !== 'anime') return;
  const a = S.anime;
  const scroll = content.scrollTop;
  const cfgByKey = new Map((S.configs || []).map(c => [c.key, c]));
  const cms = (S.sources || []).filter(s => s.kind === 'cms' && s.enabled !== false);
  const animeSources = cms.filter(s => cfgByKey.get(s.key)?.anime);
  const otherSources = cms.filter(s => !cfgByKey.get(s.key)?.anime);
  const chip = (s, isAnime) => {
    const state = S.sourceStatus[s.key] || s;
    const dot = !state ? 'idle' : state.state === 'ready' ? 'ok' : state.state === 'slow' ? 'slow' : state.state === 'error' || state.state === 'down' ? 'err' : 'idle';
    return `<button class="chip ${isAnime ? 'is-anime' : ''} ${s.key === a.source ? 'is-active' : ''}" data-action="anime-source" data-source="${esc(s.key)}" title="${isAnime ? '番剧专源' : '综合片源'}"><span class="dot ${dot}"></span>${esc(s.name || s.key)}${isAnime ? '<em class="chip-tag">番</em>' : ''}</button>`;
  };
  const sourceChips = [
    `<button class="chip ${a.source === 'all' ? 'is-active' : ''}" data-action="anime-source" data-source="all">${icon('layers', 13)} 全部番源</button>`,
    ...animeSources.map(s => chip(s, true)),
    ...otherSources.map(s => chip(s, false)),
  ].join('');
  const catChips = ANIME_CATS.map(c => `<button class="chip ${a.cat === c.id ? 'is-active' : ''}" data-action="anime-cat" data-cat="${esc(c.id)}">${esc(c.name)}</button>`).join('');
  const catName = ANIME_CATS.find(c => c.id === a.cat)?.name || '全部番剧';
  const srcName = a.source === 'all' ? '全部番源' : (S.sources.find(s => s.key === a.source)?.name || '番剧源');

  let grid = '';
  if (a.loading && !a.data) {
    grid = `<div class="poster-grid">${skeletonCards(18)}</div>`;
  } else if (a.error && !a.data) {
    grid = `<div class="empty-state"><div class="empty-icon">${icon('alert', 24)}</div><h3>番剧这次没有加载出来</h3><p>${esc(a.error)}</p><div style="display:flex;gap:8px;margin-top:8px"><button class="btn btn-primary btn-sm" data-action="anime-retry">${icon('refresh', 15)} 重试</button><button class="btn btn-ghost btn-sm" data-action="anime-source" data-source="all">看全部番源</button></div></div>`;
  } else if (a.data) {
    const items = a.data.items || [];
    if (items.length) {
      grid = `<div class="poster-grid anime-grid">${items.map(it => posterCard(it)).join('')}</div>`;
      if (a.data.hasMore) grid += `<div class="load-more"><button class="btn btn-ghost" data-action="anime-more" ${a.loadingMore ? 'disabled' : ''}>${a.loadingMore ? '正在加载…' : '加载更多番剧'}</button></div>`;
      else grid += `<div class="load-more"><span class="section-sub">已经到底了 · ${esc(srcName)} · ${esc(catName)} 共 ${items.length} 部</span></div>`;
    } else {
      grid = `<div class="empty-state"><div class="empty-icon">${icon('sparkle', 24)}</div><h3>这个分区暂时是空的</h3><p>「${esc(catName)}」在 ${esc(srcName)} 里没有收录，换一个分类或切换到全部番源看看。有些综合片源没有细分动漫子类，选「全部番剧」即可浏览它的全部动漫。</p><div style="display:flex;gap:8px;margin-top:8px"><button class="btn btn-primary btn-sm" data-action="anime-cat" data-cat="anime">看全部番剧</button></div></div>`;
    }
  }

  content.innerHTML = `<div class="view anime-view">
    <div class="page-head anime-head">
      <div>
        <div class="eyebrow">ANIME · 看番</div>
        <div class="page-title">看番</div>
        <div class="page-sub">番剧专源与全部点播源的动漫分区聚合；日韩新番、国产国创、剧场版一页直达，点开即播。</div>
      </div>
      <div class="page-actions">
        <span class="anime-badge pill pill-accent" title="已启用的番剧专源数量">${icon('sparkle', 13)} 番剧源 ${animeSources.length}</span>
        <button class="btn btn-ghost btn-sm" data-action="anime-refresh">${icon('refresh', 15)} 刷新</button>
      </div>
    </div>
    <div class="filter-bar anime-filters">
      <div class="filter-row"><span class="filter-label">番源</span><div class="filter-scroll">${sourceChips}</div></div>
      <div class="filter-row"><span class="filter-label">类型</span><div class="filter-scroll">${catChips}</div></div>
    </div>
    <div id="anime-grid">${grid}</div>
  </div>`;
  content.scrollTop = preserveScroll ? scroll : 0;
}

// ---------- Ranks ----------
async function renderRanks() {
  const st = S.ranks;
  if (!st.data && !st.loading) {
    st.loading = true; st.error = '';
    paintRanks(false);
    const seq = ++st.seq;
    try {
      const res = await api.ranks();
      if (seq !== st.seq) return;
      st.data = res;
      st.loading = false; st.error = '';
    } catch (e) {
      if (seq !== st.seq) return;
      st.loading = false; st.error = e.message || '排行榜加载失败';
    }
    if (S.route.name === 'ranks') paintRanks(false);
    return;
  }
  paintRanks(false);
}

function rankRow(item, idx) {
  registerItem(item);
  const poster = posterURL(item);
  const meta = [item.year, item.type, item.sourceName].filter(Boolean).join(' · ');
  const score = Number(item.score) > 0 ? `<span class="rank-score">${esc(item.score)}<small>分</small></span>` : '';
  return `<button class="rank-row ${idx < 3 ? `is-top is-p${idx + 1}` : ''}" data-action="open-detail" data-source="${esc(item.source || '')}" data-id="${esc(item.vodId || '')}">
    <span class="rank-no">${idx + 1}</span>
    <span class="rank-thumb"><span class="poster-fallback"><span>${esc(item.title || '')}</span></span>${poster ? `<img loading="lazy" decoding="async" data-src="${esc(poster)}" alt="">` : ''}</span>
    <span class="rank-info">
      <span class="rank-title">${esc(item.title || '未命名')}</span>
      <span class="rank-meta">${esc(meta || '—')}</span>
      ${item.remarks ? `<span class="rank-remarks">${esc(item.remarks)}</span>` : ''}
    </span>
    ${score}
    <span class="rank-go">${icon('chevron-right', 16)}</span>
  </button>`;
}

function paintRanks(preserveScroll) {
  const content = $('#content'); if (!content || S.route.name !== 'ranks') return;
  const scroll = content.scrollTop;
  const st = S.ranks;
  const boards = st.data?.boards || [];
  if (!st.board || (boards.length && !boards.some(b => b.id === st.board))) st.board = boards[0]?.id || 'hot';
  const board = boards.find(b => b.id === st.board) || boards[0] || null;
  const boardIcons = { hot: 'flame', new: 'sparkle', high: 'shield', series: 'tv', anime: 'film' };
  const tabs = boards.map(b => `<button class="rank-tab ${b.id === st.board ? 'is-active' : ''}" data-action="rank-board" data-board="${esc(b.id)}">${icon(boardIcons[b.id] || 'trophy', 15)}<span>${esc(b.title)}</span></button>`).join('');
  let body = '';
  if (st.loading && !st.data) {
    body = `<div class="rank-list">${Array.from({ length: 8 }, () => `<div class="rank-row is-skeleton"><span class="rank-no">&nbsp;</span><span class="rank-thumb"></span><span class="rank-info"><span class="rank-title">&nbsp;</span><span class="rank-meta">&nbsp;</span></span></div>`).join('')}</div>`;
  } else if (st.error && !st.data) {
    body = `<div class="empty-state"><div class="empty-icon">${icon('alert', 24)}</div><h3>排行榜没有加载出来</h3><p>${esc(st.error)}</p><button class="btn btn-primary btn-sm" data-action="rank-retry">${icon('refresh', 15)} 重试</button></div>`;
  } else if (!boards.length) {
    body = `<div class="empty-state"><div class="empty-icon">${icon('trophy', 24)}</div><h3>榜单还在统计中</h3><p>先到首页让片源返回一些内容，排行榜会根据多源收录、评分与更新时间自动生成。</p><button class="btn btn-primary btn-sm" data-action="rank-retry">${icon('refresh', 15)} 开始统计</button></div>`;
  } else if (board) {
    body = `<div class="rank-board-head"><div><div class="rank-board-title">${esc(board.title)}</div><div class="rank-board-sub">${esc(board.subtitle || '')} · 共 ${board.items.length} 部</div></div>
      <button class="btn btn-ghost btn-sm" data-action="rank-retry">${icon('refresh', 14)} 重新统计</button></div>
      <div class="rank-list">${board.items.map(rankRow).join('')}</div>`;
  }
  content.innerHTML = `<div class="view">
    <div class="page-head">
      <div><div class="eyebrow">RANKS</div><div class="page-title">影视排行榜</div><div class="page-sub">按片源提供的豆瓣评分由高到低排序 · 同分时参考收录数与年份</div></div>
    </div>
    ${boards.length ? `<div class="rank-tabs">${tabs}</div>` : ''}
    ${body}
  </div>`;
  content.scrollTop = preserveScroll ? scroll : 0;
}

// ---------- Detail ----------
async function loadDetail(source, id, { keepAlive = false } = {}) {
  const content = $('#content'); if (!content) return;
  source = source || 'mujian'; id = id || '';
  if (!id) { S.routeSeq++; content.innerHTML = emptyView('没有指定影片', '返回首页重新选择一部影片。'); return; }
  if (S.detail.data && S.detail.source === source && S.detail.id === id && !S.detail.error && !keepAlive) {
    S.detail.alternatives = findAlternatives(S.detail.data);
    renderDetail();
    return;
  }
  const seq = ++S.detail.seq;
  S.detail = { seq, loading: true, error: '', data: null, source, id, alternatives: [], lineIndex: 0 };
  content.scrollTop = 0;
  renderDetail();
  try {
    const d = await getDetail(source, id, { force: keepAlive });
    if (seq !== S.detail.seq || S.route.name !== 'detail') return;
    S.detail.loading = false; S.detail.data = d;
    S.detail.alternatives = findAlternatives(d);
    if (!d.id) d.id = `${source}:${d.vodId || id}`;
    registerItem(d);
    if (d.notice) toast(d.notice, 'info', 4200);
    renderDetail();
  } catch (e) {
    if (seq !== S.detail.seq || S.route.name !== 'detail') return;
    S.detail.loading = false; S.detail.error = e.message || '读取详情失败';
    renderDetail();
  }
}

function emptyView(title, text, buttons = '') {
  return `<div class="view"><div class="empty-state" style="margin-top:40px"><div class="empty-icon">${icon('alert', 24)}</div><h3>${esc(title)}</h3><p>${esc(text)}</p>${buttons}</div></div>`;
}

function historyFor(itemId) {
  return S.library.history?.[itemId] || null;
}

// Cast names arrive as a single comma/slash separated string from the CMS.
function parsePeopleNames(raw, limit = 12) {
  // CMS rows sometimes split a full Western name on commas
  // ("Alan,Sidney,Patrick,Rickman"); consecutive single Latin words are one
  // person, so merge them back before de-duplicating.
  const chunks = [];
  for (const part of String(raw || '').split(/[\/,，、;；|]+/)) {
    const n = part.trim();
    if (!n) continue;
    const single = /^[A-Za-z][A-Za-z.'\-]{1,}$/.test(n);
    const last = chunks[chunks.length - 1];
    if (single && last && last.words > 0 && last.words < 5) {
      last.name += ' ' + n; last.words++;
    } else {
      chunks.push({ name: n, words: single ? 1 : 0 });
    }
  }
  const seen = new Set();
  const out = [];
  for (const c of chunks) {
    if (seen.has(c.name)) continue;
    seen.add(c.name);
    out.push(c.name);
    if (out.length >= limit) break;
  }
  return out;
}

// "相关推荐" is scored, not sampled: shared cast beats shared director,
// which beats a franchise/series match, which beats same-type + same-year.
// A candidate with no real link is dropped instead of padding the grid with
// random rows from the same source.
function personKeySet(raw) {
  const set = new Set();
  const cleaned = String(raw || '').replace(/[（(\[【][^）)\]】]*[）)\]】]/g, ' ');
  for (const part of cleaned.split(/[\/,，、;；|\n\r]+/)) {
    const k = normTitle(part);
    if (k && Array.from(k).length >= 2) set.add(k);
  }
  return set;
}

function titleCoreKey(title) {
  let t = String(title || '').trim();
  const m = t.match(/^[^:：·—(（\[【_]+/);
  if (m && m[0]) t = m[0];
  const r = Array.from(normTitle(t));
  while (r.length > 3) {
    const c = r[r.length - 1];
    if (/\d/.test(c) || '季部集篇章下上'.includes(c)) { r.pop(); continue; }
    if ('一二三四五六七八九十'.includes(c) && (r[r.length - 2] === '第' || r[r.length - 2] === '之')) { r.pop(); continue; }
    if (c === '第') { r.pop(); continue; }
    break;
  }
  return r.join('');
}

function typeTokenSet(raw) {
  const set = new Set();
  for (const t of String(raw || '').split(/[\/,，、;；|\s]+/)) {
    const x = t.trim();
    if (x) set.add(x.toLowerCase());
  }
  return set;
}

const BROAD_TYPES = new Set(['电影','电视剧','动漫','综艺','纪录片','短剧','动画','剧集','连续剧','国产剧','港剧','台剧','日剧','韩剧','美剧','英剧','泰剧','欧美剧','海外剧','微电影','movie','tv','anime','variety','documentary']);

function relatedForDetail(d, limit = 8) {
  if (!d || !d.title) return [];
  const selfKey = normTitle(d.title);
  const actors = personKeySet(d.actors);
  const dirs = personKeySet(d.director);
  const core = titleCoreKey(d.title);
  const types = typeTokenSet(d.type);
  const seen = new Set([selfKey]);
  const out = [];
  for (const sec of (S.home?.sections || [])) {
    for (const it of (sec.items || [])) {
      if (!it || !it.title || it.id === d.id) continue;
      const tk = normTitle(it.title);
      if (!tk || seen.has(tk)) continue;
      seen.add(tk);
      if (/解说|影评/.test(String(it.title || ''))) continue;
      let score = 0;
      let reason = '';
      let actorHit = '';
      for (const a of personKeySet(it.actors)) { if (actors.has(a)) { actorHit = a; break; } }
      if (actorHit) { score += 45; reason = '同主演'; }
      else {
        for (const x of personKeySet(it.director)) { if (dirs.has(x)) { reason = '同导演'; score += 30; break; } }
      }
      if (actorHit && core && titleCoreKey(it.title) === core) score += 36;
      else if (!actorHit && !reason && core && titleCoreKey(it.title) === core) { score += 36; reason = '同系列'; }
      let sharedExtra = '', sharedBroad = false;
      for (const t of typeTokenSet(it.type)) {
        if (!types.has(t)) continue;
        if (BROAD_TYPES.has(t)) sharedBroad = true;
        else if (!sharedExtra) sharedExtra = t;
      }
      if (sharedExtra) { score += 12; if (!reason) reason = '同题材 · ' + sharedExtra; if (sharedBroad) score += 2; }
      else if (sharedBroad) score += 2;
      if (d.year && it.year && String(d.year) === String(it.year)) score += 8;
      if (d.area && it.area && d.area === it.area) score += 4;
      if (score < 18) continue;
      out.push({ item: it, score, reason: reason || '相关' });
    }
  }
  out.sort((a, b) => b.score - a.score || (Number(b.item.year) || 0) - (Number(a.item.year) || 0));
  return out.slice(0, limit);
}

// The server ranks related titles against the full aggregate pool and the
// people index (including titles not on the current home shelves). The local
// list paints immediately; the API answer replaces it when it arrives.
const _relatedCache = new Map();
async function fillRelatedFromAPI(d) {
  const ck = `${d.source}|${d.id}`;
  let list = _relatedCache.get(ck);
  if (!list) {
    try {
      const res = await api.related(d.source, d.vodId || d.id);
      list = Array.isArray(res?.items) ? res.items.filter(r => r && r.item && r.item.title) : [];
      if (_relatedCache.size > 60) _relatedCache.clear();
      _relatedCache.set(ck, list);
    } catch { return; }
  }
  if (!list || !list.length) return;
  if (S.route.name !== 'detail' || !S.detail.data || S.detail.data.id !== d.id) return;
  const sec = $('#detail-related');
  const grid = $('#detail-related-grid');
  if (!sec || !grid) return;
  const selfKey = normTitle(d.title || '');
  const seen = new Set([selfKey]);
  const rows = [];
  for (const r of list) {
    const k = normTitle(r.item.title || '');
    if (!k || seen.has(k)) continue;
    seen.add(k);
    rows.push(r);
    if (rows.length >= 12) break;
  }
  if (!rows.length) return;
  grid.innerHTML = rows.map(r => posterCard(r.item, { reason: r.reason || '相关' })).join('');
  sec.hidden = false;
  const sub = sec.querySelector('[data-related-sub]');
  if (sub) sub.textContent = `相关影片 · ${rows.length} 部`;
}

function renderDetail(preserveScroll = false) {
  const content = $('#content'); if (!content || S.route.name !== 'detail') return;
  const st = S.detail;
  const scroll = content.scrollTop;
  if (st.loading) {
    content.innerHTML = `<div class="view"><div class="detail-loading"><div class="spinner" style="border-color:var(--line-strong);border-top-color:var(--accent)"></div><span>正在读取影片详情…</span></div></div>`;
    return;
  }
  if (st.error || !st.data) {
    content.innerHTML = emptyView('影片详情没有加载出来', st.error || '片源没有返回内容，可能是接口暂时不可用。',
      `<div style="display:flex;gap:8px;margin-top:12px"><button class="btn btn-primary btn-sm" data-action="detail-retry">${icon('refresh', 15)} 重试</button><button class="btn btn-ghost btn-sm" data-action="back">返回</button></div>`);
    return;
  }
  const d = st.data;
  registerItem(d);
  const alts = st.alternatives || [];
  const lines = d.lines || [];
  st.lineIndex = clamp(st.lineIndex || 0, 0, Math.max(0, lines.length - 1));
  const line = lines[st.lineIndex] || null;
  const hist = historyFor(d.id);
  const isFav = (S.library.favorites || []).some(f => f.id === d.id);
  let histLine = -1, histEp = 0;
  if (hist) {
    histLine = lines.findIndex(l => l.from === hist.line);
    if (histLine < 0 && hist.episode < (lines[0]?.episodes?.length || 0)) { histLine = 0; histEp = hist.episode; }
    else if (histLine >= 0) histEp = clamp(hist.episode || 0, 0, Math.max(0, lines[histLine].episodes.length - 1));
  }
  const playLabel = hist && histLine >= 0 && hist.position > 3 ? `继续播放 · ${hist.episodeName || '上次进度'} ${fmtTime(hist.position)}` : '立即播放';
  const bg = backdropURL(d);
  const poster = posterURL(d);
  const castList = [];
  {
    const seenCast = new Set();
    for (const n of parsePeopleNames(d.director, 4)) {
      const k = normTitle(n);
      if (!k || seenCast.has(k)) continue;
      seenCast.add(k); castList.push({ n, role: '导演' });
    }
    for (const n of parsePeopleNames(d.actors, 16)) {
      const k = normTitle(n);
      if (!k || seenCast.has(k)) continue;
      seenCast.add(k); castList.push({ n, role: '演员' });
    }
  }
  const related = relatedForDetail(d);
  const metaParts = [];
  if (d.year) metaParts.push(`<span>${esc(d.year)}</span>`);
  if (d.area) metaParts.push(`<span>${esc(d.area)}</span>`);
  if (d.lang) metaParts.push(`<span>${esc(d.lang)}</span>`);
  if (d.duration) metaParts.push(`<span>${esc(d.duration)}</span>`);
  if (d.updatedAt) metaParts.push(`<span>更新 ${esc(d.updatedAt)}</span>`);

  const altHtml = alts.length > 1 ? `<section class="detail-section">
      <div class="detail-section-head"><div class="detail-section-title">片源对比</div><span class="section-sub">${alts.length} 个片源提供这部影片</span></div>
      <div class="alt-sources">${alts.map(a => {
        const active = a.source === d.source && (a.vodId || a.id) === (d.vodId || d.id);
        const status = S.sourceStatus[a.source];
        return `<button class="alt-source ${active ? 'is-active' : ''}" data-action="alt-source" data-source="${esc(a.source)}" data-vod="${esc(a.vodId || '')}">
          <span class="dot ${active ? 'ok' : status?.state === 'error' ? 'err' : status?.state === 'slow' ? 'slow' : 'idle'}"></span>
          <span>${esc(a.sourceName || a.source)}</span>
          ${a.remarks ? `<span class="pill">${esc(a.remarks)}</span>` : ''}
        </button>`;
      }).join('')}</div>
    </section>` : '';

  const lineTabs = lines.map((l, i) => `<button class="line-tab ${i === st.lineIndex ? 'is-active' : ''}" data-action="detail-line" data-line="${i}">${esc(l.from || `线路 ${i + 1}`)} <em>${l.episodes.length}${l.episodes.length > 1 ? '集' : ''}</em></button>`).join('');

  let html = `<div class="view detail">
    <div class="detail-hero">
      <div class="detail-hero-bg">${bg ? `<img class="bg-img" decoding="async" data-src="${esc(bg)}" alt="">` : ''}</div>
      <div class="detail-hero-inner">
        <div class="detail-poster">
          ${poster ? `<img decoding="async" data-src="${esc(poster)}" alt="${esc(d.title)}">` : ''}
        </div>
        <div class="detail-info">
          <div class="detail-eyebrow">
            <span>${esc(d.sourceName || 'catTV')}</span>
            ${d.remarks ? `<span class="pill" style="background:rgba(224,164,90,.2);border-color:rgba(224,164,90,.32);color:#F3C98D">${esc(d.remarks)}</span>` : ''}
            ${d.score ? `<span class="detail-score">${esc(d.score)}<small>/ 10</small></span>` : ''}
          </div>
          <h1 class="detail-title">${esc(d.title || '未命名')}</h1>
          ${d.originalTitle && d.originalTitle !== d.title ? `<div class="detail-alias">${esc(d.originalTitle)}</div>` : ''}
          <div class="meta-line">
            ${d.type ? `<span class="pill">${esc(d.type)}</span>` : ''}
            ${metaParts.join('<span class="sep">/</span>')}
          </div>
          ${d.description ? `<p class="detail-desc" id="detail-desc">${esc(d.description)}</p>${d.description.length > 110 ? `<button class="section-link" data-action="desc-toggle" style="margin-top:4px;color:rgba(245,237,225,.72)">展开简介 ${icon('chevron-down', 13)}</button>` : ''}` : ''}
          <div class="detail-actions">
            <button class="btn btn-primary btn-lg" data-action="detail-play" ${!lines.length ? 'disabled' : ''}>${icon('play', 18)} ${esc(playLabel)}</button>
            <button class="btn-hero-glass ${isFav ? 'is-fav' : ''}" data-action="fav-toggle" data-id="${esc(d.id)}">${icon(isFav ? 'heart-fill' : 'heart', 17)} ${isFav ? '已收藏' : '收藏'}</button>
            ${alts.length > 1 ? `<button class="btn-hero-glass" data-action="detail-scroll-sources">${icon('layers', 16)} 其他 ${alts.length - 1} 个片源</button>` : ''}
          </div>
        </div>
      </div>
    </div>
    <div class="detail-body">
      ${d.notice ? `<div class="notice-bar" role="status">${icon('info', 15)}<span>${esc(d.notice)}</span></div>` : ''}
      ${alts.length > 1 ? `<div id="detail-alts">${altHtml}</div>` : ''}
      <section class="detail-section">
        <div class="detail-section-head">
          <div class="detail-section-title">播放线路</div>
          <span class="section-sub">${lines.length ? `共 ${lines.length} 条线路 · 播放失败会自动切换` : '暂无可播放线路'}</span>
        </div>
        ${lines.length ? `<div class="line-tabs" id="detail-lines">${lineTabs}</div><div class="episode-grid" id="detail-episodes">${episodesMarkup(d, st.lineIndex, hist)}</div>` : `<div class="empty-state no-lines"><div class="empty-icon">${icon('film', 22)}</div><h3>「${esc(d.sourceName || '这个片源')}」暂时没有可播放的地址</h3><p>上游片源还没有上传这一部的正片，或只返回了网页播放页。可以重试一次，也会自动帮你到别的片源找同名影片。</p><div class="no-lines-actions"><button class="btn btn-primary btn-sm" data-action="detail-retry">${icon('refresh', 15)} 重新获取</button><button class="btn btn-ghost btn-sm" data-action="detail-research">${icon('search', 15)} 换片源搜索</button></div></div>`}
      </section>
      ${castList.length ? `<section class="detail-section cast-section">
        <div class="detail-section-head"><div class="detail-section-title">演职员</div><span class="section-sub">${castList.length} 人 · 点按查看作品</span></div>
        <div class="cast-grid">${castList.map(c => {
          const initial = Array.from(c.n)[0] || '?';
          return `<button type="button" class="cast-card" data-action="cast-search" data-name="${esc(c.n)}" title="查看 ${esc(c.n)} 的作品">
            <span class="cast-avatar"><span class="cast-initial" aria-hidden="true">${esc(initial)}</span><img class="cast-photo" loading="lazy" decoding="async" data-img-low="1" alt="${esc(c.n)}" data-src="/api/cast/photo?name=${encodeURIComponent(c.n)}"></span>
            <b>${esc(c.n)}</b><span class="cast-role">${esc(c.role)}</span>
          </button>`;
        }).join('')}</div>
      </section>` : ''}
      <section class="detail-section">
        <div class="detail-section-head"><div class="detail-section-title">影片信息</div></div>
        <div class="fact-grid">
          <div><span>导演</span><b>${esc(d.director || '—')}</b></div>
          <div><span>主演</span><b>${esc(d.actors || '—')}</b></div>
          <div><span>地区 / 语言</span><b>${esc([d.area, d.lang].filter(Boolean).join(' / ') || '—')}</b></div>
          <div><span>片源</span><b>${esc(d.sourceName || d.source || '—')}</b></div>
          ${d.originalTitle ? `<div><span>别名</span><b>${esc(d.originalTitle)}</b></div>` : ''}
          ${d.updatedAt ? `<div><span>更新时间</span><b>${esc(d.updatedAt)}</b></div>` : ''}
        </div>
      </section>
      <section class="detail-section related-section" id="detail-related" ${related.length ? '' : 'hidden'}>
        <div class="detail-section-head"><div class="detail-section-title">相关推荐</div><span class="section-sub" data-related-sub>${related.length ? `相关影片 · ${related.length} 部` : ''}</span></div>
        <div class="related-grid" id="detail-related-grid">${related.map(r => posterCard(r.item, { reason: r.reason })).join('')}</div>
      </section>
    </div>
  </div>`;
  content.innerHTML = html;
  content.scrollTop = preserveScroll ? scroll : 0;
  fillRelatedFromAPI(d);
}

function episodesMarkup(d, lineIndex, hist) {
  const line = d.lines?.[lineIndex];
  if (!line || !line.episodes?.length) return '';
  const curEp = hist && hist.line === line.from ? hist.episode : -1;
  return line.episodes.slice(0, 400).map((ep, i) => {
    const current = i === curEp;
    const pct = current && hist.duration > 0 ? clamp(hist.position / hist.duration, 0, 1) : 0;
    return `<button class="episode-btn ${current ? 'is-current' : ''}" data-action="detail-ep" data-line="${lineIndex}" data-ep="${i}" title="${esc(ep.name)}">${esc(ep.name)}${current && pct > 0 ? `<span class="ep-progress" style="width:${Math.round(pct * 100)}%"></span>` : ''}</button>`;
  }).join('');
}

function updateDetailEpisodes() {
  const st = S.detail, d = st.data; if (!d) return;
  const hist = historyFor(d.id);
  $$('#detail-lines .line-tab').forEach((btn, i) => btn.classList.toggle('is-active', i === st.lineIndex));
  const box = $('#detail-episodes');
  if (box) box.innerHTML = episodesMarkup(d, st.lineIndex, hist);
}

// Warm the local playlist cache as soon as a detail page opens so the first
// play click does not wait for the upstream CDN handshake.
const _prefetched = new Map();
function prefetchFirstStream(d) {
  try {
    const lines = d?.lines || [];
    const li = preferDirectLine(lines, 0);
    const url = lines[li]?.episodes?.[0]?.url || '';
    if (!url || !/\.m3u8(\?|#|$)/i.test(url)) return;
    const ref = d.ref || '';
    const key = `${url}|${ref}`;
    const now = Date.now();
    if (_prefetched.has(key) && now - _prefetched.get(key) < 20000) return;
    _prefetched.set(key, now);
    (async () => {
      const r = await fetch(playableURL(url, ref), { cache: 'no-store' });
      if (!r.ok) return;
      const text = await r.text();
      // Master playlist: also warm the first variant (hls.js asks for it next).
      if (!text.includes('#EXT-X-STREAM-INF')) return;
      const next = text.split('\n').map(x => x.trim()).find(x => x && !x.startsWith('#'));
      if (next) {
        const nextUrl = next.startsWith('/') ? next : playableURL(next, ref);
        fetch(nextUrl, { cache: 'no-store' }).catch(() => {});
      }
    })().catch(() => {});
  } catch {}
}

function lineIsDirect(line) {
  const eps = line?.episodes || [];
  for (const ep of eps) {
    const u = String(ep.url || '').toLowerCase();
    if (!u) continue;
    if (u.includes('.m3u8') || u.includes('.mp4') || u.includes('.flv') || u.includes('.mkv')) return true;
    if (u.startsWith('/api/proxy')) return true;
  }
  return false;
}

// When a title offers both a landing-page line and a direct stream, start on
// the direct one so playback begins immediately.
function preferDirectLine(lines, idx) {
  if (!lines.length) return idx;
  if (lineIsDirect(lines[idx])) return idx;
  const i = lines.findIndex(lineIsDirect);
  return i >= 0 ? i : idx;
}

async function openDetailPlayer({ lineIndex = null, epIndex = null, useHistory = true } = {}) {
  const d = S.detail.data; if (!d) return;
  const lines = d.lines || [];
  if (!lines.length) { toast('这部影片暂时没有可播放的线路', 'warn'); return; }
  const hist = historyFor(d.id);
  let li = lineIndex;
  let ei = epIndex;
  let resume = null;
  if (li === null) {
    li = S.detail.lineIndex || 0;
    if (useHistory && hist) {
      const hl = lines.findIndex(l => l.from === hist.line);
      if (hl >= 0) { li = hl; ei = clamp(hist.episode || 0, 0, lines[hl].episodes.length - 1); resume = hist.position > 3 ? hist.position : null; }
    }
  } else if (useHistory && hist && hist.line === lines[li]?.from && hist.episode === ei && hist.position > 3) {
    resume = hist.position;
  }
  const directLi = preferDirectLine(lines, li);
  if (directLi !== li) { li = directLi; resume = null; }
  if (ei === null) ei = 0;
  if (!lines[li] || !lines[li].episodes.length) { toast('这条线路没有可播放的剧集', 'warn'); return; }
  ei = clamp(ei, 0, lines[li].episodes.length - 1);
  S.detail.alternatives = findAlternatives(d);
  player.open({ detail: d, lineIndex: li, episodeIndex: ei, alternatives: S.detail.alternatives, resume });
}

async function playItemById(source, id, histEntry = null) {
  if (!source || !id) return;
  if (S.busy) return;
  S.busy = true;
  let loadingToastShown = false;
  const timer = setTimeout(() => { loadingToastShown = true; toast('正在接通片源…', 'info', 1400); }, 350);
  try {
    const d = await getDetail(source, id);
    clearTimeout(timer);
    if (!d.lines || !d.lines.length) { toast('这部影片暂时没有可播放的线路', 'warn'); return; }
    let li = 0, ei = 0, resume = null;
    if (histEntry) {
      const hl = d.lines.findIndex(l => l.from === histEntry.line);
      if (hl >= 0) { li = hl; ei = clamp(histEntry.episode || 0, 0, d.lines[hl].episodes.length - 1); resume = histEntry.position > 3 ? histEntry.position : null; }
    }
    const directLi = preferDirectLine(d.lines, li);
    if (directLi !== li) { li = directLi; resume = null; }
    player.open({ detail: d, lineIndex: li, episodeIndex: ei, alternatives: findAlternatives(d), resume });
  } catch (e) {
    clearTimeout(timer);
    toast(e.message || '无法打开这部影片', 'err');
  } finally {
    S.busy = false;
    void loadingToastShown;
  }
}

// ---------- Library ----------
function renderLibraryView() {
  const content = $('#content'); if (!content || S.route.name !== 'library') return;
  const tab = S.libraryTab;
  const hist = historyList();
  const favs = S.library.favorites || [];
  let body = '';
  if (tab === 'history') {
    if (hist.length) {
      body = `<div class="lib-grid">${hist.map(h => {
        const it = h.item; registerItem(it);
        const pct = h.duration > 0 ? clamp(h.position / h.duration, 0, 1) : 0;
        return `<div class="lib-card" data-action="resume" data-id="${esc(it.id)}" role="button" tabindex="0">
          <div class="lib-thumb">${posterURL(it) ? `<img loading="lazy" data-src="${esc(posterURL(it))}" alt="">` : ''}</div>
          <div class="lib-info">
            <div class="lib-name">${esc(it.title || '未命名')}</div>
            <div class="lib-sub">${esc([h.episodeName, it.sourceName].filter(Boolean).join(' · '))}</div>
            <div class="lib-sub">${fmtTime(h.position)} / ${fmtTime(h.duration)} · ${esc(fmtRelative(h.updatedAt))}</div>
            <div class="lib-bar"><i style="width:${Math.round(pct * 100)}%"></i></div>
          </div>
          <button class="lib-remove" data-action="hist-remove" data-id="${esc(it.id)}" title="移除记录">${icon('x', 15)}</button>
        </div>`;
      }).join('')}</div>`;
    } else {
      body = `<div class="empty-state"><div class="empty-icon">${icon('clock', 24)}</div><h3>还没有观看记录</h3><p>开始看第一部影片后，播放进度会自动保存在这里，下次点开就能从原位继续。</p><button class="btn btn-primary btn-sm" data-action="nav" data-route="/">去首页看看</button></div>`;
    }
  } else {
    if (favs.length) {
      body = `<div class="poster-grid">${favs.map(it => posterCard(it)).join('')}</div>`;
    } else {
      body = `<div class="empty-state"><div class="empty-icon">${icon('heart', 24)}</div><h3>片单里还没有收藏</h3><p>在影片详情页点一下「收藏」，想看的片子就会留在这里。</p><button class="btn btn-primary btn-sm" data-action="nav" data-route="/discover">去发现好片</button></div>`;
    }
  }
  content.innerHTML = `<div class="view">
    <div class="page-head">
      <div><div class="eyebrow">LIBRARY</div><div class="page-title">我的片单</div><div class="page-sub">观看进度和收藏都只保存在这台设备上。</div></div>
      <div class="page-actions">
        <div class="tabs" role="tablist">
          <button class="tab ${tab === 'history' ? 'is-active' : ''}" data-action="lib-tab" data-tab="history">继续观看 <em>${hist.length}</em></button>
          <button class="tab ${tab === 'favorites' ? 'is-active' : ''}" data-action="lib-tab" data-tab="favorites">我的收藏 <em>${favs.length}</em></button>
        </div>
        ${tab === 'history' && hist.length ? `<button class="btn btn-ghost btn-sm" data-action="clear-history">${icon('trash', 14)} 清空观看记录</button>` : ''}
      </div>
    </div>
    ${body}
  </div>`;
}

// ---------- Live ----------
async function loadLive(refresh = false) {
  S.live.loading = true; S.live.error = '';
  paintLive();
  const seq = ++S.live.seq;
  try {
    const res = await api.live(refresh);
    if (seq !== S.live.seq) return;
    S.live.data = res; S.live.loading = false; S.live.error = '';
    applySources(res.sources);
  } catch (e) {
    if (seq !== S.live.seq) return;
    S.live.loading = false; S.live.error = e.message || '直播源加载失败';
  }
  paintLive();
}

function renderLive() {
  if (!S.live.data && !S.live.loading) { loadLive(false); return; }
  paintLive();
}

function paintLive(preserveScroll = false) {
  const content = $('#content'); if (!content || S.route.name !== 'live') return;
  const scroll = content.scrollTop;
  const st = S.live;
  let body = '';
  if (st.loading && !st.data) {
    body = `<div class="detail-loading"><div class="spinner" style="border-color:var(--line-strong);border-top-color:var(--accent)"></div><span>正在读取直播列表…</span></div>`;
  } else if (st.error && !st.data) {
    body = `<div class="empty-state"><div class="empty-icon">${icon('alert', 24)}</div><h3>直播列表没有加载出来</h3><p>${esc(st.error)}</p><button class="btn btn-primary btn-sm" data-action="live-retry">${icon('refresh', 15)} 重试</button></div>`;
  } else if (!st.data || !(st.data.channels || []).length) {
    body = `<div class="empty-state"><div class="empty-icon">${icon('tv', 24)}</div><h3>还没有直播源</h3><p>在「片源管理 → 直播 M3U」添加一份 M3U / M3U8 或 TVBox TXT 直播列表，频道会按分组出现在这里。</p><button class="btn btn-primary btn-sm" data-action="live-add-source">${icon('plus', 15)} 添加直播源</button></div>`;
  } else {
    const groups = ['全部', ...(st.data.groups || [])];
    if (!groups.includes(st.group)) st.group = '全部';
    const filter = (st.filter || '').trim().toLowerCase();
    const matched = st.data.channels.filter(c => (st.group === '全部' || c.group === st.group) && (!filter || (c.name || '').toLowerCase().includes(filter) || (c.group || '').toLowerCase().includes(filter)));
    // 9k+ channels are common after preset sync; render a window and page the
    // rest so the DOM stays light and channel switching remains instant.
    const limit = Math.max(200, Number(st.limit) || 300);
    const visible = matched.slice(0, limit);
    S.live.visible = visible;
    const groupHtml = groups.map(g => {
      const count = g === '全部' ? st.data.channels.length : st.data.channels.filter(c => c.group === g).length;
      return `<button class="live-group ${st.group === g ? 'is-active' : ''}" data-action="live-group" data-group="${esc(g)}"><span>${esc(g)}</span><em>${count}</em></button>`;
    }).join('');
    const channelsHtml = visible.length ? visible.map((c, i) => {
      const initial = (c.name || '?').trim().slice(0, 1);
      return `<button class="live-card" data-action="live-play" data-idx="${i}" title="${esc(c.name)}">
        <span class="live-logo" data-fallback="${esc(initial)}">${c.logo ? `<img loading="lazy" data-src="${esc(imageURL(c.logo))}" alt="">` : esc(initial)}</span>
        <span style="min-width:0"><span class="live-name" style="display:block">${esc(c.name || '未命名频道')}</span><span class="live-group-name" style="display:block">${esc(c.group || '其他')}</span></span>
      </button>`;
    }).join('') : `<div class="empty-state" style="grid-column:1/-1"><div class="empty-icon">${icon('search', 22)}</div><h3>没有匹配的频道</h3><p>换一个分组，或者清空筛选关键词。</p></div>`;
    const moreHtml = matched.length > visible.length
      ? `<div class="load-more"><button class="btn btn-ghost" data-action="live-more">显示更多频道（还有 ${matched.length - visible.length} 个）</button></div>` : '';
    body = `<div class="live-layout">
      <div class="live-groups">${groupHtml}</div>
      <div>
        <div class="searchbox" style="margin-bottom:14px;background:var(--surface-soft)">${icon('search', 16)}<input id="live-filter" type="text" placeholder="筛选频道名或分组…" value="${esc(st.filter || '')}" aria-label="筛选频道"></div>
        <div class="live-channels" id="live-channels">${channelsHtml}</div>
        ${moreHtml}
        <div class="load-more" style="padding-top:8px"><span class="section-sub">当前显示 ${visible.length} / 共 ${matched.length} 个频道 · 点击即可播放，直播不记录进度</span></div>
      </div>
    </div>`;
  }
  content.innerHTML = `<div class="view">
    <div class="page-head">
      <div><div class="eyebrow">LIVE</div><div class="page-title">电视直播</div><div class="page-sub">来自你添加的 M3U / TXT 播放列表，按原始分组展示。</div></div>
      <div class="page-actions">${st.data?.channels?.length ? `<button class="icon-btn" data-action="live-retry" title="刷新频道">${icon('refresh', 18)}</button>` : ''}</div>
    </div>
    ${body}
  </div>`;
  content.scrollTop = preserveScroll ? scroll : 0;
  const inp = $('#live-filter');
  if (inp) {
    inp.addEventListener('input', debounce(() => {
      S.live.filter = inp.value;
      S.live.limit = 300;
      paintLive(true);
      const again = $('#live-filter');
      if (again) {
        again.focus();
        const v = again.value; again.value = ''; again.value = v;
        try { again.setSelectionRange(v.length, v.length); } catch {}
      }
    }, 180));
  }
}

function liveURLScore(u, health) {
  const h = health[u];
  if (!h) return 0;
  const fresh = Date.now() - (h.failAt || 0) < 24 * 3600 * 1000;
  if (fresh && h.failAt && (!h.okAt || h.failAt >= h.okAt)) return -1;
  return h.okAt ? 1 : 0;
}

// Probe one live relay URL through the local proxy: resolves true when the
// playlist answers 2xx with M3U text. Never rejects.
function probeLiveURL(u, timeoutMs = 3400) {
  return new Promise(resolve => {
    let done = false;
    const ctrl = new AbortController();
    const timer = setTimeout(() => { if (!done) { done = true; try { ctrl.abort(); } catch {} resolve(false); } }, timeoutMs);
    fetch(playableURL(u), { signal: ctrl.signal, cache: 'no-store' }).then(async r => {
      if (done) return;
      if (!r.ok) { done = true; clearTimeout(timer); resolve(false); return; }
      const text = await r.text();
      if (done) return;
      done = true; clearTimeout(timer);
      resolve(/#EXTM3U/i.test(text) || /#EXTINF/i.test(text) || /<playlist/i.test(text));
    }).catch(() => { if (!done) { done = true; clearTimeout(timer); resolve(false); } });
  });
}

// Races the channel's relays and returns the first index whose manifest
// answers, or -1 when every line is dead. This is what keeps a channel with a
// dozen dead IPTV links from spinning on the player for minutes: the winner
// opens immediately and the failures are skipped up front.
function raceLiveURLs(urls, timeoutMs = 3400) {
  return new Promise(resolve => {
    let left = urls.length, done = false;
    urls.forEach((u, i) => {
      probeLiveURL(u, timeoutMs).then(ok => {
        left--;
        if (done) return;
        if (ok) { done = true; resolve(i); return; }
        if (left <= 0) { done = true; resolve(-1); }
      });
    });
    if (!urls.length) resolve(-1);
  });
}

async function playLiveChannel(idx) {
  const c = S.live.visible?.[idx]; if (!c || !c.URL && !c.url) return;
  const url = c.url || c.URL;
  const srcName = S.configs.find(cfg => cfg.key === c.source)?.name || '直播源';
  let health = {};
  try { health = JSON.parse(localStorage.getItem('mj-live-health') || '{}') || {}; } catch {}
  // Prefer URLs that connected before; demote lines that failed in the last day.
  const urls = Array.from(new Set([url, ...(Array.isArray(c.urls) ? c.urls : [])].filter(Boolean)))
    .map((u, i) => ({ u, i, s: liveURLScore(u, health) }))
    .sort((a, b) => (b.s - a.s) || (a.i - b.i))
    .map(x => x.u);
  let ordered = urls;
  if (urls.length > 1) {
    toast(`「${c.name || '直播'}」正在选择可用线路…`, 'info', 1400);
    const best = await raceLiveURLs(urls, 3400);
    if (best < 0) {
      toast(`「${c.name || '频道'}」暂时没有可用信号（已试 ${urls.length} 条线路），换一个频道试试`, 'warn', 3400);
      return;
    }
    ordered = [urls[best], ...urls.filter((_, i) => i !== best)];
  }
  const lines = ordered.map((u, i) => ({
    from: ordered.length > 1 ? `线路 ${i + 1}` : (c.group || '直播线路'),
    episodes: [{ name: '直播', url: u, index: 0 }],
  }));
  const detail = {
    id: `live:${c.source || 'live'}:${c.name}`, source: 'live', sourceName: srcName, vodId: '', title: c.name || '直播',
    type: '直播', remarks: c.group || '直播', description: `${c.group || '直播'} · ${srcName}`, poster: '', backdrop: '',
    ref: '', lines, isLive: true,
  };
  player.open({ detail, lineIndex: 0, episodeIndex: 0, alternatives: [], resume: null, autoplay: true });
}

// ---------- Sources ----------
async function refreshSourceConfigs() {
  try {
    const res = await api.sources();
    applySources(res.statuses || []);
    S.configs = res.configs || [];
    return true;
  } catch { return false; }
}

function renderSources() {
  const content = $('#content'); if (!content || S.route.name !== 'sources') return;
  content.innerHTML = `<div class="view">
    <div class="page-head">
      <div><div class="eyebrow">SOURCES</div><div class="page-title">片源管理</div><div class="page-sub">接入你自己的合法片源：Apple CMS（JSON / XML）、TVBox 配置里的原生 type 0/1 站点，或 M3U / TXT 直播列表。</div></div>
      <div class="page-actions"><button class="btn btn-ghost btn-sm" data-action="sources-refresh">${icon('refresh', 15)} 刷新状态</button></div>
    </div>
    <div class="sources-layout">
      <section class="panel">
        <div class="panel-head"><div><div class="panel-title" id="source-form-title">添加片源</div><div class="panel-sub">添加后会立即出现在首页、发现与搜索中。</div></div></div>
        <div class="tabs-mini" role="tablist">
          <button class="${S.sourcesTab === 'cms' ? 'is-active' : ''}" data-action="sources-tab" data-tab="cms">点播 CMS</button>
          <button class="${S.sourcesTab === 'm3u' ? 'is-active' : ''}" data-action="sources-tab" data-tab="m3u">直播 M3U</button>
          <button class="${S.sourcesTab === 'import' ? 'is-active' : ''}" data-action="sources-tab" data-tab="import">批量导入</button>
        </div>
        <div id="source-form">${sourceFormMarkup()}</div>
        <div id="source-report"></div>
      </section>
      <section class="panel">
        <div class="panel-head">
          <div><div class="panel-title">已接入片源 <span class="pill" id="source-count-pill"></span></div><div class="panel-sub">catTV不会托管任何视频文件；内置源仓只聚合公开维护的接口配置与直播列表，你可以随时停用或删除任意一项。</div></div>
        </div>
        <div id="preset-card"></div>
        <div class="source-bulk">
          <button class="btn btn-ghost btn-sm" data-action="probe-all">${icon('wifi', 15)} 测试全部点播源</button>
          <span class="hint" style="align-self:center">支持 TVBox 的 type 0/1 原生站点；type 3/4（JS/DEX 爬虫）需要运行时，会被跳过并说明。</span>
        </div>
        <div class="source-list" id="source-list"></div>
      </section>
    </div>
  </div>`;
  paintPresetCard();
  paintSourceList();
  // Refresh in background so the page paints instantly.
  refreshSourceConfigs().then(ok => { if (ok && S.route.name === 'sources') paintSourceList(); });
}

function sourceFormMarkup() {
  if (S.sourcesTab === 'm3u') {
    return `<div class="form">
      <div class="field"><label for="sf-live-name">名称（可选）</label><input id="sf-live-name" type="text" placeholder="例如：客厅直播" autocomplete="off"></div>
      <div class="field"><label for="sf-live-url">播放列表地址</label><input id="sf-live-url" type="url" placeholder="https://example.com/live.m3u" autocomplete="off" spellcheck="false"></div>
      <div class="form-actions"><button class="btn btn-primary" data-action="live-add">${icon('plus', 16)} 添加直播源</button></div>
      <div class="hint">支持 <code>#EXTM3U</code> 扩展 M3U / M3U8 与 TVBox TXT（<code>分组,#genre#</code> + <code>频道名,地址</code>）。添加后到「直播」页按分组选台。</div>
    </div>`;
  }
  if (S.sourcesTab === 'import') {
    return `<div class="form">
      <div class="field"><label for="sf-import-url">订阅地址</label><input id="sf-import-url" type="text" placeholder="TVBox 配置 / catTV源包 / M3U 的 URL" autocomplete="off" spellcheck="false"></div>
      <div class="form-actions"><button class="btn btn-primary" data-action="import-url">${icon('download', 16)} 从地址导入</button></div>
      <div class="field"><label for="sf-import-text">或直接粘贴配置内容</label><textarea id="sf-import-text" placeholder='{
  "sites": [
    { "name": "我的 CMS 源", "type": 1, "api": "https://example.com/api.php/provide/vod/" }
  ]
}' spellcheck="false"></textarea></div>
      <div class="form-actions"><button class="btn btn-primary" data-action="import-text">${icon('upload', 16)} 导入文本</button></div>
      <div class="hint">支持 <b>TVBox 配置</b>（<code>sites[]</code>，仅原生 type 0 XML / type 1 JSON CMS）、<b>catTV源包</b>（<code>{"sources":[...]}</code>）、单个片源 JSON，以及 M3U 订阅地址。批量导入不会逐个探测，返回首页后会并行连接。</div>
    </div>`;
  }
  return `<div class="form">
    <div class="field"><label for="sf-name">名称（可选）</label><input id="sf-name" type="text" placeholder="例如：我的 CMS 片库" autocomplete="off"></div>
    <div class="field"><label for="sf-api">Apple CMS 接口地址</label><input id="sf-api" type="url" placeholder="https://example.com/api.php/provide/vod/" autocomplete="off" spellcheck="false"></div>
    <div class="form-row">
      <div class="field"><label for="sf-format">响应格式</label><select id="sf-format"><option value="auto">自动识别</option><option value="json">JSON（type 1）</option><option value="xml">XML（type 0）</option></select></div>
      <div class="field"><label for="sf-referer">Referer（可选）</label><input id="sf-referer" type="text" placeholder="默认使用接口域名" autocomplete="off" spellcheck="false"></div>
    </div>
    <div class="form-actions">
      <button class="btn btn-ghost" data-action="source-test">${icon('wifi', 15)} 测试连接</button>
      <button class="btn btn-primary" data-action="source-add">${icon('plus', 16)} 添加片源</button>
    </div>
    <div class="hint">接口通常以 <code>api.php/provide/vod/</code> 结尾。catTV通过 <code>ac=videolist</code> 读取列表与搜索；如果站点启用了防盗链，可在 Referer 里填写来源页地址。请只添加你有权访问的公开合法接口。</div>
  </div>`;
}

function sourceItemMarkup(s) {
  const cfg = S.configs.find(c => c.key === s.key);
  const st = S.sourceStatus[s.key] || s;
  const enabled = s.enabled !== false;
  const dot = !enabled ? 'idle' : st.state === 'ready' ? 'ok' : st.state === 'slow' ? 'slow' : st.state === 'error' ? 'err' : 'idle';
  const tags = [];
  if (cfg?.preset && !enabled && s.kind !== 'm3u') tags.push('备用');
  else if (cfg?.preset) tags.push('内置源');
  if (s.builtin) tags.push('内置片库');
  else {
    tags.push(s.kind === 'm3u' ? '直播' : 'CMS');
    if (cfg && cfg.format && cfg.format !== 'auto' && s.kind !== 'm3u') tags.push(String(cfg.format).toUpperCase());
  }
  const host = s.builtin ? '开放版权与公共演示片库，离线可用' : (cfg?.api || '');
  const health = !enabled ? '已停用' : st.state === 'error' ? `连接失败${st.error ? ' · ' + st.error : ''}` : st.state === 'slow' ? `较慢 ${st.latencyMs || 0}ms` : st.state === 'ready' ? `${st.latencyMs || 0}ms` : '待检测';
  return `<div class="source-item ${!enabled ? 'is-disabled' : ''}" data-source-row="${esc(s.key)}">
    <div class="source-icon ${s.builtin ? 'is-builtin' : ''}">${s.builtin ? '幕' : s.kind === 'm3u' ? '播' : '源'}</div>
    <div class="source-info">
      <div class="source-name" title="${esc(s.name)}">${esc(s.name)} ${tags.map(t => `<span class="tag">${esc(t)}</span>`).join('')}</div>
      <div class="source-host" title="${esc(host)}">${esc(host || '—')}</div>
    </div>
    <div class="source-health" title="${esc(st.error || health)}"><span class="dot ${dot}"></span><span>${esc(health)}</span></div>
    <div class="source-actions">
      ${cfg && s.kind !== 'm3u' ? `<button class="icon-btn" data-action="source-probe" data-key="${esc(s.key)}" title="测试连接">${icon('refresh', 16)}</button>` : ''}
      ${cfg ? `<label class="switch" title="${enabled ? '点击停用' : '点击启用'}"><input type="checkbox" data-source-toggle="${esc(s.key)}" ${enabled ? 'checked' : ''} aria-label="启用片源"><span></span></label>
      <button class="icon-btn" data-action="source-delete" data-key="${esc(s.key)}" data-name="${esc(s.name)}" title="删除片源">${icon('trash', 16)}</button>` : ''}
    </div>
  </div>`;
}

function paintSourceList() {
  const list = $('#source-list'); if (!list) return;
  const statuses = S.sources || [];
  const enabled = statuses.filter(s => s.enabled !== false).length;
  const pill = $('#source-count-pill'); if (pill) pill.textContent = `${enabled} / ${statuses.length} 启用`;
  list.innerHTML = statuses.map(sourceItemMarkup).join('') || `<div class="empty-state"><div class="empty-icon">${icon('layers', 22)}</div><h3>还没有片源</h3><p>在上方添加一个 CMS 接口，或导入 TVBox 配置。</p></div>`;
}

function showSourceReport(kind, title, details = []) {
  const el = $('#source-report'); if (!el) return;
  const list = details.length ? `<ul>${details.slice(0, 40).map(d => `<li>${esc(d)}</li>`).join('')}</ul>` : '';
  el.innerHTML = `<div class="report ${kind === 'ok' ? 'is-ok' : kind === 'err' ? 'is-err' : ''}"><b>${esc(title)}</b>${list}</div>`;
}

function sourceFormValues() {
  const v = id => ($(id)?.value || '').trim();
  return {
    name: v('#sf-name'), api: v('#sf-api'), format: $('#sf-format')?.value || 'auto', referer: v('#sf-referer'),
  };
}

async function doSourceTest() {
  const f = sourceFormValues();
  if (!f.api) { showSourceReport('err', '请先填写 Apple CMS 接口地址'); return; }
  const btn = $('[data-action="source-test"]'); if (btn) { btn.disabled = true; btn.textContent = '正在测试…'; }
  try {
    const res = await api.testSource({ name: f.name || 'test', api: f.api, kind: 'cms', format: f.format, headers: f.referer ? { Referer: f.referer } : undefined });
    if (res.ok) showSourceReport('ok', `连接成功 · ${res.message} · ${res.latencyMs}ms`, ['接口可以正常返回 CMS 数据，可以添加到片源列表。']);
    else showSourceReport('err', `连接失败 · ${res.message || res.error}`, [res.error || '']);
  } catch (e) { showSourceReport('err', '测试失败', [e.message || '']); }
  finally { if (btn) { btn.disabled = false; btn.innerHTML = `${icon('wifi', 15)} 测试连接`; } }
}

async function doSourceAdd() {
  const f = sourceFormValues();
  if (!f.api) { showSourceReport('err', '请先填写 Apple CMS 接口地址'); return; }
  const btn = $('[data-action="source-add"]'); if (btn) { btn.disabled = true; btn.textContent = '正在添加…'; }
  try {
    const res = await api.addSource({ name: f.name, api: f.api, kind: 'cms', format: f.format, headers: f.referer ? { Referer: f.referer } : undefined });
    applySources(res.sources || S.sources);
    await refreshSourceConfigs();
    paintSourceList();
    showSourceReport('ok', `${res.added ? '已添加' : '已更新'}：${res.source.name}`, ['返回首页后会自动拉取最新内容，搜索也会立即包含它。']);
    toast(`已接入 ${res.source.name}`, 'ok');
    const apiEl = $('#sf-api'); if (apiEl) apiEl.value = '';
    const nameEl = $('#sf-name'); if (nameEl) nameEl.value = '';
  } catch (e) { showSourceReport('err', '添加失败', [e.message || '']); }
  finally { if (btn) { btn.disabled = false; btn.innerHTML = `${icon('plus', 16)} 添加片源`; } }
}

async function doLiveAdd() {
  const name = ($('#sf-live-name')?.value || '').trim();
  const url = ($('#sf-live-url')?.value || '').trim();
  if (!url) { showSourceReport('err', '请填写 M3U / TXT 播放列表地址'); return; }
  const btn = $('[data-action="live-add"]'); if (btn) { btn.disabled = true; btn.textContent = '正在添加…'; }
  try {
    const res = await api.addSource({ name, api: url, kind: 'm3u' });
    applySources(res.sources || S.sources);
    await refreshSourceConfigs();
    paintSourceList();
    showSourceReport('ok', `${res.added ? '已添加直播源' : '已更新直播源'}：${res.source.name}`, ['到「直播」页即可按分组选台。']);
    toast('直播源已添加', 'ok');
    const u = $('#sf-live-url'); if (u) u.value = '';
  } catch (e) { showSourceReport('err', '添加失败', [e.message || '']); }
  finally { if (btn) { btn.disabled = false; btn.innerHTML = `${icon('plus', 16)} 添加直播源`; } }
}

async function doImport(payload, btnAction) {
  const btn = $(`[data-action="${btnAction}"]`); if (btn) btn.disabled = true;
  try {
    const res = await api.importSources(payload);
    if (!res.ok) { showSourceReport('err', res.error || '导入失败', res.report?.details || []); return; }
    const r = res.report || {};
    applySources(res.sources || S.sources);
    await refreshSourceConfigs();
    paintSourceList();
    const title = `导入完成：新增 ${r.imported || 0} 个，更新 ${r.updated || 0} 个${r.skipped ? `，跳过 ${r.skipped} 个` : ''}`;
    showSourceReport('ok', title, r.details || []);
    toast(`已导入 ${r.imported || 0} 个片源`, 'ok');
  } catch (e) { showSourceReport('err', '导入失败', [e.message || '']); }
  finally { if (btn) btn.disabled = false; }
}

async function probeSource(key) {
  const cfg = S.configs.find(c => c.key === key); if (!cfg) return;
  toast(`正在测试 ${cfg.name}…`, 'info', 1200);
  try {
    const res = await api.testSource({ name: cfg.name, api: cfg.api, kind: cfg.kind, format: cfg.format, headers: cfg.headers });
    const st = S.sourceStatus[key] || { key, name: cfg.name, kind: cfg.kind, enabled: cfg.enabled, searchable: cfg.searchable };
    st.latencyMs = res.latencyMs || 0;
    st.state = res.ok ? (st.latencyMs > 2800 ? 'slow' : 'ready') : 'error';
    st.error = res.ok ? '' : (res.error || res.message || '连接失败');
    S.sourceStatus[key] = st;
    const idx = S.sources.findIndex(s => s.key === key);
    if (idx >= 0) S.sources[idx] = { ...S.sources[idx], ...st };
    paintSourceList(); updateSourcePill();
    toast(res.ok ? `${cfg.name} 可用 · ${res.message} · ${res.latencyMs}ms` : `${cfg.name} 连接失败：${res.error || res.message}`, res.ok ? 'ok' : 'err', 3000);
  } catch (e) { toast(e.message || '测试失败', 'err'); }
  void key;
}

async function probeAllSources() {
  const targets = S.configs.filter(c => c.kind !== 'm3u' && c.enabled);
  if (!targets.length) { toast('没有启用的点播源', 'info'); return; }
  toast(`正在测试 ${targets.length} 个点播源…`, 'info', 1600);
  const queue = [...targets];
  const worker = async () => {
    while (queue.length) {
      const cfg = queue.shift();
      try {
        const res = await api.testSource({ name: cfg.name, api: cfg.api, kind: cfg.kind, format: cfg.format, headers: cfg.headers });
        const idx = S.sources.findIndex(s => s.key === cfg.key);
        if (idx >= 0) {
          S.sources[idx] = { ...S.sources[idx], latencyMs: res.latencyMs || 0, state: res.ok ? ((res.latencyMs || 0) > 2800 ? 'slow' : 'ready') : 'error', error: res.ok ? '' : (res.error || res.message || '连接失败') };
          S.sourceStatus[cfg.key] = S.sources[idx];
        }
      } catch (e) {
        const idx = S.sources.findIndex(s => s.key === cfg.key);
        if (idx >= 0) { S.sources[idx] = { ...S.sources[idx], state: 'error', error: e.message || '测试失败' }; S.sourceStatus[cfg.key] = S.sources[idx]; }
      }
    }
  };
  await Promise.all(Array.from({ length: Math.min(4, targets.length) }, worker));
  if (S.route.name === 'sources') paintSourceList();
  updateSourcePill();
  toast('片源测试完成', 'ok');
}

// ---------- Settings ----------
function segBtn(action, value, current, ic, label) {
  return `<button class="seg-btn ${value === current ? 'is-active' : ''}" data-action="${action}" data-value="${value}">${ic ? icon(ic, 14) : ''}${esc(label)}</button>`;
}

function switchRow(path, checked, label) {
  return `<label class="switch" title="${esc(label)}"><input type="checkbox" data-setting="${path}" ${checked ? 'checked' : ''} aria-label="${esc(label)}"><span></span></label>`;
}

function renderSettings() {
  const content = $('#content'); if (!content || S.route.name !== 'settings') return;
  const st = S.settings;
  const langs = st.subtitle.languages || [];
  const dm = st.danmaku || {};
  const dmOpacity = clamp(Number(dm.opacity) || 0.86, 0.2, 1);
  const dmFont = clamp(Math.round(Number(dm.fontSize) || 24), 16, 40);
  const dmSpeed = clamp(Number(dm.speed) || 1, 0.6, 2.4);
  const langPills = LANGS.map(l => `<label class="check-pill ${langs.includes(l.id) ? 'is-on' : ''}"><input type="checkbox" data-lang="${l.id}" ${langs.includes(l.id) ? 'checked' : ''}>${esc(l.label)}</label>`).join('');
  const speedOpts = [0.75, 1, 1.25, 1.5, 2, 3].map(v => `<option value="${v}" ${Number(st.player.speed) === v ? 'selected' : ''}>${v}×</option>`).join('');
  content.innerHTML = `<div class="view settings">
    <div class="page-head">
      <div><div class="eyebrow">SETTINGS</div><div class="page-title">设置</div><div class="page-sub">所有偏好都保存在本机；改动会立即生效。</div></div>
      <div class="page-actions"><span class="saved-tip" id="saved-tip">${icon('check', 14)} 已保存</span></div>
    </div>

    <section class="settings-section">
      <div class="settings-title">${icon('palette', 18)} 外观</div>
      <div class="setting-row"><div><div class="setting-label">主题</div><div class="setting-desc">「跟随系统」会读取 Windows 的明暗模式。</div></div>
        <div class="setting-control"><div class="segmented">${segBtn('set-theme', 'system', st.theme, 'monitor', '跟随系统')}${segBtn('set-theme', 'light', st.theme, 'sun', '浅色')}${segBtn('set-theme', 'dark', st.theme, 'moon', '深色')}</div></div></div>
      <div class="setting-row"><div><div class="setting-label">强调色</div><div class="setting-desc">取自印刷与胶片的四种低饱和色，不随片源内容变化。</div></div>
        <div class="setting-control"><div class="swatches">${ACCENTS.map(a => `<button class="swatch swatch-${a} ${st.accent === a ? 'is-active' : ''}" data-action="set-accent" data-value="${a}" title="${a}" aria-label="强调色 ${a}"></button>`).join('')}</div></div></div>
      <div class="setting-row"><div><div class="setting-label">毛玻璃强度</div><div class="setting-desc">只作用于顶栏、侧栏、弹层与播放器控件；海报墙不参与模糊，滚动更稳。</div></div>
        <div class="setting-control"><input class="range" type="range" min="0" max="1.6" step="0.05" value="${clamp(Number(st.glass) || 1, 0, 1.6)}" data-range="glass" data-setting="glass" data-num="1" aria-label="毛玻璃强度"><span class="range-val" data-val-for="glass">${Math.round((Number(st.glass) || 1) * 100)}%</span></div></div>
      <div class="setting-row"><div><div class="setting-label">减少动态效果</div><div class="setting-desc">关闭页面转场、精选轮播与大部分过渡动画。</div></div>
        <div class="setting-control">${switchRow('reduceMotion', !!st.reduceMotion, '减少动态效果')}</div></div>
    </section>

    <section class="settings-section">
      <div class="settings-title">${icon('shield-alert', 18)} 播放与安全提示</div>
      <div class="setting-row"><div><div class="setting-label">播放时显示「请勿相信视频中的广告」</div><div class="setting-desc">每次起播、切换线路后以及播放过程中定时，在画面顶部弹出毛玻璃提示，提醒不要扫描片源自带的二维码或联系视频里的联系方式。</div></div>
        <div class="setting-control">${switchRow('adWarning.enabled', st.adWarning.enabled !== false, '广告警示')}</div></div>
      <div class="setting-row"><div><div class="setting-label">每次显示时长</div><div class="setting-desc">提示会自动消失，也可以点「知道了」立即关闭。</div></div>
        <div class="setting-control"><input class="range" type="range" min="3" max="20" step="1" value="${st.adWarning.seconds || 8}" data-range="adWarning.seconds" data-setting="adWarning.seconds" data-num="1" aria-label="警示显示时长"><span class="range-val" data-val-for="adWarning.seconds">${st.adWarning.seconds || 8} 秒</span></div></div>
      <div class="setting-row"><div><div class="setting-label">重复提醒间隔</div><div class="setting-desc">播放中每隔多久再次提示一次。</div></div>
        <div class="setting-control"><input class="range" type="range" min="2" max="30" step="1" value="${st.adWarning.intervalMin || 10}" data-range="adWarning.intervalMin" data-setting="adWarning.intervalMin" data-num="1" aria-label="提醒间隔"><span class="range-val" data-val-for="adWarning.intervalMin">${st.adWarning.intervalMin || 10} 分钟</span></div></div>
      <div class="setting-row"><div><div class="setting-label">默认播放倍速</div><div class="setting-desc">播放器里也可以随时点击倍速按钮循环切换。</div></div>
        <div class="setting-control"><select class="p-input" style="width:100px;height:34px;background:var(--input-bg);border:1px solid var(--line);color:var(--ink)" data-setting="player.speed" data-num="1" aria-label="默认倍速">${speedOpts}</select></div></div>
      <div class="setting-row"><div><div class="setting-label">自动播放下一集</div><div class="setting-desc">当前剧集播完后自动切到同一线路的下一集。</div></div>
        <div class="setting-control">${switchRow('player.autoNext', st.player.autoNext !== false, '自动连播')}</div></div>
      <div class="setting-row"><div><div class="setting-label">跳过片头片尾</div><div class="setting-desc">剧集、动漫、综艺播放时，在进度条上方显示「跳过片头 / 跳过片尾 · 下一集」按钮；电影与剧场版不启用。播放器控制栏的「滑块」按钮可按剧单独自定义并记住。</div></div>
        <div class="setting-control">${switchRow('skip.enabled', st.skip?.enabled !== false, '跳过片头片尾')}</div></div>
      <div class="setting-row"><div><div class="setting-label">智能识别片头片尾</div><div class="setting-desc">首次播放一部剧时，后台用低码率抽取两集的开头与结尾画面对比，自动识别本剧固定的片头 / 片尾时长并记住；不固定时可随时在播放器里手动设定。仅 Wi-Fi 下进行，短片与单集不扫描。</div></div>
        <div class="setting-control">${switchRow('skip.smart', st.skip?.smart !== false, '智能识别')}</div></div>
      <div class="setting-row"><div><div class="setting-label">默认片头时长</div><div class="setting-desc">尚未识别、也未自定义时使用的片头时长；设为 0 关闭默认片头跳过。</div></div>
        <div class="setting-control"><input class="range" type="range" min="0" max="300" step="5" value="${clamp(Number(st.skip?.introSec ?? 90) || 0, 0, 300)}" data-range="skip.introSec" data-setting="skip.introSec" data-num="1" aria-label="片头时长"><span class="range-val" data-val-for="skip.introSec">${fmtSkipSec(st.skip?.introSec ?? 90)}</span></div></div>
      <div class="setting-row"><div><div class="setting-label">默认片尾时长</div><div class="setting-desc">尚未识别、也未自定义时，距离结束还剩多少秒显示「跳过片尾 · 下一集」；设为 0 关闭默认片尾跳过。</div></div>
        <div class="setting-control"><input class="range" type="range" min="0" max="300" step="5" value="${clamp(Number(st.skip?.outroSec ?? 60) || 0, 0, 300)}" data-range="skip.outroSec" data-setting="skip.outroSec" data-num="1" aria-label="片尾时长"><span class="range-val" data-val-for="skip.outroSec">${fmtSkipSec(st.skip?.outroSec ?? 60)}</span></div></div>
      <div class="setting-row"><div><div class="setting-label">自动跳过（不询问）</div><div class="setting-desc">开启后进入片头区间会自动跳到片头结束，片尾剩余不足设定秒数时自动进入下一集；关闭时只显示按钮，由你点击跳过。</div></div>
        <div class="setting-control">${switchRow('skip.auto', !!st.skip?.auto, '自动跳过')}</div></div>
    </section>

    <section class="settings-section" id="sec-subtitle">
      <div class="settings-title">${icon('captions', 18)} 智能字幕</div>
      <div class="setting-row"><div><div class="setting-label">自动匹配字幕</div><div class="setting-desc">起播后按片名、年份、季/集、发行版本与语言偏好给候选字幕打分；达到阈值（默认 55）且领先明显时自动选用。</div></div>
        <div class="setting-control">${switchRow('subtitle.auto', st.subtitle.auto !== false, '自动匹配字幕')}</div></div>
      <div class="setting-row"><div><div class="setting-label">匹配到后自动下载并使用</div><div class="setting-desc">关闭后只在字幕面板里推荐，由你决定是否加载。</div></div>
        <div class="setting-control">${switchRow('subtitle.autoDownload', st.subtitle.autoDownload !== false, '自动下载最佳字幕')}</div></div>
      <div class="setting-row"><div><div class="setting-label">首选语言</div><div class="setting-desc">同时参与匹配与排序；中英双语字幕会额外加分。</div></div>
        <div class="setting-control"><div class="check-row">${langPills}</div></div></div>
      <div class="setting-row"><div><div class="setting-label">自动选用阈值</div><div class="setting-desc">分数越高越严格。55 适合大多数情况；85 以上只接受几乎完全吻合的字幕。</div></div>
        <div class="setting-control"><input class="range" type="range" min="35" max="90" step="1" value="${st.subtitle.threshold || 55}" data-range="subtitle.threshold" data-setting="subtitle.threshold" data-num="1" aria-label="自动选用阈值"><span class="range-val" data-val-for="subtitle.threshold">${st.subtitle.threshold || 55} 分</span></div></div>
      <div class="setting-row"><div><div class="setting-label">OpenSubtitles API Key（可选）</div><div class="setting-desc">不填也能搜字幕：默认走免密钥的公开字幕检索。填入官方 REST API Key 后改用更稳定的官方接口。Key 只保存在本机 <code>state.json</code>，不会上传到任何服务器。</div></div>
        <div class="setting-control"></div></div>
      <div style="padding:0 0 16px">
        <div class="key-row">
          <input id="sub-key-input" type="password" placeholder="${S.subtitleKeyConfigured ? '已配置，输入新 Key 可替换' : '粘贴 OpenSubtitles API Key'}" autocomplete="off" spellcheck="false">
          <button class="btn btn-primary btn-sm" data-action="save-sub-key">保存 Key</button>
          ${S.subtitleKeyConfigured ? `<button class="btn btn-ghost btn-sm" data-action="clear-sub-key">清除</button>` : ''}
        </div>
        <div class="hint" id="sub-key-state" style="margin-top:8px">${S.subtitleKeyConfigured ? '<span class="dot ok" style="display:inline-block"></span> 已配置 API Key' : '尚未配置。可在 OpenSubtitles 官网注册免费账号并申请 API Key。'}</div>
      </div>
    </section>

    <section class="settings-section" id="sec-danmaku">
      <div class="settings-title">${icon('message', 18)} 弹幕</div>
      <div class="setting-row"><div><div class="setting-label">播放时显示弹幕</div><div class="setting-desc">起播后自动按片名、季数、集数和时长匹配在线弹幕；没有在线结果时，仍可发送并显示本机弹幕。</div></div>
        <div class="setting-control">${switchRow('danmaku.enabled', dm.enabled !== false, '弹幕总开关')}</div></div>
      <div class="setting-row"><div><div class="setting-label">Bilibili 公开弹幕（免配置）</div><div class="setting-desc">内置的免 Key 在线源：先查番剧/影视库，再查用户上传视频，按片名、集数、时长打分；标题含副标题时会自动拆词多路搜索。多数番剧、B 站引进影视会直接命中官方分集。</div></div>
        <div class="setting-control">${switchRow('danmaku.bilibili', dm.bilibili !== false, 'Bilibili 弹幕')}</div></div>
      <div class="setting-row"><div><div class="setting-label">不透明度</div><div class="setting-desc">与播放器弹幕面板里的滑块实时同步。</div></div>
        <div class="setting-control"><input class="range" type="range" min="0.2" max="1" step="0.05" value="${dmOpacity}" data-range="danmaku.opacity" data-setting="danmaku.opacity" data-num="1" aria-label="弹幕不透明度"><span class="range-val" data-val-for="danmaku.opacity">${Math.round(dmOpacity * 100)}%</span></div></div>
      <div class="setting-row"><div><div class="setting-label">字号</div><div class="setting-desc">弹幕文字大小，默认 24 px。</div></div>
        <div class="setting-control"><input class="range" type="range" min="16" max="40" step="1" value="${dmFont}" data-range="danmaku.fontSize" data-setting="danmaku.fontSize" data-num="1" aria-label="弹幕字号"><span class="range-val" data-val-for="danmaku.fontSize">${dmFont} px</span></div></div>
      <div class="setting-row"><div><div class="setting-label">滚动速度</div><div class="setting-desc">1.0× 为默认，数值越大划过越快。</div></div>
        <div class="setting-control"><input class="range" type="range" min="0.6" max="2.4" step="0.1" value="${dmSpeed}" data-range="danmaku.speed" data-setting="danmaku.speed" data-num="1" aria-label="弹幕速度"><span class="range-val" data-val-for="danmaku.speed">${dmSpeed.toFixed(1)}×</span></div></div>
      <div class="setting-row"><div><div class="setting-label">弹幕类型</div><div class="setting-desc">可以分别关闭滚动、顶部或底部弹幕。</div></div>
        <div class="setting-control"><div class="check-row">
          <label class="check-pill ${dm.scroll !== false ? 'is-on' : ''}"><input type="checkbox" data-setting="danmaku.scroll" ${dm.scroll !== false ? 'checked' : ''}>滚动</label>
          <label class="check-pill ${dm.top !== false ? 'is-on' : ''}"><input type="checkbox" data-setting="danmaku.top" ${dm.top !== false ? 'checked' : ''}>顶部</label>
          <label class="check-pill ${dm.bottom !== false ? 'is-on' : ''}"><input type="checkbox" data-setting="danmaku.bottom" ${dm.bottom !== false ? 'checked' : ''}>底部</label>
        </div></div></div>
      <div class="setting-row"><div><div class="setting-label">屏蔽词</div><div class="setting-desc">包含任意屏蔽词的弹幕不会显示；用逗号分隔，最多 80 个。</div></div>
        <div class="setting-control"></div></div>
      <div style="padding:0 0 16px"><div class="key-row"><input id="dm-block-setting" type="text" style="flex:1;min-width:220px;max-width:520px" value="${esc((dm.blockWords || []).join('，'))}" placeholder="例如：剧透，加群，广告" autocomplete="off"><button class="btn btn-ghost btn-sm" data-action="save-dm-block">保存屏蔽词</button></div></div>
      <div class="setting-row"><div><div class="setting-label">弹弹play 开放弹幕（可选）</div><div class="setting-desc">在弹弹play 开发者中心申请 AppId / AppSecret 后填写，可获得更全的番剧与影视弹幕。凭证只保存在本机数据目录，不会上传到任何catTV服务器。</div></div>
        <div class="setting-control"><span class="pill ${S.danmakuKeyConfigured ? 'pill-accent' : ''}">${S.danmakuKeyConfigured ? '已配置' : '未配置'}</span></div></div>
      <div style="padding:0 0 16px">
        <div class="key-row">
          <input id="dm-dandan-id" type="text" placeholder="AppId" autocomplete="off" spellcheck="false">
          <input id="dm-dandan-secret" type="password" placeholder="AppSecret" autocomplete="off" spellcheck="false">
          <button class="btn btn-primary btn-sm" data-action="save-dm-dandan">保存凭证</button>
          ${S.danmakuKeyConfigured ? `<button class="btn btn-ghost btn-sm" data-action="clear-dm-dandan">清除</button>` : ''}
        </div>
        <div class="hint" style="margin-top:8px">不使用弹弹play 也可以留空：B 站公开弹幕与自建 danmu_api 仍会工作。</div>
      </div>
      <div class="setting-row"><div><div class="setting-label">自建 danmu_api 服务（可选，可填多个）</div><div class="setting-desc">填写兼容弹弹play v2 的 danmu_api 地址，例如 <code>http://192.168.1.10:9321/87654321</code>。多个地址用逗号或换行分隔，会按顺序自动回退；配置后优先级最高。</div></div>
        <div class="setting-control"><span class="pill ${dm.customUrl ? 'pill-accent' : ''}">${dm.customUrl ? '已启用' : '未启用'}</span></div></div>
      <div style="padding:0 0 18px"><div class="key-row"><input id="dm-custom-url" type="text" style="flex:1;min-width:240px;max-width:540px" value="${esc(dm.customUrl || '')}" placeholder="https://danmu.example.com/87654321" autocomplete="off" spellcheck="false"><button class="btn btn-ghost btn-sm" data-action="save-dm-custom">保存地址</button></div>
        <div class="hint" style="margin-top:8px">没有匹配到在线弹幕时，还可以在播放器的弹幕面板里导入 B 站 XML 或 JSON 弹幕文件作为兜底。</div></div>
    </section>

    <section class="settings-section">
      <div class="settings-title">${icon('search', 18)} 搜索与性能</div>
      <div class="setting-row"><div><div class="setting-label">搜索等待上限</div><div class="setting-desc">所有片源同时搜索、最多等这么久：先返回的结果先显示，到点还没回的片源自动跳过并标记「超时」，不会再拖住搜索框；相同关键词 150 秒内再次搜索直接命中缓存。</div></div>
        <div class="setting-control"><select class="p-input" style="width:140px;height:34px;background:var(--input-bg);border:1px solid var(--line);color:var(--ink)" data-setting="searchTimeoutMs" data-num="1" aria-label="搜索等待上限">${[[1500, '1.5 秒 · 最快'], [2200, '2.2 秒 · 推荐'], [3000, '3 秒 · 更全']].map(([v, lab]) => `<option value="${v}" ${Number(st.searchTimeoutMs) === v ? 'selected' : ''}>${lab}</option>`).join('')}</select></div></div>
      <div class="setting-row"><div><div class="setting-label">并发片源数上限</div><div class="setting-desc">同时向多少个片源发起请求。默认 40，配合自动健康检查可在几秒内扫完全部可用源。</div></div>
        <div class="setting-control"><input class="range" type="range" min="4" max="96" step="1" value="${st.concurrency || 40}" data-range="concurrency" data-setting="concurrency" data-num="1" aria-label="并发片源数"><span class="range-val" data-val-for="concurrency">${st.concurrency || 40}</span></div></div>
    </section>

    <section class="settings-section">
      <div class="settings-title">${icon('database', 18)} 数据与关于</div>
      <div class="setting-row"><div><div class="setting-label">观看记录</div><div class="setting-desc">清空所有「继续观看」进度，收藏不受影响。</div></div>
        <div class="setting-control"><button class="btn btn-ghost btn-sm" data-action="clear-history">清空观看记录</button></div></div>
      <div class="setting-row"><div><div class="setting-label">搜索历史</div><div class="setting-desc">清空搜索页的最近搜索词。</div></div>
        <div class="setting-control"><button class="btn btn-ghost btn-sm" data-action="clear-searches">清空搜索历史</button></div></div>
      <div class="setting-row"><div><div class="setting-label">数据目录</div><div class="setting-desc" style="word-break:break-all">${esc(S.dataDir || '—')}</div></div>
        <div class="setting-control"><span class="pill">仅本机</span></div></div>
      <div class="setting-row" id="sec-update"><div><div class="setting-label">检查更新</div><div class="setting-desc">启动时自动检查新版本；发现更新后会弹出版本号、更新说明与各平台下载入口。当前版本 <b>v${esc(S.version || APP_VERSION)}</b>。</div><div class="hint update-inline-status" id="update-status"></div></div>
        <div class="setting-control"><button class="btn btn-primary btn-sm" data-action="check-update">${icon('refresh', 15)} 检查更新</button></div></div>
      <div style="padding:2px 0 16px">
        <div class="about-grid" id="about-grid">${aboutCells()}</div>
        <div class="legal-note">
          <b>关于catTV：</b>一个本地优先的影视聚合播放器。它不提供、不托管、不存储、不分发任何影视资源或直播源；内置片源只是公开维护的接口清单，会定期实测并只保留响应最快的若干个。你添加的 CMS / TVBox / M3U 片源由你自行选择并负责，请遵守当地法律法规，支持正版。
        </div>
        <div class="legal-note" style="padding-bottom:16px">
          <b>开源与致谢：</b>界面与源引擎为原创实现；播放与转发基于 mpv 生态之外的开源组件，HLS 解析使用 hls.js（Apache-2.0），桌面壳使用 go-webview2（MIT），字体使用系统字体。界面没有使用任何霓虹渐变或 AI 生成素材。
        </div>
      </div>
    </section>
  </div>`;
  const sEl = $('#settings-content');
  void sEl;
  loadHealthForAbout();
}

function aboutCells() {
  const h = S.health;
  return `
    <div class="about-cell"><b>${esc(S.version || APP_VERSION)}</b><span>catTV版本</span></div>
    <div class="about-cell"><b>${h ? `${h.goHeapMB.toFixed(1)} MB` : '—'}</b><span>Go 核心内存</span></div>
    <div class="about-cell"><b>${S.sources.filter(s => s.enabled !== false).length} 个</b><span>启用片源</span></div>
    <div class="about-cell"><b>${esc(S.webview2 || '—')}</b><span>WebView2 运行时</span></div>
    <div class="about-cell"><b>${h ? `${h.uptimeSec}s` : '—'}</b><span>本次运行</span></div>
    <div class="about-cell"><b>${esc(h?.os || 'windows/amd64')}</b><span>运行平台</span></div>`;
}

async function loadHealthForAbout() {
  try {
    S.health = await api.health();
    const g = $('#about-grid'); if (g) g.innerHTML = aboutCells();
  } catch {}
}

function showSavedTip() {
  const el = $('#saved-tip'); if (!el) return;
  el.classList.add('is-show');
  clearTimeout(S.savedTimer);
  S.savedTimer = setTimeout(() => el.classList.remove('is-show'), 1600);
}

async function saveSettingsPatch(patch) {
  S.settings = deepMerge(S.settings, patch);
  applyAppearance();
  try {
    const res = await api.saveSettings(patch);
    if (res?.settings) {
      S.settings = deepMerge(S.settings, res.settings);
      applyAppearance();
    }
    if (res && typeof res.subtitleKeyConfigured === 'boolean') S.subtitleKeyConfigured = res.subtitleKeyConfigured;
    if (res && typeof res.danmakuKeyConfigured === 'boolean') S.danmakuKeyConfigured = res.danmakuKeyConfigured;
    showSavedTip();
  } catch (e) { toast(e.message || '保存设置失败', 'err'); }
}

function setSettingPath(path, value) {
  const parts = path.split('.');
  const patch = {}; let cur = patch;
  parts.forEach((p, i) => { if (i === parts.length - 1) cur[p] = value; else cur = cur[p] = {}; });
  return saveSettingsPatch(patch);
}

function updateSegUI(action, value) {
  $$(`[data-action="${action}"]`).forEach(b => b.classList.toggle('is-active', b.dataset.value === value));
}

async function saveSubtitleKey() {
  const inp = $('#sub-key-input'); const key = (inp?.value || '').trim();
  if (!key) { toast('请先粘贴 API Key', 'warn'); return; }
  if (key.length < 12) { toast('这个 Key 看起来太短了，请检查是否复制完整', 'warn'); return; }
  const btn = $('[data-action="save-sub-key"]'); if (btn) { btn.disabled = true; btn.textContent = '保存中…'; }
  try {
    const res = await api.saveSettings({ subtitle: { apiKey: key } });
    S.subtitleKeyConfigured = !!res.subtitleKeyConfigured;
    S.settings = deepMerge(S.settings, res.settings || {});
    if (inp) inp.value = '';
    $('#sub-key-state').innerHTML = '<span class="dot ok" style="display:inline-block"></span> 已配置 API Key';
    inp.placeholder = '已配置，输入新 Key 可替换';
    toast('字幕 API Key 已保存', 'ok');
    if (!$('[data-action="clear-sub-key"]')) {
      const b = document.createElement('button'); b.className = 'btn btn-ghost btn-sm'; b.dataset.action = 'clear-sub-key'; b.textContent = '清除'; $('.key-row')?.appendChild(b);
    }
  } catch (e) { toast(e.message || '保存失败', 'err'); }
  finally { if (btn) { btn.disabled = false; btn.textContent = '保存 Key'; } }
}

function fmtSkipSec(v) {
  const n = Math.round(Number(v) || 0);
  return n <= 0 ? '关闭' : `${n} 秒`;
}

function rangeText(path, v) {
  const n = Number(v);
  if (path === 'glass') return `${Math.round(n * 100)}%`;
  if (path === 'skip.introSec' || path === 'skip.outroSec') return fmtSkipSec(n);
  if (path === 'adWarning.seconds') return `${Math.round(n)} 秒`;
  if (path === 'adWarning.intervalMin') return `${Math.round(n)} 分钟`;
  if (path === 'subtitle.threshold') return `${Math.round(n)} 分`;
  if (path === 'danmaku.opacity') return `${Math.round(n * 100)}%`;
  if (path === 'danmaku.fontSize') return `${Math.round(n)} px`;
  if (path === 'danmaku.speed') return `${n.toFixed(1)}×`;
  return `${Math.round(n)}`;
}

async function saveDanmakuCredentials() {
  const id = ($('#dm-dandan-id')?.value || '').trim();
  const secret = ($('#dm-dandan-secret')?.value || '').trim();
  if (!id || !secret) { toast('请同时填写弹弹play AppId 和 AppSecret', 'warn'); return; }
  const btn = $('[data-action="save-dm-dandan"]'); if (btn) { btn.disabled = true; btn.textContent = '保存中…'; }
  try {
    const res = await api.saveSettings({ danmaku: { dandanAppId: id, dandanAppSecret: secret } });
    if (res?.settings) S.settings = deepMerge(S.settings, res.settings);
    S.danmakuKeyConfigured = !!res?.danmakuKeyConfigured;
    toast('弹弹play 凭证已保存（仅存本机）', 'ok');
    renderSettings();
  } catch (e) { toast(e.message || '保存失败', 'err'); }
  finally { if (btn) { btn.disabled = false; btn.textContent = '保存凭证'; } }
}

async function clearDanmakuCredentials() {
  const ok = await confirmDialog({ title: '清除弹弹play 凭证？', text: '清除后无法使用弹弹play 弹幕源；B 站公开弹幕、自建 danmu_api 和本地弹幕不受影响。', okText: '清除凭证', danger: true });
  if (!ok) return;
  try {
    const res = await api.saveSettings({ clearDanmakuKey: true });
    if (res?.settings) S.settings = deepMerge(S.settings, res.settings);
    S.danmakuKeyConfigured = !!res?.danmakuKeyConfigured;
    toast('已清除弹弹play 凭证', 'ok');
    renderSettings();
  } catch (e) { toast(e.message || '清除失败', 'err'); }
}

async function saveDanmakuCustomUrl() {
  const url = ($('#dm-custom-url')?.value || '').trim();
  if (url && !/^https?:\/\//i.test(url)) { toast('请填写以 http:// 或 https:// 开头的 danmu_api 地址', 'warn'); return; }
  const btn = $('[data-action="save-dm-custom"]'); if (btn) { btn.disabled = true; btn.textContent = '保存中…'; }
  try {
    await saveSettingsPatch({ danmaku: { customUrl: url } });
    toast(url ? '已保存 danmu_api 地址' : '已关闭自建 danmu_api 源', 'ok');
    renderSettings();
  } catch (e) { toast(e.message || '保存失败', 'err'); }
  finally { if (btn) { btn.disabled = false; btn.textContent = '保存地址'; } }
}

async function saveDanmakuBlockWords() {
  const raw = ($('#dm-block-setting')?.value || '').trim();
  const words = raw.split(/[,，\n]+/).map(s => s.trim()).filter(Boolean).slice(0, 80);
  await saveSettingsPatch({ danmaku: { blockWords: words } });
  toast(`已保存 ${words.length} 个弹幕屏蔽词`, 'ok', 1600);
}

async function clearSubtitleKey() {
  const ok = await confirmDialog({ title: '清除字幕 API Key？', text: '清除后将无法自动在线匹配字幕，本地字幕文件不受影响。', okText: '清除 Key', danger: true });
  if (!ok) return;
  try {
    const res = await api.saveSettings({ clearSubtitleKey: true });
    S.subtitleKeyConfigured = !!res.subtitleKeyConfigured;
    S.settings = deepMerge(S.settings, res.settings || {});
    toast('已清除字幕 API Key', 'ok');
    renderSettings();
  } catch (e) { toast(e.message || '清除失败', 'err'); }
}

// ---------- Global actions ----------
async function handleAction(action, el, e) {
  const ds = el.dataset;
  switch (action) {
    case 'nav': navigate(ds.route || '/'); break;
    case 'back': history.back(); break;
    case 'forward': history.forward(); break;
    case 'win-min': await api.window('minimize').catch(() => {}); break;
    case 'win-max': {
      const res = await api.window('maximize').catch(() => null);
      if (res?.headless) { toast('浏览器预览模式下窗口控制不可用', 'info'); break; }
      const btn = $('#win-max-btn'); if (btn) btn.innerHTML = icon(res?.maximized ? 'minimize' : 'maximize', res?.maximized ? 13 : 12);
      break;
    }
    case 'win-close': {
      const res = await api.window('close').catch(() => null);
      if (res?.headless) toast('单 EXE 运行时才会关闭窗口', 'info');
      break;
    }
    case 'theme-quick': {
      const next = resolvedTheme() === 'dark' ? 'light' : 'dark';
      S.settings.theme = next;
      updateSegUI('set-theme', next);
      await saveSettingsPatch({ theme: next });
      break;
    }
    case 'shelf-scroll': {
      const wrap = el.closest('.shelf-wrap'); if (!wrap) break;
      const row = wrap.querySelector('.shelf-row, .continue-row'); if (!row) break;
      const dir = Number(ds.dir) || 1;
      const step = Math.max(260, Math.round(row.clientWidth * 0.8));
      row.scrollBy({ left: dir * step, behavior: 'smooth' });
      // If the row is near an edge, snap cleanly to it.
      const target = clamp(row.scrollLeft + dir * step, 0, row.scrollWidth - row.clientWidth);
      row.scrollTo({ left: target, behavior: 'smooth' });
      break;
    }
    case 'hero-prev': case 'hero-next': {
      switchHero(S.home.heroIndex + (action === 'hero-next' ? 1 : -1), action === 'hero-next' ? 1 : -1);
      break;
    }
    case 'hero-dot': {
      const idx = clamp(Number(ds.idx) || 0, 0, 5);
      if (idx !== S.home.heroIndex) switchHero(idx, idx > S.home.heroIndex ? 1 : -1);
      break;
    }
    case 'play-item': await playItemById(ds.source, ds.id, null); break;
    case 'open-detail': navigate(`/detail/${encodeURIComponent(ds.source || 'mujian')}/${encodeURIComponent(ds.id || '')}`); break;
    case 'resume': {
      const h = S.library.history?.[ds.id];
      if (!h || !h.item) { toast('找不到这条观看记录', 'warn'); break; }
      await playItemById(h.item.source || h.source, h.item.vodId || String(h.item.id).split(':').pop(), h);
      break;
    }
    case 'hist-remove': {
      const id = ds.id;
      if (!id) break;
      delete S.library.history[id];
      api.removeHistory(id).catch(() => {});
      if (S.route.name === 'library') renderLibraryView();
      else if (S.route.name === 'home') {
        const list = historyList();
        const box = $('#home-continue');
        if (box) box.innerHTML = list.length ? renderContinueSection(list) : '';
      }
      toast('已移除这条观看记录', 'info', 1600);
      break;
    }
    case 'home-refresh': await loadHomeFull(true); toast('已刷新片源内容', 'ok', 1600); break;
    case 'search-do': {
      const q = (ds.q || '').trim(); if (!q) break;
      navigate(`/search?q=${encodeURIComponent(q)}`);
      break;
    }
    case 'search-retry': {
      const q = S.route.params.q || '';
      if (q) startSearch(q);
      break;
    }
    case 'cast-search': {
      const name = (ds.name || '').trim(); if (!name) break;
      navigate(`/search?q=${encodeURIComponent(name)}`);
      break;
    }
    case 'search-result': {
      const g = S.search?.groups?.find(x => x.key === ds.key);
      const first = g?.items?.[0];
      if (first) navigate(`/detail/${encodeURIComponent(first.source)}/${encodeURIComponent(first.vodId || '')}`);
      break;
    }
    case 'clear-searches': {
      S.library.searches = [];
      api.clearSearches().catch(() => {});
      if (S.route.name === 'search') renderSearchIdle();
      if (S.route.name === 'settings') { renderSettings(); toast('搜索历史已清空', 'info'); }
      else toast('搜索历史已清空', 'info', 1600);
      break;
    }
    case 'discover-source': {
      const source = ds.source || 'all';
      const cat = ds.cat || '';
      navigate(`/discover?source=${encodeURIComponent(source)}${cat ? `&cat=${encodeURIComponent(cat)}` : ''}`);
      break;
    }
    case 'discover-cat': {
      const source = ds.source || S.browse.source || 'all';
      const cat = ds.cat || '';
      navigate(`/discover?source=${encodeURIComponent(source)}${cat && cat !== 'all' ? `&cat=${encodeURIComponent(cat)}` : ''}`);
      break;
    }
    case 'browse-more': if (!S.browse.loadingMore) fetchBrowse(true); break;
    case 'browse-retry': if (S.route.name === 'discover') fetchBrowse(false); break;
    case 'anime-source': navigate(animeURL(ds.source || 'all', S.anime.cat || 'anime')); break;
    case 'anime-cat': navigate(animeURL(S.anime.source || 'all', ds.cat || 'anime')); break;
    case 'anime-more': if (S.route.name === 'anime') fetchAnime(true); break;
    case 'anime-retry': if (S.route.name === 'anime') fetchAnime(false); break;
    case 'anime-refresh': S.anime.key = ''; S.anime.data = null; renderAnime(); break;
    case 'rank-board': {
      const id = ds.board || 'hot';
      if (S.ranks.board === id) break;
      S.ranks.board = id;
      paintRanks(true);
      break;
    }
    case 'rank-retry': {
      S.ranks.data = null; S.ranks.error = ''; S.ranks.loading = false;
      renderRanks();
      break;
    }
    case 'browse-refresh': {
      const b = S.browse;
      if (b?.source) { b.data = null; b.loading = true; paintDiscover(false); fetchBrowse(false); }
      break;
    }
    case 'detail-line': {
      const idx = Number(ds.line) || 0;
      if (S.detail.lineIndex === idx) break;
      S.detail.lineIndex = clamp(idx, 0, Math.max(0, (S.detail.data?.lines?.length || 1) - 1));
      updateDetailEpisodes();
      break;
    }
    case 'detail-ep': {
      const line = Number(ds.line) || 0, ep = Number(ds.ep) || 0;
      S.detail.lineIndex = line;
      await openDetailPlayer({ lineIndex: line, epIndex: ep, useHistory: true });
      break;
    }
    case 'detail-play': await openDetailPlayer({}); break;
    case 'detail-retry': loadDetail(S.route.params.source, S.route.params.id, { keepAlive: true }); break;
    case 'detail-research': {
      const t = S.detail.data?.title || '';
      if (t) navigate('/search?q=' + encodeURIComponent(t));
      break;
    }
    case 'detail-scroll-sources': $('#detail-alts')?.scrollIntoView({ behavior: 'smooth', block: 'start' }); break;
    case 'alt-source': {
      const source = ds.source || 'mujian', vod = ds.vod || '';
      if (!vod) break;
      if (source === S.detail.data?.source && vod === (S.detail.data?.vodId || '')) break;
      await loadDetail(source, vod, { keepAlive: false });
      try { history.replaceState(null, '', `#/detail/${encodeURIComponent(source)}/${encodeURIComponent(vod)}`); S.route = parseHash(); } catch {}
      break;
    }
    case 'desc-toggle': {
      const p = $('#detail-desc'); if (!p) break;
      const open = p.classList.toggle('is-open');
      el.innerHTML = `${open ? '收起简介' : '展开简介'} ${icon(open ? 'chevron-up' : 'chevron-down', 13)}`;
      break;
    }
    case 'fav-toggle': {
      const id = ds.id || S.detail.data?.id;
      const item = S.detail.data?.id === id ? S.detail.data : S.items.get(id) || (S.library.favorites || []).find(f => f.id === id);
      if (!item) { toast('找不到这部影片', 'warn'); break; }
      try {
        const res = await api.toggleFavorite(item);
        S.library = normalizeLibrary(res.library);
        if (S.route.name === 'detail') renderDetail(true);
        else if (S.route.name === 'library') renderLibraryView();
        else {
          $$(`[data-action="fav-toggle"][data-id="${CSS.escape(id)}"]`).forEach(b => {
            b.classList.toggle('is-fav', !!res.added);
            b.innerHTML = `${icon(res.added ? 'heart-fill' : 'heart', 17)} ${res.added ? '已收藏' : '收藏'}`;
          });
        }
        toast(res.added ? '已加入片单' : '已从片单移除', 'ok', 1600);
      } catch (err) { toast(err.message || '操作失败', 'err'); }
      break;
    }
    case 'lib-tab': S.libraryTab = ds.tab === 'favorites' ? 'favorites' : 'history'; renderLibraryView(); break;
    case 'check-update': await maybeCheckUpdate(true); break;
    case 'clear-history': {
      const ok = await confirmDialog({ title: '清空观看记录？', text: '所有「继续观看」进度会被移除，收藏不会受影响。', okText: '确认清空', danger: true });
      if (!ok) break;
      try {
        await api.clearHistory();
        S.library.history = {};
        toast('观看记录已清空', 'ok');
        if (S.route.name === 'library') renderLibraryView();
        else if (S.route.name === 'settings') renderSettings();
        else if (S.route.name === 'home') renderHomeView(true);
      } catch (err) { toast(err.message || '清空失败', 'err'); }
      break;
    }
    case 'live-group': S.live.group = ds.group || '全部'; S.live.limit = 300; paintLive(false); break;
    case 'live-more': S.live.limit = (Number(S.live.limit) || 300) + 300; paintLive(true); break;
    case 'live-retry': S.live.data = null; S.live.error = ''; S.live.limit = 300; loadLive(true); break;
    case 'live-add-source': S.sourcesTab = 'm3u'; navigate('/sources'); break;
    case 'live-play': playLiveChannel(Number(ds.idx) || 0); break;
    case 'presets-sync': {
      if (S.preset?.state === 'running') break;
      try {
        const res = await api.presetSync();
        S.preset = { ...(res?.status || S.preset || {}), state: 'running' };
        if (S.route.name === 'sources') paintPresetCard();
        else if (S.route.name === 'home') renderHomeView(true);
        toast('正在实测精选片源与直播列表，失效的会自动淘汰…', 'info', 2400);
        watchPresetSync(true);
      } catch (e) { toast(e.message || '启动同步失败', 'err'); }
      break;
    }
    case 'presets-audit': await watchPresetAudit(); break;
    case 'save-dm-block': await saveDanmakuBlockWords(); break;
    case 'save-dm-dandan': await saveDanmakuCredentials(); break;
    case 'clear-dm-dandan': await clearDanmakuCredentials(); break;
    case 'save-dm-custom': await saveDanmakuCustomUrl(); break;
    case 'sources-tab': {
      S.sourcesTab = ['cms', 'm3u', 'import'].includes(ds.tab) ? ds.tab : 'cms';
      $$('.tabs-mini button').forEach(b => b.classList.toggle('is-active', b.dataset.tab === S.sourcesTab));
      const box = $('#source-form'); if (box) box.innerHTML = sourceFormMarkup();
      const rep = $('#source-report'); if (rep) rep.innerHTML = '';
      break;
    }
    case 'sources-refresh': {
      const ok = await refreshSourceConfigs();
      paintPresetCard();
      paintSourceList();
      toast(ok ? '片源状态已刷新' : '刷新失败', ok ? 'ok' : 'err', 1500);
      break;
    }
    case 'source-test': await doSourceTest(); break;
    case 'source-add': await doSourceAdd(); break;
    case 'live-add': await doLiveAdd(); break;
    case 'import-url': {
      const url = ($('#sf-import-url')?.value || '').trim();
      if (!url) { showSourceReport('err', '请填写订阅地址'); break; }
      await doImport({ url }, 'import-url');
      break;
    }
    case 'import-text': {
      const content = ($('#sf-import-text')?.value || '').trim();
      if (!content) { showSourceReport('err', '请粘贴 TVBox 配置或catTV源包内容'); break; }
      await doImport({ content }, 'import-text');
      break;
    }
    case 'source-probe': await probeSource(ds.key); break;
    case 'probe-all': await probeAllSources(); break;
    case 'source-delete': {
      const ok = await confirmDialog({ title: `删除片源「${ds.name || ''}」？`, text: '只会从本机列表中移除这个片源，不会影响远端站点，也不会删除观看记录。', okText: '删除', danger: true });
      if (!ok) break;
      try {
        const res = await api.deleteSource(ds.key);
        applySources(res.sources || S.sources);
        await refreshSourceConfigs();
        paintSourceList();
        toast('片源已删除', 'ok');
      } catch (err) { toast(err.message || '删除失败', 'err'); }
      break;
    }
    case 'set-theme': {
      const v = ds.value; if (!['system', 'light', 'dark'].includes(v)) break;
      S.settings.theme = v; updateSegUI('set-theme', v);
      await saveSettingsPatch({ theme: v });
      break;
    }
    case 'set-accent': {
      const v = ds.value; if (!ACCENTS.includes(v)) break;
      S.settings.accent = v; updateSegUI('set-accent', v);
      await saveSettingsPatch({ accent: v });
      break;
    }
    case 'save-sub-key': await saveSubtitleKey(); break;
    case 'clear-sub-key': await clearSubtitleKey(); break;
    default: break;
  }
}

// ---------- Event wiring ----------
function bindEvents() {
  // Portrait images that 404 (unknown person / offline) are removed so the
  // designed gradient initial underneath shows instead of a broken icon.
  document.addEventListener('error', e => {
    const t = e.target;
    if (t && t.classList && t.classList.contains('cast-photo')) t.remove();
  }, true);
  document.addEventListener('click', e => {
    const el = e.target.closest('[data-action]');
    if (!el) return;
    if (el.closest('#mj-player')) return; // player handles its own actions
    const action = el.dataset.action;
    if (['back', 'forward', 'win-min', 'win-max', 'win-close', 'source-probe', 'source-delete', 'hist-remove', 'resume', 'clear-history', 'clear-searches'].includes(action)) {
      // no preventDefault needed
    }
    if (el.tagName === 'A') e.preventDefault();
    Promise.resolve(handleAction(action, el, e)).catch(err => toast(err?.message || '操作失败', 'err'));
  });

  document.addEventListener('change', async e => {
    const t = e.target;
    if (t.matches('[data-setting]')) {
      const path = t.dataset.setting;
      let value;
      if (t.type === 'checkbox') {
        value = t.checked;
        t.closest('.check-pill')?.classList.toggle('is-on', t.checked);
      } else if (t.dataset.num) {
        value = Number(t.value);
        if (!Number.isFinite(value)) return;
      } else value = t.value;
      if (['adWarning.seconds', 'adWarning.intervalMin', 'subtitle.threshold', 'concurrency', 'danmaku.fontSize', 'skip.introSec', 'skip.outroSec'].includes(path)) {
        value = Math.round(Number(value));
      }
      await setSettingPath(path, value);
      const lab = document.querySelector(`[data-val-for="${path}"]`);
      if (lab) lab.textContent = rangeText(path, value);
      return;
    }
    if (t.matches('[data-lang]')) {
      const pills = $$('[data-lang]');
      let langs = pills.filter(p => p.checked).map(p => p.dataset.lang);
      if (!langs.length) { t.checked = true; toast('至少保留一种字幕语言', 'warn'); return; }
      pills.forEach(p => p.closest('.check-pill')?.classList.toggle('is-on', p.checked));
      await setSettingPath('subtitle.languages', langs);
      return;
    }
    if (t.matches('[data-source-toggle]')) {
      const key = t.dataset.sourceToggle, enabled = t.checked;
      try {
        const res = await api.toggleSource(key, enabled);
        applySources(res.sources || S.sources);
        await refreshSourceConfigs();
        paintSourceList();
        toast(enabled ? '片源已启用' : '片源已停用', 'ok', 1500);
      } catch (err) { t.checked = !enabled; toast(err.message || '操作失败', 'err'); }
    }
  });

  document.addEventListener('input', e => {
    const t = e.target;
    if (t.matches('[data-range]')) {
      const path = t.dataset.range; const v = Number(t.value);
      const lab = document.querySelector(`[data-val-for="${path}"]`);
      if (path === 'glass') document.documentElement.style.setProperty('--glass-scale', String(v));
      if (lab) lab.textContent = rangeText(path, v);
    }
  });

  // Search box & suggestions.
  const input = $('#global-search');
  const slot = $('#search-slot');
  const prefetchFor = debounce(() => {
    const q = (input?.value || '').trim();
    if (q.length < 2 || q.length > 24 || !S.suggest.open) return;
    api.prefetchSearch(q);
  }, 380);
  input?.addEventListener('input', () => {
    slot.classList.toggle('has-query', !!input.value);
    S.suggest.cursor = -1;
    showSuggestions(input.value);
    prefetchFor();
  });
  input?.addEventListener('compositionend', () => prefetchFor());
  input?.addEventListener('focus', () => { setTimeout(() => { if (document.activeElement === input) showSuggestions(input.value); }, 0); });
  input?.addEventListener('blur', () => setTimeout(hideSuggest, 140));
  input?.addEventListener('keydown', e => {
    if (e.key === 'Enter') {
      e.preventDefault();
      const idx = S.suggest.cursor;
      if (S.suggest.open && idx >= 0 && S.suggest.items[idx]) { pickSuggestion(idx); return; }
      submitSearch(input.value);
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      if (!S.suggest.open || !S.suggest.items.length) return;
      e.preventDefault();
      S.suggest.cursor = (S.suggest.cursor + (e.key === 'ArrowDown' ? 1 : -1) + S.suggest.items.length) % S.suggest.items.length;
      renderSuggestions();
    } else if (e.key === 'Escape') { hideSuggest(); input.blur(); }
  });

  // Titlebar drag + double click maximize.
  // The window movement itself runs in a native cursor-tracking loop
  // (POST /api/window/drag): WebView2 keeps mouse capture in its own process
  // and a per-pointermove HTTP round trip stalled whenever the page or the
  // local socket was busy, which is why dragging "sometimes" did nothing.
  // JS only detects the drag threshold, handles click suppression and keeps a
  // slow per-move fallback for hosts without the native route.
  const titlebar = $('#titlebar');
  if (titlebar) {
    let drag = null;
    let suppressClick = false;
    let moveRaf = 0;
    let moveInFlight = false;
    let pendingPos = null;
    let lastSent = { x: NaN, y: NaN };
    const dragOrigin = { x: 0, y: 0, ready: false };

    const flushMove = () => {
      moveRaf = 0;
      if (!pendingPos || moveInFlight) return;
      const pos = pendingPos;
      pendingPos = null;
      if (pos.x === lastSent.x && pos.y === lastSent.y) return;
      lastSent = pos;
      moveInFlight = true;
      api.window('move', pos).catch(() => {}).finally(() => {
        moveInFlight = false;
        if (pendingPos && !moveRaf) moveRaf = requestAnimationFrame(flushMove);
      });
    };
    const queueMove = e => {
      if (!drag || !drag.fallback || !dragOrigin.ready) return;
      const dpr = window.devicePixelRatio || 1;
      pendingPos = {
        x: Math.round(dragOrigin.x + (e.screenX - drag.sx) * dpr),
        y: Math.round(dragOrigin.y + (e.screenY - drag.sy) * dpr),
      };
      if (!moveRaf) moveRaf = requestAnimationFrame(flushMove);
    };
    const endDrag = e => {
      if (!drag || (e && e.pointerId !== undefined && e.pointerId !== drag.id)) return;
      const moved = drag.moved;
      drag = null;
      pendingPos = null;
      titlebar.classList.remove('is-dragging');
      if (moved) {
        suppressClick = true;
        setTimeout(() => { suppressClick = false; }, 90);
      }
    };
    const draggableTarget = e => e.button === 0 &&
      !e.target.closest('button, input, a, select, textarea, .searchbox, .search-suggest, .window-controls');

    titlebar.addEventListener('pointerdown', e => {
      if (!draggableTarget(e) || !S.windowMode) return;
      drag = { id: e.pointerId, sx: e.screenX, sy: e.screenY, moved: false, native: false, fallback: false, last: e };
      dragOrigin.ready = false;
    });
    window.addEventListener('pointermove', e => {
      if (!drag || e.pointerId !== drag.id) return;
      drag.last = e;
      if (!drag.moved) {
        if (Math.abs(e.screenX - drag.sx) + Math.abs(e.screenY - drag.sy) < 3) return;
        drag.moved = true;
        titlebar.classList.add('is-dragging');
        drag.native = true;
        // The native loop runs until the mouse button is released.
        api.window('drag').then(res => {
          if (!res || res.ok === false || res.headless) throw new Error('native drag unavailable');
        }).catch(() => {
          if (!drag) return;
          drag.fallback = true;
          api.window('state').then(st => {
            if (st && st.ok !== false) {
              dragOrigin.x = Number(st.x) || 0;
              dragOrigin.y = Number(st.y) || 0;
              dragOrigin.ready = true;
              if (drag.last) queueMove(drag.last);
            }
          }).catch(() => {});
        });
      }
      if (drag.fallback) { e.preventDefault(); queueMove(e); }
    });
    window.addEventListener('pointerup', endDrag);
    window.addEventListener('pointercancel', endDrag);
    titlebar.addEventListener('click', e => {
      if (!suppressClick) return;
      suppressClick = false;
      e.preventDefault();
      e.stopPropagation();
    }, true);
    titlebar.addEventListener('dblclick', e => {
      if (e.target.closest('button, input, .search-slot, .source-pill, .window-controls')) return;
      api.window('maximize').catch(() => {});
    });
  }

  // Focus hygiene: Chromium keeps focus on inputs/buttons after clicks, which
  // made Space/F/arrows type into an invisible field or re-trigger a button.
  // Releasing focus when clicking elsewhere keeps shortcuts working everywhere.
  document.addEventListener('pointerdown', e => {
    const active = document.activeElement;
    if (!active || active === document.body) return;
    const tag = (active.tagName || '').toLowerCase();
    const editable = tag === 'input' || tag === 'textarea' || tag === 'select' || active.isContentEditable;
    if (!editable) return;
    const t = e.target;
    if (t && t.closest && t.closest('input, textarea, select, [contenteditable="true"], .p-sheet')) return;
    try { active.blur(); } catch {}
  }, true);
  document.addEventListener('click', e => {
    const btn = e.target && e.target.closest && e.target.closest('button, [role="button"]');
    if (!btn) return;
    if (btn.closest('.modal') || btn.closest('.p-sheet') || btn.closest('#mj-player')) return;
    setTimeout(() => { try { if (document.activeElement === btn) btn.blur(); } catch {} }, 0);
  }, false);

  // Global keyboard shortcuts.
  window.addEventListener('keydown', e => {
    if (e.key === 'Escape') {
      if (document.querySelector('.modal-backdrop')) return; // modal handles it
      if (S.suggest.open) { hideSuggest(); return; }
    }
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
      if (player.isOpen) return;
      e.preventDefault();
      input?.focus(); input?.select();
      return;
    }
    if (e.key === 'Enter' || e.key === ' ') {
      const el = e.target.closest?.('[data-action]');
      const tag = (e.target.tagName || '').toLowerCase();
      if (el && !['button', 'a', 'input', 'select', 'textarea'].includes(tag)) {
        e.preventDefault(); el.click();
      }
    }
  });

  window.matchMedia('(prefers-color-scheme: dark)').addEventListener?.('change', () => {
    if (S.settings?.theme === 'system') applyAppearance();
  });
  window.addEventListener('hashchange', () => { handleRoute(); });
}

// ---------- Suggestions ----------
function buildSuggestions(raw) {
  const q = (raw || '').trim();
  const ql = q.toLowerCase();
  const items = [];
  if (q) items.push({ kind: 'search', label: q, icon: 'search', key: '搜索' });
  const hist = (S.library.searches || []).filter(s => !ql || s.toLowerCase().includes(ql)).slice(0, 5);
  for (const s of hist) items.push({ kind: 'q', label: s, icon: 'clock' });
  if (q) {
    const seen = new Set();
    for (const it of S.items.values()) {
      if (seen.has(it.id)) continue;
      const hay = `${it.title || ''} ${it.originalTitle || ''} ${it.actors || ''}`.toLowerCase();
      if (hay.includes(ql)) {
        seen.add(it.id);
        items.push({ kind: 'item', label: it.title, sub: [it.year, it.type, it.sourceName].filter(Boolean).join(' · '), icon: 'film', source: it.source, vodId: it.vodId });
      }
      if (items.length >= 9) break;
    }
  } else if (!hist.length) {
    for (const s of ['庆余年', '流浪地球2', '漫长的季节', '三体', '繁花']) items.push({ kind: 'q', label: s, icon: 'compass' });
  }
  return items;
}

function showSuggestions(raw) {
  S.suggest.items = buildSuggestions(raw);
  S.suggest.open = true;
  S.suggest.cursor = -1;
  renderSuggestions();
}

function renderSuggestions() {
  const box = $('#search-suggest'); if (!box) return;
  const items = S.suggest.items || [];
  if (!S.suggest.open || (!items.length && !$('#global-search')?.value)) { box.classList.add('is-hidden'); box.innerHTML = ''; return; }
  if (!items.length) { box.classList.add('is-hidden'); box.innerHTML = ''; return; }
  let html = '';
  let lastKind = '';
  items.forEach((it, i) => {
    if (it.kind === 'q' && lastKind !== 'q') { html += `<div class="suggest-label">${items.some(x => x.kind === 'item') ? '搜索历史' : '试试搜索'}</div>`; }
    if (it.kind === 'item' && lastKind !== 'item') { html += `<div class="suggest-label">片库中匹配</div>`; }
    lastKind = it.kind;
    const label = it.kind === 'search' ? `搜索 “${esc(it.label)}”` : esc(it.label);
    html += `<button class="suggest-item ${i === S.suggest.cursor ? 'is-cursor' : ''}" data-suggest="${i}" role="option" type="button">${icon(it.icon, 15)}<span style="min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${label}${it.sub ? `<small style="display:block;color:var(--faint);font-size:11px">${esc(it.sub)}</small>` : ''}</span>${it.kind === 'search' ? '<span class="s-key">回车</span>' : ''}</button>`;
  });
  box.innerHTML = html;
  box.classList.remove('is-hidden');
  box.querySelectorAll('[data-suggest]').forEach(b => {
    b.addEventListener('mousedown', e => { e.preventDefault(); pickSuggestion(Number(b.dataset.suggest)); });
  });
}

function hideSuggest() {
  S.suggest.open = false;
  const box = $('#search-suggest');
  if (box) { box.classList.add('is-hidden'); box.innerHTML = ''; }
}

function pickSuggestion(idx) {
  const it = S.suggest.items[idx]; if (!it) return;
  hideSuggest();
  if (it.kind === 'item') { navigate(`/detail/${encodeURIComponent(it.source)}/${encodeURIComponent(it.vodId || '')}`); return; }
  submitSearch(it.label);
}

function submitSearch(raw) {
  const q = (raw || '').trim();
  if (!q) return;
  hideSuggest();
  const input = $('#global-search'); if (input) input.blur();
  if (S.route.name === 'search' && (S.route.params.q || '') === q) startSearch(q);
  else navigate(`/search?q=${encodeURIComponent(q)}`);
}

// ---------- Update check ----------
function updatePlatformKey() {
  if (document.documentElement.classList.contains('platform-android')) return 'android';
  if (document.documentElement.classList.contains('platform-linux')) return 'linux';
  return 'windows';
}

function openExternalURL(url) {
  if (!url || !/^https?:\/\//i.test(url)) return;
  if (document.documentElement.classList.contains('platform-android')) {
    // MainActivity's WebViewClient sends non-loopback navigations to the system browser.
    try { window.location.href = url; return; } catch {}
  }
  api.openExternal(url).catch(() => { try { window.open(url, '_blank', 'noopener'); } catch {} });
}

function renderUpdateNotes(md) {
  const lines = String(md || '').replace(/\r/g, '').split('\n');
  const inline = t => esc(t)
    .replace(/\*\*([^*]+)\*\*/g, '<b>$1</b>')
    .replace(/`([^`]+)`/g, '<code>$1</code>')
    .replace(/\[([^\]]+)\]\((https?:\/\/[^)]+)\)/g, '<a href="$2" data-update-url="$2">$1</a>');
  let html = '', inList = false;
  for (const raw of lines) {
    const line = raw.trim();
    if (!line) { if (inList) { html += '</ul>'; inList = false; } continue; }
    if (/^#{1,6}\s+/.test(line)) {
      if (inList) { html += '</ul>'; inList = false; }
      html += `<div class="update-h">${inline(line.replace(/^#{1,6}\s+/, ''))}</div>`;
      continue;
    }
    if (/^[-*]\s+/.test(line)) {
      if (!inList) { html += '<ul class="update-list">'; inList = true; }
      html += `<li>${inline(line.replace(/^[-*]\s+/, ''))}</li>`;
      continue;
    }
    if (inList) { html += '</ul>'; inList = false; }
    html += `<p>${inline(line)}</p>`;
  }
  if (inList) html += '</ul>';
  return html || '<p>本次更新带来了一些体验改进与问题修复。</p>';
}

// ---------- In-app update: download + install without leaving catTV ----------
const updFlow = { ctx: null, timer: 0 };

function updateAssetForPlatform(info) {
  const pk = updatePlatformKey();
  const assets = Array.isArray(info?.assets) ? info.assets : [];
  const sorted = [...assets].sort((a, b) => Number(b.platform === pk) - Number(a.platform === pk));
  return { sorted, main: sorted.find(a => a.platform === pk) || sorted[0] || null };
}

function updStopPolling() {
  clearTimeout(updFlow.timer);
  updFlow.timer = 0;
}

function updPhaseText(state, info) {
  const v = info?.version || '';
  switch (state?.phase) {
    case 'downloading': return { head: `正在下载 v${v}`, sub: '在软件内直接下载，进度与网速实时显示' };
    case 'verifying': return { head: `正在校验 v${v} 安装包…`, sub: '校验通过后即可一键安装，确保文件完整' };
    case 'ready': return { head: `v${v} 已下载完成`, sub: '点击「重启并安装」，catTV 会自动替换为新版本并重新打开' };
    case 'installing': return state?.android
      ? { head: '已打开系统安装界面', sub: '在系统弹窗里点「安装」并等待完成，装好后打开新版本 catTV 即可' }
      : { head: '正在重启并安装…', sub: '窗口会自动关闭并重新打开新版本，请稍候' };
    case 'error': return { head: '更新没有完成', sub: '可以点击右下角重试，或前往发布页手动下载' };
    default: return { head: `应用内更新到 v${v}`, sub: '自动下载并安装，无需打开浏览器；下载完成后点击重启即可' };
  }
}

function updRender() {
  const ctx = updFlow.ctx;
  if (!ctx || !ctx.root || !ctx.root.isConnected) return;
  const { root, info } = ctx;
  const st = ctx.state || { phase: 'idle' };
  const phase = st.phase || 'idle';
  const txt = updPhaseText(st, info);
  const q = sel => root.querySelector(sel);
  const head = q('#mj-upd-head'), sub = q('#mj-upd-sub'), pct = q('#mj-upd-pct');
  const prog = q('#mj-upd-prog'), fill = q('#mj-upd-fill'), meta = q('#mj-upd-meta'), err = q('#mj-upd-err');
  const btn = q('[data-update-main]'), skip = q('[data-update-skip]');
  if (head) head.textContent = txt.head;
  if (sub) sub.textContent = txt.sub;
  const busy = phase === 'downloading' || phase === 'verifying' || phase === 'installing';
  const showBar = busy || phase === 'ready' || phase === 'error';
  if (prog) {
    prog.hidden = !showBar;
    prog.classList.toggle('is-indeterminate', phase === 'verifying' || phase === 'installing');
    prog.classList.toggle('is-error', phase === 'error');
  }
  if (meta) meta.hidden = !showBar;
  const rawPct = clamp(Number(st.percent) || 0, 0, 100);
  const shown = ['verifying', 'ready', 'installing'].includes(phase) ? 100 : rawPct;
  if (fill) fill.style.width = `${shown.toFixed(1)}%`;
  if (pct) pct.textContent = phase === 'downloading' ? `${rawPct.toFixed(rawPct < 10 ? 1 : 0)}%` : (['verifying', 'ready', 'installing'].includes(phase) ? '100%' : '');
  const sizeEl = q('#mj-upd-size'), spEl = q('#mj-upd-speed');
  if (phase === 'downloading') {
    const tot = Number(st.total) || 0;
    if (sizeEl) sizeEl.textContent = tot > 0 ? `${fmtBytes(st.received || 0)} / ${fmtBytes(tot)}` : `${fmtBytes(st.received || 0)}`;
    if (spEl) spEl.textContent = Number(st.speedBps) > 0 ? `${fmtBytes(st.speedBps)}/s` : '连接中…';
  } else if (phase === 'verifying') {
    if (sizeEl) sizeEl.textContent = '校验安装包…';
    if (spEl) spEl.textContent = st.asset || '';
  } else if (phase === 'ready') {
    if (sizeEl) sizeEl.textContent = `${fmtBytes(st.received || st.total || 0)} · 校验通过`;
    if (spEl) spEl.textContent = st.asset || '';
  } else if (phase === 'installing') {
    if (sizeEl) sizeEl.textContent = '即将重启';
    if (spEl) spEl.textContent = '';
  } else if (phase === 'error') {
    if (sizeEl) sizeEl.textContent = st.error || '下载失败';
    if (spEl) spEl.textContent = '';
  } else {
    if (sizeEl) sizeEl.textContent = '';
    if (spEl) spEl.textContent = '';
  }
  if (err) { err.hidden = phase !== 'error'; err.textContent = phase === 'error' ? (st.error || '更新失败，请重试') : ''; }
  if (btn) {
    btn.disabled = busy;
    if (phase === 'downloading') btn.innerHTML = `${icon('download', 15)} 下载中 ${rawPct.toFixed(0)}%`;
    else if (phase === 'verifying') btn.innerHTML = `${icon('refresh', 15)} 正在校验…`;
    else if (phase === 'ready') btn.innerHTML = `${icon('refresh', 15)} 重启并安装 v${esc(info.version || '')}`;
    else if (phase === 'installing') btn.innerHTML = st.android ? `${icon('check', 15)} 等待系统安装完成` : `${icon('refresh', 15)} 正在重启并安装…`;
    else if (phase === 'error') btn.innerHTML = `${icon('refresh', 15)} 重新下载`;
    else btn.innerHTML = `${icon('download', 15)} 立即更新到 v${esc(info.version || '')}`;
  }
  if (skip) skip.disabled = busy;
}

function updPoll() {
  const ctx = updFlow.ctx;
  if (!ctx) return;
  if (!ctx.root || !ctx.root.isConnected) { updFlow.ctx = null; updStopPolling(); return; }
  api.updateProgress().then(st => {
    if (updFlow.ctx !== ctx) return;
    ctx.state = st || { phase: 'idle' };
    updRender();
    const ph = ctx.state.phase;
    if (ph === 'downloading') updFlow.timer = setTimeout(updPoll, 320);
    else if (ph === 'verifying') updFlow.timer = setTimeout(updPoll, 260);
    else if (ph === 'installing') updFlow.timer = setTimeout(updPoll, 1200);
  }).catch(() => {
    if (updFlow.ctx === ctx && ctx.state?.phase === 'downloading') updFlow.timer = setTimeout(updPoll, 1200);
  });
}

async function updStartDownload(ctx) {
  updStopPolling();
  ctx.state = { phase: 'downloading', version: ctx.info.version, percent: 0, received: 0, total: 0, speedBps: 0 };
  updRender();
  try {
    const res = await api.updateDownload();
    if (updFlow.ctx !== ctx || !ctx.root.isConnected) return;
    ctx.state = res?.state || { phase: 'downloading' };
    updRender();
    updPoll();
  } catch (e) {
    if (updFlow.ctx !== ctx) return;
    const status = e && e.status;
    if (status === 404 || status === 405 || status === 501) {
      // Older server builds have no in-app download endpoint: fall back.
      const { main } = updateAssetForPlatform(ctx.info);
      toast('当前版本不支持应用内更新，已为你打开下载页', 'info', 2800);
      openExternalURL(main ? main.url : ctx.info.url);
      ctx.state = { phase: 'idle' };
      updRender();
      return;
    }
    ctx.state = { phase: 'error', error: e.message || '无法开始下载' };
    updRender();
  }
}

async function updInstallNow(ctx) {
  if (!ctx.state || ctx.state.phase !== 'ready') return;
  ctx.state = { ...ctx.state, phase: 'installing', percent: 100 };
  updRender();
  try {
    await api.updateInstall();
    if (updFlow.ctx !== ctx) return;
    if (updatePlatformKey() === 'android') {
      // The system package installer is now in front; nothing left to poll.
      ctx.state = { ...ctx.state, phase: 'installing', android: true };
      updRender();
      return;
    }
    // The helper script swaps the binary and relaunches after this process exits.
    updFlow.timer = setTimeout(updPoll, 1200);
  } catch (e) {
    ctx.state = { ...ctx.state, phase: 'error', error: e.message || '无法自动安装' };
    updRender();
  }
}

function showUpdateModal(info) {
  const { sorted, main } = updateAssetForPlatform(info);
  const pub = info.publishedAt ? new Date(info.publishedAt) : null;
  const pubText = pub && !isNaN(pub.getTime()) ? fmtDate(pub.getTime()) : '';
  const assetHtml = sorted.length ? `<details class="update-more"><summary>手动下载 / 其他平台安装包</summary>
      <div class="update-assets">${sorted.map(a => `<button class="update-asset ${a.platform === updatePlatformKey() ? 'is-primary' : ''}" data-update-url="${esc(a.url)}">
        ${icon(a.platform === 'windows' ? 'monitor' : a.platform === 'android' ? 'pip' : 'download', 16)}
        <span><b>${esc(a.label || a.name || '下载')}</b><small>${a.size ? fmtBytes(a.size) : ''}${a.platform === updatePlatformKey() ? ' · 推荐' : ''}</small></span>
      </button>`).join('')}</div></details>` : '';
  const body = `<div class="update-hero">
      <div class="update-badge">${icon('sparkle', 14)} 发现新版本</div>
      <div class="update-title">catTV v${esc(info.version)} 已经可以更新</div>
      <div class="update-ver"><span>当前 v${esc(info.current || APP_VERSION)}</span>${icon('arrow-right', 14)}<b>v${esc(info.version)}</b>${pubText ? `<em>${esc(pubText)} 发布</em>` : ''}</div>
    </div>
    <div class="update-appcard">
      <div class="update-appcard-main">
        <div class="update-appicon">${icon('download', 19)}</div>
        <div class="update-apptext"><b id="mj-upd-head">应用内更新到 v${esc(info.version)}</b><span id="mj-upd-sub">自动下载并安装，无需打开浏览器</span></div>
        <span class="update-apppct" id="mj-upd-pct"></span>
      </div>
      <div class="update-progress" id="mj-upd-prog" hidden><div class="update-progress-fill" id="mj-upd-fill"></div></div>
      <div class="update-progress-meta" id="mj-upd-meta" hidden><span id="mj-upd-size"></span><span id="mj-upd-speed"></span></div>
      <div class="update-err" id="mj-upd-err" hidden></div>
    </div>
    <div class="update-notes">${renderUpdateNotes(info.notes)}</div>
    ${assetHtml}`;
  const modal = openModal({
    title: '发现新版本',
    body,
    width: 580,
    className: 'update-modal',
    footer: `${info.url ? `<button class="btn btn-ghost btn-sm" data-update-url="${esc(info.url)}">${icon('external', 15)} 发布页</button>` : ''}<span class="spacer"></span><button class="btn btn-ghost btn-sm" data-update-skip>跳过此版本</button><button class="btn btn-primary btn-sm" data-update-main>${icon('download', 15)} 立即更新到 v${esc(info.version)}</button>`,
  });
  const root = modal.el;
  const ctx = { info, root, modal, state: { phase: 'idle' } };
  updStopPolling();
  updFlow.ctx = ctx;
  updRender();
  root.querySelectorAll('[data-update-url]').forEach(b => b.addEventListener('click', e => { e.preventDefault(); openExternalURL(b.dataset.updateUrl); }));
  root.querySelector('[data-update-main]')?.addEventListener('click', () => {
    const ph = ctx.state.phase;
    if (ph === 'ready') updInstallNow(ctx);
    else if (ph === 'idle' || ph === 'error') updStartDownload(ctx);
  });
  root.querySelector('[data-update-skip]')?.addEventListener('click', () => {
    if (ctx.state.phase === 'downloading' || ctx.state.phase === 'verifying') api.updateCancel().catch(() => {});
    try { localStorage.setItem('mj-update-skip', info.version || ''); } catch {}
    toast(`已跳过 v${info.version}，之后可在「设置 → 检查更新」重新查看`, 'info', 2600);
    modal.close();
  });
  // A download may still be running from a dialog that was closed earlier:
  // pick its progress back up instead of starting from zero.
  api.updateProgress().then(st => {
    if (updFlow.ctx !== ctx || !root.isConnected) return;
    const active = ['downloading', 'verifying', 'ready', 'installing', 'error'].includes(st?.phase);
    if (st && st.version === info.version && active) {
      ctx.state = st;
      updRender();
      if (['downloading', 'verifying', 'installing'].includes(st.phase)) updPoll();
    }
  }).catch(() => {});
}

async function maybeCheckUpdate(manual = false) {
  if (S.update.checking) return;
  const setStatus = html => { const el = $('#update-status'); if (el) el.innerHTML = html; };
  if (manual) {
    S.update.checking = true;
    setStatus('正在连接更新服务…');
    try { const b = $('[data-action="check-update"]'); if (b) b.disabled = true; } catch {}
  } else {
    S.update.checking = true;
  }
  try {
    const info = await api.updateCheck(manual);
    S.update.info = info;
    if (!info.ok || info.error) {
      const msg = info.error || '暂时无法连接更新服务';
      if (manual) { toast('检查更新失败：' + msg, 'warn', 2800); setStatus(`检查失败：${esc(msg)}`); }
      return;
    }
    if (info.hasUpdate) {
      setStatus(`发现新版本 <b>v${esc(info.version)}</b>${manual ? ' · 点击查看' : ''}`);
      if (manual) { showUpdateModal(info); return; }
      let skip = '';
      try { skip = localStorage.getItem('mj-update-skip') || ''; } catch {}
      if (skip !== info.version) showUpdateModal(info);
      else setStatus(`发现新版本 <b>v${esc(info.version)}</b>（已跳过提示）`);
    } else {
      setStatus(`已是最新版本 · v${esc(info.current || APP_VERSION)}`);
      if (manual) toast(`已是最新版本 v${info.current || APP_VERSION}`, 'ok', 2000);
    }
  } catch (e) {
    if (manual) { toast(e.message || '检查更新失败', 'warn', 2800); setStatus('检查失败，请稍后再试'); }
  } finally {
    S.update.checking = false;
    try { const b = $('[data-action="check-update"]'); if (b) b.disabled = false; } catch {}
  }
}

// ---------- Boot ----------
async function boot() {
  try {
    initImageQueue();
    // First heartbeat tells the desktop shell the page really rendered.
    api.ping().catch(() => {});
    const data = await api.bootstrap();
    S.boot = data;
    S.version = data.version || APP_VERSION;
    S.webview2 = data.webview2 || '';
    S.dataDir = data.dataDir || '';
    S.windowMode = !!data.window;
    S.settings = normalizeSettings(data.settings);
    S.library = normalizeLibrary(data.library);
    S.subtitleKeyConfigured = !!data.subtitleKeyConfigured;
    S.danmakuKeyConfigured = !!data.danmakuKeyConfigured;
    S.preset = data.preset || null;
    const plat = ['android', 'linux', 'windows'].includes(data.platform) ? data.platform : 'windows';
    S.platform = plat;
    document.documentElement.classList.add('platform-' + plat);
    applySources(data.sources || []);
    buildShell();
    bindEvents();
    hideBoot();
    await handleRoute();
    refreshSourceConfigs().then(ok => {
      if (!ok) return;
      updateSourcePill();
      if (S.route.name === 'sources') paintSourceList();
    });
    // Built-in pack (TVBox aggregate + IPTV lists) syncs in the background on first launch.
    if (S.preset && (S.preset.state === 'running' || (!S.preset.syncedAt && S.preset.state !== 'error' && S.preset.state !== 'done'))) {
      watchPresetSync(false);
    }
    // Ask the release feed for a newer version shortly after first paint.
    setTimeout(() => { maybeCheckUpdate(false); }, 1800);
  } catch (e) {
    const bootEl = $('#boot');
    if (bootEl) {
      bootEl.innerHTML = `<div class="boot-inner"><div class="boot-mark" style="display:grid;place-items:center;color:var(--err)">${icon('alert', 34)}</div><div class="boot-name display" style="font-size:26px">启动没有完成</div><div class="boot-sub" style="max-width:360px;text-align:center;line-height:1.8;letter-spacing:0">${esc(e.message || '无法连接本地服务')}<br>请关闭后重新打开catTV；如果仍然失败，检查数据目录是否可写。</div></div>`;
    }
  }
}

boot();
