# Changelog

All notable changes to catTV are documented here. The format loosely follows Keep a Changelog and the project uses semantic versioning.

## [2.0.0] - 2027-01-02

### Added
- **智能跳过片头片尾（Smart Skip）**: on the first play of a multi-episode title the player samples 8x8 difference-hash frames of the current episode and a neighbouring episode in a muted off-screen HLS decoder (16× speed, lowest bitrate, ~15–20 s, Wi-Fi only), then finds the shared opening run from 0 s (`源码 skip-scan.js: detectIntroOutro`) and the shared ending run measured from the end. Results are cached per title in `localStorage` (`cattv.skip.titles.v2`), the reference episode sample in `cattv.skip.ref.v2` (24-title cap, 30-day expiry). Verified on two synthetic 248 s HLS episodes with 35 s intro + 28 s outro: detected **36 s / 27 s** in ~18 s and the skip buttons used those values.
- **自定义跳过（per-title override + panel）**: new sliders button in the player control bar opens the 跳过片头片尾 panel — intro/outro sliders (0–300 s), 「片头结束点 = 当前进度」/「片尾起点 = 当前进度」 buttons, 重新识别, 恢复默认. Overrides are stored in `cattv.skip.manual.v2` and take precedence over smart results and the global defaults, so every episode of that title reuses them. Skip button text now shows its source (「智能识别 · 片头剩…」/「自定义 · 片头剩…」).
- **Settings 智能识别开关**: `skip.smart` (default on) in desktop `model.SkipSettings` (with custom `UnmarshalJSON` so pre-2.0 state files enable it) and Android `Store`.
- **Live relay racing**: clicking a live channel now probes every relay URL concurrently through `/api/proxy` (`raceLiveURLs` / `probeLiveURL`); the quickest manifest that returns `#EXTM3U` opens immediately, dead relays are skipped, and a channel with only dead relays shows a toast after ~3 s instead of spinning. Live HLS uses fast-fail config (manifest 3.5 s / 0 retry, level 4 s / 0 retry, frag 6 s / 1 retry), fatal network errors switch lines directly (120 ms), no `startLoad()` loop on non-fatal errors, one quick rotation retry instead of two long ones.
- **Default-enable every healthy source**: `SyncPresets` no longer caps groups to one host (`take` drops the group-uniqueness check), so same-catalogue mirrors (360zy.com + 360zyzz.com, ruyi cj + bycj, baofeng bfzy2 + apibfzy) are all enabled. Query-time `dedupPresetGroups` (Home, StreamSearch, unified browse, warmCats) picks one healthy host per catalogue group (lowest latency, prefers warm cache on cold start, skips open-circuit entries) so fan-out stays at one request per library and the next mirror takes over automatically. `PresetVersion 13`; live probe on 2027-01-02: 17 candidates → 16 healthy → **15 VOD + 1 anime + 12 live lists enabled, 0 backup** (百度资源 timed out during the probe).

### Fixed
- **Seek preview stuck on the poster**: real HLS playback never produced frames because the preview decoder was paused and a paused hls.js instance stayed in `seeking` for 20–30 s. It now plays muted while the bubble is open (paused 1.2 s after it closes), is locked to the lowest bitrate level, and paints only a frame whose `requestVideoFrameCallback` `mediaTime` is within 1.25 s of the requested time (stale frames presented right after a seek are rejected and retried). Verified on a fast local HLS: 25 % → 62 s frame, 75 % → 186 s, opening and body frames hash differently, ~0.8–2.3 s wait; also verified on a real 2925 s CDN stream (frame drawn ~2.1 s after metadata instead of never).
- **「全是 1:30」fixed**: the 90 s / 60 s values are now only the fallback before detection or when smart skip is off; detected or user-defined per-title values replace them.
- **Search/Home/Browse fan-out**: mirrors no longer double requests; `warmCats` follows the same group de-duplication; audit replacement and `healDownSource` allow same-group mirrors on another host to take over.

### Builds
- Windows EXE 2,807,808 B; Android APK 313,582 B (`versionName 2.0.0`, `versionCode 20`); Linux tar.gz 2,648,683 B; deb 2,666,562 B.

## [1.0.9] - 2027-01-02

### Added
- **看番 hub（侧栏「看番」/ `#/anime`）**: dedicated anime catalogue (魔都动漫 `caiji.moduapi.cc`, marked `anime:true`) plus every enabled source's anime section, aggregated through `/api/browse` with new unified ids `anime` / `anime_jp` / `anime_cn` / `anime_west` / `anime_hk` / `anime_movie`. Chips let users filter by 日韩 / 国产 / 欧美 / 港台 / 剧场版 or pick a single source (番剧专源 gets a 番 badge). Android `SourceEngine` maps the same aliases.
- **跳过片头片尾**: player shows a glass pill above the bar — 「跳过片头 · 片头剩 m:ss」 inside the intro window and 「跳过片尾 · 下一集」 in the outro window (only when a next episode exists). Settings gains 开关 / 片头秒数 / 片尾秒数 / 自动跳过 (defaults on, 90 s / 60 s / click-to-skip). Movies and 剧场版 are excluded, live streams never show it. Backed by `model.SkipSettings` (`skip`), clamped to 0–600 s on desktop (`store.clampSkip`) and Android (`Store.sanitizeSettings`).
- **More sources (verified 2027-01-02)**: VOD pool adds 暴风资源 `apibfzy.com` + `bfzy2.tv` (same-group mirror), 优质资源 `api.yyzy-tv.vip/inc/apijson.php`, iQIYI资源 `www.iqiyizyapi.com`; dead/query-ignoring entries removed (U酷 502, 最大资源 ignores `wd`, 樱花/NT动漫 unreachable). Live lists re-ordered and expanded to 12 enabled from a 19-list verified pool; GitHub-hosted lists switched to jsDelivr CDN after raw.githubusercontent.com dropped 8 of 10 connections in one sync (now 12/12), dead lists removed (月辰 0 channels, iptv-org 澳门 6, Kimentanm promo-heavy). `PresetVersion 12`.
- **Anime-aware failover**: `AuditSources` and `healDownSource` only replace an anime slot with another anime catalogue (and a general slot with a general one), never reusing an already-enabled host/group, so the 看番 source cannot be swapped out by a general VOD mirror.

