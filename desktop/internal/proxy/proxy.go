package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	browserUA  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	maxHLSBody = 8 << 20
	maxImgBody = 10 << 20
)

var uriAttrRe = regexp.MustCompile(`(?i)URI="([^"]+)"`)

// Proxy is a same-origin media relay: it forwards Range requests, injects
// Referer/User-Agent for hotlink-protected streams, rewrites HLS manifests and
// caches posters on disk so the UI never blocks on a slow image host.
type Proxy struct {
	client *http.Client
	imgDir string

	mu       sync.Mutex
	inflight map[string]*imgCall
	imgSeq   int

	plMu    sync.Mutex
	plCache map[string]playlistEntry
}

type playlistEntry struct {
	body    []byte
	expires time.Time
}

// playlistCacheGet returns a fresh rewritten manifest, if cached.
func (p *Proxy) playlistCacheGet(key string) ([]byte, bool) {
	p.plMu.Lock()
	defer p.plMu.Unlock()
	if p.plCache == nil {
		return nil, false
	}
	e, ok := p.plCache[key]
	if !ok || time.Now().After(e.expires) {
		return nil, false
	}
	return e.body, true
}

// playlistCachePut keeps a rewritten manifest for a short window. VOD and
// master playlists are static within a few seconds so caching them saves a
// redundant round trip (sniff + hls.js fetch the same manifest). Live media
// playlists are NEVER cached: their sliding window (and any per-request token
// in the segment URLs) expires within seconds — serving a stale one freezes
// live playback after the first buffer runs out.
func (p *Proxy) playlistCachePut(key string, body []byte, ttl time.Duration) {
	if ttl <= 0 || len(body) == 0 || len(body) > 3<<20 {
		return
	}
	p.plMu.Lock()
	defer p.plMu.Unlock()
	if p.plCache == nil {
		p.plCache = map[string]playlistEntry{}
	}
	if len(p.plCache) > 96 {
		now := time.Now()
		for k, v := range p.plCache {
			if now.After(v.expires) {
				delete(p.plCache, k)
			}
		}
		if len(p.plCache) > 96 {
			p.plCache = map[string]playlistEntry{}
		}
	}
	p.plCache[key] = playlistEntry{body: body, expires: time.Now().Add(ttl)}
}

// playlistCacheDrop removes a cached manifest (used after an upstream error).
func (p *Proxy) playlistCacheDrop(key string) {
	p.plMu.Lock()
	if p.plCache != nil {
		delete(p.plCache, key)
	}
	p.plMu.Unlock()
}

// playlistKind classifies a manifest:
//
//	"master" — multivariant playlist (static)
//	"vod"    — media playlist with #EXT-X-ENDLIST (static)
//	"live"   — sliding-window media playlist (must not be cached)
func playlistKind(body []byte) string {
	text := string(body)
	if strings.Contains(text, "#EXT-X-STREAM-INF") {
		return "master"
	}
	if strings.Contains(text, "#EXT-X-ENDLIST") {
		return "vod"
	}
	return "live"
}

// playlistTTL maps a manifest kind to its cache lifetime.
func playlistTTL(kind string) time.Duration {
	switch kind {
	case "vod":
		return 25 * time.Second
	case "master":
		return 8 * time.Second
	default:
		return 0
	}
}

type imgCall struct {
	done  chan struct{}
	data  []byte
	ctype string
	err   error
}

// New creates a relay with its own transport. The transport keeps raw bytes
// (DisableCompression) so Content-Length and Range semantics stay intact.
func New(cacheDir string) *Proxy {
	if cacheDir != "" {
		_ = os.MkdirAll(cacheDir, 0o755)
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 18 * time.Second,
		DisableCompression:    true,
	}
	client := &http.Client{Transport: tr}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		// Preserve Range and Referer explicitly across redirects.
		if r := via[0].Header.Get("Range"); r != "" {
			req.Header.Set("Range", r)
		}
		return nil
	}
	return &Proxy{client: client, imgDir: cacheDir, inflight: map[string]*imgCall{}}
}

func isBlockedHost(host string) bool {
	if host == "" {
		return true
	}
	ip := net.ParseIP(host)
	if ip != nil {
		// Block cloud metadata endpoints; allow localhost/LAN for self-hosted sources.
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			return true
		}
	}
	low := strings.ToLower(host)
	if strings.HasSuffix(low, ".metadata.google.internal") || low == "metadata" {
		return true
	}
	return false
}

