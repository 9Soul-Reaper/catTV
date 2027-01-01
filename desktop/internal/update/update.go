// Package update checks the GitHub releases feed for a newer catTV build.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DefaultFeed is the latest-release endpoint of the public repository. It can
// be overridden with the CATTV_UPDATE_FEED environment variable (useful for
// mirrors and for local testing).
const DefaultFeed = "https://api.github.com/repos/9Soul-Reaper/catTV/releases/latest"

// Asset is one downloadable file attached to a release.
type Asset struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Size     int64  `json:"size,omitempty"`
	Platform string `json:"platform,omitempty"` // windows | android | linux | other
	Label    string `json:"label,omitempty"`
	Digest   string `json:"digest,omitempty"` // "sha256:<hex>" when the feed provides it
}

// Result is the payload returned by /api/update/check and shown in the dialog.
type Result struct {
	OK          bool    `json:"ok"`
	Current     string  `json:"current"`
	Version     string  `json:"version,omitempty"`
	Name        string  `json:"name,omitempty"`
	Notes       string  `json:"notes,omitempty"`
	URL         string  `json:"url,omitempty"`
	PublishedAt string  `json:"publishedAt,omitempty"`
	Assets      []Asset `json:"assets,omitempty"`
	HasUpdate   bool    `json:"hasUpdate"`
	Error       string  `json:"error,omitempty"`
}

type githubRelease struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	HTMLURL     string `json:"html_url"`
	PublishedAt string `json:"published_at"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	Message     string `json:"message"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
		Digest             string `json:"digest"`
	} `json:"assets"`
	// Flat shape used by simple mirrors and local test feeds.
	Version string  `json:"version"`
	Notes   string  `json:"notes"`
	URL     string  `json:"url"`
	Files   []Asset `json:"files"`
}

// Check downloads the release feed and compares it with current.
func Check(ctx context.Context, client *http.Client, current, feed string) Result {
	res := Result{Current: current, Assets: []Asset{}}
	if strings.TrimSpace(feed) == "" {
		feed = DefaultFeed
	}
	if client == nil {
		client = &http.Client{Timeout: 9 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feed, nil)
	if err != nil {
		res.Error = "更新地址无效"
		return res
	}
	req.Header.Set("Accept", "application/vnd.github+json, application/json")
	req.Header.Set("User-Agent", "catTV/1.0 (+https://github.com/9Soul-Reaper/catTV)")
	resp, err := client.Do(req)
	if err != nil {
		res.Error = "无法连接更新服务"
		return res
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		res.Error = "读取更新信息失败"
		return res
	}
	if resp.StatusCode == http.StatusNotFound {
		res.Error = "还没有发布记录"
		return res
	}
	if resp.StatusCode >= 400 {
		res.Error = fmt.Sprintf("更新服务返回 %d", resp.StatusCode)
		return res
	}
	var raw githubRelease
	if err := json.Unmarshal(body, &raw); err != nil {
		res.Error = "更新信息解析失败"
		return res
	}
	if raw.Message != "" && raw.TagName == "" && raw.Version == "" {
		res.Error = "更新服务：" + raw.Message
		return res
	}
	ver := extractVersion(raw.TagName)
	if ver == "" {
		ver = extractVersion(raw.Version)
	}
	if ver == "" {
		res.Error = "发布信息里没有版本号"
		return res
	}
	res.Version = ver
	res.Name = strings.TrimSpace(raw.Name)
	res.Notes = raw.Body
	if res.Notes == "" {
		res.Notes = raw.Notes
	}
	res.URL = raw.HTMLURL
	if res.URL == "" {
		res.URL = raw.URL
	}
	if res.URL == "" {
		// Derive the human readable release page from a github feed URL.
		if i := strings.Index(feed, "/repos/"); i > 0 && strings.HasSuffix(feed, "/releases/latest") {
			res.URL = feed[:i] + strings.TrimSuffix(feed[i:], "/releases/latest") + "/releases/latest"
		}
	}
	res.PublishedAt = raw.PublishedAt
	for _, a := range raw.Assets {
		if a.BrowserDownloadURL == "" {
			continue
		}
		res.Assets = append(res.Assets, classify(a.Name, a.BrowserDownloadURL, a.Size, a.Digest))
	}
	for _, a := range raw.Files {
		if a.URL == "" {
			continue
		}
		if a.Platform == "" {
			a.Platform = platformOf(a.Name)
		}
		if a.Label == "" {
			a.Label = labelOf(a.Name, a.Platform)
		}
		res.Assets = append(res.Assets, a)
	}
	order := map[string]int{"windows": 0, "android": 1, "linux": 2, "other": 3}
	sort.SliceStable(res.Assets, func(i, j int) bool {
		return order[res.Assets[i].Platform] < order[res.Assets[j].Platform]
	})
	res.HasUpdate = newer(ver, current)
	res.OK = true
	return res
}

var versionRe = regexp.MustCompile(`\d+(?:\.\d+){1,3}`)

func extractVersion(s string) string {
	s = strings.TrimSpace(s)
	if m := versionRe.FindString(s); m != "" {
		return strings.TrimSuffix(m, ".")
	}
	return strings.TrimLeft(s, "vV")
}

func parts(v string) []int {
	v = strings.TrimLeft(strings.TrimSpace(v), "vV")
	segs := strings.Split(v, ".")
	out := make([]int, 0, len(segs))
	for _, s := range segs {
		n, _ := strconv.Atoi(strings.TrimFunc(s, func(r rune) bool { return r < '0' || r > '9' }))
		out = append(out, n)
	}
	return out
}

// newer reports whether latest is strictly greater than current.
func newer(latest, current string) bool {
	a, b := parts(latest), parts(current)
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		x, y := 0, 0
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x > y
		}
	}
	return false
}

func platformOf(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.HasSuffix(n, ".exe"):
		return "windows"
	case strings.HasSuffix(n, ".apk"):
		return "android"
	case strings.HasSuffix(n, ".deb"), strings.HasSuffix(n, ".appimage"), strings.Contains(n, "linux"):
		return "linux"
	default:
		return "other"
	}
}

func labelOf(name, platform string) string {
	n := strings.ToLower(name)
	if strings.Contains(n, "sha256") || strings.Contains(n, "checksum") {
		return "SHA-256 校验文件"
	}
	switch platform {
	case "windows":
		return "Windows x64 安装包（单文件 EXE）"
	case "android":
		return "Android 安装包（APK）"
	case "linux":
		if strings.HasSuffix(n, ".deb") {
			return "Linux x64 安装包（DEB）"
		}
		return "Linux x64 便携包（tar.gz）"
	default:
		return name
	}
}

func classify(name, url string, size int64, digest string) Asset {
	p := platformOf(name)
	return Asset{Name: name, URL: url, Size: size, Platform: p, Label: labelOf(name, p), Digest: strings.TrimSpace(digest)}
}

// ErrNotModified is reserved for future conditional requests.
var ErrNotModified = errors.New("not modified")
