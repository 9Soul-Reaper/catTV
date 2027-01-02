package source

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"mujian/internal/model"
)

// auditSlowProbe is the search-latency ceiling for an enabled catalogue. A
// source slower than this on the built-in probe query is replaced when a
// faster healthy candidate is available: during a 2.2 s search window a 3 s
// source never contributes anything, so it is effectively dead weight.
const auditSlowProbe = 2 * time.Second

// AuditReplacement records one automatic swap for the API/report.
type AuditReplacement struct {
	From     string `json:"from"`
	FromAPI  string `json:"fromApi"`
	To       string `json:"to"`
	ToAPI    string `json:"toApi"`
	Reason   string `json:"reason"`
	LatencyM int64  `json:"latencyMs"`
}

// AuditReport summarizes one source audit pass.
type AuditReport struct {
	Checked  int                `json:"checked"`
	Replaced []AuditReplacement `json:"replaced"`
	Disabled []string           `json:"disabled"`
	Enabled  int                `json:"enabled"`
	Backup   int                `json:"backup"`
	TookMs   int64              `json:"tookMs"`
}

type auditActive struct {
	idx  int
	cfg  model.SourceConfig
	pr   vodProbe
	host string
	grp  string
}

// presetGroupForAPI resolves the sharing group for a catalogue API.
func presetGroupForAPI(api string) string {
	norm := strings.ToLower(normalizeAPI(api))
	for _, p := range presetVODSources {
		if strings.ToLower(normalizeAPI(p.URL)) == norm {
			return p.Group
		}
	}
	for _, p := range presetAnimeSources {
		if strings.ToLower(normalizeAPI(p.URL)) == norm {
			return p.Group
		}
	}
	if u, err := url.Parse(api); err == nil && u.Hostname() != "" {
		return strings.ToLower(u.Hostname())
	}
	return norm
}

func apiHost(api string) string {
	if u, err := url.Parse(strings.TrimSpace(api)); err == nil {
		return strings.ToLower(u.Hostname())
	}
	return ""
}

// pickAuditReplacement returns the best healthy candidate from a latency-sorted
// pool, skipping hosts/groups that are already in use. For a slow (but alive)
// source only a meaningfully faster candidate counts.
func pickAuditReplacement(cur vodProbe, pool []vodProbe, usedHost, usedGroup map[string]bool) (vodProbe, bool) {
	return pickAuditReplacementFor(cur, pool, usedHost, usedGroup, false)
}

// pickAuditReplacementFor is pickAuditReplacement restricted to candidates of
// the same class: a general VOD slot only accepts general catalogues and an
// anime slot only accepts anime catalogues.
func pickAuditReplacementFor(cur vodProbe, pool []vodProbe, usedHost, usedGroup map[string]bool, wantAnime bool) (vodProbe, bool) {
	for _, p := range pool {
		if !p.ok || p.cand.api == "" || p.cand.anime != wantAnime {
			continue
		}
		h := apiHost(p.cand.api)
		g := p.cand.group
		if g == "" {
			g = h
		}
		if h == "" || usedHost[h] || (g != "" && usedGroup[g]) {
			continue
		}
		// Slow sources: only accept a candidate that is at least 300 ms faster.
		if cur.ok && p.latency+300*time.Millisecond >= cur.latency {
			continue
		}
		return p, true
	}
	return vodProbe{}, false
}

