package danmaku

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"mujian/internal/model"
)

type episodeRef struct {
	AnimeID   string
	Title     string
	EpisodeID string
	EpTitle   string
	EpNumber  int
}

func parseEpisodesFromAnimes(animes []any) []episodeRef {
	var out []episodeRef
	for _, a := range animes {
		am, ok := a.(map[string]any)
		if !ok {
			continue
		}
		title := jsonStr(am, "animeTitle")
		if title == "" {
			title = jsonStr(am, "title")
		}
		aid := jsonStr(am, "animeId")
		if eps, ok := am["episodes"].([]any); ok {
			for _, e := range eps {
				em, ok := e.(map[string]any)
				if !ok {
					continue
				}
				id := jsonStr(em, "episodeId")
				if id == "" {
					continue
				}
				et := jsonStr(em, "episodeTitle")
				if et == "" {
					et = jsonStr(em, "title")
				}
				num := int(jsonInt64(em, "episodeNumber"))
				if num == 0 {
					num = int(jsonInt64(em, "episode"))
				}
				out = append(out, episodeRef{AnimeID: aid, Title: title, EpisodeID: id, EpTitle: et, EpNumber: num})
			}
		}
	}
	return out
}

func jsonStr2(m map[string]any, a, b string) string {
	if v := jsonStr(m, a); v != "" {
		return v
	}
	return jsonStr(m, b)
}

func chooseEpisode(req FetchRequest, refs []episodeRef) (episodeRef, error) {
	if len(refs) == 0 {
		return episodeRef{}, errors.New("没有可用的剧集")
	}
	titleWant := cleanTitle(req.Title)
	if req.Episode > 0 {
		for _, r := range refs {
			if r.EpNumber == req.Episode {
				return r, nil
			}
		}
		for _, r := range refs {
			if isEpisodeTitle(r.EpTitle, req.Episode) || isEpisodeTitle(r.Title, req.Episode) {
				return r, nil
			}
		}
	}
	best := refs[0]
	bestScore := -1.0
	for _, r := range refs {
		sc := diceSimilarity(titleWant, r.Title)
		if req.Episode > 0 && (r.EpNumber == req.Episode || isEpisodeTitle(r.EpTitle, req.Episode)) {
			sc += 0.3
		}
		if sc > bestScore {
			bestScore = sc
			best = r
		}
	}
	// For a series, avoid blindly returning episode 1 when a matching episode exists.
	if req.Episode > 1 && best.EpNumber > 0 && best.EpNumber != req.Episode {
		return episodeRef{}, fmt.Errorf("只匹配到第 %d 集，与当前第 %d 集不一致", best.EpNumber, req.Episode)
	}
	return best, nil
}

