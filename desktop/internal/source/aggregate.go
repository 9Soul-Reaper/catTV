package source

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"mujian/internal/model"
)

// GlobalCategories is the unified category set shared by Discover, the home
// shelves and the Android client. Each selected CMS source keeps its own tid
// mapping (see categoryAliases) so the same chip works across catalogues.
var GlobalCategories = []model.Category{
	{ID: "all", Name: "全部"},
	{ID: "movie", Name: "电影"},
	{ID: "series", Name: "电视剧"},
	{ID: "anime", Name: "动漫"},
	{ID: "variety", Name: "综艺"},
	{ID: "doc", Name: "纪录片"},
	{ID: "short", Name: "短剧"},
	{ID: "action", Name: "动作"},
	{ID: "comedy", Name: "喜剧"},
	{ID: "romance", Name: "爱情"},
	{ID: "scifi", Name: "科幻"},
	{ID: "suspense", Name: "悬疑"},
	{ID: "crime", Name: "犯罪"},
	{ID: "horror", Name: "恐怖"},
	{ID: "war", Name: "战争"},
	{ID: "fantasy", Name: "奇幻"},
	{ID: "animation", Name: "动画电影"},
}

// AnimeCategories is the chip set of the 看番 hub. Every id is also a valid
// `cat` for the ordinary unified browser, so the hub reuses /api/browse.
var AnimeCategories = []model.Category{
	{ID: "anime", Name: "全部番剧"},
	{ID: "anime_jp", Name: "日韩动漫"},
	{ID: "anime_cn", Name: "国产动漫"},
	{ID: "anime_west", Name: "欧美动漫"},
	{ID: "anime_hk", Name: "港台动漫"},
	{ID: "anime_movie", Name: "剧场版"},
}

var categoryAliases = map[string][]string{
	"movie":       {"电影", "动作片", "喜剧片", "爱情片", "科幻片", "恐怖片", "剧情片", "战争片", "犯罪片", "奇幻片", "惊悚片", "悬疑片", "灾难片", "武侠片", "古装片", "冒险片", "歌舞片", "家庭片", "历史片", "传记片"},
	"series":      {"电视剧", "连续剧", "国产剧", "大陆剧", "内地剧", "港台剧", "香港剧", "台湾剧", "港剧", "台剧", "欧美剧", "美国剧", "韩剧", "韩国剧", "日剧", "日本剧", "泰国剧", "海外剧", "其他剧", "海外剧场"},
	"anime":       {"动漫", "动画", "国产动漫", "日韩动漫", "日本动漫", "欧美动漫", "港台动漫", "海外动漫", "番剧", "国创", "动漫片", "动漫电影", "动画电影", "动画片"},
	"anime_jp":    {"日韩动漫", "日本动漫", "日漫", "日韩"},
	"anime_cn":    {"国产动漫", "国漫", "国产动画", "国创"},
	"anime_west":  {"欧美动漫", "欧美动画"},
	"anime_hk":    {"港台动漫", "香港动漫", "台湾动漫", "港澳台动漫", "海外动漫"},
	"anime_movie": {"动漫电影", "动画电影", "动画片", "剧场版"},
	"variety":     {"综艺", "大陆综艺", "港台综艺", "日韩综艺", "欧美综艺", "真人秀", "晚会"},
	"doc":         {"纪录片", "记录片", "纪录"},
	"short":       {"短剧"},
	"action":      {"动作片", "动作"},
	"comedy":      {"喜剧片", "喜剧"},
	"romance":     {"爱情片", "爱情"},
	"scifi":       {"科幻片", "科幻"},
	"suspense":    {"悬疑片", "悬疑", "惊悚"},
	"crime":       {"犯罪片", "犯罪"},
	"horror":      {"恐怖片", "恐怖"},
	"war":         {"战争片", "战争"},
	"fantasy":     {"奇幻片", "奇幻"},
	"animation":   {"动画片", "动画电影"},
}

