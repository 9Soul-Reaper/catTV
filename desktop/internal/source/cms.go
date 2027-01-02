package source

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"mujian/internal/model"
)

// CMS adapts Apple CMS v10 JSON/XML endpoints (the format used by most
// TVBox/CatVod "type 0/1" sites) into the unified Source interface.
type CMS struct {
	cfg    model.SourceConfig
	client *http.Client
	format string

	mu     sync.RWMutex
	cats   []model.Category
	catsAt time.Time

	// catMu single-flights the class-list (ac=list) fetch so a cold start
	// does not send a dozen duplicate category requests per catalogue.
	catMu       sync.Mutex
	catsLoading chan struct{}

	// Adult category ids/names discovered from the catalogue's own class list.
	// Any row or detail that belongs to one of these categories is dropped
	// even when its title contains no obvious keyword at all.
	modMu        sync.RWMutex
	adultCatIDs  map[string]bool
	adultCatName map[string]bool
}

// NewCMS builds a CMS adapter from a persisted config.
func NewCMS(cfg model.SourceConfig, client *http.Client) *CMS {
	format := strings.ToLower(strings.TrimSpace(cfg.Format))
	if format == "" {
		format = "auto"
	}
	return &CMS{cfg: cfg, client: client, format: format}
}

func (c *CMS) Key() string  { return c.cfg.Key }
func (c *CMS) Name() string { return c.cfg.Name }
func (c *CMS) Kind() string { return "cms" }

func (c *CMS) get(ctx context.Context, params map[string]string) ([]byte, http.Header, string, error) {
	headers := defaultHeaders(c.cfg.Headers)
	// Many CMS endpoints check Referer; default to the API origin when absent.
	if _, ok := c.cfg.Headers["Referer"]; !ok {
		if o := originOf(c.cfg.API); o != "" {
			headers["Referer"] = o + "/"
		}
	}
	return fetchBytes(ctx, c.client, buildURL(c.cfg.API, params), headers, 8<<20)
}

func detectFormat(cfgFormat string, raw []byte) string {
	if cfgFormat == "json" || cfgFormat == "xml" {
		return cfgFormat
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "json"
	}
	if trimmed[0] == '<' {
		return "xml"
	}
	return "json"
}

// ---------- JSON parsing ----------