### Fixed
- **Seek preview froze on one frame / was slow**: `pumpSeekThumb` now debounces drags (70 ms settle, never seeks for intermediate positions), prewarms the muted decoder 1.5 s after playback starts, and only paints after `seeking===false` with `readyState>=2` and the decoder positioned at the requested time — previously `currentTime` flipped immediately to the target while the old frame was still displayed and `_thumbDrawnAt` then suppressed the real repaint, so the bubble never changed. Verified on a 180 s local video: hover at 30 % → frame at 0:54 in 608 ms (hash A), hover at 72 % → frame at 2:09 in 595 ms (hash B), shapes differ; loading shimmer while a frame is fetched; main HLS buffer tightened (back 15→10 s, forward 24→18 s max 36 s, max buffer 26→18 MB).
- **Cold category pages were nearly empty**: `CMS.Browse` no longer waits for the class list (`ac=list`) inside the 2.6 s unified-browse window; it uses cached categories and refreshes them in the background through a per-source single-flight (`catMu/catsLoading`). Thin merged pages (<24 items) are cached 6 s instead of 45 s. `SyncPresets` also primes category lists in the background (`warmCats`). First 看番 request after warm-up: 20 items (`anime`)/20 (`anime_jp`) within the window; retest 31–42 items.
- **All sources could stay 4 minutes in cooldown after a transient network blip**: `Home`, unified browse and search now reset open-circuit cooldowns when no usable source remains (`resetDownPreset`), and concurrent `Home` rounds share one in-flight fetch (`homeMu/homeRun`) so boot warm-up and the first screen no longer double the upstream burst.
- **No-useless-source check**: 17 candidates → 17 healthy from 16 VOD + 1 anime; enabled 13 VOD + 1 anime + 3 backup + 12 live lists (verified by `TestLiveSyncPresetsDryRun`).

### UI
- **Hero pager redesign**: the two floating circles over the artwork were removed; prev / progress dots / next now live in a single frosted pill at the bottom-right (`.hero-pager`, 185×42 px, 22 px from edges), the active dot fills as a 7.5 s progress bar and pauses on hover. Slide changes cross-fade/slide with staggered copy reveal instead of replacing the whole section, and the next backdrop is preloaded.
- **Smoother shell**: spring-eased button/chip/poster/continue-card transitions, modal pop-in, rail overflow handling (8 items now), bounded front-end caches (`S.items` 900, `detailCache` 36).
- **看番 visual**: header badge, source chips with 番 tag, category chips, staggered card entrance.

### Builds
- Windows EXE 2,798,080 B; Android APK 305,311 B (`versionName 1.0.9`, `versionCode 10`); Linux tar.gz 2,641,649 B; deb 2,658,660 B.

## [1.0.8] - 2027-01-02

### Second pass — sources, responsiveness, preview reliability
- **Dead sources replaced automatically**: curated VOD candidates trimmed 32→14 (only catalogues alive on 2026-01-02: 非凡/红牛/虎牙/360/金鹰/百度/光速/魔都/如意/豪华/U酷/最大 — 最大 dropped by the probe because it ignores the search term). `PresetVersion 10→11`; same-group mirrors (360zyzz, bycj.rytvapi) kept as disabled backups. Sync now enables 11 working sources (previously 9). New active audit (`source/audit.go`): probes every enabled preset source, disables ones that fail (or search slower than 2 s) and promotes a healthy backup/whitelist replacement (faster candidate required for slow sources). Runs automatically when the last audit is >12 h old (checked at launch and every 2 h), plus `POST /api/presets/audit` and a 「巡检换源」 button on the Sources page. Verified with a sabotaged 360 source: audit replaced it with the standby mirror in ~10 s and logged `自动巡检：360影视 → 360影视(360zy.com)`.
- **Real cause of slow search/detail found and fixed — image connection starvation**: Chromium/WebView2 allows 6 concurrent HTTP/1.1 connections per origin; the home page opened 40+ `/api/image` poster requests (plus cast portraits on detail), so `/api/search`, `/api/detail`, `/api/related` queued 8–11 s behind them. All poster/backdrop/cast images now carry `data-src` and load through a two-lane deferred queue (posters: 2 concurrent, viewport-triggered via IntersectionObserver; cast portraits: 1 concurrent and only when posters are idle; 6 s timeout per image; background cover images included). Max 3 connections used by images, leaving 3 for API. Measured: search TTFB 9 s → 0.36–0.57 s warm, first card <0.6 s, home paint 0.3–1.1 s. Cold-start search gets a 1.2 s grace when no source answered at all plus `WarmConnections()` (one probe per source ~1.2 s after launch), so the first search after opening now returns results instead of all-timeout.
- **Seek preview bubble no longer black on real HLS**: replaced the single-event (`loadeddata`/`seeked`) flag logic with a polling pump: seek only when |current − target| > 0.4 s, throttle seeks to 200 ms, draw via `requestVideoFrameCallback` with timeout fallback, 160×90 decoder element kept on-screen at opacity 0.01, prewarmed on control-bar `pointerenter`, and the movie poster shown as bubble background until the frame is ready. Verified: local 14 s video → 36,853 non-black pixels; real HLS (mux test stream, 10:34) decoder sought to 5:49 and painted 36,651 pixels; bubble hides on leave; no console errors.
- **Android parity**: `PresetSync` version 9→11 with the same 14 live VOD configs, 12 live lists, `MAX_VOD 18`, `MAX_BACKUP 5`, `MAX_LIVE 10`, mixed-source fill-up and same-group standby mirrors; shared web UI (two-lane image queue, preview pump) ships in the APK (`versionName 1.0.8`, `versionCode 9`).
- **Sizes**: Windows EXE 2,785,792 B (2.66 MiB); Android APK 301,215 B (294 KB); Linux tar.gz 2,625,335 B; deb 2,641,340 B.