// classifyType folds a source-specific type label into one of the six broad
// buckets used by home shelves and leaderboards.
func classifyType(t string) string {
	t = strings.TrimSpace(t)
	if t == "" {
		return ""
	}
	if strings.Contains(t, "短剧") {
		return "short"
	}
	if strings.Contains(t, "纪录") || strings.Contains(t, "记录片") {
		return "doc"
	}
	if strings.Contains(t, "动漫") || strings.Contains(t, "动画") || strings.Contains(t, "番剧") || strings.Contains(t, "国创") {
		return "anime"
	}
	if strings.Contains(t, "综艺") || strings.Contains(t, "真人秀") {
		return "variety"
	}
	if strings.Contains(t, "电影") || strings.HasSuffix(t, "片") {
		return "movie"
	}
	if strings.Contains(t, "剧") {
		return "series"
	}
	return ""
}

func categoryName(key string) string {
	for _, c := range GlobalCategories {
		if c.ID == key {
			return c.Name
		}
	}
	for _, c := range AnimeCategories {
		if c.ID == key {
			return c.Name
		}
	}
	return ""
}

func matchCategoryTID(cats []model.Category, key string) string {
	aliases := categoryAliases[key]
	if len(aliases) == 0 {
		return ""
	}
	for _, a := range aliases {
		for _, c := range cats {
			if c.Name == a {
				return c.ID
			}
		}
	}
	for _, a := range aliases {
		for _, c := range cats {
			if strings.Contains(c.Name, a) {
				return c.ID
			}
		}
	}
	return ""
}

func categoryMatches(it model.MediaItem, key string) bool {
	switch key {
	case "", "all":
		return true
	case "movie", "series", "anime", "variety", "doc", "short":
		return classifyType(it.Type) == key
	}
	for _, kw := range categoryAliases[key] {
		if strings.Contains(it.Type, kw) {
			return true
		}
	}
	return false
}

// ------------------------------------------------------------------ home composer

func qualityOf(it model.MediaItem) int {
	q := 0
	if it.Poster != "" {
		q += 4
	}
	if it.Description != "" {
		q += 2
	}
	if it.Remarks != "" {
		q += 1
	}
	if it.Year != "" {
		q += 1
	}
	if parseScore(it.Score) > 0 {
		q += 1
	}
	return q
}

type homeEntry struct {
	item   model.MediaItem
	count  int
	order  int
	bucket string
}

// composeHome merges raw per-source shelves into cross-source shelves. Items
// duplicated across catalogues collapse into one card; counts feed the
// “多源收录” signal on leaderboards.
func composeHome(raw []model.Section, all []model.MediaItem) []model.Section {
	if len(all) == 0 {
		return []model.Section{}
	}
	seen := map[string]*homeEntry{}
	var order []string
	for _, it := range all {
		k := normTitle(it.Title)
		if k == "" || it.Title == "" {
			continue
		}
		if e, ok := seen[k]; ok {
			e.count++
			if qualityOf(it) > qualityOf(e.item) {
				e.item = it
			}
			continue
		}
		seen[k] = &homeEntry{item: it, count: 1, order: len(order), bucket: classifyType(it.Type)}
		order = append(order, k)
	}
	entries := make([]*homeEntry, 0, len(order))
	for _, k := range order {
		entries = append(entries, seen[k])
	}
	if len(entries) == 0 {
		return []model.Section{}
	}

	// Hero: prefer well-described titles with artwork, spread evenly so one
	// source cannot fill the whole carousel.
	var heroCand []*homeEntry
	for _, e := range entries {
		if e.item.Poster != "" && (e.item.Description != "" || e.item.Remarks != "") {
			heroCand = append(heroCand, e)
			if len(heroCand) >= 36 {
				break
			}
		}
	}
	var hero []model.MediaItem
	if len(heroCand) > 0 {
		step := 1
		if len(heroCand) > 6 {
			step = len(heroCand) / 6
		}
		for i := 0; i < len(heroCand) && len(hero) < 6; i += step {
			hero = append(hero, heroCand[i].item)
		}
	}

	pick := func(bucket string, max int) []model.MediaItem {
		out := make([]model.MediaItem, 0, max)
		for _, e := range entries {
			if e.bucket == bucket {
				out = append(out, e.item)
				if len(out) >= max {
					break
				}
			}
		}
		return out
	}

	out := make([]model.Section, 0, 8)
	if len(hero) > 0 {
		out = append(out, model.Section{
			ID: "home-hero", Title: "今日精选", Subtitle: "从今晚的片单里挑了六部", Style: "hero", Cat: "all",
			Items: hero,
		})
	}
	latest := make([]model.MediaItem, 0, 18)
	for _, e := range entries {
		latest = append(latest, e.item)
		if len(latest) >= 18 {
			break
		}
	}
	out = append(out, model.Section{
		ID: "home-latest", Title: "最新上架", Subtitle: "刚刚更新的电影与剧集", Cat: "all", Items: latest,
	})
	defs := []struct {
		ID    string
		Title string
		Sub   string
	}{
		{"movie", "热门电影", "电影与各类型片，按更新热度排序"},
		{"series", "热播剧集", "国产剧、海外剧与短剧一次看完"},
		{"anime", "人气动漫", "番剧、国创与动画电影"},
		{"variety", "综艺纪录", "综艺、真人秀与纪录片"},
	}
	for _, d := range defs {
		var items []model.MediaItem
		if d.ID == "variety" {
			items = append(pick("variety", 8), pick("doc", 8)...)
		} else {
			items = pick(d.ID, 16)
		}
		if len(items) < 3 {
			continue // a 1–2 item shelf looks broken; skip until there is enough
		}
		out = append(out, model.Section{
			ID: "home-" + d.ID, Title: d.Title, Subtitle: d.Sub, Cat: d.ID, Items: items,
		})
	}
	// Per-source shelves only when the composer produced nothing usable.
	if len(out) <= 1 && len(raw) > 0 {
		return raw
	}
	return out
}

