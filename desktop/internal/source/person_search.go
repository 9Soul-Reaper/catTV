package source

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"mujian/internal/model"
)

// genreWords are title/genre words that should never trigger person-probing.
var genreWords = map[string]bool{
	"电影": true, "电视剧": true, "动漫": true, "综艺": true, "纪录片": true,
	"短剧": true, "动画": true, "国产": true, "国产剧": true, "欧美": true,
	"欧美剧": true, "日本": true, "韩国": true, "港剧": true, "台剧": true,
	"美剧": true, "韩剧": true, "日剧": true, "英剧": true, "泰剧": true,
	"动作": true, "喜剧": true, "爱情": true, "科幻": true, "悬疑": true,
	"犯罪": true, "恐怖": true, "战争": true, "奇幻": true, "剧情": true,
	"更新": true, "完结": true, "全集": true, "高清": true, "蓝光": true,
	"最新": true, "免费": true, "在线": true,
}

// looksLikePersonQuery reports whether q could plausibly be a person's name
// (2-6 Han characters, optionally with a middle dot, or a Latin full name).
func looksLikePersonQuery(q string) bool {
	q = strings.TrimSpace(q)
	if q == "" {
		return false
	}
	r := []rune(q)
	if len(r) < 2 || len(r) > 20 {
		return false
	}
	if genreWords[q] {
		return false
	}
	han, latin, extra := 0, 0, 0
	for _, c := range r {
		switch {
		case unicode.Is(unicode.Han, c):
			han++
		case unicode.IsLetter(c):
			latin++
		case unicode.IsDigit(c):
			return false
		case c == ' ' || c == '·' || c == '.' || c == '\'' || c == '-':
			extra++
		default:
			return false
		}
	}
	if han >= 2 && han <= 12 && latin == 0 {
		return true
	}
	if han == 0 && latin >= 3 && extra >= 1 {
		return true
	}
	return false
}

// healthyCMS returns up to max reachable CMS sources ordered by known latency.
func (m *Manager) healthyCMS(max int) []*entry {
	m.mu.RLock()
	entries := append([]*entry(nil), m.entries...)
	m.mu.RUnlock()
	type cand struct {
		e   *entry
		lat int64
	}
	list := make([]cand, 0, len(entries))
	for _, e := range entries {
		if !e.cfg.Enabled || !e.cfg.Searchable || e.isDown() {
			continue
		}
		if !strings.EqualFold(e.cfg.Kind, "cms") {
			continue
		}
		st := e.getStatus()
		lat := st.LatencyMs
		if lat <= 0 || st.State == "idle" {
			lat = 4000
		}
		if st.State == "error" || st.State == "down" {
			lat = 8000
		}
		list = append(list, cand{e, lat})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].lat < list[j].lat })
	if max > 0 && len(list) > max {
		list = list[:max]
	}
	out := make([]*entry, 0, len(list))
	for _, c := range list {
		out = append(out, c.e)
	}
	return out
}

func personIn(raw, name string) bool {
	want := normPerson(name)
	if want == "" {
		return false
	}
	for _, n := range splitPeople(raw) {
		if normPerson(n) == want {
			return true
		}
	}
	return false
}

