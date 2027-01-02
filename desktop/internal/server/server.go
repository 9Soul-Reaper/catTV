package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mujian/internal/danmaku"
	"mujian/internal/model"
	"mujian/internal/proxy"
	"mujian/internal/selfupdate"
	"mujian/internal/source"
	"mujian/internal/store"
	"mujian/internal/subtitle"
	"mujian/webui"
)

// WindowController bridges HTTP window actions to the native window.
type WindowController interface {
	Minimize()
	ToggleMaximize() bool
	Close()
	StartDrag()
	ToggleFullscreen() bool
	Maximized() bool
	Fullscreen() bool
	ToggleMini() bool
	Mini() bool
	ToggleTop() bool
	Top() bool
	Bounds() (x, y, w, h int)
	MoveTo(x, y int) bool
}

// Options configures the local server.
type Options struct {
	Version  string
	Window   WindowController
	WebView2 string
	Token    string
	// Quit stops the desktop process after an in-app update was installed.
	// Nil in headless mode, where installing is refused instead of killing
	// the command the user started.
	Quit func()
}

// Server is the authenticated local HTTP service that backs both the WebView2
// window and the headless test mode.
type Server struct {
	st      *store.Store
	mgr     *source.Manager
	px      *proxy.Proxy
	sub     *subtitle.Service
	dm      *danmaku.Service
	opt     Options
	token   string
	start   time.Time
	addr    string
	http    *http.Server
	mu      sync.Mutex
	demoMP4 []byte
	iconSVG []byte
	static  http.Handler
	seen    atomic.Bool
	alive   atomic.Bool
	upd     *selfupdate.Manager
}

// New constructs a Server. Data is persisted in st, adapters come from mgr.
func New(st *store.Store, mgr *source.Manager, px *proxy.Proxy, sub *subtitle.Service, dm *danmaku.Service, opt Options) *Server {
	token := opt.Token
	if token == "" {
		buf := make([]byte, 24)
		if _, err := rand.Read(buf); err == nil {
			token = hex.EncodeToString(buf)
		} else {
			token = fmt.Sprintf("mj-%d", time.Now().UnixNano())
		}
	}
	if opt.Version == "" {
		opt.Version = "2.0.0"
	}
	s := &Server{st: st, mgr: mgr, px: px, sub: sub, dm: dm, opt: opt, token: token, start: time.Now(), upd: selfupdate.New("")}
	s.static = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" || p == "index.html" {
			s.serveIndex(w, r)
			return
		}
		data, gz, err := webui.ReadAsset(p)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		// Never let the WebView serve a stale copy of the bundled UI: the
		// embedded assets have no content hash, so a cached app.js/util.js
		// from an earlier build could silently keep old bugs alive after an
		// update. These files are local (≈200 KB total), so revalidation is free.
		w.Header().Set("Cache-Control", "no-cache")
		ext := strings.ToLower(path.Ext(p))
		if ct := mime.TypeByExtension(ext); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		if ext == ".js" || ext == ".mjs" {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		} else if ext == ".css" {
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
		} else if ext == ".svg" {
			w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
		}
		if gz {
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Add("Vary", "Accept-Encoding")
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(data)
	})
	s.iconSVG, _, _ = webui.ReadAsset("assets/img/icon.svg")
	return s
}

// Token returns the session token.
func (s *Server) Token() string { return s.token }

// SetWindow attaches native window controls after the WebView is created.
func (s *Server) SetWindow(w WindowController, webviewVersion string) {
	s.mu.Lock()
	s.opt.Window = w
	if webviewVersion != "" {
		s.opt.WebView2 = webviewVersion
	}
	s.mu.Unlock()
}

// SetQuit registers the callback that ends the desktop process after an
// in-app update was installed.
func (s *Server) SetQuit(fn func()) {
	s.mu.Lock()
	s.opt.Quit = fn
	s.mu.Unlock()
}

// Addr returns the listening address once started.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// URL returns the UI URL, optionally embedding the session token.
func (s *Server) URL(withToken bool) string {
	base := "http://" + s.Addr() + "/"
	if withToken {
		return base + "?token=" + s.token
	}
	return base
}

// Start begins listening on 127.0.0.1. An empty addr picks a free port.
func (s *Server) Start(addr string) (string, error) {
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.addr = ln.Addr().String()
	s.http = &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	srv := s.http
	s.mu.Unlock()
	go func() {
		_ = srv.Serve(ln)
	}()
	// Startup does no network work: persisted shelves paint instantly and the
	// first /api/home request fills any missing sources on its own. Warming
	// here used to race the page's own request and doubled upstream traffic.
	return s.addr, nil
}