func decodeFlexMap(data []byte) (map[string]any, error) {
	trimmed := bytes.TrimSpace(data)
	// Tolerate JSONP wrappers.
	if len(trimmed) > 0 && trimmed[0] != '{' && trimmed[0] != '[' {
		if i := bytes.IndexByte(trimmed, '{'); i >= 0 {
			if j := bytes.LastIndexByte(trimmed, '}'); j > i {
				trimmed = trimmed[i : j+1]
			}
		}
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

func sliceOfMaps(v any) []map[string]any {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(arr))
	for _, x := range arr {
		if m, ok := x.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func (c *CMS) parseClassList(m map[string]any) []model.Category {
	arr := sliceOfMaps(m["class"])
	if len(arr) == 0 {
		if data, ok := m["data"].(map[string]any); ok {
			arr = sliceOfMaps(data["class"])
		}
	}
	raw := make([]model.Category, 0, len(arr))
	for _, c0 := range arr {
		id := mapStr(c0, "tid", "type_id", "id")
		name := CleanText(mapStr(c0, "name", "type_name"))
		if id == "" || name == "" {
			continue
		}
		raw = append(raw, model.Category{ID: id, Name: name, Type: mapStr(c0, "type_pid", "pid")})
	}
	return c.filterCats(raw)
}

// filterCats keeps only safe categories for navigation and remembers the
// adult ones so rows/detail belonging to them can be rejected by id or name.
func (c *CMS) filterCats(raw []model.Category) []model.Category {
	out := make([]model.Category, 0, len(raw))
	for _, ct := range raw {
		if ct.ID == "" || ct.Name == "" {
			continue
		}
		if IsAdultCategoryName(ct.Name) {
			if IsExplicitAdultCategory(ct.Name) {
				c.markAdultCategory(ct.ID, ct.Name)
			}
			continue
		}
		out = append(out, ct)
	}
	return out
}

func (c *CMS) markAdultCategory(id, name string) {
	c.modMu.Lock()
	if c.adultCatIDs == nil {
		c.adultCatIDs = map[string]bool{}
		c.adultCatName = map[string]bool{}
	}
	if id != "" {
		c.adultCatIDs[id] = true
	}
	if name != "" {
		c.adultCatName[name] = true
	}
	c.modMu.Unlock()
}

func (c *CMS) isAdultCategoryRef(typeID, typeName string) bool {
	c.modMu.RLock()
	defer c.modMu.RUnlock()
	if typeID != "" && c.adultCatIDs[typeID] {
		return true
	}
	if typeName != "" && c.adultCatName[typeName] {
		return true
	}
	return false
}

func (c *CMS) isAdultCatID(id string) bool {
	c.modMu.RLock()
	defer c.modMu.RUnlock()
	return id != "" && c.adultCatIDs[id]
}

func parseListField(m map[string]any) []map[string]any {
	if list := sliceOfMaps(m["list"]); len(list) > 0 {
		return list
	}
	if data, ok := m["data"].(map[string]any); ok {
		if list := sliceOfMaps(data["list"]); len(list) > 0 {
			return list
		}
	}
	// Some endpoints return the array directly under "data".
	if list := sliceOfMaps(m["data"]); len(list) > 0 {
		return list
	}
	return nil
}

func (c *CMS) itemFromMap(v map[string]any, base string) model.MediaItem {
	vodID := mapStr(v, "vod_id", "id", "video_id")
	if vodID == "" {
		return model.MediaItem{}
	}
	title := CleanText(mapStr(v, "vod_name", "name", "title"))
	if title == "" {
		return model.MediaItem{}
	}
	orig := strings.TrimSpace(mapStr(v, "vod_en", "vod_sub", "en_name"))
	if orig == title || looksLikePinyin(orig) {
		orig = ""
	}
	typ := CleanText(mapStr(v, "type_name", "vod_class", "type"))
	typeID := strings.TrimSpace(mapStr(v, "type_id", "tid", "vod_class_id"))
	remarks := CleanText(mapStr(v, "vod_remarks", "note", "remarks", "vod_state"))
	actors := CleanText(mapStr(v, "vod_actor", "actor"))
	director := CleanText(mapStr(v, "vod_director", "director"))
	// Drop adult listings, marketing reels and site notices before they can
	// reach any screen. Rows under a category the catalogue itself declares as
	// adult are dropped by id as well, so keyword-free titles cannot slip in.
	if IsSpamItem(title) || IsJunkType(typ) || IsJunkType(remarks) || IsAdultContent(title, typ, remarks, actors, director) || c.isAdultCategoryRef(typeID, typ) {
		return model.MediaItem{}
	}
	pic := resolveRef(mapStr(v, "vod_pic", "pic", "cover", "poster"), base)
	item := model.MediaItem{
		ID:            c.cfg.Key + ":" + vodID,
		Source:        c.cfg.Key,
		SourceName:    c.cfg.Name,
		VodID:         vodID,
		Title:         title,
		OriginalTitle: orig,
		Year:          strings.TrimSpace(mapStr(v, "vod_year", "year")),
		Type:          typ,
		Area:          CleanText(mapStr(v, "vod_area", "area")),
		Lang:          CleanText(mapStr(v, "vod_lang", "lang")),
		Remarks:       remarks,
		Poster:        pic,
		Description:   CleanDescription(stripHTML(mapStr(v, "vod_content", "vod_blurb", "des", "description", "vod_intro"))),
		Score:         mapStr(v, "vod_score", "vod_douban_score", "score"),
		Actors:        actors,
		Director:      director,
		Duration:      cleanDuration(mapStr(v, "vod_duration", "duration", "vod_total")),
		UpdatedAt:     mapStr(v, "vod_time", "last", "vod_pubdate", "addtime"),
		Ref:           originOf(base),
	}
	return item
}

func (c *CMS) parseJSONItems(raw []byte, base string) ([]model.MediaItem, []model.Category, map[string]any, error) {
	m, err := decodeFlexMap(raw)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("解析 JSON 失败: %w", err)
	}
	list := parseListField(m)
	items := make([]model.MediaItem, 0, len(list))
	for _, v := range list {
		if !listPlayPayloadUsable(v, base) {
			continue
		}
		if it := c.itemFromMap(v, base); it.VodID != "" {
			items = append(items, it)
		}
	}
	return items, c.parseClassList(m), m, nil
}

// displayLineName hides internal CMS flags such as "jinyingyun" or "ffm3u8":
// anything without a Chinese character (or spaces) is shown as 线路 N instead.
func displayLineName(name string, idx int) string {
	n := strings.TrimSpace(name)
	if n == "" {
		return ""
	}
	for _, r := range n {
		if unicode.Is(unicode.Han, r) {
			return n
		}
	}
	if len(n) >= 3 && !strings.ContainsAny(n, " ") {
		return fmt.Sprintf("线路 %d", idx+1)
	}
	return n
}

func parsePlayURLs(rawFrom, rawURLs, base string) []model.PlayLine {
	froms := splitMulti(rawFrom, "$$$")
	groups := splitMulti(rawURLs, "$$$")
	lines := make([]model.PlayLine, 0, len(groups))
	seenNames := map[string]int{}
	for gi, group := range groups {
		from := "线路 " + fmt.Sprintf("%d", gi+1)
		if gi < len(froms) {
			from = froms[gi]
		}
		// Skip promo-labelled lines outright; they are pure ad bait.
		if IsJunkLineName(from) {
			continue
		}
		from = displayLineName(from, len(lines))
		if from == "" {
			from = "线路 " + fmt.Sprintf("%d", gi+1)
		}
		// Dedupe duplicate "from" labels for easier switching.
		seenNames[from]++
		if seenNames[from] > 1 {
			from = fmt.Sprintf("%s (%d)", from, seenNames[from])
		}
		eps := make([]model.Episode, 0, 8)
		parts := strings.Split(group, "#")
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			name, link := "", part
			if i := strings.Index(part, "$"); i >= 0 {
				name, link = strings.TrimSpace(part[:i]), strings.TrimSpace(part[i+1:])
			}
			u := httpURL(link, base)
			if u == "" {
				continue
			}
			name = CleanEpisodeName(name, len(eps))
			eps = append(eps, model.Episode{Name: name, URL: u, Index: len(eps)})
		}
		if len(eps) == 0 {
			continue
		}
		lines = append(lines, model.PlayLine{From: from, Episodes: eps})
	}
	return lines
}

// listPlayPayloadUsable reports whether a list row is worth showing. Rows
// that carry an explicit vod_play_url which parses to zero episodes (for
// example from="jinyingyun$$$jinyingm3u8" with url="$$$") are dropped up
// front; rows that omit the field entirely are kept because some CMS only
// fill it in the detail response.
func listPlayPayloadUsable(v map[string]any, base string) bool {
	rawURL := ""
	present := false
	for _, k := range []string{"vod_play_url", "play_url"} {
		if x, ok := v[k]; ok && x != nil {
			present = true
			if s, ok := x.(string); ok {
				rawURL = s
			}
			break
		}
	}
	if !present || strings.TrimSpace(rawURL) == "" {
		return true
	}
	return len(parsePlayURLs(mapStr(v, "vod_play_from", "play_from"), rawURL, base)) > 0
}

func (c *CMS) detailFromMap(v map[string]any, base, id string) *model.Detail {
	// Parse through the normal filtered path first: if the row is adult, junk
	// or spam the whole detail is refused instead of falling back to raw data.
	rawTitle := CleanText(mapStr(v, "vod_name", "name", "title"))
	rawType := CleanText(mapStr(v, "type_name", "vod_class", "type"))
	rawTypeID := strings.TrimSpace(mapStr(v, "type_id", "tid", "vod_class_id"))
	rawRemarks := CleanText(mapStr(v, "vod_remarks", "note", "remarks", "vod_state"))
	rawActors := CleanText(mapStr(v, "vod_actor", "actor"))
	rawDirector := CleanText(mapStr(v, "vod_director", "director"))
	if IsSpamItem(rawTitle) || IsJunkType(rawType) || IsJunkType(rawRemarks) || IsAdultContent(rawTitle, rawType, rawRemarks, rawActors, rawDirector) || c.isAdultCategoryRef(rawTypeID, rawType) {
		return nil
	}
	it := c.itemFromMap(v, base)
	if it.VodID == "" {
		it.ID = c.cfg.Key + ":" + id
		it.VodID = id
		it.Source = c.cfg.Key
		it.SourceName = c.cfg.Name
		it.Title = rawTitle
	}
	lines := parsePlayURLs(mapStr(v, "vod_play_from", "play_from"), mapStr(v, "vod_play_url", "play_url"), base)
	// Some endpoints keep episodes inside a "vod_url" / "url" field.
	if len(lines) == 0 {
		if u := mapStr(v, "vod_url", "url"); u != "" {
			lines = parsePlayURLs("默认线路", u, base)
		}
	}
	d := &model.Detail{MediaItem: it, Lines: lines}
	if len(d.Description) == 0 {
		d.Description = stripHTML(mapStr(v, "vod_blurb", "vod_content", "des"))
	}
	return c.safeDetail(d)
}

// safeDetail is the last gate before a detail leaves the adapter: cached,
// fallback and freshly parsed details all pass through it.
func (c *CMS) safeDetail(d *model.Detail) *model.Detail {
	if d == nil {
		return nil
	}
	if strings.TrimSpace(d.Title) == "" {
		return nil
	}
	if IsSpamItem(d.Title) || IsJunkType(d.Type) || IsJunkType(d.Remarks) ||
		IsAdultContent(d.Title, d.Type, d.Remarks, d.Actors, d.Director) || c.isAdultCategoryRef("", d.Type) {
		return nil
	}
	return d
}

// ---------- XML parsing (MacCMS v10 XML) ----------

type xmlCMS struct {
	Class []struct {
		ID   string `xml:"id,attr"`
		Name string `xml:",chardata"`
	} `xml:"class>ty"`
	List []xmlVideo `xml:"list>video"`
}

type xmlVideo struct {
	ID       string `xml:"id"`
	Name     string `xml:"name"`
	Pic      string `xml:"pic"`
	Type     string `xml:"type"`
	Year     string `xml:"year"`
	Area     string `xml:"area"`
	Lang     string `xml:"lang"`
	Note     string `xml:"note"`
	Actor    string `xml:"actor"`
	Director string `xml:"director"`
	Des      string `xml:"des"`
	Last     string `xml:"last"`
	Score    string `xml:"score"`
	PlayFrom string `xml:"play_from"`
	PlayURL  string `xml:"play_url"`
	Dl       struct {
		Dd []struct {
			Flag  string `xml:"flag,attr"`
			Value string `xml:",chardata"`
		} `xml:"dd"`
	} `xml:"dl"`
}

func (c *CMS) parseXMLItems(raw []byte, base string) ([]model.MediaItem, []model.Category, *xmlCMS, error) {
	var doc xmlCMS
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return nil, nil, nil, fmt.Errorf("解析 XML 失败: %w", err)
	}
	items := make([]model.MediaItem, 0, len(doc.List))
	for _, v := range doc.List {
		name := CleanText(v.Name)
		typ := CleanText(v.Type)
		note := CleanText(v.Note)
		actors := CleanText(v.Actor)
		director := CleanText(v.Director)
		if strings.TrimSpace(v.ID) == "" || name == "" {
			continue
		}
		// Same hygiene as JSON rows: no adult listings, promos or micro-dramas.
		if IsSpamItem(name) || IsJunkType(typ) || IsJunkType(note) || IsAdultContent(name, typ, note, actors, director) || c.isAdultCategoryRef("", typ) {
			continue
		}
		// XML list rows sometimes carry an empty play_url ("$$$"); drop them
		// here so they never surface as a dead-end card.
		if strings.TrimSpace(v.PlayURL) != "" && len(parsePlayURLs(v.PlayFrom, v.PlayURL, base)) == 0 {
			continue
		}
		items = append(items, model.MediaItem{
			ID:          c.cfg.Key + ":" + strings.TrimSpace(v.ID),
			Source:      c.cfg.Key,
			SourceName:  c.cfg.Name,
			VodID:       strings.TrimSpace(v.ID),
			Title:       name,
			Year:        strings.TrimSpace(v.Year),
			Type:        typ,
			Area:        CleanText(v.Area),
			Lang:        CleanText(v.Lang),
			Remarks:     note,
			Poster:      resolveRef(strings.TrimSpace(v.Pic), base),
			Description: CleanDescription(stripHTML(v.Des)),
			Score:       strings.TrimSpace(v.Score),
			Actors:      actors,
			Director:    director,
			UpdatedAt:   strings.TrimSpace(v.Last),
			Ref:         originOf(base),
		})
	}
	rawCats := make([]model.Category, 0, len(doc.Class))
	for _, cl := range doc.Class {
		if strings.TrimSpace(cl.ID) != "" && strings.TrimSpace(cl.Name) != "" {
			rawCats = append(rawCats, model.Category{ID: strings.TrimSpace(cl.ID), Name: CleanText(cl.Name)})
		}
	}
	return items, c.filterCats(rawCats), &doc, nil
}

