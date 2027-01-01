// Lightweight canvas bullet-comment engine. Zero DOM nodes per comment, capped
// active count, lane collision avoidance, and time driven by the <video>
// clock so pause / seek / rate changes stay perfectly in sync.

function clamp(v, a, b) { return Math.max(a, Math.min(b, v)); }

export class DanmakuEngine {
  constructor(canvas, { getTime, isPaused }) {
    this.canvas = canvas;
    this.ctx = canvas.getContext('2d', { alpha: true, desynchronized: true });
    this.getTime = getTime;
    this.isPaused = isPaused;
    this.items = [];
    this.active = [];
    this.cursor = 0;
    this.opts = { opacity: 0.86, fontSize: 24, speed: 1, scroll: true, top: true, bottom: true, blockWords: [] };
    this.enabled = true;
    this.W = 0; this.H = 0; this.dpr = 1;
    this.laneH = 38; this.topPad = 82; this.usableBottom = 600;
    this.lanes = { scroll: [], top: [], bottom: [] };
    this.lastCt = 0;
    this.destroyed = false;
    this._tick = this.tick.bind(this);
    this._resize = this.resize.bind(this);
    this.ro = new ResizeObserver(this._resize);
    this.ro.observe(canvas);
    window.addEventListener('resize', this._resize);
    this.resize();
    this.raf = requestAnimationFrame(this._tick);
  }

  resize() {
    if (this.destroyed) return;
    const rect = this.canvas.getBoundingClientRect();
    const w = Math.round(rect.width), h = Math.round(rect.height);
    if (w < 10 || h < 10) return;
    this.dpr = Math.min(2, window.devicePixelRatio || 1);
    const pw = Math.round(w * this.dpr), ph = Math.round(h * this.dpr);
    if (this.canvas.width !== pw || this.canvas.height !== ph) {
      this.canvas.width = pw; this.canvas.height = ph;
    }
    this.W = w; this.H = h;
    this.resetLayout();
    this.clearActive();
    this.syncCursor(this.getTime());
  }

  resetLayout() {
    const fs = clamp(Number(this.opts.fontSize) || 24, 14, 44);
    this.laneH = Math.round(fs * 1.62);
    this.topPad = clamp(this.H * 0.085, 68, 110);
    const bottomReserve = clamp(this.H * 0.19, 96, 170);
    this.usableBottom = Math.max(this.topPad + this.laneH * 2, this.H - bottomReserve);
    const nScroll = Math.max(2, Math.floor((this.usableBottom - this.topPad) / this.laneH));
    const nFixed = Math.min(4, Math.max(1, nScroll - 1));
    this.lanes = {
      scroll: new Array(nScroll).fill(0),
      top: new Array(nFixed).fill(0),
      bottom: new Array(nFixed).fill(0),
    };
  }

  setOptions(patch = {}) {
    const before = JSON.stringify(this.opts);
    const next = { ...this.opts, ...patch };
    next.opacity = clamp(Number(next.opacity) || 0.86, 0.1, 1);
    next.fontSize = clamp(Number(next.fontSize) || 24, 14, 44);
    next.speed = clamp(Number(next.speed) || 1, 0.4, 3);
    next.blockWords = Array.isArray(next.blockWords) ? next.blockWords.filter(Boolean) : [];
    if (JSON.stringify(next) === before) return;
    const sizeChanged = next.fontSize !== this.opts.fontSize;
    this.opts = next;
    if (sizeChanged) {
      this.resetLayout();
      this.clearActive();
      this.syncCursor(this.getTime());
    }
  }

  setEnabled(on) {
    this.enabled = !!on;
    if (!this.enabled) this.clearActive();
  }

  setItems(items) {
    const arr = Array.isArray(items) ? items.filter(it => it && Number.isFinite(+it.time) && it.text).map(it => ({ ...it, time: +it.time })) : [];
    arr.sort((a, b) => a.time - b.time);
    // Keep memory bounded for giant Bilibili threads.
    this.items = arr.length > 12000 ? arr.slice(0, 12000) : arr;
    this.syncCursor(this.getTime());
  }

  addLive(item) {
    if (!item || !Number.isFinite(+item.time) || !item.text) return;
    const it = { ...item, time: +item.time };
    // Insert keeping time order.
    let lo = 0, hi = this.items.length;
    while (lo < hi) { const mid = (lo + hi) >> 1; if (this.items[mid].time <= it.time) lo = mid + 1; else hi = mid; }
    this.items.splice(lo, 0, it);
    const ct = this.getTime();
    if (it.time <= ct + 0.35) {
      if (lo < this.cursor) this.cursor++;
      if (this.enabled) this.spawn(it, Math.min(ct, it.time + 0.2), true);
    }
  }

  clearActive() {
    this.active = [];
    this.resetLanes();
  }

  resetLanes() {
    if (!this.lanes?.scroll) return;
    this.lanes.scroll.fill(0);
    this.lanes.top.fill(0);
    this.lanes.bottom.fill(0);
  }

