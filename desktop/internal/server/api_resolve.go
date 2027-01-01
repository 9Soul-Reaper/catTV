package server

import (
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Many scraped catalogues now hand out HTML "share" pages (/share/<hash>)
// instead of a direct m3u8. Those pages embed the stream address in a small
// inline script; resolving it server-side lets the player open the real HLS
// stream while keeping the browser on the local origin.

var (
	shareVarRe  = regexp.MustCompile(`(?i)(?:const|let|var)\s+(?:url|playUrl|play_url|videoUrl|video_url|m3u8|streamUrl)\s*=\s*["']([^"']+)["']`)
	shareJSONRe = regexp.MustCompile(`"(?:url|playUrl|play_url|videoUrl|video_url|m3u8|streamUrl)"\s*:\s*"([^"]+)"`)
	m3u8AbsRe   = regexp.MustCompile(`(https?://[^\s"'<>\\]+\.m3u8(?:\?[^\s"'<>\\]*)?)`)
	m3u8RelRe   = regexp.MustCompile(`["']([^"']+\.m3u8(?:\?[^"']*)?)["']`)
	mediaRelRe  = regexp.MustCompile(`["']([^"']+\.(?:mp4|flv)(?:\?[^"']*)?)["']`)
)

var resolveCache = struct {
	mu sync.Mutex
	m  map[string]resolveEntry
}{m: map[string]resolveEntry{}}

type resolveEntry struct {
	u  string
	ok bool
	at time.Time
}

func isDirectMediaPath(p string) bool {
	l := strings.ToLower(p)
	for _, ext := range []string{".m3u8", ".mp4", ".flv", ".mkv", ".webm", ".mov", ".ts"} {
		if strings.HasSuffix(l, ext) {
			return true
		}
	}
	return false
}

// resolveStreamURL fetches a player/share page and extracts the media URL it
// embeds. It returns ok=false when the page carries no recognizable stream.
func resolveStreamURL(r *http.Request, raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", false
	}
	if isDirectMediaPath(u.Path) {
		return raw, true
	}
	resolveCache.mu.Lock()
	if e, ok := resolveCache.m[raw]; ok && time.Since(e.at) < 15*time.Minute {
		resolveCache.mu.Unlock()
		return e.u, e.ok
	}
	resolveCache.mu.Unlock()

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, raw, nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.6")
	req.Header.Set("Referer", u.Scheme+"://"+u.Host+"/")
	client := &http.Client{Timeout: 7 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	text := string(body)
	base := resp.Request.URL
	patterns := []*regexp.Regexp{m3u8AbsRe, shareVarRe, shareJSONRe, m3u8RelRe, mediaRelRe}
	resolved := ""
	for _, re := range patterns {
		ms := re.FindAllStringSubmatch(text, 6)
		for _, m := range ms {
			if len(m) < 2 {
				continue
			}
			c := strings.TrimSpace(strings.ReplaceAll(m[1], `\/`, `/`))
			if c == "" {
				continue
			}
			cu, cerr := url.Parse(c)
			if cerr != nil {
				continue
			}
			abs := base.ResolveReference(cu)
			if abs.Scheme != "http" && abs.Scheme != "https" {
				continue
			}
			resolved = abs.String()
			break
		}
		if resolved != "" {
			break
		}
	}
	resolveCache.mu.Lock()
	if len(resolveCache.m) > 300 {
		resolveCache.m = map[string]resolveEntry{}
	}
	resolveCache.m[raw] = resolveEntry{u: resolved, ok: resolved != "", at: time.Now()}
	resolveCache.mu.Unlock()
	return resolved, resolved != ""
}

// apiResolve turns a share/player page URL into the direct stream it embeds.
func (s *Server) apiResolve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	u, err := url.Parse(raw)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		writeErr(w, http.StatusBadRequest, "播放地址无效")
		return
	}
	if isDirectMediaPath(u.Path) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": raw, "direct": true})
		return
	}
	resolved, ok := resolveStreamURL(r, raw)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "没有找到可播放的视频流"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": resolved})
}
