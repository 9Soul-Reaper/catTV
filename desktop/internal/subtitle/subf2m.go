package subtitle

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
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
	"sync"
	"time"

	"mujian/internal/model"
)

// Subf2m is a keyless subtitle community that exposes plain HTML pages and a
// direct zip download per subtitle. It complements OpenSubtitles: no API key
// is required, so out-of-the-box "smart match" works on both platforms.
const subf2mBase = "https://subf2m.co"

var (
	sfHrefRe      = regexp.MustCompile(`class='download[^']*'\s+href='/subtitles/([^/']+)/([a-z-]+)/(\d+)'`)
	sfLangLabelRe = regexp.MustCompile(`<span class='language[^>]*>([^<]*)</span>`)
	sfListRe      = regexp.MustCompile(`(?s)<ul class='scrolllist'>(.*?)</ul>`)
	sfLiRe        = regexp.MustCompile(`(?s)<li>([^<]+)</li>`)
	sfTitleRe     = regexp.MustCompile(`<a\s+href='/subtitles/([^'/]+)'[^>]*>([^<]+)</a>`)
	sfSlugRe      = regexp.MustCompile(`[^a-z0-9]+`)
	sfYearRe      = regexp.MustCompile(`(19\d{2}|20\d{2})`)
	sfEpRe        = regexp.MustCompile(`(?i)s(\d{1,2})[\s._-]*e(\d{1,3})`)
)

// sfRef remembers how to download a subtitle that was listed on subf2m.
type sfRef struct {
	Slug string `json:"slug"`
	Lang string `json:"lang"`
	Num  string `json:"num"`
	Name string `json:"name"`
}

type sfStore struct {
	mu   sync.Mutex
	path string
	m    map[string]sfRef
}

func newSFStore(cacheDir string) *sfStore {
	st := &sfStore{m: map[string]sfRef{}}
	if cacheDir != "" {
		st.path = filepath.Join(cacheDir, "subf2m-index.json")
		if raw, err := os.ReadFile(st.path); err == nil {
			_ = json.Unmarshal(raw, &st.m)
		}
	}
	return st
}

func (st *sfStore) put(id string, ref sfRef) {
	if st == nil {
		return
	}
	st.mu.Lock()
	st.m[id] = ref
	snapshot, _ := json.Marshal(st.m)
	path := st.path
	st.mu.Unlock()
	if path != "" {
		tmp := path + ".tmp"
		if os.WriteFile(tmp, snapshot, 0o644) == nil {
			_ = os.Rename(tmp, path)
		}
	}
}