func validTarget(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("missing url")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("only http/https urls are supported")
	}
	if u.Hostname() == "" || isBlockedHost(u.Hostname()) {
		return nil, errors.New("target host is not allowed")
	}
	return u, nil
}

func (p *Proxy) proxied(target, ref, ua string) string {
	q := url.Values{}
	q.Set("url", target)
	if ref != "" {
		q.Set("ref", ref)
	}
	if ua != "" {
		q.Set("ua", ua)
	}
	return "/api/proxy?" + q.Encode()
}

// RewritePlaylist rewrites every segment, key and variant URL to go back
// through this proxy, resolving relative paths against the manifest URL.
func (p *Proxy) RewritePlaylist(body []byte, baseURL *url.URL, ref, ua string) []byte {
	text := strings.ReplaceAll(string(body), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	var out strings.Builder
	out.Grow(len(body) + 256)
	for _, raw := range lines {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			out.WriteString("\n")
			continue
		}
		if strings.HasPrefix(line, "#") {
			if strings.Contains(strings.ToUpper(line), "URI=") {
				line = uriAttrRe.ReplaceAllStringFunc(line, func(m string) string {
					sub := uriAttrRe.FindStringSubmatch(m)
					if len(sub) < 2 {
						return m
					}
					uri := sub[1]
					if strings.HasPrefix(uri, "data:") || strings.HasPrefix(uri, "skd:") || strings.HasPrefix(uri, "mqtt:") {
						return m
					}
					abs := resolve(baseURL, uri)
					if abs == "" {
						return m
					}
					return `URI="` + p.proxied(abs, ref, ua) + `"`
				})
			}
			out.WriteString(line)
			out.WriteString("\n")
			continue
		}
		if strings.HasPrefix(line, "data:") {
			out.WriteString(line + "\n")
			continue
		}
		abs := resolve(baseURL, line)
		if abs == "" {
			continue
		}
		out.WriteString(p.proxied(abs, ref, ua))
		out.WriteString("\n")
	}
	return []byte(out.String())
}

func resolve(base *url.URL, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return u.String()
}

func isPlaylistURL(rawurl string, u *url.URL) bool {
	low := strings.ToLower(u.Path)
	if strings.HasSuffix(low, ".m3u8") || strings.HasSuffix(low, ".m3u") {
		return true
	}
	if strings.Contains(strings.ToLower(u.RawQuery), ".m3u8") {
		return true
	}
	lowRaw := strings.ToLower(rawurl)
	return strings.Contains(lowRaw, ".m3u8?") || strings.HasSuffix(lowRaw, ".m3u8")
}

// ServeStream handles /api/proxy (media and HLS manifests).
func (p *Proxy) ServeStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	target, err := validTarget(q.Get("url"))
	if err != nil {
		http.Error(w, "bad target: "+err.Error(), http.StatusBadRequest)
		return
	}
	ref := strings.TrimSpace(q.Get("ref"))
	ua := strings.TrimSpace(q.Get("ua"))
	if ua == "" {
		ua = browserUA
	}

	plKey := target.String() + "|" + ref
	if r.Method == http.MethodGet && r.Header.Get("Range") == "" {
		if cached, ok := p.playlistCacheGet(plKey); ok {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(cached)
			return
		}
	}

	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), nil)
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	upReq.Header.Set("User-Agent", ua)
	if ref != "" {
		upReq.Header.Set("Referer", ref)
	}
	upReq.Header.Set("Accept", "*/*")
	upReq.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.6")
	upReq.Header.Set("Accept-Encoding", "identity")
	for _, h := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since"} {
		if v := r.Header.Get(h); v != "" {
			upReq.Header.Set(h, v)
		}
	}

	resp, err := p.client.Do(upReq)
	if err != nil {
		p.playlistCacheDrop(plKey)
		http.Error(w, "upstream error: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	finalURL := resp.Request.URL
	ct := strings.ToLower(resp.Header.Get("Content-Type"))

	if resp.StatusCode >= 400 {
		p.playlistCacheDrop(plKey)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 4096))
		return
	}

	servePlaylist := func(body []byte) {
		rewritten := p.RewritePlaylist(body, finalURL, ref, ua)
		kind := playlistKind(rewritten)
		p.playlistCachePut(plKey, rewritten, playlistTTL(kind))
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Playlist-Kind", kind)
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rewritten)
	}

	wantPlaylist := r.Method != http.MethodHead && (isPlaylistURL(target.String(), finalURL) || strings.Contains(ct, "mpegurl") || strings.Contains(ct, "application/vnd.apple"))
	if wantPlaylist {
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxHLSBody))
		if rerr != nil {
			http.Error(w, "playlist read error", http.StatusBadGateway)
			return
		}
		servePlaylist(body)
		return
	}

	// Peek to catch extension-less HLS manifests.
	br := bufio.NewReaderSize(resp.Body, 32*1024)
	if r.Method != http.MethodHead {
		if peek, _ := br.Peek(16); bytes.HasPrefix(bytes.TrimSpace(peek), []byte("#EXTM3U")) {
			body, rerr := io.ReadAll(io.LimitReader(br, maxHLSBody))
			if rerr != nil {
				http.Error(w, "playlist read error", http.StatusBadGateway)
				return
			}
			servePlaylist(body)
			return
		}
	}

	// Pass through media bytes with Range headers intact.
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "ETag"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	if r.Method == http.MethodHead {
		return
	}
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 64*1024)
	for {
		n, rerr := br.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			// Flush every chunk: live segments are small and must reach hls.js
			// as soon as they arrive instead of waiting in a write buffer.
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr != nil {
			if rerr != io.EOF && r.Context().Err() == nil {
				// Client will notice a truncated stream; nothing else to send.
			}
			return
		}
	}
}