func itemsFromComments(comments []any, source string) []model.DanmakuItem {
	out := make([]model.DanmakuItem, 0, len(comments))
	for i, x := range comments {
		cm, ok := x.(map[string]any)
		if !ok {
			continue
		}
		text := strings.TrimSpace(jsonStr(cm, "m"))
		if text == "" {
			text = strings.TrimSpace(jsonStr(cm, "text"))
		}
		if text == "" {
			continue
		}
		text = strings.Join(strings.Fields(text), " ")
		if rs := []rune(text); len(rs) > 140 {
			text = string(rs[:140])
		}
		pRaw := jsonStr(cm, "p")
		if pRaw == "" {
			pRaw = jsonStr(cm, "time")
		}
		t, err := strconv.ParseFloat(strings.TrimSpace(pRaw), 64)
		if err != nil || t < 0 {
			continue
		}
		id := jsonStr(cm, "cid")
		if id == "" {
			id = fmt.Sprintf("%d", i)
		}
		mode := 1
		if mv := int(jsonInt64(cm, "mode")); mv == 4 || mv == 5 {
			mode = mv
		}
		color := "#FFFFFF"
		if c := jsonStr(cm, "color"); colorHexRe.MatchString(c) {
			color = strings.ToUpper(c)
		}
		size := 25
		if sz := int(jsonInt64(cm, "size")); sz >= 14 && sz <= 44 {
			size = sz
		}
		out = append(out, model.DanmakuItem{
			ID: source + "-" + id, Time: t, Mode: mode, Color: color, Size: size, Text: text, Source: source,
		})
	}
	if len(out) > maxItems {
		out = out[:maxItems]
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out
}

func nestedComments(m map[string]any) []any {
	if c, ok := m["comments"].([]any); ok {
		return c
	}
	if d, ok := m["data"].(map[string]any); ok {
		if c, ok := d["comments"].([]any); ok {
			return c
		}
	}
	if d, ok := m["data"].([]any); ok {
		return d
	}
	return nil
}

func parseDandanLike(body []byte, source string) ([]model.DanmakuItem, []episodeRef, error) {
	// Some danmu_api deployments return JSON even when asked for JSON; accept XML too.
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(body), "\ufeff"))
	if strings.HasPrefix(trimmed, "<") {
		items := parseBiliDM([]byte(trimmed), 0, 0, source)
		return items, nil, nil
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, nil, fmt.Errorf("解析响应失败: %w", err)
	}
	if code := int(jsonInt64(m, "errorCode")); code != 0 {
		msg := jsonStr(m, "errorMessage")
		if msg == "" {
			msg = fmt.Sprintf("错误码 %d", code)
		}
		return nil, nil, errors.New(msg)
	}
	if ok, exists := m["success"].(bool); exists && !ok {
		msg := jsonStr(m, "errorMessage")
		if msg == "" {
			msg = "请求被拒绝"
		}
		return nil, nil, errors.New(msg)
	}
	var animes []any
	if a, ok := m["animes"].([]any); ok {
		animes = a
	} else if d, ok := m["data"].(map[string]any); ok {
		if a, ok := d["animes"].([]any); ok {
			animes = a
		}
	} else if d, ok := m["data"].([]any); ok {
		animes = d
	}
	refs := parseEpisodesFromAnimes(animes)
	// Some search/anime endpoints return a flat "animes" list without episodes.
	if len(refs) == 0 {
		for _, a := range animes {
			if am, ok := a.(map[string]any); ok {
				refs = append(refs, episodeRef{AnimeID: jsonStr(am, "animeId"), Title: jsonStr(am, "animeTitle")})
			}
		}
	}
	return itemsFromComments(nestedComments(m), source), refs, nil
}

func (s *Service) signedGetDandan(ctx context.Context, cfg model.DanmakuSettings, path string, query url.Values) ([]byte, error) {
	appID := strings.TrimSpace(cfg.DanDanAppID)
	secret := strings.TrimSpace(cfg.DanDanSecret)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sum := sha256.Sum256([]byte(appID + ts + path + secret))
	sig := base64.StdEncoding.EncodeToString(sum[:])
	rawurl := "https://api.dandanplay.net" + path
	if len(query) > 0 {
		rawurl += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return nil, err
	}
	ua := strings.TrimSpace(cfg.DanDanUA)
	if ua == "" {
		ua = "Mujian/1.0"
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-AppId", appID)
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Signature", sig)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if rerr != nil {
		return nil, rerr
	}
	body = decodeHTTPBody(body, resp.Header.Get("Content-Encoding"))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var m map[string]any
		if json.Unmarshal(body, &m) == nil {
			if msg := jsonStr(m, "errorMessage"); msg != "" {
				return nil, fmt.Errorf("弹弹play 返回 HTTP %d：%s", resp.StatusCode, msg)
			}
		}
		return nil, fmt.Errorf("弹弹play 返回 HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func (s *Service) fetchDandan(ctx context.Context, req FetchRequest, cfg model.DanmakuSettings) providerOutcome {
	title := cleanTitle(req.Title)
	if title == "" {
		return providerOutcome{err: errors.New("片名为空")}
	}
	q := url.Values{}
	q.Set("anime", title)
	if req.Episode > 0 {
		q.Set("episode", strconv.Itoa(req.Episode))
	}
	body, err := s.signedGetDandan(ctx, cfg, "/api/v2/search/episodes", q)
	if err != nil {
		return providerOutcome{err: err}
	}
	_, refs, err := parseDandanLike(body, "dandan")
	if err != nil {
		return providerOutcome{err: err}
	}
	ep, err := chooseEpisode(req, refs)
	if err != nil || ep.EpisodeID == "" {
		if err == nil {
			err = errors.New("弹弹play 没有匹配到剧集")
		}
		return providerOutcome{err: err}
	}
	cq := url.Values{}
	cq.Set("withRelated", "true")
	cq.Set("chConvert", "1")
	cbody, err := s.signedGetDandan(ctx, cfg, "/api/v2/comment/"+url.PathEscape(ep.EpisodeID), cq)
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
	return providerOutcome{items: items, matchedTitle: ep.Title + " " + ep.EpTitle}
}

func customPrefix(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return ""
	}
	if !strings.Contains(base, "://") {
		base = "http://" + base
	}
	low := strings.ToLower(base)
	if i := strings.Index(low, "/api/v2"); i > 0 {
		return base[:i+len("/api/v2")]
	}
	return base + "/api/v2"
}