func (st *sfStore) get(id string) (sfRef, bool) {
	if st == nil {
		return sfRef{}, false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	r, ok := st.m[id]
	return r, ok
}

func sfHash(slug, lang, num string) string {
	sum := sha1.Sum([]byte(slug + "|" + lang + "|" + num))
	return "sf-" + hex.EncodeToString(sum[:8])
}

// sfLang maps a subf2m URL language segment to our internal code.
func sfLang(code string) (key, label string) {
	switch strings.ToLower(code) {
	case "chinese-bg-code", "chinese", "chinese-simplified", "chinese-simplified-bg":
		return "zh-cn", "简体中文"
	case "chinese-traditional", "chinese-big5", "chinese-t":
		return "zh-tw", "繁体中文"
	case "english":
		return "en", "English"
	case "japanese":
		return "ja", "日本語"
	case "korean":
		return "ko", "한국어"
	case "french":
		return "fr", "Français"
	case "german":
		return "de", "Deutsch"
	case "spanish":
		return "es", "Español"
	case "russian":
		return "ru", "Русский"
	}
	// Any other language is kept as-is; the scorer filters by user preference.
	return strings.ReplaceAll(strings.ToLower(code), "-", "_"), strings.Title(strings.ReplaceAll(code, "-", " "))
}

func (s *Service) sfGet(ctx context.Context, rawurl string, cfg model.SubtitleSettings) ([]byte, int, error) {
	cctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", userAgentFrom(cfg))
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("连接字幕站点失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 6<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

func (s *Service) sfStore() *sfStore {
	return s.subf2m
}

func slugifyTitle(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = sfSlugRe.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

// sfResolveSlug turns a movie title into the subf2m slug used in URLs.
func (s *Service) sfResolveSlug(ctx context.Context, title string, cfg model.SubtitleSettings) string {
	body, code, err := s.sfGet(ctx, subf2mBase+"/subtitles/searchbytitle?query="+url.QueryEscape(title), cfg)
	if err == nil && code == 200 {
		norm := strings.ToLower(strings.TrimSpace(title))
		var best string
		for _, m := range sfTitleRe.FindAllStringSubmatch(string(body), -1) {
			slug := m[1]
			label := strings.ToLower(strings.TrimSpace(htmlUnescape(m[2])))
			if label == norm || slugifyTitle(label) == slugifyTitle(norm) {
				return slug
			}
			if best == "" && strings.Contains(label, norm) {
				best = slug
			}
		}
		if best != "" {
			return best
		}
	}
	return slugifyTitle(title)
}

func htmlUnescape(s string) string {
	r := strings.NewReplacer("&amp;", "&", "&#39;", "'", "&quot;", `"`, "&lt;", "<", "&gt;", ">", "&nbsp;", " ")
	return r.Replace(s)
}

func sfParseItems(html string, slug string) []sfItem {
	var items []sfItem
	for _, chunk := range strings.Split(html, "<li class='item")[1:] {
		m := sfHrefRe.FindStringSubmatch(chunk)
		if m == nil {
			continue
		}
		it := sfItem{Slug: m[1], Lang: m[2], Num: m[3]}
		if lm := sfLangLabelRe.FindStringSubmatch(chunk); lm != nil {
			it.LangLabel = strings.TrimSpace(htmlUnescape(lm[1]))
		}
		if ul := sfListRe.FindStringSubmatch(chunk); ul != nil {
			for _, li := range sfLiRe.FindAllStringSubmatch(ul[1], -1) {
				v := strings.TrimSpace(htmlUnescape(li[1]))
				if v != "" {
					it.Lines = append(it.Lines, v)
				}
				if len(it.Lines) >= 4 {
					break
				}
			}
		}
		items = append(items, it)
	}
	return items
}

type sfItem struct {
	Slug      string
	Lang      string
	Num       string
	LangLabel string
	Lines     []string
}

// searchSubf2m lists candidates from subf2m and maps them into our model.
func (s *Service) searchSubf2m(ctx context.Context, q Query, cfg model.SubtitleSettings) ([]model.SubtitleCandidate, error) {
	title := cleanTitle(q.Title)
	if title == "" {
		title = cleanTitle(strings.TrimSuffix(q.FileName, fileExt(q.FileName)))
	}
	if title == "" {
		return nil, errors.New("缺少片名，无法搜索字幕")
	}
	_, allowed := normalizeRequestedLangs(q.Languages)
	slug := s.sfResolveSlug(ctx, title, cfg)
	if slug == "" {
		return nil, errors.New("没有找到匹配的字幕")
	}
	body, code, err := s.sfGet(ctx, subf2mBase+"/subtitles/"+slug, cfg)
	if err != nil {
		return nil, err
	}
	if code == 404 {
		return nil, errors.New("字幕站没有收录这部影片")
	}
	if code < 200 || code >= 300 {
		return nil, fmt.Errorf("字幕站返回 HTTP %d", code)
	}
	items := sfParseItems(string(body), slug)
	if len(items) == 0 {
		return nil, errors.New("字幕站没有返回可用条目")
	}
	store := s.sfStore()
	year := atoiSimple(q.Year)
	var cands []model.SubtitleCandidate
	perLang := map[string]int{}
	for _, it := range items {
		if len(cands) >= 64 {
			break
		}
		langKey, _ := sfLang(it.Lang)
		if allowed != nil && len(allowed) > 1 && !allowed[langKey] {
			continue
		}
		// Keep a balanced list: the site groups entries by language, so an
		// early hard cap would return only the first language in the page.
		if perLang[langKey] >= 10 {
			continue
		}
		rank := perLang[langKey]
		perLang[langKey]++
		release := ""
		fileName := ""
		if len(it.Lines) > 0 {
			release = it.Lines[0]
			fileName = it.Lines[0]
		}
		if len(it.Lines) > 1 {
			fileName = it.Lines[1]
		}
		season, episode, hasEp := 0, 0, false
		for _, ln := range it.Lines {
			if em := sfEpRe.FindStringSubmatch(ln); em != nil {
				season, _ = strconv.Atoi(em[1])
				episode, _ = strconv.Atoi(em[2])
				hasEp = true
				break
			}
		}
		if hasEp && q.Episode > 0 && episode != q.Episode {
			// Still list it, the scorer will penalise the mismatch, but skip
			// seasons that clearly differ to keep the list short.
			if q.Season > 0 && season > 0 && season != q.Season {
				continue
			}
		}
		itemYear := year
		if ym := sfYearRe.FindStringSubmatch(release); ym != nil && itemYear == 0 {
			itemYear, _ = strconv.Atoi(ym[1])
		}
		id := sfHash(slug, it.Lang, it.Num)
		store.put(id, sfRef{Slug: slug, Lang: it.Lang, Num: it.Num, Name: fileName})
		in := CandidateInput{
			ID: id, Provider: "subf2m", Title: title, Release: release, FileName: fileName,
			Language: langKey, Format: "srt", FileID: id, Year: itemYear,
			Season: season, Episode: episode, HasEpisode: hasEp,
			// The site exposes no download counters: early listing positions are
			// treated as the trusted pick for each language instead.
			Downloads: 0, Rating: 0, Trusted: rank < 3,
		}
		cands = append(cands, ScoreCandidate(q, in))
	}
	if len(cands) == 0 {
		return nil, errors.New("没有符合语言偏好的字幕")
	}
	return cands, nil
}

// downloadSubf2m fetches the zip for a listed entry and returns raw subtitle text.
func (s *Service) downloadSubf2m(ctx context.Context, id string, cfg model.SubtitleSettings) ([]byte, string, error) {
	ref, ok := s.sfStore().get(id)
	if !ok {
		return nil, "", errors.New("字幕条目已过期，请重新匹配")
	}
	if ref.Slug == "" || ref.Lang == "" || ref.Num == "" {
		return nil, "", errors.New("无效的字幕条目")
	}
	body, code, err := s.sfGet(ctx, subf2mBase+"/subtitles/"+ref.Slug+"/"+ref.Lang+"/"+ref.Num+"/download", cfg)
	if err != nil {
		return nil, "", err
	}
	if code < 200 || code >= 300 {
		return nil, "", fmt.Errorf("字幕下载返回 HTTP %d", code)
	}
	// Zip package (usual case) or a direct subtitle file.
	if len(body) > 4 && bytes.Equal(body[:4], []byte("PK\x03\x04")) {
		zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
		if err != nil {
			return nil, "", errors.New("字幕压缩包解析失败")
		}
		var bestName string
		var bestData []byte
		rank := func(n string) int {
			l := strings.ToLower(n)
			switch {
			case strings.HasSuffix(l, ".srt"):
				return 3
			case strings.HasSuffix(l, ".ass"), strings.HasSuffix(l, ".ssa"):
				return 2
			case strings.HasSuffix(l, ".vtt"):
				return 1
			}
			return 0
		}
		for _, f := range zr.File {
			if f.FileInfo().IsDir() || rank(f.Name) == 0 || f.UncompressedSize64 > 6<<20 {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				continue
			}
			data, rerr := io.ReadAll(io.LimitReader(rc, 6<<20))
			_ = rc.Close()
			if rerr != nil || len(data) == 0 {
				continue
			}
			if bestData == nil || rank(f.Name) > rank(bestName) {
				bestName, bestData = f.Name, data
			}
		}
		if bestData == nil {
			return nil, "", errors.New("压缩包里没有可用的字幕文件")
		}
		base := filepath.Base(bestName)
		if ref.Name == "" {
			ref.Name = base
		}
		return bestData, ref.Name, nil
	}
	name := ref.Name
	if name == "" {
		name = "subtitle.srt"
	}
	return body, name, nil
}