### Added (second pass)
- **Seek-bar preview bubble (进度条小窗预览)**: hovering or dragging the seek bar now shows a floating bubble above the pointer with a live frame thumbnail, the target time badge (`0:05`) and a genre/episode label (`剧情`). The thumbnail comes from a second muted decoder created lazily on first hover (a separate hls.js instance for HLS, a plain `<video>` for direct media / Android native HLS) that seeks and draws to a canvas; a 160 ms leave hides the bubble; live streams never show it. Verified deterministically with a local 14 s blob video: bubble visible at `left:348px`, time `0:05`, label `剧情`, canvas has a drawn frame (36,853 non-black pixels) and the decoder sought to 6 s; hidden again after leaving.
- **More sources**: preset pack v9→v10 (existing installs re-sync on next launch). VOD pool 29→32 candidates (闪电资源 / 无尽资源 / 最大资源), enable cap 15→18 with 5 warm backups. Live playlists 7→12 (iptv-org 香港/台湾/澳门/中文, fanmingming IPv6), `maxPresetLive` 5→10. Measured after sync: enabled live playlists **5→9** (港/台/中文/IPv6 通过审计并启用); enabled VOD 9–11 (the three new catalogues did not clear the probe/audit window on this network at sync time — the pool keeps them for future syncs).


### Fixed
- **Settings save self-deadlocked the whole app (the real "buttons stop working" cause)**: `Store.UpdateSettings` held the write lock and called `Save()`, which tries `RLock()` — a Go `RWMutex` cannot be re-entered, so the first settings change froze the store forever and every later `Settings()` caller (search, home, window actions, buttons) blocked forever. The write lock is now released before `Save()`; regression test `TestStoreMigratesOldSearchTimeout` saves settings and reads them back within 2 s. Verified in-app: saving a setting returns in ~7 ms, `/api/home` 70 ms, all buttons remain responsive.
- **Search felt slow (终于大幅改善)**: the stream used to wait for every source plus 2–4 deep pages (up to 7 s, and an empty query held "searching" for 3.4 s). It is now bounded by one end-to-end window (default 2.2 s, selectable 1.5/2.2/3 s; old 4.5 s+ settings migrate automatically), deep-page probing is removed, deadlines never trip a source's circuit breaker, TLS connections are pooled for 120 s so a search reuses home's connections, results feed the aggregate pool, and identical queries replay from memory for 150 s. A `phase:"local"` instant shelf paints titles already in the aggregate pool in ~50 ms while real sources are still answering. The search box also prefetches after a 380 ms typing pause (prefetch requests never write history); the backend uses single-flight so the prefetch and the Enter press share one upstream pass; result-grid redraws are coalesced to one per animation frame. Measured: first card 0.5 s (was 1.1 s+), repeat query 0.02–0.13 s, any cold search settles in ~2.2 s (was 3.4–7 s+); person search still returns at 0.13 s and expands inside the same window. Android (`Store`/`SourceEngine`/`ApiRouter`) uses the same window and waits only window+250 ms.
- **演员没照片（英文名）**: `Alan Sidney Patrick Rickman` was shown as four people and none resolved. Consecutive single Latin words from a comma-split cast field now merge back into one person; Baike matches a Chinese lemma whose text names an English query (`艾伦·里维曼 … Alan Rickman`), douban matches the English subtitle, and 3+ word Latin names retry with the first+last short form. Name length limit for `/api/cast/photo` raised 20→40.

- **Cast cards had no photos and looked plain**: 演职员 showed only a first-character circle and a native grey horizontal scrollbar. Cards are now a responsive grid (no scrollbar at all) with real portraits and a designed gradient-initial fallback; the whole card is a button.
- **相关推荐 was random filler**: it sampled same-genre rows from the loaded home shelves. It is now scored (`同主演 45 > 同导演 30 > 同系列 36 > 具体题材 12 > 同年 8 > 同地区 4`), drops anything under the threshold, hides `[电影解说]`/影评 rows, collapses language/edition variants (国语版/粤语版) into one title, prefers entries that carry a poster, and labels each card with its reason (`同主演 · 吴京`, `同系列`, `同题材 · 动作`).
- **搜人名搜不到**: catalogues only index titles. A persisted person→works index plus Baike-abstract title probing now resolves name queries; actors/directors in cast cards are clickable and jump to that person's works.

### Added
- `GET /api/cast/photo?name=` — portrait resolver: Baidu Baike lemma card API first (validated as a film/TV person, 240px CDN thumbnail), douban `subject_suggest` as fallback, then served through the cached image proxy. When douban's CDN challenges Go's TLS fingerprint (returns a bot page/empty array), the request is replayed through the system `curl` (restricted to baike/douban hosts) and cached challenge pages are dropped.
- `GET /api/related?source=&id=` — server-side ranking over the aggregate pool + people index; returns `{item, reason, score}` (≈30 ms measured, no network round-trip when the detail is cached).
- `source/people.go` — bounded on-disk people index (800 people × 24 works, 6000 works total, slim items), fed by home shelves, search results and detail loads (`index.json` under `cache/people/`).
- `source/douban.go` — Baike portrait/filmography + douban suggestion client with 7-day disk cache and 2-day negative/empty cache.
- `source/person_search.go` — person branch of `/api/search/stream`: known works stream immediately as `source:"person"`; sparse/unknown names are expanded by probing Baike-abstract titles on up to 3 fast CMS sources and keeping rows whose cast credits the person.
- `source/related.go` — scoring engine, franchise keys (`流浪地球2`≈`流浪地球`), commentary filter, canonical title de-duplication.
- Android (`CastResolver.java`, `Related.java`, `SourceEngine`, `Proxy.serveImageUrl`, `ApiRouter`): same three capabilities with identical JSON shapes; detail responses now cached for 10 min; search results/detail feed an aggregate pool used by `/api/related`; `versionCode` 9.