func (s *Service) customGet(ctx context.Context, rawurl string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "application/json,text/xml,*/*")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 12<<20))
	if rerr != nil {
		return nil, "", rerr
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	body = decodeHTTPBody(body, resp.Header.Get("Content-Encoding"))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, ct, fmt.Errorf("danmu_api 返回 HTTP %d", resp.StatusCode)
	}
	return body, ct, nil
}

func (s *Service) fetchCustom(ctx context.Context, req FetchRequest, base string) providerOutcome {
	prefix := customPrefix(base)
	if prefix == "" {
		return providerOutcome{err: errors.New("danmu_api 地址为空")}
	}
	if u, err := url.Parse(prefix); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return providerOutcome{err: errors.New("danmu_api 地址无效")}
	}
	title := cleanTitle(req.Title)
	if title == "" {
		return providerOutcome{err: errors.New("片名为空")}
	}
	q := url.Values{}
	q.Set("anime", title)
	if req.Episode > 0 {
		q.Set("episode", strconv.Itoa(req.Episode))
	}
	body, _, err := s.customGet(ctx, prefix+"/search/episodes?"+q.Encode())
	if err != nil {
		return providerOutcome{err: err}
	}
	_, refs, perr := parseDandanLike(body, "danmu_api")
	if perr != nil {
		return providerOutcome{err: perr}
	}
	// Fallback: search/anime then bangumi detail.
	if len(refs) == 0 {
		q2 := url.Values{}
		q2.Set("keyword", title)
		body2, _, err2 := s.customGet(ctx, prefix+"/search/anime?"+q2.Encode())
		if err2 == nil {
			_, refs2, _ := parseDandanLike(body2, "danmu_api")
			refs = refs2
		}
	}
	if len(refs) == 0 {
		return providerOutcome{err: errors.New("danmu_api 没有搜索到相关条目")}
	}
	// If entries lack an episode ID, resolve via /bangumi/{animeId}.
	hasEpisode := false
	for _, r := range refs {
		if r.EpisodeID != "" {
			hasEpisode = true
			break
		}
	}
	if !hasEpisode {
		var expanded []episodeRef
		for i, r := range refs {
			if i >= 3 || r.AnimeID == "" {
				continue
			}
			b2, _, e2 := s.customGet(ctx, prefix+"/bangumi/"+url.PathEscape(r.AnimeID))
			if e2 != nil {
				continue
			}
			items, r2, _ := parseDandanLike(b2, "danmu_api")
			_ = items
			for _, x := range r2 {
				if x.AnimeID == "" {
					x.AnimeID = r.AnimeID
				}
				if x.Title == "" {
					x.Title = r.Title
				}
				expanded = append(expanded, x)
			}
			// bangumi detail often uses an ``episodes`` key directly.
			var m map[string]any
			if json.Unmarshal(b2, &m) == nil {
				if eps, ok := m["episodes"].([]any); ok {
					for _, e := range eps {
						em, ok := e.(map[string]any)
						if !ok {
							continue
						}
						expanded = append(expanded, episodeRef{
							AnimeID: r.AnimeID, Title: r.Title, EpisodeID: jsonStr(em, "episodeId"),
							EpTitle: jsonStr2(em, "episodeTitle", "title"), EpNumber: int(jsonInt64(em, "episodeNumber")),
						})
					}
				}
			}
		}
		refs = expanded
	}
	ep, err := chooseEpisode(req, refs)
	if err != nil {
		return providerOutcome{err: err}
	}
	if ep.EpisodeID == "" {
		return providerOutcome{err: errors.New("danmu_api 条目没有剧集 ID")}
	}
	cq := url.Values{}
	cq.Set("format", "json")
	cq.Set("withRelated", "true")
	cbody, _, err := s.customGet(ctx, prefix+"/comment/"+url.PathEscape(ep.EpisodeID)+"?"+cq.Encode())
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
	mt := strings.TrimSpace(ep.Title + " " + ep.EpTitle)
	return providerOutcome{items: items, matchedTitle: mt}
}