  syncCursor(ct) {
    this.clearActive();
    if (!this.items.length) { this.cursor = 0; return; }
    const target = ct - 0.2;
    let lo = 0, hi = this.items.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (this.items[mid].time < target) lo = mid + 1; else hi = mid;
    }
    this.cursor = lo;
    this.lastCt = ct;
  }

  blocked(text) {
    const words = this.opts.blockWords || [];
    if (!words.length) return false;
    const low = String(text).toLowerCase();
    for (const w of words) {
      const ww = String(w || '').trim().toLowerCase();
      if (ww && low.includes(ww)) return true;
    }
    return false;
  }

  modeAllowed(mode) {
    if (mode === 4) return !!this.opts.bottom;
    if (mode === 5) return !!this.opts.top;
    return !!this.opts.scroll;
  }

  measure(it) {
    const fs = this.opts.fontSize;
    if (it._w && it._wSize === fs) return it._w;
    this.ctx.font = `600 ${fs}px "Microsoft YaHei UI","PingFang SC","Noto Sans SC","Microsoft YaHei",sans-serif`;
    const w = Math.ceil(this.ctx.measureText(it.text).width);
    it._w = w; it._wSize = fs;
    return w;
  }

  pickLane(lanes, ct) {
    let best = -1, bestFree = Infinity;
    for (let i = 0; i < lanes.length; i++) {
      if (lanes[i] <= ct) return i;
      if (lanes[i] < bestFree) { bestFree = lanes[i]; best = i; }
    }
    // Allow a small overlap on very crowded screens, otherwise drop.
    if (best >= 0 && bestFree - ct <= 0.45) return best;
    return -1;
  }

  spawn(it, ct, force = false) {
    if (this.active.length >= 220) return;
    const mode = it.mode === 4 ? 4 : it.mode === 5 ? 5 : 1;
    if (!force && (!this.modeAllowed(mode) || this.blocked(it.text))) return;
    if (force && (!this.modeAllowed(mode) || this.blocked(it.text))) return;
    const w = this.measure(it);
    if (w > this.W * 1.5) return; // absurdly long line
    const color = /^#[0-9a-fA-F]{6}$/.test(it.color || '') ? it.color : '#FFFFFF';
    if (mode === 1) {
      const lane = this.pickLane(this.lanes.scroll, ct);
      if (lane < 0) return;
      const dur = 8.2 / clamp(Number(this.opts.speed) || 1, 0.4, 3);
      this.lanes.scroll[lane] = ct + Math.max(0.7, dur * (w + 40) / (this.W + w));
      this.active.push({ kind: 1, text: it.text, color, w, start: ct, dur, x: this.W + 8, y: this.topPad + lane * this.laneH });
    } else {
      const lanes = mode === 5 ? this.lanes.top : this.lanes.bottom;
      const lane = this.pickLane(lanes, ct);
      if (lane < 0) return;
      const dur = 4.2;
      lanes[lane] = ct + dur + 0.2;
      const y = mode === 5
        ? this.topPad + lane * this.laneH
        : this.usableBottom - (lane + 1) * this.laneH;
      this.active.push({ kind: mode, text: it.text, color, w, start: ct, dur, x: (this.W - w) / 2, y });
    }
  }

  spawnDue(ct) {
    while (this.cursor < this.items.length && this.items[this.cursor].time <= ct + 0.03) {
      const it = this.items[this.cursor++];
      if (!it || !it.text) continue;
      if (ct - it.time > 2.2) continue; // do not flood after a stall
      const start = Math.max(it.time, ct - 0.12);
      this.spawn(it, start, false);
    }
  }

  draw(ct) {
    const ctx = this.ctx;
    if (!ctx || !this.W || !this.H) return;
    ctx.setTransform(this.dpr, 0, 0, this.dpr, 0, 0);
    ctx.clearRect(0, 0, this.W, this.H);
    const fs = this.opts.fontSize;
    ctx.font = `600 ${fs}px "Microsoft YaHei UI","PingFang SC","Noto Sans SC","Microsoft YaHei",sans-serif`;
    ctx.textBaseline = 'top';
    ctx.lineJoin = 'round';
    ctx.lineWidth = Math.max(2.4, fs / 8);
    const opacity = clamp(Number(this.opts.opacity) || 0.86, 0.1, 1);
    for (const a of this.active) {
      const elapsed = ct - a.start;
      if (elapsed < -0.05) continue;
      let x, y = a.y, alpha = opacity;
      if (a.kind === 1) {
        const p = clamp(elapsed / a.dur, 0, 1);
        x = this.W + 8 - (this.W + 8 + a.w) * p;
      } else {
        if (elapsed > a.dur) continue;
        x = a.x;
        const left = a.dur - elapsed;
        if (left < 0.35) alpha *= clamp(left / 0.35, 0, 1);
      }
      ctx.globalAlpha = alpha * 0.72;
      ctx.strokeStyle = '#000000';
      ctx.strokeText(a.text, x, y);
      ctx.globalAlpha = alpha;
      ctx.fillStyle = a.color;
      ctx.fillText(a.text, x, y);
    }
    ctx.globalAlpha = 1;
  }

  tick() {
    if (this.destroyed) return;
    this.raf = requestAnimationFrame(this._tick);
    const ct = this.getTime();
    const paused = this.isPaused();
    if (paused) {
      // Freeze the current frame; clear if the user seeked while paused.
      if (Math.abs(ct - this.lastCt) > 0.45) this.syncCursor(ct);
      this.lastCt = ct;
      return;
    }
    if (ct < this.lastCt - 0.8 || ct > this.lastCt + 2.2) this.syncCursor(ct);
    this.lastCt = ct;
    if (!this.enabled) {
      if (this.active.length) { this.clearActive(); if (this.ctx) this.ctx.clearRect(0, 0, this.canvas.width, this.canvas.height); }
      return;
    }
    this.spawnDue(ct);
    // Drop finished items.
    if (this.active.length) {
      this.active = this.active.filter(a => ct - a.start < a.dur + 0.1);
    }
    this.draw(ct);
  }

  destroy() {
    this.destroyed = true;
    cancelAnimationFrame(this.raf);
    try { this.ro.disconnect(); } catch {}
    window.removeEventListener('resize', this._resize);
    this.active = [];
    this.items = [];
    try { this.ctx?.clearRect(0, 0, this.canvas.width, this.canvas.height); } catch {}
  }
}