### Changed
- **Faster**: detail timeout 10s→7s; cross-source fallback budget 6.5s→4.5s (per-lookup 5s→3.5s); related ranking is local (0.03s); portraits lazy-load and are disk-cached after the first fetch.
- **Lighter**: aggregate pool 1200→1000; people index capped at 800/6000 slim entries; on-disk image cache keeps 36 (was 48); Go heap limit stays 24 MB / GC 35%.
- **排行榜改为按豆瓣评分主导** (`Ranks`, Go + Java): 热播/新片/高分/剧集/动漫五榜全部以片源提供的评分（豆瓣分）从高到低排序，同分才参考收录源数/年份/画质；无评分条目不进榜；每张卡片显示聚合后的最高分；副标题与页面说明同步改为评分口径。
- **Sizes** (new features cost a little): Windows EXE 2,727,424 → **2,785,792 B**; Android APK 284,831 → **301,215 B**; Linux tar.gz 2,567,073 → **2,625,335 B**; deb 2,579,406 → **2,641,340 B**.

### Verified
- `go test ./...` green (new tests for people parsing/index, Baike parsing & film-person filtering, probe-word filtering, related scoring/series keys).
- End-to-end (headless server + headless Edge): `战狼2` cast grid 16 cards (12–16 real portraits depending on CDN/douban throttle), no horizontal overflow; related returned 11 titles (`战狼/狼牙/杀破狼2/敢死队2/男儿本色/杀破狼/智取威虎山/图雅的婚事/小李飞刀/月蚀/功夫小子闯情关`), zero commentary/edition duplicates; search stream 吴京: person event at 0.06s + expanded rows at ~3.0s; 余男: 0.06s + 1.9s; click cast → `#/search?q=吴京` 8–11 cards labelled 出演作品.
- Android: APK builds, v2+v3 signatures verify, `resources.arsc` STORED, shared new web UI embedded; not GUI-tested on a device (no emulator in this environment).

## [1.0.7] - 2027-01-02

### Fixed
- **Titlebar drag was intermittent**: the window followed the pointer through one `POST /api/window/move` per `pointermove`; whenever the page or the local socket was busy, moves were dropped mid-drag, dragging did nothing while maximized, and most of the titlebar was covered by non-draggable controls. `winCtrl.StartDrag` now runs a native cursor loop (`GetCursorPos` + `GetAsyncKeyState`, 8 ms tick, ends when the left button is released), restores a maximized window under the cursor before dragging, and JS only starts it after a 3 px threshold (click suppression preserved). The old per-move path stays as a fallback; `/api/window/drag` reports whether the pointer actually moved.
- **Wrong Bilibili bangumi match**: `scorePGCHit` accepted partial title overlaps, so e.g. 「弹速狂飙」 was attached to 「狂飙」 (and cached for 12 h). It now requires similarity ≥ 0.75, and the danmaku cache key carries a matching-policy version (`m3`) so stale wrong matches are ignored.
- **hls.js worker blocked by CSP**: the strict policy lacked `worker-src`, so hls.js fell back from its worker with a console CSP error. Added `worker-src 'self' blob:`.
- **Android 弹幕候选接口缺失**：Java 端原先没有弹幕源候选接口，只能单一来源；现已在 `IqiyiDanmaku.java` / `DanmakuService.candidates` / `ApiRouter` 补齐同款路由与逻辑。

### Added
- **多弹幕源 (multi-source danmaku)**: new keyless **iQiyi** provider (public search → album episode list → 300 s zlib bullet segments; verified 5666 comments for 狂飙 ep.1). Bilibili is split into 「哔哩哔哩番剧」 (official PGC) and 「哔哩哔哩」 (UGC uploads); DandanPlay / self-hosted danmu_api join when configured. New endpoints `POST /api/danmaku/candidates` and `POST /api/danmaku/fetch` with `candidate`; the danmaku sheet shows 弹幕源 chips (自动选择 + each match) and switching supersedes an in-flight request. Auto order is PGC → iQiyi → UGC. Implemented in Go and Java with identical contracts.
- **Detail page**: 演职员 row (director + cast initials avatars) and 相关推荐 poster wall (same franchise prefix first, then same genre; filled asynchronously with one title search when the home shelves are thin — never added to search history).
- `scripts/minify-web.mjs` (esbuild) minifies the web assets into `desktop/webui/min/`; `pack_embed.go` and `build-apk.sh` prefer those files. `min/` is git-ignored.

### Changed
- **Smaller**: APK 391,408 → **284,831 B (-27%)** (hls.js removed from Android — system WebView plays HLS natively — plus minified assets + WebP icons); Windows EXE 2,772,992 → **2,727,424 B**; Linux tar.gz 2,608,861 → **2,567,073 B** (minified assets, `x/text` replaced by an embedded GBK table for subtitle decoding).
- **Lighter**: Go heap limit 32→24 MB, GC 50→35; WebView2 disk cache 64→32 MB; detail cache 180/240→120/160; image cache 120→80 (keep 48); idle connections 32/12/45 s→32/10/20 s; HLS buffers VOD 30 s/36 MB→24 s/26 MB, live 16 s/20 MB→12 s/14 MB; Android home deadline 1.8 s→1.0 s, live 4.8 s→3.0 s, search probe 6.5 s→5.0 s. Measured headless core: 27.1 MB working set idle, 28.1 MB after 15 home requests.
- **Faster**: Home first window 1.1 s→0.7 s (hard cap 3.6 s→3.0 s); live wait 6 s→3.8 s; startup does no network work.

## [1.0.6] - 2027-01-02

