package source

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"mujian/internal/model"
	"mujian/internal/store"
)

// Adapter is implemented by every VOD source.
type Adapter interface {
	Key() string
	Name() string
	Kind() string
	Home(ctx context.Context) ([]model.Section, error)
	Browse(ctx context.Context, category, page string) (model.BrowseResult, error)
	Search(ctx context.Context, q string) ([]model.MediaItem, error)
	Detail(ctx context.Context, id string) (*model.Detail, error)
}

// LiveAdapter is an optional capability for IPTV sources.
type LiveAdapter interface {
	Live(ctx context.Context) ([]model.LiveChannel, error)
}

type entry struct {
	cfg     model.SourceConfig
	adapter Adapter
	live    LiveAdapter

	mu       sync.RWMutex
	status   model.SourceStatus
	hasCache bool
	cachedAt time.Time
	sections []model.Section

	// circuit breaker: after two consecutive failures a curated source is
	// parked for a cooling-down window and skipped by search/home until it
	// either expires or a standby source takes its place.
	failures  int
	downUntil time.Time
}

func (e *entry) getStatus() model.SourceStatus {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.status
}

// isDown reports whether the source is inside its open-circuit window.
func (e *entry) isDown() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.failures >= 2 && !e.downUntil.IsZero() && time.Now().Before(e.downUntil)
}

func (e *entry) setStatus(err error, latency int64) {
	e.mu.Lock()
	e.status.LatencyMs = latency
	if err != nil {
		e.failures++
		e.status.Failures = e.failures
		e.status.Error = truncateRunes(err.Error(), 140)
		if e.cfg.Preset && e.cfg.Kind == "cms" && e.failures >= 2 {
			e.status.State = "down"
			e.downUntil = time.Now().Add(4 * time.Minute)
		} else {
			e.status.State = "error"
		}
		e.mu.Unlock()
		return
	}
	e.failures = 0
	e.downUntil = time.Time{}
	e.status.Failures = 0
	e.status.Error = ""
	e.status.LastOkAt = time.Now().Unix()
	if latency > 2800 {
		e.status.State = "slow"
	} else {
		e.status.State = "ready"
	}
	e.mu.Unlock()
}

// limiter is a context-aware concurrency gate whose ceiling can change at runtime.
type limiter struct {
	mu      sync.Mutex
	active  int
	waiters []chan struct{}
}

func (l *limiter) acquire(ctx context.Context, max int) bool {
	for {
		l.mu.Lock()
		if l.active < max {
			l.active++
			l.mu.Unlock()
			return true
		}
		ch := make(chan struct{})
		l.waiters = append(l.waiters, ch)
		l.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return false
		}
	}
}

func (l *limiter) release() {
	l.mu.Lock()
	if l.active > 0 {
		l.active--
	}
	l.wakeLocked()
	l.mu.Unlock()
}

func (l *limiter) wakeAll() {
	l.mu.Lock()
	l.wakeLocked()
	l.mu.Unlock()
}

func (l *limiter) wakeLocked() {
	for len(l.waiters) > 0 {
		w := l.waiters[0]
		l.waiters = l.waiters[1:]
		close(w)
	}
}

// Manager owns all adapters, caches and parallel scheduling.
type Manager struct {
	st     *store.Store
	client *http.Client

	mu      sync.RWMutex
	entries []*entry

	lim limiter

	presetMu      sync.Mutex
	presetRunning bool

	auditMu      sync.Mutex
	auditRunning bool

	liveMu         sync.Mutex
	liveAt         time.Time
	liveCache      model.LiveResult
	liveRefreshing bool

	// Disk caches are loaded lazily on the first Home/Live request so app
	// startup only opens files it truly needs.
	cacheLoadMu     sync.Mutex
	homeCacheLoaded bool
	liveCacheLoaded bool

	// browse cache (unified category pages) & detail cache.
	browseMu    sync.Mutex
	browseCache map[string]browseCacheEntry
	detailMu    sync.RWMutex
	detailCache map[string]detailCacheEntry

	// aggregate cache feeds the home shelves and leaderboards.
	aggMu    sync.RWMutex
	aggItems []model.MediaItem
	aggAt    time.Time
	aggSeq   int

	// on-disk home shelves (persisted across restarts, debounced writer).
	cacheMu    sync.Mutex
	cacheTimer *time.Timer

	// automatic standby promotion is single-flight.
	healMu      sync.Mutex
	healRunning bool
	healTried   map[string]time.Time
	healLog     []string

	// people index (person → known titles) and metadata helper (portraits,
	// suggestion words). Both are optional: nil in bare unit tests.
	people *PeopleIndex
	douban *DoubanClient

	// short-lived search result cache (same query replays in ~0 ms) and
	// single-flight table so concurrent identical searches (input prefetch +
	// Enter) hit the catalogues only once.
	searchMu    sync.Mutex
	searchCache map[string]searchCacheEntry
	flightMu    sync.Mutex
	flights     map[string]*searchFlight

	// home single-flight: Warm() and the first screen used to issue two
	// parallel Home() rounds (2× upstream requests on boot).
	homeMu  sync.Mutex
	homeRun chan struct{}
}

type searchFlight struct{ done chan struct{} }

// NewManager builds the adapter registry from persisted config.
func NewManager(st *store.Store, client *http.Client) *Manager {
	m := &Manager{st: st, client: client}
	if st != nil {
		m.people = loadPeopleIndex(filepath.Join(st.CacheDir("people"), "index.json"))
		m.douban = newDoubanClient(st.CacheDir("meta"))
	}
	m.Reload()
	return m
}

// resetDownPreset clears the open-circuit window on every preset CMS entry.
// Used when an entire round would otherwise skip all sources (a transient
// network blip): the next request gets a fresh attempt instead of an empty
// screen for the full four-minute cooldown.
func (m *Manager) resetDownPreset() int {
	m.mu.RLock()
	list := append([]*entry(nil), m.entries...)
	m.mu.RUnlock()
	n := 0
	for _, e := range list {
		if e.isDown() {
			e.mu.Lock()
			e.downUntil = time.Time{}
			e.failures = 0
			if e.cfg.Preset && e.cfg.Kind == "cms" {
				e.status.State = "idle"
				e.status.Failures = 0
			}
			e.mu.Unlock()
			n++
		}
	}
	return n
}

// anyUsableSource reports whether at least one enabled point-on-demand source
// is outside its open-circuit window.
func (m *Manager) anyUsableSource(entries []*entry) bool {
	for _, e := range entries {
		if e.cfg.Enabled && e.cfg.Kind != "m3u" && !e.isDown() {
			return true
		}
	}
	return false
}

// CastPhoto resolves a portrait URL for a cast/crew name (cached on disk).
func (m *Manager) CastPhoto(ctx context.Context, name string) (string, error) {
	if m == nil || m.douban == nil {
		return "", nil
	}
	return m.douban.CastPhotoURL(ctx, name)
}

// PeopleWorks returns the locally indexed titles for a person.
func (m *Manager) PeopleWorks(name string) []model.MediaItem {
	if m == nil || m.people == nil {
		return nil
	}
	return m.people.Works(name)
}

// Close flushes debounced caches (called on graceful shutdown).
func (m *Manager) Close() {
	if m != nil && m.people != nil {
		m.people.Flush()
	}
}

// ensureHomeCache / ensureLiveCache defer reading the persisted shelf and
// channel snapshots until the corresponding tab is opened.
func (m *Manager) ensureHomeCache() {
	m.cacheLoadMu.Lock()
	if m.homeCacheLoaded {
		m.cacheLoadMu.Unlock()
		return
	}
	m.homeCacheLoaded = true
	m.cacheLoadMu.Unlock()
	m.loadHomeCache()
}

func (m *Manager) ensureLiveCache() {
	m.cacheLoadMu.Lock()
	if m.liveCacheLoaded {
		m.cacheLoadMu.Unlock()
		return
	}
	m.liveCacheLoaded = true
	m.cacheLoadMu.Unlock()
	m.loadLiveCache()
}

// safeMediaItem reports whether a catalogue row may be shown anywhere.
func safeMediaItem(it model.MediaItem) bool {
	if strings.TrimSpace(it.Title) == "" {
		return false
	}
	if IsSpamItem(it.Title) || IsJunkType(it.Type) || IsJunkType(it.Remarks) {
		return false
	}
	return !IsAdultContent(it.Title, it.Type, it.Remarks, it.Actors, it.Director)
}

func sanitizeItems(in []model.MediaItem) []model.MediaItem {
	if len(in) == 0 {
		return in
	}
	out := make([]model.MediaItem, 0, len(in))
	for _, it := range in {
		if safeMediaItem(it) {
			out = append(out, it)
		}
	}
	return out
}