func dedupeByTitle(items []model.MediaItem, limit int) []model.MediaItem {
	out := make([]model.MediaItem, 0, len(items))
	seen := map[string]bool{}
	// Count source coverage so best-covered titles come first. Editions of
	// the same film (国语版/粤语版) collapse into one canonical entry.
	cov := map[string]int{}
	for _, it := range items {
		cov[canonTitleKey(it.Title)]++
	}
	sorted := append([]model.MediaItem(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool {
		ci, cj := canonTitleKey(sorted[i].Title), canonTitleKey(sorted[j].Title)
		if cov[ci] != cov[cj] {
			return cov[ci] > cov[cj]
		}
		yi, yj := atoiYear(sorted[i].Year), atoiYear(sorted[j].Year)
		if yi != yj {
			return yi > yj
		}
		return qualityOf(sorted[i]) > qualityOf(sorted[j])
	})
	for _, it := range sorted {
		if !safeMediaItem(it) || it.Title == "" || isCommentaryTitle(it.Title) {
			continue
		}
		k := canonTitleKey(it.Title)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, it)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func personEvent(items []model.MediaItem, phase string, lat int64) model.SearchSourceResult {
	return model.SearchSourceResult{
		Type: "result", Phase: phase, Source: "person", SourceNm: "演员作品",
		Items: items, LatencyMs: lat,
	}
}

// pickProbeWords filters douban suggestion words down to plausible titles of
// this person (never the name itself, never a similar person's name that
// contains the query, e.g. "吴京安" for "吴京").
func pickProbeWords(q string, words []string, max int) []string {
	q = strings.TrimSpace(q)
	nq := normPerson(q)
	out := make([]string, 0, max)
	seen := map[string]bool{}
	for _, w := range words {
		w = strings.TrimSpace(w)
		r := []rune(w)
		if len(r) < 2 || len(r) > 24 {
			continue
		}
		nw := normPerson(w)
		if nw == "" || nw == nq || seen[nw] || genreWords[w] {
			continue
		}
		if strings.Contains(nw, nq) {
			continue
		}
		seen[nw] = true
		out = append(out, w)
		if len(out) >= max {
			break
		}
	}
	return out
}

// probePersonTitles searches healthy sources for the probe titles and keeps
// only rows whose cast credits the queried person (or whose title exactly
// matches the probe when the catalogue does not expose cast data).
func (m *Manager) probePersonTitles(ctx context.Context, q string, words []string) []model.MediaItem {
	srcs := m.healthyCMS(3)
	if len(srcs) == 0 || len(words) == 0 {
		return nil
	}
	type row struct {
		it    model.MediaItem
		exact bool
		actor bool
	}
	ch := make(chan row, 96)
	var wg sync.WaitGroup
	for _, e := range srcs {
		for _, w := range words {
			wg.Add(1)
			go func(e *entry, w string) {
				defer wg.Done()
				cctx, cancel := context.WithTimeout(ctx, 2400*time.Millisecond)
				defer cancel()
				items, err := e.adapter.Search(cctx, w)
				if err != nil {
					return
				}
				nw := normTitle(w)
				for _, it := range items {
					if !safeMediaItem(it) || it.Title == "" || isCommentaryTitle(it.Title) {
						continue
					}
					nt := normTitle(it.Title)
					exact := nt == nw
					near := exact || (len([]rune(nw)) >= 2 && strings.Contains(nt, nw))
					if !near {
						continue
					}
					isActor := personIn(it.Actors, q) || personIn(it.Director, q)
					if !isActor && !exact {
						continue
					}
					select {
					case ch <- row{it: it, exact: exact, actor: isActor}:
					case <-ctx.Done():
						return
					}
				}
			}(e, w)
		}
	}
	go func() { wg.Wait(); close(ch) }()
	var strong, weak []model.MediaItem
	for r := range ch {
		if r.actor {
			strong = append(strong, r.it)
		} else {
			weak = append(weak, r.it)
		}
	}
	// Even when the search window cut probing short, keep what already
	// arrived: a partial filmography beats none.
	if len(strong) > 0 {
		return dedupeByTitle(strong, 24)
	}
	return dedupeByTitle(weak, 12)
}

// enrichPersonTitles tops up the titles already known for a person by asking
// a few fast sources whether they carry those exact titles on other mirrors.
func (m *Manager) enrichPersonTitles(ctx context.Context, q string, titles []string, send func(model.SearchSourceResult) bool) {
	srcs := m.healthyCMS(3)
	if len(srcs) == 0 || len(titles) == 0 {
		return
	}
	var mu sync.Mutex
	seen := map[string]bool{}
	var found []model.MediaItem
	var wg sync.WaitGroup
	for _, e := range srcs {
		for _, t := range titles {
			wg.Add(1)
			go func(e *entry, t string) {
				defer wg.Done()
				cctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
				defer cancel()
				items, err := e.adapter.Search(cctx, t)
				if err != nil {
					return
				}
				want := titleKey(t)
				var local []model.MediaItem
				for _, it := range items {
					if !safeMediaItem(it) || isCommentaryTitle(it.Title) {
						continue
					}
					if titleKey(it.Title) != want {
						continue
					}
					if it.Actors != "" && !personIn(it.Actors, q) && it.Director != "" && !personIn(it.Director, q) {
						continue
					}
					local = append(local, it)
				}
				if len(local) == 0 {
					return
				}
				mu.Lock()
				for _, it := range local {
					k := it.Source + "|" + it.VodID
					if seen[k] {
						continue
					}
					seen[k] = true
					found = append(found, it)
				}
				mu.Unlock()
			}(e, t)
		}
	}
	wg.Wait()
	if len(found) == 0 {
		return
	}
	send(personEvent(limitItems(found, 24), "more", 0))
}

// discoverWorks finds titles for a person when the local index is empty or
// sparse. Probe words come from the Baidu Baike abstract (《…》 mentions),
// then douban suggestion words, then the raw name as a last resort. Any
// discovered rows are folded into the people index for the next search.
func (m *Manager) discoverWorks(ctx context.Context, q string, maxWords int) []model.MediaItem {
	if m == nil || m.people == nil {
		return nil
	}
	if maxWords <= 0 {
		maxWords = 6
	}
	nq := normPerson(q)
	seen := map[string]bool{}
	words := make([]string, 0, maxWords)
	add := func(list []string) {
		for _, w := range list {
			w = strings.TrimSpace(w)
			nw := normPerson(w)
			if w == "" || nw == "" || nw == nq || seen[nw] {
				continue
			}
			r := []rune(w)
			if len(r) < 2 || len(r) > 24 || genreWords[w] {
				continue
			}
			seen[nw] = true
			words = append(words, w)
			if len(words) >= maxWords {
				return
			}
		}
	}
	if m.douban != nil {
		bctx, bcancel := context.WithTimeout(ctx, 2400*time.Millisecond)
		bw, berr := m.douban.BaikeWorks(bctx, q)
		bcancel()
		if berr == nil {
			add(bw)
		}
		if len(words) == 0 {
			// Douban is throttled often and needs the curl fallback; only ask
			// it when Baike had no title hints so probing keeps most of the
			// window for real sources.
			wctx, wcancel := context.WithTimeout(ctx, 900*time.Millisecond)
			dw, werr := m.douban.Words(wctx, q)
			wcancel()
			if werr == nil {
				add(pickProbeWords(q, dw, maxWords-len(words)))
			}
		}
	}
	if len(words) == 0 {
		words = []string{q}
	}
	found := m.probePersonTitles(ctx, q, words)
	if len(found) == 0 {
		return nil
	}
	m.people.Remember(found)
	return found
}

// personSearchBranch runs alongside the normal title search. It emits
// "source=person" rows in two cases:
//  1. the query exactly matches a known person in the local index — known
//     titles are returned immediately (0 ms), sparse indexes are expanded
//     with an updated person-more event, and mirrors are topped up;
//  2. the query looks like a name and the title search found nothing within
//     900 ms — probe titles from Baike/douban are searched on fast sources.
func (m *Manager) personSearchBranch(ctx context.Context, q string, titleHit func() bool, send func(model.SearchSourceResult) bool) {
	if m == nil || m.people == nil {
		return
	}
	start := time.Now()
	if works := m.people.Works(q); len(works) > 0 {
		clean := dedupeByTitle(works, 24)
		if len(clean) > 0 {
			if !send(personEvent(clean, "person", time.Since(start).Milliseconds())) {
				return
			}
		}
		if len(clean) >= 4 {
			titles := make([]string, 0, 2)
			for _, it := range clean {
				t := strings.TrimSpace(it.Title)
				if t == "" {
					continue
				}
				dup := false
				for _, x := range titles {
					if titleKey(x) == titleKey(t) {
						dup = true
					}
				}
				if dup {
					continue
				}
				titles = append(titles, t)
				if len(titles) >= 2 {
					break
				}
			}
			m.enrichPersonTitles(ctx, q, titles, send)
			return
		}
		// Sparse index (e.g. only one title seen so far): probe for more.
		found := m.discoverWorks(ctx, q, 6)
		if len(found) == 0 {
			return
		}
		have := map[string]bool{}
		for _, it := range clean {
			have[titleKey(it.Title)] = true
		}
		fresh := make([]model.MediaItem, 0, len(found))
		for _, it := range found {
			if !have[titleKey(it.Title)] {
				fresh = append(fresh, it)
			}
		}
		if len(fresh) > 0 {
			send(personEvent(limitItems(fresh, 24), "person-more", time.Since(start).Milliseconds()))
		}
		return
	}
	if !looksLikePersonQuery(q) {
		return
	}
	timer := time.NewTimer(900 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}
	if titleHit != nil && titleHit() {
		return
	}
	found := m.discoverWorks(ctx, q, 6)
	if len(found) == 0 {
		return
	}
	send(personEvent(limitItems(found, 24), "person", time.Since(start).Milliseconds()))
}