### Fixed
- **The「清空记录」button looked dead**: a quick double-click on 清空记录 opened the confirmation dialog and the second click landed on its dimmed backdrop, which the dialog treated as "cancel" — the dialog vanished instantly and nothing was cleared. Confirmation dialogs no longer close on backdrop clicks (use ×, Esc or 取消), ignore backdrop clicks during the first 350 ms after opening, and label buttons distinctly (清空观看记录 / 清空搜索记录 / 确认清空). Verified on the settings page, the library history tab and the search idle view (10/10 CDP checks, including double-click and Esc paths).

### Security / content safety
- **Adult content is now blocked end to end, not only by title keywords.** Each catalogue's own class list is audited during preset sync: adult/erotic categories are remembered by id and name, so rows and details that belong to them are rejected even when the title is intentionally neutral (this was the main leak: previously only title vocabulary was matched).
- Android XML catalogues (`parseXmlList`) now go through the same adult / spam / micro-drama filter as JSON rows; Android categories drop adult labels; Android details return an error for filtered rows instead of falling back to raw metadata (same fix on the Go detail path for JSON and XML).
- Preset audit is stricter: searches whose adult share exceeds 15% (was 35%), latest uploads whose adult share exceeds 15%, or where ad-promo titles exceed 45% disqualify a source. Sources are graded and ranked: clean latest uploads/ad-light first; mixed catalogues (almost every public CMS carries an `伦理片` class) are still data-filtered by class id and only fill remaining slots when fewer than six clean sources survive.
- IPTV lists are audited too: lists with more than 10 (or 3%) adult channels are dropped outright; lists with a few are filtered and ranked after clean lists; promo-heavy lists (>15% junk channels) are dropped. `IsAdultLiveChannel` / `IsJunkLiveChannel` are shared by Go and Android and cover 成人/伦理/理论片/午夜/写真/自拍/无码/里番/福利 etc.
- Disk caches are versioned with `safe-v3`: shelf and live snapshots written by older builds are discarded, and every item/channel is re-checked while loading, so an upgrade cannot replay previously cached adult rows. Final Home/Browse/Search/Detail responses are re-sanitized in the manager layer.

### Performance / startup
- Startup does no network work: the eager `Warm()` call was removed from server start, shelf and live snapshots load lazily on the first Home/Live request, and `NewManager` no longer reads the live cache synchronously. Cold start answers `/api/ping` within ~100 ms, `/api/bootstrap` in ~2 ms and cached `/api/home` in ~60 ms (measured).
- Home first paint window 1.1 s -> 0.7 s (hard cap 3.6 s -> 3.0 s); live wait window 6.0 s -> 3.8 s. Preset probing uses 8 candidates in parallel and audits only candidates that passed both searches (sequential audit per candidate) so probes do not compete with their own searches.
- Connection pools enlarged for HTTP/1.1 (`MaxIdleConnsPerHost` 4 -> 12 for catalogues, 8 -> 16 for the media proxy).
- Player: larger VOD forward buffer (30 s / 36 MB) with back-buffer 20 s, `startFragPrefetch`, more fragment retries; live buffer raised slightly (16 s / 20 MB).

### Size
- Windows EXE 2.92 MB -> 2.77 MB (-5%), Linux tar.gz 2.76 MB -> 2.61 MB (-5%): build uses `-tags nethttpomithttp2` (drops the bundled HTTP/2 client); Android APK 481 KB -> 391 KB (-19%) via WebP launcher icons (every launcher bitmap converted; 110 KB -> 52 KB).
- Android startup sync is delayed 900 ms so first paint does not compete with 30+ probe requests; home wait window 1.8 s -> 1.0 s, live wait 4.8 s -> 3.0 s.

### Android fixes carried over from the unreleased 1.0.6 work

### Fixed
- **Android「片单还是空的 / 同步一直不成功」**: `PresetSync` cut the probe pool off after 48 s while 29 candidates × two probes on slow mobile networks need longer, so the last batches were dropped and the first run could end with zero sources. It now runs 16 probes in parallel and waits up to 110 s; when every probe still times out it enables a conservative 10-source static subset (state `done`, detail notes the fallback) so a first-run home screen is never empty. The Go side got the same fallback, 12-way probe concurrency and a 6 s detail timeout.
- **Android page drawn under the status bar / gesture bar**: Android 15 (targetSdk 35) forces edge-to-edge, so the status-bar clock overlapped the top search box and the bottom nav sat under the gesture bar. The activity now pads its root view by `systemBars | displayCutout | ime` insets on every Android version.
- **Android could not go landscape fullscreen**: the player's fullscreen only used the web fullscreen API, which stays portrait while auto-rotate is locked. A native bridge method `CatTVNative.setFullscreen(boolean)` now rotates to sensor-landscape, hides the system bars, keeps the screen on and restores `fullSensor` + insets on exit / back / pause; the web fullscreen hook keeps working too.
- **Home empty state misled first-run users**: while the built-in pack is still being probed the page now shows 「正在实测片源…」 instead of 「片单还是空的」; a failed sync shows the reason with 重新同步片源 / 手动添加片源 buttons.

### Changed
- **Mobile layout (all platforms)**: phone-first CSS layer — 8px gutters, 40px search box, bottom nav 54px targets with 21px icons, larger empty-state cards and 44px buttons, smaller player buttons and a compact landscape layout for short viewports (`max-height: 480px`), plus a spinning sync icon. Verified at 390×844 and 844×390 with zero horizontal overflow on home / settings / sources.
- **Android speed**: home waiting window 3.6 s → 1.8 s (cached sources still answer instantly); search probe timeout 6 s → 5 s.
- **Kid-safer live lists**: IPTV channels and groups matching adult keywords (成人 / 伦理 / 情色 / 18禁 / 午夜 / 写真 / 自拍 / 裸聊 …) are dropped on both Go and Android, alongside the existing promo filters.
- Version 1.0.6 (`versionName 1.0.6` / `versionCode 7`).

## [1.0.5] - 2027-01-01

