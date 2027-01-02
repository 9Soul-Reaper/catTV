package source

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"mujian/internal/model"
)

// PresetVersion bumps whenever the bundled pack list or selection policy
// changes, so existing installs refresh their curated sources on next launch.
const PresetVersion = 10

// maxPresetVOD is the number of curated on-demand sources kept enabled after
// probing. The pool is much larger than the cap; only the fastest healthy
// entries are enabled so 15 sources stay responsive.
const maxPresetVOD = 18

// maxBackupVOD is how many extra healthy candidates are kept disabled as a
// warm standby pool. When an active source trips the circuit breaker the
// manager promotes one of these automatically (see healDownSource).
const maxBackupVOD = 5

// maxPresetLive is the number of public IPTV playlists kept enabled.
const maxPresetLive = 10

type presetEntry struct {
	Name  string
	URL   string
	Group string // mirrors sharing one catalogue; only one is enabled
}

// presetVODSources is a hand-picked shortlist of Apple CMS catalogues. Every
// entry is re-probed on sync; dead ones fall out automatically and the fastest
// healthy 15 are enabled (one per Group), the next 3 stay as disabled backup.
var presetVODSources = []presetEntry{
	{Name: "非凡影视", URL: "https://api.ffzyapi.com/api.php/provide/vod/", Group: "ffzy"},
	{Name: "红牛资源", URL: "https://www.hongniuzy2.com/api.php/provide/vod/", Group: "hongniu"},
	{Name: "虎牙资源", URL: "https://www.huyaapi.com/api.php/provide/vod/from/hym3u8", Group: "huya"},
	{Name: "360影视", URL: "https://360zyzz.com/api.php/provide/vod/", Group: "360"},
	{Name: "360影视", URL: "https://360zy.com/api.php/provide/vod/", Group: "360"},
	{Name: "金鹰资源", URL: "https://jyzyapi.com/api.php/provide/vod/", Group: "jinying"},
	{Name: "百度资源", URL: "https://api.apibdzy.com/api.php/provide/vod/", Group: "baidu"},
	{Name: "光速资源", URL: "https://api.guangsuapi.com/api.php/provide/vod/", Group: "guangsu"},
	{Name: "魔都资源", URL: "https://mdzyapi.com/api.php/provide/vod/", Group: "modu"},
	{Name: "如意资源", URL: "https://cj.rycjapi.com/api.php/provide/vod/", Group: "ruyi"},
	{Name: "如意资源", URL: "https://cj.rytvapi.com/api.php/provide/vod/", Group: "ruyi"},
	{Name: "如意资源", URL: "https://bycj.rytvapi.com/api.php/provide/vod/", Group: "ruyi"},
	{Name: "豪华资源", URL: "https://hhzyapi.com/api.php/provide/vod/", Group: "haohua"},
	{Name: "U酷资源", URL: "https://api.ukuapi88.com/api.php/provide/vod/", Group: "uku"},
	{Name: "U酷资源", URL: "https://api.ukuapi.com/api.php/provide/vod/", Group: "uku"},
	{Name: "极速资源", URL: "https://jszyapi.com/api.php/provide/vod/", Group: "jisu"},
	{Name: "新浪点播", URL: "https://api.xinlangapi.com/xinlangapi.php/provide/vod/", Group: "xinlang"},
	{Name: "索尼资源", URL: "https://suoniapi.com/api.php/provide/vod/", Group: "suoni"},
	{Name: "暴风资源", URL: "https://bfzyapi.com/api.php/provide/vod/", Group: "baofeng"},
	{Name: "电影天堂", URL: "https://caiji.dyttzyapi.com/api.php/provide/vod/", Group: "dytt"},
	{Name: "速播资源", URL: "https://subocaiji.com/api.php/provide/vod/", Group: "subo"},
	{Name: "量子资源", URL: "https://cj.lziapi.com/api.php/provide/vod/", Group: "liangzi"},
	{Name: "1080资源", URL: "https://api.1080zyku.com/inc/api.php/provide/vod/", Group: "1080"},
	{Name: "樱花资源", URL: "https://m3u8.apiyhzy.com/api.php/provide/vod/", Group: "yinghua"},
	{Name: "快车资源", URL: "https://caiji.kczyapi.com/api.php/provide/vod/", Group: "kuaiche"},
	{Name: "茅台资源", URL: "https://caiji.maotaizy.cc/api.php/provide/vod/", Group: "maotai"},
	{Name: "iKun资源", URL: "https://ikunzyapi.com/api.php/provide/vod/", Group: "ikun"},
	{Name: "天涯资源", URL: "https://tyyszy.com/api.php/provide/vod/", Group: "tianya"},
	{Name: "魔爪资源", URL: "https://mozhuazy.com/api.php/provide/vod/", Group: "mozhua"},
	{Name: "闪电资源", URL: "https://sdzyapi.com/api.php/provide/vod/", Group: "shandian"},
	{Name: "无尽资源", URL: "https://api.wujinapi.me/api.php/provide/vod/", Group: "wujin"},
	{Name: "最大资源", URL: "https://api.zuidapi.com/api.php/provide/vod/", Group: "zuida"},
}

