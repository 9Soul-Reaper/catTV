package source

import (
	"testing"
	"time"

	"mujian/internal/model"
)

func TestDedupPresetGroupsPicksFastestMirror(t *testing.T) {
	mk := func(key, api string, enabled, preset bool, state string, lat int64) *entry {
		return &entry{
			cfg:    model.SourceConfig{Key: key, Name: key, Kind: "cms", API: api, Enabled: enabled, Preset: preset, Searchable: true},
			status: model.SourceStatus{Key: key, State: state, LatencyMs: lat},
		}
	}
	a := mk("a", "https://360zy.com/api.php/provide/vod/", true, true, "ready", 900)
	b := mk("b", "https://360zyzz.com/api.php/provide/vod/", true, true, "ready", 300)
	c := mk("c", "https://api.ffzyapi.com/api.php/provide/vod/", true, true, "ready", 500)
	custom := mk("u", "https://example.com/api.php/provide/vod/", true, false, "ready", 100)
	live := &entry{cfg: model.SourceConfig{Key: "m", Name: "m", Kind: "m3u", API: "https://x.example/y.m3u", Enabled: true}}

	keys := func(in []*entry) []string {
		out := make([]string, 0, len(in))
		for _, e := range in {
			out = append(out, e.cfg.Key)
		}
		return out
	}
	got := keys(dedupPresetGroups([]*entry{a, b, c, custom, live}))
	want := []string{"b", "c", "u", "m"}
	if len(got) != len(want) {
		t.Fatalf("keys = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("keys = %v, want %v", got, want)
		}
	}

	// Fastest mirror open-circuit: the healthy mirror serves the group instead.
	b.failures, b.downUntil = 2, time.Now().Add(time.Minute)
	if got = keys(dedupPresetGroups([]*entry{a, b, c})); len(got) != 2 || got[0] != "a" || got[1] != "c" {
		t.Fatalf("down fallback keys = %v, want [a c]", got)
	}
	// Every mirror down: group is skipped entirely, other groups stay.
	a.failures, a.downUntil = 2, time.Now().Add(time.Minute)
	if got = keys(dedupPresetGroups([]*entry{a, b})); len(got) != 0 {
		t.Fatalf("all-down group returned %v", got)
	}
}
