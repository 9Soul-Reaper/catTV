package danmaku

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type pgcHit struct {
	SeasonID int64
	Title    string
	OrgTitle string
	TypeName string
	Score    float64
}

type pgcEpisode struct {
	Cid      int64
	EpID     int64
	Title    string
	Long     string
	Duration int
}

var cnNum = map[rune]int{'一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9, '十': 10}

var seasonRe = regexp.MustCompile(`(?i)(?:第\s*([0-9一二两三四五六七八九十]{1,3})\s*季|season\s*([0-9]{1,2}))`)

func parseSeasonNumber(title string) int {
	m := seasonRe.FindStringSubmatch(title)
	if len(m) < 3 {
		return 0
	}
	raw := m[1]
	if raw == "" {
		raw = m[2]
	}
	if n, err := strconv.Atoi(raw); err == nil {
		return n
	}
	rs := []rune(raw)
	if len(rs) == 1 {
		return cnNum[rs[0]]
	}
	if rs[0] == '十' && len(rs) == 2 {
		return 10 + cnNum[rs[1]]
	}
	if len(rs) == 2 && rs[1] == '十' {
		return cnNum[rs[0]] * 10
	}
	if len(rs) == 3 && rs[1] == '十' {
		return cnNum[rs[0]]*10 + cnNum[rs[2]]
	}
	return 0
}

func (s *Service) biliSearchPGC(ctx context.Context, searchType, keyword string) ([]pgcHit, error) {
	q := url.Values{}
	q.Set("search_type", searchType)
	q.Set("keyword", keyword)
	q.Set("page", "1")
	body, err := s.biliGet(ctx, biliSearch+"?"+q.Encode(), "https://search.bilibili.com/")
	if err != nil {
		return nil, err
	}
	m, err := decodeMap(body)
	if err != nil {
		return nil, err
	}
	if code := jsonInt64(m, "code"); code != 0 {
		return nil, fmt.Errorf("Bilibili 番剧搜索失败（%d %s）", code, jsonStr(m, "message"))
	}
	data, _ := m["data"].(map[string]any)
	arr, _ := data["result"].([]any)
	out := make([]pgcHit, 0, len(arr))
	for _, x := range arr {
		rm, ok := x.(map[string]any)
		if !ok {
			continue
		}
		sid := jsonInt64(rm, "season_id")
		title := cleanBiliTitle(jsonStr(rm, "title"))
		if sid == 0 || title == "" {
			continue
		}
		out = append(out, pgcHit{
			SeasonID: sid, Title: title, OrgTitle: cleanBiliTitle(jsonStr(rm, "org_title")),
			TypeName: jsonStr(rm, "season_type_name"),
		})
	}
	return out, nil
}

func scorePGCHit(req FetchRequest, h pgcHit) float64 {
	sim := diceSimilarity(req.Title, h.Title)
	if sim < 0.55 {
		// Also compare against org title for latin queries.
		if orgSim := diceSimilarity(req.Title, h.OrgTitle); orgSim > sim {
			sim = orgSim
		}
	}
	if sim < 0.75 {
		// "弹速狂飙" must not match "狂飙": a partial title overlap is a
		// different work and would attach the wrong comments to the film.
		return -1000
	}
	score := sim * 100
	if sim >= 0.9 {
		score += 20
	}
	// Strict season affinity: never borrow season 1 comments for season 3.
	sn := parseSeasonNumber(h.Title)
	candSeason := sn
	if candSeason == 0 {
		candSeason = 1
	}
	wantSeason := req.Season
	if wantSeason <= 0 {
		wantSeason = 1
	}
	if candSeason != wantSeason {
		return -1000
	}
	score += 22
	// Type hints.
	typ := req.Type
	if strings.Contains(typ, "动画") || strings.Contains(typ, "动漫") || strings.Contains(typ, "番") {
		if h.TypeName == "番剧" {
			score += 10
		}
	} else if strings.Contains(typ, "电影") || strings.Contains(typ, "剧") || strings.Contains(typ, "综艺") || strings.Contains(typ, "纪录") {
		if h.TypeName == "电影" || h.TypeName == "电视剧" || h.TypeName == "纪录片" || h.TypeName == "综艺" {
			score += 10
		}
	}
	// Movie queries should not pick a multi-season series unless title really matches.
	if req.Episode == 0 && sn > 1 {
		score -= 8
	}
	return score
}

func (s *Service) biliSeasonEpisodes(ctx context.Context, seasonID int64) (string, []pgcEpisode, error) {
	body, err := s.biliGet(ctx, fmt.Sprintf("https://api.bilibili.com/pgc/view/web/season?season_id=%d", seasonID), "https://www.bilibili.com/")
	if err != nil {
		return "", nil, err
	}
	m, err := decodeMap(body)
	if err != nil {
		return "", nil, err
	}
	if code := jsonInt64(m, "code"); code != 0 {
		return "", nil, fmt.Errorf("Bilibili 番剧详情失败（%d）", code)
	}
	result, _ := m["result"].(map[string]any)
	if result == nil {
		return "", nil, errors.New("番剧详情为空")
	}
	title := jsonStr(result, "title")
	epArr, _ := result["episodes"].([]any)
	var eps []pgcEpisode
	for _, x := range epArr {
		em, ok := x.(map[string]any)
		if !ok {
			continue
		}
		cid := jsonInt64(em, "cid")
		if cid <= 0 {
			continue
		}
		eps = append(eps, pgcEpisode{
			Cid: cid, EpID: jsonInt64(em, "ep_id"), Title: jsonStr(em, "title"),
			Long: cleanBiliTitle(jsonStr(em, "long_title")), Duration: int(jsonInt64(em, "duration") / 1000),
		})
	}
	if len(eps) == 0 {
		return title, nil, errors.New("番剧没有可用剧集")
	}
	return title, eps, nil
}

func pickPGCEpisode(req FetchRequest, eps []pgcEpisode) (pgcEpisode, int, bool) {
	// Drop trailers/PVs when they are interleaved in the episode list.
	clean := make([]pgcEpisode, 0, len(eps))
	for _, e := range eps {
		t := strings.ToUpper(e.Title + " " + e.Long)
		if strings.Contains(t, "PV") || strings.Contains(t, "预告") || strings.Contains(t, "花絮") {
			continue
		}
		clean = append(clean, e)
	}
	// If every entry is a trailer/PV, this season has no main episodes yet.
	if len(clean) == 0 {
		return pgcEpisode{}, 0, false
	}
	if req.Episode > 0 {
		want := req.Episode
		// Season 2+ on Bilibili keeps continuous numbering (e.g. S2 starts at 26).
		// Prefer an explicit title match first, then fall back to index within season.
		for i, e := range clean {
			if strings.TrimSpace(e.Title) == strconv.Itoa(want) {
				return e, i + 1, true
			}
		}
		for i, e := range clean {
			if isEpisodeTitle(e.Long, want) || isEpisodeTitle(e.Title, want) {
				return e, i + 1, true
			}
		}
		if want <= len(clean) {
			return clean[want-1], want, true
		}
		// Continuous numbering (e.g. want=27 and titles are "26","27"...).
		for i, e := range clean {
			if n, err := strconv.Atoi(strings.TrimSpace(e.Title)); err == nil {
				if n == want {
					return e, i + 1, true
				}
			}
		}
		return pgcEpisode{}, 0, false
	}
	// Movie / special: prefer the original-language version.
	for i, e := range clean {
		if strings.Contains(e.Title, "原版") || strings.Contains(e.Title, "国语") || strings.Contains(e.Title, "中文") {
			return e, i + 1, true
		}
	}
	return clean[0], 1, true
}

func (s *Service) fetchBiliPGC(ctx context.Context, req FetchRequest) providerOutcome {
	if req.Season <= 1 {
		if sn := parseSeasonNumber(req.Title); sn > 0 {
			req.Season = sn
		}
	}
	title := cleanTitle(req.Title)
	if title == "" {
		title = strings.TrimSpace(req.Title)
	}
	seen := map[int64]bool{}
	var hits []pgcHit
	for _, st := range []string{"media_bangumi", "media_ft"} {
		for _, q := range titleVariants(req.Title) {
			list, err := s.biliSearchPGC(ctx, st, q)
			if err != nil {
				continue
			}
			for _, h := range list {
				if seen[h.SeasonID] {
					continue
				}
				seen[h.SeasonID] = true
				h.Score = scorePGCHit(req, h)
				if h.Score < -500 {
					continue // wrong season: never mix comments across seasons
				}
				hits = append(hits, h)
			}
		}
	}
	if len(hits) == 0 {
		return providerOutcome{err: errors.New("Bilibili 番剧/影视库没有匹配条目")}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	var lastErr error
	for i, h := range hits {
		if i >= 4 || h.Score < 62 {
			break
		}
		out := s.fetchPGCSeason(ctx, req, h.SeasonID)
		if out.err == nil && len(out.items) > 0 {
			return out
		}
		if out.err != nil {
			lastErr = out.err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("Bilibili 番剧/影视库没有可用弹幕")
	}
	return providerOutcome{err: lastErr}
}

// fetchPGCSeason pulls the danmaku of one bangumi/film season for the
// requested episode. Shared by the automatic flow and the manual 弹幕源 picker.
func (s *Service) fetchPGCSeason(ctx context.Context, req FetchRequest, seasonID int64) providerOutcome {
	seasonTitle, eps, err := s.biliSeasonEpisodes(ctx, seasonID)
	if err != nil || len(eps) == 0 {
		return providerOutcome{err: err}
	}
	ep, _, ok := pickPGCEpisode(req, eps)
	if !ok {
		return providerOutcome{err: fmt.Errorf("《%s》没有第 %d 集", seasonTitle, req.Episode)}
	}
	items, err := s.fetchBiliPageDM(ctx, fmt.Sprintf("ep%d", ep.EpID), biliPage{Cid: ep.Cid, Duration: ep.Duration}, 0)
	if err != nil || len(items) == 0 {
		if err == nil {
			err = errors.New("这一集没有弹幕")
		}
		return providerOutcome{err: err}
	}
	label := seasonTitle
	if ep.Long != "" {
		label += " · " + ep.Long
	} else if ep.Title != "" {
		label += " · 第" + ep.Title + "集"
	}
	return providerOutcome{items: items, matchedTitle: label}
}