// presetLiveLists: public IPTV playlists. Up to maxPresetLive (10) healthy
// lists are kept, in this priority order.
var presetLiveLists = []presetEntry{
	{Name: "iptv-org 中国", URL: "https://iptv-org.github.io/iptv/countries/cn.m3u"},
	{Name: "自动测速 IPv4", URL: "https://live.zbds.top/tv/iptv4.m3u"},
	{Name: "光年 GNTV", URL: "https://raw.githubusercontent.com/YueChan/Live/refs/heads/main/GNTV.m3u"},
	{Name: "vbskycn IPv4", URL: "https://raw.githubusercontent.com/vbskycn/iptv/master/tv/iptv4.m3u"},
	{Name: "Kimentanm IPTV", URL: "https://raw.githubusercontent.com/Kimentanm/aptv/master/m3u/iptv.m3u"},
	{Name: "月辰 IPTV", URL: "https://raw.githubusercontent.com/YueChan/Live/main/IPTV.m3u"},
	{Name: "BurningC4 IPTV", URL: "https://raw.githubusercontent.com/BurningC4/Chinese-IPTV/master/TV-IPV4.m3u"},
	{Name: "iptv-org 香港", URL: "https://iptv-org.github.io/iptv/countries/hk.m3u"},
	{Name: "iptv-org 台湾", URL: "https://iptv-org.github.io/iptv/countries/tw.m3u"},
	{Name: "iptv-org 澳门", URL: "https://iptv-org.github.io/iptv/countries/mo.m3u"},
	{Name: "iptv-org 中文", URL: "https://iptv-org.github.io/iptv/languages/zho.m3u"},
	{Name: "fanmingming IPv6", URL: "https://raw.githubusercontent.com/fanmingming/live/main/tv/m3u/ipv6.m3u"},
}

// PresetCatalog returns a human-readable listing for the Sources screen.
func PresetCatalog() map[string]any {
	vods := make([]map[string]string, 0, len(presetVODSources))
	for _, p := range presetVODSources {
		vods = append(vods, map[string]string{"name": p.Name, "url": p.URL})
	}
	lives := make([]map[string]string, 0, len(presetLiveLists))
	for _, p := range presetLiveLists {
		lives = append(lives, map[string]string{"name": p.Name, "url": p.URL})
	}
	return map[string]any{"version": PresetVersion, "vodConfigs": vods, "liveLists": lives, "maxVod": maxPresetVOD, "maxBackup": maxBackupVOD, "maxLive": maxPresetLive}
}

// PresetStatus returns the last persisted sync status.
func (m *Manager) PresetStatus() model.PresetSyncStatus {
	st := m.st.Preset()
	if st.Version == 0 {
		st.Version = PresetVersion
	}
	if st.State == "" {
		st.State = "idle"
	}
	return st
}

// AutoSyncPresets starts a background sync when this install has never synced
// or the bundled pack version changed.
func (m *Manager) AutoSyncPresets() {
	p := m.st.Preset()
	if p.State == "running" {
		// A previous process may have died mid-sync; retry.
	} else if p.SyncedAt > 0 && p.Version >= PresetVersion {
		return
	}
	m.StartPresetSync(false)
}

// StartPresetSync launches SyncPresets in the background.
func (m *Manager) StartPresetSync(force bool) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		defer cancel()
		_, _ = m.SyncPresets(ctx, force)
	}()
}

