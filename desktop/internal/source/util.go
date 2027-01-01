package source

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"mujian/internal/model"
)

const defaultUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

var (
	tagRe   = regexp.MustCompile(`<[^>]+>`)
	spaceRe = regexp.MustCompile(`\s+`)
	yearRe  = regexp.MustCompile(`(19|20)\d{2}`)
)

func splitMulti(s, sep string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, sep)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func anyString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return t.String()
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	case []any:
		parts := make([]string, 0, len(t))
		for _, x := range t {
			if s := anyString(x); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, " / ")
	default:
		return strings.TrimSpace(fmt.Sprint(t))
	}
}

func mapStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s := anyString(v); s != "" {
				return s
			}
		}
	}
	return ""
}

func normTitle(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func stripHTML(s string) string {
	s = tagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func resolveRef(raw, base string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		if u, err := url.Parse(base); err == nil && u.Scheme != "" {
			return u.Scheme + ":" + raw
		}
		return "https:" + raw
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if ref.IsAbs() {
		return raw
	}
	b, err := url.Parse(base)
	if err != nil {
		return raw
	}
	return b.ResolveReference(ref).String()
}

func httpURL(raw, base string) string {
	u := resolveRef(raw, base)
	lower := strings.ToLower(u)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return u
	}
	return ""
}

// buildURL merges query params into a CMS endpoint without dropping existing ones.
func buildURL(api string, params map[string]string) string {
	u, err := url.Parse(strings.TrimSpace(api))
	if err != nil {
		return api
	}
	q := u.Query()
	for k, v := range params {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func defaultHeaders(custom map[string]string) map[string]string {
	h := map[string]string{
		"User-Agent":      defaultUA,
		"Accept":          "application/json,text/plain,*/*",
		"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.6",
	}
	for k, v := range custom {
		if strings.TrimSpace(k) != "" && v != "" {
			h[k] = v
		}
	}
	return h
}

func fetchBytes(ctx context.Context, client *http.Client, rawurl string, headers map[string]string, maxBytes int64) ([]byte, http.Header, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return nil, nil, rawurl, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, rawurl, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.Header, resp.Request.URL.String(), fmt.Errorf("上游返回 HTTP %d", resp.StatusCode)
	}
	if maxBytes <= 0 {
		maxBytes = 8 << 20
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, resp.Header, resp.Request.URL.String(), err
	}
	if int64(len(body)) > maxBytes {
		return nil, resp.Header, resp.Request.URL.String(), fmt.Errorf("上游响应超过 %d MiB 限制", maxBytes>>20)
	}
	return body, resp.Header, resp.Request.URL.String(), nil
}

func withTimeout(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if d <= 0 {
		d = 8 * time.Second
	}
	return context.WithTimeout(parent, d)
}

func limitItems(items []model.MediaItem, n int) []model.MediaItem {
	if n > 0 && len(items) > n {
		return items[:n]
	}
	return items
}

func dedupeItems(items []model.MediaItem) []model.MediaItem {
	seen := map[string]bool{}
	out := make([]model.MediaItem, 0, len(items))
	for _, it := range items {
		k := it.Source + "|" + it.VodID
		if it.VodID == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, it)
	}
	return out
}

func nowMillis() int64 { return time.Now().UnixMilli() }

// cleanQuery turns a messy release name into a subtitle search phrase.
func cleanQuery(s string) string {
	s = stripHTML(s)
	repl := strings.NewReplacer("[", " ", "]", " ", "(", " ", ")", " ", "【", " ", "】", " ", "（", " ", "）", " ", "_", " ", ".", " ")
	s = repl.Replace(s)
	// Drop release-group suffix after a dash and common tags.
	if i := strings.Index(s, "-"); i > 2 {
		s = s[:i]
	}
	tags := []string{"1080p", "720p", "2160p", "4k", "bluray", "web-dl", "webrip", "hdtv", "x264", "x265", "hevc", "h264", "aac", "hdr", "remux", "内封", "中字", "国语", "双语"}
	lower := strings.ToLower(s)
	for _, t := range tags {
		lower = strings.ReplaceAll(lower, t, " ")
	}
	if m := yearRe.FindStringIndex(lower); m != nil && m[0] > 0 {
		lower = lower[:m[0]] + " " + lower[m[1]:]
	}
	return strings.TrimSpace(spaceRe.ReplaceAllString(lower, " "))
}

// ParseType maps upstream Chinese type labels to our coarse category keys.
func ParseType(s string) string {
	l := strings.ToLower(s)
	switch {
	case strings.Contains(l, "动画") || strings.Contains(l, "动漫") || strings.Contains(l, "anime"):
		return "anime"
	case strings.Contains(l, "纪录") || strings.Contains(l, "记录"):
		return "doc"
	case strings.Contains(l, "综艺") || strings.Contains(l, "真人秀") || strings.Contains(l, "脱口秀"):
		return "variety"
	case strings.Contains(l, "短剧") || strings.Contains(l, "短"):
		return "short"
	case strings.Contains(l, "剧") || strings.Contains(l, "电视") || strings.Contains(l, "tv"):
		return "tv"
	case strings.Contains(l, "电影") || strings.Contains(l, "片") || strings.Contains(l, "movie") || strings.Contains(l, "film"):
		return "movie"
	default:
		return l
	}
}