func sanitizeSections(in []model.Section) []model.Section {
	if len(in) == 0 {
		return in
	}
	out := make([]model.Section, 0, len(in))
	for _, sec := range in {
		sec.Items = sanitizeItems(sec.Items)
		if len(sec.Items) > 0 {
			out = append(out, sec)
		}
	}
	return out
}

func sanitizeCategories(in []model.Category) []model.Category {
	out := make([]model.Category, 0, len(in))
	for _, c := range in {
		if c.ID != "" && c.Name != "" && !IsAdultCategoryName(c.Name) {
			out = append(out, c)
		}
	}
	return out
}

func safeDetailItem(d *model.Detail) bool {
	if d == nil {
		return false
	}
	return safeMediaItem(d.MediaItem)
}

func (m *Manager) limit() int {
	n := m.st.Settings().Concurrency
	if n < 4 {
		n = 4
	}
	if n > 96 {
		n = 96
	}
	return n
}

func (m *Manager) acquire(ctx context.Context) bool {
	return m.lim.acquire(ctx, m.limit())
}

func (m *Manager) release() { m.lim.release() }

// ApplySettings wakes waiters after the concurrency ceiling changes.
func (m *Manager) ApplySettings() { m.lim.wakeAll() }

// Reload rebuilds adapters from the store.
func (m *Manager) Reload() {
	prev := map[string]model.SourceStatus{}
	m.mu.RLock()
	for _, e := range m.entries {
		prev[e.cfg.Key] = e.getStatus()
	}
	m.mu.RUnlock()
	entries := make([]*entry, 0, len(m.st.Sources()))
	for _, cfg := range m.st.Sources() {
		var ad Adapter
		switch strings.ToLower(cfg.Kind) {
		case "m3u", "live":
			m3 := NewM3U(cfg, m.client)
			ad = m3
			entries = append(entries, &entry{
				cfg: cfg, adapter: ad, live: m3,
				status: model.SourceStatus{Key: cfg.Key, Name: cfg.Name, Kind: "m3u", State: "idle", Enabled: cfg.Enabled, Searchable: false},
			})
			continue
		default:
			ad = NewCMS(cfg, m.client)
		}
		entries = append(entries, &entry{
			cfg: cfg, adapter: ad,
			status: model.SourceStatus{Key: cfg.Key, Name: cfg.Name, Kind: "cms", State: "idle", Enabled: cfg.Enabled, Searchable: cfg.Searchable},
		})
	}
	// Keep measured health across reloads so toggling a source or promoting a
	// standby never wipes latencies / circuit-breaker state.
	for _, e := range entries {
		if old, ok := prev[e.cfg.Key]; ok {
			old.Name = e.cfg.Name
			old.Enabled = e.cfg.Enabled
			old.Searchable = e.cfg.Searchable
			e.status = old
			e.failures = old.Failures
		}
	}
	m.liveMu.Lock()
	m.liveCache = model.LiveResult{}
	m.liveAt = time.Time{}
	m.liveMu.Unlock()
	m.browseMu.Lock()
	m.browseCache = nil
	m.browseMu.Unlock()
	m.mu.Lock()
	m.entries = entries
	m.mu.Unlock()
	// Invalidate lazy disk caches: the next Home/Live request reloads them for
	// the current source list (no disk work during startup/Reload).
	m.cacheLoadMu.Lock()
	m.homeCacheLoaded = false
	m.liveCacheLoaded = false
	m.cacheLoadMu.Unlock()
}

// Sources returns a snapshot of source health.
func (m *Manager) Sources() []model.SourceStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]model.SourceStatus, 0, len(m.entries))
	for _, e := range m.entries {
		st := e.getStatus()
		st.Enabled = e.cfg.Enabled
		st.Searchable = e.cfg.Searchable
		out = append(out, st)
	}
	return out
}

// SourceConfigs returns the persisted external source configs.
func (m *Manager) SourceConfigs() []model.SourceConfig { return m.st.Sources() }

func (m *Manager) find(key string) *entry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, e := range m.entries {
		if e.cfg.Key == key {
			return e
		}
	}
	return nil
}

// Home returns shelves, source health and whether stale data was served.
// builtinOnly gives an instant first paint; the full call waits a short
// window for sources without any cache, and serves persisted shelves
// immediately (stale-while-revalidate) for the rest — so a restart paints in
// milliseconds while fresh data arrives in the background.
func (m *Manager) Home(ctx context.Context, builtinOnly, refresh bool) ([]model.Section, []model.SourceStatus, bool) {
	if builtinOnly {
		return []model.Section{}, m.Sources(), false
	}
	// Join an in-flight round instead of launching a duplicate set of requests.
	if !refresh {
		m.homeMu.Lock()
		if m.homeRun != nil {
			wait := m.homeRun
			m.homeMu.Unlock()
			select {
			case <-wait:
			case <-ctx.Done():
			}
		} else {
			wait := make(chan struct{})
			m.homeRun = wait
			m.homeMu.Unlock()
			defer func() {
				m.homeMu.Lock()
				if m.homeRun == wait {
					m.homeRun = nil
				}
				m.homeMu.Unlock()
				close(wait)
			}()
		}
	}
	m.ensureHomeCache()

	m.mu.RLock()
	entries := make([]*entry, len(m.entries))
	copy(entries, m.entries)
	m.mu.RUnlock()
	if len(entries) > 0 && !m.anyUsableSource(entries) {
		m.resetDownPreset()
	}
	entries = dedupPresetGroups(entries)

	ch := make(chan []model.Section, len(entries))
	waitN := 0
	launched := 0
	staleUsed := false
	var raw []model.Section
	var all []model.MediaItem
	appendSecs := func(secs []model.Section) {
		for _, s := range sanitizeSections(secs) {
			raw = append(raw, s)
			all = append(all, s.Items...)
		}
	}
	for _, e := range entries {
		if !e.cfg.Enabled || e.cfg.Kind == "m3u" {
			continue
		}
		if launched >= 20 {
			break
		}
		if e.isDown() {
			continue // open circuit: do not waste a request slot
		}
		launched++
		e.mu.RLock()
		fresh := e.hasCache && time.Since(e.cachedAt) < 8*time.Minute
		cached := e.sections
		hasCache := e.hasCache && len(cached) > 0
		e.mu.RUnlock()
		if hasCache && !refresh {
			appendSecs(cached)
			if fresh {
				continue
			}
			// Stale shelf: show it right away and revalidate off the
			// critical path so the first paint never waits on slow sources.
			staleUsed = true
			m.fetchHome(e, nil)
			continue
		}
		waitN++
		m.fetchHome(e, ch)
	}
	if waitN == 0 {
		if len(all) > 0 {
			m.rememberAgg(all)
		}
		return sanitizeSections(composeHome(raw, all)), m.Sources(), staleUsed
	}
	// Arriving sources are shown immediately; 1.1s is enough to collect the
	// fast ones. If NOTHING has arrived by then (cold start against slow
	// upstreams), keep waiting up to 3.6s instead of returning an empty home
	// page. Returning early marks the result stale so the page pulls once more
	// a few seconds later, after the remaining sources land in the cache.
	first := time.NewTimer(700 * time.Millisecond)
	hard := time.NewTimer(3000 * time.Millisecond)
	defer first.Stop()
	defer hard.Stop()
	done := 0
collect:
	for done < waitN {
		select {
		case secs := <-ch:
			done++
			if len(secs) > 0 {
				appendSecs(secs)
			}
		case <-first.C:
			if len(all) > 0 {
				break collect
			}
		case <-hard.C:
			break collect
		case <-ctx.Done():
			break collect
		}
	}
	stale := staleUsed || done < waitN
	// If responses came out of order, order shelves by source order.
	order := map[string]int{}
	for i, e := range entries {
		order[e.cfg.Key] = i
	}
	sort.SliceStable(raw, func(i, j int) bool {
		oi, oj := order[raw[i].Source], order[raw[j].Source]
		if oi == oj {
			return false
		}
		return oi < oj
	})
	if len(all) > 0 {
		m.rememberAgg(all)
	}
	return sanitizeSections(composeHome(raw, all)), m.Sources(), stale
}