func dedupeSourceConfigs(list []model.SourceConfig) []model.SourceConfig {
	seen := map[string]int{}
	out := make([]model.SourceConfig, 0, len(list))
	for _, c := range list {
		k := strings.ToLower(normalizeAPI(c.API))
		if i, ok := seen[k]; ok {
			// Prefer the user-edited entry (non-preset key) but keep preset flag.
			if out[i].Preset && !c.Preset {
				c.Preset = true
				out[i] = c
			}
			continue
		}
		seen[k] = len(out)
		out = append(out, c)
	}
	return out
}

func cleanPresetName(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "┃", " "))
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case unicode.IsSpace(r):
			b.WriteRune(' ')
		case strings.ContainsRune("-_.·&+/()", r):
			b.WriteRune(r)
		default:
			// Drop emoji and decorative box-drawing characters from source lists.
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	out = strings.Trim(out, "-_.·&+/() ")
	if runes := []rune(out); len(runes) > 22 {
		out = string(runes[:22])
	}
	if out == "" {
		out = "内置片源"
	}
	return out
}

func presetKey(prefix, api string) string {
	return prefix + "-" + shortHash(normalizeAPI(api))
}

// legacyAggRe recognises TVBox aggregate labels that older builds imported
// wholesale (e.g. “建安资源 刺桐”). They are pruned so only curated sources stay.
var legacyAggRe = regexp.MustCompile(`^(?:建安|豪华|虎牙|百度|U酷|量子|暴风|非凡|红牛|金鹰|光速|魔都|360|天涯|无尽|黑木耳|索尼|快看|卧龙|新浪|极速|天空|闪电|优质|茅台|樱花|哔嘀|影库|大米|泡菜|骑士|乐享|三百|鱼乐|新视觉)\s*(?:资源)?(?:\s*刺桐|\s+[^\s]{2,4})$`)

func isLegacyAggregateSource(c model.SourceConfig) bool {
	if c.Preset {
		return false
	}
	if strings.HasPrefix(c.Key, "preset-cat-") || strings.HasSuffix(c.Key, "-cat") {
		return true
	}
	if c.Kind != "cms" {
		return false
	}
	n := strings.TrimSpace(c.Name)
	if strings.Contains(n, "刺桐") {
		return true
	}
	return legacyAggRe.MatchString(n)
}

// ------------------------------------------------------------------ candidate probing

type vodCandidate struct {
	name       string
	api        string
	format     string
	searchable bool
	group      string
}

type vodProbe struct {
	cand    vodCandidate
	ok      bool
	clean   bool // audited: no adult categories and virtually no adult rows
	items   int
	latency time.Duration
	reason  string
}

// junkSourceName filters out obviously adult / promotional site labels.
var junkSourceName = []string{"伦理", "成人", "情色", "18禁", "福利", "国产自拍", "午夜"}

func nameLooksClean(name string) bool {
	for _, j := range junkSourceName {
		if strings.Contains(name, j) {
			return false
		}
	}
	return true
}

// probeQueries are two well-known shows every real catalogue must find. Two
// different titles catch sites that ignore the search term and simply return
// their latest uploads (which used to slip past a single-title probe).
var probeQueries = []string{"庆余年", "甄嬛传"}

func probeRelevance(items []model.MediaItem, q string) int {
	n := 0
	for _, it := range items {
		if strings.Contains(it.Title, q) {
			n++
		}
	}
	return n
}

// probeSearch runs one audit lookup and retries once on a transient error
// (parallel probing across 12 candidates occasionally time a single request
// out even on a healthy site).
func probeSearch(ctx context.Context, ad *CMS, q string) ([]model.MediaItem, SearchAuditStats, error) {
	items, stats, err := ad.SearchAudit(ctx, q)
	if err != nil && ctx.Err() == nil {
		select {
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
			return nil, stats, ctx.Err()
		}
		items, stats, err = ad.SearchAudit(ctx, q)
	}
	return items, stats, err
}

