# Changelog

All notable changes to catTV are documented here. The format loosely follows Keep a Changelog and the project uses semantic versioning.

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