// Shutdown stops the HTTP server.
func (s *Server) Shutdown(ctx context.Context) {
	s.mu.Lock()
	srv := s.http
	s.mu.Unlock()
	if srv != nil {
		_ = srv.Shutdown(ctx)
	}
}

func (s *Server) validToken(t string) bool {
	if t == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(t), []byte(s.token)) == 1
}

func (s *Server) authorized(r *http.Request) bool {
	if s.validToken(r.Header.Get("X-Mujian-Token")) {
		return true
	}
	if s.validToken(r.URL.Query().Get("token")) || s.validToken(r.URL.Query().Get("t")) {
		return true
	}
	if c, err := r.Cookie("mj_session"); err == nil && s.validToken(c.Value) {
		return true
	}
	return false
}

// ServeHTTP is the root router with local-session authentication.
// Seen reports whether any request reached the server (used by the desktop
// watchdog to detect a WebView2 that never came up).
func (s *Server) Seen() bool { return s.seen.Load() }

// Alive reports whether the embedded page reached the API (heartbeat).
func (s *Server) Alive() bool { return s.alive.Load() }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.seen.Store(true)
	path := r.URL.Path
	// Bootstrap session: the window opens /?token=... once; after that the
	// HttpOnly SameSite=Strict cookie authenticates assets and media requests.
	if path == "/" || path == "/index.html" {
		if t := r.URL.Query().Get("token"); t != "" && s.validToken(t) {
			http.SetCookie(w, &http.Cookie{
				Name: "mj_session", Value: s.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
				MaxAge: 7 * 86400,
			})
		} else if !s.authorized(r) {
			http.Error(w, "catTV local session required", http.StatusForbidden)
			return
		}
		s.serveIndex(w, r)
		return
	}
	if !s.authorized(r) {
		if strings.HasPrefix(path, "/api/") {
			writeErr(w, http.StatusUnauthorized, "unauthorized local session")
		} else {
			http.Error(w, "forbidden", http.StatusForbidden)
		}
		return
	}
	if strings.HasPrefix(path, "/api/") {
		s.routeAPI(w, r)
		return
	}
	if path == "/favicon.ico" || path == "/favicon.svg" {
		w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(s.iconSVG)
		return
	}
	if strings.HasPrefix(path, "/assets/") && s.static != nil {
		s.static.ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
}

func (s *Server) serveIndex(w http.ResponseWriter, r *http.Request) {
	raw, gz, err := webui.ReadAsset("index.html")
	if err != nil {
		http.Error(w, "UI assets missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	if gz {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Add("Vary", "Accept-Encoding")
	}
	_, _ = w.Write(raw)
}

func (s *Server) routeAPI(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/api/")
	switch {
	case strings.HasPrefix(p, "subtitles/file/"):
		s.apiSubtitleFile(w, r)
	case strings.HasPrefix(p, "window/"):
		s.apiWindow(w, r)
	default:
		switch p {
		case "bootstrap":
			s.apiBootstrap(w, r)
		case "ping":
			s.alive.Store(true)
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		case "health":
			s.apiHealth(w, r)
		case "home":
			s.apiHome(w, r)
		case "browse":
			s.apiBrowse(w, r)
		case "update/check":
			s.apiUpdateCheck(w, r)
		case "update/download":
			s.apiUpdateDownload(w, r)
		case "update/progress":
			s.apiUpdateProgress(w, r)
		case "update/install":
			s.apiUpdateInstall(w, r)
		case "update/cancel":
			s.apiUpdateCancel(w, r)
		case "open":
			s.apiOpen(w, r)
		case "resolve":
			s.apiResolve(w, r)
		case "ranks":
			s.apiRanks(w, r)
		case "search":
			s.apiSearch(w, r)
		case "search/stream":
			s.apiSearchStream(w, r)
		case "detail":
			s.apiDetail(w, r)
		case "related":
			s.apiRelated(w, r)
		case "cast/photo":
			s.apiCastPhoto(w, r)
		case "live":
			s.apiLive(w, r)
		case "sources":
			s.apiSources(w, r)
		case "sources/import":
			s.apiSourcesImport(w, r)
		case "sources/test":
			s.apiSourcesTest(w, r)
		case "sources/toggle":
			s.apiSourcesToggle(w, r)
		case "settings":
			s.apiSettings(w, r)
		case "library":
			s.apiLibrary(w, r)
		case "history":
			s.apiHistory(w, r)
		case "history/clear":
			s.apiHistoryClear(w, r)
		case "favorites":
			s.apiFavorites(w, r)
		case "search-history/clear":
			s.apiSearchHistoryClear(w, r)
		case "subtitles/search":
			s.apiSubtitleSearch(w, r)
		case "subtitles/download":
			s.apiSubtitleDownload(w, r)
		case "subtitles/convert":
			s.apiSubtitleConvert(w, r)
		case "danmaku/fetch":
			s.apiDanmakuFetch(w, r)
		case "danmaku/candidates":
			s.apiDanmakuCandidates(w, r)
		case "danmaku/local":
			s.apiDanmakuLocal(w, r)
		case "danmaku/send":
			s.apiDanmakuSend(w, r)
		case "danmaku/import":
			s.apiDanmakuImport(w, r)
		case "presets/status":
			s.apiPresetStatus(w, r)
		case "presets/sync":
			s.apiPresetSync(w, r)
		case "presets/audit":
			s.apiPresetAudit(w, r)
		case "presets":
			s.apiPresetCatalog(w, r)
		case "proxy":
			s.px.ServeStream(w, r)
		case "image":
			s.px.ServeImage(w, r)
		default:
			writeErr(w, http.StatusNotFound, "unknown endpoint")
		}
	}
}

// ---------- response helpers ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}

func decodeJSON(r *http.Request, dst any) error {
	ct := r.Header.Get("Content-Type")
	if ct != "" && !strings.Contains(strings.ToLower(ct), "application/json") {
		return errors.New("Content-Type 需为 application/json")
	}
	body := http.MaxBytesReader(nil, r.Body, 8<<20)
	dec := json.NewDecoder(body)
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("请求内容格式有误: %w", err)
	}
	return nil
}

