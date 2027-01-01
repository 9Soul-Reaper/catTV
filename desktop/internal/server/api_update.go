package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"mujian/internal/update"
)

var updateCache struct {
	mu  sync.Mutex
	at  time.Time
	cur string
	res update.Result
}

// apiUpdateCheck compares the running version with the latest GitHub release.
func (s *Server) apiUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	force := r.URL.Query().Get("force") == "1"
	feed := strings.TrimSpace(os.Getenv("CATTV_UPDATE_FEED"))
	if feed == "" {
		feed = update.DefaultFeed
	}
	now := time.Now()
	if !force {
		updateCache.mu.Lock()
		if !updateCache.at.IsZero() && updateCache.cur == s.opt.Version && now.Sub(updateCache.at) < 10*time.Minute {
			cached := updateCache.res
			updateCache.mu.Unlock()
			writeJSON(w, http.StatusOK, cached)
			return
		}
		updateCache.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(r.Context(), 9*time.Second)
	defer cancel()
	res := update.Check(ctx, &http.Client{Timeout: 9 * time.Second}, s.opt.Version, feed)
	if res.OK {
		updateCache.mu.Lock()
		updateCache.at = now
		updateCache.cur = s.opt.Version
		updateCache.res = res
		updateCache.mu.Unlock()
	}
	writeJSON(w, http.StatusOK, res)
}

// apiOpen hands an http(s) link to the system browser (release page, asset
// downloads). Keeps the embedded WebView on the app itself.
func (s *Server) apiOpen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	u := strings.TrimSpace(in.URL)
	parsed, err := url.Parse(u)
	if err != nil || parsed == nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		writeErr(w, http.StatusBadRequest, "只允许打开 http/https 链接")
		return
	}
	go openSystemURL(parsed.String())
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
