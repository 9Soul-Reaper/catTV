package danmaku

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"mujian/internal/model"
)

const (
	biliUA     = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	biliSearch = "https://api.bilibili.com/x/web-interface/search/type"
)

var htmlTagRe = regexp.MustCompile(`(?s)<[^>]+>`)

type biliVideo struct {
	BVID     string
	Title    string
	Duration int
	Play     int
	Author   string
	Pubdate  int64
}

type biliPage struct {
	Cid      int64
	Page     int
	Part     string
	Duration int
}

func (s *Service) ensureBiliCookie(ctx context.Context) string {
	s.biliMu.Lock()
	if s.biliCookie != "" && time.Since(s.biliAt) < 25*time.Minute {
		v := s.biliCookie
		s.biliMu.Unlock()
		return v
	}
	s.biliMu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, "https://api.bilibili.com/x/frontend/finger/spi", nil)
	if err == nil {
		req.Header.Set("User-Agent", biliUA)
		req.Header.Set("Referer", "https://www.bilibili.com/")
		if resp, derr := s.client.Do(req); derr == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			var m map[string]any
			if json.Unmarshal(body, &m) == nil {
				if data, ok := m["data"].(map[string]any); ok {
					if b3, ok := data["b_3"].(string); ok && b3 != "" {
						s.biliMu.Lock()
						s.biliCookie = b3
						s.biliAt = time.Now()
						s.biliMu.Unlock()
						return b3
					}
				}
			}
		}
	}
	return ""
}

// decodeHTTPBody expands deflate/gzip payloads. Go's transport only decodes
// gzip automatically, while comment.bilibili.com answers with raw "deflate"
// when the request advertises compression support.
func decodeHTTPBody(body []byte, encoding string) []byte {
	enc := strings.ToLower(strings.TrimSpace(encoding))
	if enc == "" || enc == "identity" {
		return body
	}
	const limit = 24 << 20
	if strings.Contains(enc, "deflate") {
		if fr := flate.NewReader(bytes.NewReader(body)); fr != nil {
			if out, err := io.ReadAll(io.LimitReader(fr, limit)); err == nil && len(out) > 0 {
				_ = fr.Close()
				return out
			}
			_ = fr.Close()
		}
		if zr, err := zlib.NewReader(bytes.NewReader(body)); err == nil {
			out, rerr := io.ReadAll(io.LimitReader(zr, limit))
			_ = zr.Close()
			if rerr == nil && len(out) > 0 {
				return out
			}
		}
	}
	if strings.Contains(enc, "gzip") {
		if zr, err := gzip.NewReader(bytes.NewReader(body)); err == nil {
			out, rerr := io.ReadAll(io.LimitReader(zr, limit))
			_ = zr.Close()
			if rerr == nil && len(out) > 0 {
				return out
			}
		}
	}
	return body
}

func (s *Service) biliGet(ctx context.Context, rawurl, referer string) ([]byte, error) {
	attempt := func() ([]byte, int, error) {
		cookie := s.ensureBiliCookie(ctx)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("User-Agent", biliUA)
		req.Header.Set("Referer", referer)
		req.Header.Set("Accept", "application/json, text/plain, */*")
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.6")
		if cookie != "" {
			req.Header.Set("Cookie", "buvid3="+cookie)
		}
		resp, err := s.client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if rerr != nil {
			return nil, resp.StatusCode, rerr
		}
		body = decodeHTTPBody(body, resp.Header.Get("Content-Encoding"))
		return body, resp.StatusCode, nil
	}
	body, status, err := attempt()
	if err == nil && (status == http.StatusPreconditionFailed || status == http.StatusForbidden) {
		// Refresh the anonymous fingerprint cookie and retry once.
		s.biliMu.Lock()
		s.biliCookie = ""
		s.biliMu.Unlock()
		body, status, err = attempt()
	}
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("Bilibili 返回 HTTP %d", status)
	}
	return body, nil
}

func jsonStr(m map[string]any, k string) string {
	if v, ok := m[k]; ok && v != nil {
		switch t := v.(type) {
		case string:
			return t
		case json.Number:
			return t.String()
		case float64:
			return strconv.FormatFloat(t, 'f', -1, 64)
		}
	}
	return ""
}