// ---------- core endpoints ----------

func hasDanmakuKey(d model.DanmakuSettings) bool {
	return strings.TrimSpace(d.DanDanAppID) != "" && strings.TrimSpace(d.DanDanSecret) != ""
}

func (s *Server) publicSettings() map[string]any {
	set := s.st.Settings()
	subConfigured := s.sub.Configured(set.Subtitle)
	dmConfigured := hasDanmakuKey(set.Danmaku)
	set.Subtitle.APIKey = ""
	set.Danmaku.DanDanAppID = ""
	set.Danmaku.DanDanSecret = ""
	return map[string]any{
		"settings":              set,
		"subtitleKeyConfigured": subConfigured,
		"danmakuKeyConfigured":  dmConfigured,
	}
}

func (s *Server) apiBootstrap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	set := s.st.Settings()
	subConfigured := s.sub.Configured(set.Subtitle)
	dmConfigured := hasDanmakuKey(set.Danmaku)
	set.Subtitle.APIKey = ""
	set.Danmaku.DanDanAppID = ""
	set.Danmaku.DanDanSecret = ""
	writeJSON(w, http.StatusOK, model.Bootstrap{
		Version: s.opt.Version, Platform: runtime.GOOS, DataDir: s.st.Dir(),
		Settings: set, Library: s.st.Library(), Sources: s.mgr.Sources(),
		Builtin: true, Window: s.opt.Window != nil, WebView2: s.opt.WebView2,
		SubtitleKey: subConfigured, DanmakuKey: dmConfigured, Preset: s.mgr.PresetStatus(),
	})
}

func (s *Server) apiHealth(w http.ResponseWriter, r *http.Request) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "name": "catTV", "version": s.opt.Version, "platform": runtime.GOOS,
		"uptimeSec":  int(time.Since(s.start).Seconds()),
		"goRoutines": runtime.NumGoroutine(),
		"goHeapMB":   float64(ms.HeapAlloc) / 1048576.0,
		"goSysMB":    float64(ms.Sys) / 1048576.0,
		"externalMB": float64(ms.HeapAlloc) / 1048576.0,
		"os":         runtime.GOOS + "/" + runtime.GOARCH,
		"sources":    len(s.mgr.Sources()),
		"pid":        os.Getpid(),
		"pageAlive":  s.alive.Load(),
	})
}

func (s *Server) apiHome(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	builtinOnly := r.URL.Query().Get("builtin") == "1"
	refresh := r.URL.Query().Get("refresh") == "1"
	start := time.Now()
	secs, sources, stale := s.mgr.Home(r.Context(), builtinOnly, refresh)
	writeJSON(w, http.StatusOK, map[string]any{
		"sections": secs, "sources": sources, "stale": stale, "tookMs": time.Since(start).Milliseconds(),
	})
}

