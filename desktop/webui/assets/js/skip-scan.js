// Smart intro / outro detection for the player.
//
// A series reuses the same opening and ending footage on every episode, so we
// sample tiny 8x8 difference-hash frames from two episodes and look for the
// longest matching run at the head (intro) and tail (outro). Sampling runs in a
// muted off-screen decoder at a high playback rate and the lowest bitrate
// rendition, driven by the same hls.js engine as the main player.
//
// The pure helpers (hash / hamming / detectIntroOutro) have no DOM dependency
// so they can be tested in Node.

export const INTRO_WINDOW = 140; // seconds from the start that may be intro
export const OUTRO_WINDOW = 100; // seconds before the end that may be outro
export const SAMPLE_STEP = 0.9; // seconds of video between two hashes
const HAMMING_LIMIT = 14; // <= this different bits counts as the same frame

const NIBBLE_POP = [0, 1, 1, 2, 1, 2, 2, 3, 1, 2, 2, 3, 2, 3, 3, 4];

function hex8(n) {
  return (n >>> 0).toString(16).padStart(8, '0');
}

// Difference hash of a 9x8 RGBA buffer: 64 bits, one per horizontal neighbour
// comparison. Robust to brightness / bitrate / resolution changes between
// mirror encodes, which is exactly what comparing two episodes needs.
export function hashRGBA(data) {
  const gray = new Float32Array(72);
  for (let i = 0; i < 72; i++) {
    gray[i] = 0.299 * data[i * 4] + 0.587 * data[i * 4 + 1] + 0.114 * data[i * 4 + 2];
  }
  let lo = 0, hi = 0;
  for (let y = 0; y < 8; y++) {
    for (let x = 0; x < 8; x++) {
      if (gray[y * 9 + x] > gray[y * 9 + x + 1]) {
        const bit = y * 8 + x;
        if (bit < 32) lo = (lo | (1 << bit)) >>> 0;
        else hi = (hi | (1 << (bit - 32))) >>> 0;
      }
    }
  }
  return hex8(hi) + hex8(lo);
}

export function hammingHex(a, b) {
  if (!a || !b || a.length !== 16 || b.length !== 16) return 64;
  let d = 0;
  for (let i = 0; i < 16; i++) {
    const x = (parseInt(a[i], 16) ^ parseInt(b[i], 16)) & 15;
    d += NIBBLE_POP[x];
  }
  return d;
}

// Nearest [time, hash] sample to t within tol seconds. Lists are sorted.
function nearestSample(list, t, tol = 1.0) {
  if (!list || !list.length) return null;
  let lo = 0, hi = list.length - 1;
  while (lo < hi - 1) {
    const mid = (lo + hi) >> 1;
    if (list[mid][0] < t) lo = mid; else hi = mid;
  }
  let best = list[lo];
  if (Math.abs(list[hi][0] - t) < Math.abs(best[0] - t)) best = list[hi];
  return Math.abs(best[0] - t) <= tol ? best : null;
}

// detectIntroOutro compares two episode samples produced by SkipSampler:
//   { dur, intro: [[t, hash], ...], outro: [[t, hash], ...] }
// Returns { intro, outro } in seconds (0 = no shared segment found), or null
// when the samples are too thin to compare.
export function detectIntroOutro(a, b) {
  if (!a || !b || !(a.dur > 0) || !(b.dur > 0)) return null;
  if ((a.intro?.length || 0) < 8 || (b.intro?.length || 0) < 8) return null;
  const step = 0.5;

  const run = (isIntro) => {
    const la = isIntro ? a.intro : a.outro;
    const lb = isIntro ? b.intro : b.outro;
    if (!la || !lb || la.length < 6 || lb.length < 6) return 0;
    const ratio = isIntro ? 0.5 : 0.4;
    const win = Math.min(isIntro ? INTRO_WINDOW : OUTRO_WINDOW, a.dur * ratio, b.dur * ratio);
    if (win < 10) return 0;
    // A grid point matches when both episodes have a nearby sample (<= 1.1 s)
    // and the two hashes are close. Intro is aligned from the start, outro
    // from the end (durations differ by a few seconds between episodes).
    const matchAt = (u) => {
      const ta = isIntro ? u : a.dur - u;
      const tb = isIntro ? u : b.dur - u;
      const pa = nearestSample(la, ta, 1.1);
      const pb = nearestSample(lb, tb, 1.1);
      if (!pa || !pb) return false;
      return hammingHex(pa[1], pb[1]) <= HAMMING_LIMIT;
    };
    let started = false, end = 0, misses = 0, matched = 0;
    for (let u = 0; u <= win + 1e-9; u += step) {
      const m = matchAt(u);
      if (m) {
        started = true;
        matched++;
        if (u > end) end = u;
        misses = 0;
      } else if (started) {
        misses++;
        if (misses >= 3) break; // 1.5 s of different frames: shared part ended
      } else if (u >= 4) {
        break; // no shared footage at the very beginning / very end
      }
    }
    if (!started || matched < 8 || end < 8) return 0;
    // The first differing frame sits ~step after the last match; round to the
    // nearest second so the skip target lands right at the content start.
    return Math.max(1, Math.min(300, Math.round(end + step)));
  };

  return { intro: run(true), outro: run(false) };
}

