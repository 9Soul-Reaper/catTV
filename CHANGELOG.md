# Changelog

All notable changes to catTV are documented here. The format loosely follows Keep a Changelog and the project uses semantic versioning.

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