// fetchHome pulls one source's shelves with a short timeout. A nil ch means
// background revalidation: the result is only written into the cache.
func (m *Manager) fetchHome(e *entry, ch chan []model.Section) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3800*time.Millisecond)
		defer cancel()
		if !m.acquire(ctx) {
			if ch != nil {
				ch <- nil
			}
			return
		}
		defer m.release()
		start := time.Now()
		secs, err := e.adapter.Home(ctx)
		lat := time.Since(start).Milliseconds()
		e.setStatus(err, lat)
		if err != nil {
			m.maybeHeal(e)
		}
		if err == nil && len(secs) > 0 {
			secs = sanitizeSections(secs)
		}
		if err == nil && len(secs) > 0 {
			for si := range secs {
				secs[si].Items = limitItems(secs[si].Items, 12)
			}
			e.mu.Lock()
			e.sections = secs
			e.cachedAt = time.Now()
			e.hasCache = true
			e.mu.Unlock()
			m.scheduleSaveHome()
			if ch != nil {
				ch <- secs
			}
			return
		}
		if ch != nil {
			ch <- nil
		}
	}()
}

const homeShelvesFile = "home_shelves.json"

// safeFilterTag versions the content-hygiene policy. Snapshots written by an
// older policy are discarded instead of being replayed to the UI.
const safeFilterTag = "safe-v3"

type homeShelvesDoc struct {
	SavedAt int64                      `json:"savedAt"`
	Filter  string                     `json:"filter"`
	Items   map[string]homeShelfRecord `json:"items"`
}

type homeShelfRecord struct {
	CachedAt int64           `json:"cachedAt"`
	Sections []model.Section `json:"sections"`
}

func (m *Manager) homeShelvesPath() string {
	if m.st == nil || m.st.Dir() == "" {
		return ""
	}
	return filepath.Join(m.st.Dir(), "cache", homeShelvesFile)
}

// loadHomeCache restores the shelves persisted by the previous session.
func (m *Manager) loadHomeCache() {
	p := m.homeShelvesPath()
	if p == "" {
		return
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) == 0 {
		return
	}
	var doc homeShelvesDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		return
	}
	if time.Since(time.UnixMilli(doc.SavedAt)) > 14*24*time.Hour {
		return
	}
	if doc.Filter != safeFilterTag {
		return
	}
	now := time.Now()
	m.mu.RLock()
	entries := append([]*entry(nil), m.entries...)
	m.mu.RUnlock()
	for _, e := range entries {
		rec, ok := doc.Items[e.cfg.Key]
		if !ok || len(rec.Sections) == 0 {
			continue
		}
		secs := sanitizeSections(rec.Sections)
		if len(secs) == 0 {
			continue
		}
		at := time.UnixMilli(rec.CachedAt)
		if at.After(now) {
			at = now
		}
		e.mu.Lock()
		e.sections = secs
		e.cachedAt = at
		e.hasCache = true
		e.mu.Unlock()
		if m.people != nil {
			for _, sec := range secs {
				m.people.Remember(sec.Items)
			}
		}
	}
}

// scheduleSaveHome debounces writes of the home shelves to disk.
func (m *Manager) scheduleSaveHome() {
	m.cacheMu.Lock()
	if m.cacheTimer == nil {
		m.cacheTimer = time.AfterFunc(1500*time.Millisecond, func() {
			m.cacheMu.Lock()
			m.cacheTimer = nil
			m.cacheMu.Unlock()
			m.saveHomeCache()
		})
	}
	m.cacheMu.Unlock()
}

func (m *Manager) saveHomeCache() {
	p := m.homeShelvesPath()
	if p == "" {
		return
	}
	doc := homeShelvesDoc{SavedAt: time.Now().UnixMilli(), Filter: safeFilterTag, Items: map[string]homeShelfRecord{}}
	m.mu.RLock()
	entries := append([]*entry(nil), m.entries...)
	m.mu.RUnlock()
	for _, e := range entries {
		if !e.cfg.Enabled || e.cfg.Kind == "m3u" {
			continue
		}
		e.mu.RLock()
		if e.hasCache && len(e.sections) > 0 {
			if secs := sanitizeSections(e.sections); len(secs) > 0 {
				doc.Items[e.cfg.Key] = homeShelfRecord{CachedAt: e.cachedAt.UnixMilli(), Sections: secs}
			}
		}
		e.mu.RUnlock()
	}
	if len(doc.Items) == 0 {
		return
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, p)
}

// Warm fills the home shelves (and the disk cache) right after launch so the
// first page request is answered from memory instead of waiting on upstream.
// warmCats primes the per-source class lists (ac=list) in the background so
// the first Discover / 看番 request maps categories instead of falling back to
// the slow local-filter path on a cold catalogue.
func (m *Manager) warmCats(budget time.Duration) {
	m.mu.RLock()
	entries := append([]*entry(nil), m.entries...)
	m.mu.RUnlock()
	entries = dedupPresetGroups(entries)
	var list []*CMS
	for _, e := range entries {
		if e.cfg.Enabled && e.cfg.Kind == "cms" {
			if c, ok := e.adapter.(*CMS); ok {
				list = append(list, c)
			}
		}
	}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	for _, c := range list {
		wg.Add(1)
		go func(c *CMS) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			_ = c.ensureCats(ctx)
		}(c)
	}
	wg.Wait()
}

func (m *Manager) Warm() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _, _ = m.Home(ctx, false, false)
	}()
	// Live playlists are never fetched during startup: five parallel playlist
	// downloads competed with the first home/search requests and made the app
	// feel slow. They warm after a short delay, or on demand when Live opens.
	go func() {
		select {
		case <-time.After(6 * time.Second):
		case <-context.Background().Done():
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		_, _ = m.Live(ctx, false)
	}()
}

// Browse forwards a category/page request to one source. key == "all" (or
// empty) fans out to the unified category browser across every healthy source.
// A single source also understands the unified category ids (movie, anime …):
// they are mapped to the source's own tid when possible, otherwise filtered
// locally by type label.
func (m *Manager) Browse(ctx context.Context, key, category, page string) (model.BrowseResult, error) {
	res, err := m.browseSafe(ctx, key, category, page)
	res.Items = sanitizeItems(res.Items)
	res.Categories = sanitizeCategories(res.Categories)
	return res, err
}

func (m *Manager) browseSafe(ctx context.Context, key, category, page string) (model.BrowseResult, error) {
	if key == "" || key == "all" || key == "unified" {
		return m.browseAll(ctx, category, page)
	}
	e := m.find(key)
	if e == nil {
		return model.BrowseResult{}, errors.New("该片源已失效，请刷新后重试")
	}
	if page == "" {
		page = "1"
	}
	cat := strings.TrimSpace(category)
	if cat == "all" {
		cat = ""
	}
	start := time.Now()
	cctx, cancel := withTimeout(ctx, 9*time.Second)
	defer cancel()
	unified := false
	if cat != "" {
		_, unified = categoryAliases[cat]
	}
	if unified {
		if cms, ok := e.adapter.(*CMS); ok {
			tid := matchCategoryTID(cms.ensureCats(cctx), cat)
			var res model.BrowseResult
			var err error
			if tid != "" {
				res, err = e.adapter.Browse(cctx, tid, page)
			} else {
				res, err = e.adapter.Browse(cctx, "", page)
				if err == nil {
					kept := make([]model.MediaItem, 0, len(res.Items))
					for _, it := range res.Items {
						if categoryMatches(it, cat) {
							kept = append(kept, it)
						}
					}
					res.Items = kept
					res.HasMore = false
				}
			}
			e.setStatus(err, time.Since(start).Milliseconds())
			if err != nil {
				m.maybeHeal(e)
				return res, err
			}
			res.Source = e.cfg.Key
			res.SourceName = e.cfg.Name
			res.Title = categoryName(cat)
			res.Categories = GlobalCategories
			res.Page = page
			return res, nil
		}
	}
	res, err := e.adapter.Browse(cctx, cat, page)
	e.setStatus(err, time.Since(start).Milliseconds())
	if err != nil {
		m.maybeHeal(e)
		return res, err
	}
	res.Categories = GlobalCategories
	return res, nil
}

// Detail fetches one title.
func (m *Manager) Detail(ctx context.Context, key, id string) (*model.Detail, error) {
	e := m.find(key)
	if e == nil {
		return nil, errors.New("未找到该片源")
	}
	ck := key + "|" + id
	if cached := m.cachedDetail(ck); cached != nil && safeDetailItem(cached) {
		return cached, nil
	}
	start := time.Now()
	cctx, cancel := withTimeout(ctx, 7*time.Second)
	defer cancel()
	d, err := e.adapter.Detail(cctx, id)
	if err == nil && d != nil && !safeDetailItem(d) {
		d = nil
		err = errors.New("该内容已被安全过滤")
	}
	e.setStatus(err, time.Since(start).Milliseconds())
	if err != nil {
		m.maybeHeal(e)
	}
	if d != nil && d.Source == "" {
		d.Source, d.SourceName = key, e.cfg.Name
		if d.ID == "" {
			d.ID = key + ":" + id
		}
	}
	// A source can hand back a valid item whose vod_play_url is empty (the
	// upstream catalogue lists the title before it has a stream). Rather
	// than showing a dead-end page, look the same title up on the other
	// healthy sources and serve the first one that actually has episodes.
	if err == nil && d != nil && len(d.Lines) == 0 && strings.TrimSpace(d.Title) != "" {
		if alt := m.fallbackDetail(ctx, d); alt != nil {
			m.storeDetail(ck, alt)
			return alt, nil
		}
	}
	if err == nil && d != nil && !safeDetailItem(d) {
		return nil, errors.New("该内容已被安全过滤")
	}
	if err == nil && d != nil && len(d.Lines) > 0 {
		m.storeDetail(ck, d)
	}
	return d, err
}