func (c *CMS) detailFromXML(doc *xmlCMS, base, id string) *model.Detail {
	for _, v := range doc.List {
		if strings.TrimSpace(v.ID) != id && len(doc.List) > 1 {
			continue
		}
		froms := splitMulti(v.PlayFrom, "$$$")
		lines := make([]model.PlayLine, 0, len(v.Dl.Dd))
		if len(v.Dl.Dd) > 0 {
			for i, dd := range v.Dl.Dd {
				from := strings.TrimSpace(dd.Flag)
				if from == "" && i < len(froms) {
					from = froms[i]
				}
				if from == "" {
					from = fmt.Sprintf("线路 %d", i+1)
				}
				parsed := parsePlayURLs(from, dd.Value, base)
				lines = append(lines, parsed...)
			}
		} else if v.PlayURL != "" {
			lines = parsePlayURLs(v.PlayFrom, v.PlayURL, base)
		}
		title := CleanText(v.Name)
		typ := CleanText(v.Type)
		note := CleanText(v.Note)
		actors := CleanText(v.Actor)
		director := CleanText(v.Director)
		if IsSpamItem(title) || IsJunkType(typ) || IsJunkType(note) ||
			IsAdultContent(title, typ, note, actors, director) || c.isAdultCategoryRef("", typ) {
			return nil
		}
		it := model.MediaItem{
			ID: c.cfg.Key + ":" + id, Source: c.cfg.Key, SourceName: c.cfg.Name, VodID: id,
			Title: title, Year: strings.TrimSpace(v.Year), Type: typ,
			Area: CleanText(v.Area), Lang: CleanText(v.Lang), Remarks: note,
			Poster: resolveRef(strings.TrimSpace(v.Pic), base), Description: CleanDescription(stripHTML(v.Des)),
			Score: strings.TrimSpace(v.Score), Actors: actors, Director: director,
			UpdatedAt: strings.TrimSpace(v.Last), Ref: originOf(base),
		}
		return c.safeDetail(&model.Detail{MediaItem: it, Lines: lines})
	}
	return nil
}

