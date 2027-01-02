package source

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"mujian/internal/model"
)

// RelatedItem is one recommendation with a human-readable reason so the UI
// can show why it is here ("同主演 · 吴京", "同系列", "同类型 · 同年" ...).
type RelatedItem struct {
	Item   model.MediaItem `json:"item"`
	Reason string          `json:"reason"`
	Score  int             `json:"score"`
}

const relatedMinScore = 18

// Related recommends titles for a detail page using the local aggregate pool
// and the people index only — no extra network round-trip, so the section
// settles instantly and never blocks the detail view.
func (m *Manager) Related(ctx context.Context, key, id string) ([]RelatedItem, error) {
	if strings.TrimSpace(key) == "" || strings.TrimSpace(id) == "" {
		return nil, errors.New("缺少片源或影片 id")
	}
	d, err := m.Detail(ctx, key, id)
	if err != nil || d == nil {
		return nil, err
	}
	return m.RelatedFor(d, 12), nil
}

// isCommentaryTitle drops recap/commentary uploads ("XX[电影解说]"), which
// share title prefixes and cast metadata with the real film but are not
// what a viewer wants recommended next.
func isCommentaryTitle(title string) bool {
	t := strings.ToLower(strings.TrimSpace(title))
	if t == "" {
		return false
	}
	for _, k := range []string{"电影解说", "影视解说", "电视剧解说", "剧情解说", "解说", "影评"} {
		if strings.Contains(t, k) {
			return true
		}
	}
	return false
}

var bracketTitleRe = regexp.MustCompile(`[（(\[【][^）)\]】]*[）)\]】]`)

// canonTitleKey collapses language/edition variants of one film into a single
// key ("狼牙（国语版）", "狼牙（粤语版）", "狼牙 粤语版" → "狼牙") so a
// recommendation list never repeats the same movie three times.
func canonTitleKey(title string) string {
	t := bracketTitleRe.ReplaceAllString(title, "")
	base := normTitle(t)
	suffixes := []string{"普通话版", "国语版", "粤语版", "原声版", "中文字幕", "国语", "粤语", "原声", "中字", "高清", "超清", "蓝光", "hd", "bd", "tc"}
	changed := true
	for changed {
		changed = false
		for _, suf := range suffixes {
			if strings.HasSuffix(base, suf) && len([]rune(base)) > len([]rune(suf))+1 {
				base = strings.TrimSuffix(base, suf)
				changed = true
			}
		}
	}
	if base == "" {
		return normTitle(title)
	}
	return base
}

func posterRank(it model.MediaItem) int {
	p := strings.TrimSpace(it.Poster)
	if p == "" || strings.HasPrefix(strings.ToLower(p), "data:") {
		return 0
	}
	return 1
}

// RelatedFor ranks candidate titles for a known detail document.
func (m *Manager) RelatedFor(d *model.Detail, limit int) []RelatedItem {
	if d == nil || strings.TrimSpace(d.Title) == "" {
		return nil
	}
	if limit <= 0 {
		limit = 12
	}
	selfTitle := canonTitleKey(d.Title)
	pool, _ := m.aggSnapshot()
	seenCand := map[string]bool{}
	cands := make([]model.MediaItem, 0, len(pool)+32)
	addCand := func(it model.MediaItem) {
		tk := canonTitleKey(it.Title)
		if tk == "" || tk == selfTitle || it.VodID == "" || isCommentaryTitle(it.Title) {
			return
		}
		k := it.Source + "|" + it.VodID + "|" + tk
		if seenCand[k] {
			return
		}
		seenCand[k] = true
		cands = append(cands, it)
	}
	for _, it := range pool {
		addCand(it)
	}
	if m.people != nil {
		for _, name := range append(splitPeople(d.Actors), splitPeople(d.Director)...) {
			for _, it := range m.people.Works(name) {
				addCand(it)
			}
		}
	}
	type scored struct {
		item   model.MediaItem
		reason string
		score  int
	}
	best := map[string]scored{}
	for _, it := range cands {
		score, reason := scoreRelated(d, it)
		if score < relatedMinScore {
			continue
		}
		tk := canonTitleKey(it.Title)
		prev, ok := best[tk]
		better := !ok || score > prev.score
		if !better && score == prev.score {
			if posterRank(it) != posterRank(prev.item) {
				better = posterRank(it) > posterRank(prev.item)
			} else if qualityOf(it) != qualityOf(prev.item) {
				better = qualityOf(it) > qualityOf(prev.item)
			}
		}
		if better {
			best[tk] = scored{item: it, reason: reason, score: score}
		}
	}
	out := make([]scored, 0, len(best))
	for _, s := range best {
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		yi, yj := atoiYear(out[i].item.Year), atoiYear(out[j].item.Year)
		if yi != yj {
			return yi > yj
		}
		qi, qj := qualityOf(out[i].item), qualityOf(out[j].item)
		if qi != qj {
			return qi > qj
		}
		return out[i].item.Title < out[j].item.Title
	})
	if len(out) > limit {
		out = out[:limit]
	}
	res := make([]RelatedItem, 0, len(out))
	for _, s := range out {
		res = append(res, RelatedItem{Item: s.item, Reason: s.reason, Score: s.score})
	}
	return res
}