type detailCacheEntry struct {
	d  *model.Detail
	at time.Time
}

func (m *Manager) cachedDetail(key string) *model.Detail {
	m.detailMu.RLock()
	e, ok := m.detailCache[key]
	m.detailMu.RUnlock()
	if ok && time.Since(e.at) < 10*time.Minute {
		return e.d
	}
	return nil
}

func (m *Manager) storeDetail(key string, d *model.Detail) {
	if d == nil {
		return
	}
	m.detailMu.Lock()
	if m.detailCache == nil {
		m.detailCache = map[string]detailCacheEntry{}
	}
	if len(m.detailCache) >= 120 {
		for k, v := range m.detailCache {
			if time.Since(v.at) > 5*time.Minute {
				delete(m.detailCache, k)
			}
		}
		if len(m.detailCache) >= 160 {
			m.detailCache = map[string]detailCacheEntry{}
		}
	}
	m.detailCache[key] = detailCacheEntry{d: d, at: time.Now()}
	m.detailMu.Unlock()
	if m.people != nil {
		m.people.Remember([]model.MediaItem{d.MediaItem})
	}
}

// titleKey normalises a title for cross-source matching (case, spaces and
// punctuation insensitive).
func titleKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// fallbackDetail runs a short parallel lookup of the same title on up to ten
// other healthy sources and returns the first detail that carries playable
// lines. The whole lookup is budgeted at ~6 seconds.
func (m *Manager) fallbackDetail(ctx context.Context, cur *model.Detail) *model.Detail {
	key := titleKey(cur.Title)
	if key == "" {
		return nil
	}
	m.mu.RLock()
	var cands []*entry
	for _, e := range m.entries {
		if !e.cfg.Enabled || !e.cfg.Searchable || e.cfg.Key == cur.Source {
			continue
		}
		if strings.EqualFold(e.cfg.Kind, "m3u") || strings.EqualFold(e.cfg.Kind, "live") {
			continue
		}
		cands = append(cands, e)
		if len(cands) >= 10 {
			break
		}
	}
	m.mu.RUnlock()
	if len(cands) == 0 {
		return nil
	}
	fctx, cancel := context.WithTimeout(context.Background(), 4500*time.Millisecond)
	defer cancel()
	ch := make(chan *model.Detail, len(cands))
	for _, e := range cands {
		go func(e *entry) {
			cctx, c := context.WithTimeout(fctx, 3500*time.Millisecond)
			defer c()
			items, serr := e.adapter.Search(cctx, strings.TrimSpace(cur.Title))
			if serr != nil {
				return
			}
			best := ""
			for _, it := range items {
				if titleKey(it.Title) == key {
					best = it.VodID
					break
				}
			}
			if best == "" {
				return
			}
			d, derr := e.adapter.Detail(cctx, best)
			if derr != nil || d == nil || len(d.Lines) == 0 {
				return
			}
			if d.Source == "" {
				d.Source, d.SourceName = e.cfg.Key, e.cfg.Name
			}
			if d.ID == "" {
				d.ID = e.cfg.Key + ":" + best
			}
			d.Notice = "该片源暂无播放线路，已自动匹配到「" + d.SourceName + "」"
			ch <- d
		}(e)
	}
	for {
		select {
		case d := <-ch:
			if d == nil {
				continue
			}
			if safeDetailItem(d) {
				return d
			}
		case <-fctx.Done():
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

// localQuickHits returns titles already known to the aggregate pool whose
// name matches the query, so the search page can paint results before any
// catalogue answers (0 ms instead of 1–2 s on a cold network).
func (m *Manager) localQuickHits(q string, limit int) []model.MediaItem {
	nq := normTitle(q)
	if len([]rune(nq)) < 2 {
		return nil
	}
	pool, _ := m.aggSnapshot()
	if len(pool) == 0 {
		return nil
	}
	sort.SliceStable(pool, func(i, j int) bool {
		ri, rj := quickTitleRank(pool[i].Title, nq), quickTitleRank(pool[j].Title, nq)
		if ri != rj {
			return ri > rj
		}
		return qualityOf(pool[i]) > qualityOf(pool[j])
	})
	seen := map[string]bool{}
	out := make([]model.MediaItem, 0, limit)
	for _, it := range pool {
		if len(out) >= limit {
			break
		}
		if it.Title == "" || !safeMediaItem(it) || isCommentaryTitle(it.Title) {
			continue
		}
		tk := normTitle(it.Title)
		if tk == "" || seen[tk] {
			continue
		}
		if quickTitleRank(it.Title, nq) == 0 && !(len([]rune(tk)) >= 2 && strings.Contains(nq, tk)) {
			continue
		}
		seen[tk] = true
		out = append(out, it)
	}
	return out
}

func quickTitleRank(title, nq string) int {
	t := normTitle(title)
	switch {
	case t == nq:
		return 3
	case strings.HasPrefix(t, nq):
		return 2
	case strings.Contains(t, nq):
		return 1
	}
	return 0
}

// Search pacing constants. The whole stream is bounded by one short window:
// sources that have not answered by then are cancelled (and never counted as
// failures), so a search settles in ~2 seconds even when a catalogue is down
// or crawling. The timeout selectable in Settings maps onto this window.
const (
	searchCacheTTL      = 150 * time.Second
	searchPartialTTL    = 45 * time.Second
	searchCacheMax      = 48
	searchWindowMin     = 1500 * time.Millisecond
	searchWindowMax     = 3000 * time.Millisecond
	searchWindowDefault = 2200 * time.Millisecond
)

type searchCacheEntry struct {
	at  time.Time
	ttl time.Duration
	evs []model.SearchSourceResult
}

// searchWindowOverride is a test hook (0 = use the user's setting).
var searchWindowOverride time.Duration

func (m *Manager) searchWindow() time.Duration {
	if searchWindowOverride > 0 {
		return searchWindowOverride
	}
	d := searchWindowDefault
	if m != nil && m.st != nil {
		if ms := m.st.Settings().SearchTimeoutMs; ms >= 1500 && ms <= 3000 {
			d = time.Duration(ms) * time.Millisecond
		}
	}
	return d
}

func (m *Manager) cachedSearch(key string) ([]model.SearchSourceResult, bool) {
	if key == "" {
		return nil, false
	}
	m.searchMu.Lock()
	defer m.searchMu.Unlock()
	ce, ok := m.searchCache[key]
	if !ok || time.Since(ce.at) >= ce.ttl {
		return nil, false
	}
	return ce.evs, true
}

// entryHasCache reports whether the entry already holds warm home shelves.
func entryHasCache(e *entry) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.hasCache && len(e.sections) > 0
}

func entrySearchLatency(e *entry) int64 {
	st := e.getStatus()
	if st.LatencyMs <= 0 || st.State == "idle" {
		return 3500
	}
	if st.State == "error" || st.State == "down" {
		return 9000
	}
	return st.LatencyMs
}

// dedupPresetGroups collapses enabled preset CMS entries that belong to the
// same catalogue group into a single request target. Mirror hosts share one
// library, so querying all of them only multiplies fan-out and tail latency;
// the lowest-latency healthy host serves the group, and the next healthy
// mirror takes over automatically as soon as it goes open-circuit. Non-preset
// entries, custom catalogue APIs and non-CMS sources are returned untouched.
func dedupPresetGroups(entries []*entry) []*entry {
	if len(entries) < 2 {
		return entries
	}
	best := map[string]*entry{}
	bestLat := map[string]int64{}
	grouped := false
	for _, e := range entries {
		if e == nil || !e.cfg.Enabled || e.cfg.Kind != "cms" || !e.cfg.Preset {
			continue
		}
		g := presetGroupForAPI(e.cfg.API)
		if g == "" {
			continue
		}
		grouped = true
		if e.isDown() {
			continue
		}
		lat := entrySearchLatency(e)
		// Cold start (no measured latency yet): prefer the mirror that already
		// has warm shelves so the first Home paint needs no upstream wait.
		if lat >= 3500 && entryHasCache(e) {
			lat = 1200
		}
		if _, ok := best[g]; !ok || lat < bestLat[g] {
			best[g], bestLat[g] = e, lat
		}
	}
	if !grouped {
		return entries
	}
	out := make([]*entry, 0, len(entries))
	emitted := map[string]bool{}
	for _, e := range entries {
		if e == nil {
			continue
		}
		if !e.cfg.Enabled || e.cfg.Kind != "cms" || !e.cfg.Preset {
			out = append(out, e)
			continue
		}
		g := presetGroupForAPI(e.cfg.API)
		if g == "" {
			out = append(out, e)
			continue
		}
		if emitted[g] {
			continue
		}
		emitted[g] = true
		if pick := best[g]; pick != nil {
			out = append(out, pick)
		}
	}
	return out
}

// StreamSearch launches all searchable sources concurrently and emits one
// result per source as soon as it answers. Closing ch signals completion.
//
// Speed design:
//   - a single end-to-end window (default 2.2 s, Settings 1.5–3 s) cancels
//     whatever is still in flight; a deadline is never recorded as a source
//     failure, so the circuit breaker is not tripped by slow answers;
//   - deep-page probing is gone (it used to keep an empty result "searching"
//     for 3–7 s after every source had already replied);
//   - identical queries within the TTL replay from memory in ~0 ms;
//   - fast sources are started first so the first rows paint sooner.
func (m *Manager) StreamSearch(ctx context.Context, q string) <-chan model.SearchSourceResult {
	q = strings.TrimSpace(q)
	ch := make(chan model.SearchSourceResult, 96)
	go func() {
		defer close(ch)
		if q == "" {
			return
		}
		window := m.searchWindow()
		wctx, wcancel := context.WithCancel(ctx)
		defer wcancel()
		// Soft window: at `window` the stragglers are cancelled as usual when
		// at least one catalogue has also answered. When *nothing* answered
		// yet (cold DNS/TLS handshakes right after launch), grant one short
		// grace period instead of returning an empty page — a cold first
		// search used to come back all-timeout.
		var responded atomic.Bool
		var softCancelled atomic.Bool
		const coldGrace = 1200 * time.Millisecond
		warmTimer := time.AfterFunc(window, func() {
			if responded.Load() {
				softCancelled.Store(true)
				wcancel()
				return
			}
			time.AfterFunc(coldGrace, func() {
				softCancelled.Store(true)
				wcancel()
			})
		})
		defer warmTimer.Stop()

		send := func(ev model.SearchSourceResult) bool {
			select {
			case ch <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}

		cacheKey := normTitle(q)
		if cacheKey != "" {
			if evs, ok := m.cachedSearch(cacheKey); ok {
				for _, ev := range evs {
					if !send(ev) {
						return
					}
				}
				return
			}
			// Single-flight: a prefetch started by the search box and the
			// Enter press that follows share one upstream pass. The waiter
			// replays the cache written by the owner before its flight closes.
			m.flightMu.Lock()
			if f := m.flights[cacheKey]; f != nil {
				m.flightMu.Unlock()
				select {
				case <-f.done:
				case <-ctx.Done():
					return
				}
				if evs, ok := m.cachedSearch(cacheKey); ok {
					for _, ev := range evs {
						if !send(ev) {
							return
						}
					}
				}
				return
			}
			if m.flights == nil {
				m.flights = map[string]*searchFlight{}
			}
			f := &searchFlight{done: make(chan struct{})}
			m.flights[cacheKey] = f
			m.flightMu.Unlock()
			defer func() {
				m.flightMu.Lock()
				delete(m.flights, cacheKey)
				m.flightMu.Unlock()
				close(f.done)
			}()
		}

		var recMu sync.Mutex
		var recs []model.SearchSourceResult
		record := func(ev model.SearchSourceResult) bool {
			if !send(ev) {
				return false
			}
			recMu.Lock()
			recs = append(recs, ev)
			recMu.Unlock()
			return true
		}
		// Instant local shelf: titles already in the aggregate pool paint in
		// ~0 ms while the real catalogues are still being asked.
		if hits := m.localQuickHits(q, 24); len(hits) > 0 {
			if !record(model.SearchSourceResult{
				Type: "result", Phase: "local", Source: "local", SourceNm: "本地速览", Items: hits,
			}) {
				return
			}
		}

		m.mu.RLock()
		entries := make([]*entry, len(m.entries))
		copy(entries, m.entries)
		m.mu.RUnlock()
		entries = dedupPresetGroups(entries)
		sort.SliceStable(entries, func(i, j int) bool { return entrySearchLatency(entries[i]) < entrySearchLatency(entries[j]) })

		var wg sync.WaitGroup
		var titleHit atomic.Bool

		// Person branch: resolves "搜人名搜不到" and actor clicks. Runs even
		// when a name also happens to match a title, inside the same window.
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.personSearchBranch(wctx, q, func() bool { return titleHit.Load() }, record)
		}()
		if !m.anyUsableSource(entries) {
			m.resetDownPreset()
		}
		for _, e := range entries {
			if !e.cfg.Enabled || !e.cfg.Searchable || e.isDown() {
				continue
			}
			wg.Add(1)
			go func(e *entry) {
				defer wg.Done()
				if !m.acquire(wctx) {
					return
				}
				defer m.release()
				start := time.Now()
				cctx, cancel := context.WithTimeout(wctx, window)
				items, err := e.adapter.Search(cctx, q)
				cancel()
				responded.Store(true)
				// Our own deadline is not a catalogue failure.
				if wctx.Err() != nil || (err != nil && (errors.Is(err, context.DeadlineExceeded) || cctx.Err() == context.DeadlineExceeded)) {
					return
				}
				items = sanitizeItems(items)
				lat := time.Since(start).Milliseconds()
				e.setStatus(err, lat)
				if err == nil {
					// Search rows feed the aggregate pool too: later queries get
					// instant local hits and related titles see more candidates.
					m.rememberAgg(items)
					if titleMentions(items, q) {
						titleHit.Store(true)
					}
				} else {
					m.maybeHeal(e)
				}
				record(model.SearchSourceResult{
					Type: "result", Phase: "fast", Source: e.cfg.Key, SourceNm: e.cfg.Name,
					Items: limitItems(items, 36), LatencyMs: lat, Error: errString(err),
				})
			}(e)
		}
		wg.Wait()
		if ctx.Err() != nil || cacheKey == "" || len(recs) == 0 {
			return
		}
		ttl := searchCacheTTL
		if softCancelled.Load() {
			// Some source was cut off by the window: cache the partial answer
			// only briefly so a repeat search is still instant, but a fresh one
			// gets a chance to include the stragglers.
			ttl = searchPartialTTL
		}
		recMu.Lock()
		cp := append([]model.SearchSourceResult(nil), recs...)
		recMu.Unlock()
		m.searchMu.Lock()
		if m.searchCache == nil || len(m.searchCache) >= searchCacheMax {
			m.searchCache = map[string]searchCacheEntry{}
		}
		m.searchCache[cacheKey] = searchCacheEntry{at: time.Now(), ttl: ttl, evs: cp}
		m.searchMu.Unlock()
	}()
	return ch
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return truncateRunes(err.Error(), 140)
}

// titleMentions reports whether any result title contains the query, which
// tells the person branch the user is searching a title, not a person.
func titleMentions(items []model.MediaItem, q string) bool {
	nq := normTitle(q)
	if len([]rune(nq)) < 2 {
		return false
	}
	for _, it := range items {
		if strings.Contains(normTitle(it.Title), nq) {
			return true
		}
	}
	return false
}

// hasCloseTitle reports whether the page already contains the title the user
// typed (exact or prefix); when it does there is no need to scan deeper pages.
func hasCloseTitle(items []model.MediaItem, q string) bool {
	nq := normTitle(q)
	if nq == "" {
		return false
	}
	for _, it := range items {
		nt := normTitle(it.Title)
		if nt == nq || strings.HasPrefix(nt, nq) {
			return true
		}
	}
	return false
}

func (m *Manager) Search(ctx context.Context, q string) []model.Group {
	var all []model.MediaItem
	for res := range m.StreamSearch(ctx, q) {
		all = append(all, res.Items...)
	}
	return GroupItemsForQuery(all, q)
}

// searchRelevance ranks how well a group title matches the query: exact
// match first, then prefix, then substring. Without it a page full of
// "狂飙之XXX" micro-dramas buries the actual show 《狂飙》.
func searchRelevance(title, q string) int {
	nq := normTitle(q)
	if nq == "" {
		return 0
	}
	nt := normTitle(title)
	if nt == "" {
		return 0
	}
	switch {
	case nt == nq:
		return 100
	case strings.HasPrefix(nt, nq):
		return 70
	case strings.Contains(nt, nq):
		return 40
	case len([]rune(nt)) >= 2 && strings.Contains(nq, nt):
		return 20
	}
	return 0
}

// GroupItems groups by normalized title (no query ranking).
func GroupItems(items []model.MediaItem) []model.Group {
	return GroupItemsForQuery(items, "")
}

// GroupItemsForQuery groups cross-source items by title, ordering groups by
// relevance to q first and by cross-source coverage second.
func GroupItemsForQuery(items []model.MediaItem, q string) []model.Group {
	groups := []*model.Group{}
	index := map[string]*model.Group{}
	for _, it := range items {
		k := normTitle(it.Title)
		if k == "" {
			k = strings.ToLower(it.Title)
		}
		g, ok := index[k]
		if !ok {
			g = &model.Group{Key: k, Title: it.Title, Year: it.Year, Type: it.Type, Poster: it.Poster}
			index[k] = g
			groups = append(groups, g)
		}
		if g.Poster == "" && it.Poster != "" {
			g.Poster = it.Poster
		}
		if g.Year == "" && it.Year != "" {
			g.Year = it.Year
		}
		if g.Type == "" && it.Type != "" {
			g.Type = it.Type
		}
		g.Items = append(g.Items, it)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		ri, rj := searchRelevance(groups[i].Title, q), searchRelevance(groups[j].Title, q)
		if ri != rj {
			return ri > rj
		}
		if len(groups[i].Items) != len(groups[j].Items) {
			return len(groups[i].Items) > len(groups[j].Items)
		}
		return groups[i].Title < groups[j].Title
	})
	out := make([]model.Group, len(groups))
	for i, g := range groups {
		out[i] = *g
	}
	return out
}

var (
	channelParenRe = regexp.MustCompile(`[\(\[（【][^\)\]）】]*[\)\]）】]`)
	channelQualRe  = regexp.MustCompile(`(?i)(?:hd|fhd|uhd|sd|超清|高清|标清|蓝光|流畅|4k|8k|1080p?|720p?|576p?|480p?)$`)
	channelSepRe   = regexp.MustCompile(`[\s\-_·.．+＋]+`)
	cctvPrefixRe   = regexp.MustCompile(`^(cctv\d{1,2})综合$`)
)

// canonicalChannelName folds naming noise from IPTV lists (resolution tags,
// brackets, separators) so the same station from different playlists merges
// into one channel with multiple fallback URLs.
func canonicalChannelName(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return ""
	}
	s = channelParenRe.ReplaceAllString(s, "")
	for i := 0; i < 3; i++ {
		t := strings.TrimSpace(channelQualRe.ReplaceAllString(strings.TrimSpace(s), ""))
		if t == s || t == "" {
			break
		}
		s = t
	}
	s = channelSepRe.ReplaceAllString(strings.ToLower(s), "")
	if m := cctvPrefixRe.FindStringSubmatch(s); len(m) == 2 {
		s = m[1]
	}
	return s
}

