package subtitle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"mujian/internal/model"
)

const (
	osBaseURL    = "https://api.opensubtitles.com/api/v1"
	osMaxResults = 60
)

// ErrNotConfigured is returned when no OpenSubtitles API key is available.
var ErrNotConfigured = errors.New("尚未配置 OpenSubtitles API Key")

// Service provides smart subtitle search and WebVTT caching.
type Service struct {
	client   *http.Client
	cacheDir string
	subf2m   *sfStore
}

// NewService creates a subtitle service backed by cacheDir.
func NewService(client *http.Client, cacheDir string) *Service {
	if cacheDir != "" {
		_ = os.MkdirAll(cacheDir, 0o755)
	}
	return &Service{client: client, cacheDir: cacheDir, subf2m: newSFStore(cacheDir)}
}

func apiKeyFrom(cfg model.SubtitleSettings) string {
	if k := strings.TrimSpace(cfg.APIKey); k != "" {
		return k
	}
	return strings.TrimSpace(os.Getenv("OPENSUBTITLES_API_KEY"))
}

func userAgentFrom(cfg model.SubtitleSettings) string {
	if ua := strings.TrimSpace(cfg.UserAgent); ua != "" {
		return ua
	}
	if ua := strings.TrimSpace(os.Getenv("OPENSUBTITLES_USER_AGENT")); ua != "" {
		return ua
	}
	return "Mujian/1.0"
}

// Configured reports whether an API key is available (never reveals the key).
func (s *Service) Configured(cfg model.SubtitleSettings) bool {
	return apiKeyFrom(cfg) != ""
}

var (
	releaseBrackets = regexp.MustCompile(`[\[\(【（][^\]\)】）]*[\]\)】）]`)
	releaseTags     = regexp.MustCompile(`(?i)\b(1080p|720p|2160p|4k|bluray|blu-ray|web-dl|webrip|hdtv|x264|x265|hevc|h264|aac|hdr|remux|proper|repack)\b`)
	seasonEpisodeRe = regexp.MustCompile(`(?i)\bS\d{1,2}E\d{1,2}\b`)
)

func cleanTitle(s string) string {
	s = strings.TrimSpace(s)
	s = releaseBrackets.ReplaceAllString(s, " ")
	s = seasonEpisodeRe.ReplaceAllString(s, " ")
	s = releaseTags.ReplaceAllString(s, " ")
	if i := strings.Index(s, "-"); i > 2 {
		s = s[:i]
	}
	s = strings.NewReplacer("_", " ", ".", " ").Replace(s)
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}

func extractFormat(fileName, release string) string {
	for _, s := range []string{release, fileName} {
		low := strings.ToLower(strings.TrimSpace(s))
		for _, ext := range []string{"ass", "ssa", "srt", "vtt", "sub"} {
			if strings.HasSuffix(low, "."+ext) || strings.Contains(low, "."+ext+".") || strings.Contains(low, " "+ext+" ") {
				return ext
			}
		}
	}
	return "srt"
}

func jstr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch t := v.(type) {
			case string:
				if strings.TrimSpace(t) != "" {
					return strings.TrimSpace(t)
				}
			case json.Number:
				return t.String()
			case float64:
				return strconv.FormatFloat(t, 'f', -1, 64)
			case bool:
				return strconv.FormatBool(t)
			}
		}
	}
	return ""
}

func jint(m map[string]any, keys ...string) int {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch t := v.(type) {
			case json.Number:
				n, _ := t.Int64()
				return int(n)
			case float64:
				return int(t)
			case string:
				n, _ := strconv.Atoi(strings.TrimSpace(t))
				return n
			}
		}
	}
	return 0
}

func jfloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch t := v.(type) {
			case json.Number:
				f, _ := t.Float64()
				return f
			case float64:
				return t
			case string:
				f, _ := strconv.ParseFloat(strings.TrimSpace(t), 64)
				return f
			}
		}
	}
	return 0
}

func jbool(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch t := v.(type) {
			case bool:
				return t
			case string:
				return strings.EqualFold(t, "true") || t == "1"
			case json.Number:
				return t.String() != "0"
			}
		}
	}
	return false
}