// AuditSources probes every enabled preset CMS source, disables the ones that
// no longer answer (or are too slow to ever land inside the search window) and
// swaps in a healthy, faster replacement from the standby/whitelist pool.
func (m *Manager) AuditSources(ctx context.Context) (AuditReport, error) {
	rep := AuditReport{Replaced: []AuditReplacement{}, Disabled: []string{}}
	start := time.Now()

	m.presetMu.Lock()
	syncing := m.presetRunning
	m.presetMu.Unlock()
	if syncing {
		return rep, errors.New("正在同步片源，请稍后再巡检")
	}
	m.auditMu.Lock()
	if m.auditRunning {
		m.auditMu.Unlock()
		return rep, errors.New("巡检已在进行中")
	}
	m.auditRunning = true
	m.auditMu.Unlock()
	defer func() {
		m.auditMu.Lock()
		m.auditRunning = false
		m.auditMu.Unlock()
	}()

	list := m.st.Sources()
	var active []auditActive
	for i, c := range list {
		if c.Preset && c.Kind == "cms" && c.Enabled {
			active = append(active, auditActive{
				idx: i, cfg: c, host: apiHost(c.API), grp: presetGroupForAPI(c.API),
			})
		}
	}
	rep.Checked = len(active)
	if len(active) == 0 {
		return rep, errors.New("没有启用的内置点播源")
	}

	// ---------- 1) probe enabled sources in parallel ----------
	var wg sync.WaitGroup
	sem := make(chan struct{}, 5)
	for i := range active {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			pctx, cancel := context.WithTimeout(ctx, 24*time.Second)
			defer cancel()
			active[i].pr = m.probeCandidate(pctx, vodCandidate{
				name: active[i].cfg.Name, api: normalizeAPI(active[i].cfg.API),
				format: active[i].cfg.Format, searchable: true, group: active[i].grp,
				anime: active[i].cfg.Anime,
			})
		}(i)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return rep, ctx.Err()
	}

	// ---------- 2) classify ----------
	usedHost := map[string]bool{}
	usedGroup := map[string]bool{}
	var needs []int // indices into active, dead first then slow
	var deadIdx, slowIdx []int
	for i := range active {
		pr := active[i].pr
		if !pr.ok {
			deadIdx = append(deadIdx, i)
			continue
		}
		if pr.latency > auditSlowProbe {
			slowIdx = append(slowIdx, i)
			continue
		}
		if active[i].host != "" {
			usedHost[active[i].host] = true
		}
		if active[i].grp != "" {
			usedGroup[active[i].grp] = true
		}
	}
	sort.SliceStable(slowIdx, func(a, b int) bool { return active[slowIdx[a]].pr.latency > active[slowIdx[b]].pr.latency })
	needs = append(needs, deadIdx...)
	needs = append(needs, slowIdx...)

	// ---------- 3) build replacement pool ----------
	present := map[string]bool{}
	for _, c := range list {
		present[strings.ToLower(normalizeAPI(c.API))] = true
	}
	var pool []vodCandidate
	seen := map[string]bool{}
	addPool := func(name, api, group string, anime bool) {
		low := strings.ToLower(normalizeAPI(api))
		if low == "" || seen[low] || present[low] {
			return
		}
		seen[low] = true
		if group == "" {
			group = presetGroupForAPI(api)
		}
		pool = append(pool, vodCandidate{name: name, api: normalizeAPI(api), format: "json", searchable: true, group: group, anime: anime})
	}
	// 3a) standby preset entries already stored (probed in an earlier sync).
	for _, c := range list {
		if c.Preset && c.Kind == "cms" && !c.Enabled {
			addPool(c.Name, c.API, presetGroupForAPI(c.API), c.Anime)
		}
	}
	// 3b) whitelist catalogues not present in this install yet.
	for _, p := range presetVODSources {
		if !nameLooksClean(p.Name) {
			continue
		}
		low := strings.ToLower(normalizeAPI(p.URL))
		if present[low] || seen[low] {
			continue
		}
		// Skip candidates whose host/group is already served by a kept source.
		h := apiHost(p.URL)
		if usedHost[h] || usedGroup[p.Group] {
			continue
		}
		addPool(p.Name, p.URL, p.Group, false)
	}
	for _, p := range presetAnimeSources {
		if !nameLooksClean(p.Name) {
			continue
		}
		low := strings.ToLower(normalizeAPI(p.URL))
		if present[low] || seen[low] {
			continue
		}
		h := apiHost(p.URL)
		if usedHost[h] || usedGroup[p.Group] {
			continue
		}
		addPool(p.Name, p.URL, p.Group, true)
	}

	poolProbes := make([]vodProbe, 0, len(pool))
	if len(needs) > 0 && len(pool) > 0 {
		poolProbes = make([]vodProbe, len(pool))
		var pwg sync.WaitGroup
		psem := make(chan struct{}, 5)
		for i := range pool {
			pwg.Add(1)
			go func(i int) {
				defer pwg.Done()
				select {
				case psem <- struct{}{}:
				case <-ctx.Done():
					return
				}
				defer func() { <-psem }()
				pctx, cancel := context.WithTimeout(ctx, 24*time.Second)
				defer cancel()
				poolProbes[i] = m.probeCandidate(pctx, pool[i])
			}(i)
		}
		pwg.Wait()
		// Healthy first, clean first, then fastest.
		sort.SliceStable(poolProbes, func(i, j int) bool {
			a, b := poolProbes[i], poolProbes[j]
			if a.ok != b.ok {
				return a.ok
			}
			if a.ok && a.clean != b.clean {
				return a.clean
			}
			return a.latency < b.latency
		})
	}

	// ---------- 4) apply swaps ----------
	next := append([]model.SourceConfig{}, list...)
	indexOfAPI := func(api string) int {
		low := strings.ToLower(normalizeAPI(api))
		for i := range next {
			if strings.ToLower(normalizeAPI(next[i].API)) == low {
				return i
			}
		}
		return -1
	}
	changed := false
	for _, ai := range needs {
		if ctx.Err() != nil {
			break
		}
		a := active[ai]
		// Look up the current entry by key (indices stay valid because we only
		// mutate entries and append).
		if a.idx < 0 || a.idx >= len(next) {
			continue
		}
		cand, ok := pickAuditReplacementFor(a.pr, poolProbes, usedHost, usedGroup, a.cfg.Anime)
		reason := "无响应"
		if a.pr.ok {
			reason = "响应过慢"
		} else if a.pr.reason != "" {
			reason = a.pr.reason
		}
		if !ok {
			if a.pr.ok {
				// Slow but alive and no faster replacement: keep it.
				continue
			}
			// Dead with no healthy replacement: disable it rather than letting
			// every search wait on a catalogue that never answers.
			next[a.idx].Enabled = false
			rep.Disabled = append(rep.Disabled, a.cfg.Name)
			changed = true
			if a.host != "" {
				usedHost[a.host] = false
			}
			continue
		}
		// Disable the failed/slow source.
		next[a.idx].Enabled = false
		changed = true
		// Enable the replacement (existing standby row or append a new one).
		ri := indexOfAPI(cand.cand.api)
		var repKey string
		if ri >= 0 {
			next[ri].Enabled = true
			next[ri].Preset = true
			next[ri].Anime = next[ri].Anime || cand.cand.anime
			if next[ri].Name == "" {
				next[ri].Name = cand.cand.name
			}
			repKey = next[ri].Key
		} else {
			api := normalizeAPI(cand.cand.api)
			repKey = presetKey("preset-cms", api)
			// Guard against a key collision (e.g. an entry whose API was edited
			// by hand keeps the hash of its old URL).
			for _, c := range next {
				if strings.EqualFold(c.Key, repKey) {
					repKey = presetKey("preset-cms", api+"#"+cand.cand.name)
				}
			}
			next = append(next, model.SourceConfig{
				Key: repKey, Name: cand.cand.name, Kind: "cms", API: api, Format: "json",
				Enabled: true, Searchable: true, AddedAt: time.Now().Unix(), Preset: true, Anime: cand.cand.anime,
			})
		}
		h := apiHost(cand.cand.api)
		if h != "" {
			usedHost[h] = true
		}
		if g := cand.cand.group; g != "" {
			usedGroup[g] = true
		} else if h != "" {
			usedGroup[h] = true
		}
		rep.Replaced = append(rep.Replaced, AuditReplacement{
			From: a.cfg.Name, FromAPI: a.cfg.API,
			To: cand.cand.name, ToAPI: cand.cand.api,
			Reason: reason, LatencyM: cand.latency.Milliseconds(),
		})
		_ = repKey
	}

	if changed {
		if err := m.st.SetSources(dedupeSourceConfigs(next)); err != nil {
			return rep, err
		}
		m.Reload()
		// Seed status/latency for the freshly promoted sources.
		for _, rp := range rep.Replaced {
			key := presetKey("preset-cms", rp.ToAPI)
			if e := m.find(key); e != nil {
				e.setStatus(nil, rp.LatencyM)
			}
		}
	}

	// ---------- 5) persist status ----------
	st := m.PresetStatus()
	enabledVOD, enabledAnime, backupVOD, live := 0, 0, 0, 0
	for _, c := range m.st.Sources() {
		if !c.Preset {
			continue
		}
		if c.Kind == "m3u" {
			live++
		} else if c.Anime {
			if c.Enabled {
				enabledAnime++
			} else {
				backupVOD++
			}
		} else if c.Enabled {
			enabledVOD++
		} else {
			backupVOD++
		}
	}
	st.TotalPresetVOD, st.TotalPresetAnime, st.BackupVOD, st.TotalPresetLive = enabledVOD, enabledAnime, backupVOD, live
	st.AuditedAt = time.Now().Unix()
	st.UpdatedAt = time.Now().UnixMilli()
	if st.State == "" || st.State == "idle" {
		st.State = "done"
	}
	line := fmt.Sprintf("自动巡检：检测 %d 个启用源，替换 %d 个、停用 %d 个，当前启用 %d 个点播源 + %d 个番剧源",
		rep.Checked, len(rep.Replaced), len(rep.Disabled), enabledVOD, enabledAnime)
	if len(rep.Replaced) > 0 {
		pairs := make([]string, 0, len(rep.Replaced))
		for _, rp := range rep.Replaced {
			to := rp.To
			if to == rp.From {
				to = to + "(" + apiHost(rp.ToAPI) + ")"
			}
			pairs = append(pairs, rp.From+" → "+to+"（"+rp.Reason+"）")
		}
		line += "：" + strings.Join(pairs, "；")
	}
	if len(rep.Disabled) > 0 {
		line += "；停用 " + strings.Join(rep.Disabled, "、")
	}
	st.Details = append([]string{line}, st.Details...)
	if len(st.Details) > 24 {
		st.Details = st.Details[:24]
	}
	_ = m.st.SavePreset(st)

	rep.Enabled = enabledVOD
	rep.Backup = backupVOD
	rep.TookMs = time.Since(start).Milliseconds()
	return rep, nil
}

