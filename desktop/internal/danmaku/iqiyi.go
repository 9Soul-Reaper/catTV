package danmaku

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"mujian/internal/model"
)

// iQiyi is the second keyless provider next to Bilibili: public search, album
// episode list and 300-second zlib-compressed bullet segments. It gives the
// 弹幕源 picker a real alternative for mainland dramas, variety shows and films
// that Bilibili uploads rarely cover well.
const iqUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

const (
	candIQIYI = "iqiyi"
	iqReferer = "https://www.iqiyi.com/"
)

var errIQNotFound = errors.New("not found")

var iqEpisodeNumRe = regexp.MustCompile(`第\s*(\d{1,4})\s*[集话期]`)

type iqHit struct {
	AlbumID string
	Title   string
	Channel string
	Year    string
	Score   float64
}

type iqEpisode struct {
	TVId     string
	Name     string
	Short    string
	Duration float64 // seconds
	Order    int
}

func (s *Service) iqGet(ctx context.Context, rawurl string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", iqUA)
	req.Header.Set("Referer", iqReferer)
	req.Header.Set("Accept", "*/*")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errIQNotFound
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if rerr != nil {
		return nil, rerr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("爱奇艺返回 HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func (s *Service) iqSearch(ctx context.Context, keyword string) ([]iqHit, error) {
	q := url.Values{}
	q.Set("if", "html5")
	q.Set("key", keyword)
	q.Set("pageNum", "1")
	q.Set("pageSize", "12")
	body, err := s.iqGet(ctx, "https://search.video.iqiyi.com/o?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var doc struct {
		Data struct {
			DocInfos []struct {
				AlbumDoc struct {
					AlbumID   json.Number `json:"albumId"`
					AlbumTitle string     `json:"albumTitle"`
					Channel   string      `json:"channel"`
					Release   string      `json:"releaseDate"`
				} `json:"albumDocInfo"`
			} `json:"docinfos"`
		} `json:"data"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("爱奇艺搜索响应解析失败")
	}
	out := make([]iqHit, 0, len(doc.Data.DocInfos))
	for _, d := range doc.Data.DocInfos {
		a := d.AlbumDoc
		title := cleanTitle(a.AlbumTitle)
		if title == "" || a.AlbumID.String() == "" {
			continue
		}
		year := ""
		if len(a.Release) >= 4 {
			year = a.Release[:4]
		}
		out = append(out, iqHit{AlbumID: a.AlbumID.String(), Title: title, Channel: a.Channel, Year: year})
	}
	return out, nil
}

func scoreIQHit(req FetchRequest, h iqHit) float64 {
	sim := diceSimilarity(cleanTitle(req.Title), h.Title)
	if sim < 0.6 {
		return 0
	}
	score := sim * 100
	if sim >= 0.9 {
		score += 20
	}
	if req.Year != "" && h.Year == req.Year {
		score += 15
	}
	// Season affinity: never borrow season 1 comments for season 3.
	wantSeason := req.Season
	if wantSeason <= 0 {
		wantSeason = 1
	}
	candSeason := parseSeasonNumber(h.Title)
	if candSeason == 0 {
		candSeason = 1
	}
	if candSeason != wantSeason {
		return 0
	}
	typ := req.Type
	ch := h.Channel
	if strings.Contains(typ, "电影") && strings.HasPrefix(ch, "电影") {
		score += 12
	} else if (strings.Contains(typ, "剧") || strings.Contains(typ, "连续")) && strings.HasPrefix(ch, "电视剧") {
		score += 10
	} else if (strings.Contains(typ, "动漫") || strings.Contains(typ, "动画")) && strings.HasPrefix(ch, "动漫") {
		score += 10
	} else if strings.Contains(typ, "综艺") && strings.HasPrefix(ch, "综艺") {
		score += 10
	}
	return score
}

// iqHits searches iQiyi for candidate albums, best first.
func (s *Service) iqHits(ctx context.Context, req FetchRequest) []iqHit {
	seen := map[string]bool{}
	var out []iqHit
	for i, q := range titleVariants(req.Title) {
		if i >= 2 {
			break
		}
		list, err := s.iqSearch(ctx, q)
		if err != nil {
			continue
		}
		for _, h := range list {
			if seen[h.AlbumID] {
				continue
			}
			seen[h.AlbumID] = true
			h.Score = scoreIQHit(req, h)
			if h.Score >= 78 {
				out = append(out, h)
			}
		}
		if len(out) >= 6 {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

// iqCandidates lists iQiyi albums matching the title.
func (s *Service) iqCandidates(ctx context.Context, req FetchRequest) []model.DanmakuCandidate {
	hits := s.iqHits(ctx, req)
	out := make([]model.DanmakuCandidate, 0, 3)
	for i, h := range hits {
		if i >= 3 {
			break
		}
		out = append(out, model.DanmakuCandidate{
			ID: candIQIYI + "|" + h.AlbumID, Provider: "iqiyi",
			Label: "爱奇艺 · " + h.Title, Title: h.Title,
		})
	}
	return out
}

// iqEpisodes lists the playable episodes of an album (trailers filtered out).
func (s *Service) iqEpisodes(ctx context.Context, albumID string) ([]iqEpisode, error) {
	q := url.Values{}
	q.Set("aid", albumID)
	q.Set("page", "1")
	q.Set("size", "60")
	body, err := s.iqGet(ctx, "https://pcw-api.iqiyi.com/albums/album/avlistinfo?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var doc struct {
		Data struct {
			List []struct {
				TVId     json.Number `json:"tvId"`
				Name     string      `json:"name"`
				Short    string      `json:"shortTitle"`
				Duration string      `json:"duration"`
				Order    json.Number `json:"order"`
			} `json:"epsodelist"`
		} `json:"data"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("爱奇艺分集响应解析失败")
	}
	out := make([]iqEpisode, 0, len(doc.Data.List))
	for _, e := range doc.Data.List {
		name := cleanTitle(e.Name)
		tv := strings.TrimSpace(e.TVId.String())
		if tv == "" || tv == "0" || name == "" {
			continue
		}
		if strings.Contains(name, "预告") || strings.Contains(name, "花絮") || strings.Contains(name, "片花") || strings.Contains(name, "特辑") {
			continue
		}
		ord, _ := strconv.Atoi(strings.TrimSpace(e.Order.String()))
		ep := iqEpisode{TVId: tv, Name: name, Short: cleanTitle(e.Short), Duration: parseIQDuration(e.Duration), Order: ord}
		if ep.Order <= 0 {
			if m := iqEpisodeNumRe.FindStringSubmatch(name); len(m) == 2 {
				ep.Order, _ = strconv.Atoi(m[1])
			}
		}
		out = append(out, ep)
	}
	return out, nil
}

// parseIQDuration accepts "45:33", "1:02:11" or plain seconds.
func parseIQDuration(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if strings.Contains(s, ":") {
		parts := strings.Split(s, ":")
		total := 0.0
		for _, p := range parts {
			n, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
			if err != nil {
				return 0
			}
			total = total*60 + n
		}
		return total
	}
	n, _ := strconv.ParseFloat(s, 64)
	return n
}

func pickIQEpisode(req FetchRequest, eps []iqEpisode) (iqEpisode, error) {
	if len(eps) == 0 {
		return iqEpisode{}, errors.New("这部作品在爱奇艺没有可播放分集")
	}
	if req.Episode > 0 {
		for _, e := range eps {
			if e.Order == req.Episode {
				return e, nil
			}
		}
		for _, e := range eps {
			if isEpisodeTitle(e.Name, req.Episode) {
				return e, nil
			}
		}
		if req.Episode <= len(eps) && len(eps) > 1 {
			return eps[req.Episode-1], nil
		}
		return iqEpisode{}, fmt.Errorf("爱奇艺没有第 %d 集", req.Episode)
	}
	// Movie / single work: choose the episode whose length is closest.
	if req.Duration > 0 && len(eps) > 1 {
		best := eps[0]
		bestDiff := 1e18
		for _, e := range eps {
			if e.Duration <= 0 {
				continue
			}
			d := e.Duration - req.Duration
			if d < 0 {
				d = -d
			}
			if d < bestDiff {
				bestDiff = d
				best = e
			}
		}
		if bestDiff < 1e17 {
			return best, nil
		}
	}
	return eps[0], nil
}

type iqBulletDoc struct {
	Code string `xml:"code"`
	Data struct {
		Entries []struct {
			Bullets []struct {
				ContentID string `xml:"contentId"`
				Content   string `xml:"content"`
				ShowTime  string `xml:"showTime"`
				Color     string `xml:"color"`
				Position  int    `xml:"position"`
				Font      int    `xml:"font"`
			} `xml:"list>bulletInfo"`
		} `xml:"entry"`
	} `xml:"data"`
}

func parseIQBullets(raw []byte, source string) []model.DanmakuItem {
	if bytes.HasPrefix(raw, []byte{0x78}) {
		if zr, err := zlib.NewReader(bytes.NewReader(raw)); err == nil {
			if plain, rerr := io.ReadAll(io.LimitReader(zr, 8<<20)); rerr == nil {
				raw = plain
			}
			_ = zr.Close()
		}
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(raw)) == 0 || raw[0] != '<' {
		return nil
	}
	var doc iqBulletDoc
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	out := make([]model.DanmakuItem, 0, 256)
	for _, ent := range doc.Data.Entries {
		for _, b := range ent.Bullets {
			text := strings.TrimSpace(b.Content)
			if text == "" {
				continue
			}
			if rs := []rune(text); len(rs) > 140 {
				text = string(rs[:140])
			}
			t, err := strconv.ParseFloat(strings.TrimSpace(b.ShowTime), 64)
			if err != nil || t < 0 {
				continue
			}
			mode := 1
			switch b.Position {
			case 1:
				mode = 5
			case 2:
				mode = 4
			}
			color := "#FFFFFF"
			c := strings.TrimSpace(b.Color)
			if len(c) == 6 {
				if _, cerr := strconv.ParseUint(c, 16, 32); cerr == nil {
					color = "#" + strings.ToUpper(c)
				}
			} else if colorHexRe.MatchString(c) {
				color = strings.ToUpper(c)
			}
			size := b.Font
			if size < 14 || size > 44 {
				size = 25
			}
			id := strings.TrimSpace(b.ContentID)
			if id == "" {
				id = fmt.Sprintf("%d-%d", int(t*100), len(out))
			}
			out = append(out, model.DanmakuItem{
				ID: source + "-" + id, Time: t, Mode: mode, Color: color, Size: size, Text: text, Source: source,
			})
		}
	}
	return out
}

// fetchIQAlbum downloads every 300-second bullet segment of the matched episode.
func (s *Service) fetchIQAlbum(ctx context.Context, req FetchRequest, albumID string) providerOutcome {
	eps, err := s.iqEpisodes(ctx, albumID)
	if err != nil {
		return providerOutcome{err: err}
	}
	ep, err := pickIQEpisode(req, eps)
	if err != nil {
		return providerOutcome{err: err}
	}
	tvid := ep.TVId
	if len(tvid) < 4 {
		return providerOutcome{err: errors.New("爱奇艺分集编号无效")}
	}
	a, b := tvid[len(tvid)-4:len(tvid)-2], tvid[len(tvid)-2:]
	pages := 1
	if ep.Duration > 0 {
		pages = int((ep.Duration + 299) / 300)
	}
	if pages < 1 {
		pages = 1
	}
	if pages > 40 {
		pages = 40
	}
	var all []model.DanmakuItem
	for p := 1; p <= pages; p++ {
		raw, gerr := s.iqGet(ctx, fmt.Sprintf("https://cmts.iqiyi.com/bullet/%s/%s/%s_300_%d.z", a, b, tvid, p))
		if gerr != nil {
			if p == 1 {
				// Segment 1 always exists for playable episodes; a failure here
				// means the request itself is unusable.
				return providerOutcome{err: gerr}
			}
			break
		}
		items := parseIQBullets(raw, "iqiyi")
		if len(items) == 0 {
			if p == 1 {
				break
			}
			// Later segments may be missing (404 handled above) or empty.
			continue
		}
		all = append(all, items...)
		if len(all) >= maxItems*2 {
			break
		}
		if ep.Duration > 0 && float64(p)*300 >= ep.Duration+300 {
			break
		}
	}
	if len(all) == 0 {
		return providerOutcome{err: errors.New("爱奇艺这一集没有弹幕")}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Time < all[j].Time })
	if len(all) > maxItems {
		all = all[:maxItems]
	}
	label := ep.Name
	if label == "" {
		label = ep.Short
	}
	if label == "" {
		label = req.Title
	}
	return providerOutcome{items: all, matchedTitle: label}
}

// fetchIQAuto tries the best matching iQiyi albums in order.
func (s *Service) fetchIQAuto(ctx context.Context, req FetchRequest) providerOutcome {
	hits := s.iqHits(ctx, req)
	if len(hits) == 0 {
		return providerOutcome{err: errors.New("爱奇艺没有匹配条目")}
	}
	var lastErr error
	for i, h := range hits {
		if i >= 2 {
			break
		}
		out := s.fetchIQAlbum(ctx, req, h.AlbumID)
		if out.err == nil && len(out.items) > 0 {
			return out
		}
		if out.err != nil {
			lastErr = out.err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("爱奇艺没有可用弹幕")
	}
	return providerOutcome{err: lastErr}
}

// ensure single references used even if future refactors drop a branch
var _ = time.Second
