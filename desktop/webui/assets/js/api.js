// Thin typed wrapper around the local Go HTTP API. All requests are same-origin
// and authenticated by the HttpOnly cookie set when the window first opens.

async function request(path, { method = 'GET', body, signal } = {}) {
  const opts = { method, signal, headers: {} };
  if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch(path, opts);
  } catch (e) {
    if (e.name === 'AbortError') throw e;
    throw new Error('无法连接本地服务，请重新启动catTV');
  }
  let data = null;
  const text = await res.text();
  try { data = text ? JSON.parse(text) : null; } catch { data = null; }
  if (!res.ok) {
    const msg = data && (data.error || data.message) ? (data.error || data.message) : `请求失败（HTTP ${res.status}）`;
    const err = new Error(msg);
    err.status = res.status;
    throw err;
  }
  return data;
}

const qs = params => {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== null && v !== '') q.set(k, v);
  }
  return q.toString();
};

export const api = {
  ping: () => request('/api/ping'),
  bootstrap: () => request('/api/bootstrap'),
  health: () => request('/api/health'),

  home({ builtin = false, refresh = false } = {}) {
    return request(`/api/home?${qs({ builtin: builtin ? '1' : '', refresh: refresh ? '1' : '' })}`);
  },
  browse({ source = 'all', cat = '', page = '1' } = {}) {
    return request(`/api/browse?${qs({ source: source || 'all', cat, page })}`);
  },
  ranks() { return request('/api/ranks'); },
  detail(source, id) {
    return request(`/api/detail?${qs({ source, id })}`);
  },
  live(refresh = false) { return request(`/api/live?${qs({ refresh: refresh ? '1' : '' })}`); },

  relatedSearch(q) { return request('/api/search?' + qs({ q, related: 1 })); },
  related(source, id) { return request(`/api/related?${qs({ source, id })}`); },
  // Warm the server-side search cache while the user is still typing; the
  // response is discarded and prefetch=1 keeps it out of search history.
  prefetchSearch(q) {
    try {
      fetch(`/api/search/stream?${qs({ q, prefetch: 1 })}`, { headers: { Accept: 'application/x-ndjson' } })
        .then(res => {
          if (!res || !res.body || !res.body.getReader) return;
          const reader = res.body.getReader();
          const drain = () => reader.read().then(x => (x.done ? null : drain())).catch(() => {});
          drain();
        }).catch(() => {});
    } catch {}
  },
  async streamSearch(q, { onEvent, signal } = {}) {
    const res = await fetch(`/api/search/stream?${qs({ q })}`, { signal, headers: { Accept: 'application/x-ndjson' } });
    if (!res.ok || !res.body) throw new Error(`搜索服务返回 HTTP ${res.status}`);
    const reader = res.body.getReader();
    const decoder = new TextDecoder('utf-8');
    let buf = '';
    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      buf += decoder.decode(value, { stream: true });
      let idx;
      while ((idx = buf.indexOf('\n')) >= 0) {
        const line = buf.slice(0, idx).trim();
        buf = buf.slice(idx + 1);
        if (!line) continue;
        let evt;
        try { evt = JSON.parse(line); } catch { continue; }
        if (onEvent) onEvent(evt);
      }
    }
    if (buf.trim()) {
      try { if (onEvent) onEvent(JSON.parse(buf)); } catch {}
    }
  },

  // Sources
  sources: () => request('/api/sources'),
  addSource(payload) { return request('/api/sources', { method: 'POST', body: payload }); },
  deleteSource(key) { return request(`/api/sources?${qs({ key })}`, { method: 'DELETE' }); },
  toggleSource(key, enabled) { return request('/api/sources/toggle', { method: 'POST', body: { key, enabled } }); },
  importSources(payload) { return request('/api/sources/import', { method: 'POST', body: payload }); },
  testSource(payload) { return request('/api/sources/test', { method: 'POST', body: payload }); },

  // Settings & library
  settings: () => request('/api/settings'),
  saveSettings(patch) { return request('/api/settings', { method: 'PUT', body: patch }); },
  library: () => request('/api/library'),
  saveHistory(entry, keepalive = false) {
    if (keepalive && navigator.sendBeacon) {
      try {
        const blob = new Blob([JSON.stringify(entry)], { type: 'application/json' });
        return Promise.resolve(navigator.sendBeacon('/api/history', blob));
      } catch {}
    }
    return request('/api/history', { method: 'POST', body: entry });
  },
  removeHistory(id) { return request(`/api/history?${qs({ id })}`, { method: 'DELETE' }); },
  clearHistory() { return request('/api/history/clear', { method: 'POST', body: {} }); },
  toggleFavorite(item) { return request('/api/favorites', { method: 'POST', body: item }); },
  clearSearches() { return request('/api/search-history/clear', { method: 'POST', body: {} }); },

  // Subtitles
  subtitleSearch(payload) { return request('/api/subtitles/search', { method: 'POST', body: payload }); },
  subtitleDownload(fileId, fileName) { return request('/api/subtitles/download', { method: 'POST', body: { fileId, fileName } }); },
  subtitleConvert(fileName, contentBase64) { return request('/api/subtitles/convert', { method: 'POST', body: { fileName, contentBase64 } }); },

  // Danmaku
  danmakuFetch(payload) { return request('/api/danmaku/fetch', { method: 'POST', body: payload }); },
  danmakuCandidates(payload) { return request('/api/danmaku/candidates', { method: 'POST', body: payload }); },
  danmakuLocal(key) { return request(`/api/danmaku/local?${qs({ key })}`); },
  danmakuSend(payload) { return request('/api/danmaku/send', { method: 'POST', body: payload }); },
  danmakuImport(payload) { return request('/api/danmaku/import', { method: 'POST', body: payload }); },
  danmakuClear(key) { return request(`/api/danmaku/local?${qs({ key })}`, { method: 'DELETE' }); },

  // Update check, in-app download/install and opening release links
  updateCheck(force = false) { return request('/api/update/check' + (force ? '?force=1' : '')); },
  updateDownload() { return request('/api/update/download', { method: 'POST', body: {} }); },
  updateProgress() { return request('/api/update/progress'); },
  updateInstall() { return request('/api/update/install', { method: 'POST', body: {} }); },
  updateCancel() { return request('/api/update/cancel', { method: 'POST', body: {} }); },
  openExternal(url) { return request('/api/open', { method: 'POST', body: { url } }); },
  // Share/player pages hide the real m3u8 in their HTML; ask the local server
  // to resolve them before the player chooses HLS vs progressive.
  resolve(url) { return request(`/api/resolve?${qs({ url })}`); },

  // Built-in source pack (TVBox configs + IPTV lists)
  presetStatus() { return request('/api/presets/status'); },
  presetSync() { return request('/api/presets/sync', { method: 'POST', body: {} }); },
  presetAudit() { return request('/api/presets/audit', { method: 'POST', body: {} }); },

  // Window controls (no-op 501 in headless mode)
  async window(action, body = {}) {
    try { return await request(`/api/window/${action}`, { method: 'POST', body }); }
    catch (e) { if (e.status === 501) return { ok: false, headless: true }; throw e; }
  },
};

// URL helpers — every remote media/image request goes through the local relay
// so Range requests, Referer/UA and HLS relative paths are handled natively.
export function proxyURL(url, ref = '') {
  if (!url) return '';
  if (url.startsWith('/') || url.startsWith('data:') || url.startsWith('blob:')) return url;
  return `/api/proxy?${qs({ url, ref })}`;
}

export function playableURL(url, ref = '') {
  if (!url) return '';
  if (url.startsWith('/api/proxy?') || url.startsWith('/api/media/')) return url;
  return proxyURL(url, ref);
}

export function imageURL(url, ref = '') {
  if (!url) return '';
  if (url.startsWith('/') || url.startsWith('data:') || url.startsWith('blob:')) return url;
  return `/api/image?${qs({ url, ref })}`;
}

export function posterURL(item) {
  if (!item) return '';
  return imageURL(item.poster || item.backdrop || '', item.ref || '');
}

export function backdropURL(item) {
  if (!item) return '';
  return imageURL(item.backdrop || item.poster || '', item.ref || '');
}