func (s *Server) apiBrowse(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	key := strings.TrimSpace(q.Get("source"))
	if key == "" {
		key = "all"
	}
	res, err := s.mgr.Browse(r.Context(), key, q.Get("cat"), q.Get("page"))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) apiDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	key := q.Get("source")
	id := q.Get("id")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "缺少影片 id")
		return
	}
	if i := strings.Index(id, ":"); i > 0 && key == "" {
		key = id[:i]
	}
	if key == "" {
		writeErr(w, http.StatusBadRequest, "缺少片源参数")
		return
	}
	d, err := s.mgr.Detail(r.Context(), key, id)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) apiSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	start := time.Now()
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{"groups": []model.Group{}, "tookMs": 0, "q": ""})
		return
	}
	if r.URL.Query().Get("related") != "1" {
		_ = s.st.PushSearch(q)
	}
	var all []model.MediaItem
	stats := []map[string]any{}
	for res := range s.mgr.StreamSearch(r.Context(), q) {
		all = append(all, res.Items...)
		stats = append(stats, map[string]any{"source": res.Source, "sourceName": res.SourceNm, "count": len(res.Items), "latencyMs": res.LatencyMs, "error": res.Error})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"groups": source.GroupItemsForQuery(all, q), "tookMs": time.Since(start).Milliseconds(), "q": q, "stats": stats,
	})
}

func (s *Server) apiSearchStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if q == "" {
		_ = enc.Encode(map[string]any{"type": "done"})
		if flusher != nil {
			flusher.Flush()
		}
		return
	}
	if r.URL.Query().Get("prefetch") != "1" {
		_ = s.st.PushSearch(q)
	}
	for res := range s.mgr.StreamSearch(r.Context(), q) {
		_ = enc.Encode(res)
		if flusher != nil {
			flusher.Flush()
		}
	}
	_ = enc.Encode(map[string]any{"type": "done"})
	if flusher != nil {
		flusher.Flush()
	}
}

func (s *Server) apiLive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	refresh := r.URL.Query().Get("refresh") == "1"
	res, sources := s.mgr.Live(r.Context(), refresh)
	writeJSON(w, http.StatusOK, map[string]any{"groups": res.Groups, "channels": res.Channels, "sources": sources})
}

// ---------- sources ----------

func (s *Server) apiSources(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{
			"statuses": s.mgr.Sources(), "configs": s.mgr.SourceConfigs(),
		})
	case http.MethodPost:
		var in source.AddSourceInput
		if err := decodeJSON(r, &in); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		cfg, added, err := s.mgr.AddSource(in)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "source": cfg, "added": added, "sources": s.mgr.Sources()})
	case http.MethodDelete:
		key := r.URL.Query().Get("key")
		if !s.mgr.RemoveSource(key) {
			writeErr(w, http.StatusNotFound, "片源不存在或为内置片库")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "sources": s.mgr.Sources()})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) apiSourcesImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in struct {
		URL     string `json:"url"`
		Content string `json:"content"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var (
		report source.ImportReport
		err    error
	)
	if strings.TrimSpace(in.URL) != "" {
		report, err = s.mgr.ImportURL(r.Context(), in.URL)
	} else if strings.TrimSpace(in.Content) != "" {
		report, err = s.mgr.ImportContent(r.Context(), in.Content)
	} else {
		writeErr(w, http.StatusBadRequest, "请提供订阅地址或配置内容")
		return
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error(), "report": report})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "report": report, "sources": s.mgr.Sources()})
}

func (s *Server) apiSourcesTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in source.AddSourceInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(in.API) == "" {
		writeErr(w, http.StatusBadRequest, "请填写片源地址")
		return
	}
	latency, msg, err := s.mgr.TestSource(r.Context(), in)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "latencyMs": latency, "message": msg, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "latencyMs": latency, "message": msg})
}

func (s *Server) apiSourcesToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in struct {
		Key     string `json:"key"`
		Enabled bool   `json:"enabled"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.mgr.SetSourceEnabled(in.Key, in.Enabled) {
		writeErr(w, http.StatusNotFound, "片源不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "sources": s.mgr.Sources()})
}

// ---------- settings & library ----------

func (s *Server) apiSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.publicSettings())
	case http.MethodPut:
		var patch map[string]any
		if err := decodeJSON(r, &patch); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		clearKey := false
		if v, ok := patch["clearSubtitleKey"].(bool); ok {
			clearKey = v
		}
		delete(patch, "clearSubtitleKey")
		clearDMKey := false
		if v, ok := patch["clearDanmakuKey"].(bool); ok {
			clearDMKey = v
		}
		delete(patch, "clearDanmakuKey")
		if subPatch, ok := patch["subtitle"].(map[string]any); ok {
			if v, exists := subPatch["apiKey"]; exists {
				sv, _ := v.(string)
				if strings.TrimSpace(sv) == "" && !clearKey {
					delete(subPatch, "apiKey") // blank means "keep existing key"
				}
			}
			if clearKey {
				subPatch["apiKey"] = ""
			}
		} else if clearKey {
			patch["subtitle"] = map[string]any{"apiKey": ""}
		}
		if dmPatch, ok := patch["danmaku"].(map[string]any); ok {
			for _, f := range []string{"dandanAppId", "dandanAppSecret"} {
				if v, exists := dmPatch[f]; exists {
					sv, _ := v.(string)
					if strings.TrimSpace(sv) == "" && !clearDMKey {
						delete(dmPatch, f)
					}
				}
			}
			if clearDMKey {
				dmPatch["dandanAppId"] = ""
				dmPatch["dandanAppSecret"] = ""
			}
		} else if clearDMKey {
			patch["danmaku"] = map[string]any{"dandanAppId": "", "dandanAppSecret": ""}
		}
		if _, err := s.st.UpdateSettings(patch); err != nil {
			writeErr(w, http.StatusInternalServerError, "保存设置失败: "+err.Error())
			return
		}
		s.mgr.ApplySettings()
		writeJSON(w, http.StatusOK, s.publicSettings())
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) apiLibrary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, s.st.Library())
}