### Fixed
- **Android install failure "无效安装包"**: the packaging step rewrote the APK with Python and compressed `resources.arsc` in the process. Android 11+ refuses any `targetSdk >= 30` package whose `resources.arsc` is DEFLATED, which is exactly the failure users saw in the system installer. The rewrite now keeps every entry's original storage method, writes `classes.dex` with a fixed timestamp, and fails the build if `resources.arsc` ends up compressed before signing.
- **Windows without WebView2 Runtime no longer stalls**: startup pre-checks the runtime (`GetAvailableCoreWebView2BrowserVersionString`) instead of surfacing a blank window plus the 15 s watchdog. If it is missing or `newWebView` fails, catTV falls back to an Edge `--app` window (`--app=<url> --user-data-dir=<data>/edge-app --window-size=1380,880`), which Windows 10/11 ship by default, so nothing needs to be downloaded. Closing that window exits the app. Only if Edge is absent too does the user get an actionable message; native pin / mini-window controls degrade to informational toasts in this mode.
- Hero card no longer shows raw catalogue scores below 6 (sites ship `2.0`-style placeholder values that read like a bug).

### Security
- Update payloads must be `https` (`CATTV_ALLOW_INSECURE_UPDATE=1` is only honored for local testing), so the digest check can no longer be defeated by a plain-http swap.
- The bundled page now ships a strict CSP (`script-src 'self'`, no inline scripts — the theme pre-paint moved to `assets/js/prepaint.js`; every inline `onerror=` handler was replaced by one delegated capture-phase error listener), plus `X-Frame-Options: DENY` on the index response.
- Android hardening: `allowBackup=false`, `MIXED_CONTENT_NEVER_ALLOW`.

### Changed
- Old-WebView compatibility: replaced the two `.hero:has(...)` rules with a `has-poster` class rendered by JS and added a `color-mix()` fallback, so Chrome < 105 / < 111 WebViews render correctly.
- CI now runs `go test ./...` on the Windows and Linux jobs, and the publish job takes the release tag from the `workflow_dispatch` version input instead of a hard-coded `v1.0.4` (artifact names use the workflow-level `VERSION` env).
- New unit tests for the source package: adult/junk/spam filters and the search relevance ranking (`GroupItemsForQuery`).

## [1.0.4] - 2027-01-01

### Added
- **In-app self-update**: the update dialog now downloads, verifies and installs inside catTV. `internal/selfupdate` streams the platform asset with live progress / speed / size, verifies the GitHub release `digest` (SHA-256) before making it installable, and exposes `POST /api/update/download|progress|install|cancel`. Windows stages a `.bat` that waits for the process to exit, swaps the EXE and relaunches; Linux unpacks the `.tar.gz` and relaunches; Android ships `AppUpdater` + `UpdateFileProvider` (downloads to cache, then opens the system package installer); servers without the endpoints fall back to the release page.
- **Two-phase search**: `CMS.searchPage` / `SearchMore` stream page 1 from every source first (`phase: "fast"`) and deep pages 2–4 afterwards (`phase: "more"`), stopping deep paging once an exact title hit is found. Results are re-ranked by relevance (exact 100 > prefix 70 > contains 40 > reverse contains 20) then coverage, on both desktop and Android.
- **Share-page resolver**: `/api/resolve` (Go) and `ApiRouter.apiResolve` (Java) extract the real `.m3u8` / `.mp4` from `/share/` and `/play/` landing pages returned by some sources; the player resolves such lines before choosing HLS vs progressive.