// Live aggregates IPTV channels from all enabled playlists. refresh skips the
// short-lived aggregate cache (used by the manual refresh button).
func (m *Manager) Live(ctx context.Context, refresh bool) (model.LiveResult, []model.SourceStatus) {
	m.ensureLiveCache()
	// Playlists barely change within a few minutes: serving the last aggregate
	// keeps repeat visits and channel zapping instant.
	m.liveMu.Lock()
	hasCache := len(m.liveCache.Channels) > 0
	fresh := hasCache && time.Since(m.liveAt) < 5*time.Minute
	cached := m.liveCache
	m.liveMu.Unlock()
	if !refresh && fresh {
		return cached, m.Sources()
	}
	// Stale snapshot? Serve it right away and refresh in the background so
	// opening the live tab never waits on five playlist downloads.
	if !refresh && hasCache {
		go m.refreshLiveAsync()
		return cached, m.Sources()
	}
	// Synchronous path (first load after a source change, or manual refresh).
	m.liveMu.Lock()
	already := m.liveRefreshing
	if !already {
		m.liveRefreshing = true
	}
	m.liveMu.Unlock()
	if already {
		if hasCache {
			return cached, m.Sources()
		}
		return m.liveBuild(ctx)
	}
	defer func() {
		m.liveMu.Lock()
		m.liveRefreshing = false
		m.liveMu.Unlock()
	}()
	return m.liveBuild(ctx)
}

