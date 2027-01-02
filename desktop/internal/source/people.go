package source

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"mujian/internal/model"
)

// PeopleIndex is a small, bounded on-disk index mapping a person (actor or
// director) to the titles they worked on. Catalogues search by title only,
// so "搜人名搜不到" was the norm; this index turns every title the app has
// already seen (home shelves, search results, details) into a person→works
// lookup that powers person search, related titles and cast cards.
const (
	peopleMaxNames    = 800
	peopleMaxWorksPer = 24
	peopleMaxTotal    = 6000
)

type personEntry struct {
	Name  string                     `json:"name"`
	Works map[string]model.MediaItem `json:"works"`
}

type peopleDoc struct {
	SavedAt int64                   `json:"savedAt"`
	People  map[string]*personEntry `json:"people"`
}

type PeopleIndex struct {
	mu        sync.RWMutex
	path      string
	byName    map[string]*personEntry
	total     int
	dirty     bool
	saveTimer *time.Timer
	closed    bool
}

var (
	peopleSplitRe   = regexp.MustCompile(`[\/,，、;；|\n\r]+`)
	peopleBracketRe = regexp.MustCompile(`[\(（\[【].*?[\)）\]】]`)
	peopleNoise     = map[string]bool{
		"未知": true, "演员": true, "主演": true, "导演": true, "出演": true,
		"佚名": true, "明星": true, "群演": true, "配音": true, "null": true,
		"none": true, "unknown": true, "actor": true, "director": true, "n/a": true,
	}
)

// loadPeopleIndex restores the persisted index. A missing or corrupt file is
// treated as an empty index; it is a cache, never a source of truth.
func loadPeopleIndex(path string) *PeopleIndex {
	p := &PeopleIndex{path: path, byName: map[string]*personEntry{}}
	if path == "" {
		return p
	}
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return p
	}
	var doc peopleDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		return p
	}
	for k, ent := range doc.People {
		if ent == nil || ent.Name == "" || len(ent.Works) == 0 {
			continue
		}
		if p.total+len(ent.Works) > peopleMaxTotal {
			break
		}
		if len(ent.Works) > peopleMaxWorksPer {
			// keep the most recent entries so the cap holds across upgrades.
			trimmed := map[string]model.MediaItem{}
			for wk, it := range ent.Works {
				trimmed[wk] = it
				if len(trimmed) >= peopleMaxWorksPer {
					break
				}
			}
			ent.Works = trimmed
		}
		p.byName[k] = ent
		p.total += len(ent.Works)
	}
	return p
}

// splitPeople turns a raw catalogue field such as "吴京 / 张译(饰 冷锋), 李九霄"
// into clean person names.
func splitPeople(raw string) []string {
	raw = peopleBracketRe.ReplaceAllString(raw, " ")
	parts := peopleSplitRe.Split(raw, -1)
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, part := range parts {
		n := strings.Trim(strings.TrimSpace(part), " \t·.-_")
		if !validPersonName(n) {
			continue
		}
		k := normPerson(n)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, n)
	}
	// CMS rows sometimes split a full Western name on commas
	// ("Alan,Sidney,Patrick,Rickman"); consecutive single Latin words describe
	// one person, so merge them back ("Alan Sidney Patrick Rickman").
	merged := make([]string, 0, len(out))
	words := 0
	for _, n := range out {
		single := isLatinWordName(n)
		if single && len(merged) > 0 && words > 0 && words < 5 {
			merged[len(merged)-1] += " " + n
			words++
			continue
		}
		merged = append(merged, n)
		if single {
			words = 1
		} else {
			words = 0
		}
	}
	return merged
}

