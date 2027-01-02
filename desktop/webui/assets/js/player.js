// Full-window player: hls.js + <video>, smart subtitles, ad-scam warning,
// source/line failover, resume/history, keyboard shortcuts and a glass control bar.

import { $, esc, icon, toast, fmtTime, fmtCount, throttle, hasOpenModal, normTitle } from './util.js';
import { api, playableURL, posterURL } from './api.js';

const SUB_PROVIDERS = { opensubtitles: 'OpenSubtitles', subf2m: 'Subf2m' };

// Landing pages that look like media paths but are actually HTML players.
const LANDING_HOSTS = /(^|\.)(iqiyi\.com|youku\.com|v\.qq\.com|qq\.com|bilibili\.com|mgtv\.com|le\.com|sohu\.com|1905\.com|pptv\.com|acfun\.cn|douyin\.com|kuaishou\.com|miguvideo\.com)$/i;
function isWebLanding(raw) {
  const u = String(raw || '').trim();
  if (!u) return false;
  if (/\.(m3u8|mp4|flv|mkv|webm|mov|ts)(\?|#|$)/i.test(u) || u.includes('/api/proxy')) return false;
  if (/\.(html?|php|jsp|aspx?)(\?|#|$)/i.test(u)) return true;
  try {
    const h = new URL(u).hostname;
    return LANDING_HOSTS.test(h);
  } catch { return false; }
}
function subProviderName(p) { return SUB_PROVIDERS[p] || p; }
import { DanmakuEngine } from './danmaku.js';
import { SkipSampler, detectIntroOutro } from './skip-scan.js';

const SPEEDS = [0.75, 1, 1.25, 1.5, 2, 2.5, 3];

// Per-title skip memory (kept in localStorage so it survives restarts and is
// shared by desktop WebView2 and the Android WebView):
//   manual: { [titleKey]: { intro, outro, at } }  user-defined override
//   titles: { [titleKey]: { intro, outro, at, none } } smart-detected result
//   ref:    { [titleKey]: { d, s: {intro,outro}, at, ep } } reference episode sample
const SKIP_TITLES_KEY = 'cattv.skip.titles.v2';
const SKIP_MANUAL_KEY = 'cattv.skip.manual.v2';
const SKIP_REF_KEY = 'cattv.skip.ref.v2';
function readLS(key) {
  try {
    const v = JSON.parse(localStorage.getItem(key) || '{}');
    return v && typeof v === 'object' ? v : {};
  } catch { return {}; }
}
function writeLS(key, obj) {
  try { localStorage.setItem(key, JSON.stringify(obj)); return true; } catch { return false; }
}

function clamp(v, min, max) { return Math.min(max, Math.max(min, v)); }
function looksHls(url) { return /\.m3u8(\?|#|$)/i.test(url || '') || /\.m3u8/i.test(decodeURIComponent(url || '')); }
// Only real text fields swallow keyboard shortcuts. Range sliders (seek bar,
// volume), checkboxes and buttons inside the player must never do so: Chromium
// keeps focus on <input type="range"> after a drag, which silently killed
// Space/F/L/arrows and froze the progress readout.
function isTextEntry(el) {
  if (!el) return false;
  if (el.isContentEditable) return true;
  const tag = (el.tagName || '').toLowerCase();
  if (tag === 'textarea') return true;
  if (tag !== 'input') return false;
  const type = (el.getAttribute('type') || 'text').toLowerCase();
  return !['range', 'checkbox', 'radio', 'button', 'submit', 'reset', 'file', 'color', 'image'].includes(type);
}
function qualityLabel(level) {
  if (!level) return '';
  const h = Number(level.height) || 0;
  if (h > 0) return `${h}P`;
  const br = Number(level.bitrate) || 0;
  if (br > 0) return `${Math.round(br / 1000)} kbps`;
  return '标准';
}

// hls.js (~90 KB gzipped) is only needed once a stream actually starts, so
// it is loaded on demand instead of blocking the first paint of the app.
let hlsLoading = null;
// Android ships without hls.js: the system WebView decodes HLS natively, which
// keeps the APK ~90 KB smaller and avoids a large MSE/worker buffer in memory.
function androidNativeHls() {
  return document.documentElement.classList.contains('platform-android') && !!window.CatTVNative;
}

function ensureHls() {
  if (androidNativeHls()) return Promise.reject(new Error('android native HLS'));
  if (window.Hls) return Promise.resolve(window.Hls);
  if (!hlsLoading) {
    hlsLoading = new Promise((resolve, reject) => {
      const s = document.createElement('script');
      s.src = '/assets/vendor/hls.min.js';
      s.async = true;
      s.onload = () => { if (window.Hls) resolve(window.Hls); else { hlsLoading = null; reject(new Error('hls.js 不可用')); } };
      s.onerror = () => { hlsLoading = null; reject(new Error('hls.js 加载失败')); };
      document.head.appendChild(s);
    });
  }
  return hlsLoading;
}

function b64FromBuffer(buf) {
  const bytes = new Uint8Array(buf);
  let bin = '';
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    bin += String.fromCharCode.apply(null, bytes.subarray(i, i + chunk));
  }
  return btoa(bin);
}

function shiftVTT(vtt, seconds) {
  if (!seconds) return vtt;
  const pad = (n, l = 2) => String(n).padStart(l, '0');
  const fmt = ms => {
    ms = Math.max(0, Math.round(ms));
    const h = Math.floor(ms / 3600000), m = Math.floor((ms % 3600000) / 60000), s = Math.floor((ms % 60000) / 1000), r = ms % 1000;
    return `${pad(h)}:${pad(m)}:${pad(s)}.${pad(r, 3)}`;
  };
  const parse = s => {
    const p = s.split(':').map(Number);
    return (p[0] * 3600 + p[1] * 60 + p[2]) * 1000;
  };
  return vtt.replace(/(\d{2,}):(\d{2}):(\d{2})\.(\d{3})\s*-->\s*(\d{2,}):(\d{2}):(\d{2})\.(\d{3})/g, (m, h1, m1, s1, ms1, h2, m2, s2, ms2) => {
    const a = parse(`${h1}:${m1}:${s1}.${ms1}`) + seconds * 1000;
    const b = parse(`${h2}:${m2}:${s2}.${ms2}`) + seconds * 1000;
    return `${fmt(a)} --> ${fmt(b)}`;
  });
}

export class Player {
  constructor(opts) {
    this.opts = opts; // getSettings, getLibrary, onPersistHistory, onResolveAlternative, onClose, onOpenSettings, onVolume
    this.isOpen = false;
    this.overlay = null;
    this.video = null;
    this.hls = null;
    this.closed = true;
    this.item = null;
    this.detail = null;
    this.lines = [];
    this.lineIndex = 0;
    this.epIndex = 0;
    this.alternatives = [];
    this.sheet = null; // 'subs' | 'eps' | 'sources'
    this.sheetLine = 0;
    this.pendingResume = null;
    this.nativeFs = false;
    this.isLive = false;
    this._liveRetries = 0;
    this.isIdle = false;
    this.locked = false;
    this.miniNative = false;
    this.miniFloating = false;
    this.pipActive = false;
    this.pinned = false;
    this.quality = { levels: [], index: -1, auto: true, activeLabel: '', h: 0 };
    this._wasPlayingBeforeSeek = false;
    this.triedLines = new Set();
    this.autoSwitching = false;
    this.loaded = false;
    this.sub = this.emptySub();
    this.tokens = { play: 0, search: 0, download: 0, dm: 0 };
    this.dm = null;
    this.dmState = this.emptyDm();
    this.dmUi = { color: '#FFFFFF', mode: 1 };
    this.timers = {};
    this._onKey = this.onKey.bind(this);
    this._onMove = this.onMouseMove.bind(this);
    this._onFsChange = () => { if (!this.closed) this.syncFsIcon(this.nativeFs || !!document.fullscreenElement); };
    this._saveSoon = throttle(() => this.persistHistory(false), 4000);
    this._domThrottle = throttle(() => this.updateProgressUI(), 120);
  }

  emptySub() {
    return { candidates: [], configured: null, message: '', loading: false, searched: false, current: null, vtt: '', blobUrl: '', track: null, offset: 0, error: '', queryTitle: '', querySeason: '', queryEpisode: '' };
  }

  emptyDm() {
    return { items: [], appliedItems: null, local: [], onlineCount: 0, source: '', matchedTitle: '', message: '', providers: [], error: '', fetching: false, fetchedFor: '',
      candidates: [], candidate: '', candFor: '', candLoading: false, candDone: false };
  }

  settings() { return this.opts.getSettings(); }

  setStatus(text, ms = 2200) {
    const el = this.overlay?.querySelector('#mj-status');
    if (!el) return;
    el.innerHTML = `${icon('info', 14)}<span>${esc(text)}</span>`;
    el.classList.add('is-show');
    clearTimeout(this.timers.status);
    this.timers.status = setTimeout(() => el.classList.remove('is-show'), ms);
  }

  updateAdChip() {
    const chip = this.overlay?.querySelector('.p-top-chip');
    const s = this.settings().adWarning;
    if (!chip) return;
    if (s && s.enabled) { chip.classList.remove('is-hidden'); chip.innerHTML = `${icon('shield', 14)} 广告警示已开启`; }
    else { chip.classList.add('is-hidden'); }
  }

  // ---------- lifecycle ----------
  open(payload) {
    this.close(true); // silent cleanup of any previous session
    const { detail, lineIndex = 0, episodeIndex = 0, alternatives = [], resume = null, autoplay = true } = payload;
    if (!detail || !detail.lines || !detail.lines.length) { toast('这部影片暂时没有可播放的线路', 'warn'); return; }
    this.detail = detail;
    this.item = { ...detail };
    this.lines = detail.lines;
    this.lineIndex = clamp(lineIndex, 0, this.lines.length - 1);
    this.epIndex = clamp(episodeIndex, 0, Math.max(0, this.lines[this.lineIndex].episodes.length - 1));
    this.alternatives = alternatives || [];
    this.pendingResume = resume;
    this.loaded = false;
    this.sheet = null;
    this.sub = this.emptySub();
    this.triedLines = new Set();
    this.nativeFs = false;
    this.androidFs = false;
    window.__catFsChanged = (on) => { this.androidFs = !!on; this.syncFsIcon(!!on); };
    this.isLive = !!(detail.isLive || detail.source === 'live');
    this._liveRetries = 0;
    this._skipPanel = false;
    this._skipNoSmart = new Set();
    this.closed = false;
    this.isOpen = true;
    this._mediaUrl = '';
    this._mediaIsHls = false;
    this.destroySeekThumb();
    this.autoplayNext = autoplay;
    this.dmState = this.emptyDm();
    this.dmUi = { color: '#FFFFFF', mode: 1 };

    const root = $('#player-root');
    root.innerHTML = this.template();
    this.overlay = root.querySelector('#mj-player');
    this.overlay.classList.toggle('is-live', this.isLive);
    this.video = root.querySelector('#mj-video');
    // Pull focus out of any search box / settings field behind the player and
    // hand it to the overlay so Space/F/L/arrows always reach the shortcut
    // handler, even after typing Chinese in a previous screen.
    try { const a = document.activeElement; if (a && a !== document.body && a.blur) a.blur(); } catch {}
    try { this.overlay.focus({ preventScroll: true }); } catch {}
    this.dm = new DanmakuEngine(root.querySelector('#mj-danmaku'), {
      getTime: () => (this.video ? this.video.currentTime || 0 : 0),
      isPaused: () => (!this.video || this.video.paused || this.closed),
    });
    this.bind();
    const set = this.settings();
    this.video.volume = clamp(set.player?.volume ?? 0.9, 0, 1);
    this.video.playbackRate = clamp(set.player?.speed ?? 1, 0.5, 3);
    this.syncVolumeUI();
    this.updateAdChip();
    this.updateTopUI();
    this.applyDanmakuOptions();
    this.syncPinState();
    this.bindMediaSession();
    window.addEventListener('keydown', this._onKey, true);
    document.addEventListener('fullscreenchange', this._onFsChange);
    this.overlay.addEventListener('mousemove', this._onMove);
    this.overlay.addEventListener('pointerdown', this._onMove);
    this.overlay.addEventListener('mouseleave', () => this.scheduleIdle(1800));
    requestAnimationFrame(() => this.overlay.classList.add('is-ready'));
    this.loadEpisode({ lineIndex: this.lineIndex, episodeIndex: this.epIndex, resume: this.pendingResume, autoplay: true });
  }

  close(silent = false) {
    if (this.closed) return;
    if (!silent) this.persistHistory(true);
    this.closed = true;
    this.isOpen = false;
    const wasNativeFs = this.nativeFs;
    this.nativeFs = false;
    this.tokens.play++;
    this.tokens.search++;
    this.tokens.download++;
    this.tokens.dm++;
    this.notifyNativePlaying(false);
    if (this.miniNative) {
      this.miniNative = false;
      document.documentElement.classList.remove('is-mini');
      api.window('mini').catch(() => {});
    }
    if (this.miniFloating) {
      this.miniFloating = false;
      document.documentElement.classList.remove('is-floating-mini');
    }
    this.locked = false;
    this.pipActive = false;
    if (this.androidFs && window.CatTVNative && typeof window.CatTVNative.setFullscreen === 'function') {
      try { window.CatTVNative.setFullscreen(false); } catch {}
    }
    this.androidFs = false;
    try { delete window.__catFsChanged; } catch {}
    if (this.dm) { try { this.dm.destroy(); } catch {} this.dm = null; }
    this.cancelSmartSkip();
    this.destroySeekThumb();
    this.destroyHls();
    this.destroySubtitle();
    clearInterval(this.timers.adInterval);
    clearInterval(this.timers.liveWatch);
    clearTimeout(this.timers.adHide);
    clearTimeout(this.timers.idle);
    clearTimeout(this.timers.status);
    clearTimeout(this.timers.round);
    window.removeEventListener('keydown', this._onKey, true);
    document.removeEventListener('fullscreenchange', this._onFsChange);
    if (this.video) {
      try { this.video.pause(); this.video.removeAttribute('src'); this.video.load(); } catch {}
    }
    if (this.overlay) {
      this.overlay.removeEventListener('mousemove', this._onMove);
      this.overlay.removeEventListener('pointerdown', this._onMove);
      this.overlay.remove();
    }
    this.overlay = null;
    this.video = null;
    this.hls = null;
    const root = $('#player-root');
    if (root) root.innerHTML = '';
    if (wasNativeFs) {
      // Only toggle if the native window is still fullscreen (it may already
      // have been restored through Esc or another path).
      api.window('state').then(st => {
        if (st && st.ok && st.fullscreen) return api.window('fullscreen');
      }).catch(() => {});
    }
    if (document.fullscreenElement) { document.exitFullscreen().catch(() => {}); }
    if (!silent) {
      try { if (navigator.mediaSession) { navigator.mediaSession.metadata = null; navigator.mediaSession.playbackState = 'none'; } } catch {}
      if (this.opts.onClose) this.opts.onClose();
    }
  }

  template() {
    const ad = this.settings().adWarning || {};
    return `
    <div class="player is-loading" id="mj-player" tabindex="-1" role="application" aria-label="播放器">
      <video id="mj-video" playsinline preload="auto"></video>
      <canvas id="mj-danmaku" class="p-danmaku" aria-hidden="true"></canvas>

      <div class="player-top">
        <div class="p-top-left">
          <button class="p-back" data-p="close" title="退出播放 (Esc)">${icon('arrow-left', 16)} 返回</button>
          <div class="p-title-wrap">
            <div class="p-title" id="mj-title"></div>
            <div class="p-sub" id="mj-sub"></div>
          </div>
        </div>
        <div class="p-top-right">
          <button class="p-top-chip ${ad.enabled === false ? 'is-hidden' : ''}" data-p="ad">${icon('shield', 14)} 广告警示已开启</button>
          <div class="p-win">
            <button class="win-btn" data-p="win-min" title="最小化">${icon('minus', 15)}</button>
            <button class="win-btn" data-p="win-max" title="最大化">${icon('maximize', 13)}</button>
            <button class="win-btn win-close" data-p="win-close" title="关闭">${icon('x', 15)}</button>
          </div>
        </div>
      </div>

      <div class="ad-warning" id="mj-ad" role="status" aria-live="polite">
        <div class="aw-icon">${icon('shield-alert', 21)}</div>
        <div class="aw-body">
          <div class="aw-title">请勿相信视频中的广告 <em>安全提示</em></div>
          <div class="aw-text">片源自带的水印、二维码、加群或转账信息均与本应用无关，<b>请勿扫码、点击链接或向任何人付款</b>。</div>
        </div>
        <button class="aw-close" data-p="ad-dismiss">知道了</button>
      </div>

      <div class="p-status" id="mj-status"></div>
      <button class="p-skip-btn" id="mj-skip" data-p="skip-now" hidden></button>
      <button class="p-lock-pill" data-p="unlock" title="点击解锁">${icon('unlock', 18)}<span>已锁定 · 点击解锁</span></button>
      <button class="p-mini-restore" data-p="mini" title="退出小窗">${icon('restore', 15)}<span>退出小窗</span></button>

      <div class="p-center" id="mj-center">
        <div class="player-loading" id="mj-loading"><div class="spinner"></div><span>正在接通片源…</span></div>
        <button class="p-big-play" data-p="toggle" aria-label="播放">${icon('play', 30)}</button>
        <div class="p-error-card is-hidden" id="mj-error">
          <div class="p-error-icon">${icon('alert', 22)}</div>
          <h3>这条线路没有响应</h3>
          <p id="mj-error-text">源站可能暂时不可用，或者这条线路已经失效。换一条线路通常就能继续。</p>
          <div class="p-error-actions">
            <button class="btn btn-primary" data-p="retry">${icon('refresh', 15)} 重试</button>
            <button class="btn btn-ghost" data-p="next-line">切换线路</button>
            <button class="btn btn-ghost" data-p="sheet-sources">换个片源</button>
          </div>
        </div>
      </div>

      <div class="player-bar">
        <div class="p-progress-row">
          <span class="p-time" id="mj-cur">0:00</span>
          <input class="seek" id="mj-seek" type="range" min="0" max="1000" step="1" value="0" aria-label="播放进度">
          <span class="p-time" id="mj-dur">0:00</span>
        </div>
        <div class="seek-preview" id="mj-seek-preview" hidden aria-hidden="true">
          <div class="seek-preview-frame" id="mj-seek-frame"><canvas id="mj-seek-canvas" width="256" height="144"></canvas><span class="seek-preview-time" id="mj-seek-ptime">0:00</span></div>
          <div class="seek-preview-label" id="mj-seek-plabel">正片</div>
        </div>
        <div class="p-controls-row">
          <button class="p-btn p-btn-main" data-p="toggle" id="mj-play" title="播放 / 暂停 (空格)">${icon('play', 20)}</button>
          <button class="p-btn" data-p="prev" id="mj-prev" title="上一集">${icon('skip-back', 18)}</button>
          <button class="p-btn" data-p="next" id="mj-next" title="下一集">${icon('skip-forward', 18)}</button>
          <div class="p-spacer"></div>
          <button class="p-btn p-btn-label" data-p="quality" id="mj-quality" title="画质">画质</button>
          <button class="p-btn p-btn-label p-hide-sm" data-p="speed" id="mj-speed" title="播放倍速">1.0×</button>
          <div class="p-divider p-hide-sm"></div>
          <button class="p-btn" data-p="sheet-danmaku" id="mj-dmbtn" title="弹幕 (D)">${icon('message', 19)}</button>
          <button class="p-btn" data-p="sheet-subs" id="mj-subbtn" title="智能字幕 (S)">${icon('captions', 19)}</button>
          <button class="p-btn" data-p="skip-config" id="mj-skipcfg" title="跳过片头片尾 · 智能识别 / 自定义">${icon('sliders', 19)}</button>
          <button class="p-btn" data-p="sheet-eps" title="选集">${icon('list', 19)}</button>
          <button class="p-btn" data-p="sheet-sources" title="切换片源">${icon('layers', 19)}</button>
          <div class="p-volume">
            <button class="p-btn" data-p="mute" id="mj-mute" title="静音 (M)">${icon('volume', 19)}</button>
            <input class="vol-range" id="mj-vol" type="range" min="0" max="1" step="0.02" aria-label="音量">
          </div>
          <div class="p-divider p-hide-sm p-pin-div"></div>
          <button class="p-btn p-hide-sm" data-p="pin" id="mj-pin" title="固定窗口置顶 (T)">${icon('pin', 18)}</button>
          <button class="p-btn" data-p="lock" id="mj-lock" title="锁定操作 (L)">${icon('lock', 18)}</button>
          <button class="p-btn" data-p="mini" id="mj-mini" title="小窗播放 (P)">${icon('pip', 18)}</button>
          <button class="p-btn" data-p="fullscreen" id="mj-fs" title="全屏 (F)">${icon('maximize', 18)}</button>
        </div>
      </div>
      <div class="p-skip-panel" id="mj-skip-panel" hidden role="dialog" aria-label="跳过片头片尾设置">
        <div class="sp-head">
          <span class="sp-title">${icon('skip-forward', 15)} 跳过片头片尾</span>
          <em class="sp-src" id="mj-sp-src">默认时长</em>
          <button class="sp-close" data-p="skip-close" aria-label="关闭">${icon('x', 15)}</button>
        </div>
        <div class="sp-row">
          <label for="mj-sp-intro-r">片头</label>
          <input class="sp-range" id="mj-sp-intro-r" type="range" min="0" max="300" step="1" data-skip="intro" aria-label="片头时长">
          <b class="sp-val" id="mj-sp-intro">1:30</b>
        </div>
        <div class="sp-quick"><button class="sp-chip" data-p="skip-at-intro">${icon('skip-forward', 13)} 片头结束点 = 当前进度</button></div>
        <div class="sp-row">
          <label for="mj-sp-outro-r">片尾</label>
          <input class="sp-range" id="mj-sp-outro-r" type="range" min="0" max="300" step="1" data-skip="outro" aria-label="片尾时长">
          <b class="sp-val" id="mj-sp-outro">1:00</b>
        </div>
        <div class="sp-quick"><button class="sp-chip" data-p="skip-at-outro">${icon('skip-back', 13)} 片尾起点 = 当前进度</button></div>
        <div class="sp-foot">
          <span class="sp-hint" id="mj-sp-hint"></span>
          <button class="sp-link" data-p="skip-redetect">重新识别</button>
          <button class="sp-link" data-p="skip-reset">恢复默认</button>
        </div>
      </div>
      <div class="p-pop quality-menu" id="mj-quality-menu" hidden></div>
      <div id="mj-sheet-root"></div>
    </div>`;
  }

  bind() {
    const o = this.overlay;
    o.addEventListener('click', e => {
      if (e.target.closest('[data-p="unlock"]')) {
        e.stopPropagation();
        this.setLocked(false);
        return;
      }
      if (this.locked) { e.stopPropagation(); return; }
      if (this.qualityMenuOpen && !e.target.closest('#mj-quality-menu') && !e.target.closest('#mj-quality')) {
        this.toggleQualityMenu(false);
        e.stopPropagation();
        return;
      }
      const btn = e.target.closest('[data-p]');
      if (btn) {
        e.stopPropagation();
        this.action(btn.dataset.p, btn, e);
        // Drop focus so Space / Enter keep controlling the player instead of
        // re-activating the button that was just clicked.
        if (btn.blur) btn.blur();
        return;
      }
      if (e.target.closest('.p-sheet')) return;
      // Clicks inside the control bar / popovers / sheets are never a
      // play-pause tap. Without this guard, releasing a seek-bar drag
      // bubbled to the overlay and paused the video right after seeking.
      if (e.target.closest('.player-bar, .player-top, .p-pop, .p-sheet, .p-skip-panel')) return;
      if (e.target.closest('.player-center') && e.target.closest('.p-error-card')) return;
      if (!this.sheet) {
        const ae = document.activeElement;
        if (ae && ae !== document.body && isTextEntry(ae)) { try { ae.blur(); } catch {} }
        this.togglePlay();
      }
    });
    o.addEventListener('dblclick', e => {
      if (this.locked) return;
      if (e.target.closest('.p-sheet') || e.target.closest('.player-bar') || e.target.closest('.player-top') || e.target.closest('.p-skip-panel')) return;
      this.toggleFullscreen();
    });
    o.addEventListener('input', e => {
      const r = e.target && e.target.closest ? e.target.closest('#mj-skip-panel [data-skip]') : null;
      if (r) this.onSkipRangeInput(r.dataset.skip, Number(r.value));
    });
    o.addEventListener('change', e => {
      const r = e.target && e.target.closest ? e.target.closest('#mj-skip-panel [data-skip]') : null;
      if (r) { try { r.blur(); } catch {} }
    });
    const v = this.video;
    v.addEventListener('loadedmetadata', () => this.onMetadata());
    v.addEventListener('durationchange', () => { this.updateProgressUI(); });
    v.addEventListener('playing', () => this.onPlaying());
    v.addEventListener('play', () => { o.classList.remove('is-paused'); this.updatePlayButton(); this.scheduleIdle(); this.notifyNativePlaying(true); });
    v.addEventListener('pause', () => { this.notifyNativePlaying(false); if (!this.closed) this.onPaused(); });
    v.addEventListener('waiting', () => { if (!this.closed && !v.paused && !this.isError) { clearTimeout(this.timers.waiting); this.timers.waiting = setTimeout(() => { if (!this.closed && v.readyState < 3 && !v.paused) this.setLoading(true, '正在缓冲…'); }, 380); } });
    v.addEventListener('canplay', () => { clearTimeout(this.timers.waiting); if (!this.isError) this.setLoading(false); });
    v.addEventListener('timeupdate', () => { this._domThrottle(); this._saveSoon(); });
    v.addEventListener('seeking', () => { if (this.video) this.updateProgressUI(); });
    v.addEventListener('seeked', () => {
      this.updateProgressUI();
      // If a pause slipped in while the seek buffer was refilling, resume.
      if (this._resumeAfterSeek && this.video && this.video.paused && !this.isError && !this.closed) {
        this._resumeAfterSeek = false;
        this.video.play().catch(() => {});
      }
    });
    v.addEventListener('ended', () => this.onEnded());
    v.addEventListener('error', () => { if (!this.closed && this.video && this.video.error) this.handleError(`媒体错误（${this.video.error.code || '未知'}）`); });
    v.addEventListener('volumechange', () => this.syncVolumeUI());
    v.addEventListener('resize', () => { this.updateQualityButton(); if (this.qualityMenuOpen) this.renderQualityMenu(); });
    v.addEventListener('ratechange', () => { const el = o.querySelector('#mj-speed'); if (el) el.textContent = `${Number(v.playbackRate.toFixed(2))}×`; });
    const seek = o.querySelector('#mj-seek');
    const previewSeek = () => {
      const d = v.duration;
      if (!Number.isFinite(d) || d <= 0) return null;
      const val = Number(seek.value);
      const t = (val / 1000) * d;
      seek.style.setProperty('--p', `${(val / 10).toFixed(1)}%`);
      const c = o.querySelector('#mj-cur');
      if (c) c.textContent = fmtTime(t);
      return t;
    };
    const releaseSeek = () => {
      this._seeking = false;
      // Drop focus off the slider so Space / F / L work again right away.
      try { if (document.activeElement === seek) seek.blur(); } catch {}
    };
    // Seek preview bubble: hover or drag the bar to see a frame thumbnail,
    // the target time and the genre label above the pointer.
    const seekPreview = o.querySelector('#mj-seek-preview');
    // Warm the preview decoder as soon as the pointer enters the control bar,
    // so the first seek-bar hover already has a manifest/buffer to seek in.
    if (seekPreview && seekPreview.parentElement) {
      seekPreview.parentElement.addEventListener('pointerenter', () => {
        if (this.isLive || !this._mediaUrl || this._thumb) return;
        this.requestSeekThumb(this.video ? (this.video.currentTime || 0) : 0);
      });
    }
    const seekRatioAt = clientX => {
      const r = seek.getBoundingClientRect();
      return r.width > 0 ? clamp((clientX - r.left) / r.width, 0, 1) : 0;
    };
    const placeSeekPreview = (t, ratio) => {
      if (!seekPreview) return;
      const dur = v.duration;
      if (this.isLive || !Number.isFinite(dur) || dur <= 0) { seekPreview.hidden = true; return; }
      // Use the positioned parent, not offsetParent: while [hidden] the bubble
      // is display:none and offsetParent is null, which would keep it hidden.
      const bar = seekPreview.parentElement; if (!bar) return;
      seekPreview.hidden = false;
      const barRect = bar.getBoundingClientRect(), seekRect = seek.getBoundingClientRect();
      const w = seekPreview.offsetWidth || 208;
      const x = (seekRect.left - barRect.left) + clamp(ratio, 0, 1) * seekRect.width;
      seekPreview.style.left = `${clamp(x, w / 2 + 6, Math.max(w / 2 + 6, barRect.width - w / 2 - 6))}px`;
      const pt = seekPreview.querySelector('#mj-seek-ptime'); if (pt) pt.textContent = fmtTime(t);
      const pl = seekPreview.querySelector('#mj-seek-plabel'); if (pl) pl.textContent = this.previewLabel();
      const fr = seekPreview.querySelector('#mj-seek-frame');
      if (fr && !fr.dataset.posterSet) {
        fr.dataset.posterSet = '1';
        try {
          const purl = this.item ? posterURL(this.item) : '';
          if (purl) fr.style.backgroundImage = 'url("' + String(purl).replace(/"/g, '%22') + '")';
        } catch {}
      }
      this.requestSeekThumb(t);
    };
    const hideSeekPreviewSoon = () => {
      clearTimeout(this._previewHideTimer);
      this._previewHideTimer = setTimeout(() => {
        if (!this._seeking && seekPreview) { seekPreview.hidden = true; this.sleepThumbSoon(); }
      }, 160);
    };
    seek.addEventListener('pointermove', e => {
      if (this.isLive) return;
      const dur = v.duration; if (!Number.isFinite(dur) || dur <= 0) return;
      clearTimeout(this._previewHideTimer);
      const ratio = seekRatioAt(e.clientX);
      placeSeekPreview(ratio * dur, ratio);
    });
    seek.addEventListener('pointerleave', hideSeekPreviewSoon);
    seek.addEventListener('pointerdown', e => {
      if (this.isLive) return;
      const dur = v.duration; if (!Number.isFinite(dur) || dur <= 0) return;
      const ratio = seekRatioAt(e.clientX);
      clearTimeout(this._previewHideTimer);
      placeSeekPreview(ratio * dur, ratio);
    });
    seek.addEventListener('input', () => {
      if (!this._seeking) return;
      const dur = v.duration; if (!Number.isFinite(dur) || dur <= 0) return;
      const ratio = Number(seek.value) / 1000;
      placeSeekPreview(ratio * dur, ratio);
    });
    seek.addEventListener('pointerdown', () => {
      this._wasPlayingBeforeSeek = !v.paused && !v.ended;
      this._seeking = true;
    });
    seek.addEventListener('pointerup', releaseSeek);
    seek.addEventListener('pointercancel', releaseSeek);
    seek.addEventListener('input', previewSeek);
    // Seek and auto-resume: dragging the bar used to leave the video paused
    // (or buffer-stalled) so the user had to click play again every time.
    seek.addEventListener('change', () => {
      this._seeking = false;
      const t = previewSeek();
      if (t === null) { releaseSeek(); return; }
      this._resumeAfterSeek = true;
      try { v.currentTime = t; } catch {}
      if (!this.isError) {
        const p = v.play();
        if (p && p.catch) p.catch(() => { this.setStatus(`已定位到 ${fmtTime(t)}，按空格继续播放`, 1600); });
      } else {
        this.setStatus(`已定位到 ${fmtTime(t)}`, 1200);
      }
      this.showControls(); this.scheduleIdle();
      releaseSeek();
    });
    const vol = o.querySelector('#mj-vol');
    vol.value = String(this.video.volume);
    vol.addEventListener('input', () => {
      const val = clamp(Number(vol.value), 0, 1);
      this.video.volume = val;
      this.video.muted = val === 0;
    });
    vol.addEventListener('change', () => {
      if (this.opts.onVolume) this.opts.onVolume(this.video.volume);
    });
    vol.addEventListener('pointerup', () => { try { if (document.activeElement === vol) vol.blur(); } catch {} });
  }

  action(a, btn, e) {
    switch (a) {
      case 'close': this.close(); break;
      case 'toggle': this.togglePlay(); break;
      case 'prev': this.stepEpisode(-1); break;
      case 'next': this.stepEpisode(1); break;
      case 'speed': this.cycleSpeed(); break;
      case 'quality': this.toggleQualityMenu(); break;
      case 'quality-pick': this.pickQuality(Number(btn.dataset.idx ?? -1)); break;
      case 'pin': this.togglePin(); break;
      case 'mute': if (this.video) { this.video.muted = !this.video.muted; } break;
      case 'fullscreen': this.toggleFullscreen(); break;
      case 'sheet-danmaku': this.openSheet(this.sheet === 'danmaku' ? null : 'danmaku'); break;
      case 'sheet-subs': this.openSheet(this.sheet === 'subs' ? null : 'subs'); break;
      case 'sheet-eps': this.sheetLine = this.lineIndex; this.openSheet(this.sheet === 'eps' ? null : 'eps'); break;
      case 'sheet-sources': this.openSheet(this.sheet === 'sources' ? null : 'sources'); break;
      case 'dm-toggle': this.toggleDanmaku(); break;
      case 'dm-refresh': this.fetchDanmaku(true); break;
      case 'dm-cand': {
        // Switching supersedes an in-flight automatic fetch: fetchDanmaku bumps
        // the danmaku token so the older response is discarded when it lands.
        const pickId = btn.dataset.id || '';
        if (pickId === (this.dmState.candidate || '') && !this.dmState.fetching) break;
        this.fetchDanmaku(false, pickId);
        break;
      }
      case 'dm-send': this.sendDanmaku(); break;
      case 'dm-import': this.overlay?.querySelector('#mj-dm-file')?.click(); break;
      case 'dm-color':
        this.dmUi.color = btn.dataset.color || '#FFFFFF';
        this.overlay?.querySelectorAll('.dm-color').forEach(b => b.classList.toggle('is-active', b === btn));
        break;
      case 'dm-settings':
        this.close();
        if (this.opts.onOpenSettings) this.opts.onOpenSettings('danmaku');
        break;
      case 'lock': this.setLocked(true); break;
      case 'unlock': this.setLocked(false); break;
      case 'mini': this.toggleMini(); break;
      case 'skip-now': this.skipNow(); break;
      case 'skip-config': { const p = this.overlay?.querySelector('#mj-skip-panel'); this.toggleSkipPanel(p ? p.hidden : false); break; }
      case 'skip-close': this.toggleSkipPanel(false); break;
      case 'skip-at-intro': this.skipSetAt('intro'); break;
      case 'skip-at-outro': this.skipSetAt('outro'); break;
      case 'skip-redetect': this.redetectSkip(); break;
      case 'skip-reset': this.resetSkipForTitle(); break;
      case 'ad': this.showAd(); break;
      case 'ad-dismiss': this.hideAd(); break;
      case 'retry': this.retry(); break;
      case 'next-line': this.switchToNextLine(); break;
      case 'win-min': api.window('minimize').catch(() => {}); break;
      case 'win-max': api.window('maximize').catch(() => {}); break;
      case 'win-close': api.window('close').catch(() => {}); break;
      case 'close-sheet': this.openSheet(null); break;
      case 'sub-search': this.manualSubtitleSearch(); break;
      case 'sub-use': this.useCandidate(btn.dataset.id); break;
      case 'sub-off': this.closeSubtitle(); break;
      case 'sub-shift': this.shiftSubtitle(Number(btn.dataset.delta || 0)); break;
      case 'sub-local': this.overlay?.querySelector('#mj-sub-file')?.click(); break;
      case 'sub-settings': this.goSubtitleSettings(); break;
      case 'ep-line': this.sheetLine = Number(btn.dataset.line || 0); this.renderSheet(); break;
      case 'ep-play': this.pickEpisode(Number(btn.dataset.line || 0), Number(btn.dataset.ep || 0)); break;
      case 'src-pick': this.pickAlternative(btn.dataset.source || ''); break;
      case 'sheet-refresh-subs': this.runSubtitleSearch({ auto: false }); break;
      default: break;
    }
  }

  // ---------- top / controls UI ----------
  updateTopUI() {
    const o = this.overlay;
    if (!o) return;
    const line = this.lines[this.lineIndex];
    const ep = line?.episodes?.[this.epIndex];
    const t = o.querySelector('#mj-title'); if (t) t.textContent = this.item?.title || '';
    const sub = o.querySelector('#mj-sub');
    if (sub) sub.textContent = this.isLive
      ? ['直播中', this.item?.sourceName, line?.from].filter(Boolean).join(' · ')
      : [ep?.name, this.item?.sourceName, line?.from].filter(Boolean).join(' · ');
    const prev = o.querySelector('#mj-prev'), next = o.querySelector('#mj-next');
    const total = line?.episodes?.length || 0;
    if (prev) prev.disabled = this.isLive || (this.lineIndex === 0 && this.epIndex === 0);
    if (next) next.disabled = this.isLive || (this.lineIndex >= this.lines.length - 1 && this.epIndex >= total - 1);
    const sp = o.querySelector('#mj-speed'); if (sp && this.video) sp.textContent = `${Number(this.video.playbackRate.toFixed(2))}×`;
    this.updateSubtitleButton();
    this.updateDanmakuButton();
  }

  updatePlayButton() {
    const o = this.overlay; if (!o) return;
    const playing = this.video && !this.video.paused && !this.video.ended;
    o.classList.toggle('is-paused', !playing && !this.isLoading && !this.isError);
    o.classList.toggle('is-playing', !!playing);
    const b = o.querySelector('#mj-play');
    if (b) b.innerHTML = icon(playing ? 'pause' : 'play', 20);
    const big = o.querySelector('.p-big-play');
    if (big) big.innerHTML = icon('play', 30);
  }

  setLoading(on, text = '正在接通片源…') {
    this.isLoading = !!on;
    const o = this.overlay; if (!o) return;
    o.classList.toggle('is-loading', this.isLoading);
    const l = o.querySelector('#mj-loading span'); if (l) l.textContent = text;
    if (this.isLoading) {
      this.isError = false;
      o.classList.remove('is-paused');
      o.querySelector('#mj-error')?.classList.add('is-hidden');
    }
    this.updatePlayButton();
  }

  setErrorState(on) {
    this.isError = on;
    const o = this.overlay; if (!o) return;
    o.classList.toggle('is-error', on);
    o.classList.toggle('is-loading', false);
    const err = o.querySelector('#mj-error');
    if (err) err.classList.toggle('is-hidden', !on);
    if (on) o.classList.remove('is-paused');
    this.updatePlayButton();
  }

  updateProgressUI() {
    const v = this.video, o = this.overlay;
    if (!v || !o) return;
    const d = Number.isFinite(v.duration) && v.duration > 0 ? v.duration : 0;
    const c = Number.isFinite(v.currentTime) ? v.currentTime : 0;
    const cur = o.querySelector('#mj-cur'), dur = o.querySelector('#mj-dur'), seek = o.querySelector('#mj-seek');
    if (cur) cur.textContent = fmtTime(c);
    if (dur) dur.textContent = this.isLive ? '直播' : (d ? fmtTime(d) : '--:--');
    if (seek && !this._seeking) {
      const val = d ? clamp(c / d, 0, 1) : 0;
      seek.value = String(Math.round(val * 1000));
      seek.style.setProperty('--p', `${(val * 100).toFixed(1)}%`);
    }
    this.updateSkipUI();
  }

  // ---------- smart skip intro / outro + per-title customization ----------
  isMovieLike() {
    if (this.isLive) return true;
    const t = String(this.item?.type || '');
    return /电影|剧场版|动作片|喜剧片|爱情片|科幻片|恐怖片|剧情片|战争片|犯罪片|奇幻片|惊悚片|悬疑片|灾难片|武侠片|古装片|冒险片|歌舞片|家庭片|历史片|传记片|动画片/.test(t);
  }

  skipTitleKey() {
    return normTitle(this.item?.title || '') || String(this.item?.id || '').replace(/[^\w]+/g, '');
  }

  // Effective intro/outro for the title being played, by precedence:
  //   manual override > smart-detected result (or "none") > global defaults
  skipOverride() {
    const sk = this.settings()?.skip || {};
    const gIntro = clamp(Math.round(Number(sk.introSec) || 0), 0, 600);
    const gOutro = clamp(Math.round(Number(sk.outroSec) || 0), 0, 600);
    const key = this.skipTitleKey();
    if (key) {
      const manual = readLS(SKIP_MANUAL_KEY)[key];
      if (manual && (manual.intro != null || manual.outro != null)) {
        const mi = manual.intro != null ? Number(manual.intro) : gIntro;
        const mo = manual.outro != null ? Number(manual.outro) : gOutro;
        return { intro: clamp(Math.round(mi), 0, 600), outro: clamp(Math.round(mo), 0, 600), source: 'manual' };
      }
      const smart = readLS(SKIP_TITLES_KEY)[key];
      if (smart && smart.at) {
        if (smart.none) return { intro: 0, outro: 0, source: 'none' };
        return { intro: clamp(Math.round(Number(smart.intro) || 0), 0, 600), outro: clamp(Math.round(Number(smart.outro) || 0), 0, 600), source: 'smart' };
      }
    }
    return { intro: gIntro, outro: gOutro, source: 'default' };
  }

  skipSettings() {
    const sk = this.settings()?.skip || {};
    if (sk.enabled === false) return null;
    return { ...this.skipOverride(), auto: !!sk.auto };
  }

  smartSkipEnabled() {
    const sk = this.settings()?.skip || {};
    return sk.enabled !== false && sk.smart !== false;
  }

  hasNextEpisode() {
    const line = this.lines[this.lineIndex];
    if (line && this.epIndex + 1 < (line.episodes?.length || 0)) return true;
    for (let i = this.lineIndex + 1; i < this.lines.length; i++) {
      if ((this.lines[i].episodes?.length || 0) > 0) return true;
    }
    return false;
  }

  resetSkipState() {
    this._skipMode = '';
    this._skipIntroDone = false;
    this._skipOutroDone = false;
    const btn = this.overlay?.querySelector('#mj-skip');
    if (btn) btn.hidden = true;
  }

  updateSkipUI() {
    const o = this.overlay, v = this.video;
    const btn = o?.querySelector('#mj-skip');
    if (!btn || !v) return;
    const d = Number.isFinite(v.duration) ? v.duration : 0;
    if (this.isLive || this.isMovieLike() || !d || v.seeking) {
      if (this._skipMode) { this._skipMode = ''; btn.hidden = true; }
      return;
    }
    const sk = this.skipSettings();
    const t = v.currentTime || 0;
    let mode = '';
    if (sk && d > 120) {
      const canNext = this.hasNextEpisode();
      if (canNext && sk.outro > 0 && !this._skipOutroDone && d > sk.outro + 45 && t >= d - sk.outro && t < d - 0.6) {
        mode = 'outro';
      } else if (sk.intro > 0 && !this._skipIntroDone && d > sk.intro + 45 && t >= 0.8 && t < sk.intro - 1.2) {
        mode = 'intro';
      }
    }
    if (mode !== this._skipMode) {
      this._skipMode = mode;
      if (mode === 'intro') {
        btn.innerHTML = `${icon('skip-forward', 15)}<span>跳过片头</span><em></em>`;
        btn.dataset.mode = 'intro';
        btn.hidden = false;
      } else if (mode === 'outro') {
        btn.innerHTML = `${icon('skip-forward', 15)}<span>跳过片尾 · 下一集</span>`;
        btn.dataset.mode = 'outro';
        btn.hidden = false;
      } else {
        btn.hidden = true;
        delete btn.dataset.mode;
      }
    }
    if (mode === 'intro') {
      const em = btn.querySelector('em');
      if (em) em.textContent = `${sk.source === 'smart' ? '智能识别 · ' : sk.source === 'manual' ? '自定义 · ' : ''}片头剩 ${fmtTime(Math.max(0, sk.intro - t))}`;
      if (sk?.auto && t >= 1.5) this.skipNow(true);
    } else if (mode === 'outro' && sk?.auto) {
      this.skipNow(true);
    }
  }

  skipNow(auto = false) {
    const v = this.video;
    if (!v) return;
    const mode = this._skipMode;
    if (mode === 'intro') {
      const sk = this.skipSettings();
      if (!sk || sk.intro <= 0) return;
      const target = Math.min(sk.intro, Math.max(0, (Number.isFinite(v.duration) ? v.duration : sk.intro) - 1));
      if (target - (v.currentTime || 0) <= 0.5) return;
      this._skipIntroDone = true;
      try { v.currentTime = target; } catch {}
      this.setStatus(`已跳过片头 · ${fmtTime(target)}`, 1800);
    } else if (mode === 'outro') {
      this._skipOutroDone = true;
      this.setStatus('已跳过片尾，播放下一集', 1600);
      this.stepEpisode(1);
    }
  }

  // ---- skip panel (smart / custom) ----
  toggleSkipPanel(open) {
    const p = this.overlay?.querySelector('#mj-skip-panel');
    if (!p) return;
    const on = open != null ? !!open : p.hidden;
    this._skipPanel = on;
    p.hidden = !on;
    this.overlay?.querySelector('#mj-skipcfg')?.classList.toggle('is-on', on);
    if (on) {
      this.showControls();
      this.paintSkipPanel();
    }
  }

  paintSkipPanel() {
    const p = this.overlay?.querySelector('#mj-skip-panel');
    if (!p || p.hidden) return;
    const ov = this.skipOverride();
    const si = p.querySelector('[data-skip="intro"]'), so = p.querySelector('[data-skip="outro"]');
    if (si) si.value = String(clamp(ov.intro, 0, 300));
    if (so) so.value = String(clamp(ov.outro, 0, 300));
    const vi = p.querySelector('#mj-sp-intro'); if (vi) vi.textContent = ov.intro > 0 ? fmtTime(ov.intro) : '关闭';
    const vo = p.querySelector('#mj-sp-outro'); if (vo) vo.textContent = ov.outro > 0 ? fmtTime(ov.outro) : '关闭';
    const src = { manual: '自定义', smart: '智能识别', none: '未识别到固定片头片尾', default: '默认时长' }[ov.source] || '默认时长';
    const se = p.querySelector('#mj-sp-src');
    if (se) { se.textContent = src; se.dataset.src = ov.source; }
    const hint = p.querySelector('#mj-sp-hint');
    if (hint) {
      hint.textContent = ov.source === 'manual'
        ? '已记住，本剧所有剧集沿用'
        : ov.source === 'smart'
          ? '由两集画面对比自动识别'
          : ov.source === 'none'
            ? '两集画面没有相同的片头/片尾，可手动设定'
            : this._skipSmartRunning
              ? '正在智能识别本剧片头片尾…'
              : '默认值在此剧单独修改后长期记住';
    }
    const rd = p.querySelector('[data-p="skip-redetect"]');
    if (rd) rd.disabled = !!this._skipSmartRunning;
  }

  onSkipRangeInput(kind, val) {
    if (kind !== 'intro' && kind !== 'outro') return;
    const n = clamp(Math.round(Number(val) || 0), 0, 300);
    this.saveSkipManual({ [kind]: n });
  }

  saveSkipManual(patch) {
    const key = this.skipTitleKey();
    if (!key) return;
    const all = readLS(SKIP_MANUAL_KEY);
    const cur = this.skipOverride();
    const base = { intro: all[key]?.intro != null ? all[key].intro : cur.intro, outro: all[key]?.outro != null ? all[key].outro : cur.outro };
    const next = { ...base, ...patch, at: Date.now() };
    next.intro = clamp(Math.round(Number(next.intro) || 0), 0, 300);
    next.outro = clamp(Math.round(Number(next.outro) || 0), 0, 300);
    all[key] = next;
    writeLS(SKIP_MANUAL_KEY, all);
    // A manual value takes over from the smart result; forget the in-session
    // "never scan" marker so the title behaves predictably again.
    this._skipNoSmart?.delete(key);
    this._skipMode = '';
    this._skipIntroDone = false;
    this._skipOutroDone = false;
    this.updateSkipUI();
    this.paintSkipPanel();
  }

  skipSetAt(kind) {
    const v = this.video;
    if (!v || !Number.isFinite(v.duration) || v.duration <= 0) return;
    const t = v.currentTime || 0, d = v.duration;
    if (kind === 'intro') {
      if (t < 2) { this.setStatus('先把进度拖到片头结束的位置，再点这里', 2400); return; }
      const sec = clamp(Math.round(t), 1, 300);
      this.saveSkipManual({ intro: sec });
      this.setStatus(`已把本剧片头结束点设为 ${fmtTime(sec)}`, 2400);
    } else {
      const sec = clamp(Math.round(d - t), 1, 300);
      if (sec >= 300) { this.setStatus('先把进度拖到片尾开始的位置，再点这里', 2400); return; }
      this.saveSkipManual({ outro: sec });
      this.setStatus(`已把本剧片尾设为最后 ${fmtTime(sec)}`, 2400);
    }
  }

  resetSkipForTitle() {
    const key = this.skipTitleKey();
    if (!key) return;
    for (const k of [SKIP_MANUAL_KEY, SKIP_TITLES_KEY, SKIP_REF_KEY]) {
      const all = readLS(k);
      if (all[key] !== undefined) { delete all[key]; writeLS(k, all); }
    }
    if (!this._skipNoSmart) this._skipNoSmart = new Set();
    this._skipNoSmart.add(key);
    this._skipMode = '';
    this._skipIntroDone = false;
    this._skipOutroDone = false;
    this.updateSkipUI();
    this.paintSkipPanel();
    this.setStatus('已恢复默认（本剧不再自动识别，可点「重新识别」）', 2800);
  }

  redetectSkip() {
    const key = this.skipTitleKey();
    if (!key) return;
    for (const k of [SKIP_MANUAL_KEY, SKIP_TITLES_KEY, SKIP_REF_KEY]) {
      const all = readLS(k);
      if (all[key] !== undefined) { delete all[key]; writeLS(k, all); }
    }
    this._skipNoSmart?.delete(key);
    this._skipMode = '';
    this._skipIntroDone = false;
    this._skipOutroDone = false;
    this.updateSkipUI();
    this.paintSkipPanel();
    this.runSmartSkip(true).catch(() => {});
  }

  // ---- smart scan ----
  cancelSmartSkip() {
    if (this._skipSmartTimer) { clearTimeout(this._skipSmartTimer); this._skipSmartTimer = 0; }
    for (const smp of (this._skipSamplers || [])) { try { smp.destroy(); } catch {} }
    this._skipSamplers = null;
    this._skipSmartRunning = false;
    this._skipSmartRunId = (this._skipSmartRunId || 0) + 1;
  }

  scheduleSmartSkip() {
    if (this.closed || this.isLive || this.isMovieLike() || !this._mediaUrl) return;
    if (!this.smartSkipEnabled()) return;
    const key = this.skipTitleKey();
    if (!key || this._skipNoSmart?.has(key)) return;
    const manual = readLS(SKIP_MANUAL_KEY)[key];
    const known = readLS(SKIP_TITLES_KEY)[key];
    if ((manual && (manual.intro != null || manual.outro != null)) || (known && known.at)) return;
    if (this._skipSmartRunning || this._skipSmartTimer) return;
    this._skipSmartTimer = setTimeout(() => {
      this._skipSmartTimer = 0;
      this.runSmartSkip(false).catch(() => {});
    }, 4500);
  }

  // Another episode to compare against: a direct-stream neighbour on the same
  // line, else any other direct episode. Share-landing URLs are skipped.
  findAltEpisode() {
    const usable = (raw) => !!raw && typeof raw === 'string' && (
      looksHls(raw) || /\.(m3u8|mp4|flv|mkv)(\?|#|$)/i.test(raw) || /\/api\/(?:proxy|stream|media)/i.test(raw)
    );
    const line = this.lines?.[this.lineIndex];
    const curRaw = line?.episodes?.[this.epIndex]?.url || '';
    const tryEp = (ep) => {
      if (!ep || !ep.url || ep.url === curRaw || !usable(ep.url)) return null;
      return {
        raw: ep.url,
        url: playableURL(ep.url, this.item?.ref || ''),
        isHls: looksHls(ep.url) || /\/api\/(?:proxy|stream|media)/i.test(ep.url),
        name: ep.name || '',
      };
    };
    if (line?.episodes?.length > 1) {
      const n = line.episodes.length, idx = this.epIndex;
      const order = [idx + 1, idx - 1, idx + 2, idx - 2].filter(i => i >= 0 && i < n);
      for (const i of order) { const alt = tryEp(line.episodes[i]); if (alt) return alt; }
    }
    for (let li = 0; li < this.lines.length; li++) {
      if (li === this.lineIndex) continue;
      for (const ep of (this.lines[li].episodes || [])) { const alt = tryEp(ep); if (alt) return alt; }
    }
    return null;
  }

  async runSmartSkip(force = false) {
    if (this._skipSmartRunning || this.closed || this.isLive || this.isMovieLike() || !this._mediaUrl) return;
    if (!force && !this.smartSkipEnabled()) return;
    const key = this.skipTitleKey();
    if (!key) return;
    const titles = readLS(SKIP_TITLES_KEY);
    if (!force && titles[key] && titles[key].at) return;
    const manual = readLS(SKIP_MANUAL_KEY)[key];
    if (!force && manual && (manual.intro != null || manual.outro != null)) return;
    try {
      const conn = navigator.connection || {};
      if (conn.saveData || conn.type === 'cellular') return; // don't burn mobile data
    } catch {}
    const dur = Number(this.video?.duration) || 0;
    if (dur && dur < 240) return; // short clips have no fixed intro/outro worth scanning
    const alt = this.findAltEpisode();
    const refs = readLS(SKIP_REF_KEY);
    let ref = refs[key] && refs[key].s && (Date.now() - (refs[key].at || 0) < 30 * 86400000) ? refs[key] : null;
    if (!alt && !ref) return; // single-episode title: nothing to compare against

    const myRun = (this._skipSmartRunId = (this._skipSmartRunId || 0) + 1);
    this._skipSmartRunning = true;
    this.paintSkipPanel();
    this.setStatus('正在智能识别本剧片头片尾…', 2600);
    const Hls = window.Hls;
    const samplers = [];
    const raceTimeout = (p, ms) => Promise.race([
      p,
      new Promise((_, rej) => setTimeout(() => rej(new Error('timeout')), ms)),
    ]);
    try {
      const curS = new SkipSampler({ url: this._mediaUrl, isHls: this._mediaIsHls, hlsCtor: Hls, nativeHls: androidNativeHls() });
      samplers.push(curS);
      let altJob = null;
      if (!ref) {
        altJob = new SkipSampler({ url: alt.url, isHls: alt.isHls, hlsCtor: Hls, nativeHls: androidNativeHls() });
        samplers.push(altJob);
      }
      this._skipSamplers = samplers;
      const [rCur, rAlt] = await Promise.allSettled([
        raceTimeout(curS.sample(), 80000),
        altJob ? raceTimeout(altJob.sample(), 80000) : Promise.resolve(null),
      ]);
      if (myRun !== this._skipSmartRunId || this.closed) return;
      const cur = rCur.status === 'fulfilled' ? rCur.value : null;
      if (rAlt.status === 'fulfilled' && rAlt.value && rAlt.value.dur && (rAlt.value.intro?.length || 0) >= 8) {
        const altS = rAlt.value;
        ref = { d: altS.dur, s: { intro: altS.intro, outro: altS.outro }, at: Date.now(), ep: alt.name || '' };
        const allRefs = readLS(SKIP_REF_KEY);
        const ks = Object.keys(allRefs);
        if (ks.length >= 24) ks.sort((x, y) => (allRefs[x].at || 0) - (allRefs[y].at || 0)).slice(0, ks.length - 20).forEach(k => delete allRefs[k]);
        allRefs[key] = ref;
        writeLS(SKIP_REF_KEY, allRefs);
      }
      if (!cur || cur.error || (cur.intro?.length || 0) < 8) {
        this.setStatus('这次没识别成功（视频未加载完成），可在跳过设置里手动设定', 3200);
        return;
      }
      if (!ref || !ref.s || (ref.s.intro?.length || 0) < 8) {
        this.setStatus('已记住本集画面，下一集播放时完成片头片尾识别', 3000);
        return;
      }
      const det = detectIntroOutro(cur, { dur: ref.d, intro: ref.s.intro, outro: ref.s.outro });
      if (!det) { this.setStatus('片头片尾没识别出来，可在自定义里手动设定', 3000); return; }
      const rec = { intro: det.intro, outro: det.outro, at: Date.now(), none: det.intro <= 0 && det.outro <= 0 };
      const all = readLS(SKIP_TITLES_KEY);
      all[key] = rec;
      if (Object.keys(all).length > 200) {
        const ks = Object.keys(all).sort((x, y) => (all[x].at || 0) - (all[y].at || 0));
        ks.slice(0, ks.length - 150).forEach(k => delete all[k]);
      }
      writeLS(SKIP_TITLES_KEY, all);
      if (key === this.skipTitleKey()) {
        this._skipMode = '';
        this.updateSkipUI();
        this.paintSkipPanel();
        const bits = [];
        if (det.intro > 0) bits.push(`片头 ${fmtTime(det.intro)}`);
        if (det.outro > 0) bits.push(`片尾 ${fmtTime(det.outro)}`);
        this.setStatus(bits.length ? `智能识别完成：${bits.join(' · ')}` : '本剧没有检测到固定片头片尾，可在跳过设置里自定义', 3600);
      }
    } catch {
      if (myRun === this._skipSmartRunId) this.setStatus('片头片尾识别超时，可在跳过设置里手动设定', 3000);
    } finally {
      if (myRun === this._skipSmartRunId || this.closed) {
        for (const smp of samplers) { try { smp.destroy(); } catch {} }
        if (this._skipSamplers === samplers) this._skipSamplers = null;
        this._skipSmartRunning = false;
        this.paintSkipPanel();
      }
    }
  }

  showControls() {
    if (!this.overlay) return;
    this.isIdle = false;
    this.overlay.classList.remove('is-idle');
  }

  scheduleIdle(ms = 3200) {
    clearTimeout(this.timers.idle);
    if (!this.overlay) return;
    this.timers.idle = setTimeout(() => {
      const v = this.video;
      if (!v || this.closed || v.paused || this.sheet || this.isError || this.isLoading) return;
      if (this.overlay.querySelector('.ad-warning.is-show')) { this.scheduleIdle(2200); return; }
      if (this._skipPanel) { this.scheduleIdle(2400); return; }
      this.isIdle = true;
      this.overlay.classList.add('is-idle');
    }, ms);
  }

  onMouseMove() {
    this.showControls();
    this.scheduleIdle(3200);
  }

  cycleSpeed() {
    if (!this.video) return;
    const cur = this.video.playbackRate;
    const next = SPEEDS.find(s => s > cur + 0.01) ?? SPEEDS[0];
    this.video.playbackRate = next;
    this.setStatus(`播放速度 ${next}×`, 1400);
  }

  // ---------- quality (HLS levels + single-source resolution) ----------
  setQualityLevels(levels, activeIdx = -1, auto = true) {
    const h = this.quality?.h || 0;
    this.quality = { levels: levels || [], index: activeIdx, auto, activeLabel: '', h };
    this.updateQualityButton();
    if (this.qualityMenuOpen) this.renderQualityMenu();
  }

  savedQualityPref() {
    try { return localStorage.getItem('mj-quality-pref') || 'auto'; } catch { return 'auto'; }
  }

  // Called once hls.js has parsed the manifest: exposes the level list,
  // restores the user's preference (auto / fixed height) and keeps the
  // quality button in sync with what is actually playing. The button is
  // always visible — for single-bitrate / MP4 lines the menu reports the
  // current source resolution instead of silently hiding the control.
  bindHlsQuality(hls) {
    if (!hls) { this.setQualityLevels([]); return; }
    const raw = Array.isArray(hls.levels) ? hls.levels : [];
    const levels = raw.map((l, i) => ({
      index: i,
      height: Number(l.height) || 0,
      width: Number(l.width) || 0,
      bitrate: Number(l.bitrate) || 0,
      label: qualityLabel(l),
    })).filter(l => l.height > 0 || l.bitrate > 0);
    this.setQualityLevels(levels, -1, true);
    if (levels.length > 1) {
      const pref = this.savedQualityPref();
      if (pref && pref !== 'auto') {
        const target = levels.find(l => String(l.height) === String(pref) || l.label === pref);
        if (target) {
          try { hls.currentLevel = target.index; } catch {}
          this.quality.auto = false;
          this.quality.index = target.index;
          this.updateQualityButton();
        }
      }
      const onSwitch = () => {
        if (!this.hls || this.hls !== hls) return;
        const auto = typeof hls.autoLevelEnabled === 'boolean' ? hls.autoLevelEnabled : hls.nextLevel === -1;
        const idx = Number.isFinite(hls.currentLevel) && hls.currentLevel >= 0 ? hls.currentLevel : this.quality.index;
        const lv = levels[idx] || null;
        this.quality.auto = auto;
        this.quality.index = auto ? -1 : idx;
        this.quality.activeLabel = lv ? lv.label : '';
        this.updateQualityButton();
        if (this.qualityMenuOpen) this.renderQualityMenu();
      };
      hls.on(window.Hls.Events.LEVEL_SWITCHED, onSwitch);
      hls.on(window.Hls.Events.LEVEL_SWITCHING, onSwitch);
    }
  }

  currentResolutionLabel() {
    const h = (this.video && this.video.videoHeight) || this.quality.h || 0;
    if (h >= 360) return `${Math.round(h)}P`;
    return '';
  }

  updateQualityButton() {
    const btn = this.overlay?.querySelector('#mj-quality');
    if (!btn) return;
    const q = this.quality;
    const res = this.currentResolutionLabel();
    if (res) q.h = Number(res.replace(/\D/g, '')) || q.h;
    let text = '画质';
    let auto = true;
    if (q.levels.length > 1) {
      if (!q.auto && q.index >= 0 && q.levels[q.index]) {
        text = q.levels[q.index].label;
        auto = false;
      } else {
        const live = q.activeLabel || res || '';
        text = live ? `自动·${live}` : '自动';
      }
    } else if (q.levels.length === 1) {
      text = q.levels[0].label || res || '原画';
    } else if (res) {
      text = res;
    }
    btn.textContent = text;
    btn.classList.toggle('is-auto', auto);
    btn.classList.toggle('is-on', !auto);
    btn.title = q.levels.length > 1
      ? (auto ? '画质：自动（点击切换）' : `画质：${text}（点击切换）`)
      : `画质：${text}（当前线路${q.levels.length ? '仅一个清晰度' : ''}）`;
  }

  toggleQualityMenu(force) {
    const el = this.overlay?.querySelector('#mj-quality-menu');
    if (!el) return;
    const show = typeof force === 'boolean' ? force : el.hasAttribute('hidden');
    this.qualityMenuOpen = show;
    if (!show) { el.setAttribute('hidden', ''); return; }
    this.renderQualityMenu();
    el.removeAttribute('hidden');
    this.showControls();
    this.scheduleIdle(6000);
  }

  renderQualityMenu() {
    const el = this.overlay?.querySelector('#mj-quality-menu');
    if (!el) return;
    const q = this.quality;
    const rows = [];
    if (q.levels.length > 1) {
      rows.push(`<button class="qm-item ${q.auto ? 'is-active' : ''}" data-p="quality-pick" data-idx="-1"><span>自动（按网速）</span>${q.auto ? icon('check', 15) : ''}</button>`);
    }
    for (const lv of q.levels) {
      const cur = q.levels.length === 1 ? true : (!q.auto && q.index === lv.index);
      const mbps = lv.bitrate ? `${(lv.bitrate / 1000000).toFixed(1)} Mbps` : '';
      rows.push(`<button class="qm-item ${cur ? 'is-active' : ''}" data-p="quality-pick" data-idx="${lv.index}"><span>${esc(lv.label)}${mbps ? `<small>${mbps}</small>` : ''}</span>${cur ? icon('check', 15) : ''}</button>`);
    }
    if (!q.levels.length) {
      const res = this.currentResolutionLabel() || '原画';
      rows.push(`<button class="qm-item is-active" data-p="quality-pick" data-idx="-1"><span>${esc(res)}（当前线路）</span>${icon('check', 15)}</button>`);
    }
    const tip = q.levels.length > 1
      ? ''
      : `<div class="qm-tip">${q.levels.length === 1 ? '当前片源只有一个清晰度' : '当前线路未提供多档清晰度'}，可切换片源试试更高画质</div>`;
    el.innerHTML = `<div class="qm-title">${icon('quality', 14)} 清晰度</div>${rows.join('')}${tip}`;
  }

  pickQuality(idx) {
    const hls = this.hls;
    const q = this.quality;
    if (q.levels.length > 1) {
      if (!hls) { this.toggleQualityMenu(false); return; }
      try {
        if (idx < 0) {
          hls.nextLevel = -1;
          try { hls.currentLevel = -1; } catch {}
          this.quality.auto = true;
          this.quality.index = -1;
          try { localStorage.setItem('mj-quality-pref', 'auto'); } catch {}
          this.setStatus('画质：自动（按网速切换）', 1500);
        } else if (q.levels[idx]) {
          // currentLevel flushes and switches at once; nextLevel keeps the
          // following fragments in sync so ABR does not immediately revert.
          hls.nextLevel = idx;
          try { hls.currentLevel = idx; } catch {}
          this.quality.auto = false;
          this.quality.index = idx;
          const lv = q.levels[idx];
          try { localStorage.setItem('mj-quality-pref', String(lv.height || lv.label)); } catch {}
          this.setStatus(`画质：${lv.label}`, 1500);
        }
      } catch {}
    } else if (q.levels.length === 1) {
      const lv = q.levels[0];
      this.quality.auto = false;
      this.quality.index = 0;
      try { localStorage.setItem('mj-quality-pref', String(lv.height || lv.label)); } catch {}
      this.setStatus(`画质：${lv.label}（当前片源仅此一档）`, 1600);
    } else {
      const res = this.currentResolutionLabel() || '原画';
      this.setStatus(`当前线路清晰度：${res}`, 1500);
    }
    this.toggleQualityMenu(false);
    this.updateQualityButton();
  }

  togglePlay() {
    if (!this.video) return;
    if (this.isError) { this.retry(); return; }
    if (this.video.paused || this.video.ended) {
      if (this.video.ended && this.video.currentTime > 1) { try { this.video.currentTime = 0; } catch {} }
      this.video.play().catch(() => { this.setStatus('无法自动播放，请点击播放按钮', 2000); });
    } else {
      this.video.pause();
    }
    this.showControls(); this.scheduleIdle();
  }

  // ---------- playback ----------
  async loadEpisode({ lineIndex, episodeIndex, resume = null, autoplay = true }) {
    if (!this.video) return;
    this.lineIndex = clamp(lineIndex, 0, this.lines.length - 1);
    const line = this.lines[this.lineIndex];
    if (!line || !line.episodes.length) { this.handleError('这条线路没有可播放的剧集'); return; }
    this.epIndex = clamp(episodeIndex, 0, line.episodes.length - 1);
    const ep = line.episodes[this.epIndex];
    const token = ++this.tokens.play;
    this.destroyHls();
    this.destroySubtitle(true);
    this.sub = this.emptySub();
    this.dmState = this.emptyDm();
    if (this.dm) { this.dm.setItems([]); this.dm.setEnabled(false); }
    this.updateDanmakuButton();
    this.isError = false;
    this.loaded = false;
    this.autoSwitching = false;
    this._recoveredNet = false;
    this.cancelSmartSkip();
    this.toggleSkipPanel(false);
    this.resetSkipState();
    this.isLive = !!(this.item && (this.item.isLive || this.item.source === 'live'));
    this.overlay?.classList.toggle('is-live', this.isLive);
    this.pendingResume = resume;
    this.currentKey = `${this.item.id}|${this.lineIndex}|${this.epIndex}`;
    const v = this.video;
    try { v.pause(); } catch {}
    v.removeAttribute('src');
    try { v.load(); } catch {}
    this.setErrorState(false);
    this.setLoading(true, '正在接通片源…');
    this.updateTopUI();
    this.updateProgressUI();
    this.persistHistory(); // save new episode marker at 0s for continue watching
    this.startAdCycle();
    this.bindMediaSession();

    // Some catalogues hand out landing pages (iqiyi.com/v_xxx.html …) instead
    // of a media URL. Waiting for hls.js to fail there wastes several seconds;
    // skip such a line immediately and let the failover pick a real stream.
    if (isWebLanding(ep.url)) {
      this.setStatus(`线路“${line.from}”只给了网页地址，自动换线…`, 1600);
      this.handleError('该线路返回的是视频网站网页而非播放直链');
      return;
    }
    let url = '';
    try { url = playableURL(ep.url, this.item.ref || ''); } catch {}
    if (!url) { this.handleError('播放地址无效'); return; }

    // Share pages (/share/<hash>) embed the real m3u8 inside their HTML.
    // Ask the local server to resolve them before choosing the player engine.
    if (!looksHls(ep.url) && !/\/api\/(?:proxy|stream|media)/i.test(ep.url || '') && !/\.(?:mp4|flv|mkv|webm|mov)(\?|#|$)/i.test(ep.url || '')) {
      try {
        const rs = await api.resolve(ep.url);
        if (this.closed || token !== this.tokens.play) return;
        if (rs && rs.ok && rs.url) url = playableURL(rs.url, this.item.ref || '');
      } catch {}
    }

    const isHls = looksHls(ep.url) || /\/api\/(?:proxy|stream|media)/i.test(ep.url || '');
    this._mediaUrl = url;
    this._mediaIsHls = isHls;
    this.destroySeekThumb();
    if (this.sheet === 'eps' || this.sheet === 'subs') this.openSheet(null);
    const nativeAndroid = androidNativeHls();
    if (isHls && !nativeAndroid && !window.Hls) {
      try { await ensureHls(); } catch {}
      if (this.closed || token !== this.tokens.play) return;
    }

    if (isHls && !nativeAndroid && window.Hls && window.Hls.isSupported()) {
      // Verify the manifest really is HLS before handing it to hls.js: a
      // mislabelled line that returns an HTML page fails over immediately
      // instead of burning the manifest timeout.
      const sniffed = await this.sniffHls(url);
      if (this.closed || token !== this.tokens.play) return;
      if (!sniffed.ok) {
        this.setStatus(`线路“${line.from}”返回的不是视频流，自动换线…`, 1600);
        this.handleError('该线路返回的内容不是 HLS 播放列表');
        return;
      }
      if (sniffed.live) this.setLiveMode(true);
      const Hls = window.Hls;
      const live = this.isLive;
      const hls = new Hls(live ? {
        // Live TV: small sync window, short buffers and a fresh playlist on
        // every load so a sliding-window manifest never goes stale.
        enableWorker: true,
        lowLatencyMode: false,
        backBufferLength: 10,
        maxBufferLength: 12,
        maxMaxBufferLength: 24,
        maxBufferSize: 14 * 1000 * 1000,
        liveSyncDurationCount: 2,
        liveMaxLatencyDurationCount: 10,
        maxLiveSyncPlaybackRate: 1.25,
        capLevelToPlayerSize: true,
        testBandwidth: false,
        startLevel: 0,
        startFragPrefetch: true,
        // IPTV relays die without closing the socket: fail fast and let the
        // player move to the next probed line instead of spinning on retries.
        manifestLoadingTimeOut: 3500,
        manifestLoadingMaxRetry: 0,
        levelLoadingTimeOut: 4000,
        levelLoadingMaxRetry: 0,
        fragLoadingTimeOut: 6000,
        fragLoadingMaxRetry: 1,
        fragLoadingRetryDelay: 250,
      } : {
        enableWorker: true,
        lowLatencyMode: false,
        // Keep the MediaSource buffer tight: 30s back-buffer + 60s forward
        // buffer used to hold ~60-90 MB inside the renderer; a shorter window
        // cuts WebView2 memory without hurting smoothness.
        backBufferLength: 10,
        maxBufferLength: 18,
        maxMaxBufferLength: 36,
        maxBufferSize: 18 * 1000 * 1000,
        capLevelToPlayerSize: true,
        testBandwidth: false,
        startLevel: 0,
        startFragPrefetch: true,
        manifestLoadingTimeOut: 8000,
        manifestLoadingMaxRetry: 2,
        levelLoadingTimeOut: 8000,
        levelLoadingMaxRetry: 2,
        fragLoadingTimeOut: 12000,
        fragLoadingMaxRetry: 4,
        fragLoadingRetryDelay: 500,
      });
      this.hls = hls;
      this.hlsUrl = url;
      this.setQualityLevels([]);
      this.toggleQualityMenu(false);
      hls.on(Hls.Events.MEDIA_ATTACHED, () => { if (this.tokens.play === token) hls.loadSource(url); });
      hls.on(Hls.Events.MANIFEST_PARSED, () => {
        if (this.tokens.play !== token) return;
        this.bindHlsQuality(hls);
        if (autoplay) this.video.play().catch(() => { this.updatePlayButton(); });
        if (this.isLive) this.startLiveWatchdog(token);
      });
      hls.on(Hls.Events.LEVEL_LOADED, (_evt, data) => {
        if (this.tokens.play !== token) return;
        if (data?.details?.live && !this.isLive) {
          this.setLiveMode(true);
          this.startLiveWatchdog(token);
        }
      });
      hls.on(Hls.Events.ERROR, (_evt, data) => {
        if (this.tokens.play !== token || !data) return;
        if (!data.fatal) {
          // Live non-fatal network hiccups are retried by hls.js itself; a
          // manual startLoad() here reset the retry counters and could loop
          // forever on a dead relay.
          return;
        }
        // One attempt at in-place media recovery before failing over.
        if (data.type === Hls.ErrorTypes.MEDIA_ERROR && !this._recoveredMedia) {
          this._recoveredMedia = true;
          try { hls.recoverMediaError(); return; } catch {}
        }
        // Live: a fatal network error means this relay is gone — switch lines
        // right away (the next line was already probed before playback).
        this.handleError(`HLS ${data.type || '错误'}：${data.details || ''}`.trim());
      });
      hls.attachMedia(v);
    } else {
      this.hls = null;
      this.quality.h = 0;
      this.setQualityLevels([]);
      this.toggleQualityMenu(false);
      v.src = url;
      v.load();
      if (autoplay) {
        const p = v.play();
        if (p && p.catch) p.catch(() => { if (this.tokens.play === token) { this.updatePlayButton(); } });
      }
    }
  }

  onMetadata() {
    const v = this.video; if (!v) return;
    const d = v.duration;
    this.loaded = true;
    this.setLoading(false);
    this.updateProgressUI();
    if (this.pendingResume && Number.isFinite(d) && d > 0) {
      const pos = Number(this.pendingResume);
      if (pos > 5 && pos < d - 8) {
        try { v.currentTime = pos; this.setStatus(`已从 ${fmtTime(pos)} 继续播放`, 2600); } catch {}
      }
      this.pendingResume = null;
    }
    this.maybeAutoSubtitle();
    this.maybeFetchDanmaku();
  }

  // Remember which IPTV stream URLs recently worked / failed so the next
  // tuning attempt prefers a working line and demotes dead ones.
  recordLiveHealth(url, ok) {
    if (!url) return;
    try {
      const m = JSON.parse(localStorage.getItem('mj-live-health') || '{}') || {};
      const prev = m[url] || {};
      m[url] = ok ? { okAt: Date.now(), failAt: 0 } : { okAt: prev.okAt || 0, failAt: Date.now() };
      const keys = Object.keys(m);
      if (keys.length > 80) {
        keys.sort((a, b) => (m[a].failAt || 0) - (m[b].failAt || 0));
        for (let i = 0; i < keys.length - 60; i++) delete m[keys[i]];
      }
      localStorage.setItem('mj-live-health', JSON.stringify(m));
    } catch {}
  }

  currentEpisodeURL() {
    return this.lines?.[this.lineIndex]?.episodes?.[this.epIndex]?.url || '';
  }

  onPlaying() {
    this.setLoading(false);
    this.setErrorState(false);
    this._liveRetries = 0;
    if (this.isLive) this.recordLiveHealth(this.currentEpisodeURL(), true);
    const o = this.overlay;
    if (o) o.classList.remove('is-paused');
    this.updatePlayButton();
    this.scheduleIdle();
    this.maybeAutoSubtitle();
    this.maybeFetchDanmaku();
    this.warmSeekThumb();
    this.scheduleSmartSkip();
  }

  // Bring up the muted preview decoder 1.5 s after playback starts so the
  // first hover on the progress bar has a manifest + buffer ready instead of
  // paying the HLS handshake on demand.
  warmSeekThumb() {
    if (this.isLive || !this._mediaUrl || this._thumb || this._thumbWarmTimer || this.closed) return;
    this._thumbWarmTimer = setTimeout(() => {
      this._thumbWarmTimer = 0;
      if (this.closed || this.isLive || !this._mediaUrl || this._thumb || !this.overlay) return;
      this.initSeekThumb();
    }, 1500);
  }

  onPaused() {
    this.showControls();
    this.updatePlayButton();
    this.persistHistory(false);
    if (this.video && !this.isError && this.video.readyState >= 2) this.setLoading(false);
  }

  onEnded() {
    if (this.isLive) {
      // A live stream should never "end"; treat it as a signal drop and reconnect.
      this.setStatus('直播流中断，正在重连…', 1800);
      this.reloadLiveLine(this.tokens.play);
      return;
    }
    this.persistHistory(true, true);
    const line = this.lines[this.lineIndex];
    const hasNext = this.epIndex + 1 < (line?.episodes?.length || 0);
    if (hasNext && this.settings().player?.autoNext !== false) {
      this.setStatus('即将播放下一集…', 1800);
      this.loadEpisode({ lineIndex: this.lineIndex, episodeIndex: this.epIndex + 1, autoplay: true });
      return;
    }
    this.setStatus('播放结束', 2600);
    this.updatePlayButton();
  }

  // ---------- live helpers ----------
  setLiveMode(on) {
    this.isLive = !!on;
    this.overlay?.classList.toggle('is-live', this.isLive);
    this.updateTopUI();
    this.updateProgressUI();
  }

  // Watches the playhead while a live stream is running. If it stops moving
  // for ~6s the loader is nudged to the live edge; after repeated stalls the
  // line is reloaded (and handleError rotates to the next URL if needed).
  startLiveWatchdog(token) {
    clearInterval(this.timers.liveWatch);
    let lastTime = -1;
    let stalled = 0;
    let stalls = 0;
    this.timers.liveWatch = setInterval(() => {
      if (this.closed || token !== this.tokens.play) return;
      const v = this.video;
      if (!v || v.paused || this.isError || this.isLoading) { stalled = 0; return; }
      const t = v.currentTime || 0;
      if (t > lastTime + 0.05) {
        lastTime = t;
        stalled = 0;
        stalls = 0;
        return;
      }
      stalled++;
      if (stalled < 2) return;
      stalls++;
      stalled = 0;
      if (stalls <= 2) {
        this.setStatus('直播信号波动，正在追帧…', 1600);
        try {
          if (this.hls) {
            if (Number.isFinite(this.hls.liveSyncPosition)) v.currentTime = this.hls.liveSyncPosition;
            else this.hls.startLoad();
          } else {
            v.currentTime = t + 0.1;
          }
        } catch {}
      } else {
        this.setStatus('直播信号中断，正在重新连接…', 1800);
        clearInterval(this.timers.liveWatch);
        this.reloadLiveLine(token);
      }
    }, 3000);
  }

  reloadLiveLine(token) {
    if (this.closed || token !== this.tokens.play) return;
    clearInterval(this.timers.liveWatch);
    this.triedLines.add(this.lineIndex);
    this.autoSwitching = false;
    this._recoveredMedia = false;
    this._recoveredNet = false;
    this.loadEpisode({ lineIndex: this.lineIndex, episodeIndex: this.epIndex, autoplay: true });
  }

  // Quick manifest sniff: returns { ok, live }. ok=false means the response is
  // definitely not HLS (e.g. an HTML landing page); live=true means a sliding
  // window media playlist without #EXT-X-ENDLIST.
  async sniffHls(url) {
    try {
      const ctrl = new AbortController();
      const timer = setTimeout(() => ctrl.abort(), 3500);
      const res = await fetch(url, { signal: ctrl.signal, cache: 'no-store' });
      clearTimeout(timer);
      if (!res.ok) return { ok: true, live: false };
      const kind = (res.headers.get('x-playlist-kind') || '').toLowerCase();
      const ct = (res.headers.get('content-type') || '').toLowerCase();
      if (ct.includes('mpegurl')) {
        const text = kind ? '' : await res.text();
        const live = kind ? kind === 'live' : (!text.includes('#EXT-X-ENDLIST') && !text.includes('#EXT-X-STREAM-INF'));
        return { ok: true, live };
      }
      const text = await res.text();
      const isM3u = text.includes('#EXTM3U');
      const live = isM3u && !text.includes('#EXT-X-ENDLIST') && !text.includes('#EXT-X-STREAM-INF');
      return { ok: isM3u || !text.trim().startsWith('<'), live };
    } catch { return { ok: true, live: false }; }
  }

  handleError(detailText) {
    if (this.closed) return;
    const myToken = this.tokens.play;
    const line = this.lines[this.lineIndex];
    const totalLines = this.lines.length;
    if (this.isLive) this.recordLiveHealth(this.currentEpisodeURL(), false);
    // Automatic failover to an untried line for this episode.
    if (!this.autoSwitching && totalLines > 1 && this.triedLines.size < totalLines - 1) {
      this.triedLines.add(this.lineIndex);
      let nextLine = -1;
      for (let i = 1; i < totalLines; i++) {
        const cand = (this.lineIndex + i) % totalLines;
        if (!this.triedLines.has(cand) && this.lines[cand].episodes.length > 0) { nextLine = cand; break; }
      }
      if (nextLine >= 0) {
        this.autoSwitching = true;
        const epName = line?.episodes?.[this.epIndex]?.name || '';
        const nextIdx = Math.min(this.epIndex, this.lines[nextLine].episodes.length - 1);
        const sameName = this.lines[nextLine].episodes.findIndex(e => e.name === epName);
        this.setStatus(this.isLive ? `直播线路“${line.from}”不可用，切换下一条线路…` : `线路“${line.from}”异常，正在切换…`, 2400);
        setTimeout(() => {
          if (this.closed || this.tokens.play !== myToken) return;
          this.loadEpisode({ lineIndex: nextLine, episodeIndex: sameName >= 0 ? sameName : nextIdx, autoplay: true });
        }, this.isLive ? 120 : 420);
        return;
      }
    }
    // Live streams: one quick rotation retry, then show the error card with
    // the other channels still one tap away instead of spinning for minutes.
    if (this.isLive && (this._liveRetries || 0) < 1) {
      this._liveRetries = (this._liveRetries || 0) + 1;
      this.setLoading(true, '直播信号中断，正在重连…');
      this.triedLines = new Set();
      this.autoSwitching = false;
      setTimeout(() => {
        if (this.closed || this.tokens.play !== myToken) return;
        this.loadEpisode({ lineIndex: this.lineIndex, episodeIndex: this.epIndex, autoplay: true });
      }, 900);
      return;
    }
    this.setLoading(false);
    this.setErrorState(true);
    const el = this.overlay?.querySelector('#mj-error-text');
    if (el) el.textContent = `源站可能暂时不可用，或这条线路已经失效。${detailText ? '（' + String(detailText).slice(0, 90) + '）' : ''}换一条线路或片源通常就能继续。`;
    const lineSheetBtn = this.overlay?.querySelector('[data-p="next-line"]');
    if (lineSheetBtn) lineSheetBtn.style.display = totalLines > 1 ? '' : 'none';
  }

  retry() {
    this.triedLines = new Set();
    this._liveRetries = 0;
    this.loadEpisode({ lineIndex: this.lineIndex, episodeIndex: this.epIndex, autoplay: true });
  }

  switchToNextLine() {
    if (this.lines.length <= 1) { this.openSheet('sources'); return; }
    this.triedLines = new Set();
    let next = this.lineIndex;
    for (let i = 1; i < this.lines.length; i++) {
      const cand = (this.lineIndex + i) % this.lines.length;
      if (this.lines[cand].episodes.length) { next = cand; break; }
    }
    const epName = this.lines[this.lineIndex]?.episodes?.[this.epIndex]?.name;
    let ep = Math.min(this.epIndex, this.lines[next].episodes.length - 1);
    if (epName) { const i = this.lines[next].episodes.findIndex(e => e.name === epName); if (i >= 0) ep = i; }
    this.loadEpisode({ lineIndex: next, episodeIndex: ep, autoplay: true });
  }

  stepEpisode(dir) {
    if (dir < 0) {
      if (this.epIndex > 0) { this.loadEpisode({ lineIndex: this.lineIndex, episodeIndex: this.epIndex - 1, autoplay: true }); return; }
      if (this.lineIndex > 0) {
        const li = this.lineIndex - 1;
        if (this.lines[li].episodes.length) { this.loadEpisode({ lineIndex: li, episodeIndex: this.lines[li].episodes.length - 1, autoplay: true }); return; }
      }
      this.setStatus('已经是第一集', 1400);
    } else {
      const line = this.lines[this.lineIndex];
      if (this.epIndex + 1 < line.episodes.length) { this.loadEpisode({ lineIndex: this.lineIndex, episodeIndex: this.epIndex + 1, autoplay: true }); return; }
      if (this.lineIndex + 1 < this.lines.length && this.lines[this.lineIndex + 1].episodes.length) { this.loadEpisode({ lineIndex: this.lineIndex + 1, episodeIndex: 0, autoplay: true }); return; }
      this.setStatus('已经是最后一集', 1400);
    }
  }

  pickEpisode(line, ep) {
    this.openSheet(null);
    this.triedLines = new Set();
    this.loadEpisode({ lineIndex: line, episodeIndex: ep, autoplay: true });
  }

  async pickAlternative(sourceKey) {
    const alt = this.alternatives.find(a => a.source === sourceKey);
    if (!alt) return;
    if (alt.source === this.item.source && alt.id === this.item.id) { this.openSheet(null); return; }
    const btn = this.overlay?.querySelector(`[data-source="${CSS.escape(sourceKey)}"]`);
    if (btn) { btn.disabled = true; btn.querySelector('.src-item-meta').textContent = '正在读取片源…'; }
    try {
      const detail = await this.opts.onResolveAlternative(alt);
      if (this.closed) return;
      if (!detail || !detail.lines || !detail.lines.length) throw new Error('该片源没有可播放线路');
      const prevPos = this.video && Number.isFinite(this.video.currentTime) ? this.video.currentTime : 0;
      const prevEpName = this.lines[this.lineIndex]?.episodes?.[this.epIndex]?.name || '';
      this.detail = detail;
      this.item = { ...detail };
      this.lines = detail.lines;
      let lineIndex = 0, epIndex = 0;
      if (prevEpName) {
        outer: for (let li = 0; li < detail.lines.length; li++) {
          const ei = detail.lines[li].episodes.findIndex(e => e.name === prevEpName);
          if (ei >= 0) { lineIndex = li; epIndex = ei; break outer; }
        }
      }
      this.triedLines = new Set();
      this.openSheet(null);
      this.setStatus(`已切换片源：${detail.sourceName || alt.sourceName || alt.source}`, 2200);
      this.loadEpisode({ lineIndex, episodeIndex: epIndex, resume: prevPos > 5 ? prevPos : null, autoplay: true });
    } catch (e) {
      toast(e.message || '切换片源失败', 'err');
      if (this.sheet === 'sources') this.renderSheet();
    }
  }

  // ---------- fullscreen ----------
  async toggleFullscreen() {
    // Android shell: rotate to landscape + immersive through the native bridge.
    // A plain web fullscreen stayed portrait whenever the phone's auto-rotate
    // lock was on, which made "全屏" look broken on phones.
    if (document.documentElement.classList.contains('platform-android')
      && window.CatTVNative && typeof window.CatTVNative.setFullscreen === 'function') {
      this.androidFs = !this.androidFs;
      try { window.CatTVNative.setFullscreen(!!this.androidFs); } catch {}
      this.syncFsIcon(!!this.androidFs);
      this.scheduleIdle();
      return;
    }
    try {
      const res = await api.window('fullscreen');
      if (res && res.ok) {
        this.nativeFs = !!res.fullscreen;
        this.syncFsIcon(this.nativeFs);
        this.scheduleIdle();
        return;
      }
    } catch {}
    try {
      if (!document.fullscreenElement) await document.documentElement.requestFullscreen();
      else await document.exitFullscreen();
    } catch { toast('当前环境不支持全屏', 'warn'); }
    this.syncFsIcon(!!document.fullscreenElement);
  }

  syncFsIcon(on) {
    const b = this.overlay?.querySelector('#mj-fs');
    if (b) { b.innerHTML = icon(on ? 'minimize' : 'maximize', 18); b.classList.toggle('is-on', !!on); }
  }

  // ---------- ad-scam warning ----------
  startAdCycle() {
    clearInterval(this.timers.adInterval);
    clearTimeout(this.timers.adHide);
    const s = this.settings().adWarning;
    this.updateAdChip();
    if (!s || !s.enabled) { this.hideAd(true); return; }
    this.showAd();
    this.timers.adInterval = setInterval(() => {
      if (this.closed || !this.video) return;
      const live = this.settings().adWarning;
      if (!live || !live.enabled) return;
      if (!this.video.paused && !this.video.ended) this.showAd();
    }, Math.max(1, Number(s.intervalMin) || 10) * 60000);
  }

  showAd() {
    const el = this.overlay?.querySelector('#mj-ad');
    const s = this.settings().adWarning;
    if (!el || !s || !s.enabled) return;
    el.classList.add('is-show');
    clearTimeout(this.timers.adHide);
    this.timers.adHide = setTimeout(() => this.hideAd(), clamp(Number(s.seconds) || 8, 2, 60) * 1000);
  }

  hideAd(immediate = false) {
    const el = this.overlay?.querySelector('#mj-ad');
    if (!el) return;
    clearTimeout(this.timers.adHide);
    if (immediate) el.classList.remove('is-show');
    else el.classList.remove('is-show');
  }

  // ---------- subtitles ----------
  updateSubtitleButton() {
    const b = this.overlay?.querySelector('#mj-subbtn');
    if (b) { b.classList.toggle('is-on', !!(this.sub && this.sub.current)); b.title = this.sub?.current ? `字幕：${this.sub.current.label}` : '智能字幕 (S)'; }
  }

  parseSeasonFromTitle(title) {
    const s = String(title || '');
    let m = s.match(/第\s*([0-9一二两三四五六七八九十]{1,3})\s*季/) || s.match(/season\s*(\d{1,2})/i);
    if (!m) return 0;
    const raw = m[1];
    if (/^\d+$/.test(raw)) return Number(raw);
    const map = { '一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9, '十': 10 };
    if (raw.length === 1) return map[raw] || 0;
    if (raw[0] === '十') return 10 + (map[raw[1]] || 0);
    if (raw[1] === '十') return (map[raw[0]] || 0) * 10 + (raw[2] ? (map[raw[2]] || 0) : 0);
    return 0;
  }

  guessEpisodeNumbers() {
    const epName = this.lines[this.lineIndex]?.episodes?.[this.epIndex]?.name || '';
    let season = 0, episode = 0;
    let m = epName.match(/[Ss](\d{1,2})[\s._-]*[Ee](\d{1,3})/);
    if (m) { season = Number(m[1]); episode = Number(m[2]); }
    if (!episode) {
      m = epName.match(/第\s*([0-9]{1,4})\s*[集话話期]/);
      if (m) episode = Number(m[1]);
    }
    const titleSeason = this.parseSeasonFromTitle(this.item?.title || '') || this.parseSeasonFromTitle(this.item?.originalTitle || '');
    if (!season) season = titleSeason;
    if (episode && !season) season = 1;
    // Single-file movies named "正片" on a source that also lists seasons stay movies.
    if (!episode && !season) season = 0;
    return { season, episode, epName };
  }

  dmKey() {
    const g = this.guessEpisodeNumbers();
    return `${normTitle(this.item?.title || 'untitled')}|s${g.season || 0}|e${g.episode || 0}`;
  }

  updateDanmakuButton() {
    const b = this.overlay?.querySelector('#mj-dmbtn');
    if (!b) return;
    const s = this.settings().danmaku || {};
    const on = !!s.enabled;
    b.classList.toggle('is-on', on);
    const n = this.dmState?.items?.length || 0;
    b.title = on ? `弹幕已开启${n ? ` · ${n} 条` : ''} (D)` : '弹幕已关闭 (D)';
  }

  toggleDanmaku() {
    const cur = !!(this.settings().danmaku || {}).enabled;
    const next = !cur;
    this.opts.onDanmakuSettings({ enabled: next });
    this.applyDanmakuOptions();
    this.updateDanmakuButton();
    if (next) {
      this.setStatus('弹幕已开启', 1200);
      this.maybeFetchDanmaku();
    } else {
      this.setStatus('弹幕已关闭', 1200);
    }
    if (this.sheet === 'danmaku') this.renderSheet();
  }

  applyDanmakuOptions() {
    if (!this.dm) return;
    const s = this.settings().danmaku || {};
    this.dm.setOptions({
      opacity: s.opacity ?? 0.86,
      fontSize: s.fontSize ?? 24,
      speed: s.speed ?? 1,
      scroll: s.scroll !== false,
      top: s.top !== false,
      bottom: s.bottom !== false,
      blockWords: Array.isArray(s.blockWords) ? s.blockWords : [],
    });
    this.dm.setEnabled(!!s.enabled);
    // setItems only when the merged data changed, so dragging a slider does
    // not restart every bullet on screen.
    if (this.dmState.appliedItems !== this.dmState.items) {
      this.dm.setItems(this.dmState.items || []);
      this.dmState.appliedItems = this.dmState.items;
    }
    this.updateDanmakuButton();
  }

  maybeFetchDanmaku() {
    if (this.isLive) return;
    if (!this.item || !this.video || this.closed) return;
    const s = this.settings().danmaku || {};
    this.updateDanmakuButton();
    if (!s.enabled) { this.dm?.setEnabled(false); return; }
    this.applyDanmakuOptions();
    this.loadDanmakuCandidates();
    if (this.dmState.fetching) return;
    if (this.dmState.fetchedFor === this.dmKey()) return;
    this.fetchDanmaku(false);
  }

  // Lists every online source that matched this title (bilibili uploads, the
  // official bangumi/film entry, DandanPlay, self-hosted danmu_api) so the
  // 弹幕源 chips in the sheet can switch between them.
  async loadDanmakuCandidates(force = false) {
    if (!this.item || this.isLive || this.closed) return;
    const st = this.dmState;
    const key = this.dmKey();
    if (st.candLoading) return;
    if (!force && st.candFor === key && st.candDone) return;
    st.candFor = key;
    st.candDone = false;
    st.candLoading = true;
    if (this.sheet === 'danmaku') this.renderSheet();
    const g = this.guessEpisodeNumbers();
    const req = {
      title: this.item.title || '', year: this.item.year || '', type: this.item.type || '',
      season: g.season || 0, episode: g.episode || 0,
    };
    let list = [];
    try {
      const res = await api.danmakuCandidates(req);
      list = Array.isArray(res?.candidates) ? res.candidates : [];
    } catch { list = []; }
    if (this.closed || st.candFor !== key) return;
    st.candidates = list;
    st.candLoading = false;
    st.candDone = true;
    if (this.sheet === 'danmaku') this.renderSheet();
  }

  async fetchDanmaku(force = false, candId) {
    if (!this.item || this.closed) return;
    const s = this.settings().danmaku || {};
    if (!s.enabled && !force) return;
    if (candId !== undefined) this.dmState.candidate = candId || '';
    const cand = this.dmState.candidate || '';
    const key = this.dmKey();
    const token = ++this.tokens.dm;
    const playToken = this.tokens.play;
    const g = this.guessEpisodeNumbers();
    const v = this.video;
    const dur = v && Number.isFinite(v.duration) ? Math.round(v.duration) : 0;
    this.dmState.fetching = true;
    this.dmState.error = '';
    if (this.sheet === 'danmaku') this.renderSheet();
    const req = {
      title: this.item.title || '', year: this.item.year || '', type: this.item.type || '',
      season: g.season || 0, episode: g.episode || 0, duration: dur, force: !!force,
    };
    if (cand) req.candidate = cand;
    try {
      const [localRes, online] = await Promise.all([
        api.danmakuLocal(key).catch(() => ({ items: [] })),
        api.danmakuFetch(req).catch(e => ({ items: [], message: e.message || '在线弹幕请求失败', providers: [] })),
      ]);
      if (this.closed || token !== this.tokens.dm || playToken !== this.tokens.play) return;
      const local = Array.isArray(localRes?.items) ? localRes.items : [];
      const onlineItems = Array.isArray(online?.items) ? online.items : [];
      const seen = new Set();
      const merged = [];
      for (const it of [...onlineItems, ...local]) {
        if (!it || !it.text || !Number.isFinite(Number(it.time))) continue;
        const k = `${it.source || ''}|${it.id || ''}|${Number(it.time).toFixed(2)}|${it.text}`;
        if (seen.has(k)) continue;
        seen.add(k);
        merged.push({ ...it, time: Number(it.time) });
      }
      merged.sort((a, b) => a.time - b.time);
      this.dmState.local = local;
      this.dmState.items = merged;
      this.dmState.onlineCount = onlineItems.length;
      this.dmState.source = online?.source || '';
      this.dmState.matchedTitle = online?.matchedTitle || '';
      this.dmState.message = online?.message || '';
      this.dmState.providers = Array.isArray(online?.providers) ? online.providers : [];
      this.dmState.fetchedFor = key;
      this.dmState.fetching = false;
      this.applyDanmakuOptions();
      if (onlineItems.length > 0) {
        if (!force) this.setStatus(`已加载弹幕 ${onlineItems.length} 条${this.dmState.source ? ' · ' + this.dmState.source : ''}`, 2200);
        else this.setStatus(`已刷新弹幕 ${onlineItems.length} 条${local.length ? `（另有本地 ${local.length} 条）` : ''}`, 1800);
      } else if (force) {
        this.setStatus(local.length ? `没有匹配到在线弹幕，已保留本地弹幕 ${local.length} 条` : '没有匹配到在线弹幕，可导入弹幕文件或在弹幕面板重试', 2600);
      } else if (!local.length) {
        this.setStatus('没有匹配到在线弹幕，可在弹幕面板重试或导入文件', 2600);
      }
      if (this.sheet === 'danmaku') this.renderSheet();
    } catch (e) {
      if (this.closed || token !== this.tokens.dm) return;
      this.dmState.fetching = false;
      this.dmState.message = e.message || '弹幕加载失败';
      // Keep whatever was already on screen (previous online batch or local
      // comments) instead of clearing the canvas on a provider failure.
      this.applyDanmakuOptions();
      if (this.sheet === 'danmaku') this.renderSheet();
    }
  }

  async onLocalDanmakuFile(file) {
    if (!file) return;
    if (file.size > 16 * 1024 * 1024) { toast('弹幕文件超过 16 MB', 'warn'); return; }
    try {
      const buf = await file.arrayBuffer();
      const res = await api.danmakuImport({ key: this.dmKey(), fileName: file.name, contentBase64: b64FromBuffer(buf) });
      if (this.closed) return;
      const local = Array.isArray(res?.items) ? res.items : [];
      this.dmState.local = local;
      const seen = new Set();
      const merged = [];
      for (const it of [...(this.dmState.items || []), ...local]) {
        if (!it || !it.text || !Number.isFinite(Number(it.time))) continue;
        const k = `${it.source || ''}|${it.id || ''}|${Number(it.time).toFixed(2)}|${it.text}`;
        if (seen.has(k)) continue;
        seen.add(k);
        merged.push({ ...it, time: Number(it.time) });
      }
      merged.sort((a, b) => a.time - b.time);
      this.dmState.items = merged;
      this.dmState.appliedItems = null;
      this.applyDanmakuOptions();
      this.updateDanmakuButton();
      this.setStatus(`已导入弹幕 ${res?.imported || local.length} 条（本地弹幕）`, 2400);
      if (this.sheet === 'danmaku') this.renderSheet();
    } catch (e) {
      toast(e.message || '导入弹幕失败', 'err');
    }
  }

  async sendDanmaku() {
    const s = this.settings().danmaku || {};
    const input = this.overlay?.querySelector('#mj-dm-input');
    const text = (input?.value || '').trim();
    if (!s.enabled) { toast('先打开弹幕开关再发送', 'warn'); return; }
    if (!text) { input?.focus(); return; }
    const btn = this.overlay?.querySelector('[data-p="dm-send"]');
    if (btn) btn.disabled = true;
    try {
      const res = await api.danmakuSend({
        key: this.dmKey(), text, mode: Number(this.dmUi.mode) || 1, color: this.dmUi.color || '#FFFFFF',
        size: Number(s.fontSize) || 24, time: Math.max(0, (this.video?.currentTime || 0) + 0.25),
      });
      if (this.closed) return;
      if (input) input.value = '';
      const item = res?.item;
      if (item) {
        this.dmState.local = [...this.dmState.local, item];
        this.dmState.items = [...this.dmState.items, { ...item }].sort((a, b) => a.time - b.time);
        if (this.dm) this.dm.addLive(item);
        this.dmState.appliedItems = this.dmState.items;
        this.updateDmCountUI();
        this.setStatus('弹幕已发送', 1200);
        if (input) input.focus();
      }
    } catch (e) {
      toast(e.message || '弹幕发送失败', 'err');
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  updateDmCountUI() {
    const st = this.dmState;
    const txt = `在线 ${st.onlineCount || 0} · 本地 ${st.local?.length || 0}`;
    this.overlay?.querySelectorAll('[data-dm-count]').forEach(el => { el.textContent = txt; });
    this.updateDanmakuButton();
  }

  bindDanmakuSheet(root) {
    const input = root.querySelector('#mj-dm-input');
    if (input) input.addEventListener('keydown', e => { if (e.key === 'Enter') { e.preventDefault(); this.sendDanmaku(); try { input.blur(); } catch {} } });
    const mode = root.querySelector('#mj-dm-mode');
    if (mode) mode.addEventListener('change', () => { this.dmUi.mode = Number(mode.value) || 1; });
    root.querySelectorAll('[data-dm-opt]').forEach(inp => {
      inp.addEventListener('input', () => {
        const key = inp.dataset.dmOpt;
        let val = Number(inp.value);
        if (key === 'fontSize') val = Math.round(val);
        this.opts.onDanmakuSettings({ [key]: val });
        this.applyDanmakuOptions();
        const lab = root.querySelector(`[data-dm-val="${key}"]`);
        if (lab) lab.textContent = key === 'opacity' ? `${Math.round(val * 100)}%` : key === 'fontSize' ? `${val}px` : `${val.toFixed(1)}×`;
      });
    });
    root.querySelectorAll('[data-dm-check]').forEach(cb => {
      cb.addEventListener('change', () => {
        this.opts.onDanmakuSettings({ [cb.dataset.dmCheck]: cb.checked });
        this.applyDanmakuOptions();
        cb.closest('.check-pill')?.classList.toggle('is-on', cb.checked);
      });
    });
    const block = root.querySelector('#mj-dm-block');
    if (block) block.addEventListener('change', () => {
      const words = block.value.split(/[,，\n]+/).map(s => s.trim()).filter(Boolean).slice(0, 80);
      this.opts.onDanmakuSettings({ blockWords: words });
      this.applyDanmakuOptions();
      this.setStatus(`已更新屏蔽词（${words.length} 个）`, 1400);
    });
  }

  sheetDanmaku() {
    const s = this.settings().danmaku || {};
    const st = this.dmState;
    const enabled = !!s.enabled;
    const onlineN = st.onlineCount || 0;
    const localN = st.local?.length || 0;
    const colors = ['#FFFFFF', '#FFD9A0', '#FF9E86', '#A8D8B9', '#A9CCE3', '#F2D27A'];
    let statusHtml = '';
    if (st.fetching) {
      statusHtml = `<div class="sub-loading"><div class="spinner"></div><span>正在匹配在线弹幕…</span></div>`;
    } else if (onlineN > 0) {
      statusHtml = `<div class="sub-summary">${icon('message', 15)}<span>已匹配 <b>${esc(st.matchedTitle || this.item.title || '')}</b> · ${onlineN} 条${st.source ? ` · ${esc(st.source)}` : ''}${localN ? ` · 本地 ${localN} 条` : ''}</span></div>`;
    } else if (st.fetchedFor) {
      statusHtml = `<div class="sub-note" style="margin-bottom:10px">${esc(st.message || '没有匹配到在线弹幕')}${localN ? `<br>已载入本机发送的弹幕 <b>${localN}</b> 条。` : ''}<br>可以点「刷新」重试，或在 <button data-p="dm-settings">弹幕源设置</button> 里配置弹弹play / 自建 danmu_api 服务；没有在线弹幕时也可以直接发送本地弹幕。</div>`;
    } else if (!enabled) {
      statusHtml = `<div class="sub-note" style="margin-bottom:10px">弹幕当前处于关闭状态。打开后会自动按片名、季数和集数匹配在线弹幕。</div>`;
    }
    const nums = (arr) => (arr || []).join('，');
    const cands = st.candidates || [];
    const providerLabel = (p) => ({ bilibili: '哔哩哔哩', 'bilibili-pgc': '哔哩哔哩番剧', dandan: '弹弹play', 'danmu_api': 'danmu_api' }[p] || p || '');
    let candHtml = '';
    if (cands.length || st.candLoading) {
      const autoSuffix = st.source && !st.candidate ? ` · ${providerLabel(st.source)}` : '';
      candHtml = `<div class="dm-section-title" style="margin-top:2px">弹幕源</div>
        <div class="dm-sources" role="group" aria-label="弹幕源">
          <button class="dm-source ${!st.candidate ? 'is-on' : ''}" data-p="dm-cand" data-id="">自动选择${esc(autoSuffix)}</button>
          ${cands.map(c => `<button class="dm-source ${st.candidate === c.id ? 'is-on' : ''}" data-p="dm-cand" data-id="${esc(c.id)}" title="${esc(c.label)}">${esc(c.label)}</button>`).join('')}
          ${st.candLoading && !cands.length ? `<span class="dm-source-hint"><span class="spinner dm-spin"></span> 正在匹配弹幕源…</span>` : ''}
        </div>`;
    }
    return `<div class="p-sheet p-sheet-dm" role="dialog" aria-label="弹幕">
      <div class="p-sheet-head">
        <div><div class="p-sheet-title">弹幕</div><div class="p-sheet-sub">在线匹配 + 本机发送，边看边聊</div></div>
        <button class="p-sheet-close" data-p="close-sheet" aria-label="关闭">${icon('x', 18)}</button>
      </div>
      <div class="p-sheet-body">
        <div class="dm-top">
          <button class="dm-toggle ${enabled ? 'is-on' : ''}" data-p="dm-toggle">${icon(enabled ? 'check' : 'x', 14)} 弹幕${enabled ? '已开启' : '已关闭'}</button>
          <span class="dm-count" data-dm-count>在线 ${onlineN} · 本地 ${localN}</span>
          <span class="spacer"></span>
          <button class="p-link-btn" data-p="dm-refresh" ${st.fetching ? 'disabled' : ''}>${icon('refresh', 14)} 刷新</button>
        </div>
        ${statusHtml}
        ${candHtml}
        <div class="dm-send">
          <input id="mj-dm-input" class="p-input" type="text" maxlength="80" placeholder="${enabled ? '发一条弹幕，回车发送…' : '弹幕已关闭，点上方开关开启'}" ${enabled ? '' : 'disabled'} autocomplete="off">
          <select id="mj-dm-mode" class="p-input dm-mode" aria-label="弹幕位置" ${enabled ? '' : 'disabled'}>
            <option value="1" ${this.dmUi.mode === 1 ? 'selected' : ''}>滚动</option>
            <option value="5" ${this.dmUi.mode === 5 ? 'selected' : ''}>顶部</option>
            <option value="4" ${this.dmUi.mode === 4 ? 'selected' : ''}>底部</option>
          </select>
          <button class="dm-send-btn" data-p="dm-send" ${enabled ? '' : 'disabled'} aria-label="发送弹幕">${icon('send', 16)}</button>
        </div>
        <div class="dm-colors">
          <span class="dm-colors-label">颜色</span>
          ${colors.map(c => `<button class="dm-color ${this.dmUi.color === c ? 'is-active' : ''}" data-p="dm-color" data-color="${c}" style="background:${c}" aria-label="弹幕颜色 ${c}"></button>`).join('')}
        </div>
        <div class="dm-section-title">显示设置</div>
        <div class="dm-opt-row"><span>不透明度</span><input class="dm-range" type="range" data-dm-opt="opacity" min="0.2" max="1" step="0.05" value="${clamp(Number(s.opacity) || 0.86, 0.2, 1)}" aria-label="弹幕不透明度"><b data-dm-val="opacity">${Math.round((Number(s.opacity) || 0.86) * 100)}%</b></div>
        <div class="dm-opt-row"><span>字号</span><input class="dm-range" type="range" data-dm-opt="fontSize" min="16" max="40" step="1" value="${clamp(Number(s.fontSize) || 24, 16, 40)}" aria-label="弹幕字号"><b data-dm-val="fontSize">${clamp(Math.round(Number(s.fontSize) || 24), 16, 40)}px</b></div>
        <div class="dm-opt-row"><span>速度</span><input class="dm-range" type="range" data-dm-opt="speed" min="0.6" max="2.4" step="0.1" value="${clamp(Number(s.speed) || 1, 0.6, 2.4)}" aria-label="弹幕速度"><b data-dm-val="speed">${(Number(s.speed) || 1).toFixed(1)}×</b></div>
        <div class="dm-checks">
          <label class="check-pill ${s.scroll !== false ? 'is-on' : ''}"><input type="checkbox" data-dm-check="scroll" ${s.scroll !== false ? 'checked' : ''}>滚动弹幕</label>
          <label class="check-pill ${s.top !== false ? 'is-on' : ''}"><input type="checkbox" data-dm-check="top" ${s.top !== false ? 'checked' : ''}>顶部弹幕</label>
          <label class="check-pill ${s.bottom !== false ? 'is-on' : ''}"><input type="checkbox" data-dm-check="bottom" ${s.bottom !== false ? 'checked' : ''}>底部弹幕</label>
        </div>
        <label class="p-label" for="mj-dm-block">屏蔽词（逗号分隔）</label>
        <input id="mj-dm-block" class="p-input" type="text" value="${esc(nums(s.blockWords))}" placeholder="例如：剧透，加群，广告" autocomplete="off">
        <div class="p-sheet-foot" style="border-top:0;padding:12px 0 4px;background:none">
          <button class="p-link-btn" data-p="dm-import">${icon('upload', 14)} 导入弹幕文件</button>
          <input type="file" id="mj-dm-file" class="is-hidden" accept=".xml,.json">
          <button class="p-link-btn" data-p="dm-settings">${icon('sliders', 14)} 弹幕源设置</button>
          <span class="dm-hint">B 站公开弹幕免配置；弹弹play / 多个自建 danmu_api 可在设置里补充；也可导入 B 站 XML 或 JSON 弹幕文件兜底。</span>
        </div>
      </div>
    </div>`;
  }

  // ---------- history & media session ----------

  async maybeAutoSubtitle() {
    if (this.isLive) return;
    const s = this.settings().subtitle;
    if (!s || !s.auto) return;
    if (!this.item || this.sub.searched || this.sub.loading) return;
    if (this.currentKey === this.sub.autoKey) return;
    this.sub.autoKey = this.currentKey;
    await this.runSubtitleSearch({ auto: true });
  }

  async runSubtitleSearch({ auto = false } = {}) {
    if (!this.item || this.closed) return;
    const s = this.settings();
    const token = ++this.tokens.search;
    const myPlay = this.tokens.play;
    let title = this.sub.queryTitle?.trim();
    let season = this.sub.querySeason !== '' ? Number(this.sub.querySeason) : 0;
    let episode = this.sub.queryEpisode !== '' ? Number(this.sub.queryEpisode) : 0;
    if (!this.sub.searched || auto) {
      const g = this.guessEpisodeNumbers();
      if (!this.sub.querySeason && !this.sub.queryEpisode) { season = g.season; episode = g.episode; }
      title = title || this.item.title;
    }
    if (!this.sub.queryTitle) this.sub.queryTitle = title;
    if (this.sub.querySeason === '') this.sub.querySeason = season ? String(season) : '';
    if (this.sub.queryEpisode === '') this.sub.queryEpisode = episode ? String(episode) : '';
    const epName = this.lines[this.lineIndex]?.episodes?.[this.epIndex]?.name || '';
    Object.assign(this.sub, { loading: true, searched: true, error: '', candidates: auto ? this.sub.candidates : [] });
    if (this.sheet === 'subs') this.renderSheet();
    try {
      const res = await api.subtitleSearch({
        title, year: this.item.year || '', season: season || 0, episode: episode || 0,
        release: this.item.originalTitle || '', fileName: epName,
        languages: s.subtitle.languages || ['zh-cn', 'zh-tw', 'en'],
        threshold: s.subtitle.threshold || 55,
      });
      if (this.closed || token !== this.tokens.search) return;
      this.sub.loading = false;
      this.sub.configured = !!res.configured;
      this.sub.candidates = Array.isArray(res.candidates) ? res.candidates : [];
      this.sub.autoId = res.autoId || '';
      this.sub.message = res.message || '';
      if (auto && res.configured && s.subtitle.autoDownload && res.autoId && token === this.tokens.search) {
        // Try the auto pick first, then the next best candidates: some public
        // entries turn out to be placeholder uploads, so one retry chain avoids
        // stopping the auto-load on a dead candidate.
        const first = this.sub.candidates.find(c => c.id === res.autoId) || this.sub.candidates[0];
        const ordered = first ? [first, ...this.sub.candidates.filter(c => c.id !== first.id)] : [];
        for (let i = 0; i < ordered.length && i < 4; i++) {
          if (this.closed || token !== this.tokens.search || myPlay !== this.tokens.play) break;
          const ok = await this.loadCandidate(ordered[i], { auto: true, playToken: myPlay, silentError: true });
          if (ok) break;
        }
      } else if (auto && res.configured && !this.sub.candidates.length) {
        // Silent when nothing matched automatically; the sheet explains it if opened.
      }
      if (this.sheet === 'subs') this.renderSheet();
    } catch (e) {
      if (this.closed || token !== this.tokens.search) return;
      this.sub.loading = false;
      this.sub.searched = true;
      this.sub.error = e.message || '字幕搜索失败';
      if (!auto) toast(this.sub.error, 'err');
      if (this.sheet === 'subs') this.renderSheet();
    }
  }

  manualSubtitleSearch() {
    const o = this.overlay; if (!o) return;
    this.sub.queryTitle = o.querySelector('#mj-sub-title')?.value?.trim() || this.item.title;
    this.sub.querySeason = o.querySelector('#mj-sub-season')?.value?.trim() || '';
    this.sub.queryEpisode = o.querySelector('#mj-sub-episode')?.value?.trim() || '';
    this.sub.searched = false;
    this.runSubtitleSearch({ auto: false });
  }

  goSubtitleSettings() {
    this.close();
    if (this.opts.onOpenSettings) this.opts.onOpenSettings();
  }

  async useCandidate(id) {
    const c = this.sub.candidates.find(x => x.id === id);
    if (!c) return;
    if (this.sub.current && this.sub.current.id === id) return;
    await this.loadCandidate(c, { auto: false });
  }

  async loadCandidate(c, { auto = false, playToken = this.tokens.play, silentError = false } = {}) {
    const dlToken = ++this.tokens.download;
    const btn = this.overlay?.querySelector(`[data-id="${CSS.escape(c.id)}"]`);
    if (btn) { btn.disabled = true; btn.textContent = '准备中…'; }
    try {
      const res = await api.subtitleDownload(c.fileId || String(c.id).replace(/^os-/, ''), c.fileName || '');
      if (this.closed || dlToken !== this.tokens.download || playToken !== this.tokens.play) return false;
      const r = await fetch(res.url);
      if (!r.ok) throw new Error('读取字幕文件失败');
      const vtt = await r.text();
      if (this.closed || dlToken !== this.tokens.download) return false;
      const label = `${c.languageLabel || c.language} · ${c.format?.toUpperCase?.() || ''}`.replace(/ ·\s*$/, '');
      this.attachSubtitle(vtt, label, c.id, c);
      if (auto) this.setStatus(`已自动匹配字幕：${label}（${c.score} 分）`, 3200);
      else toast(`已加载字幕：${label}`, 'ok');
      return true;
    } catch (e) {
      if (!this.closed && !silentError) toast(e.message || '字幕下载失败', 'err');
      return false;
    } finally {
      if (this.sheet === 'subs') this.renderSheet();
    }
  }

  async onLocalSubtitleFile(file) {
    if (!file) return;
    if (file.size > 8 * 1024 * 1024) { toast('字幕文件超过 8 MB', 'warn'); return; }
    try {
      const buf = await file.arrayBuffer();
      const res = await api.subtitleConvert(file.name, b64FromBuffer(buf));
      if (!res.vtt) throw new Error('字幕转换失败');
      this.attachSubtitle(res.vtt, file.name, 'local', null);
      toast(`已加载本地字幕：${file.name}`, 'ok');
    } catch (e) { toast(e.message || '字幕转换失败', 'err'); }
  }

  attachSubtitle(vtt, label, id, candidate) {
    this.destroySubtitle();
    this.sub.vtt = vtt;
    this.sub.offset = 0;
    this.sub.current = { id, label, candidate: candidate || null };
    this.applySubtitle(true);
    this.updateSubtitleButton();
    if (this.overlay?.querySelector('#mj-dot')) this.overlay.querySelector('#mj-dot').classList.add('is-on');
    if (this.sheet === 'subs') this.renderSheet();
  }

  applySubtitle(first = false) {
    const v = this.video; if (!v || !this.sub.vtt) return;
    if (this.sub.track) { try { this.sub.track.remove(); } catch {} this.sub.track = null; }
    if (this.sub.blobUrl) { try { URL.revokeObjectURL(this.sub.blobUrl); } catch {} this.sub.blobUrl = ''; }
    const text = shiftVTT(this.sub.vtt, this.sub.offset || 0);
    const blob = new Blob([text], { type: 'text/vtt;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    this.sub.blobUrl = url;
    const track = document.createElement('track');
    track.kind = 'subtitles';
    track.label = this.sub.current?.label || '字幕';
    track.srclang = 'zh';
    track.default = true;
    track.src = url;
    track.addEventListener('load', () => {
      try { track.track.mode = 'showing'; } catch {}
      // Disable any previous tracks.
      for (let i = 0; i < v.textTracks.length; i++) v.textTracks[i].mode = v.textTracks[i] === track.track ? 'showing' : 'disabled';
    });
    v.appendChild(track);
    this.sub.track = track;
    try { setTimeout(() => { if (track.track) { track.track.mode = 'showing'; } }, 30); } catch {}
  }

  destroySubtitle(silent = false) {
    const st = this.sub;
    if (!st) return;
    if (st.track) { try { st.track.remove(); } catch {} st.track = null; }
    if (st.blobUrl) { try { URL.revokeObjectURL(st.blobUrl); } catch {} st.blobUrl = ''; }
    if (silent) return;
    st.current = null; st.vtt = ''; st.offset = 0;
    if (this.overlay?.querySelector('#mj-subbtn')) this.updateSubtitleButton();
  }

  closeSubtitle() {
    this.destroySubtitle(false);
    this.setStatus('已关闭字幕', 1400);
    if (this.sheet === 'subs') this.renderSheet();
  }

  shiftSubtitle(delta) {
    if (!this.sub.vtt) return;
    this.sub.offset = clamp((this.sub.offset || 0) + delta, -30, 30);
    this.applySubtitle();
    if (this.sheet === 'subs') this.renderSheet();
    this.setStatus(`字幕延迟 ${this.sub.offset > 0 ? '+' : ''}${this.sub.offset.toFixed(1)} 秒`, 1400);
  }

  // ---------- sheets ----------
  openSheet(name) {
    if (name && this.isError) { /* allow sources sheet from error card */ }
    this.toggleQualityMenu(false);
    this.sheet = name || null;
    this.sheetError = '';
    if (this.overlay) {
      this.overlay.querySelectorAll('.p-sheet').forEach(el => el.remove());
      this.overlay.classList.remove('is-idle');
    }
    if (!name) { this.scheduleIdle(800); return; }
    this.renderSheet();
    if (name === 'danmaku') { this.maybeFetchDanmaku(); this.loadDanmakuCandidates(); }
    if (name === 'subs' && !this.sub.searched && !this.sub.loading) {
      const g = this.guessEpisodeNumbers();
      if (!this.sub.queryTitle) this.sub.queryTitle = this.item.title;
      if (!this.sub.querySeason && g.season) this.sub.querySeason = String(g.season);
      if (!this.sub.queryEpisode && g.episode) this.sub.queryEpisode = String(g.episode);
      if (!this.sub.autoKey) {
        // Opening the panel always triggers a search: a key is optional now,
        // the keyless provider answers without any configuration.
        this.runSubtitleSearch({ auto: !this.sub.searched });
      }
    }
  }

  renderSheet() {
    const root = this.overlay?.querySelector('#mj-sheet-root');
    if (!root) return;
    const name = this.sheet;
    if (!name) { root.innerHTML = ''; return; }
    let html = '';
    if (name === 'subs') html = this.sheetSubs();
    else if (name === 'eps') html = this.sheetEps();
    else if (name === 'sources') html = this.sheetSources();
    else if (name === 'danmaku') html = this.sheetDanmaku();
    root.innerHTML = html;
    const file = root.querySelector('#mj-sub-file');
    if (file) file.addEventListener('change', () => { const f = file.files?.[0]; if (f) this.onLocalSubtitleFile(f); file.value = ''; });
    const titleInput = root.querySelector('#mj-sub-title');
    if (titleInput) titleInput.addEventListener('keydown', e => { if (e.key === 'Enter') { e.preventDefault(); this.manualSubtitleSearch(); } });
    const dmFile = root.querySelector('#mj-dm-file');
    if (dmFile) dmFile.addEventListener('change', () => { const f = dmFile.files?.[0]; if (f) this.onLocalDanmakuFile(f); dmFile.value = ''; });
    if (name === 'danmaku') this.bindDanmakuSheet(root);
  }

  sheetSubs() {
    const st = this.sub;
    const configured = st.configured !== null && st.configured !== undefined ? st.configured : (this.opts.isSubtitleConfigured ? this.opts.isSubtitleConfigured() : false);
    let html = `
      <div class="p-sheet" role="dialog" aria-label="智能字幕">
        <div class="p-sheet-head">
          <div><div class="p-sheet-title">智能字幕</div><div class="p-sheet-sub">按片名、年份、集数与版本自动打分匹配</div></div>
          <button class="p-sheet-close" data-p="close-sheet" aria-label="关闭">${icon('x', 18)}</button>
        </div>
        <div class="p-sheet-body">`;
    if (st.current) {
      html += `<div class="sub-summary">${icon('captions', 15)}<span>当前字幕：<b>${esc(st.current.label)}</b>${st.offset ? ` · 延迟 ${st.offset > 0 ? '+' : ''}${st.offset.toFixed(1)}s` : ''}</span></div>`;
    }
    html += `
          <label class="p-label" for="mj-sub-title">片名</label>
          <input class="p-input" id="mj-sub-title" type="text" value="${esc(st.queryTitle || this.item.title || '')}" placeholder="用于搜索字幕的片名" autocomplete="off">
          <div class="p-form-row">
            <div><label class="p-label" for="mj-sub-season">季（剧集）</label><input class="p-input" id="mj-sub-season" type="number" min="0" max="99" value="${esc(st.querySeason || '')}" placeholder="—"></div>
            <div><label class="p-label" for="mj-sub-episode">集（剧集）</label><input class="p-input" id="mj-sub-episode" type="number" min="0" max="999" value="${esc(st.queryEpisode || '')}" placeholder="—"></div>
          </div>
          <div class="p-sheet-foot" style="border-top:0;padding:12px 0 4px;background:none">
            <button class="p-link-btn is-on" data-p="sub-search" ${st.loading ? 'disabled' : ''}>${icon('refresh', 14)} ${st.loading ? '正在匹配…' : '开始匹配'}</button>
            <button class="p-link-btn" data-p="sub-local">${icon('folder', 14)} 加载本地字幕</button>
            <input type="file" id="mj-sub-file" class="is-hidden" accept=".srt,.vtt,.ass,.ssa">
          </div>`;
    if (st.loading) {
      html += `<div class="sub-loading"><div class="spinner"></div><span>正在检索并打分字幕…</span></div>`;
    } else if (st.error) {
      html += `<div class="sub-note" style="color:#F0A58C">${esc(st.error)}</div>`;
    } else if (!configured && st.configured === false) {
      html += `<div class="sub-note"><b>字幕源暂时不可用</b><br>可以重试，或在「设置 → 字幕」填入 OpenSubtitles API Key 使用官方多语言库；也可以先加载本地字幕文件。<br><button data-p="sub-settings">去设置里填写 Key →</button></div>`;
    } else if (st.searched && !st.candidates.length) {
      html += `<div class="sub-note">${esc(st.message || '没有找到足够匹配的字幕。可以简化片名后重试，或加载本地字幕文件。')}</div>`;
    } else if (st.candidates.length) {
      if (st.autoId) {
        const best = st.candidates.find(c => c.id === st.autoId);
        if (best) html += `<div class="sub-note" style="margin-bottom:10px">${icon('shield', 13)} 自动推荐：<b>${esc(best.label)} · ${esc(best.languageLabel)}</b>（${best.score} 分）。分数由标题、语言、集数、年份与版本信息综合计算。</div>`;
      }
      for (const c of st.candidates) {
        const current = st.current && st.current.id === c.id;
        const warnWords = /机翻|不一致|可能|听障|仅外语|非首选/;
        html += `
          <div class="sub-item ${current ? 'is-current' : ''}">
            <div class="sub-top">
              <div class="sub-score ${c.score >= 80 ? 'is-high' : ''}">${Math.round(c.score)}<small>${esc(c.label || '')}</small></div>
              <div class="sub-main">
                <div class="sub-name">${esc(c.fileName || c.title || '未命名字幕')}</div>
                <div class="sub-meta"><span class="lang">${esc(c.languageLabel || c.language)}</span><span class="fmt">${esc((c.format || '').toUpperCase())}</span>${c.provider ? `<span>${esc(subProviderName(c.provider))}</span>` : ''}${c.release ? `<span>${esc(c.release)}</span>` : ''}${c.downloads ? `<span>${fmtCount(c.downloads)} 次下载</span>` : ''}</div>
                ${(c.reasons || []).length ? `<div class="sub-reasons">${c.reasons.slice(0, 6).map(r => `<span class="sub-reason ${warnWords.test(r) ? 'warn' : ''}">${esc(r)}</span>`).join('')}</div>` : ''}
              </div>
              <button class="sub-use ${current ? 'is-current' : ''}" data-p="sub-use" data-id="${esc(c.id)}">${current ? '使用中' : '使用'}</button>
            </div>
          </div>`;
      }
    } else {
      html += `<div class="sub-note">点击「开始匹配」，catTV会按当前片名、年份和集数检索字幕，并按匹配度排序。也可以在播放器里随时加载本地 <b>.srt / .vtt / .ass</b> 字幕。</div>`;
    }
    html += `</div>`;
    if (st.current) {
      html += `<div class="p-sheet-foot">
        <button class="p-link-btn" data-p="sub-shift" data-delta="-0.5">字幕 −0.5s</button>
        <button class="p-link-btn" data-p="sub-shift" data-delta="0.5">字幕 +0.5s</button>
        <button class="p-link-btn" data-p="sub-off">${icon('x', 13)} 关闭字幕</button>
      </div>`;
    }
    html += `</div>`;
    return html;
  }

  sheetEps() {
    const li = clamp(this.sheetLine, 0, this.lines.length - 1);
    const line = this.lines[li];
    const tabs = this.lines.map((l, i) => `<button class="ep-tab ${i === li ? 'is-active' : ''}" data-p="ep-line" data-line="${i}">${esc(l.from)}</button>`).join('');
    const eps = line.episodes.map((ep, i) => {
      const cur = li === this.lineIndex && i === this.epIndex;
      return `<button class="ep-item ${cur ? 'is-current' : ''}" data-p="ep-play" data-line="${li}" data-ep="${i}" title="${esc(ep.name)}"><span>${esc(ep.name)}</span>${cur ? '<em>播放中</em>' : ''}</button>`;
    }).join('');
    return `
      <div class="p-sheet" role="dialog" aria-label="选集">
        <div class="p-sheet-head">
          <div><div class="p-sheet-title">选集</div><div class="p-sheet-sub">${esc(line.from)} · 共 ${line.episodes.length} 个${line.episodes.length > 1 ? '剧集' : '资源'}</div></div>
          <button class="p-sheet-close" data-p="close-sheet" aria-label="关闭">${icon('x', 18)}</button>
        </div>
        <div class="p-sheet-body">
          <div class="ep-tabs">${tabs}</div>
          <div class="ep-list">${eps}</div>
        </div>
      </div>`;
  }

  sheetSources() {
    const alts = this.alternatives || [];
    const curLine = this.lines[this.lineIndex];
    let html = `
      <div class="p-sheet" role="dialog" aria-label="切换片源">
        <div class="p-sheet-head">
          <div><div class="p-sheet-title">切换片源</div><div class="p-sheet-sub">${alts.length ? `搜索到 ${alts.length} 个片源，换一个试试通常更快` : '当前影片只有一个片源'}</div></div>
          <button class="p-sheet-close" data-p="close-sheet" aria-label="关闭">${icon('x', 18)}</button>
        </div>
        <div class="p-sheet-body">
          <div class="src-item is-current">
            <div class="src-item-main"><div class="src-item-name">${esc(this.item.sourceName || this.item.source)}</div><div class="src-item-meta">当前片源 · ${esc(curLine?.from || '')} · ${this.lines.length} 条线路</div></div>
            <span class="pill pill-accent">播放中</span>
          </div>`;
    for (const alt of alts) {
      const cur = alt.source === this.item.source && alt.id === this.item.id;
      if (cur) continue;
      html += `
          <button class="src-item" data-p="src-pick" data-source="${esc(alt.source)}">
            <div class="src-item-main"><div class="src-item-name">${esc(alt.sourceName || alt.source)}</div><div class="src-item-meta">${esc([alt.year, alt.type, alt.remarks].filter(Boolean).join(' · ') || '点击切换到此片源')}</div></div>
            <span class="pill">切换 ${icon('chevron-right', 12)}</span>
          </button>`;
    }
    if (!alts.length) {
      html += `<div class="sub-note" style="margin-top:10px">在搜索结果页会并行查询所有片源；从那里打开影片时，同一部片的不同来源会自动汇总到这里。</div>`;
    }
    html += `
          <div class="sub-note" style="margin-top:12px">当前线路列表</div>`;
    this.lines.forEach((l, i) => {
      html += `<button class="src-item ${i === this.lineIndex ? 'is-current' : ''}" data-p="ep-play" data-line="${i}" data-ep="0">
        <div class="src-item-main"><div class="src-item-name">${esc(l.from)}</div><div class="src-item-meta">${l.episodes.length} 个${l.episodes.length > 1 ? '剧集' : '资源'}</div></div>
        ${i === this.lineIndex ? '<span class="pill pill-accent">当前线路</span>' : `<span class="pill">播放 ${icon('chevron-right', 12)}</span>`}
      </button>`;
    });
    html += `</div></div>`;
    return html;
  }

  // ---------- history & media session ----------
  persistHistory(force = false, nearEnd = false) {
    if (!this.video || !this.item || this.closed) return;
    if (this.isLive || this.item.source === 'live') return; // IPTV channels do not belong in continue-watching
    const d = this.video.duration;
    if (!Number.isFinite(d) || d <= 0) return;
    const line = this.lines[this.lineIndex]; const ep = line?.episodes?.[this.epIndex];
    if (!line || !ep) return;
    let pos = this.video.currentTime || 0;
    if (nearEnd) pos = Math.max(0, d - 1);
    const entry = {
      item: this.detail, source: this.item.source, line: line.from, episode: this.epIndex, episodeName: ep.name,
      url: ep.url, position: pos, duration: d,
    };
    if (this.opts.onPersistHistory) this.opts.onPersistHistory(entry, force);
  }

  bindMediaSession() {
    try {
      if (!('mediaSession' in navigator) || !this.item) return;
      if (window.MediaMetadata) {
        navigator.mediaSession.metadata = new MediaMetadata({
          title: this.item.title || '', artist: this.item.sourceName || 'catTV',
          album: this.lines[this.lineIndex]?.episodes?.[this.epIndex]?.name || '',
          artwork: this.item.poster && this.item.poster.startsWith('/') ? [{ src: location.origin + this.item.poster, sizes: '480x720', type: 'image/svg+xml' }] : [],
        });
      }
      navigator.mediaSession.setActionHandler('play', () => this.video?.play?.().catch(() => {}));
      navigator.mediaSession.setActionHandler('pause', () => this.video?.pause?.());
      navigator.mediaSession.setActionHandler('seekbackward', () => this.seekBy(-10));
      navigator.mediaSession.setActionHandler('seekforward', () => this.seekBy(10));
    } catch {}
  }

  // ---------- seek preview thumbnail (second muted decoder, lazy) ----------
  previewLabel() {
    const types = String(this.item?.type || '').split(/[\/,，、\s]+/).map(s => s.trim()).filter(Boolean);
    const skip = new Set(['电影', '电视剧', '动漫', '综艺', '纪录片', '短剧', '动画', '国产剧', '连续剧', '剧集']);
    const genre = types.find(t => !skip.has(t));
    if (genre) return genre;
    return this.lines?.[this.lineIndex]?.episodes?.[this.epIndex]?.name || '正片';
  }

  // Keep the preview decoder *playing* (muted, lowest bitrate) while the
  // bubble is open. A paused hls.js instance left currentTime pending in
  // "seeking" for tens of seconds on real CDN streams, so the bubble only ever
  // showed the poster fallback; a playing instance fetches the target
  // fragment immediately.
  keepThumbAwake() {
    const tv = this._thumb;
    if (!tv) return;
    clearTimeout(this._thumbPauseTimer);
    this._thumbPauseTimer = 0;
    if (tv.paused) { try { const p = tv.play(); if (p && p.catch) p.catch(() => {}); } catch {} }
  }

  // Pause the decoder 1.2 s after the bubble closes so it stops pulling the
  // stream in the background.
  sleepThumbSoon() {
    clearTimeout(this._thumbPauseTimer);
    this._thumbPauseTimer = setTimeout(() => {
      this._thumbPauseTimer = 0;
      const pv = this.overlay?.querySelector('#mj-seek-preview');
      if ((!pv || pv.hidden) && !this._seeking) { try { this._thumb?.pause(); } catch {} }
    }, 1200);
  }

  requestSeekThumb(t) {
    if (this.isLive || !this._mediaUrl || !this.overlay) return;
    this._thumbWanted = t;
    const pv = this.overlay.querySelector('#mj-seek-preview');
    const tv = this._thumb;
    if (!tv) {
      if (!this._thumbInitTimer) {
        this._thumbInitTimer = setTimeout(() => { this._thumbInitTimer = 0; this.initSeekThumb(); }, 40);
      }
      return;
    }
    this.keepThumbAwake();
    // Show the loading veil whenever the frame in hand is not the requested
    // one, so a stale frame is never mistaken for the target position.
    const drawn = this._thumbDrawnAt;
    if (pv && !(drawn != null && Math.abs(drawn - t) <= 1.25)) pv.classList.add('is-loading');
    // Debounce: seeking the decoder for every intermediate drag position kept
    // aborting its fragment load, so the bubble froze on the first frame.
    // Only settle on the final position, then seek once.
    clearTimeout(this._thumbSettleTimer);
    this._thumbSettleTimer = setTimeout(() => {
      this._thumbSettleTimer = 0;
      this.pumpSeekThumb();
    }, 70);
    this.pumpSeekThumb(true); // paint immediately if a matching frame is ready
  }

  // A second muted decoder used only for the preview bubble. Created lazily
  // (or warmed 1.5 s after playback starts). hls.js VOD fragments arrive
  // asynchronously and currentTime flips to the pending target immediately, so
  // painting must wait until seeking===false and readyState>=2 — otherwise the
  // canvas kept the previous frame forever.
  initSeekThumb() {
    if (this._thumb || this.closed || !this._mediaUrl || !this.overlay) return;
    const tv = document.createElement('video');
    tv.className = 'seek-thumb-video';
    tv.muted = true; tv.defaultMuted = true; tv.playsInline = true; tv.preload = 'auto';
    tv.setAttribute('aria-hidden', 'true');
    for (const ev of ['loadedmetadata', 'loadeddata', 'canplay', 'canplaythrough', 'seeked', 'timeupdate', 'progress']) {
      tv.addEventListener(ev, () => this.pumpSeekThumb());
    }
    tv.addEventListener('error', () => { this._thumbFailed = true; });
    this.overlay.appendChild(tv);
    this._thumb = tv;
    const url = this._mediaUrl;
    const useHls = this._mediaIsHls && window.Hls && window.Hls.isSupported() && !androidNativeHls();
    if (useHls) {
      try {
        const th = new window.Hls({
          enableWorker: true,
          autoStartLoad: true,
          startLevel: 0,
          capLevelToPlayerSize: false,
          lowLatencyMode: false,
          maxBufferLength: 4,
          backBufferLength: 0,
          maxMaxBufferLength: 8,
          maxBufferSize: 10 * 1000 * 1000,
          testBandwidth: false,
          startFragPrefetch: true,
          manifestLoadingTimeOut: 6000,
          manifestLoadingMaxRetry: 2,
          levelLoadingTimeOut: 6000,
          levelLoadingMaxRetry: 2,
          fragLoadingTimeOut: 12000,
          fragLoadingMaxRetry: 4,
          fragLoadingRetryDelay: 300,
        });
        this._thumbHls = th;
        th.on(window.Hls.Events.MEDIA_ATTACHED, () => { try { th.loadSource(url); } catch {} });
        th.on(window.Hls.Events.MANIFEST_PARSED, () => {
          // Lock the preview decoder to the lowest bitrate renditions: only
          // a handful of fragments are fetched per hover, so quality does not
          // matter but bandwidth and decode time do.
          try {
            const lv = th.levels || [];
            let idx = 0, min = Infinity;
            lv.forEach((l, i) => { const b = l.bandwidth || l.bitrate || 0; if (b > 0 && b < min) { min = b; idx = i; } });
            if (lv.length > 1) th.currentLevel = idx;
          } catch {}
          this._thumbReady = true;
          this.keepThumbAwake();
          this.pumpSeekThumb();
        });
        th.on(window.Hls.Events.ERROR, (_e, d) => { if (d && d.fatal) this._thumbFailed = true; });
        th.attachMedia(tv);
      } catch { this._thumbFailed = true; }
    } else {
      tv.src = url;
      try { tv.load(); } catch {}
    }
    if (this._thumbPoll) clearInterval(this._thumbPoll);
    this._thumbPoll = setInterval(() => this.pumpSeekThumb(), 170);
    this.keepThumbAwake();
    if (this._thumbWanted != null) this.pumpSeekThumb();
  }

  pumpSeekThumb(paintOnly = false) {
    const tv = this._thumb;
    const wanted = this._thumbWanted;
    if (!tv || this.closed || wanted == null || this._thumbFailed) return;
    if (tv.readyState < 1) return; // no metadata yet
    const d = tv.duration;
    if (!Number.isFinite(d) || d <= 0) return;
    const target = Math.min(Math.max(wanted, 0), Math.max(0, d - 0.2));
    // The frame for this target is already on the canvas: let the decoder play
    // on instead of dragging its playhead back to the target each tick.
    if (this._thumbDrawnAt != null && Math.abs(this._thumbDrawnAt - target) <= 1.25) return;
    const cur = tv.currentTime || 0;
    if (Math.abs(cur - target) > 0.5) {
      if (paintOnly) return;
      const now = performance.now();
      if (now - (this._thumbLastSeek || 0) < 130) return;
      this._thumbLastSeek = now;
      this._thumbDrawnAt = null;
      try { tv.currentTime = target; } catch {}
      this.keepThumbAwake();
      return;
    }
    if (tv.seeking || tv.readyState < 2 || !tv.videoWidth) return;
    this.paintSeekFrame();
  }

  // Draw on the next presented frame when supported (most accurate after a
  // seek); the short timeout covers browsers that never deliver the callback
  // while paused. rVFC reports the media time of the frame actually on screen:
  // right after a seek Chromium can present the previous frame once more, so a
  // frame whose mediaTime is not near the target is rejected and we wait for
  // the next presented one instead of painting a stale picture.
  paintSeekFrame() {
    const tv = this._thumb;
    const target = this._thumbWanted;
    if (!tv || tv.seeking || tv.readyState < 2 || target == null) return;
    const retry = () => {
      clearTimeout(this._thumbRetryTimer);
      this._thumbRetryTimer = setTimeout(() => {
        this._thumbRetryTimer = 0;
        if (this.closed || !this._thumb || this._thumb !== tv) return;
        this.paintSeekFrame();
      }, 70);
    };
    const finish = (mediaTime) => {
      if (!this._thumb || this._thumb !== tv || this.closed) return;
      if (tv.seeking || tv.readyState < 2) return;
      const pos = tv.currentTime || 0;
      if (Number.isFinite(mediaTime)) {
        if (Math.abs(mediaTime - target) > 1.25) {
          if (!tv.paused) retry(); // keep polling presented frames until the new one arrives
          return;
        }
        this.drawSeekThumb(mediaTime);
        return;
      }
      if (Math.abs(pos - target) > 1.25) { if (!tv.paused) retry(); return; }
      this.drawSeekThumb(pos);
    };
    if (typeof tv.requestVideoFrameCallback === 'function') {
      let done = false;
      const once = (_now, meta) => {
        if (done) return;
        done = true;
        clearTimeout(timer);
        finish(meta && Number.isFinite(meta.mediaTime) ? meta.mediaTime : NaN);
      };
      const timer = setTimeout(() => {
        if (done) return;
        done = true;
        finish(NaN);
      }, 320);
      try { tv.requestVideoFrameCallback(once); } catch { once(0, null); }
    } else {
      finish(NaN);
    }
  }

  drawSeekThumb(posOverride) {
    const tv = this._thumb;
    const canvas = this.overlay?.querySelector('#mj-seek-canvas');
    if (!tv || !canvas || tv.seeking || tv.readyState < 2 || !tv.videoWidth) return;
    const pos = Number.isFinite(posOverride) ? posOverride : (tv.currentTime || 0);
    if (this._thumbWanted != null && Math.abs(pos - this._thumbWanted) > 1.25) return;
    try {
      const ctx = canvas.getContext('2d');
      ctx.drawImage(tv, 0, 0, canvas.width, canvas.height);
      canvas.classList.add('has-frame');
      this._thumbDrawnAt = pos;
      this.overlay?.querySelector('#mj-seek-preview')?.classList.remove('is-loading');
    } catch {}
  }

  destroySeekThumb() {
    if (this._thumbInitTimer) { clearTimeout(this._thumbInitTimer); this._thumbInitTimer = 0; }
    if (this._thumbWarmTimer) { clearTimeout(this._thumbWarmTimer); this._thumbWarmTimer = 0; }
    if (this._thumbSettleTimer) { clearTimeout(this._thumbSettleTimer); this._thumbSettleTimer = 0; }
    if (this._thumbPoll) { clearInterval(this._thumbPoll); this._thumbPoll = 0; }
    if (this._thumbTimer) { clearTimeout(this._thumbTimer); this._thumbTimer = 0; }
    if (this._thumbPauseTimer) { clearTimeout(this._thumbPauseTimer); this._thumbPauseTimer = 0; }
    if (this._thumbRetryTimer) { clearTimeout(this._thumbRetryTimer); this._thumbRetryTimer = 0; }
    if (this._previewHideTimer) { clearTimeout(this._previewHideTimer); this._previewHideTimer = 0; }
    if (this._thumbHls) { try { this._thumbHls.destroy(); } catch {} this._thumbHls = null; }
    if (this._thumb) {
      const tv = this._thumb; this._thumb = null;
      try { tv.pause(); tv.removeAttribute('src'); tv.load(); tv.remove(); } catch {}
    }
    this._thumbReady = false;
    this._thumbFailed = false;
    this._thumbWanted = null;
    this._thumbDrawnAt = null;
    this._thumbLastSeek = 0;
    this._thumbWarmTimer = 0;
    const c = this.overlay?.querySelector('#mj-seek-canvas');
    if (c) { c.classList.remove('has-frame'); try { c.getContext('2d').clearRect(0, 0, c.width, c.height); } catch {} }
    const p = this.overlay?.querySelector('#mj-seek-preview');
    if (p) { p.hidden = true; p.classList.remove('is-loading'); }
  }

  seekBy(delta) {
    const v = this.video; if (!v || !Number.isFinite(v.duration)) return;
    const t = clamp((v.currentTime || 0) + delta, 0, Math.max(0, v.duration - 0.2));
    try { v.currentTime = t; } catch {}
    this.setStatus(`${delta > 0 ? '快进' : '后退'} ${Math.abs(delta)} 秒`, 1100);
    this.showControls(); this.scheduleIdle();
  }

  destroyHls() {
    if (this.hls) {
      try { this.hls.destroy(); } catch {}
      this.hls = null;
    }
    this.setQualityLevels([]);
    this.toggleQualityMenu(false);
    this._recoveredMedia = false;
  }

  // Keyboard shortcuts. Matching uses KeyboardEvent.code as a fallback so the
  // keys keep working while a Chinese IME is active (where e.key is
  // "Process"/"Unidentified"), which is what made shortcuts feel dead before.
  // ---------- lock / mini window / picture-in-picture ----------
  setLocked(v) {
    if (this.closed) return;
    this.locked = !!v;
    const o = this.overlay; if (!o) return;
    if (this.locked) { this.openSheet(null); this.hideAd(); }
    o.classList.toggle('is-locked', this.locked);
    const btn = o.querySelector('#mj-lock');
    if (btn) {
      btn.innerHTML = icon(this.locked ? 'lock' : 'unlock', 18);
      btn.title = this.locked ? '解锁操作 (L)' : '锁定操作 (L)';
      btn.classList.toggle('is-on', this.locked);
    }
    if (this.locked) {
      o.classList.remove('is-idle');
      this.setStatus('已锁定操作，点击右上角的锁或按 L 解锁', 2000);
    } else {
      this.setStatus('已解除锁定', 1400);
      this.scheduleIdle();
    }
  }

  notifyNativePlaying(playing) {
    try {
      if (window.CatTVNative && typeof window.CatTVNative.setPlaying === 'function') {
        window.CatTVNative.setPlaying(!!playing && !this.closed);
      }
    } catch {}
  }

  setPip(inPip) {
    this.pipActive = !!inPip;
    document.documentElement.classList.toggle('is-pip', this.pipActive);
    this.updateMiniButton();
  }

  updateMiniButton() {
    const btn = this.overlay?.querySelector('#mj-mini');
    if (btn) {
      const on = !!(this.miniNative || this.miniFloating || this.pipActive);
      btn.classList.toggle('is-on', on);
      btn.title = on ? '退出小窗' : '小窗播放 (P)';
    }
  }

  // ---------- always-on-top pin ----------
  async syncPinState() {
    const win = document.documentElement.classList.contains('platform-windows');
    if (!win) { this.pinned = false; this.updatePinUI(); return; }
    try {
      const st = await api.window('state');
      if (st && st.ok && typeof st.top === 'boolean') { this.pinned = st.top; this.updatePinUI(); }
    } catch {}
  }

  updatePinUI() {
    const btn = this.overlay?.querySelector('#mj-pin');
    if (!btn) return;
    btn.classList.toggle('is-on', !!this.pinned);
    btn.innerHTML = icon(this.pinned ? 'pin-off' : 'pin', 18);
    btn.title = this.pinned ? '取消固定窗口 (T)' : '固定窗口置顶 (T)';
  }

  async togglePin() {
    if (this.closed) return;
    const res = await api.window('top').catch(() => null);
    if (!res || !res.ok || typeof res.top !== 'boolean') { toast('当前环境不支持固定窗口', 'warn'); return; }
    this.pinned = res.top;
    this.updatePinUI();
    this.setStatus(this.pinned ? '窗口已固定置顶，切换到其它窗口时仍保持在最前' : '已取消固定，窗口恢复正常层级', 1700);
    this.showControls();
    this.scheduleIdle();
  }

  async toggleMini() {
    if (this.closed) return;
    // 1) Android app: native Picture-in-Picture through the JS bridge.
    if (window.CatTVNative && typeof window.CatTVNative.enterPip === 'function') {
      try {
        const supported = typeof window.CatTVNative.isPipSupported !== 'function' || window.CatTVNative.isPipSupported();
        if (supported) {
          if (this.miniFloating) { this.miniFloating = false; this.overlay?.classList.remove('is-floating'); document.documentElement.classList.remove('is-floating-mini'); }
          window.CatTVNative.enterPip();
          return;
        }
      } catch {}
    }
    // 2) Desktop shell (Windows / Linux native window): real always-on-top mini window.
    const shell = document.documentElement.classList.contains('platform-windows') || document.documentElement.classList.contains('platform-linux');
    if (shell && !this.miniFloating) {
      try {
        const res = await api.window('mini').catch(() => null);
        if (res && res.ok && typeof res.mini === 'boolean') {
          this.setNativeMini(res.mini);
          return;
        }
      } catch {}
    }
    // 3) Fallback: in-page floating mini player (browser, headless, PiP-less environments).
    this.toggleFloatingMini();
  }

  setNativeMini(on) {
    if (this.closed) return;
    this.miniNative = !!on;
    document.documentElement.classList.toggle('is-mini', this.miniNative);
    if (this.miniNative) {
      if (this.pipActive === false) this.overlay?.classList.remove('is-idle');
      this.setStatus('小窗播放中 · 点「退出小窗」或按 P 还原', 2200);
    } else {
      this.setStatus('已恢复主窗口', 1400);
    }
    this.updateMiniButton();
  }

  toggleFloatingMini() {
    if (this.closed) return;
    if (this.miniNative) { this.toggleMini(); return; }
    this.miniFloating = !this.miniFloating;
    const o = this.overlay;
    if (o) {
      o.classList.toggle('is-floating', this.miniFloating);
      if (this.miniFloating) o.classList.remove('is-idle');
    }
    document.documentElement.classList.toggle('is-floating-mini', this.miniFloating);
    if (this.miniFloating) this.setStatus('小窗播放中 · 再点小窗按钮即可还原', 2200);
    else this.setStatus('已退出小窗', 1400);
    this.updateMiniButton();
  }

  onKey(e) {
    if (this.closed) return;
    const target = e.target;
    const inPlayer = !!(target && target.closest && target.closest('#mj-player'));
    const active = document.activeElement;
    const activeInPlayer = !!(active && active !== document.body && active.closest && active.closest('#mj-player'));
    // A stale text field behind the overlay (search box, settings key field)
    // must never swallow shortcuts: clear it and keep handling the key.
    if (!inPlayer && isTextEntry(active)) {
      try { active.blur(); } catch {}
    }
    // Only text entry counts as typing. Focused range sliders/buttons inside
    // the player (left behind after dragging the seek bar, clicking play, …)
    // must keep every shortcut working.
    const editing = (inPlayer && isTextEntry(target)) || (activeInPlayer && isTextEntry(active));
    // IME composition should only hide keys while typing into a text field. A
    // stuck composition flag on the page (keyCode 229 / isComposing) used to
    // kill all shortcuts until the player was reopened; elsewhere trust code/key.
    if ((e.isComposing || e.keyCode === 229) && editing) return;
    const code = e.code || '';
    const k = String(e.key || '').toLowerCase();

    if (this.locked) {
      if (k === 'l' || code === 'KeyL') { e.preventDefault(); e.stopPropagation(); this.setLocked(false); return; }
      if (k === 'escape' || k === 'esc' || code === 'Escape') {
        e.preventDefault(); e.stopPropagation();
        this.setStatus('已锁定操作，点击锁图标或按 L 解锁', 1600);
        return;
      }
      return;
    }

    if (k === 'escape' || k === 'esc' || code === 'Escape') {
      if (hasOpenModal()) return;
      if (this.qualityMenuOpen) { e.preventDefault(); e.stopPropagation(); this.toggleQualityMenu(false); return; }
      if (this.sheet) { e.preventDefault(); e.stopPropagation(); this.openSheet(null); return; }
      if (this.nativeFs) { e.preventDefault(); e.stopPropagation(); this.toggleFullscreen(); return; }
      if (document.fullscreenElement) { e.preventDefault(); e.stopPropagation(); document.exitFullscreen().catch(() => {}); return; }
      if (editing) { target.blur(); return; }
      e.preventDefault(); e.stopPropagation(); this.close(); return;
    }
    if (editing || e.ctrlKey || e.metaKey || e.altKey) return;

    if (code === 'Space' || k === ' ' || k === 'spacebar' || code === 'KeyK' || k === 'k') {
      e.preventDefault(); e.stopPropagation(); this.togglePlay(); return;
    }
    if (code === 'ArrowLeft' || k === 'arrowleft') {
      if (this.isLive) return;
      e.preventDefault(); e.stopPropagation(); this.seekBy(e.shiftKey ? -30 : -5); return;
    }
    if (code === 'ArrowRight' || k === 'arrowright') {
      if (this.isLive) return;
      e.preventDefault(); e.stopPropagation(); this.seekBy(e.shiftKey ? 30 : 5); return;
    }
    if (code === 'ArrowUp' || k === 'arrowup') {
      e.preventDefault(); e.stopPropagation();
      if (this.video) { this.video.volume = clamp(this.video.volume + 0.05, 0, 1); this.video.muted = false; }
      return;
    }
    if (code === 'ArrowDown' || k === 'arrowdown') {
      e.preventDefault(); e.stopPropagation();
      if (this.video) this.video.volume = clamp(this.video.volume - 0.05, 0, 1);
      return;
    }
    if (code === 'KeyF' || k === 'f') { e.preventDefault(); e.stopPropagation(); this.toggleFullscreen(); return; }
    if (code === 'KeyM' || k === 'm') { e.preventDefault(); e.stopPropagation(); if (this.video) this.video.muted = !this.video.muted; return; }
    if (code === 'KeyL' || k === 'l') { e.preventDefault(); e.stopPropagation(); this.setLocked(true); return; }
    if (code === 'KeyP' || k === 'p') { e.preventDefault(); e.stopPropagation(); this.toggleMini(); return; }
    if (code === 'KeyT' || k === 't') { e.preventDefault(); e.stopPropagation(); this.togglePin(); return; }
    if (code === 'KeyS' || k === 's') { if (this.isLive) return; e.preventDefault(); e.stopPropagation(); this.openSheet(this.sheet === 'subs' ? null : 'subs'); return; }
    if (code === 'KeyD' || k === 'd') { e.preventDefault(); e.stopPropagation(); this.toggleDanmaku(); return; }
  }

  syncVolumeUI() {
    const o = this.overlay, v = this.video; if (!o || !v) return;
    const mute = o.querySelector('#mj-mute');
    if (mute) {
      const name = v.muted || v.volume === 0 ? 'volume-x' : v.volume < 0.45 ? 'volume-1' : 'volume';
      mute.innerHTML = icon(name, 19);
    }
    const vol = o.querySelector('#mj-vol');
    if (vol) vol.value = String(v.muted ? 0 : v.volume);
  }
}