// ------------------------------------------------------------------ aggregate pool

func aggKey(it model.MediaItem) string { return it.Source + "|" + it.VodID }

func (m *Manager) rememberAgg(items []model.MediaItem) {
	if len(items) == 0 {
		return
	}
	if m.people != nil {
		m.people.Remember(items)
	}
	m.aggMu.Lock()
	defer m.aggMu.Unlock()
	byKey := map[string]model.MediaItem{}
	for _, it := range m.aggItems {
		byKey[aggKey(it)] = it
	}
	for _, it := range items {
		if strings.TrimSpace(it.Title) == "" || strings.TrimSpace(it.VodID) == "" {
			continue
		}
		k := aggKey(it)
		if old, ok := byKey[k]; !ok || qualityOf(it) > qualityOf(old) {
			byKey[k] = it
		}
	}
	if len(byKey) > 1000 {
		pool := make([]model.MediaItem, 0, len(byKey))
		for _, it := range byKey {
			pool = append(pool, it)
		}
		sort.SliceStable(pool, func(i, j int) bool { return qualityOf(pool[i]) > qualityOf(pool[j]) })
		byKey = map[string]model.MediaItem{}
		for _, it := range pool[:1000] {
			byKey[aggKey(it)] = it
		}
	}
	out := make([]model.MediaItem, 0, len(byKey))
	for _, it := range byKey {
		out = append(out, it)
	}
	m.aggItems = out
	m.aggAt = time.Now()
	m.aggSeq++
}

func (m *Manager) aggSnapshot() ([]model.MediaItem, time.Time) {
	m.aggMu.RLock()
	defer m.aggMu.RUnlock()
	out := make([]model.MediaItem, len(m.aggItems))
	copy(out, m.aggItems)
	return out, m.aggAt
}

// ------------------------------------------------------------------ unified browse

// browseCacheEntry memoises a unified category page for a short while.
type browseCacheEntry struct {
	res model.BrowseResult
	at  time.Time
	ttl time.Duration
}

