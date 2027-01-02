package source

import (
	"testing"
	"time"

	"mujian/internal/model"
)

func candProbe(name, api string, ok bool, lat time.Duration) vodProbe {
	return vodProbe{cand: vodCandidate{name: name, api: api, group: presetGroupForAPI(api)}, ok: ok, clean: ok, latency: lat}
}

func TestPickAuditReplacementSkipsUsedHostAllowsGroupMirror(t *testing.T) {
	cur := vodProbe{ok: false}
	pool := []vodProbe{
		candProbe("已启用", "https://api.ffzyapi.com/api.php/provide/vod/", true, 100*time.Millisecond),
		candProbe("同组", "https://360zyzz.com/api.php/provide/vod/", true, 150*time.Millisecond),
		candProbe("可用", "https://api.zuidapi.com/api.php/provide/vod/", true, 400*time.Millisecond),
	}
	usedHost := map[string]bool{"api.ffzyapi.com": true}
	usedGroup := map[string]bool{"ffzy": true, "360": true}
	// A host already enabled is never picked twice, but a same-group mirror on
	// another host is a valid stand-in (query-time group de-duplication keeps
	// fan-out at one request per group).
	got, ok := pickAuditReplacement(cur, pool, usedHost, usedGroup)
	if !ok || got.cand.name != "同组" {
		t.Fatalf("pick = %+v, %v; want 同组", got.cand, ok)
	}
}

func TestPickAuditReplacementSlowNeedsFaster(t *testing.T) {
	cur := vodProbe{ok: true, latency: 2400 * time.Millisecond}
	pool := []vodProbe{
		candProbe("略快", "https://360zyzz.com/api.php/provide/vod/", true, 2200*time.Millisecond),
		candProbe("快", "https://api.zuidapi.com/api.php/provide/vod/", true, 700*time.Millisecond),
	}
	got, ok := pickAuditReplacement(cur, pool, map[string]bool{}, map[string]bool{})
	if !ok || got.cand.name != "快" {
		t.Fatalf("slow source should pick 快, got %+v %v", got.cand, ok)
	}
	// Dead source accepts any healthy candidate (latency irrelevant).
	gotDead, okDead := pickAuditReplacement(vodProbe{ok: false}, pool[:1], map[string]bool{}, map[string]bool{})
	if !okDead || gotDead.cand.name != "略快" {
		t.Fatalf("dead source pick = %+v %v", gotDead.cand, okDead)
	}
	// No faster candidate → no swap for a slow (still alive) source.
	if _, ok := pickAuditReplacement(cur, pool[:1], map[string]bool{}, map[string]bool{}); ok {
		t.Fatalf("slow source swapped to a 2.2 s source")
	}
}

func TestPickAuditReplacementIgnoresFailedCandidates(t *testing.T) {
	pool := []vodProbe{
		{cand: vodCandidate{name: "坏", api: "https://sdzyapi.com/api.php/provide/vod/"}, ok: false},
		candProbe("好", "https://api.zuidapi.com/api.php/provide/vod/", true, 500*time.Millisecond),
	}
	got, ok := pickAuditReplacement(vodProbe{ok: false}, pool, map[string]bool{}, map[string]bool{})
	if !ok || got.cand.name != "好" {
		t.Fatalf("pick = %+v %v", got.cand, ok)
	}
}

func TestAuditSlowThresholdAndGroups(t *testing.T) {
	if presetGroupForAPI("https://360zy.com/api.php/provide/vod/") != "360" {
		t.Fatalf("group lookup failed")
	}
	if auditSlowProbe != 2*time.Second {
		t.Fatalf("auditSlowProbe = %v", auditSlowProbe)
	}
	if apiHost("https://api.ffzyapi.com/api.php/provide/vod/") != "api.ffzyapi.com" {
		t.Fatalf("apiHost failed")
	}
	_ = model.SourceConfig{}
}

func TestPickAuditReplacementKeepsSourceClass(t *testing.T) {
	general := vodProbe{cand: vodCandidate{name: "综合", api: "https://a.example/api.php/provide/vod/", group: "a"}, ok: true, clean: true, latency: 300 * time.Millisecond}
	anime := vodProbe{cand: vodCandidate{name: "番剧", api: "https://b.example/api.php/provide/vod/", group: "b", anime: true}, ok: true, latency: 400 * time.Millisecond}
	pool := []vodProbe{general, anime}
	got, ok := pickAuditReplacementFor(vodProbe{ok: false}, pool, map[string]bool{}, map[string]bool{}, true)
	if !ok || got.cand.name != "番剧" {
		t.Fatalf("anime slot picked %+v %v, want 番剧", got.cand, ok)
	}
	got2, ok2 := pickAuditReplacement(vodProbe{ok: false}, pool, map[string]bool{}, map[string]bool{})
	if !ok2 || got2.cand.name != "综合" {
		t.Fatalf("general slot picked %+v %v, want 综合", got2.cand, ok2)
	}
	if got3, ok3 := pickAuditReplacement(vodProbe{ok: false}, pool[:0], map[string]bool{}, map[string]bool{}); ok3 {
		t.Fatalf("empty pool returned %+v", got3)
	}
}