func isLatinWordName(n string) bool {
	if len(n) < 2 {
		return false
	}
	for _, r := range n {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

func validPersonName(n string) bool {
	if n == "" {
		return false
	}
	r := []rune(n)
	if len(r) < 2 || len(r) > 16 {
		return false
	}
	han, latin := 0, 0
	for _, c := range r {
		switch {
		case unicode.Is(unicode.Han, c):
			han++
		case unicode.IsLetter(c):
			latin++
		case unicode.IsDigit(c) || unicode.IsSpace(c) || c == '·' || c == '.' || c == '\'' || c == '-':
		default:
			return false
		}
	}
	if han == 0 && latin < 3 {
		return false
	}
	if han == 0 && !strings.ContainsAny(n, " .·'-") && len(r) > 12 {
		return false
	}
	return !peopleNoise[strings.ToLower(strings.TrimSpace(n))]
}

// slimForPeople drops heavy text fields before an item is kept in the index.
func slimForPeople(it model.MediaItem) model.MediaItem {
	it.Description = ""
	it.Backdrop = ""
	it.Lang = ""
	it.Duration = ""
	it.OriginalTitle = ""
	return it
}

func normPerson(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Remember records the people attached to a batch of catalogue rows.
func (p *PeopleIndex) Remember(items []model.MediaItem) {
	if p == nil || len(items) == 0 {
		return
	}
	changed := false
	p.mu.Lock()
	for _, it := range items {
		if it.Title == "" || it.VodID == "" || (it.Actors == "" && it.Director == "") {
			continue
		}
		if isCommentaryTitle(it.Title) {
			continue
		}
		if !safeMediaItem(it) {
			continue
		}
		tk := titleKey(it.Title)
		if tk == "" {
			continue
		}
		for _, name := range append(splitPeople(it.Actors), splitPeople(it.Director)...) {
			key := normPerson(name)
			if key == "" {
				continue
			}
			ent := p.byName[key]
			if ent == nil {
				if len(p.byName) >= peopleMaxNames || p.total >= peopleMaxTotal {
					continue
				}
				ent = &personEntry{Name: name, Works: map[string]model.MediaItem{}}
				p.byName[key] = ent
			}
			if prev, ok := ent.Works[tk]; ok {
				if qualityOf(it) > qualityOf(prev) {
					ent.Works[tk] = slimForPeople(it)
					changed = true
				}
				continue
			}
			if len(ent.Works) >= peopleMaxWorksPer || p.total >= peopleMaxTotal {
				continue
			}
			ent.Works[tk] = slimForPeople(it)
			p.total++
			changed = true
		}
	}
	p.mu.Unlock()
	if changed {
		p.scheduleSave()
	}
}

func (p *PeopleIndex) scheduleSave() {
	p.mu.Lock()
	p.dirty = true
	if p.path == "" || p.saveTimer != nil || p.closed {
		p.mu.Unlock()
		return
	}
	p.saveTimer = time.AfterFunc(2500*time.Millisecond, func() {
		p.mu.Lock()
		p.saveTimer = nil
		p.mu.Unlock()
		p.save()
	})
	p.mu.Unlock()
}

func (p *PeopleIndex) save() {
	p.mu.Lock()
	if !p.dirty || p.path == "" || p.closed {
		p.mu.Unlock()
		return
	}
	p.dirty = false
	doc := peopleDoc{SavedAt: time.Now().Unix(), People: p.byName}
	b, err := json.Marshal(doc)
	p.mu.Unlock()
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p.path), 0o755); err != nil {
		return
	}
	tmp := p.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, p.path)
}

// Flush persists immediately (used on graceful shutdown and in tests).
func (p *PeopleIndex) Flush() {
	if p == nil {
		return
	}
	p.save()
}

// HasPerson reports whether the index knows this exact person.
func (p *PeopleIndex) HasPerson(name string) bool {
	if p == nil {
		return false
	}
	k := normPerson(name)
	if k == "" {
		return false
	}
	p.mu.RLock()
	ent := p.byName[k]
	ok := ent != nil && len(ent.Works) > 0
	p.mu.RUnlock()
	return ok
}

// Works returns the known titles of a person, newest / best-covered first.
func (p *PeopleIndex) Works(name string) []model.MediaItem {
	if p == nil {
		return nil
	}
	k := normPerson(name)
	if k == "" {
		return nil
	}
	p.mu.RLock()
	ent := p.byName[k]
	var out []model.MediaItem
	if ent != nil {
		out = make([]model.MediaItem, 0, len(ent.Works))
		for _, it := range ent.Works {
			if isCommentaryTitle(it.Title) {
				continue
			}
			out = append(out, it)
		}
	}
	p.mu.RUnlock()
	if len(out) == 0 {
		return nil
	}
	sort.SliceStable(out, func(i, j int) bool {
		yi, yj := atoiYear(out[i].Year), atoiYear(out[j].Year)
		if yi != yj {
			return yi > yj
		}
		qi, qj := qualityOf(out[i]), qualityOf(out[j])
		if qi != qj {
			return qi > qj
		}
		return out[i].Title < out[j].Title
	})
	return out
}