// refreshLiveAsync updates the live cache in the background (single flight).
func (m *Manager) refreshLiveAsync() {
	m.liveMu.Lock()
	if m.liveRefreshing {
		m.liveMu.Unlock()
		return
	}
	m.liveRefreshing = true
	m.liveMu.Unlock()
	defer func() {
		m.liveMu.Lock()
		m.liveRefreshing = false
		m.liveMu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	_, _ = m.liveBuild(ctx)
}

func (m *Manager) liveBuild(ctx context.Context) (model.LiveResult, []model.SourceStatus) {
	m.mu.RLock()
	entries := make([]*entry, len(m.entries))
	copy(entries, m.entries)
	m.mu.RUnlock()
	type result struct {
		chans []model.LiveChannel
	}
	ch := make(chan result, len(entries))
	n := 0
	for _, e := range entries {
		if e.live == nil || !e.cfg.Enabled {
			continue
		}
		n++
		go func(e *entry) {
			start := time.Now()
			cctx, cancel := withTimeout(ctx, 11*time.Second)
			defer cancel()
			list, err := e.live.Live(cctx)
			e.setStatus(err, time.Since(start).Milliseconds())
			if err == nil {
				ch <- result{chans: list}
			} else {
				ch <- result{}
			}
		}(e)
	}
	var all []model.LiveChannel
	if n > 0 {
		// Return what is ready quickly; slow/dead playlists keep warming their
		// cache in the background and appear on the next refresh.
		timer := time.NewTimer(2600 * time.Millisecond)
		defer timer.Stop()
		for i := 0; i < n; i++ {
			select {
			case r := <-ch:
				all = append(all, r.chans...)
			case <-timer.C:
				i = n
			case <-ctx.Done():
				i = n
			}
		}
	}
	// Clean up low-quality IPTV group labels and put public-interest groups
	// (CCTV / 卫视 / 4K / 地方 / 电影 …) first so the unfiltered page opens on
	// recognizable channels instead of random promo lists. Adult channels and
	// their groups are dropped by the shared live filter.
	normGroup := func(g string) string {
		g = strings.TrimSpace(g)
		if g == "" {
			return "其他"
		}
		low := strings.ToLower(g)
		if low == "zonghe" || low == "general" {
			return "综合"
		}
		if low == "undefined" {
			return "其他"
		}
		return g
	}
	filtered := make([]model.LiveChannel, 0, len(all))
	groups := []string{}
	seen := map[string]bool{}
	// Same channel name from several playlists is merged into one entry with
	// multiple stream URLs, so playback can fall back to the next URL.
	byName := map[string]int{}
	for _, c := range all {
		g := normGroup(c.Group)
		if IsAdultLiveChannel(c.Name, g) || IsJunkLiveChannel(c.Name, g) {
			continue
		}
		c.Group = g
		uk := strings.ToLower(strings.TrimSpace(c.Name)) + "|" + strings.ToLower(strings.TrimSpace(c.URL))
		if u, dup := seen["u:"+uk]; dup && u {
			continue
		}
		seen["u:"+uk] = true
		// Same station often appears with tiny naming differences across
		// lists ("CCTV-1 (720p)" vs "CCTV-1 高清"); fold those so every
		// channel carries several fallback stream URLs.
		nk := canonicalChannelName(c.Name)
		if nk == "" {
			nk = "ch:" + uk
		}
		if idx, exists := byName[nk]; exists {
			cur := &filtered[idx]
			dup := false
			for _, u := range cur.URLs {
				if u == c.URL {
					dup = true
					break
				}
			}
			if !dup && c.URL != "" && len(cur.URLs) < 6 {
				cur.URLs = append(cur.URLs, c.URL)
			}
			continue
		}
		ch := c
		if ch.URL != "" {
			ch.URLs = []string{ch.URL}
		}
		byName[nk] = len(filtered)
		filtered = append(filtered, ch)
		if !seen[ch.Group] {
			seen[ch.Group] = true
			groups = append(groups, ch.Group)
		}
	}
	all = filtered
	groupRank := func(g string) int {
		low := strings.ToLower(g)
		switch {
		case strings.Contains(g, "央视") || strings.Contains(low, "cctv"):
			return 1
		case strings.Contains(g, "卫视"):
			return 2
		case strings.Contains(low, "4k") || strings.Contains(low, "8k"):
			return 3
		case strings.Contains(g, "地方"):
			return 4
		case strings.Contains(g, "电影"):
			return 5
		case strings.Contains(g, "纪录"):
			return 6
		case strings.Contains(g, "综合"):
			return 7
		case strings.Contains(g, "新闻") || strings.Contains(low, "news"):
			return 8
		case strings.Contains(g, "体育"):
			return 9
		case strings.Contains(g, "少儿") || strings.Contains(g, "动漫") || strings.Contains(g, "动画"):
			return 10
		case strings.Contains(g, "音乐") || strings.Contains(g, "DJ"):
			return 11
		default:
			return 30
		}
	}
	sort.SliceStable(groups, func(i, j int) bool {
		ri, rj := groupRank(groups[i]), groupRank(groups[j])
		if ri != rj {
			return ri < rj
		}
		return groups[i] < groups[j]
	})
	sort.SliceStable(all, func(i, j int) bool {
		ri, rj := groupRank(all[i].Group), groupRank(all[j].Group)
		if ri != rj {
			return ri < rj
		}
		if all[i].Group != all[j].Group {
			return all[i].Group < all[j].Group
		}
		return all[i].Name < all[j].Name
	})
	out := model.LiveResult{Groups: groups, Channels: all}
	if len(all) > 0 {
		m.liveMu.Lock()
		m.liveCache = out
		m.liveAt = time.Now()
		m.liveMu.Unlock()
		go m.saveLiveCache(out)
	}
	return out, m.Sources()
}

const liveCacheFile = "live_channels.json"

type liveCacheDoc struct {
	SavedAt int64            `json:"savedAt"`
	Filter  string           `json:"filter"`
	Result  model.LiveResult `json:"result"`
}

func (m *Manager) liveCachePath() string {
	if m.st == nil || m.st.Dir() == "" {
		return ""
	}
	return filepath.Join(m.st.Dir(), "cache", liveCacheFile)
}

// loadLiveCache restores the last live channel snapshot from disk so the
// live tab paints instantly after a restart.
func (m *Manager) loadLiveCache() {
	p := m.liveCachePath()
	if p == "" {
		return
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) == 0 {
		return
	}
	var doc liveCacheDoc
	if json.Unmarshal(b, &doc) != nil || len(doc.Result.Channels) == 0 {
		return
	}
	if doc.Filter != safeFilterTag {
		return
	}
	at := time.UnixMilli(doc.SavedAt)
	if time.Since(at) > 7*24*time.Hour {
		return
	}
	chs := make([]model.LiveChannel, 0, len(doc.Result.Channels))
	groups := map[string]bool{}
	for _, ch := range doc.Result.Channels {
		if IsAdultLiveChannel(ch.Name, ch.Group) || IsJunkLiveChannel(ch.Name, ch.Group) {
			continue
		}
		chs = append(chs, ch)
		groups[ch.Group] = true
	}
	if len(chs) == 0 {
		return
	}
	res := doc.Result
	res.Channels = chs
	res.Groups = res.Groups[:0]
	for g := range groups {
		if !IsAdultLiveChannel("", g) && !IsJunkLiveChannel("", g) {
			res.Groups = append(res.Groups, g)
		}
	}
	sort.Strings(res.Groups)
	m.liveMu.Lock()
	m.liveCache = res
	m.liveAt = at
	m.liveMu.Unlock()
}

func (m *Manager) saveLiveCache(res model.LiveResult) {
	p := m.liveCachePath()
	if p == "" || len(res.Channels) == 0 {
		return
	}
	b, err := json.Marshal(liveCacheDoc{SavedAt: time.Now().UnixMilli(), Filter: safeFilterTag, Result: res})
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, p)
	}
}