// browseAll fans a unified category request out to every healthy CMS source
// in parallel. Answers are collected inside a short window (2.6s): whatever
// arrives by then is merged and served while slower sources keep warming their
// own caches for the next visit. Non-empty pages are memoised for 45s.
func (m *Manager) browseAll(ctx context.Context, catKey, page string) (model.BrowseResult, error) {
	if page == "" {
		page = "1"
	}
	if catKey == "all" {
		catKey = ""
	}
	name := categoryName(catKey)
	if name == "" {
		name = "全部片源"
		catKey = ""
	}
	cacheKey := catKey + "|" + page
	m.browseMu.Lock()
	if m.browseCache != nil {
		if ce, ok := m.browseCache[cacheKey]; ok {
			ttl := ce.ttl
			if ttl <= 0 {
				ttl = 45 * time.Second
			}
			if time.Since(ce.at) < ttl {
				m.browseMu.Unlock()
				return ce.res, nil
			}
		}
	}
	m.browseMu.Unlock()

	m.mu.RLock()
	var allCMS []*entry
	for _, e := range m.entries {
		if e.cfg.Enabled && e.cfg.Kind == "cms" && e.adapter != nil {
			allCMS = append(allCMS, e)
		}
	}
	m.mu.RUnlock()
	if len(allCMS) == 0 {
		return model.BrowseResult{}, errors.New("没有可用的点播片源，请在片源管理中检查")
	}
	if !m.anyUsableSource(allCMS) {
		m.resetDownPreset()
	}
	var targets []*entry
	for _, e := range allCMS {
		if !e.isDown() {
			targets = append(targets, e)
		}
	}
	targets = dedupPresetGroups(targets)
	if len(targets) == 0 {
		return model.BrowseResult{}, errors.New("所有片源暂时都在冷却，请稍后重试")
	}

	type one struct {
		items   []model.MediaItem
		hasMore bool
		err     error
	}
	ch := make(chan one, len(targets))
	cctx, cancel := context.WithTimeout(ctx, 2600*time.Millisecond)
	defer cancel()
	var okCount int32
	for _, e := range targets {
		go func(e *entry) {
			start := time.Now()
			tid := ""
			localFilter := false
			if cms, ok := e.adapter.(*CMS); ok && catKey != "" {
				// Never wait on a cold category list: without one, browse the
				// latest page and filter by type label locally while the class
				// list warms up in the background.
				if cats := cms.knownCats(); len(cats) > 0 {
					tid = matchCategoryTID(cats, catKey)
					if tid == "" {
						localFilter = true
					}
				} else {
					localFilter = true
					go func(c *CMS) {
						wctx, wcancel := context.WithTimeout(context.Background(), 6*time.Second)
						defer wcancel()
						_ = c.ensureCats(wctx)
					}(cms)
				}
			}
			br, err := e.adapter.Browse(cctx, tid, page)
			lat := time.Since(start).Milliseconds()
			if err != nil {
				e.setStatus(err, lat)
				ch <- one{err: err}
				return
			}
			e.setStatus(nil, lat)
			atomic.AddInt32(&okCount, 1)
			items := br.Items
			if localFilter {
				filtered := items[:0]
				for _, it := range items {
					if categoryMatches(it, catKey) {
						filtered = append(filtered, it)
					}
				}
				items = filtered
			}
			ch <- one{items: items, hasMore: br.HasMore}
		}(e)
	}

	results := make([]one, 0, len(targets))
	for i := 0; i < len(targets); i++ {
		select {
		case r := <-ch:
			results = append(results, r)
		case <-cctx.Done():
			i = len(targets)
		}
	}

	type mergedItem struct {
		item  model.MediaItem
		count int
		order int
	}
	merged := map[string]*mergedItem{}
	var order []string
	hasMore := false
	var firstErr error
	for _, r := range results {
		if r.err != nil {
			if firstErr == nil {
				firstErr = r.err
			}
			continue
		}
		if r.hasMore {
			hasMore = true
		}
		for _, it := range r.items {
			k := normTitle(it.Title)
			if k == "" {
				continue
			}
			if mm, ok := merged[k]; ok {
				mm.count++
				if qualityOf(it) > qualityOf(mm.item) {
					mm.item = it
				}
				continue
			}
			merged[k] = &mergedItem{item: it, count: 1, order: len(order)}
			order = append(order, k)
		}
	}
	if okCount == 0 && firstErr != nil {
		return model.BrowseResult{}, errors.New("所有片源都没有响应：" + firstErr.Error())
	}
	rows := make([]*mergedItem, 0, len(order))
	for _, k := range order {
		rows = append(rows, merged[k])
	}
	if catKey != "" {
		// Category pages lead with well-described, scored titles.
		sort.SliceStable(rows, func(i, j int) bool {
			qi, qj := qualityOf(rows[i].item), qualityOf(rows[j].item)
			if qi != qj {
				return qi > qj
			}
			return parseScore(rows[i].item.Score) > parseScore(rows[j].item.Score)
		})
	}
	if len(rows) > 60 {
		rows = rows[:60]
	}
	items := make([]model.MediaItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, r.item)
	}
	if len(items) > 0 {
		// Feed the leaderboards / home pool with what was just browsed.
		m.rememberAgg(items)
	}
	res := model.BrowseResult{
		Source:     "all",
		SourceName: "全部片源",
		Categories: GlobalCategories,
		Title:      name,
		Page:       page,
		Items:      items,
		HasMore:    hasMore,
	}
	if len(items) > 0 {
		m.browseMu.Lock()
		if m.browseCache == nil {
			m.browseCache = map[string]browseCacheEntry{}
		}
		if len(m.browseCache) > 60 {
			m.browseCache = map[string]browseCacheEntry{}
		}
		// A thin first page usually means several catalogues were still
		// resolving their class list inside the 2.6 s collection window; keep
		// it only briefly so the next visit gets the full merged page.
		ttl := 45 * time.Second
		if len(items) < 24 {
			ttl = 6 * time.Second
		}
		m.browseCache[cacheKey] = browseCacheEntry{res: res, at: time.Now(), ttl: ttl}
		m.browseMu.Unlock()
	}
	return res, nil
}