// ---------- Adapter methods ----------

func (c *CMS) rememberCats(cats []model.Category) {
	if len(cats) == 0 {
		return
	}
	c.mu.Lock()
	c.cats = cats
	c.catsAt = time.Now()
	c.mu.Unlock()
}

func (c *CMS) knownCats() []model.Category {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if time.Since(c.catsAt) > 10*time.Minute || len(c.cats) == 0 {
		return nil
	}
	out := make([]model.Category, len(c.cats))
	copy(out, c.cats)
	return out
}

func (c *CMS) ensureCats(ctx context.Context) []model.Category {
	if cats := c.knownCats(); len(cats) > 0 {
		return cats
	}
	c.catMu.Lock()
	if c.catsLoading != nil {
		ch := c.catsLoading
		c.catMu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil
		}
		return c.knownCats()
	}
	ch := make(chan struct{})
	c.catsLoading = ch
	c.catMu.Unlock()
	defer func() {
		c.catMu.Lock()
		if c.catsLoading == ch {
			c.catsLoading = nil
		}
		c.catMu.Unlock()
		close(ch)
	}()
	ctx2, cancel := withTimeout(ctx, 6*time.Second)
	defer cancel()
	raw, _, base, err := c.get(ctx2, map[string]string{"ac": "list"})
	if err != nil {
		return nil
	}
	if detectFormat(c.format, raw) == "xml" {
		_, cats, _, err := c.parseXMLItems(raw, base)
		if err == nil && len(cats) > 0 {
			c.rememberCats(cats)
			return cats
		}
	} else {
		_, cats, _, err := c.parseJSONItems(raw, base)
		if err == nil && len(cats) > 0 {
			c.rememberCats(cats)
			return cats
		}
	}
	return nil
}