func jsonInt64(m map[string]any, k string) int64 {
	switch t := m[k].(type) {
	case json.Number:
		n, _ := t.Int64()
		return n
	case float64:
		return int64(t)
	case string:
		n, _ := strconv.ParseInt(t, 10, 64)
		return n
	}
	return 0
}

func decodeMap(body []byte) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

func parseBiliDuration(s string) int {
	parts := strings.Split(strings.TrimSpace(s), ":")
	n := 0
	for _, p := range parts {
		v, _ := strconv.Atoi(strings.TrimSpace(p))
		n = n*60 + v
	}
	return n
}

func cleanBiliTitle(s string) string {
	s = htmlTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\u3000", " ")
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}

// titleVariants expands a catalogue title into search-friendly forms: the
// cleaned title plus the main clause before a subtitle separator. It widens
// recall for names like “庆余年 第二季” or “流浪地球2：飞跃2020”.
func titleVariants(raw string) []string {
	base := cleanTitle(raw)
	if base == "" {
		base = strings.TrimSpace(raw)
	}
	out := []string{base}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if len([]rune(s)) < 2 {
			return
		}
		for _, x := range out {
			if strings.EqualFold(x, s) {
				return
			}
		}
		out = append(out, s)
	}
	for _, sep := range []string{"：", ":", " - ", "·", "，", ","} {
		if i := strings.Index(base, sep); i > 0 {
			add(base[:i])
		}
	}
	if sp := strings.Fields(base); len(sp) > 1 {
		add(sp[0])
	}
	if len(out) > 3 {
		out = out[:3]
	}
	return out
}

func parseBiliSearchVideos(arr []any) []biliVideo {
	out := make([]biliVideo, 0, len(arr))
	for _, x := range arr {
		rm, ok := x.(map[string]any)
		if !ok {
			continue
		}
		bvid := jsonStr(rm, "bvid")
		title := cleanBiliTitle(jsonStr(rm, "title"))
		if bvid == "" || title == "" {
			continue
		}
		out = append(out, biliVideo{
			BVID: bvid, Title: title, Duration: parseBiliDuration(jsonStr(rm, "duration")),
			Play: int(jsonInt64(rm, "play")), Author: jsonStr(rm, "author"), Pubdate: jsonInt64(rm, "pubdate"),
		})
	}
	return out
}