### Fixed
- **Confirm dialog left an invisible full-screen blocker**: clicking a confirm dialog's backdrop resolved the promise without closing the modal, so the next click on the confirm button did nothing (history was not cleared) and every later click — including the titlebar close X — was swallowed by the stale `.modal-backdrop`. `openModal` now supports `onClose`, every close path (X, Escape, backdrop, programmatic) funnels through it, and `confirmDialog` resolves exactly once.
- **Titlebar close X did nothing**: `winCtrl.Close()` now posts `WM_CLOSE` straight to the frame window (go-webview2's wndproc destroys the window and quits the message loop) with a 4-second watchdog that force-exits if the loop is wedged, instead of relying on the UI-thread dispatch queue.
- **Shortcuts dying after a while / after toggles**: `SetFocus` called from HTTP handler goroutines is ignored by Windows (a thread can only focus windows it created), so fullscreen / mini / pin toggles (and returning to the app) could leave keyboard focus on the frame. Focus now moves to the WebView child through `wv.Dispatch` on the UI thread, and `WM_ACTIVATE` re-focuses the page whenever the window becomes active. Player shortcuts also ignore focus left on range sliders / buttons (`isTextEntry`) and the progress readout tracks `_seeking` instead of `activeElement`, so dragging the seek bar no longer freezes the timer or kills Space/F/L/arrows.
- **Stale UI after updates**: bundled assets are unhashed and were served with `max-age=3600`; both the Go server and Android `LocalServer` now send `Cache-Control: no-cache` for `/assets/*`, so a WebView never keeps running an older build's `app.js` / `util.js`.
- **Unreliable sources**: stricter audit — dual probes (`庆余年`, `甄嬛传`), a candidate must return relevant results (titles must actually contain the query), adult-content share over 35% rejects the site, search failure is retried once, and a real playable link (`.m3u8/.mp4/.flv/.mkv` or a `/share/` / `/play/` page) is required. Removed the out-of-bounds 森林资源 (`slapibf.com`) and query-ignoring 无尽资源 (`wujinapi.com/.me`).

### Changed
- **Faster & lighter**: `Home` first wait 1.5s → 1.1s (hard cap 3.6s, per-source 3.8s, fresh window 8 min); discover `browseAll` fetches every source concurrently with a 2.6s collection window and 45s in-memory cache; `Live` caches 5 min in memory plus a 7-day disk cache (`cache/live_channels.json`) with stale-while-revalidate; `Detail` keeps a 10-min in-memory cache; browsing no longer goes through the 6-source concurrency cap.
- Content filter expanded (adult vocabulary + short-drama junk types); live preset candidates 7 → first 5 healthy.
- Source pack: 25 site groups / 29 candidate URLs (`PresetVersion = 7`), still up to 15 enabled + 3 backups.
- Version bumped to 1.0.4 across desktop, Linux, Android (`versionName 1.0.4` / `versionCode 5`), scripts, workflow and docs. Sizes: Windows EXE 2.78 MiB, Android APK 0.47 MiB, Linux tar.gz / DEB 2.63 MiB.

## [1.0.3] - 2027-01-01

### Fixed
- **Quality button always present**: the control-bar button used to be hidden unless the HLS manifest exposed more than one level. It is now always visible: multi-level HLS lists every level with bitrate and switches immediately (`currentLevel`), single-level HLS / MP4 reports the current resolution and explains why there is only one level.
- **Seek bar no longer pauses after release**: the click generated after dragging the progress bar bubbled to the player overlay and toggled play/pause right after seeking. Overlay taps now ignore the control bar / popovers, seeking resumes playback from both playing and paused states, and the seek hit area grew from 4 px to 16 px.
- **Window drag rewritten**: dragging is driven by pointer events + `POST /api/window/move` (`SetWindowPos` on the Win32 window), because WebView2 keeps mouse capture in its own process. Pointer capture is only taken after the drag threshold so normal clicks on the brand and titlebar buttons keep working.
- **Android APK installation failure**: the signing keystore (`android/cattv.keystore`) is now tracked in git and shared by local builds and CI (CI previously generated a fresh key per run, causing signature mismatches on upgrade). APKs are signed with v1 + v2 + v3 schemes, zipalign-verified and apksigner-verified; version 1.0.3 / versionCode 4 installs over 1.0.2.

### Changed
- **Source pack expanded**: 23 VOD site groups (32 candidate URLs, mirrors grouped) with up to **15 enabled + 3 backups**; 7 live-list candidates with the first **5** healthy lists kept. `PresetVersion = 6`; desktop and Android packs stay in sync.
- **Faster & lighter**: home first-response window 1.5 s / 4.5 s and partial results re-fetched once; home shelves warmed right after preset sync; HLS buffers tightened (forward 30/60 s → 20/40 s, back buffer 30→15 s, 32→24 MB); small repeated frosted overlays use solid translucent fills and main glass blur reduced 34→26 px; Go heap limit 48→32 MiB, HTTP idle pool and image cache trimmed (180→120 files); WebView2 arguments reduced to four playback-critical switches with an automatic retry using stock arguments if the tuned launch fails.
- Version bumped to 1.0.3 across desktop, Linux, Android, scripts, workflow and docs.

## [1.0.2] - 2027-01-01

### Fixed
- **Control bar no longer covers subtitles**: the bottom bar is now a compact centered glass strip (max 840 px, shorter) instead of stretching edge to edge, and native captions shift up 92 px while the bar is visible (84 px on small screens), returning when it fades.
- **Scrubbing the progress bar auto-resumes playback**: releasing the seek slider seeks and calls `play()` immediately (and resumes again on `seeked` if a pause slipped in while buffering), so the user no longer has to press play after dragging.
- **Window no longer stays on top unintentionally**: fullscreen still covers the taskbar while active, but `WM_ACTIVATE` drops topmost as soon as the window loses focus (unless pinned); restoring/exiting fullscreen and mini windows respect the pinned state. Window actions run directly from the HTTP goroutine (no 900 ms WebView dispatch stall).
- Mobile (≤600 px) control bar hides secondary buttons and keeps the quality label on one line.
- **Home no longer shows 「片单还是空的」 while sources are warming up**: cold starts returned empty shelves after 2.2 s and the client kept the "add a source" empty state forever. The server now keeps waiting up to 6 s when nothing arrived in the first 2.2 s; the client keeps the skeleton, retries the home fetch up to 6 times (1.2–4.2 s back-off), never overwrites rendered shelves with an empty result, and falls back to a dedicated "sources did not respond" state (reload / sources buttons) instead of asking the user to add sources.
- **Window dragging works again**: `-webkit-app-region: drag` swallowed the titlebar mousedown events before the JS handler could call `/api/window/drag`, and `StartDrag()` called `ReleaseCapture()` from the HTTP goroutine (capture belongs to the UI thread), so the DefWindowProc move loop exited at once. The titlebar is now `no-drag` + JS-driven (brand area included) and `StartDrag` dispatches `ReleaseCapture + WM_NCLBUTTONDOWN(HTCAPTION)` to the UI thread.
- Relative `--data-dir` paths are resolved to absolute before being used as the WebView2 user-data folder (WebView2 silently kept the window blank with a relative folder).

### Added
- **Quality switcher**: multi-level HLS streams expose a quality button (auto / current, e.g. `自动·720P` / `1080P`) with a popover listing every level and bitrate, live `LEVEL_SWITCHED` sync and a remembered preference (`mj-quality-pref`); hidden for single-level / MP4 streams.
- **Pin (always-on-top) button** on Windows (`T`): toggles `SetWindowPos(HWND_TOPMOST/HWND_NOTOPMOST)` through `POST /api/window/top`, with `top` included in `/api/window/state`; hidden on Android/Linux.
- Control row regrouped: playback group left; quality, speed, danmaku, subtitles, episodes, sources, volume, pin, lock, mini, fullscreen on the right with dividers.

### Changed
- **Much smaller binaries**: build scripts run UPX `--best --lzma` when available (bundled `upx` and CI steps added). Windows EXE 8.39 MB → **2.84 MB** (−66%), Linux core 7.70 MB → **2.62 MB**, tar.gz 3.50 → **2.69 MB**, DEB 3.51 → **2.70 MB**, APK 0.49 → **0.46 MB**.
- **Faster first paint**: per-source home shelves are persisted to `cache/home_shelves.json`, warmed at server start and served stale-while-revalidate (first request after a restart drops from ~3.4 s to ~7 ms; `stale` flag + one silent refresh in the client); stale cached shelves no longer block on upstream timeouts.
- **hls.js lazy-loaded** on first stream and switched to the light build (296 KB / 90 KB gzip vs 415 KB / 125 KB), so the home page no longer blocks on the player library.
- Version bumped to 1.0.2 (Android `versionName` 1.0.2, `versionCode` 3; workflow, scripts and docs updated).

## [1.0.1] - 2027-01-01

### Fixed
- **Keyboard shortcuts going dead**: focus left on hidden inputs/buttons or a stuck IME composition (keyCode 229 / isComposing) swallowed Space/F/arrows/L. Clicking anywhere non-editable now releases field focus, the player grabs focus on open, shortcuts trust `code`/`key` outside inputs, and buttons blur after click so Space no longer re-triggers them.
- Dark theme ambient mesh was overridden by an older higher-specificity rule, leaving the frosted glass without colour to refract.

### Added
- **Real frosted glass (Theme v7)**: vivid amber / teal / rose / violet ambient mesh behind the UI, lighter glass fills with 34px chrome blur and 26px panel blur at 175–185% saturation, glass Hero caption card, frosted filter bar / detail / settings panels / controls / toasts; light "warm paper" theme included, plus a graceful fallback when `backdrop-filter` is unavailable.

### Changed
- **Smaller download & footprint**: embedded web assets are pre-compressed at build time (`pack_embed.go`; 812 KB → 228 KB, 72% smaller), Windows EXE 9.08 MB → 8.39 MB, Linux binary 8.37 MB → 7.70 MB, Linux tar.gz 3.50 MB / DEB 3.51 MB, APK 0.49 MB. Go heap limits lowered to 48 MiB with GC at 40 (idle heap ≈ 1.7 MB); WebView2 launched with a single renderer process, background networking/components/sync/extensions/translate/breakpad disabled, disk cache capped at 32 MB and media cache at 16 MB; image disk cache trimmed from 420→180 files (120 kept); fewer idle HTTP connections.
- Simplified Windows ico to 16/32/48/256 px (icon resource 103 KB → 73 KB).
- Version bumped to 1.0.1 (Android `versionName` 1.0.1, `versionCode` 2).

## [1.0.0] - 2027-01-01

First public release with the catTV brand and icon (an amber cat whose face is a tiny TV showing a play button).

### Added

- **Player lock**: lock button in the controls or `L`; locks buttons, gestures and keyboard shortcuts, leaving only a floating "已锁定 · 点击解锁" pill.
- **Mini window**: Windows native always-on-top 460×272 mini window; in-page floating mini player (380×214) for browser/headless environments; Android native Picture-in-Picture (Android 8.0+) with a video-only layout.
- **Update checker**: `/api/update/check` on desktop and Android. Checks GitHub Releases on launch (and from Settings), compares semantic versions and shows a dialog with the new version, release notes, per-platform download buttons and a release-page link. `CATTV_UPDATE_FEED` overrides the feed.
- **Linux client**: static amd64 core (`main_linux.go`) hosting the embedded UI and opening the default browser; packaged as portable `tar.gz` and Debian `deb`.
- **Horizontal shelf arrows + drag-to-scroll** for home shelves and the continue-watching row.
- Update modal styles, lock/mini/floating/PiP layouts (Theme v6), catTV brand lockup (Theme v5.2).
- New icons: `branding/icon.svg` (256) plus generated ICO/PNG/Android densities and base64 build assets for CI.
- Gradle-free Linux packaging (`scripts/build-linux.sh`, `scripts/make_deb.py`).
- `CHANGELOG.md`, release notes, SVG banner, rewritten README.

### Changed

- Renamed the product to **catTV** (previously worked as Lumen / Shizhen / Mujian). Data folder defaults to `%APPDATA%\catTV` (Linux: `~/.config/catTV`), reusing an existing legacy folder if present. Android applicationId stays `com.mujian.app`, `versionName` is `1.0.0` (`versionCode` 1).
- Unified all version strings to `1.0.0`.
- Refreshed UI layers: deep-graphite "night cinema" dark theme, warm-paper light theme, film grain and vignette, glass pills, section beam headings, medal colours for the top three ranks, glass panels on the detail page.
- Cross-source detail fallback: when a source returns metadata without playable lines, catTV searches other healthy sources for the same title and serves the first playable detail with a notice.
- Internal pinyin line names (`jinyingyun`, `ffm3u8`, …) are shown as `线路 N`.
- Removed marketing subtitles such as the old "统一分类 · 跨片源去重 · 已过滤广告与不良内容" line.
- `rsrc.syso` renamed to `rsrc_windows_amd64.syso` so the same Go module builds for Linux.

### Fixed

- Dead-end detail pages for items whose upstream `vod_play_url` was empty (e.g. `$$$`).
- Shelves could not be scrolled by mouse on desktop; arrows and drag now work and the scrollbar stays hidden.
- Update, mini-window and PiP states are cleaned up when the player closes.

### CI / Release

- `.github/workflows/build.yml` now builds Windows EXE, Linux `tar.gz` + `deb`, and the Android APK, runs headless health checks, generates `SHA256SUMS.txt` and publishes/updates the `v1.0.0` GitHub Release.

## [1.0.0-rc] - earlier iterations (pre-public)

- Multi-source aggregation engine (Apple CMS JSON/XML, M3U live lists), curated source pack with probe filtering, circuit breaker and auto-failover.
- Unified 17-category browser, five real-time rank boards, streamed NDJSON search, detail pre-warming and playlist caching.
- Subtitles (Subf2m keyless + OpenSubtitles), multi-provider danmaku (Bilibili, Dandanplay, danmu_api, local import), Canvas danmaku engine.
- Live TV fixes: never cache live playlists, flush segments, stall watchdog and URL health memory.
- Frameless WebView2 window, single instance, watchdog, Windows fullscreen/maximise/minimise controls.