func (c *CMS) Home(ctx context.Context) ([]model.Section, error) {
	ctx, cancel := withTimeout(ctx, 7*time.Second)
	defer cancel()
	raw, _, base, err := c.get(ctx, map[string]string{"ac": "videolist", "pg": "1"})
	if err != nil {
		return nil, err
	}
	var items []model.MediaItem
	var cats []model.Category
	switch detectFormat(c.format, raw) {
	case "xml":
		var doc *xmlCMS
		items, cats, doc, err = c.parseXMLItems(raw, base)
		_ = doc
	default:
		items, cats, _, err = c.parseJSONItems(raw, base)
	}
	if err != nil {
		return nil, err
	}
	c.rememberCats(cats)
	items = dedupeItems(items)
	if len(items) == 0 {
		return nil, errors.New("源未返回任何内容")
	}
	// Cards without artwork look broken; prefer the ones with a poster when
	// there are enough of them.
	withPic := make([]model.MediaItem, 0, len(items))
	for _, it := range items {
		if it.Poster != "" {
			withPic = append(withPic, it)
		}
	}
	if len(withPic) >= 6 {
		items = withPic
	}
	title := "最新上架"
	if c.cfg.Name != "" {
		title = c.cfg.Name + " · 最新上架"
	}
	return []model.Section{{
		ID: c.cfg.Key + ":latest", Title: title, Subtitle: "最近上新的 " + itoaSimple(min(len(items), 12)) + " 部", Source: c.cfg.Key,
		SourceName: c.cfg.Name, Items: limitItems(items, 12),
	}}, nil
}

func (c *CMS) Browse(ctx context.Context, category, page string) (model.BrowseResult, error) {
	ctx, cancel := withTimeout(ctx, 8*time.Second)
	defer cancel()
	if page == "" {
		page = "1"
	}
	// Never spend the browse budget on the class list: use the cached one and
	// refresh it in the background. Waiting on ac=list here pushed the real
	// content request past the 2.6 s collection window on a cold start, which
	// is what left the first 看番 / Discover page nearly empty.
	cats := c.knownCats()
	if len(cats) == 0 {
		go func() {
			bctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			c.ensureCats(bctx)
		}()
	}
	if c.isAdultCatID(category) {
		return model.BrowseResult{}, errors.New("该分类已被安全过滤")
	}
	params := map[string]string{"ac": "videolist", "pg": page}
	if category != "" && category != "latest" {
		params["t"] = category
	}
	raw, _, base, err := c.get(ctx, params)
	if err != nil {
		return model.BrowseResult{}, err
	}
	var items []model.MediaItem
	var gotCats []model.Category
	if detectFormat(c.format, raw) == "xml" {
		var doc *xmlCMS
		items, gotCats, doc, err = c.parseXMLItems(raw, base)
		// XML list may only contain IDs; fetch details if fields are empty.
		if err == nil && doc != nil && len(doc.List) > 0 && strings.TrimSpace(doc.List[0].Name) == "" {
			items = nil
		}
	} else {
		items, gotCats, _, err = c.parseJSONItems(raw, base)
	}
	if err != nil {
		return model.BrowseResult{}, err
	}
	if len(gotCats) > 0 {
		c.rememberCats(gotCats)
		cats = gotCats
	}
	if len(items) == 0 {
		// XML list endpoints sometimes return only ids: resolve the first 12 via detail.
		if detectFormat(c.format, raw) == "xml" {
			var doc xmlCMS
			if xml.Unmarshal(raw, &doc) == nil {
				for i, v := range doc.List {
					if i >= 12 {
						break
					}
					d, derr := c.Detail(ctx, strings.TrimSpace(v.ID))
					if derr == nil && d != nil {
						items = append(items, d.MediaItem)
					}
				}
			}
		}
	}
	items = dedupeItems(items)
	title := "全部内容"
	for _, ct := range cats {
		if ct.ID == category {
			title = ct.Name
			break
		}
	}
	if category == "" || category == "latest" {
		title = "最新更新"
	}
	p, _ := parseIntSafe(page)
	return model.BrowseResult{
		Source: c.cfg.Key, SourceName: c.cfg.Name, Categories: cats, Title: title, Page: page,
		Items: items, HasMore: len(items) >= 12 && p < 200,
	}, nil
}