// ---------------------------------------------------------------------------
// DOM sampler
// ---------------------------------------------------------------------------

export class SkipSampler {
  constructor({ url, isHls, hlsCtor = null, nativeHls = false, introWindow = INTRO_WINDOW, outroWindow = OUTRO_WINDOW, rate = 16 } = {}) {
    this.url = url;
    this.isHls = !!isHls;
    this.Hls = hlsCtor;
    this.nativeHls = !!nativeHls;
    this.introWindow = introWindow;
    this.outroWindow = outroWindow;
    this.rate = rate;
    this.destroyed = false;
    this.video = null;
    this.hls = null;
  }

  destroy() {
    this.destroyed = true;
    this._cleanup();
  }

  _cleanup() {
    try { if (this.hls) this.hls.destroy(); } catch {}
    this.hls = null;
    try {
      const v = this.video;
      this.video = null;
      if (v) {
        v.pause();
        v.removeAttribute('src');
        try { v.load(); } catch {}
        v.remove();
      }
    } catch {}
  }

  _waitSeek(video, timeoutMs) {
    return new Promise(resolve => {
      let done = false, poll = 0, to = 0, armed = false;
      const finish = () => {
        if (done) return;
        done = true;
        try { video.removeEventListener('seeked', finish); } catch {}
        clearInterval(poll); clearTimeout(to);
        resolve();
      };
      video.addEventListener('seeked', finish);
      to = setTimeout(finish, timeoutMs);
      // Give the browser a beat to flip seeking=true, then poll as a fallback
      // for engines that complete the seek before the event listener runs.
      setTimeout(() => {
        if (done) return;
        armed = true;
        poll = setInterval(() => {
          if (this.destroyed || (!video.seeking && video.readyState >= 2 && armed)) finish();
        }, 90);
      }, 140);
    });
  }

  _samplePhase(video, grab, from, to, out, timedOut) {
    return new Promise(resolve => {
      let done = false, last = -1e9;
      const finish = () => {
        if (done) return;
        done = true;
        clearInterval(iv); clearTimeout(cap);
        resolve();
      };
      const tick = () => {
        if (done) return;
        if (this.destroyed || this._fatal || timedOut()) return finish();
        const t = video.currentTime || 0;
        if (t >= to - 0.05 || video.ended) return finish();
        if (video.readyState >= 2 && !video.seeking && t - last >= SAMPLE_STEP - 0.25) {
          const h = grab();
          if (h) {
            out.push([Math.round(t * 10) / 10, h]);
            last = t;
          }
        }
      };
      const iv = setInterval(tick, 40);
      const phaseBudget = Math.max(14000, (((to - from) / Math.max(2, this.rate)) * 1000) * 2.5 + 9000);
      const cap = setTimeout(finish, phaseBudget);
      tick();
    });
  }