// probeCandidate asks a candidate CMS for two well-known titles. It answers
// three questions at once: is the API alive, does search actually respect the
// query, and does the catalogue carry real streams instead of adult filler?
func (m *Manager) probeCandidate(ctx context.Context, c vodCandidate) vodProbe {
	out := vodProbe{cand: c}
	cfg := model.SourceConfig{Key: "probe", Name: c.name, Kind: "cms", API: c.api, Format: c.format, Enabled: true, Searchable: true}
	ad := NewCMS(cfg, m.client)
	start := time.Now()

	type probeRes struct {
		items []model.MediaItem
		stats SearchAuditStats
		err   error
	}
	results := make([]probeRes, len(probeQueries))
	var audit CatalogAudit
	var wg sync.WaitGroup
	for i, q := range probeQueries {
		wg.Add(1)
		go func(i int, q string) {
			defer wg.Done()
			items, stats, err := probeSearch(ctx, ad, q)
			results[i] = probeRes{items: items, stats: stats, err: err}
		}(i, q)
	}
	wg.Wait()
	out.latency = time.Since(start)

	var anchor *model.MediaItem
	for i, q := range probeQueries {
		r := results[i]
		if r.err != nil {
			// The primary show must answer. A flaky second lookup is skipped:
			// by then the catalogue already proved it respects the query.
			if i == 0 {
				log.Printf("preset probe %s: search %q failed: %v", c.name, q, r.err)
				out.reason = "搜索失败"
				return out
			}
			log.Printf("preset probe %s: secondary search %q skipped: %v", c.name, q, r.err)
			continue
		}
		if r.stats.Raw == 0 {
			// A catalogue may simply not carry one of the two shows; only the
			// mega-hit (probe 1) must be found somewhere.
			if i == 0 {
				log.Printf("preset probe %s: search %q returned nothing", c.name, q)
				out.reason = "搜索无结果"
				return out
			}
			continue
		}
		// Rows came back, so the title the user typed must be among them —
		// otherwise the site ignores `wd` and just dumps its latest uploads.
		if probeRelevance(r.items, q) < 1 {
			log.Printf("preset probe %s: search %q ignored (raw=%d kept=%d)", c.name, q, r.stats.Raw, r.stats.Kept)
			out.reason = "忽略搜索词"
			return out
		}
		// Reject catalogues where a large share of the page is adult content:
		// those "sources" are porn sites with a thin film skin. (Short-form
		// micro-dramas are filtered from results but do not disqualify a site —
		// main-stream catalogues carry plenty of them too.)
		if r.stats.Raw >= 5 && r.stats.Adult*100 > r.stats.Raw*15 {
			log.Printf("preset probe %s: adult ratio too high for %q (raw=%d adult=%d)", c.name, q, r.stats.Raw, r.stats.Adult)
			out.reason = "成人内容占比过高"
			return out
		}
		if anchor == nil {
			for k := range r.items {
				if strings.Contains(r.items[k].Title, q) {
					anchor = &r.items[k]
					break
				}
			}
		}
	}
	if anchor == nil {
		out.reason = "缺少匹配条目"
		return out
	}
	// Catalogue audit runs only for sites that passed both searches, one at a
	// time inside the candidate: it adds two small requests without competing
	// with the searches for bandwidth (which used to time out slow networks).
	{
		actx, acancel := context.WithTimeout(ctx, 12*time.Second)
		audit = ad.AuditCatalog(actx)
		acancel()
		if audit.OK {
			if len(audit.AdultCats) > 0 {
				log.Printf("preset probe %s: adult categories listed: %s", c.name, strings.Join(audit.AdultCats, "、"))
			}
			if audit.Raw >= 4 && audit.Adult*100 > audit.Raw*15 {
				log.Printf("preset probe %s: latest list adult ratio too high (raw=%d adult=%d)", c.name, audit.Raw, audit.Adult)
				out.reason = "最新列表成人内容过多"
				return out
			}
			if audit.Raw >= 6 && audit.Ads*100 > audit.Raw*45 {
				log.Printf("preset probe %s: latest list ad-heavy (raw=%d ads=%d)", c.name, audit.Raw, audit.Ads)
				out.reason = "广告标题过多"
				return out
			}
		}
		// "Clean" means the latest uploads are almost free of adult rows and
		// ads. Nearly every public catalogue carries an 伦理片 section, but the
		// adapter hides those categories and rejects their rows by class id, so
		// a site is not downgraded merely for having one.
		out.clean = audit.OK && audit.Raw >= 4 && audit.Adult*100 <= audit.Raw*3 && audit.Ads*100 <= audit.Raw*15
	}
	// A "resource" that only points at streaming-site web pages (iqiyi.com,
	// youku.com …) cannot be played by the player. Check the matched title's
	// detail and insist on at least one direct m3u8/mp4 stream.
	dctx, dcancel := context.WithTimeout(ctx, 6*time.Second)
	d, derr := ad.Detail(dctx, anchor.VodID)
	dcancel()
	if derr != nil || d == nil || !hasDirectStream(d) {
		log.Printf("preset probe %s: detail %s not playable (err=%v)", c.name, anchor.VodID, derr)
		out.reason = "无可播直链"
		return out
	}
	out.ok = true
	out.items = len(results[0].items)
	return out
}