func parseIntSafe(s string) (int, error) {
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if r < '0' || r > '9' {
			return 0, errors.New("not a number")
		}
		n = n*10 + int(r-'0')
	}
	return n, nil
}

// searchPage fetches one results page for q.
func (c *CMS) searchPage(ctx context.Context, q string, page int, budget time.Duration) ([]model.MediaItem, error) {
	pctx, cancel := withTimeout(ctx, budget)
	defer cancel()
	params := map[string]string{"ac": "videolist", "wd": q}
	if page > 1 {
		params["pg"] = strconv.Itoa(page)
	}
	raw, _, base, err := c.get(pctx, params)
	if err != nil {
		return nil, err
	}
	var items []model.MediaItem
	var cats []model.Category
	if detectFormat(c.format, raw) == "xml" {
		items, cats, _, err = c.parseXMLItems(raw, base)
	} else {
		items, cats, _, err = c.parseJSONItems(raw, base)
	}
	if err != nil {
		return nil, err
	}
	c.rememberCats(cats)
	return dedupeItems(items), nil
}

// Search returns the first page of matches. State after a sync search.
func (c *CMS) Search(ctx context.Context, q string) ([]model.MediaItem, error) {
	items, err := c.searchPage(ctx, q, 1, 7*time.Second)
	if err != nil {
		return nil, err
	}
	return limitItems(items, 36), nil
}

// SearchAuditStats describes one raw search page and how much of it survived
// content hygiene. Source probing uses it to reject adult/junk catalogues.
type SearchAuditStats struct {
	Raw   int
	Kept  int
	Adult int // rows that were dropped as adult content
}

// rawRowAdult mirrors the adult check applied to parsed rows.
func rawRowAdult(v map[string]any) bool {
	title := CleanText(mapStr(v, "vod_name", "name", "title"))
	typ := CleanText(mapStr(v, "type_name", "vod_class", "type"))
	remarks := CleanText(mapStr(v, "vod_remarks", "note", "remarks", "vod_state"))
	actors := CleanText(mapStr(v, "vod_actor", "actor"))
	director := CleanText(mapStr(v, "vod_director", "director"))
	return IsAdultContent(title, typ, remarks, actors, director)
}

// SearchAudit fetches page 1 for q and reports raw/adult/kept row counts so
// probes can spot catalogues that are mostly adult filler.
func (c *CMS) SearchAudit(ctx context.Context, q string) ([]model.MediaItem, SearchAuditStats, error) {
	pctx, cancel := withTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, _, base, err := c.get(pctx, map[string]string{"ac": "videolist", "wd": q, "pg": "1"})
	if err != nil {
		return nil, SearchAuditStats{}, err
	}
	var items []model.MediaItem
	var cats []model.Category
	total, adult := 0, 0
	if detectFormat(c.format, raw) == "xml" {
		var doc *xmlCMS
		items, cats, doc, err = c.parseXMLItems(raw, base)
		if err != nil {
			return nil, SearchAuditStats{}, err
		}
		if doc != nil {
			total = len(doc.List)
			for _, v := range doc.List {
				if IsAdultContent(CleanText(v.Name), CleanText(v.Type), CleanText(v.Note), CleanText(v.Actor), CleanText(v.Director)) {
					adult++
				}
			}
		}
	} else {
		m, derr := decodeFlexMap(raw)
		if derr != nil {
			return nil, SearchAuditStats{}, fmt.Errorf("解析 JSON 失败: %w", derr)
		}
		list := parseListField(m)
		total = len(list)
		items = make([]model.MediaItem, 0, len(list))
		for _, v := range list {
			if rawRowAdult(v) {
				adult++
			}
			if !listPlayPayloadUsable(v, base) {
				continue
			}
			if it := c.itemFromMap(v, base); it.VodID != "" {
				items = append(items, it)
			}
		}
		cats = c.parseClassList(m)
	}
	c.rememberCats(cats)
	items = dedupeItems(items)
	return items, SearchAuditStats{Raw: total, Kept: len(items), Adult: adult}, nil
}

// SearchMore queries further result pages in parallel. Catalogues sort search
// hits by upload time, so a well-known show sits on page 2-4 behind dozens of
// similarly named micro-dramas; scanning those pages is what makes the real
// show show up in results.
func (c *CMS) SearchMore(ctx context.Context, q string, fromPage, toPage int) ([]model.MediaItem, error) {
	if fromPage < 2 {
		fromPage = 2
	}
	if toPage < fromPage {
		return nil, nil
	}
	if toPage > 6 {
		toPage = 6
	}
	n := toPage - fromPage + 1
	type pageRes struct {
		items []model.MediaItem
		err   error
	}
	res := make([]pageRes, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			items, err := c.searchPage(ctx, q, fromPage+i, 3*time.Second)
			res[i] = pageRes{items: items, err: err}
		}(i)
	}
	wg.Wait()
	var all []model.MediaItem
	var firstErr error
	okCount := 0
	for _, r := range res {
		if r.err != nil {
			if firstErr == nil {
				firstErr = r.err
			}
			continue
		}
		okCount++
		all = append(all, r.items...)
	}
	if okCount == 0 && firstErr != nil {
		return nil, firstErr
	}
	return limitItems(dedupeItems(all), 90), nil
}

