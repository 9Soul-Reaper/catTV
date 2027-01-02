package danmaku

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"mujian/internal/model"
)

const (
	cacheTTL     = 12 * time.Hour
	maxItems     = 8000
	maxLocalText = 80
)

// FetchRequest describes the title/episode currently playing.
type FetchRequest struct {
	Title     string  `json:"title"`
	Year      string  `json:"year"`
	Type      string  `json:"type"`
	Season    int     `json:"season"`
	Episode   int     `json:"episode"`
	Duration  float64 `json:"duration"`
	Force     bool    `json:"force"`
	Candidate string  `json:"candidate,omitempty"` // explicit danmaku source id
}

type cacheDoc struct {
	Items        []model.DanmakuItem `json:"items"`
	Source       string              `json:"source"`
	MatchedTitle string              `json:"matchedTitle"`
	At           int64               `json:"at"`
}

// Service fetches online danmaku from keyless Bilibili, signed DandanPlay, or a
// self-hosted danmu_api server, caches results, and owns the local send pool.
type Service struct {
	client    *http.Client
	cacheDir  string
	localPath string

	mu    sync.Mutex
	local map[string][]model.DanmakuItem

	biliMu     sync.Mutex
	biliCookie string
	biliAt     time.Time

	candMu    sync.Mutex
	candCache map[string]cachedCandidates
}

type cachedCandidates struct {
	at   time.Time
	list []model.DanmakuCandidate
}

// New creates a danmaku service. cacheDir holds TTL caches, dataDir holds the
// persistent local sent-comment pool.
func New(client *http.Client, cacheDir, dataDir string) *Service {
	if cacheDir != "" {
		_ = os.MkdirAll(cacheDir, 0o755)
	}
	if dataDir != "" {
		_ = os.MkdirAll(dataDir, 0o755)
	}
	s := &Service{client: client, cacheDir: cacheDir, localPath: filepath.Join(dataDir, "danmaku-local.json"), local: map[string][]model.DanmakuItem{}, candCache: map[string]cachedCandidates{}}
	s.loadLocal()
	return s
}

func (s *Service) loadLocal() {
	if s.localPath == "" {
		return
	}
	raw, err := os.ReadFile(s.localPath)
	if err != nil {
		return
	}
	var m map[string][]model.DanmakuItem
	if json.Unmarshal(raw, &m) == nil && m != nil {
		s.local = m
	}
}

func (s *Service) saveLocalLocked() error {
	if s.localPath == "" {
		return nil
	}
	raw, err := json.Marshal(s.local)
	if err != nil {
		return err
	}
	tmp := s.localPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.localPath)
}

// Local returns a copy of the locally stored comments for a key.
func (s *Service) Local(key string) []model.DanmakuItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.local[key]
	out := make([]model.DanmakuItem, len(src))
	copy(out, src)
	return out
}

var colorHexRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// Send appends a user comment to the local pool. It is visible immediately on
// this device and persists across restarts.
func (s *Service) Send(key, text string, mode int, color string, size int, at float64) (model.DanmakuItem, error) {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 200 {
		return model.DanmakuItem{}, errors.New("缺少弹幕所属影片标识")
	}
	text = strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	if text == "" {
		return model.DanmakuItem{}, errors.New("弹幕内容不能为空")
	}
	if rs := []rune(text); len(rs) > maxLocalText {
		text = string(rs[:maxLocalText])
	}
	if mode != 1 && mode != 4 && mode != 5 {
		mode = 1
	}
	if !colorHexRe.MatchString(color) {
		color = "#FFFFFF"
	}
	if size < 14 || size > 44 {
		size = 24
	}
	if math.IsNaN(at) || math.IsInf(at, 0) || at < 0 {
		at = 0
	}
	if at > 86400*12 {
		at = 86400 * 12
	}
	item := model.DanmakuItem{
		ID: fmt.Sprintf("local-%d", time.Now().UnixNano()), Time: math.Round(at*100) / 100,
		Mode: mode, Color: strings.ToUpper(color), Size: size, Text: text, Source: "local", Author: "我",
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.local) >= 120 {
		if _, ok := s.local[key]; !ok {
			for k := range s.local {
				delete(s.local, k)
				break
			}
		}
	}
	list := append(s.local[key], item)
	if len(list) > 2000 {
		list = list[len(list)-2000:]
	}
	s.local[key] = list
	if err := s.saveLocalLocked(); err != nil {
		return model.DanmakuItem{}, err
	}
	return item, nil
}

