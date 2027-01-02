package source

import (
	"context"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"mujian/internal/store"
)

// TestLiveProbeNewCandidates is an opt-in network audit of the v1.0.9 source
// additions. Run with CATTV_LIVE_PROBE=1 go test ./internal/source -run LiveProbe -v
func TestLiveProbeNewCandidates(t *testing.T) {
	if os.Getenv("CATTV_LIVE_PROBE") != "1" {
		t.Skip("set CATTV_LIVE_PROBE=1 to run the live source probe")
	}
	m := &Manager{client: &http.Client{Timeout: 25 * time.Second}}
	var cands []vodCandidate
	for _, e := range presetVODSources {
		if strings.Contains(e.URL, "bfzy2.tv") || strings.Contains(e.URL, "apibfzy.com") ||
			strings.Contains(e.URL, "yyzy-tv.vip") || strings.Contains(e.URL, "iqiyizyapi.com") {
			cands = append(cands, vodCandidate{name: e.Name, api: normalizeAPI(e.URL), format: "json", searchable: true, group: e.Group})
		}
	}
	for _, e := range presetAnimeSources {
		cands = append(cands, vodCandidate{name: e.Name, api: normalizeAPI(e.URL), format: "json", searchable: true, group: e.Group, anime: true})
	}
	res := make([]vodProbe, len(cands))
	var wg sync.WaitGroup
	for i := range cands {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			res[i] = m.probeCandidate(ctx, cands[i])
		}(i)
	}
	wg.Wait()
	for _, p := range res {
		t.Logf("probe %-10s ok=%v clean=%v reason=%q latency=%v items=%d",
			p.cand.name, p.ok, p.clean, p.reason, p.latency.Round(time.Millisecond), p.items)
	}
}

// TestLiveSyncPresetsDryRun runs the full curated-sync in a throwaway store and
// prints which sources / playlists the selection policy would keep.
// CATTV_LIVE_PROBE=1 go test ./internal/source -run LiveSyncPresetsDryRun -v -timeout 200s
func TestLiveSyncPresetsDryRun(t *testing.T) {
	if os.Getenv("CATTV_LIVE_PROBE") != "1" {
		t.Skip("set CATTV_LIVE_PROBE=1 to run the live preset sync")
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(st, &http.Client{Timeout: 30 * time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 170*time.Second)
	defer cancel()
	status, err := m.SyncPresets(ctx, true)
	if err != nil {
		t.Fatalf("SyncPresets: %v", err)
	}
	t.Logf("state=%s vod=%d anime=%d backup=%d live=%d skipped=%d",
		status.State, status.TotalPresetVOD, status.TotalPresetAnime, status.BackupVOD, status.TotalPresetLive, status.Skipped)
	for _, d := range status.Details {
		t.Logf("detail: %s", d)
	}
	for _, c := range m.SourceConfigs() {
		t.Logf("cfg enabled=%-5v anime=%-5v kind=%-3s %-14s %s", c.Enabled, c.Anime, c.Kind, c.Name, c.API)
	}
}