func (c *CMS) Detail(ctx context.Context, id string) (*model.Detail, error) {
	ctx, cancel := withTimeout(ctx, 8*time.Second)
	defer cancel()
	id = strings.TrimPrefix(id, c.cfg.Key+":")

	// Standard CMS endpoints support ac=detail; fall back to ac=videolist.
	endpoints := []map[string]string{
		{"ac": "detail", "ids": id},
		{"ac": "videolist", "ids": id},
	}
	var lastErr error
	for _, params := range endpoints {
		raw, _, base, err := c.get(ctx, params)
		if err != nil {
			lastErr = err
			continue
		}
		items, cats, m, err := c.parseJSONItems(raw, base)
		if err != nil || (len(items) == 0 && m == nil) {
			// Try XML.
			if doc, xerr := func() (*xmlCMS, error) {
				var d xmlCMS
				xe := xml.Unmarshal(raw, &d)
				return &d, xe
			}(); xerr == nil && len(doc.List) > 0 {
				c.rememberCats(cats)
				if d := c.detailFromXML(doc, base, id); d != nil {
					return d, nil
				}
				lastErr = errors.New("该内容已被安全过滤")
				continue
			}
			lastErr = err
			if lastErr == nil {
				lastErr = errors.New("详情接口未返回数据")
			}
			continue
		}
		// JSON detail.
		if list := parseListField(m); len(list) > 0 {
			// Prefer the matching id when multiple results come back.
			chosen := list[0]
			for _, lv := range list {
				if mapStr(lv, "vod_id", "id") == id {
					chosen = lv
					break
				}
			}
			d := c.detailFromMap(chosen, base, id)
			if d == nil {
				lastErr = errors.New("该内容已被安全过滤")
				continue
			}
			// Some CMS detail payloads omit episodes and only expose them via list.
			if len(d.Lines) == 0 {
				for _, it := range items {
					if it.VodID == id {
						break
					}
				}
			}
			return d, nil
		}
		// XML detail (some sites answer ac=detail with XML even when format=auto).
		var xdoc xmlCMS
		if xerr := xml.Unmarshal(raw, &xdoc); xerr == nil && len(xdoc.List) > 0 {
			if d := c.detailFromXML(&xdoc, base, id); d != nil {
				return d, nil
			}
			lastErr = errors.New("该内容已被安全过滤")
			continue
		}
		lastErr = errors.New("详情数据为空")
	}
	if lastErr == nil {
		lastErr = errors.New("无法获取详情")
	}
	return nil, lastErr
}

// CatalogAudit summarises what a catalogue advertises on its own pages: how
// many adult/explicit categories it declares, plus adult and ad-heavy rows in
// its latest uploads. Source sync uses it to decline dirty catalogues even
// when a search for a mainstream show happens to return clean rows.
type CatalogAudit struct {
	OK        bool
	Raw       int
	Adult     int
	Ads       int
	AdultCats []string
}

func parseRawClasses(raw []byte, format string) []model.Category {
	if format == "xml" {
		var doc struct {
			Class []struct {
				ID   string `xml:"id,attr"`
				Name string `xml:",chardata"`
			} `xml:"class>ty"`
		}
		if xml.Unmarshal(raw, &doc) == nil {
			out := make([]model.Category, 0, len(doc.Class))
			for _, cl := range doc.Class {
				id := strings.TrimSpace(cl.ID)
				name := CleanText(cl.Name)
				if id != "" && name != "" {
					out = append(out, model.Category{ID: id, Name: name})
				}
			}
			return out
		}
	}
	m, err := decodeFlexMap(raw)
	if err != nil {
		return nil
	}
	arr := sliceOfMaps(m["class"])
	if len(arr) == 0 {
		if data, ok := m["data"].(map[string]any); ok {
			arr = sliceOfMaps(data["class"])
		}
	}
	out := make([]model.Category, 0, len(arr))
	for _, c0 := range arr {
		id := mapStr(c0, "tid", "type_id", "id")
		name := CleanText(mapStr(c0, "name", "type_name"))
		if id != "" && name != "" {
			out = append(out, model.Category{ID: id, Name: name})
		}
	}
	return out
}

// adLikeRaw reports whether raw (uncleaned) fields carry promo noise.
func adLikeRaw(title, remarks, desc string) bool {
	blob := title + " " + remarks + " " + desc
	if adJunkRe.MatchString(blob) {
		return true
	}
	for _, kw := range []string{"请勿相信", "最新地址", "永久地址", "发布页", "免费看片", "看片神器", "加群", "公众号", "QQ群", "扫码", "下载APP"} {
		if strings.Contains(blob, kw) {
			return true
		}
	}
	return false
}