func (s *Server) apiHistory(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var e model.HistoryEntry
		if err := decodeJSON(r, &e); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if e.Item.ID == "" {
			writeErr(w, http.StatusBadRequest, "缺少影片信息")
			return
		}
		e.UpdatedAt = time.Now().UnixMilli()
		if err := s.st.UpsertHistory(e); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case http.MethodDelete:
		id := r.URL.Query().Get("id")
		if id == "" {
			writeErr(w, http.StatusBadRequest, "缺少 id")
			return
		}
		if err := s.st.RemoveHistory(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) apiHistoryClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if err := s.st.ClearHistory(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) apiFavorites(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var item model.MediaItem
	if err := decodeJSON(r, &item); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if item.ID == "" {
		writeErr(w, http.StatusBadRequest, "缺少影片 id")
		return
	}
	added, err := s.st.ToggleFavorite(item)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "added": added, "library": s.st.Library()})
}

func (s *Server) apiSearchHistoryClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	_ = s.st.ClearSearches()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- window ----------

func (s *Server) apiWindow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	action := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api/window/"), "/")
	if s.opt.Window == nil {
		writeErr(w, http.StatusNotImplemented, "window controls are unavailable in headless mode")
		return
	}
	switch action {
	case "minimize":
		s.opt.Window.Minimize()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case "maximize", "toggle-max":
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "maximized": s.opt.Window.ToggleMaximize()})
	case "close":
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		go func() {
			time.Sleep(40 * time.Millisecond)
			s.opt.Window.Close()
		}()
	case "drag":
		// Blocks until the mouse button is released, then reports whether the
		// pointer actually moved (the page uses it to suppress the trailing click).
		start := time.Now()
		s.opt.Window.StartDrag()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "dragged": time.Since(start) > 120*time.Millisecond})
	case "fullscreen":
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "fullscreen": s.opt.Window.ToggleFullscreen()})
	case "mini":
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mini": s.opt.Window.ToggleMini()})
	case "top":
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "top": s.opt.Window.ToggleTop()})
	case "move":
		var body struct {
			X int `json:"x"`
			Y int `json:"y"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid position")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "moved": s.opt.Window.MoveTo(body.X, body.Y)})
	case "state":
		x, y, wd, ht := s.opt.Window.Bounds()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "maximized": s.opt.Window.Maximized(), "fullscreen": s.opt.Window.Fullscreen(), "mini": s.opt.Window.Mini(), "top": s.opt.Window.Top(), "x": x, "y": y, "width": wd, "height": ht})
	default:
		writeErr(w, http.StatusNotFound, "unknown window action")
	}
}

// Buffer copies a small reader. Kept for handlers that need bytes.
func Buffer(r io.Reader) ([]byte, error) { return io.ReadAll(io.LimitReader(r, 4<<20)) }