func imgHash(u string) string {
	h := sha1.Sum([]byte(u))
	return hex.EncodeToString(h[:])
}

func (p *Proxy) cachePath(u string) string {
	if p.imgDir == "" {
		return ""
	}
	return filepath.Join(p.imgDir, imgHash(u)+".img")
}

func detectImageType(u string, data []byte) string {
	ct := http.DetectContentType(data)
	if ct == "text/plain; charset=utf-8" || ct == "text/xml; charset=utf-8" || strings.HasPrefix(ct, "text/") {
		low := strings.ToLower(u)
		trimmed := bytes.TrimSpace(data)
		if strings.HasSuffix(low, ".svg") || bytes.HasPrefix(trimmed, []byte("<svg")) || bytes.Contains(trimmed[:min(len(trimmed), 300)], []byte("<svg")) {
			return "image/svg+xml"
		}
		if strings.HasPrefix(ct, "text/") && (strings.HasSuffix(low, ".webp")) {
			return "image/webp"
		}
	}
	return ct
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (p *Proxy) fetchImage(ctx context.Context, rawurl, ref string) ([]byte, string, error) {
	u, err := validTarget(rawurl)
	if err != nil {
		return nil, "", err
	}
	if cp := p.cachePath(rawurl); cp != "" {
		if data, rerr := os.ReadFile(cp); rerr == nil && len(data) > 0 {
			if isChallengeResponse(detectImageType(rawurl, data), data) {
				// A previously cached bot-challenge page: drop it and refetch.
				_ = os.Remove(cp)
			} else {
				return data, detectImageType(rawurl, data), nil
			}
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8")
	if ref != "" {
		req.Header.Set("Referer", ref)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("image upstream HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImgBody+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 || len(data) > maxImgBody {
		return nil, "", errors.New("image too large or empty")
	}
	ctype := detectImageType(rawurl, data)
	if isChallengeResponse(ctype, data) {
		if !isDoubanHost(u.Hostname()) {
			return nil, "", errors.New("image upstream returned a bot challenge")
		}
		// douban's portrait CDN challenges Go's TLS fingerprint while
		// serving the same URL to curl; retry through the system curl.
		cd, cerr := fetchImageViaCurl(cctx, rawurl, ref)
		if cerr != nil {
			return nil, "", cerr
		}
		data = cd
		ctype = detectImageType(rawurl, data)
		if isChallengeResponse(ctype, data) {
			return nil, "", errors.New("image upstream still returned a bot challenge")
		}
	}
	if len(data) == 0 || len(data) > maxImgBody {
		return nil, "", errors.New("image too large or empty")
	}
	if p.cachePath(rawurl) != "" {
		tmp := p.cachePath(rawurl) + ".tmp"
		if os.WriteFile(tmp, data, 0o644) == nil {
			_ = os.Rename(tmp, p.cachePath(rawurl))
		}
		p.maybePruneImages()
	}
	return data, ctype, nil
}

func (p *Proxy) maybePruneImages() {
	if p.imgDir == "" {
		return
	}
	p.mu.Lock()
	p.imgSeq++
	seq := p.imgSeq
	p.mu.Unlock()
	if seq%20 != 0 {
		return
	}
	ents, err := os.ReadDir(p.imgDir)
	if err != nil || len(ents) < 60 {
		return
	}
	type fi struct {
		name string
		mod  time.Time
	}
	var files []fi
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".img") {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, fi{e.Name(), info.ModTime()})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
	for i := 0; i < len(files)-36; i++ {
		_ = os.Remove(filepath.Join(p.imgDir, files[i].name))
	}
}

// ServeImage handles /api/image?url=...&ref=...
func (p *Proxy) ServeImage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	rawurl := strings.TrimSpace(q.Get("url"))
	ref := strings.TrimSpace(q.Get("ref"))
	if _, err := validTarget(rawurl); err != nil {
		http.Error(w, "bad image url", http.StatusBadRequest)
		return
	}
	// Deduplicate concurrent requests for the same poster.
	p.mu.Lock()
	if c, ok := p.inflight[rawurl]; ok {
		p.mu.Unlock()
		select {
		case <-c.done:
			if c.err != nil {
				http.Error(w, "image fetch failed", http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", c.ctype)
			w.Header().Set("Cache-Control", "public, max-age=604800, immutable")
			_, _ = w.Write(c.data)
		case <-r.Context().Done():
		}
		return
	}
	c := &imgCall{done: make(chan struct{})}
	p.inflight[rawurl] = c
	p.mu.Unlock()

	c.data, c.ctype, c.err = p.fetchImage(r.Context(), rawurl, ref)
	close(c.done)
	p.mu.Lock()
	delete(p.inflight, rawurl)
	p.mu.Unlock()
	if c.err != nil {
		http.Error(w, "image fetch failed", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", c.ctype)
	w.Header().Set("Cache-Control", "public, max-age=604800, immutable")
	_, _ = w.Write(c.data)
}

func isDoubanHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "doubanio.com" || strings.HasSuffix(h, ".doubanio.com") ||
		h == "douban.com" || strings.HasSuffix(h, ".douban.com")
}

// isChallengeResponse recognises an anti-bot HTML/JS page masquerading as a
// successful image response.
func isChallengeResponse(ctype string, data []byte) bool {
	if strings.HasPrefix(ctype, "image/") {
		return false
	}
	if bytes.Contains(data, []byte("<svg")) {
		return false
	}
	return strings.HasPrefix(ctype, "text/") ||
		bytes.Contains(data, []byte("EO_Bot_Ssid")) ||
		bytes.Contains(data, []byte("<script"))
}

func curlBinary() string {
	if p, err := exec.LookPath("curl"); err == nil && p != "" {
		return p
	}
	if runtime.GOOS == "windows" {
		for _, c := range []string{`C:/Windows/System32/curl.exe`, `C:/Windows/Sysnative/curl.exe`} {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c
			}
		}
	}
	return ""
}

// fetchImageViaCurl re-fetches an image through the system curl. It is only
// called for douban hosts after a bot challenge, so the SSRF surface of the
// image proxy stays the same. Arguments are passed without a shell.
func fetchImageViaCurl(ctx context.Context, rawurl, ref string) ([]byte, error) {
	bin := curlBinary()
	if bin == "" {
		return nil, errors.New("curl not available")
	}
	f, err := os.CreateTemp("", "cattv-img-*")
	if err != nil {
		return nil, err
	}
	name := f.Name()
	_ = f.Close()
	defer os.Remove(name)
	cctx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	args := []string{
		"-sS", "--fail", "--max-time", "8",
		"--max-filesize", strconv.Itoa(maxImgBody),
		"--proto", "=https", "--proto-redir", "=https",
		"-A", browserUA, "-o", name,
	}
	if ref != "" {
		args = append(args, "-e", ref)
	}
	args = append(args, "--", rawurl)
	out, cerr := exec.CommandContext(cctx, bin, args...).CombinedOutput()
	if cerr != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 120 {
			msg = msg[:120]
		}
		return nil, fmt.Errorf("curl image fetch: %v %s", cerr, msg)
	}
	data, rerr := os.ReadFile(name)
	if rerr != nil || len(data) == 0 || len(data) > maxImgBody {
		return nil, errors.New("curl image fetch: empty or oversized")
	}
	return data, nil
}