// biliSearchVideos queries the video search endpoint and falls back to the
// “all/v2” aggregate endpoint when the typed endpoint is rate-limited.
func (s *Service) biliSearchVideos(ctx context.Context, keyword string) ([]biliVideo, error) {
	q := url.Values{}
	q.Set("search_type", "video")
	q.Set("keyword", keyword)
	q.Set("page", "1")
	body, err := s.biliGet(ctx, biliSearch+"?"+q.Encode(), "https://search.bilibili.com/")
	var firstErr error
	if err == nil {
		if m, derr := decodeMap(body); derr == nil {
			code := jsonInt64(m, "code")
			if code == 0 {
				data, _ := m["data"].(map[string]any)
				arr, _ := data["result"].([]any)
				if vids := parseBiliSearchVideos(arr); len(vids) > 0 {
					return vids, nil
				}
			} else {
				msg := jsonStr(m, "message")
				firstErr = fmt.Errorf("Bilibili 搜索失败（%d %s）", code, msg)
			}
		}
	} else {
		firstErr = err
	}
	// Fallback: aggregate search groups videos under result_type == "video".
	q2 := url.Values{}
	q2.Set("keyword", keyword)
	body2, err2 := s.biliGet(ctx, "https://api.bilibili.com/x/web-interface/search/all/v2?"+q2.Encode(), "https://search.bilibili.com/")
	if err2 == nil {
		if m, derr := decodeMap(body2); derr == nil && jsonInt64(m, "code") == 0 {
			data, _ := m["data"].(map[string]any)
			if groups, ok := data["result"].([]any); ok {
				for _, g := range groups {
					gm, ok := g.(map[string]any)
					if !ok || jsonStr(gm, "result_type") != "video" {
						continue
					}
					inner, _ := gm["data"].([]any)
					if vids := parseBiliSearchVideos(inner); len(vids) > 0 {
						return vids, nil
					}
				}
			}
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	if err2 != nil {
		return nil, err2
	}
	return nil, nil
}

func candidateScore(req FetchRequest, v biliVideo) float64 {
	score := 0.0
	sim := diceSimilarity(req.Title, v.Title)
	score += sim * 100
	if sim >= 0.9 {
		score += 22
	} else if sim >= 0.7 {
		score += 10
	} else if sim < 0.45 {
		score -= 45
	}
	if req.Episode > 0 {
		epPatterns := []string{
			fmt.Sprintf("第%d集", req.Episode), fmt.Sprintf("第%d话", req.Episode), fmt.Sprintf("第%d期", req.Episode),
			fmt.Sprintf("E%d", req.Episode), fmt.Sprintf("EP%d", req.Episode), fmt.Sprintf(" %02d", req.Episode), fmt.Sprintf("_%02d", req.Episode),
		}
		upper := strings.ToUpper(v.Title)
		matched := false
		for _, p := range epPatterns {
			if strings.Contains(upper, strings.ToUpper(p)) {
				matched = true
				break
			}
		}
		if matched {
			score += 28
		} else {
			// A different explicit episode number is a strong negative.
			re := regexp.MustCompile(`第\s*(\d{1,4})\s*[集话期]`)
			if m := re.FindStringSubmatch(v.Title); len(m) == 2 {
				if n, _ := strconv.Atoi(m[1]); n != req.Episode {
					score -= 35
				}
			}
		}
	}
	if req.Duration > 0 && v.Duration > 0 {
		diff := math.Abs(float64(v.Duration) - req.Duration)
		ratio := diff / math.Max(req.Duration, 1)
		switch {
		case diff <= 75 || ratio <= 0.06:
			score += 34
		case ratio <= 0.16:
			score += 12
		case ratio > 0.38:
			score -= 50
		}
		if req.Duration > 600 && v.Duration < 120 {
			score -= 45 // a short clip is unlikely to carry movie comments
		}
	} else if v.Duration > 0 {
		score += math.Min(10, math.Log10(float64(v.Duration)+1)*4)
	}
	if v.Play > 100000 {
		score += 3
	}
	return score
}

func (s *Service) biliPages(ctx context.Context, bvid string) ([]biliPage, error) {
	body, err := s.biliGet(ctx, "https://api.bilibili.com/x/player/pagelist?bvid="+url.QueryEscape(bvid), "https://www.bilibili.com/video/"+bvid)
	if err != nil {
		return nil, err
	}
	m, err := decodeMap(body)
	if err != nil {
		return nil, err
	}
	if code := jsonInt64(m, "code"); code != 0 {
		return nil, fmt.Errorf("Bilibili 分P信息失败（%d）", code)
	}
	arr, _ := m["data"].([]any)
	out := make([]biliPage, 0, len(arr))
	for _, x := range arr {
		pm, ok := x.(map[string]any)
		if !ok {
			continue
		}
		p := biliPage{Cid: jsonInt64(pm, "cid"), Page: int(jsonInt64(pm, "page")), Part: jsonStr(pm, "part"), Duration: int(jsonInt64(pm, "duration"))}
		if p.Cid > 0 {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("视频没有可用分P")
	}
	return out, nil
}

func isEpisodeTitle(part string, ep int) bool {
	patterns := []string{
		fmt.Sprintf("第%d集", ep), fmt.Sprintf("第%d话", ep), fmt.Sprintf("第%d期", ep),
		fmt.Sprintf("E%d", ep), fmt.Sprintf("EP%d", ep), fmt.Sprintf(" P%d", ep),
	}
	up := strings.ToUpper(part)
	for _, p := range patterns {
		if strings.Contains(up, strings.ToUpper(p)) {
			return true
		}
	}
	return false
}

func closeDuration(a, b float64) bool {
	if a <= 0 || b <= 0 {
		return false
	}
	diff := math.Abs(a - b)
	return diff <= 90 || diff/math.Max(a, b) <= 0.15
}

// pickPages maps the current episode/duration onto Bilibili pages. Single-page
// uploads map directly; multi-page uploads merge with cumulative offsets only
// when the total duration reasonably matches the playing video.
func pickPages(req FetchRequest, pages []biliPage) ([]biliPage, []float64, bool) {
	total := 0.0
	for _, p := range pages {
		total += float64(p.Duration)
	}
	if len(pages) == 1 {
		return []biliPage{pages[0]}, []float64{0}, true
	}
	if req.Episode > 0 {
		for _, p := range pages {
			if p.Page == req.Episode {
				return []biliPage{p}, []float64{0}, true
			}
		}
		for _, p := range pages {
			if isEpisodeTitle(p.Part, req.Episode) {
				return []biliPage{p}, []float64{0}, true
			}
		}
		if req.Episode == 1 && len(pages) > 12 {
			return []biliPage{pages[0]}, []float64{0}, true
		}
	}
	if len(pages) <= 12 {
		if req.Duration > 0 && closeDuration(total, req.Duration) {
			sel := make([]biliPage, 0, len(pages))
			off := make([]float64, 0, len(pages))
			acc := 0.0
			for _, p := range pages {
				sel = append(sel, p)
				off = append(off, acc)
				acc += float64(p.Duration)
			}
			return sel, off, true
		}
		if closeDuration(float64(pages[0].Duration), req.Duration) {
			return []biliPage{pages[0]}, []float64{0}, true
		}
		if req.Duration <= 0 && len(pages) <= 4 {
			sel := make([]biliPage, 0, len(pages))
			off := make([]float64, 0, len(pages))
			acc := 0.0
			for _, p := range pages {
				sel = append(sel, p)
				off = append(off, acc)
				acc += float64(p.Duration)
			}
			return sel, off, true
		}
	}
	return nil, nil, false
}

type biliDMXML struct {
	Ds []struct {
		P    string `xml:"p,attr"`
		Text string `xml:",chardata"`
	} `xml:"d"`
}

func parseBiliDM(raw []byte, cid int64, offset float64, source string) []model.DanmakuItem {
	// Strip UTF-8 BOM and leading whitespace.
	raw = []byte(strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff")))
	var doc biliDMXML
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	out := make([]model.DanmakuItem, 0, len(doc.Ds))
	for i, d := range doc.Ds {
		fields := strings.Split(d.P, ",")
		if len(fields) < 4 {
			continue
		}
		t, err := strconv.ParseFloat(strings.TrimSpace(fields[0]), 64)
		if err != nil || t < 0 {
			continue
		}
		modeRaw, _ := strconv.Atoi(strings.TrimSpace(fields[1]))
		mode := 1
		switch modeRaw {
		case 1, 2, 3, 6:
			mode = 1
		case 4:
			mode = 4
		case 5:
			mode = 5
		default:
			continue // advanced/code/script comments are unsupported
		}
		size, _ := strconv.Atoi(strings.TrimSpace(fields[2]))
		if size < 14 || size > 44 {
			size = 25
		}
		color := "#FFFFFF"
		if cnum, cerr := strconv.ParseInt(strings.TrimSpace(fields[3]), 10, 64); cerr == nil {
			if cnum > 0x202020 && cnum <= 0xFFFFFF {
				color = fmt.Sprintf("#%06X", cnum)
			}
		}
		text := strings.TrimSpace(strings.Join(strings.Fields(d.Text), " "))
		if text == "" {
			continue
		}
		if rs := []rune(text); len(rs) > 140 {
			text = string(rs[:140])
		}
		out = append(out, model.DanmakuItem{
			ID: fmt.Sprintf("bili-%d-%d", cid, i), Time: math.Round((t+offset)*100) / 100,
			Mode: mode, Color: color, Size: size, Text: text, Source: source,
		})
	}
	return out
}

func (s *Service) fetchBiliPageDM(ctx context.Context, bvid string, page biliPage, offset float64) ([]model.DanmakuItem, error) {
	rawurl := fmt.Sprintf("https://comment.bilibili.com/%d.xml", page.Cid)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", biliUA)
	req.Header.Set("Referer", "https://www.bilibili.com/video/"+bvid)
	req.Header.Set("Accept", "application/xml,text/xml,*/*")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("弹幕文件返回 HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 12<<20))
	if err != nil {
		return nil, err
	}
	raw = decodeHTTPBody(raw, resp.Header.Get("Content-Encoding"))
	items := parseBiliDM(raw, page.Cid, offset, "bilibili")
	if len(items) == 0 {
		return nil, errors.New("该视频没有可用弹幕（可能已关闭弹幕或需要登录）")
	}
	return items, nil
}

func (s *Service) fetchBiliPagesDM(ctx context.Context, bvid string, pages []biliPage, offsets []float64) ([]model.DanmakuItem, error) {
	if len(pages) == 1 {
		return s.fetchBiliPageDM(ctx, bvid, pages[0], offsets[0])
	}
	type res struct {
		items []model.DanmakuItem
		err   error
	}
	ch := make(chan res, len(pages))
	sem := make(chan struct{}, 5)
	var wg sync.WaitGroup
	for i := range pages {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				ch <- res{err: ctx.Err()}
				return
			}
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			items, err := s.fetchBiliPageDM(cctx, bvid, pages[i], offsets[i])
			ch <- res{items: items, err: err}
		}(i)
	}
	wg.Wait()
	close(ch)
	var all []model.DanmakuItem
	var lastErr error
	for r := range ch {
		if r.err != nil {
			lastErr = r.err
			continue
		}
		all = append(all, r.items...)
	}
	if len(all) == 0 {
		if lastErr == nil {
			lastErr = errors.New("没有可用弹幕")
		}
		return nil, lastErr
	}
	return all, nil
}

// fetchBilibili keeps the combined PGC-then-UGC flow; the automatic fetch
// path calls the two halves separately so iQiyi can sit between them.
func (s *Service) fetchBilibili(ctx context.Context, req FetchRequest) providerOutcome {
	if pgc := s.fetchBiliPGC(ctx, req); len(pgc.items) > 0 {
		return pgc
	}
	return s.fetchBiliUGC(ctx, req)
}

// fetchBiliUGC matches user uploads by title, episode and duration.
func (s *Service) fetchBiliUGC(ctx context.Context, req FetchRequest) providerOutcome {
	var queries []string
	qseen := map[string]bool{}
	addQuery := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || qseen[s] {
			return
		}
		qseen[s] = true
		queries = append(queries, s)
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
	var lastErr error
	for _, q := range queries {
		list, err := s.biliSearchVideos(ctx, q)
		if err != nil {
			lastErr = err
			continue
		}
		for _, v := range list {
			if !seen[v.BVID] {
				seen[v.BVID] = true
				vids = append(vids, v)
			}
		}
		if len(vids) >= 8 {
			break
		}
	}
	if len(vids) == 0 {
		if lastErr == nil {
			lastErr = errors.New("Bilibili 没有搜索到相关视频")
		}
		return providerOutcome{err: lastErr}
	}
	type scored struct {
		v biliVideo
		s float64
	}
	var ranked []scored
	for _, v := range vids {
		ranked = append(ranked, scored{v, candidateScore(req, v)})
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].s > ranked[j].s })
	var firstErr error
	tried := 0
	for _, c := range ranked {
		if c.s < 45 {
			continue
		}
		if tried >= 4 {
			break
		}
		tried++
		out := s.fetchUGCVideo(ctx, req, c.v.BVID, c.v.Title)
		if out.err == nil && len(out.items) > 0 {
			return out
		}
		if out.err != nil && firstErr == nil {
			firstErr = out.err
		}
	}
	if firstErr == nil {
		firstErr = errors.New("Bilibili 没有与当前影片足够匹配的视频")
	}
	return providerOutcome{err: firstErr}
}

// fetchUGCVideo pulls the danmaku of one UGC video (matching page for the
// requested episode). Used by the automatic flow and the 弹幕源 picker.
func (s *Service) fetchUGCVideo(ctx context.Context, req FetchRequest, bvid, title string) providerOutcome {
	pages, err := s.biliPages(ctx, bvid)
	if err != nil {
		return providerOutcome{err: err}
	}
	sel, offs, ok := pickPages(req, pages)
	if !ok {
		return providerOutcome{err: fmt.Errorf("视频《%s》是分P合集，时长不匹配当前影片", title)}
	}
	items, err := s.fetchBiliPagesDM(ctx, bvid, sel, offs)
	if err != nil {
		return providerOutcome{err: err}
	}
	if len(items) == 0 {
		return providerOutcome{err: errors.New("这个视频没有弹幕")}
	}
	return providerOutcome{items: items, matchedTitle: title}
}