// StartSourceAudit launches AuditSources in the background (manual trigger).
func (m *Manager) StartSourceAudit() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		_, _ = m.AuditSources(ctx)
	}()
}

// AutoAuditSources runs a background audit shortly after launch when the last
// audit is older than 12 hours, then checks every two hours for the lifetime
// of the process. Sync itself counts as a fresh audit (it already probed
// every candidate), so a fresh install never starts with an audit pass.
func (m *Manager) AutoAuditSources() {
	if m == nil || m.st == nil {
		return
	}
	go func() {
		// Let the startup sync (if any) finish before auditing.
		for i := 0; i < 30; i++ {
			time.Sleep(4 * time.Second)
			m.presetMu.Lock()
			running := m.presetRunning
			m.presetMu.Unlock()
			if !running {
				break
			}
		}
		// Give the first home load / search a moment before consuming bandwidth.
		time.Sleep(12 * time.Second)
		m.maybeAutoAudit()
		t := time.NewTicker(2 * time.Hour)
		defer t.Stop()
		for range t.C {
			m.maybeAutoAudit()
		}
	}()
}

func (m *Manager) maybeAutoAudit() {
	st := m.PresetStatus()
	if st.State != "done" {
		return
	}
	if st.AuditedAt > 0 && time.Since(time.Unix(st.AuditedAt, 0)) < 12*time.Hour {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_, _ = m.AuditSources(ctx)
}