  async sample(timeoutMs = 75000) {
    const startedAt = Date.now();
    const timedOut = () => Date.now() - startedAt > timeoutMs;
    const video = document.createElement('video');
    video.muted = true;
    video.defaultMuted = true;
    video.playsInline = true;
    video.preload = 'auto';
    video.setAttribute('aria-hidden', 'true');
    // Must be in the document (and not display:none) for Chromium to decode
    // frames for drawImage; 2x2 px at the corner costs nothing visually.
    video.style.cssText = 'position:fixed;left:0;bottom:0;width:2px;height:2px;opacity:0.02;pointer-events:none;z-index:0;';
    document.body.appendChild(video);
    this.video = video;
    const canvas = document.createElement('canvas');
    canvas.width = 9;
    canvas.height = 8;
    const ctx = canvas.getContext('2d', { willReadFrequently: true });

    try {
      let manifestDone = false;
      const meta = new Promise((resolve, reject) => {
        const to = setTimeout(() => reject(new Error('metadata timeout')), 12000);
        video.addEventListener('loadedmetadata', () => { clearTimeout(to); resolve(); }, { once: true });
        video.addEventListener('error', () => { clearTimeout(to); reject(new Error('video error')); }, { once: true });
      });

      if (this.isHls && this.Hls && this.Hls.isSupported && this.Hls.isSupported() && !this.nativeHls) {
        const Hls = this.Hls;
        const hls = new Hls({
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
          manifestLoadingTimeOut: 8000,
          manifestLoadingMaxRetry: 2,
          levelLoadingTimeOut: 8000,
          levelLoadingMaxRetry: 2,
          fragLoadingTimeOut: 12000,
          fragLoadingMaxRetry: 4,
          fragLoadingRetryDelay: 300,
        });
        this.hls = hls;
        const manifest = new Promise((resolve, reject) => {
          const to = setTimeout(() => reject(new Error('hls manifest timeout')), 12000);
          hls.on(Hls.Events.MANIFEST_PARSED, () => {
            manifestDone = true;
            clearTimeout(to);
            try {
              const lv = hls.levels || [];
              let idx = 0, min = Infinity;
              lv.forEach((l, i) => { const b = l.bandwidth || l.bitrate || 0; if (b > 0 && b < min) { min = b; idx = i; } });
              if (lv.length > 1) hls.currentLevel = idx; // lowest bitrate
            } catch {}
            resolve();
          });
          hls.on(Hls.Events.ERROR, (_e, d) => {
            if (!d || !d.fatal) return;
            this._fatal = true;
            if (!manifestDone) { clearTimeout(to); reject(new Error('hls ' + (d.details || 'fatal'))); }
          });
          hls.on(Hls.Events.MEDIA_ATTACHED, () => { try { hls.loadSource(this.url); } catch { reject(new Error('bad url')); } });
          hls.attachMedia(video);
        });
        await Promise.all([meta, manifest]);
      } else {
        video.src = this.url;
        try { video.load(); } catch {}
        await meta;
      }

      const dur = video.duration;
      if (!Number.isFinite(dur) || dur < 200) {
        return { dur: dur || 0, intro: [], outro: [], complete: false };
      }
      try { video.muted = true; video.playbackRate = this.rate; } catch {}
      try { await video.play(); } catch {}
      const grab = () => {
        try {
          ctx.drawImage(video, 0, 0, 9, 8);
          return hashRGBA(ctx.getImageData(0, 0, 9, 8).data);
        } catch { return ''; }
      };

      const intro = [], outro = [];
      // ----- intro: 0 .. introWindow -----
      const introEnd = Math.min(this.introWindow, dur * 0.5);
      await this._samplePhase(video, grab, 0, introEnd, intro, timedOut);

      // ----- outro: last outroWindow seconds -----
      if (!this.destroyed && !this._fatal && !timedOut()) {
        const outroStart = Math.max(introEnd + 0.5, dur - Math.min(this.outroWindow, dur * 0.45) - 0.5);
        try { video.pause(); video.currentTime = outroStart; } catch {}
        await this._waitSeek(video, 14000);
        if (!this.destroyed && !this._fatal) {
          try { video.playbackRate = this.rate; await video.play(); } catch {}
          await this._samplePhase(video, grab, outroStart, dur, outro, timedOut);
        }
      }
      return {
        dur,
        intro,
        outro,
        complete: intro.length >= 8 && outro.length >= 5,
      };
    } catch (e) {
      return { dur: 0, intro: [], outro: [], complete: false, error: String((e && e.message) || e) };
    } finally {
      this._cleanup();
    }
  }
}
