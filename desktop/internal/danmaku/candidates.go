package danmaku

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"mujian/internal/model"
)

// Candidate ids are "kind|part|part" so they survive URL query strings and
// JSON round trips. The kind selects the provider when fetching.
const (
	candBili   = "bili"
	candPGC    = "pgc"
	candDandan = "dandan"
	candCustom = "custom"
)

// Candidates lists every online source that matches the current title, best
// first. The player shows them as 弹幕源 chips so the user can switch away from
// the automatic pick (the same idea as picking 腾讯视频 / 优酷 / 哔哩哔哩 for a
// film in other players).
func (s *Service) Candidates(ctx context.Context, req FetchRequest, cfg model.DanmakuSettings) []model.DanmakuCandidate {
	if strings.TrimSpace(req.Title) == "" {
		return nil
	}
	if req.Season < 0 {
		req.Season = 0
	}
	if req.Episode < 0 {
		req.Episode = 0
	}
	ck := strings.ToLower(strings.TrimSpace(req.Title)) + "|" + strings.TrimSpace(req.Year) + "|" +
		strconv.Itoa(req.Season) + "|" + strconv.Itoa(req.Episode)
	s.candMu.Lock()
	if e, ok := s.candCache[ck]; ok && time.Since(e.at) < 10*time.Minute {
		out := append([]model.DanmakuCandidate(nil), e.list...)
		s.candMu.Unlock()
		return out
	}
	s.candMu.Unlock()

	var slots [4][]model.DanmakuCandidate
	var wg sync.WaitGroup
	wg.Add(4)
	go func() { defer wg.Done(); slots[0] = s.pgcCandidates(ctx, req) }()
	go func() { defer wg.Done(); slots[1] = s.iqCandidates(ctx, req) }()
	go func() { defer wg.Done(); slots[2] = s.ugcCandidates(ctx, req) }()
	go func() { defer wg.Done(); slots[3] = s.otherCandidates(ctx, req, cfg) }()
	wg.Wait()

	out := make([]model.DanmakuCandidate, 0, 12)
	seen := map[string]bool{}
	for _, list := range slots {
		for _, c := range list {
			if c.ID == "" || seen[c.ID] {
				continue
			}
			seen[c.ID] = true
			out = append(out, c)
		}
	}
	s.candMu.Lock()
	if s.candCache == nil {
		s.candCache = map[string]cachedCandidates{}
	}
	if len(s.candCache) > 64 {
		s.candCache = map[string]cachedCandidates{}
	}
	s.candCache[ck] = cachedCandidates{at: time.Now(), list: out}
	s.candMu.Unlock()
	return out
}

func (s *Service) pgcCandidates(ctx context.Context, req FetchRequest) []model.DanmakuCandidate {
	if req.Season <= 1 {
		if sn := parseSeasonNumber(req.Title); sn > 0 {
			req.Season = sn
		}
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
				if h.Score < 62 {
					continue
				}
				hits = append(hits, h)
			}
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	out := make([]model.DanmakuCandidate, 0, 3)
	for i, h := range hits {
		if i >= 3 {
			break
		}
		out = append(out, model.DanmakuCandidate{
			ID: candPGC + "|" + strconv.FormatInt(h.SeasonID, 10), Provider: "bilibili-pgc",
			Label: "哔哩哔哩番剧 · " + h.Title, Title: h.Title,
		})
	}
	return out
}