// ------------------------------------------------------------------ leaderboards

// formatScore renders an aggregated score without a trailing ".0".
func formatScore(v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	if strings.HasSuffix(s, ".0") {
		return strings.TrimSuffix(s, ".0")
	}
	return s
}

func parseScore(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	i := 0
	for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
		i++
	}
	if i == 0 {
		return 0
	}
	f, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || f <= 0 {
		return 0
	}
	if f > 10 {
		f = f / 10
	}
	return f
}

func atoiYear(s string) int {
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
		if n > 9999 {
			return 0
		}
	}
	return n
}

// Ranks computes leaderboards from the aggregate pool. When the pool is cold
// it triggers one Home() round first (bounded by Home's own time budget).
func (m *Manager) Ranks(ctx context.Context) ([]model.RankBoard, time.Time) {
	items, at := m.aggSnapshot()
	if len(items) == 0 || time.Since(at) > 6*time.Minute {
		hctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		_, _, _ = m.Home(hctx, false, false)
		cancel()
		items, at = m.aggSnapshot()
	}
	type row struct {
		item    model.MediaItem
		sources int
		score   float64
		year    int
		order   int
	}
	rows := map[string]*row{}
	var order []string
	for _, it := range items {
		k := normTitle(it.Title)
		if k == "" || it.Title == "" {
			continue
		}
		r, ok := rows[k]
		if !ok {
			r = &row{item: it, order: len(order)}
			rows[k] = r
			order = append(order, k)
		}
		r.sources++
		if qualityOf(it) > qualityOf(r.item) {
			r.item = it
		}
		if s := parseScore(it.Score); s > r.score {
			r.score = s
		}
		if y := atoiYear(it.Year); y > r.year && y <= time.Now().Year()+2 {
			r.year = y
		}
	}
	all := make([]*row, 0, len(order))
	for _, k := range order {
		all = append(all, rows[k])
	}
	build := func(id, title, sub string, scoreFn func(r *row) float64, keep func(r *row) bool) model.RankBoard {
		var pool []*row
		for _, r := range all {
			if keep == nil || keep(r) {
				pool = append(pool, r)
			}
		}
		sort.SliceStable(pool, func(i, j int) bool { return scoreFn(pool[i]) > scoreFn(pool[j]) })
		if len(pool) > 20 {
			pool = pool[:20]
		}
		items := make([]model.MediaItem, 0, len(pool))
		for _, r := range pool {
			items = append(items, r.item)
		}
		return model.RankBoard{ID: id, Title: title, Subtitle: sub, Items: items}
	}
	hasPoster := func(r *row) bool { return r.item.Poster != "" }
	typeIs := func(r *row, want string) bool { return classifyType(r.item.Type) == want }
	// Every board is led by the Douban/pin-source score (r.score); source
	// coverage, year and quality only break ties. Titles without a score are
	// not eligible, so a board never shows an unrated filler ahead of a 9.4.
	boards := []model.RankBoard{
		build("hot", "热播榜", "按片源提供的豆瓣评分排序 · 同分参考收藏与年份", func(r *row) float64 {
			return r.score*100 + float64(r.sources)*3 + float64(r.year-2000)*0.3 + float64(qualityOf(r.item))
		}, func(r *row) bool { return r.score > 0 && hasPoster(r) }),
		build("new", "新片榜", "近年新片 · 按豆瓣评分排序", func(r *row) float64 {
			return r.score*100 + float64(r.year)*0.6 + float64(r.sources)*2
		}, func(r *row) bool { return r.score > 0 && hasPoster(r) && r.year >= 2020 }),
		build("high", "高分榜", "豆瓣高分 · 按评分由高到低", func(r *row) float64 {
			return r.score*100 + float64(r.sources)*2 + float64(r.year-2000)*0.1
		}, func(r *row) bool { return r.score > 0 && hasPoster(r) }),
		build("series", "剧集榜", "连续剧与短剧 · 按豆瓣评分排序", func(r *row) float64 {
			return r.score*100 + float64(r.sources)*3 + float64(r.year-2000)*0.2
		}, func(r *row) bool { return r.score > 0 && hasPoster(r) && (typeIs(r, "series") || typeIs(r, "short")) }),
		build("anime", "动漫榜", "番剧、国创与动画电影 · 按豆瓣评分排序", func(r *row) float64 {
			return r.score*100 + float64(r.sources)*3 + float64(r.year-2000)*0.2
		}, func(r *row) bool { return r.score > 0 && hasPoster(r) && typeIs(r, "anime") }),
	}
	for bi := range boards {
		for ii := range boards[bi].Items {
			key := normTitle(boards[bi].Items[ii].Title)
			if r := rows[key]; r != nil && r.score > 0 {
				// Show the aggregated best score on the card, not whichever
				// mirror happened to be picked as the representative item.
				boards[bi].Items[ii].Score = formatScore(r.score)
			}
		}
	}
	out := make([]model.RankBoard, 0, len(boards))
	for _, b := range boards {
		if len(b.Items) > 0 {
			out = append(out, b)
		}
	}
	return out, at
}