// hasDirectStream reports whether a detail carries a URL the player can open
// directly (HLS/MP4/FLV or a relative proxy path), ignoring plain web pages.
func hasDirectStream(d *model.Detail) bool {
	for _, line := range d.Lines {
		for _, ep := range line.Episodes {
			u := strings.ToLower(strings.TrimSpace(ep.URL))
			if u == "" {
				continue
			}
			if strings.HasPrefix(u, "/api/proxy") {
				return true
			}
			if strings.Contains(u, ".m3u8") || strings.Contains(u, ".mp4") || strings.Contains(u, ".flv") || strings.Contains(u, ".mkv") {
				return true
			}
			// Share/player pages embed the real m3u8 in their HTML; the local
			// resolver (/api/resolve) turns them into a direct stream on play.
			if strings.Contains(u, "/share/") || strings.Contains(u, "/play/") {
				return true
			}
		}
	}
	return false
}

// SyncPresets builds the curated source set:
//  1. probe every whitelisted candidate with a real search + direct-stream check;
//  2. enable the fastest healthy few (at most maxPresetVOD, one per host) and
//     keep the next few healthy ones disabled as an automatic standby pool;
//  3. verify and keep the public IPTV playlists;
//  4. replace the previous preset entries + prune legacy aggregate leftovers,
//     leaving user-added sources untouched.
//
// If probing finds nothing healthy the previous list is kept intact instead of
// being wiped, so a flaky network never destroys a working setup.
func (m *Manager) SyncPresets(ctx context.Context, force bool) (model.PresetSyncStatus, error) {
	m.presetMu.Lock()
	if m.presetRunning {
		st := m.PresetStatus()
		m.presetMu.Unlock()
		return st, nil
	}
	m.presetRunning = true
	m.presetMu.Unlock()
	defer func() {
		m.presetMu.Lock()
		m.presetRunning = false
		m.presetMu.Unlock()
	}()

	status := model.PresetSyncStatus{Version: PresetVersion, State: "running", Details: []string{}}
	_ = m.st.SavePreset(status)
	_ = force

	// ---------- 1) candidate list ----------
	var candidates []vodCandidate
	seenAPI := map[string]bool{}
	for _, src := range presetVODSources {
		api := normalizeAPI(src.URL)
		low := strings.ToLower(api)
		if api == "" || seenAPI[low] || !nameLooksClean(src.Name) {
			continue
		}
		seenAPI[low] = true
		group := src.Group
		if group == "" {
			if u, err := url.Parse(api); err == nil {
				group = strings.ToLower(u.Hostname())
			} else {
				group = low
			}
		}
		candidates = append(candidates, vodCandidate{name: src.Name, api: api, format: "json", searchable: true, group: group})
	}
	if len(candidates) == 0 {
		status.State = "error"
		status.LastError = "没有可用的候选点播源"
		_ = m.st.SavePreset(status)
		return status, errors.New(status.LastError)
	}
	status.Details = append(status.Details, fmt.Sprintf("从 %d 个精选候选中实测筛选（探针片名：%s）", len(candidates), strings.Join(probeQueries, "、")))

	// ---------- 2) probe candidates in parallel ----------
	probes := make([]vodProbe, len(candidates))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i := range candidates {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			probes[i] = m.probeCandidate(ctx, candidates[i])
		}(i)
	}
	wg.Wait()

	// Rank: healthy sources first (fastest first), then the merely reachable.
	sort.SliceStable(probes, func(i, j int) bool {
		a, b := probes[i], probes[j]
		if a.ok != b.ok {
			return a.ok
		}
		if a.ok && a.clean != b.clean {
			return a.clean
		}
		if (a.items > 0) != (b.items > 0) {
			return a.items > 0
		}
		return a.latency < b.latency
	})

	type pickedVod struct {
		cand    vodCandidate
		latency time.Duration
	}
	var picked, backup []pickedVod
	usedHost := map[string]bool{}
	usedGroup := map[string]bool{}
	reachable, cleanOK, taintedUsed := 0, 0, 0
	rejAdult, rejAds := 0, 0
	for _, p := range probes {
		if p.ok {
			reachable++
			if p.clean {
				cleanOK++
			}
		} else {
			if strings.Contains(p.reason, "成人") {
				rejAdult++
			} else if strings.Contains(p.reason, "广告") {
				rejAds++
			}
		}
	}
	// Keep host+group uniqueness and only enable "clean" (fully audited, no
	// adult category) sources unless too few clean ones survive the network
	// test — then audited mixed sources fill in, still filtered row by row.
	take := func(p vodProbe, dst *[]pickedVod, capN int) bool {
		u, err := url.Parse(p.cand.api)
		if err != nil {
			return false
		}
		host := strings.ToLower(u.Hostname())
		if usedHost[host] {
			return false
		}
		group := p.cand.group
		if group == "" {
			group = host
		}
		if usedGroup[group] {
			return false
		}
		if len(*dst) >= capN {
			return false
		}
		usedHost[host] = true
		usedGroup[group] = true
		*dst = append(*dst, pickedVod{cand: p.cand, latency: p.latency})
		return true
	}
	for _, p := range probes {
		if p.ok && p.clean {
			take(p, &picked, maxPresetVOD)
		}
	}
	if len(picked) < 6 {
		// Fallback tier: mixed catalogues with adult sections are still data-
		// filtered (adult classes/rows are rejected everywhere), but they rank
		// after clean catalogues and never fill more than the cap.
		for _, p := range probes {
			if p.ok && !p.clean && len(picked) < 10 {
				if take(p, &picked, 10) {
					taintedUsed++
				}
			}
		}
	}
	for _, p := range probes {
		if p.ok {
			take(p, &backup, maxBackupVOD)
		}
	}
	status.Skipped += len(candidates) - len(picked) - len(backup)
	if rejAdult > 0 || rejAds > 0 || taintedUsed > 0 {
		status.Details = append(status.Details, fmt.Sprintf("安全审计：%d 个候选因成人分类/成人条目被淘汰，%d 个因广告标题过多被淘汰，干净源 %d 个%s",
			rejAdult, rejAds, cleanOK, map[bool]string{true: "", false: fmt.Sprintf("；干净源不足，已用 %d 个过滤型混合源补位", taintedUsed)}[taintedUsed == 0]))
	}

	// Network too slow/restricted for probes: enable a conservative static
	// subset so a first-run home screen is never empty; the next sync
	// replaces it with the measured winners.
	fallbackVod := false
	if len(picked) == 0 {
		fh, fg := map[string]bool{}, map[string]bool{}
		for _, c := range candidates {
			u, err := url.Parse(c.api)
			if err != nil {
				continue
			}
			host := strings.ToLower(u.Hostname())
			if host == "" || fh[host] {
				continue
			}
			group := c.group
			if group == "" {
				group = host
			}
			if fg[group] {
				continue
			}
			fh[host], fg[group] = true, true
			picked = append(picked, pickedVod{cand: c})
			if len(picked) >= 10 {
				break
			}
		}
		if len(picked) == 0 {
			status.State = "error"
			status.LastError = "没有可用的候选点播源"
			status.Details = append(status.Details, status.LastError)
			_ = m.st.SavePreset(status)
			return status, errors.New(status.LastError)
		}
		fallbackVod = true
		status.Details = append(status.Details, fmt.Sprintf("网络较慢或受限，本轮实测未全部返回，已先启用 %d 个候选片源", len(picked)))
	}
	_ = fallbackVod

	// ---------- 3) live lists (in parallel, each bounded) ----------
	type livePick struct {
		name    string
		url     string
		chans   int
		adult   int
		junk    int
		latency time.Duration
	}
	liveProbes := make([]livePick, len(presetLiveLists))
	liveNotes := make([]string, len(presetLiveLists))
	var lwg sync.WaitGroup
	for i, p := range presetLiveLists {
		lwg.Add(1)
		go func(i int, p presetEntry) {
			defer lwg.Done()
			cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			start := time.Now()
			raw, _, _, err := fetchBytes(cctx, m.client, p.URL, defaultHeaders(nil), 8<<20)
			if err != nil && ctx.Err() == nil {
				// One retry: GitHub raw / CDN edges drop connections now and then.
				raw, _, _, err = fetchBytes(cctx, m.client, p.URL, defaultHeaders(nil), 8<<20)
			}
			lat := time.Since(start)
			if err != nil {
				liveNotes[i] = fmt.Sprintf("直播列表 %s 拉取失败：%s", p.Name, errString(err))
				return
			}
			chans := ParseM3U(string(raw), "")
			n := len(chans)
			wantKey := p.Name + ""
			_ = wantKey
			adultN, junkN := 0, 0
			for _, ch := range chans {
				if IsAdultLiveChannel(ch.Name, ch.Group) {
					adultN++
					continue
				}
				if IsJunkLiveChannel(ch.Name, ch.Group) {
					junkN++
				}
			}
			usable := n - adultN - junkN
			if usable < 20 {
				liveNotes[i] = fmt.Sprintf("直播列表 %s 可用频道过少（%d），已跳过", p.Name, usable)
				return
			}
			// Adult channels inside a public playlist mean the list itself is
			// not family-safe: drop it outright when they are a noticeable share.
			if adultN > 0 && (adultN > 10 || adultN*100 > n*3) {
				liveNotes[i] = fmt.Sprintf("直播列表 %s 含 %d 个成人频道，已淘汰", p.Name, adultN)
				return
			}
			if adultN > 0 {
				liveNotes[i] = fmt.Sprintf("直播列表 %s 含 %d 个成人频道（已屏蔽）", p.Name, adultN)
			}
			if junkN > 0 && junkN*100 > n*15 {
				liveNotes[i] = fmt.Sprintf("直播列表 %s 推广频道过多（%d/%d），已淘汰", p.Name, junkN, n)
				return
			}
			liveProbes[i] = livePick{name: p.Name, url: normalizeAPI(p.URL), chans: usable, adult: adultN, junk: junkN, latency: lat}
		}(i, p)
	}
	lwg.Wait()
	for i, lp := range liveProbes {
		if lp.name == "" && liveNotes[i] != "" {
			// Notes for rejected lists are reported first; accepted notes are
			// appended when the list is picked below.
			status.Details = append(status.Details, liveNotes[i])
		}
	}
	var pickedLive []livePick
	// Clean lists (zero adult channels) keep their declared priority and are
	// always chosen first; lists with a couple of filtered adult channels are
	// only used when the clean ones do not fill the five slots.
	for pass := 0; pass < 2; pass++ {
		for i, lp := range liveProbes {
			if lp.name == "" || (lp.adult == 0) != (pass == 0) {
				continue
			}
			if len(pickedLive) >= maxPresetLive {
				status.Details = append(status.Details, fmt.Sprintf("直播列表「%s」可用（%d 频道），已超出 %d 个上限", lp.name, lp.chans, maxPresetLive))
				continue
			}
			pickedLive = append(pickedLive, lp)
			if liveNotes[i] != "" {
				status.Details = append(status.Details, liveNotes[i])
			}
		}
	}

	// ---------- 4) assemble the new source list ----------
	old := m.st.Sources()
	next := make([]model.SourceConfig, 0, len(picked)+len(pickedLive)+len(backup)+4)
	userAPIs := map[string]bool{}
	prunedLegacy := 0

	// Keep user-added sources untouched; prune old preset entries and obvious
	// TVBox aggregate leftovers from earlier builds.
	for _, c := range old {
		if c.Preset || isLegacyAggregateSource(c) {
			if !c.Preset {
				prunedLegacy++
			}
			continue
		}
		next = append(next, c)
		userAPIs[strings.ToLower(normalizeAPI(c.API))] = true
	}

	importedVOD, importedLive := 0, 0
	liveLatency := map[string]time.Duration{}
	for _, lv := range pickedLive {
		low := strings.ToLower(lv.url)
		if userAPIs[low] {
			continue
		}
		key := presetKey("preset-live", lv.url)
		next = append(next, model.SourceConfig{
			Key: key, Name: "直播 · " + lv.name, Kind: "m3u", API: lv.url,
			Enabled: true, Searchable: false, AddedAt: time.Now().Unix(), Preset: true,
		})
		liveLatency[key] = lv.latency
		importedLive++
		status.Details = append(status.Details, fmt.Sprintf("直播列表「%s」%d 个频道", lv.name, lv.chans))
	}
	for _, pv := range picked {
		low := strings.ToLower(normalizeAPI(pv.cand.api))
		if userAPIs[low] {
			continue
		}
		key := presetKey("preset-cms", pv.cand.api)
		next = append(next, model.SourceConfig{
			Key: key, Name: pv.cand.name, Kind: "cms", API: pv.cand.api, Format: pv.cand.format,
			Enabled: true, Searchable: pv.cand.searchable, AddedAt: time.Now().Unix(), Preset: true,
		})
		importedVOD++
	}
	for _, bv := range backup {
		low := strings.ToLower(normalizeAPI(bv.cand.api))
		if userAPIs[low] {
			continue
		}
		key := presetKey("preset-cms", bv.cand.api)
		next = append(next, model.SourceConfig{
			Key: key, Name: bv.cand.name, Kind: "cms", API: bv.cand.api, Format: bv.cand.format,
			Enabled: false, Searchable: true, AddedAt: time.Now().Unix(), Preset: true,
		})
		status.Details = append(status.Details, fmt.Sprintf("备用源 %s（自动接管故障线路）", bv.cand.name))
	}
	if prunedLegacy > 0 {
		status.Details = append(status.Details, fmt.Sprintf("已清理 %d 个旧版聚合残留源", prunedLegacy))
	}
	// Merge any source the user added while we were probing. Old preset
	// entries are deliberately NOT merged back — otherwise a source that
	// failed this round would survive as a ghost and exceed the cap.
	seen := map[string]bool{}
	for _, c := range next {
		seen[strings.ToLower(normalizeAPI(c.API))] = true
	}
	for _, c := range m.st.Sources() {
		if c.Preset || isLegacyAggregateSource(c) {
			continue
		}
		k := strings.ToLower(normalizeAPI(c.API))
		if !seen[k] {
			seen[k] = true
			next = append(next, c)
		}
	}
	next = dedupeSourceConfigs(next)

	if err := m.st.SetSources(next); err != nil {
		status.State = "error"
		status.LastError = "保存片源失败：" + err.Error()
		_ = m.st.SavePreset(status)
		return status, err
	}
	m.Reload()
	// Right after a (re)sync the home shelves are empty; warm them in the
	// background so opening the app right away paints from cache.
	m.Warm()

	// Seed health status for the freshly probed sources so the UI shows real
	// latencies without waiting for another round of requests.
	for _, pv := range picked {
		key := presetKey("preset-cms", pv.cand.api)
		if e := m.find(key); e != nil {
			e.setStatus(nil, pv.latency.Milliseconds())
		}
	}
	for key, lat := range liveLatency {
		if e := m.find(key); e != nil {
			e.setStatus(nil, lat.Milliseconds())
		}
	}

	for _, c := range next {
		if !c.Preset {
			continue
		}
		if c.Kind == "m3u" {
			status.TotalPresetLive++
		} else if c.Enabled {
			status.TotalPresetVOD++
		} else {
			status.BackupVOD++
		}
	}
	status.ImportedVOD = importedVOD
	status.ImportedLive = importedLive
	status.SyncedAt = time.Now().Unix()
	status.UpdatedAt = time.Now().UnixMilli()
	status.State = "done"
	enabledNames := make([]string, 0, len(picked))
	for _, pv := range picked {
		enabledNames = append(enabledNames, pv.cand.name)
	}
	status.Details = append([]string{
		fmt.Sprintf("实测 %d 个候选：%d 个健康，启用 %d 个点播源 + %d 个备用 + %d 个直播列表",
			len(candidates), reachable, status.TotalPresetVOD, status.BackupVOD, status.TotalPresetLive),
		"启用：" + strings.Join(enabledNames, "、"),
	}, status.Details...)
	if len(status.Details) > 24 {
		status.Details = status.Details[:24]
	}
	_ = m.st.SavePreset(status)
	return status, nil
}