// ---------- Source management & import ----------

func shortHash(s string) string {
	h := sha1.Sum([]byte(strings.TrimSpace(s)))
	return hex.EncodeToString(h[:])[:8]
}

func sourceKey(kind, api string) string {
	if kind == "m3u" {
		return "live-" + shortHash(api)
	}
	return "cms-" + shortHash(api)
}

func (m *Manager) upsertSource(cfg model.SourceConfig) (model.SourceConfig, bool) {
	list := m.st.Sources()
	cfg.API = strings.TrimSpace(cfg.API)
	norm := normalizeAPI(cfg.API)
	if norm != "" {
		cfg.API = norm
	}
	if cfg.Kind == "" {
		cfg.Kind = "cms"
	}
	if cfg.Kind == "m3u" || cfg.Kind == "live" {
		cfg.Kind = "m3u"
		cfg.Searchable = false
	}
	if cfg.Format == "" {
		cfg.Format = "auto"
	}
	if cfg.Key == "" {
		cfg.Key = sourceKey(cfg.Kind, cfg.API)
	}
	if cfg.Name == "" {
		if u, err := url.Parse(cfg.API); err == nil && u.Host != "" {
			cfg.Name = u.Host
		} else {
			cfg.Name = "未命名片源"
		}
	}
	cfg.Name = strings.TrimSpace(cfg.Name)
	if cfg.AddedAt == 0 {
		cfg.AddedAt = time.Now().Unix()
	}
	for i := range list {
		if list[i].Key == cfg.Key || strings.EqualFold(normalizeAPI(list[i].API), normalizeAPI(cfg.API)) {
			cfg.Key = list[i].Key
			cfg.AddedAt = list[i].AddedAt
			cfg.Preset = list[i].Preset
			list[i] = cfg
			_ = m.st.SetSources(list)
			return cfg, false
		}
	}
	if len(list) >= 600 {
		return cfg, false
	}
	list = append(list, cfg)
	_ = m.st.SetSources(list)
	return cfg, true
}

// AddSourceInput is the payload for POST /api/sources.
type AddSourceInput struct {
	Name       string            `json:"name"`
	API        string            `json:"api"`
	Kind       string            `json:"kind"`
	Format     string            `json:"format"`
	Headers    map[string]string `json:"headers"`
	Searchable *bool             `json:"searchable"`
}

// AddSource validates and persists a single source.
func (m *Manager) AddSource(in AddSourceInput) (model.SourceConfig, bool, error) {
	api := strings.TrimSpace(in.API)
	if api == "" {
		return model.SourceConfig{}, false, errors.New("请填写片源地址")
	}
	if !strings.Contains(api, "://") {
		api = "https://" + api
	}
	u, err := url.Parse(api)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return model.SourceConfig{}, false, errors.New("片源地址必须是有效的 http/https 链接")
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if kind != "m3u" && kind != "live" && kind != "cms" {
		low := strings.ToLower(u.Path)
		if strings.HasSuffix(low, ".m3u") || strings.HasSuffix(low, ".m3u8") || strings.HasSuffix(low, ".txt") {
			kind = "m3u"
		} else {
			kind = "cms"
		}
	}
	if kind == "live" || kind == "m3u" {
		kind = "m3u"
	}
	searchable := true
	if in.Searchable != nil && kind == "cms" {
		searchable = *in.Searchable
	}
	cfg := model.SourceConfig{
		Name: strings.TrimSpace(in.Name), API: api, Kind: kind, Format: strings.ToLower(in.Format),
		Headers: in.Headers, Enabled: true, Searchable: searchable,
	}
	cfg, added := m.upsertSource(cfg)
	m.Reload()
	return cfg, added, nil
}

// RemoveSource deletes an external source by key.
func (m *Manager) RemoveSource(key string) bool {
	list := m.st.Sources()
	out := list[:0]
	removed := false
	for _, s := range list {
		if s.Key == key {
			removed = true
			continue
		}
		out = append(out, s)
	}
	if removed {
		_ = m.st.SetSources(out)
		m.Reload()
	}
	return removed
}

// SetSourceEnabled toggles a source.
func (m *Manager) SetSourceEnabled(key string, enabled bool) bool {
	list := m.st.Sources()
	found := false
	for i := range list {
		if list[i].Key == key {
			list[i].Enabled = enabled
			found = true
		}
	}
	if found {
		_ = m.st.SetSources(list)
		m.Reload()
	}
	return found
}

// ImportReport summarizes a source pack import.
type ImportReport struct {
	Imported int      `json:"imported"`
	Updated  int      `json:"updated"`
	Skipped  int      `json:"skipped"`
	Details  []string `json:"details"`
	Source   string   `json:"source"`
}