func normalizeRequestedLangs(langs []string) ([]string, map[string]bool) {
	if len(langs) == 0 {
		langs = []string{"zh-cn", "zh-tw", "en"}
	}
	allowed := map[string]bool{}
	out := []string{}
	for _, l := range langs {
		key, _, _ := langInfo(l)
		if key == "unknown" || key == "" {
			continue
		}
		if key == "zh-cn" {
			key = "zh-cn"
		}
		allowed[key] = true
		// OpenSubtitles expects zh-cn / zh-tw / en / ja / ko ...
		apiCode := key
		if !containsStr(out, apiCode) {
			out = append(out, apiCode)
		}
	}
	if len(out) == 0 {
		out = []string{"zh-cn", "zh-tw", "en"}
		allowed = map[string]bool{"zh-cn": true, "zh-tw": true, "en": true}
	}
	return out, allowed
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Search queries OpenSubtitles and ranks the hits with our local matcher.
func (s *Service) Search(ctx context.Context, q Query, cfg model.SubtitleSettings) ([]model.SubtitleCandidate, bool, error) {
	key := apiKeyFrom(cfg)
	langs, allowed := normalizeRequestedLangs(q.Languages)
	if key == "" {
		// No API key: use the keyless community provider so smart match still
		// works on a fresh install.
		cands, err := s.searchSubf2m(ctx, q, cfg)
		if err != nil {
			return nil, true, err
		}
		return RankAndPick(cands, q.Threshold), true, nil
	}
	title := cleanTitle(q.Title)
	if title == "" {
		title = cleanTitle(strings.TrimSuffix(q.FileName, fileExt(q.FileName)))
	}
	if title == "" {
		return nil, true, errors.New("缺少片名，无法搜索字幕")
	}
	params := url.Values{}
	params.Set("query", title)
	params.Set("languages", strings.Join(langs, ","))
	if y := atoiSimple(q.Year); y > 1900 && y < 2100 {
		params.Set("year", strconv.Itoa(y))
	}
	if q.Episode > 0 {
		params.Set("season_number", strconv.Itoa(q.Season))
		params.Set("episode_number", strconv.Itoa(q.Episode))
	}
	cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, osBaseURL+"/subtitles?"+params.Encode(), nil)
	if err != nil {
		return nil, true, err
	}
	req.Header.Set("Api-Key", key)
	req.Header.Set("User-Agent", userAgentFrom(cfg))
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, true, fmt.Errorf("连接字幕服务失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 6<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, true, errors.New("OpenSubtitles 拒绝了请求：请检查 API Key 是否有效")
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, true, errors.New("字幕服务请求过于频繁，请稍后再试")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, true, fmt.Errorf("字幕服务返回 HTTP %d", resp.StatusCode)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var payload map[string]any
	if err := dec.Decode(&payload); err != nil {
		return nil, true, fmt.Errorf("解析字幕响应失败: %w", err)
	}
	data, _ := payload["data"].([]any)
	var cands []model.SubtitleCandidate
	for _, raw := range data {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		attrs, _ := item["attributes"].(map[string]any)
		if attrs == nil {
			continue
		}
		feature, _ := attrs["feature_details"].(map[string]any)
		if feature == nil {
			feature = map[string]any{}
		}
		lang := jstr(attrs, "language")
		key, _, _ := langInfo(lang)
		if len(allowed) > 0 && !allowed[key] {
			continue
		}
		files, _ := attrs["files"].([]any)
		if len(files) == 0 {
			continue
		}
		release := jstr(attrs, "release")
		featureTitle := jstr(feature, "title", "movie_name", "parent_title")
		if featureTitle == "" {
			featureTitle = title
		}
		season := jint(feature, "season_number")
		episode := jint(feature, "episode_number")
		hasEp := episode > 0
		year := jint(feature, "year")
		for fi, rf := range files {
			if len(cands) >= osMaxResults || fi >= 4 {
				break
			}
			fm, ok := rf.(map[string]any)
			if !ok {
				continue
			}
			fileID := jstr(fm, "file_id")
			fileName := jstr(fm, "file_name")
			if fileID == "" {
				continue
			}
			in := CandidateInput{
				ID: "os-" + fileID, Provider: "opensubtitles", Title: featureTitle, Release: release,
				FileName: fileName, Language: lang, Format: extractFormat(fileName, release),
				Downloads: jint(attrs, "download_count"), Rating: jfloat(attrs, "ratings"),
				HearingImp:   jbool(attrs, "hearing_impaired"),
				MachineTrans: jbool(attrs, "machine_translated") || jbool(attrs, "ai_translated"),
				ForeignParts: jbool(attrs, "foreign_parts_only"), Trusted: jbool(attrs, "from_trusted"),
				Season: season, Episode: episode, Year: year, HasEpisode: hasEp, FileID: fileID,
			}
			cands = append(cands, ScoreCandidate(q, in))
		}
	}
	return RankAndPick(cands, q.Threshold), true, nil
}

var safeIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{3,48}$`)

// VTTPath returns the cached WebVTT path for a subtitle id.
func (s *Service) VTTPath(id string) (string, bool) {
	if !safeIDRe.MatchString(id) || s.cacheDir == "" {
		return "", false
	}
	p := filepath.Join(s.cacheDir, id+".vtt")
	if st, err := os.Stat(p); err == nil && st.Size() > 0 {
		return p, true
	}
	return "", false
}

// Download fetches a subtitle file, converts it to WebVTT and caches it.
func (s *Service) Download(ctx context.Context, fileID, fileName string, cfg model.SubtitleSettings) (string, error) {
	fileID = strings.TrimSpace(fileID)
	if fileID == "" {
		return "", errors.New("缺少字幕文件 ID")
	}
	if strings.HasPrefix(fileID, "sf-") {
		return s.cacheSubf2m(ctx, fileID, fileName, cfg)
	}
	id := "os-" + fileID
	if !safeIDRe.MatchString(id) {
		return "", errors.New("无效的字幕文件 ID")
	}
	if _, ok := s.VTTPath(id); ok {
		return id, nil
	}
	key := apiKeyFrom(cfg)
	if key == "" {
		return "", ErrNotConfigured
	}
	numID, err := strconv.Atoi(fileID)
	if err != nil {
		return "", errors.New("无效的字幕文件 ID")
	}
	payload, _ := json.Marshal(map[string]any{"file_id": numID})
	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, osBaseURL+"/download", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Api-Key", key)
	req.Header.Set("User-Agent", userAgentFrom(cfg))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("申请字幕下载失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("字幕下载被拒绝（HTTP %d）", resp.StatusCode)
	}
	var dl struct {
		Link      string `json:"link"`
		FileName  string `json:"file_name"`
		Message   string `json:"message"`
		Remaining int    `json:"remaining"`
	}
	if err := json.Unmarshal(body, &dl); err != nil {
		return "", fmt.Errorf("解析下载响应失败: %w", err)
	}
	if dl.Link == "" {
		msg := dl.Message
		if msg == "" {
			msg = "未返回下载链接（可能今日下载额度已用完）"
		}
		return "", errors.New(msg)
	}
	if dl.FileName != "" {
		fileName = dl.FileName
	}
	lctx, lcancel := context.WithTimeout(ctx, 30*time.Second)
	defer lcancel()
	lreq, err := http.NewRequestWithContext(lctx, http.MethodGet, dl.Link, nil)
	if err != nil {
		return "", err
	}
	lreq.Header.Set("User-Agent", userAgentFrom(cfg))
	lreq.Header.Set("Accept", "*/*")
	lreq.Header.Set("Accept-Encoding", "identity")
	lresp, err := s.client.Do(lreq)
	if err != nil {
		return "", fmt.Errorf("下载字幕文件失败: %w", err)
	}
	defer lresp.Body.Close()
	if lresp.StatusCode < 200 || lresp.StatusCode >= 300 {
		return "", fmt.Errorf("字幕文件地址返回 HTTP %d", lresp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(lresp.Body, 14<<20))
	if err != nil {
		return "", err
	}
	vtt, err := ToVTT(raw, fileName)
	if err != nil {
		return "", err
	}
	if s.cacheDir == "" {
		return "", errors.New("字幕缓存目录不可用")
	}
	dst, ok := s.VTTPath(id)
	if !ok {
		dst = filepath.Join(s.cacheDir, id+".vtt")
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, []byte(vtt), 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	return id, nil
}

// cacheSubf2m downloads a keyless subf2m entry and caches it as WebVTT.
func (s *Service) cacheSubf2m(ctx context.Context, id, fileName string, cfg model.SubtitleSettings) (string, error) {
	if !safeIDRe.MatchString(id) {
		return "", errors.New("无效的字幕文件 ID")
	}
	if _, ok := s.VTTPath(id); ok {
		return id, nil
	}
	raw, name, err := s.downloadSubf2m(ctx, id, cfg)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(name) == "" || fileName != "" {
		if fileName != "" {
			name = fileName
		}
	}
	vtt, err := ToVTT(raw, name)
	if err != nil {
		return "", err
	}
	if s.cacheDir == "" {
		return "", errors.New("字幕缓存目录不可用")
	}
	dst := filepath.Join(s.cacheDir, id+".vtt")
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, []byte(vtt), 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	return id, nil
}