func (s *Service) ugcCandidates(ctx context.Context, req FetchRequest) []model.DanmakuCandidate {
	var queries []string
	qseen := map[string]bool{}
	addQuery := func(q string) {
		q = strings.TrimSpace(q)
		if q == "" || qseen[q] {
			return
		}
		qseen[q] = true
		queries = append(queries, q)
	}
	for _, v := range titleVariants(req.Title) {
		if req.Episode > 0 {
			addQuery(fmt.Sprintf("%s 第%d集", v, req.Episode))
			addQuery(fmt.Sprintf("%s 第%d话", v, req.Episode))
		}
		addQuery(v)
	}
	if len(queries) == 0 {
		queries = []string{strings.TrimSpace(req.Title)}
	}
	if len(queries) > 6 {
		queries = queries[:6]
	}
	var vids []biliVideo
	seen := map[string]bool{}
	for _, q := range queries {
		list, err := s.biliSearchVideos(ctx, q)
		if err != nil {
			continue
		}
		for _, v := range list {
			if !seen[v.BVID] {
				seen[v.BVID] = true
				vids = append(vids, v)
			}
		}
		if len(vids) >= 14 {
			break
		}
	}
	type scored struct {
		v biliVideo
		s float64
	}
	ranked := make([]scored, 0, len(vids))
	for _, v := range vids {
		ranked = append(ranked, scored{v, candidateScore(req, v)})
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].s > ranked[j].s })
	out := make([]model.DanmakuCandidate, 0, 6)
	for _, c := range ranked {
		if c.s < 45 || len(out) >= 6 {
			break
		}
		out = append(out, model.DanmakuCandidate{
			ID: candBili + "|" + c.v.BVID, Provider: "bilibili",
			Label: "哔哩哔哩 · " + c.v.Title, Title: c.v.Title, Duration: int(c.v.Duration),
		})
	}
	return out
}

// otherCandidates lists DandanPlay episodes (when credentials are configured)
// and episodes exposed by self-hosted danmu_api servers.
func (s *Service) otherCandidates(ctx context.Context, req FetchRequest, cfg model.DanmakuSettings) []model.DanmakuCandidate {
	var out []model.DanmakuCandidate
	title := cleanTitle(req.Title)
	if title == "" {
		title = strings.TrimSpace(req.Title)
	}
	if strings.TrimSpace(cfg.DanDanAppID) != "" && strings.TrimSpace(cfg.DanDanSecret) != "" {
		q := url.Values{}
		q.Set("anime", title)
		if req.Episode > 0 {
			q.Set("episode", strconv.Itoa(req.Episode))
		}
		if body, err := s.signedGetDandan(ctx, cfg, "/api/v2/search/episodes", q); err == nil {
			_, refs, perr := parseDandanLike(body, "dandan")
			if perr == nil {
				out = append(out, candidateRefs(candDandan, "弹弹play", req, refs, 3)...)
			}
		}
	}
	for i, base := range splitURLs(cfg.CustomURL) {
		prefix := customPrefix(base)
		if prefix == "" {
			continue
		}
		q := url.Values{}
		q.Set("anime", title)
		if req.Episode > 0 {
			q.Set("episode", strconv.Itoa(req.Episode))
		}
		body, _, err := s.customGet(ctx, prefix+"/search/episodes?"+q.Encode())
		if err != nil {
			continue
		}
		_, refs, perr := parseDandanLike(body, "danmu_api")
		if perr != nil {
			continue
		}
		name := "danmu_api"
		if i > 0 {
			name = fmt.Sprintf("danmu_api-%d", i+1)
		}
		for _, c := range candidateRefs(fmt.Sprintf("%s|%d", candCustom, i), name, req, refs, 2) {
			out = append(out, c)
		}
	}
	return out
}

func candidateRefs(kind, name string, req FetchRequest, refs []episodeRef, max int) []model.DanmakuCandidate {
	out := make([]model.DanmakuCandidate, 0, max)
	seen := map[string]bool{}
	for _, r := range refs {
		if len(out) >= max {
			break
		}
		if r.EpisodeID == "" || seen[r.EpisodeID] {
			continue
		}
		if req.Episode > 0 && r.EpNumber > 0 && r.EpNumber != req.Episode {
			continue
		}
		seen[r.EpisodeID] = true
		label := name + " · " + r.Title
		if r.EpTitle != "" {
			label += " · " + r.EpTitle
		} else if r.EpNumber > 0 {
			label += fmt.Sprintf(" · 第%d集", r.EpNumber)
		}
		out = append(out, model.DanmakuCandidate{
			ID: kind + "|" + r.EpisodeID, Provider: "dandan", Label: label, Title: r.Title,
			Episode: r.EpTitle,
		})
	}
	return out
}