// ImportContent auto-detects TVBox JSON, Mujian source packs, M3U playlists
// and single source URLs from a string of text.
func (m *Manager) ImportContent(ctx context.Context, content string) (ImportReport, error) {
	content = strings.TrimSpace(strings.TrimPrefix(content, "\ufeff"))
	if content == "" {
		return ImportReport{}, errors.New("内容为空")
	}
	// A bare URL: fetch it and import whatever it serves.
	if !strings.ContainsAny(content, "\n\r{}#") && (strings.HasPrefix(content, "http://") || strings.HasPrefix(content, "https://")) {
		return m.ImportURL(ctx, content)
	}
	report := ImportReport{Details: []string{}}
	// Inline M3U is rare but valid; a single-source JSON is more common.
	if strings.HasPrefix(content, "#EXTM3U") || strings.Contains(content, "#genre#") {
		return report, errors.New("请先把播放列表保存为 URL，再以订阅地址方式导入")
	}
	body := content
	if !strings.HasPrefix(strings.TrimSpace(body), "{") && !strings.HasPrefix(strings.TrimSpace(body), "[") {
		if dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body)); err == nil && strings.HasPrefix(strings.TrimSpace(string(dec)), "{") {
			body = string(dec)
		}
	}
	var root map[string]any
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return report, fmt.Errorf("无法识别的片源内容: %w", err)
	}
	// 1) Mujian pack {"sources":[...]}
	if arr, ok := root["sources"].([]any); ok {
		report.Source = "mujian"
		for _, x := range arr {
			sm, ok := x.(map[string]any)
			if !ok {
				report.Skipped++
				continue
			}
			in := AddSourceInput{
				Name:   mapStr(sm, "name"),
				API:    mapStr(sm, "api", "url"),
				Kind:   mapStr(sm, "kind", "type"),
				Format: mapStr(sm, "format"),
			}
			if hm, ok := sm["headers"].(map[string]any); ok {
				in.Headers = map[string]string{}
				for k, v := range hm {
					in.Headers[k] = anyString(v)
				}
			}
			cfg, _, err := m.AddSource(in)
			if err != nil {
				report.Skipped++
				report.Details = append(report.Details, fmt.Sprintf("跳过 %s：%v", in.Name, err))
				continue
			}
			if cfg.AddedAt == time.Now().Unix() {
				report.Imported++
			} else {
				report.Updated++
			}
			report.Details = append(report.Details, fmt.Sprintf("已添加 %s（%s）", cfg.Name, cfg.Kind))
		}
		if report.Imported+report.Updated == 0 {
			return report, errors.New("片源包中没有可导入的有效片源")
		}
		return report, nil
	}
	// 2) TVBox config {"sites":[...]}
	if arr, ok := root["sites"].([]any); ok {
		report.Source = "tvbox"
		seenAPI := map[string]bool{}
		for _, x := range arr {
			sm, ok := x.(map[string]any)
			if !ok {
				report.Skipped++
				continue
			}
			typ := mapStr(sm, "type")
			api := strings.TrimSpace(mapStr(sm, "api"))
			name := strings.TrimSpace(mapStr(sm, "name", "key"))
			if api == "" || (!strings.HasPrefix(api, "http://") && !strings.HasPrefix(api, "https://")) {
				report.Skipped++
				continue
			}
			// Only native CMS types 0 (xml) and 1 (json) are supported without a JS/DEX runtime.
			format := "json"
			switch typ {
			case "0":
				format = "xml"
			case "1", "":
				format = "json"
			default:
				report.Skipped++
				report.Details = append(report.Details, fmt.Sprintf("跳过 %s：type %s 爬虫需 JS/DEX 运行时", name, typ))
				continue
			}
			if seenAPI[normalizeAPI(api)] {
				report.Skipped++
				continue
			}
			seenAPI[normalizeAPI(api)] = true
			searchable := true
			if s := mapStr(sm, "searchable"); s == "0" || strings.EqualFold(s, "false") {
				searchable = false
			}
			wasNew := true
			before := len(m.st.Sources())
			cfg, _, err := m.AddSource(AddSourceInput{Name: name, API: api, Kind: "cms", Format: format, Searchable: &searchable})
			if err != nil {
				report.Skipped++
				continue
			}
			after := len(m.st.Sources())
			if after > before {
				wasNew = true
			} else {
				// Distinguish update vs re-import via key existence before AddSource is not tracked;
				// count as updated when the same key already existed in the pre-check.
				wasNew = false
			}
			_ = cfg
			if wasNew {
				report.Imported++
			} else {
				report.Updated++
			}
			report.Details = append(report.Details, fmt.Sprintf("已导入 %s（%s）", cfg.Name, format))
		}
		// Import live playlist if present.
		if lives, ok := root["lives"].([]any); ok {
			for _, x := range lives {
				lm, ok := x.(map[string]any)
				if !ok {
					continue
				}
				u := mapStr(lm, "url")
				if u == "" {
					continue
				}
				_, _, err := m.AddSource(AddSourceInput{Name: mapStr(lm, "name", "group"), API: u, Kind: "m3u"})
				if err == nil {
					report.Imported++
					report.Details = append(report.Details, "已导入直播源 "+mapStr(lm, "name"))
				}
			}
		}
		if report.Imported+report.Updated == 0 {
			if report.Skipped > 0 {
				return report, fmt.Errorf("没有可用的原生 CMS 片源（跳过 %d 条，多为 JS/DEX 爬虫）", report.Skipped)
			}
			return report, errors.New("未在配置中找到 sites 片源")
		}
		m.Reload()
		return report, nil
	}
	// 3) Single source object {"name":...,"api":...}
	if api := mapStr(root, "api", "url"); api != "" {
		report.Source = "single"
		cfg, added, err := m.AddSource(AddSourceInput{Name: mapStr(root, "name"), API: api, Kind: mapStr(root, "kind", "type"), Format: mapStr(root, "format")})
		if err != nil {
			return report, err
		}
		if added {
			report.Imported = 1
		} else {
			report.Updated = 1
		}
		report.Details = append(report.Details, "已添加 "+cfg.Name)
		return report, nil
	}
	return report, errors.New("未识别的源格式：支持 TVBox 配置、幕间源包、单源 JSON 或 M3U 订阅地址")
}

// ImportURL downloads a source pack / TVBox config / M3U URL and imports it.
func (m *Manager) ImportURL(ctx context.Context, rawurl string) (ImportReport, error) {
	rawurl = strings.TrimSpace(rawurl)
	if !strings.HasPrefix(rawurl, "http://") && !strings.HasPrefix(rawurl, "https://") {
		return ImportReport{}, errors.New("订阅地址必须是 http/https 链接")
	}
	ctx, cancel := withTimeout(ctx, 14*time.Second)
	defer cancel()
	raw, _, finalURL, err := fetchBytes(ctx, m.client, rawurl, defaultHeaders(nil), 6<<20)
	if err != nil {
		// Distinguish playlist URLs without fetching huge content.
		low := strings.ToLower(rawurl)
		if strings.HasSuffix(low, ".m3u") || strings.HasSuffix(low, ".m3u8") || strings.HasSuffix(low, ".txt") {
			cfg, added, aerr := m.AddSource(AddSourceInput{Name: "", API: rawurl, Kind: "m3u"})
			if aerr == nil {
				r := ImportReport{Source: "m3u", Details: []string{"已添加直播源 " + cfg.Name}}
				if added {
					r.Imported = 1
				} else {
					r.Updated = 1
				}
				return r, nil
			}
		}
		return ImportReport{}, fmt.Errorf("下载订阅失败: %w", err)
	}
	text := strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
	if strings.HasPrefix(text, "#EXTM3U") || strings.Contains(text, "#genre#") {
		cfg, added, aerr := m.AddSource(AddSourceInput{Name: "", API: finalURL, Kind: "m3u"})
		if aerr != nil {
			return ImportReport{}, aerr
		}
		r := ImportReport{Source: "m3u", Details: []string{"已添加直播源 " + cfg.Name}}
		if added {
			r.Imported = 1
		} else {
			r.Updated = 1
		}
		return r, nil
	}
	// Otherwise import as JSON content. Avoid recursive URL detection.
	if !strings.HasPrefix(text, "{") && !strings.HasPrefix(text, "[") {
		// Maybe base64-encoded config.
		if dec, derr := base64.StdEncoding.DecodeString(text); derr == nil && strings.HasPrefix(strings.TrimSpace(string(dec)), "{") {
			text = string(dec)
		}
	}
	report, err := m.ImportContent(ctx, text)
	if err == nil {
		// Remember the subscription URL for provenance only when it's a single external pack.
		report.Details = append(report.Details, "订阅来源："+finalURL)
	}
	return report, err
}

// TestSource probes a source configuration without adding it.
func (m *Manager) TestSource(ctx context.Context, in AddSourceInput) (int64, string, error) {
	in.API = normalizeAPI(in.API)
	return TestConnectivity(ctx, m.client, in.API, strings.ToLower(in.Format), in.Headers)
}

// ReadLimited is a helper for handlers that need raw bodies.
func ReadLimited(r io.Reader, max int64) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, max))
}