// ClearLocal removes locally stored comments for a key.
func (s *Service) ClearLocal(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.local, key)
	return s.saveLocalLocked()
}

var (
	bracketRe   = regexp.MustCompile(`[\[\(【（][^\]\)】）]*[\]\)】）]`)
	releaseTags = regexp.MustCompile(`(?i)\b(1080p|720p|2160p|4k|bluray|blu-ray|web-dl|webrip|hdtv|x264|x265|hevc|h264|aac|hdr|remux|proper|repack)\b`)
	epSuffixRe  = regexp.MustCompile(`(?i)(第\s*[0-9一二两三四五六七八九十百]+\s*[集话話期季部]|s\d{1,2}e\d{1,2}|s\d{1,2}|season\s*\d+)`)
)

func cleanTitle(s string) string {
	s = strings.TrimSpace(s)
	s = bracketRe.ReplaceAllString(s, " ")
	s = epSuffixRe.ReplaceAllString(s, " ")
	s = releaseTags.ReplaceAllString(s, " ")
	if i := strings.Index(s, "-"); i > 2 {
		s = s[:i]
	}
	s = strings.NewReplacer("_", " ", ".", " ").Replace(s)
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}

func normRunes(s string) []rune {
	var out []rune
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, r)
		}
	}
	return out
}

func diceSimilarity(a, b string) float64 {
	x, y := normRunes(a), normRunes(b)
	if len(x) == 0 || len(y) == 0 {
		return 0
	}
	if string(x) == string(y) {
		return 1
	}
	bigrams := func(r []rune) map[string]bool {
		m := map[string]bool{}
		if len(r) == 1 {
			m[string(r)] = true
			return m
		}
		for i := 0; i+1 < len(r); i++ {
			m[string(r[i:i+2])] = true
		}
		return m
	}
	ba, bb := bigrams(x), bigrams(y)
	if len(ba) == 0 || len(bb) == 0 {
		return 0
	}
	inter := 0
	for k := range ba {
		if bb[k] {
			inter++
		}
	}
	// Substring containment is a strong signal for short Chinese titles.
	sim := 2.0 * float64(inter) / float64(len(ba)+len(bb))
	if strings.Contains(string(y), string(x)) || strings.Contains(string(x), string(y)) {
		if sim < 0.7 {
			sim = 0.7
		}
	}
	return sim
}

func cacheKey(req FetchRequest) string {
	title := strings.ToLower(cleanTitle(req.Title))
	if title == "" {
		title = strings.ToLower(strings.TrimSpace(req.Title))
	}
	// m=2: matching policy version. Bump it whenever title matching rules
	// change so earlier (possibly wrongly matched) cache files are ignored.
	raw := fmt.Sprintf("%s|%s|s%d|e%d|m3", title, strings.TrimSpace(req.Year), req.Season, req.Episode)
	if c := strings.TrimSpace(req.Candidate); c != "" {
		raw += "|c=" + c
	}
	h := sha1.Sum([]byte(raw))
	return hex.EncodeToString(h[:])
}

func (s *Service) cacheFile(req FetchRequest) string {
	if s.cacheDir == "" {
		return ""
	}
	return filepath.Join(s.cacheDir, cacheKey(req)+".json")
}

func (s *Service) readCache(req FetchRequest) (model.DanmakuResult, bool) {
	path := s.cacheFile(req)
	if path == "" {
		return model.DanmakuResult{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return model.DanmakuResult{}, false
	}
	var doc cacheDoc
	if json.Unmarshal(raw, &doc) != nil || len(doc.Items) == 0 {
		return model.DanmakuResult{}, false
	}
	if time.Since(time.Unix(doc.At, 0)) > cacheTTL {
		return model.DanmakuResult{}, false
	}
	return model.DanmakuResult{Items: doc.Items, Source: doc.Source, MatchedTitle: doc.MatchedTitle, Count: len(doc.Items), Cached: true}, true
}

func (s *Service) writeCache(req FetchRequest, res model.DanmakuResult) {
	path := s.cacheFile(req)
	if path == "" || len(res.Items) == 0 {
		return
	}
	doc := cacheDoc{Items: res.Items, Source: res.Source, MatchedTitle: res.MatchedTitle, At: time.Now().Unix()}
	raw, err := json.Marshal(doc)
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, raw, 0o644) == nil {
		_ = os.Rename(tmp, path)
	}
}