// fetchCandidate loads one explicitly picked 弹幕源.
func (s *Service) fetchCandidate(ctx context.Context, req FetchRequest, cfg model.DanmakuSettings, id string) model.DanmakuResult {
	req.Candidate = id
	res := model.DanmakuResult{Items: []model.DanmakuItem{}, Candidate: id}
	if !req.Force {
		if cached, ok := s.readCache(req); ok {
			cached.Message = "已使用本地缓存"
			cached.Candidate = id
			return cached
		}
	}
	parts := strings.Split(id, "|")
	cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var out providerOutcome
	var name string
	switch parts[0] {
	case candPGC:
		if len(parts) < 2 {
			res.Message = "弹幕源无效"
			return res
		}
		name = "哔哩哔哩番剧"
		sid, _ := strconv.ParseInt(parts[1], 10, 64)
		out = s.fetchPGCSeason(cctx, req, sid)
	case candBili:
		if len(parts) < 2 {
			res.Message = "弹幕源无效"
			return res
		}
		name = "哔哩哔哩"
		out = s.fetchUGCVideo(cctx, req, parts[1], req.Title)
	case candDandan:
		if len(parts) < 2 {
			res.Message = "弹幕源无效"
			return res
		}
		name = "弹弹play"
		out = s.fetchDandanEpisode(cctx, req, cfg, parts[1])
	case candIQIYI:
		if len(parts) < 2 {
			res.Message = "弹幕源无效"
			return res
		}
		name = "爱奇艺"
		out = s.fetchIQAlbum(cctx, req, parts[1])
	case candCustom:
		if len(parts) < 3 {
			res.Message = "弹幕源无效"
			return res
		}
		bases := splitURLs(cfg.CustomURL)
		idx, _ := strconv.Atoi(parts[1])
		if idx < 0 || idx >= len(bases) {
			res.Message = "弹幕源配置已变化，请刷新列表"
			return res
		}
		name = "danmu_api"
		out = s.fetchCustomEpisode(cctx, req, bases[idx], parts[2])
	default:
		res.Message = "未知的弹幕源"
		return res
	}
	if out.err != nil {
		res.Message = out.err.Error()
		return res
	}
	items := out.items
	sort.SliceStable(items, func(i, j int) bool { return items[i].Time < items[j].Time })
	if len(items) > maxItems {
		items = items[:maxItems]
	}
	res.Items = items
	res.Count = len(items)
	res.Source = name
	res.MatchedTitle = out.matchedTitle
	if res.MatchedTitle == "" {
		res.MatchedTitle = req.Title
	}
	res.Message = fmt.Sprintf("已加载 %d 条弹幕 · %s", len(items), name)
	s.writeCache(req, res)
	return res
}

func (s *Service) fetchDandanEpisode(ctx context.Context, req FetchRequest, cfg model.DanmakuSettings, episodeID string) providerOutcome {
	cq := url.Values{}
	cq.Set("withRelated", "true")
	cq.Set("chConvert", "1")
	cbody, err := s.signedGetDandan(ctx, cfg, "/api/v2/comment/"+url.PathEscape(episodeID), cq)
	if err != nil {
		return providerOutcome{err: err}
	}
	items, _, perr := parseDandanLike(cbody, "dandan")
	if perr != nil {
		return providerOutcome{err: perr}
	}
	if len(items) == 0 {
		return providerOutcome{err: errors.New("弹弹play 弹幕库为空")}
	}
	return providerOutcome{items: items, matchedTitle: req.Title}
}

func (s *Service) fetchCustomEpisode(ctx context.Context, req FetchRequest, base, episodeID string) providerOutcome {
	prefix := customPrefix(base)
	if prefix == "" {
		return providerOutcome{err: errors.New("danmu_api 地址为空")}
	}
	cq := url.Values{}
	cq.Set("format", "json")
	cq.Set("withRelated", "true")
	cbody, _, err := s.customGet(ctx, prefix+"/comment/"+url.PathEscape(episodeID)+"?"+cq.Encode())
	if err != nil {
		return providerOutcome{err: err}
	}
	items, _, perr := parseDandanLike(cbody, "danmu_api")
	if perr != nil {
		return providerOutcome{err: perr}
	}
	if len(items) == 0 {
		return providerOutcome{err: errors.New("danmu_api 返回的弹幕为空")}
	}
	return providerOutcome{items: items, matchedTitle: req.Title}
}