func personSet(raw string) (map[string]string, []string) {
	names := splitPeople(raw)
	set := make(map[string]string, len(names))
	order := make([]string, 0, len(names))
	for _, n := range names {
		k := normPerson(n)
		if k == "" {
			continue
		}
		if _, dup := set[k]; dup {
			continue
		}
		set[k] = n
		order = append(order, n)
	}
	return set, order
}

// titleCore strips a subtitle suffix so "流浪地球2：飞跃" and "流浪地球2" share
// a core. Whitespace is kept so Latin titles are not cut in half.
func titleCore(title string) string {
	t := strings.TrimSpace(title)
	for _, sep := range []string{":", "：", "·", "—", "(", "（", "[", "【", "_"} {
		if i := strings.Index(t, sep); i > 0 {
			t = t[:i]
		}
	}
	return strings.TrimSpace(t)
}

// seriesKey normalises a title for franchise matching: punctuation removed,
// trailing digits and season/part markers trimmed ("流浪地球2" → "流浪地球").
func seriesKey(title string) string {
	core := titleCore(title)
	var b strings.Builder
	for _, r := range strings.ToLower(core) {
		if unicode.Is(unicode.Han, r) || unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	r := []rune(b.String())
	for len(r) > 0 {
		last := r[len(r)-1]
		switch {
		case unicode.IsDigit(last):
			r = r[:len(r)-1]
		case (last == '季' || last == '部' || last == '集' || last == '篇' || last == '章' || last == '下' || last == '上' || last == '第') && len(r) > 3:
			r = r[:len(r)-1]
		case strings.ContainsRune("一二三四五六七八九十", last) && len(r) > 3 && (r[len(r)-2] == '第' || r[len(r)-2] == '之'):
			r = r[:len(r)-1]
		default:
			return string(r)
		}
	}
	return string(r)
}

func typeTokens(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '/' || r == ',' || r == '，' || r == '、' || r == '|' || r == ';' || r == '；' || unicode.IsSpace(r)
	})
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// scoreRelated returns a relevance score and a short reason. Only a shared
// person, a franchise, or a same-type+regional/year overlap scores above the
// threshold; "same source shelf" is never used as filler.
func scoreRelated(d *model.Detail, it model.MediaItem) (int, string) {
	if strings.TrimSpace(it.Title) == "" {
		return 0, ""
	}
	score := 0
	reasons := make([]string, 0, 3)

	// 1. Cast & crew.
	dActors, _ := personSet(d.Actors)
	_, cActorOrder := personSet(it.Actors)
	actorHits := 0
	firstActor := ""
	for _, n := range cActorOrder {
		if _, ok := dActors[normPerson(n)]; ok {
			actorHits++
			if firstActor == "" {
				firstActor = n
			}
		}
	}
	if actorHits > 0 {
		add := 42 + (actorHits-1)*8
		if add > 58 {
			add = 58
		}
		score += add
		reasons = append(reasons, "同主演 · "+firstActor)
	}
	dDirs, _ := personSet(d.Director)
	_, cDirOrder := personSet(it.Director)
	firstDir := ""
	for _, n := range cDirOrder {
		if _, ok := dDirs[normPerson(n)]; ok {
			firstDir = n
			break
		}
	}
	if firstDir != "" {
		score += 30
		reasons = append(reasons, "同导演 · "+firstDir)
	}

	// 2. Franchise / series.
	selfKey := titleKey(d.Title)
	candKey := titleKey(it.Title)
	if selfKey != candKey {
		if k1, k2 := seriesKey(d.Title), seriesKey(it.Title); k1 != "" && k1 == k2 {
			score += 36
			reasons = append(reasons, "同系列")
		} else if dCore, tCore := titleCore(d.Title), titleCore(it.Title); similarCore(dCore, tCore) {
			score += 18
			reasons = append(reasons, "题材相近")
		}
	}

	// 3. Genre / year / region / language.
	dTypes := typeTokens(d.Type)
	cTypeSet := map[string]bool{}
	for _, t := range typeTokens(it.Type) {
		cTypeSet[t] = true
	}
	sharedBroad := false
	sharedExtra := ""
	extraTypes := 0
	for _, t := range dTypes {
		if !cTypeSet[t] {
			continue
		}
		if isBroadType(t) {
			sharedBroad = true
		} else if extraTypes < 1 {
			extraTypes++
			sharedExtra = t
		}
	}
	// A specific genre match (动作 / 科幻 / 悬疑 …) is a real signal; sharing
	// only a broad bucket such as 电影/电视剧 is not enough on its own.
	if extraTypes > 0 {
		score += 12
		if sharedBroad {
			score += 2
		}
		reasons = append(reasons, "同题材 · "+sharedExtra)
	} else if sharedBroad {
		// Same broad bucket (电影/电视剧) alone is not a recommendation signal.
		score += 2
	}
	yearSame := false
	if y := strings.TrimSpace(d.Year); y != "" && y == strings.TrimSpace(it.Year) {
		yearSame = true
		score += 8
	}
	areaSame := false
	if a := strings.TrimSpace(d.Area); a != "" && a == strings.TrimSpace(it.Area) {
		areaSame = true
		score += 4
	}
	if l := strings.TrimSpace(d.Lang); l != "" && l == strings.TrimSpace(it.Lang) {
		score += 2
	}
	if len(reasons) == 0 && yearSame {
		// handled by threshold; kept for clarity
	}
	if len(reasons) > 0 && yearSame && areaSame {
		reasons = append(reasons, "同年")
	} else if len(reasons) == 0 && (yearSame || areaSame) {
		if yearSame {
			reasons = append(reasons, "同年")
		}
	}

	reason := ""
	if len(reasons) > 0 {
		reason = reasons[0]
		if len(reasons) > 1 && !strings.HasPrefix(reasons[0], "同主演") && !strings.HasPrefix(reasons[0], "同导演") {
			reason = reasons[0] + " · " + reasons[1]
		}
		if len([]rune(reason)) > 18 {
			reason = string([]rune(reason)[:16]) + "…"
		}
	}
	if reason == "" && score >= relatedMinScore {
		reason = "相关"
	}
	return score, reason
}

var broadTypeNames = map[string]bool{
	"电影": true, "电视剧": true, "动漫": true, "综艺": true, "纪录片": true,
	"短剧": true, "动画": true, "剧集": true, "连续剧": true, "国产剧": true,
	"港剧": true, "台剧": true, "日剧": true, "韩剧": true, "美剧": true,
	"英剧": true, "泰剧": true, "欧美剧": true, "海外剧": true, "微电影": true,
	"movie": true, "tv": true, "anime": true, "variety": true, "documentary": true,
}

func isBroadType(t string) bool {
	return broadTypeNames[strings.ToLower(strings.TrimSpace(t))]
}

// similarCore reports whether one main title contains the other (shorter
// still ≥4 runes). A bare 2-3 rune prefix is not enough: it would link every
// "我的…" / "最后的…" title together.
func similarCore(a, b string) bool {
	ka, kb := normTitle(a), normTitle(b)
	if ka == "" || kb == "" || ka == kb {
		return false
	}
	ra, rb := []rune(ka), []rune(kb)
	if len(ra) < 4 || len(rb) < 4 {
		return false
	}
	return strings.Contains(ka, kb) || strings.Contains(kb, ka)
}
