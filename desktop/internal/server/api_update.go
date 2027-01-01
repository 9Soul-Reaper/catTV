package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"mujian/internal/selfupdate"
	"mujian/internal/update"
)

var updateCache struct {
	mu  sync.Mutex
	at  time.Time
	cur string
	res update.Result
}

func updateFeedURL() string {
	feed := strings.TrimSpace(os.Getenv("CATTV_UPDATE_FEED"))
	if feed == "" {
		feed = update.DefaultFeed
	}
	return feed
}

// currentUpdateInfo returns the (cached) release feed result.
func (s *Server) currentUpdateInfo(ctx context.Context, force bool) update.Result {
	now := time.Now()
	updateCache.mu.Lock()
	if !force && !updateCache.at.IsZero() && updateCache.cur == s.opt.Version && now.Sub(updateCache.at) < 10*time.Minute {
		cached := updateCache.res
		updateCache.mu.Unlock()
		return cached
	}
	updateCache.mu.Unlock()
	res := update.Check(ctx, &http.Client{Timeout: 12 * time.Second}, s.opt.Version, updateFeedURL())
	if res.OK {
		updateCache.mu.Lock()
		updateCache.at = now
		updateCache.cur = s.opt.Version
		updateCache.res = res
		updateCache.mu.Unlock()
	}
	return res
}

// apiUpdateCheck compares the running version with the latest GitHub release.
func (s *Server) apiUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	force := r.URL.Query().Get("force") == "1"
	ctx, cancel := context.WithTimeout(r.Context(), 9*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.currentUpdateInfo(ctx, force))
}

// updateAssetForPlatform picks the release file this build can install by
// itself: the single EXE on Windows, the portable tar.gz on Linux.
func updateAssetForPlatform(res update.Result) *update.Asset {
	var fallback *update.Asset
	for i := range res.Assets {
		a := &res.Assets[i]
		low := strings.ToLower(a.Name)
		if strings.Contains(low, "sha256") || strings.Contains(low, "checksum") || strings.HasSuffix(low, ".txt") {
			continue
		}
		switch runtime.GOOS {
		case "windows":
			if a.Platform == "windows" && strings.HasSuffix(low, ".exe") {
				return a
			}
		case "linux":
			if a.Platform == "linux" {
				if strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz") {
					return a
				}
				if fallback == nil && strings.HasSuffix(low, ".deb") {
					fallback = a
				}
			}
		default:
			if a.Platform == runtime.GOOS {
				return a
			}
		}
	}
	return fallback
}

// apiUpdateDownload starts the in-app download of the newest release asset.
func (s *Server) apiUpdateDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	res := s.currentUpdateInfo(ctx, false)
	if !res.OK {
		msg := res.Error
		if msg == "" {
			msg = "暂时无法连接更新服务"
		}
		writeErr(w, http.StatusBadGateway, msg)
		return
	}
	if !res.HasUpdate {
		writeErr(w, http.StatusConflict, "已经是最新版本 v"+s.opt.Version)
		return
	}
	a := updateAssetForPlatform(res)
	if a == nil {
		writeErr(w, http.StatusNotFound, "没有找到适用于当前系统的安装包，请前往发布页")
		return
	}
	err := s.upd.Start(selfupdate.Asset{
		Version: res.Version, Name: a.Name, URL: a.URL, Size: a.Size, Digest: a.Digest,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": s.upd.State()})
}

// apiUpdateProgress reports download progress for the current update job.
func (s *Server) apiUpdateProgress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, s.upd.State())
}

// apiUpdateInstall swaps the downloaded build in place and restarts the app.
func (s *Server) apiUpdateInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.opt.Quit == nil {
		writeErr(w, http.StatusConflict, "当前为无界面模式，无法自动重启；请从发布页下载新版本")
		return
	}
	if err := s.upd.Install(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": s.upd.State()})
	quit := s.opt.Quit
	go func() {
		time.Sleep(900 * time.Millisecond)
		quit()
	}()
}

// apiUpdateCancel aborts the in-app download.
func (s *Server) apiUpdateCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.upd.Cancel()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": s.upd.State()})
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