type providerOutcome struct {
	items        []model.DanmakuItem
	matchedTitle string
	err          error
}

// splitURLs turns the comma/newline separated customUrl field into a clean
// list of danmu_api bases.
func splitURLs(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == '\n' || r == '\r' || r == ' ' || r == '\t'
	})
	out := make([]string, 0, len(fields))
	seen := map[string]bool{}
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}

// Fetch tries configured providers in priority order and returns the first
// provider that yields comments. Results are cached for 12 hours.
func (s *Service) Fetch(ctx context.Context, req FetchRequest, cfg model.DanmakuSettings) model.DanmakuResult {
	if strings.TrimSpace(req.Title) == "" {
		return model.DanmakuResult{Items: []model.DanmakuItem{}, Message: "缺少片名，无法匹配弹幕"}
	}
	if req.Season < 0 {
		req.Season = 0
	}
	if req.Episode < 0 {
		req.Episode = 0
	}
	if cid := strings.TrimSpace(req.Candidate); cid != "" {
		return s.fetchCandidate(ctx, req, cfg, cid)
	}
	if !req.Force {
		if cached, ok := s.readCache(req); ok {
			cached.Message = "已使用本地缓存"
			return cached
		}
	}
	res := model.DanmakuResult{Items: []model.DanmakuItem{}}
	var msgs []string
	try := func(name string, fn func(context.Context) providerOutcome) bool {
		cctx, cancel := context.WithTimeout(ctx, 9*time.Second)
		defer cancel()
		out := fn(cctx)
		st := model.DanmakuProviderStatus{Name: name, OK: out.err == nil && len(out.items) > 0, Count: len(out.items)}
		if out.err != nil {
			st.Message = out.err.Error()
			msgs = append(msgs, name+"："+out.err.Error())
		} else if len(out.items) == 0 {
			st.Message = "没有找到弹幕"
			msgs = append(msgs, name+"：没有找到弹幕")
		} else {
			st.Message = fmt.Sprintf("%d 条", len(out.items))
		}
		res.Providers = append(res.Providers, st)
		if len(out.items) > 0 {
			items := out.items
			sort.SliceStable(items, func(i, j int) bool { return items[i].Time < items[j].Time })
			if len(items) > maxItems {
				items = items[:maxItems]
			}
			res.Items = items
			res.Count = len(items)
			res.Source = name
			res.MatchedTitle = out.matchedTitle
			res.Message = fmt.Sprintf("已加载 %d 条弹幕 · %s", len(items), name)
			return true
		}
		return false
	}

	customs := splitURLs(cfg.CustomURL)
	for i, base := range customs {
		name := "danmu_api"
		if i > 0 {
			name = fmt.Sprintf("danmu_api-%d", i+1)
		}
		if try(name, func(c context.Context) providerOutcome { return s.fetchCustom(c, req, base) }) {
			s.writeCache(req, res)
			return res
		}
	}
	if strings.TrimSpace(cfg.DanDanAppID) != "" && strings.TrimSpace(cfg.DanDanSecret) != "" {
		if try("弹弹play", func(c context.Context) providerOutcome { return s.fetchDandan(c, req, cfg) }) {
			s.writeCache(req, res)
			return res
		}
	}
	if cfg.Bilibili {
		// Keyless providers, best quality first: official Bilibili bangumi /
		// film entries, then iQiyi (mainland dramas/films/variety shows), then
		// user uploads. UGC used to come before iQiyi and matched random clips
		// for shows that only iQiyi carries properly.
		if try("哔哩哔哩番剧", func(c context.Context) providerOutcome { return s.fetchBiliPGC(c, req) }) {
			s.writeCache(req, res)
			return res
		}
		if try("爱奇艺", func(c context.Context) providerOutcome { return s.fetchIQAuto(c, req) }) {
			s.writeCache(req, res)
			return res
		}
		if try("bilibili", func(c context.Context) providerOutcome { return s.fetchBiliUGC(c, req) }) {
			s.writeCache(req, res)
			return res
		}
	}
	if len(res.Providers) == 0 {
		res.Message = "没有启用在线弹幕源。可在「设置 → 弹幕」打开 Bilibili 公开弹幕，或填写弹弹play / danmu_api 配置。"
	} else if len(msgs) > 0 {
		res.Message = strings.Join(msgs, "；")
	}
	return res
}