func (c *CMS) countRawAudit(raw []byte, base string, out *CatalogAudit) {
	adultType := func(typ, typeID string) bool {
		return c.isAdultCategoryRef(typeID, typ)
	}
	if detectFormat(c.format, raw) == "xml" {
		var doc xmlCMS
		if xml.Unmarshal(raw, &doc) != nil {
			return
		}
		for _, v := range doc.List {
			t := CleanText(v.Name)
			if t == "" {
				continue
			}
			out.Raw++
			typ, note := CleanText(v.Type), CleanText(v.Note)
			if IsAdultContent(t, typ, note, CleanText(v.Actor), CleanText(v.Director)) || adultType(typ, "") {
				out.Adult++
			}
			if adLikeRaw(v.Name, v.Note, v.Des) {
				out.Ads++
			}
		}
		return
	}
	m, err := decodeFlexMap(raw)
	if err != nil {
		return
	}
	for _, v := range parseListField(m) {
		t := CleanText(mapStr(v, "vod_name", "name", "title"))
		if t == "" {
			continue
		}
		out.Raw++
		typ := CleanText(mapStr(v, "type_name", "vod_class", "type"))
		typeID := strings.TrimSpace(mapStr(v, "type_id", "tid", "vod_class_id"))
		note := CleanText(mapStr(v, "vod_remarks", "note", "remarks", "vod_state"))
		if IsAdultContent(t, typ, note, CleanText(mapStr(v, "vod_actor", "actor")), CleanText(mapStr(v, "vod_director", "director"))) || adultType(typ, typeID) {
			out.Adult++
		}
		if adLikeRaw(mapStr(v, "vod_name", "name", "title"), mapStr(v, "vod_remarks", "note", "remarks"), mapStr(v, "vod_content", "vod_blurb", "des", "description")) {
			out.Ads++
		}
	}
	_ = base
}

// AuditCatalog inspects the catalogue's own class list and latest uploads.
func (c *CMS) AuditCatalog(ctx context.Context) CatalogAudit {
	var out CatalogAudit
	lctx, lcancel := context.WithTimeout(ctx, 5*time.Second)
	defer lcancel()
	if raw, _, _, err := c.get(lctx, map[string]string{"ac": "list"}); err == nil {
		out.OK = true
		seen := map[string]bool{}
		for _, ct := range parseRawClasses(raw, detectFormat(c.format, raw)) {
			if IsExplicitAdultCategory(ct.Name) {
				c.markAdultCategory(ct.ID, ct.Name)
				if !seen[ct.Name] {
					seen[ct.Name] = true
					out.AdultCats = append(out.AdultCats, ct.Name)
				}
			}
		}
	}
	vctx, vcancel := context.WithTimeout(ctx, 5*time.Second)
	defer vcancel()
	if raw, _, base, err := c.get(vctx, map[string]string{"ac": "videolist", "pg": "1"}); err == nil {
		out.OK = true
		c.countRawAudit(raw, base, &out)
	}
	return out
}

// TestConnectivity runs a cheap list request and returns measured latency.
func TestConnectivity(ctx context.Context, client *http.Client, api, format string, headers map[string]string) (int64, string, error) {
	cfg := model.SourceConfig{Key: "test", Name: "test", Kind: "cms", API: api, Format: format, Headers: headers, Enabled: true, Searchable: true}
	c := NewCMS(cfg, client)
	start := time.Now()
	ctx, cancel := withTimeout(ctx, 8*time.Second)
	defer cancel()
	raw, _, base, err := c.get(ctx, map[string]string{"ac": "videolist", "pg": "1"})
	if err != nil {
		return time.Since(start).Milliseconds(), "连接失败", err
	}
	n := 0
	if detectFormat(format, raw) == "xml" {
		items, _, _, perr := c.parseXMLItems(raw, base)
		if perr != nil {
			return time.Since(start).Milliseconds(), "XML 解析失败", perr
		}
		n = len(items)
	} else {
		items, _, _, perr := c.parseJSONItems(raw, base)
		if perr != nil {
			return time.Since(start).Milliseconds(), "JSON 解析失败", perr
		}
		n = len(items)
	}
	if n == 0 {
		return time.Since(start).Milliseconds(), "未返回内容", errors.New("源可访问但没有返回影片，可能不是 Apple CMS 接口")
	}
	lat := time.Since(start).Milliseconds()
	if lat > 2500 {
		return lat, fmt.Sprintf("可用 · 较慢 · %d 条", n), nil
	}
	return lat, fmt.Sprintf("可用 · %d 条", n), nil
}

// normalizeAPI cleans user input: trims spaces, adds scheme when missing.
func normalizeAPI(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Fragment = ""
	return u.String()
}

func itoaSimple(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// cleanDuration drops placeholder durations such as "0" or a lone digit.
func cleanDuration(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || s == "0" || len([]rune(s)) < 2 {
		return ""
	}
	return s
}
