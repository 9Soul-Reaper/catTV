package source

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mujian/internal/model"
	"mujian/internal/store"
)

type fakeAdapter struct {
	key   string
	delay time.Duration
	items []model.MediaItem
	err   error
	calls int32
}

func (f *fakeAdapter) Key() string  { return f.key }
func (f *fakeAdapter) Name() string { return f.key + "源" }
func (f *fakeAdapter) Kind() string { return "cms" }

func (f *fakeAdapter) Home(context.Context) ([]model.Section, error) { return nil, nil }
func (f *fakeAdapter) Browse(context.Context, string, string) (model.BrowseResult, error) {
	return model.BrowseResult{}, nil
}
func (f *fakeAdapter) Detail(context.Context, string) (*model.Detail, error) { return nil, nil }

func (f *fakeAdapter) Search(ctx context.Context, q string) ([]model.MediaItem, error) {
	atomic.AddInt32(&f.calls, 1)
	if f.err != nil {
		return nil, f.err
	}
	if f.delay <= 0 {
		return f.items, nil
	}
	select {
	case <-time.After(f.delay):
		return f.items, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func newSearchTestManager(t *testing.T, adapters ...*fakeAdapter) *Manager {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	m := &Manager{st: st}
	for _, a := range adapters {
		m.entries = append(m.entries, &entry{
			cfg: model.SourceConfig{Key: a.key, Name: a.Name(), Kind: "cms", Enabled: true, Searchable: true},
			adapter: a,
		})
	}
	return m
}

func collectSearch(t *testing.T, m *Manager, q string) ([]model.SearchSourceResult, time.Duration) {
	t.Helper()
	start := time.Now()
	var out []model.SearchSourceResult
	for ev := range m.StreamSearch(context.Background(), q) {
		out = append(out, ev)
	}
	return out, time.Since(start)
}

func TestStreamSearchCutsSlowSourcesAtWindow(t *testing.T) {
	old := searchWindowOverride
	searchWindowOverride = 250 * time.Millisecond
	defer func() { searchWindowOverride = old }()

	fast := &fakeAdapter{key: "fast", delay: 5 * time.Millisecond, items: []model.MediaItem{{ID: "fast:1", Source: "fast", VodID: "1", Title: "测试片"}}}
	slow := &fakeAdapter{key: "slow", delay: 3 * time.Second, items: []model.MediaItem{{ID: "slow:1", Source: "slow", VodID: "1", Title: "测试片"}}}
	m := newSearchTestManager(t, fast, slow)

	evs, took := collectSearch(t, m, "测试片")
	if took > 900*time.Millisecond {
		t.Fatalf("search took %v, want <= ~window (250ms) + slack", took)
	}
	sawFast := false
	for _, ev := range evs {
		if ev.Source == "fast" && len(ev.Items) == 1 {
			sawFast = true
		}
		if ev.Source == "slow" && len(ev.Items) > 0 {
			t.Fatalf("slow source result should have been cancelled, got %+v", ev)
		}
	}
	if !sawFast {
		t.Fatalf("fast source result missing: %+v", evs)
	}
	// A window deadline must not trip the breaker or mark the source down.
	for _, e := range m.entries {
		if e.cfg.Key != "slow" {
			continue
		}
		st := e.getStatus()
		if st.Error != "" || st.State == "error" || st.State == "down" || st.Failures != 0 {
			t.Fatalf("timeout recorded as failure: %+v", st)
		}
		if e.isDown() {
			t.Fatal("slow source was parked by a search deadline")
		}
	}
}

func TestStreamSearchCacheReplaysInstantly(t *testing.T) {
	old := searchWindowOverride
	searchWindowOverride = 200 * time.Millisecond
	defer func() { searchWindowOverride = old }()

	fast := &fakeAdapter{key: "fast", delay: 5 * time.Millisecond, items: []model.MediaItem{{ID: "fast:1", Source: "fast", VodID: "1", Title: "缓存测试"}}}
	m := newSearchTestManager(t, fast)

	first, _ := collectSearch(t, m, "缓存测试")
	if len(first) == 0 {
		t.Fatal("first search returned nothing")
	}
	callsAfterFirst := atomic.LoadInt32(&fast.calls)

	// Same query, different case/whitespace: must hit the cache.
	second, took := collectSearch(t, m, "  缓存测试 ")
	if took > 60*time.Millisecond {
		t.Fatalf("cached replay took %v", took)
	}
	if got := atomic.LoadInt32(&fast.calls); got != callsAfterFirst {
		t.Fatalf("cache miss: adapter calls %d -> %d", callsAfterFirst, got)
	}
	if len(second) != len(first) {
		t.Fatalf("cached events = %d, want %d", len(second), len(first))
	}
	// A different query must still hit the network.
	_, _ = collectSearch(t, m, "另一个片名")
	if got := atomic.LoadInt32(&fast.calls); got != callsAfterFirst+1 {
		t.Fatalf("different query reused cache: calls=%d", got)
	}
}

func TestStreamSearchSingleFlight(t *testing.T) {
	old := searchWindowOverride
	searchWindowOverride = 800 * time.Millisecond
	defer func() { searchWindowOverride = old }()

	a := &fakeAdapter{key: "a", delay: 150 * time.Millisecond, items: []model.MediaItem{{ID: "a:1", Source: "a", VodID: "1", Title: "同飞测试"}}}
	m := newSearchTestManager(t, a)
	var wg sync.WaitGroup
	out := make([][]model.SearchSourceResult, 2)
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			for ev := range m.StreamSearch(context.Background(), "同飞测试") {
				out[i] = append(out[i], ev)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if calls := atomic.LoadInt32(&a.calls); calls != 1 {
		t.Fatalf("adapter calls = %d, want 1 (single-flight)", calls)
	}
	for i, evs := range out {
		if len(evs) == 0 || len(evs[0].Items) == 0 {
			t.Fatalf("caller %d got no results: %+v", i, evs)
		}
	}
}

func TestStreamSearchFastErrorStillReportedAndCountsFailure(t *testing.T) {
	old := searchWindowOverride
	searchWindowOverride = 300 * time.Millisecond
	defer func() { searchWindowOverride = old }()

	bad := &fakeAdapter{key: "bad", err: errors.New("connection refused")}
	m := newSearchTestManager(t, bad)
	evs, _ := collectSearch(t, m, "任意片")
	if len(evs) != 1 || evs[0].Error == "" {
		t.Fatalf("fast source error not reported: %+v", evs)
	}
	if m.entries[0].failures != 1 {
		t.Fatalf("fast source failure not counted: %d", m.entries[0].failures)
	}
}

func TestStoreMigratesOldSearchTimeout(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Settings().SearchTimeoutMs; got != 2200 {
		t.Fatalf("default SearchTimeoutMs = %d, want 2200", got)
	}
	if _, err := st.UpdateSettings(map[string]any{"searchTimeoutMs": 9000}); err != nil {
		t.Fatal(err)
	}
	if got := st.Settings().SearchTimeoutMs; got != 2200 {
		t.Fatalf("out-of-range SearchTimeoutMs = %d, want 2200", got)
	}
	if _, err := st.UpdateSettings(map[string]any{"searchTimeoutMs": 3000}); err != nil {
		t.Fatal(err)
	}
	if got := st.Settings().SearchTimeoutMs; got != 3000 {
		t.Fatalf("saved SearchTimeoutMs = %d, want 3000", got)
	}
}