// ------------------------------------------------------------------ auto failover

// maybeHeal schedules a background standby promotion when a curated source
// trips its circuit breaker. It is single-flight and rate-limited per key.
func (m *Manager) maybeHeal(e *entry) {
	if e == nil || !e.cfg.Preset || e.cfg.Kind != "cms" {
		return
	}
	if st := e.getStatus(); st.State != "down" {
		return
	}
	m.healMu.Lock()
	if m.healRunning {
		m.healMu.Unlock()
		return
	}
	if m.healTried == nil {
		m.healTried = map[string]time.Time{}
	}
	if t, ok := m.healTried[e.cfg.Key]; ok && time.Since(t) < 3*time.Minute {
		m.healMu.Unlock()
		return
	}
	m.healTried[e.cfg.Key] = time.Now()
	m.healRunning = true
	m.healMu.Unlock()
	go func() {
		defer func() {
			m.healMu.Lock()
			m.healRunning = false
			m.healMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		m.healDownSource(ctx, e.cfg.Key)
	}()
}

// healDownSource promotes a standby source (or another verified whitelist
// candidate) in place of a failed curated source. The failed source stays in
// the list, disabled, so the user can bring it back manually.
func (m *Manager) healDownSource(ctx context.Context, failedKey string) {
	m.presetMu.Lock()
	running := m.presetRunning
	m.presetMu.Unlock()
	if running {
		return
	}
	list := m.st.Sources()
	failIdx := -1
	current := map[string]bool{}
	var standbyKey string
	for i, c := range list {
		current[strings.ToLower(normalizeAPI(c.API))] = true
		if c.Key == failedKey && c.Preset && c.Kind == "cms" {
			failIdx = i
		}
	}
	if failIdx < 0 || !list[failIdx].Enabled {
		return
	}
	// A replacement must stay in the same class: an anime catalogue only
	// accepts another anime catalogue, and a general slot only accepts a
	// general one. Hosts/groups already served by a healthy enabled source are
	// skipped so two mirrors of one catalogue never run side by side.
	wantAnime := list[failIdx].Anime
	usedHost := map[string]bool{}
	usedGroup := map[string]bool{}
	for i, c := range list {
		if i == failIdx || !c.Preset || c.Kind != "cms" || !c.Enabled {
			continue
		}
		if h := apiHost(c.API); h != "" {
			usedHost[h] = true
		}
		if g := presetGroupForAPI(c.API); g != "" {
			usedGroup[g] = true
		}
	}
	// A same-group mirror on another host is allowed: requests are
	// de-duplicated per group at query time, so it replaces the failed host
	// without doubling fan-out.
	conflict := func(api, group string) bool {
		h := apiHost(api)
		return h == "" || usedHost[h]
	}
	// 1) already-probed standby sources first (fastest path, no network wait).
	var candidates []vodCandidate
	for _, c := range list {
		if c.Preset && c.Kind == "cms" && !c.Enabled && c.Key != failedKey && c.Anime == wantAnime {
			api := normalizeAPI(c.API)
			grp := presetGroupForAPI(api)
			if conflict(api, grp) {
				continue
			}
			candidates = append(candidates, vodCandidate{name: c.Name, api: api, format: c.Format, searchable: true, anime: wantAnime, group: grp})
		}
	}
	// 2) whitelist entries not present in the current install (same class).
	whitelist := presetVODSources
	if wantAnime {
		whitelist = presetAnimeSources
	}
	for _, p := range whitelist {
		api := normalizeAPI(p.URL)
		if current[strings.ToLower(api)] || !nameLooksClean(p.Name) || conflict(api, p.Group) {
			continue
		}
		candidates = append(candidates, vodCandidate{name: p.Name, api: api, format: "json", searchable: true, anime: wantAnime, group: p.Group})
	}
	for _, cand := range candidates {
		if ctx.Err() != nil {
			break
		}
		pr := m.probeCandidate(ctx, cand)
		if !pr.ok {
			continue
		}
		// Promote.
		next := append([]model.SourceConfig{}, list...)
		next[failIdx].Enabled = false
		next[failIdx].Searchable = true
		replaced := false
		for i := range next {
			if i == failIdx {
				continue
			}
			if strings.EqualFold(normalizeAPI(next[i].API), normalizeAPI(cand.api)) {
				next[i].Enabled = true
				next[i].Preset = true
				next[i].Anime = next[i].Anime || cand.anime
				next[i].Name = cand.name
				standbyKey = next[i].Key
				replaced = true
				break
			}
		}
		if !replaced {
			key := presetKey("preset-cms", cand.api)
			for _, c := range next {
				if strings.EqualFold(c.Key, key) {
					key = presetKey("preset-cms", cand.api+"#"+cand.name)
				}
			}
			next = append(next, model.SourceConfig{
				Key: key, Name: cand.name, Kind: "cms", API: cand.api, Format: "json",
				Enabled: true, Searchable: true, AddedAt: time.Now().Unix(), Preset: true, Anime: cand.anime,
			})
			standbyKey = key
		}
		if err := m.st.SetSources(dedupeSourceConfigs(next)); err != nil {
			return
		}
		m.Reload()
		if e := m.find(standbyKey); e != nil {
			e.setStatus(nil, pr.latency.Milliseconds())
		}
		// One-line audit for the Sources screen.
		st := m.PresetStatus()
		vodN, animeN, backupN := 0, 0, 0
		for _, c := range next {
			if !c.Preset || c.Kind == "m3u" {
				continue
			}
			if c.Anime && c.Enabled {
				animeN++
			} else if c.Enabled {
				vodN++
			} else {
				backupN++
			}
		}
		st.TotalPresetVOD, st.TotalPresetAnime, st.BackupVOD = vodN, animeN, backupN
		st.Details = append([]string{
			"自动切换片源：" + list[failIdx].Name + " 失效，已由 " + cand.name + " 接管",
		}, st.Details...)
		if len(st.Details) > 24 {
			st.Details = st.Details[:24]
		}
		_ = m.st.SavePreset(st)
		return
	}
	// No replacement worked: extend the failed source's cooldown by 10 min.
	if e := m.find(failedKey); e != nil {
		e.mu.Lock()
		e.downUntil = time.Now().Add(10 * time.Minute)
		e.mu.Unlock()
	}
}
