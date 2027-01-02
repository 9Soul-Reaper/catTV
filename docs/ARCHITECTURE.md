# 架构说明

暗箱（Obscura）在两个平台上共用同一套思路：**一个只监听 127.0.0.1 的本地服务 + 一份原生 JS/CSS 界面**。

- Windows：Go 进程内嵌 WebView2 窗口，界面由 `go:embed` 打进 EXE。
- Android：Java 进程起一个基于 `ServerSocket` 的回环 HTTP 服务，界面资源打进 APK 的 `assets/web`，由系统 WebView 加载。

两端对外暴露的 `/api/*` 路径、请求体与响应 JSON 字段保持一致，因此 `desktop/webui` 与 `android/app/src/main/assets/web` 是同一份代码（Android 构建脚本在打包前会同步一次）。

```text
┌──────────────────────────── Windows ────────────────────────────┐
│  Obscura.exe (Go)                                               │
│  ┌──────────────┐   HTTP 127.0.0.1:<随机端口>  ┌──────────────┐  │
│  │ WebView2 窗口 │ ◄──────────────────────────► │ 本地服务     │  │
│  │ (共享前端)    │   Cookie/Token 鉴权          │ + 源引擎     │  │
│  └──────────────┘                              └──────┬───────┘  │
└───────────────────────────────────────────────────────┼─────────┘
                                                        │ 并发 HTTP
                                                  片源 / 直播 / 字幕 / 弹幕
┌──────────────────────────── Android ────────────────────────────┐
│  MainActivity (Java)                                            │
│  WebView ──► http://127.0.0.1:<随机端口> ──► LocalServer         │
│                                              ├ ApiRouter         │
│                                              ├ SourceEngine      │
│                                              ├ DanmakuService    │
│                                              ├ SubtitleService   │
│                                              └ Proxy             │
└─────────────────────────────────────────────────────────────────┘
```

## 1. 进程与线程模型

### Windows

| 组件 | 说明 |
| --- | --- |
| `main.go` | 解析参数、决定数据目录、启动本地服务、创建无边框 WebView2 窗口 |
| WebView2 窗口 | 通过 `go-webview2` + Win32 子类化实现自定义标题栏、拖动、最小化/最大化/全屏；窗口按钮通过 `/api/window/<action>` 调用原生操作 |
| 本地服务 | `net/http`，监听 `127.0.0.1` 随机空闲端口；`/` 页面需要 `?token=` 换取 `HttpOnly; SameSite=Strict` 的 `mj_session` Cookie，API 同时接受 Cookie 与 `X-Mujian-Token` 头 |
| 后台任务 | 首次启动时 `AutoSyncPresets()` 在独立 goroutine 同步源仓并健康检查；界面轮询 `/api/presets/status` 展示进度 |

内存策略：

- 应用自身 Go 进程常驻堆约 **6–10 MB**（`/api/health` 返回 `goHeapMB` / `goSysMB` 可自查），静态资源嵌入二进制，不落盘解压。
- 界面由系统 WebView2 渲染，WebView2 的进程内存由 Edge 运行时管理，不计入 Go 进程；这是 Windows 端选择 WebView2 而非 Electron 的核心原因（Electron 需要随应用分发 ~150 MB 的 Chromium）。
- 毛玻璃只作用于顶栏、侧栏、弹层与播放器控件，列表与海报不做 `backdrop-filter`，避免整屏合成层导致滚动掉帧。
- 图片经本地 `/api/image` 代理与磁盘缓存（`cache/images`），列表使用 `loading="lazy"`，首页不预载详情大图。

### Android

| 组件 | 说明 |
| --- | --- |
| `MainActivity` | 创建 `WebView`，启动 `LocalServer`，处理全屏自定义视图、文件选择、返回键、前后台暂停 |
| `LocalServer` | 每个连接一个线程（`Executors.newCachedThreadPool`），HTTP/1.1 keep-alive 关闭（`Connection: close`），响应体直接写 socket；流式响应不写 `Content-Length`，靠关闭连接结束 |
| `Store` | `SharedPreferences` 存 `settings / library / sources / preset` 四段 JSON |
| `PresetSync` | 首次启动后台同步源仓并做健康检查 |
| 网络 | `HttpURLConnection`；`Net` 手动跟随重定向、处理 `gzip/deflate`（B 站弹幕 XML 是裸 deflate 或 gzip） |

Android 端没有任何第三方依赖（无 OkHttp、无 Kotlin 协程、无 AndroidX），APK 约 403 KB（dex 约 150 KB，其余为共享前端与图标）；内置演示视频与海报素材已移除。

## 2. 启动时序（关键：首屏不等远程）

```text
窗口/WebView 加载 → /?token=… → 服务端 Set-Cookie 并返回 index.html
   → api.bootstrap()（设置、片单、片源状态、源仓状态）
   → api.ping()               ← 页面心跳，供桌面端看门狗确认 WebView2 真的渲染了
   → api.home({builtin:1})   ← 现在恒返回空列表（内置片库已移除），保留接口兼容
   → api.home({builtin:0})   ← 各片源区块并发加载，2.2 秒窗口内先到先显示，骨架屏保持到首批到达
   → 首屏渲染完成，移除启动遮罩
   → 若源仓处于 idle 且从未同步：触发 /api/presets/sync
```

源码位置：`desktop/webui/assets/js/app.js` 的 `boot()` 与 `loadHomeBuiltin()/loadHomeFull()`。

## 3. 并发搜索（流式）

1. 前端调用 `/api/search/stream?q=…`，服务端以 `application/x-ndjson` 流式返回。
2. 对每个已启用并且 `searchable != false` 的 CMS 源提交一个任务，用信号量限制同时进行的请求数（`settings.concurrency`，默认 40，范围 4–96）；单源超时 `searchTimeoutMs`（默认 7000 ms）。
4. 每个源返回即写一行 `{"type":"result", …}`，前端 `onEvent` 立刻追加卡片并更新状态条。
5. 全部结束或总超时后写 `{"type":"done"}`；前端对超时未返回的源标记为「超时未返回」。
6. 前端对同一影片标题做分组（`groupKeyOf`），把多个源的结果合并成一张卡片，点开详情后可切换线路。

实测（Windows，精选源同步后 8 个 CMS 源）：搜索「庆余年」8 个源均返回，合计 32 条（按片名聚合前），全程约 2–3 秒。

## 4. HLS / 视频中转

所有远程媒体都经过本地 `/api/proxy?url=…&ref=…&ua=…`：

- 携带片源要求的 `Referer` / `User-Agent` 请求上游，透传 `Range`，支持拖动进度。
- 识别 `m3u8`（按 URL 后缀、`Content-Type`，或读前几 KB 嗅探 `#EXTM3U`），把其中的分片、子清单、`EXT-X-KEY` 的 `URI=` 改写成继续走本地代理的相对地址。这样相对路径、加密分片、嵌套子清单都不需要前端处理。
- 图片走 `/api/image`，按 URL 的 SHA-1 落盘缓存（`cache/images`），单张限制大小。

## 5. 存储

| 数据 | Windows | Android |
| --- | --- | --- |
| 设置 / 片单 / 观看记录 / 片源配置 / 源仓状态 | `%APPDATA%\Obscura\state.json`（原子写入：临时文件 + 重命名） | `SharedPreferences`（`mujian_state`） |
| 图片缓存 | `%APPDATA%\Obscura\cache\images` | `cacheDir/mujian/images` |
| 字幕缓存 | `%APPDATA%\Obscura\cache\subtitles` | `cacheDir/mujian/subtitles` |
| 弹幕缓存 / 本地弹幕池 | `cache\danmaku`、`danmaku-local.json` | `cacheDir/mujian/danmaku`、`filesDir/mujian/danmaku-local.json` |

观看记录保存 `position / duration / episodeName / line`，进度小于 1 秒按 0 处理（避免误触产生垃圾记录），列表上限 120 条，超出淘汰最旧。

## 6. 本地 API 一览

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| GET | `/api/bootstrap` | 启动数据：设置（脱敏）、片单、片源状态、源仓状态、版本 |
| GET | `/api/health` | 运行状态与内存指标 |
| GET | `/api/home?builtin=1|0&refresh=1` | 首页区块（跨片源聚合：今日精选 Hero + 分类板块 + 最新上架） |
| GET | `/api/browse?source=&cat=&page=` | 分类浏览；`source=all`（或留空）走统一分类聚合，单源也识别统一分类 id |
| GET | `/api/ranks` | 5 个影视排行榜（热播 / 新片 / 高分 / 剧集 / 动漫），基于聚合池实时计算 |
| GET | `/api/search/stream?q=` | NDJSON 流式并发搜索 |
| GET | `/api/detail?source=&id=` | 影片详情（含线路与集数） |
| GET | `/api/live?refresh=1` | 直播分组与频道（同名频道规范化合并 ≤6 条线路；`refresh=1` 跳过 5 分钟缓存） |
| GET/POST/DELETE | `/api/sources`、`/api/sources/import`、`/api/sources/test`、`/api/sources/toggle` | 片源管理 |
| GET/PUT | `/api/settings` | 读写设置（返回时抹去 API Key） |
| GET/POST/DELETE | `/api/library`、`/api/history`、`/api/history/clear`、`/api/favorites`、`/api/search-history/clear` | 片单与历史 |
| POST | `/api/subtitles/search`、`/api/subtitles/download`、`/api/subtitles/convert` | 字幕 |
| GET | `/api/subtitles/file/<id>.vtt` | 字幕文件 |
| POST | `/api/danmaku/fetch`、`/api/danmaku/send`、`/api/danmaku/import`；GET/DELETE `/api/danmaku/local` | 弹幕（含本地 XML/JSON 弹幕文件导入） |
| GET/POST | `/api/presets/status`、`/api/presets/sync` | 内置源仓 |
| GET | `/api/proxy`、`/api/image` | 媒体与图片中转 |
| GET | `/api/ping` | 页面心跳（桌面端看门狗据此判断 WebView2 是否真正渲染） |
| POST | `/api/window/<action>` | 仅 Windows：最小化 / 最大化 / 关闭 / 拖动 / 全屏 / 状态（Android 返回 501） |

错误统一为 `{"ok": false, "error": "中文说明"}`，前端 `request()` 抛出带 `status` 的 Error 并显示 toast。

## 7. 安全边界

- 本地服务只绑定 `127.0.0.1`；页面与 API 全部要求会话令牌（启动时随机生成，Android 每次启动重新生成；Windows 支持 `--token` 便于自动化）。
- `bootstrap`、`settings` 等返回给界面的 JSON 中不含 OpenSubtitles API Key、弹弹play AppSecret；`PUT /api/settings` 传空字符串表示「保留原值」，需显式传 `clearSubtitleKey` / `clearDanmakuKey` 才清除。
- `proxy` 只接受 `http/https` 且拒绝云元数据地址（`169.254.169.254`、`metadata.google.internal`），并对图片大小设上限。
- 前端所有动态文本经 `esc()` 转义后插入 DOM；字幕文件名经过白名单正则后才能作为缓存文件名。


## 6. 窗口与自愈（Windows 专属）

- **无边框**：窗口创建后改为 `WS_POPUP | WS_THICKFRAME | …`，再通过 `SetWindowLongPtrW(GWLP_WNDPROC)` 子类化窗口过程：`WM_NCCALCSIZE`（`wParam != 0`）直接返回 0，让客户区覆盖整个窗口；`WM_ERASEBKGND` 返回 1 避免系统擦背景。结果：窗口矩形 == 客户区（1380×880 实测一致），不会再有系统标题栏或顶部白边。
- **圆角与描边**：`DwmSetWindowAttribute(DWMWA_WINDOW_CORNER_PREFERENCE=2, DWMWA_BORDER_COLOR=DWMWA_COLOR_NONE)`，Win11 生效，Win10 忽略。
- **单实例**：`CreateMutexW("Local\\catTVSingleInstance")`，重复启动弹出提示后退出，避免两个实例争抢同一个 WebView2 用户数据目录。
- **看门狗**：页面启动时调用 `/api/ping`。若 15 秒内没有心跳（WebView2 运行时缺失/损坏），用 `MessageBoxW` 给出可操作提示并退出，而不是停在空白窗口。
- **数据目录**：Windows 默认 `%APPDATA%\catTV`；若旧版 `%APPDATA%\Obscura` 已存在则继续沿用（收藏/历史不丢）；WebView2 缓存放在 `%LOCALAPPDATA%\catTV\WebView2`（设置 `CATTV_DATA_DIR` / `MUJIAN_DATA_DIR` 时改用数据目录下的 `webview2`）。
- **源仓同步**：每次成功同步写入 `preset.version`；过期或首次启动时后台重新实测筛选，不阻塞首屏。


## 7. 响应速度与界面主题（v1.2）

| 环节 | 做法 |
| --- | --- |
| 首页 | 每源超时 4.2 s，聚合窗口 2.2 s；单源章节缓存 4 分钟；优先展示有海报的 12 部 |
| 搜索 | 流式 NDJSON，单源超时默认 4.5 s（可调），信号量并发；命中即显示 |
| 详情 | 结果缓存 2 分钟；打开详情时后台预热首个直链 HLS 主清单与子清单（写入代理清单缓存） |
| 起播 | 自动优先直链线路；识别视频网站落地页（iqiyi/youku/… 或 .html）立即换线；hls.js 设置 `testBandwidth:false`、`startLevel:0`；清单嗅探 `#EXTM3U` 失败即时换线；`manifestLoadingTimeOut` 8 s |
| HLS 代理 | 主清单缓存 8 秒、点播（含 `#EXT-X-ENDLIST`）缓存 25 秒；**直播清单（滑动窗口）永不缓存**；分片流式透传并逐块 flush（v1.0.0 修正直播播十几秒后卡死） |
| 主题 | 默认影院暗色（近黑 + 琥珀暖光 + 细描边毛玻璃），`:root[data-theme="light"]` 提供瓷白浅色；旧 `system` 设置一次性迁移为 dark |


## 8. v1.0.0：源健康、聚合与播放器修复

### 8.1 源熔断与自动接管（`internal/source/manager.go`、`aggregate.go`）

- `entry` 维护 `failures / downUntil`：预设点播源连续失败 2 次即进入 `down` 状态并冷却 4 分钟，期间首页与搜索直接跳过（不占并发槽），冷却到期自动试探一次。
- `maybeHeal` 单飞限频（同一 key 3 分钟一次）：后台先找预设备用源（同步时实测通过但 `enabled=false` 的源），没有则从白名单里找未安装的候选，用同样的「搜索 + 详情直链」探针验证；成功后把故障源置为停用、启用/新增备用源，并写一行「自动切换片源：A 失效，已由 B 接管」到源仓日志。
- `SyncPresets` 在 0 个源通过时不覆盖现有配置；合并窗口期间新增的用户源时不再把旧 preset 源合并回来（防止超过上限的幽灵源）。

### 8.2 聚合首页与统一分类（`aggregate.go`）

- `Home()` 汇总各源原始区块条目（按标题去重、保留评分/海报/简介更全的一条），生成 `home-hero`（今日精选）→ `home-latest`（最新上架 18 部）→ `热门电影 / 热播剧集 / 人气动漫 / 综艺纪录`（每块 ≥3 条才出现），每块带 `cat` 供「查看全部」跳转发现页。
- `browseAll(cat,page)` 并发（≤6 路，总预算 6 秒）对每个健康 CMS 源：先用 `ac=list` 分类表（10 分钟缓存）把统一分类映射到该源的 `tid`，映射不到则抓最新页按类型文本本地过滤；结果跨源去重、按质量与评分排序、最多 60 条，并回填聚合池喂养榜单。
- `Ranks()` 在聚合池冷启动时触发一次 `Home()`；五个榜单由 `(多源收录数, 评分, 年份, 质量)` 加权或排序得到，最多 20 条。榜单与首页共用同一份聚合池（上限 1200 条）。
- 聚合池：`source|vodId` 为键，`rememberAgg` 在首页与发现浏览后增量合并。

### 8.3 代理清单缓存策略（`internal/proxy/proxy.go`）

`playlistKind` 把清单分为 `master`（8 s）/`vod`（含 `#EXT-X-ENDLIST`，25 s）/`live`（不缓存）。响应头带 `X-Playlist-Kind`，播放器据此开启直播模式（无选集/进度、`liveSyncDurationCount=2`、追帧、看门狗）。上游 4xx/5xx 时清除该 URL 的清单缓存。媒体流每写一块即 `Flush`，直播分片不再等待写缓冲。

### 8.4 播放器稳定性与快捷键（`webui/assets/js/player.js`）

- **键盘**：同时判断 `e.key` 与 `e.code`，忽略 `isComposing`/`keyCode===229`（中文输入法不再吞掉单键）；`INPUT/TEXTAREA/SELECT/contentEditable` 聚焦时不拦截（`Esc` 先失焦）；点击播放器按钮后 `blur()`，空格不会“双触发”。
- **全屏**：`ToggleFullscreen` 进入时 `WS_POPUP` 铺满显示器并 `HWND_TOPMOST + SetForegroundWindow + SetFocus`（按键不会“失灵”）；退出时先取消置顶再还原样式与窗口矩形；`fullscreenchange` 同步按钮图标；关闭播放器前用 `/api/window/state` 确认是否仍处于原生全屏，避免误切换。
- **直播模式**：`sniffHls` 返回 `{ok, live}`（读取 `X-Playlist-Kind`）；直播流使用独立 hls.js 配置；6 秒看门狗：播放头停滞先跳到 `liveSyncPosition` 或 `startLoad()`，连续停滞则重载该线路并轮换到下一 URL；`handleError` 对直播最多自动重试 2 轮再展示错误卡片并给出「切换线路 / 换个片源」。
- **本地弹幕导入**：`POST /api/danmaku/import`（`{key, fileName, contentBase64}`）解析 B 站 XML / 弹弹play JSON / 通用 `{items:[...]}` 数组，写入本地弹幕池并立即合并到当前画面；单文件 ≤16 MB、单次 ≤8000 条。

### 8.5 内存与资源占用

- `debug.SetMemoryLimit(64 MiB)`、`debug.SetGCPercent(45)`，Go 侧常驻堆约 2–3 MB。
- 海报网格 `content-visibility: auto` + `contain-intrinsic-size`，离屏卡片不参与布局/绘制；图片代理仍按 LRU 清理磁盘缓存（420 张以上裁剪到 300 张）。
- 书架横向滚动条隐藏（`scrollbar-width: none`），滚动仍平滑且不出现 WebView2 原生灰条。


## 9. v1.0.0：catTV 交付（锁定 / 小窗 / 画中画 / 检查更新 / Linux）

### 9.1 播放器锁定
- `player.js` 新增 `locked` 状态、`setLocked(v)`、控制栏 `data-p="lock"` 按钮与 `.p-lock-pill` 浮层解锁按钮；快捷键 `L` 切换，锁定期间阻塞除 `L` 外的所有按键与点击，`Esc` 只提示不退出。
- CSS（Theme v6）：`.player.is-locked` 隐藏顶栏、控制栏、中心按钮、广告提示与面板，仅显示锁形解锁浮层。

### 9.2 迷你窗口与画中画
- Windows：`WindowController` 新增 `ToggleMini() bool` 与 `Mini() bool`。`winCtrl.ToggleMini` 记录原窗口矩形，切换到 460×272、工作区右下角、`HWND_TOPMOST` 置顶；再次调用还原并取消置顶。接口 `POST /api/window/mini` 返回 `{ok, mini}`，`/api/window/state` 同时返回 `mini`。
- 前端 `toggleMini()` 三级降级：Android `CatTVNative.enterPip()` → 桌面壳 `/api/window/mini`（成功则 `html.is-mini` 紧凑布局，只留进度、播放、退出小窗）→ 浏览器/无原生窗口 `toggleFloatingMini()`（`.player.is-floating` 380×214 悬浮小窗，再点还原）。
- Android：`MainActivity.NativeBridge`（`addJavascriptInterface(..., "CatTVNative")`）提供 `isPipSupported / setPlaying / enterPip / exitPip`；`pictureInPictureParams` 16:9；`onUserLeaveHint` 在播放中自动进入 PiP；`onPictureInPictureModeChanged` 调用 `window.__catPip(bool)`，页面加 `html.is-pip` 只保留视频与弹幕；PiP 期间 `onPause` 不暂停视频。Manifest 开启 `supportsPictureInPicture`。

### 9.3 检查更新
- Go `internal/update`：`Check(ctx, client, current, feed)` 请求 GitHub latest release（`DefaultFeed = https://api.github.com/repos/9Soul-Reaper/catTV/releases/latest`，可用 `CATTV_UPDATE_FEED` 覆盖），解析 `tag_name/name/body/html_url/published_at/assets[]`（兼容简化 `version/notes/url/files[]` 形状），按平台分类 Windows/Android/Linux 资产并比较语义化版本。
- `GET /api/update/check[?force=1]` 返回 `{ok,current,version,name,notes,url,publishedAt,assets,hasUpdate,error}`，成功结果内存缓存 10 分钟。
- Android `UpdateChecker.check(current, force)` 实现同一份 JSON 形状；`ApiRouter` 路由 `update/check`。
- 前端 `maybeCheckUpdate(auto)`：启动 1.8s 后静默检查、设置页「检查更新」手动检查；`showUpdateModal` 渲染版本号对比、Markdown 更新说明、按当前平台排序的资产按钮、前往发布页/跳过此版本/立即下载。跳过版本存 `localStorage mj-update-skip`。
- 外链打开：`POST /api/open {url}` 仅接受 http/https，Windows 使用 ShellExecuteW、其他平台 xdg-open/open；Android 通过 WebViewClient 拦截非回环地址跳系统浏览器。

### 9.4 Linux 端
- `desktop/main_windows.go`（原 `main.go`，`//go:build windows`）与 `desktop/main_linux.go`（`//go:build linux`）共享 `internal/*` 与内嵌 `webui`。
- Linux 无原生窗口：启动回环服务→打印界面地址→`xdg-open` 打开默认浏览器；`--serve` 仅打印 `CATTV_URL/CATTV_TOKEN`（兼容 `MUJIAN_*`）；`--no-open` 禁止自动打开。`runtime.GOOS` 作为 bootstrap/health 的 `platform`，前端加 `platform-linux` 并隐藏窗口按钮。
- 打包：`scripts/build-linux.sh` 生成 `catTV-<ver>-linux-x64.tar.gz`（含二进制、desktop 文件、256px 图标、`install.sh`、README）与 `catTV-<ver>-linux-amd64.deb`（`scripts/make_deb.py` 纯 Python 写 ar 容器：debian-binary + control.tar.gz + data.tar.gz）。`rsrc.syso` 改名为 `rsrc_windows_amd64.syso`，避免 Linux 构建链接 Windows 资源。

### 9.5 CI 与发布
- `.github/workflows/build.yml`：`windows`（rsrc 由 `branding/icon.ico.b64` 解码生成、构建、`--serve` 健康检查）、`linux`（`icon-256.png.b64` 解码、GOOS=linux vet、打包、二进制健康检查）、`android`（`android-icons.tar.gz.b64` 解码启动图标、无 Gradle 构建、apksigner 验签）三个构建 job；`release` job 汇总产物、生成 `SHA256SUMS.txt` 并用 `softprops/action-gh-release` 创建/更新 `v1.0.0` 发布，正文取自 `docs/RELEASE_NOTES.md`。


## 10. v1.0.1：键盘可靠性、真毛玻璃与体积/占用优化

### 10.1 按键失灵修复
- `app.js`：全局 `pointerdown` 捕获阶段——若当前焦点在 input/textarea/select/contentEditable 且点击目标不在可编辑区域或播放器面板内，立即 `blur()`；全局 `click` 后把触发按钮（弹窗与播放器面板除外）在下一拍失焦，避免 Chromium 把下一次空格再当成按钮激活。
- `player.js`：`open()` 时主动 `blur()` 页面遗留焦点并对播放器浮层 `focus()`；`onKey()` 仅当焦点在 `#mj-player` 内部的可编辑控件时才把 `editing / isComposing / keyCode 229` 当作输入态，外部遗留焦点自动清除并继续处理快捷键（`code` 优先），修复中文输入法残留状态吞键。

### 10.2 Theme v7 真毛玻璃
- 根因：旧版玻璃背后的 `body` 只有接近纯色的微弱径向渐变，且 `:root[data-theme="dark"] body`（高优先级）覆盖了新版环境光，导致 `backdrop-filter` 无内容可折射。
- v7：`body` 四角环境光晕（`--blob-1..4`：琥珀 / 青蓝 / 玫瑰 / 紫罗兰）+ `body::before` 两枚光球；深/浅两套 `--glass-*` 与 `--control-*` 变量，降低玻璃填充透明度（.46/.38），提高模糊至 34px（chrome）/26px（面板）/16px（控件）与饱和度 165–185%；`.glass/.glass-strong`、`.filter-bar/.detail-section/.panel/.settings-section/.live-groups/.source-strip`、Hero `.hero-content` 文字卡、`.searchbox/.chip/.rank-tab/.line-tab/...` 全部玻璃化；`@supports not (backdrop-filter)` 回退；深色背景优先级在文末再次声明修正。

### 10.3 体积与占用
- 嵌入资源预压缩：`desktop/webui/pack_embed.go`（`//go:build ignore`）遍历 `index.html` 与 `assets/`，文本类写成 `emb/<path>.gz`、其余原样复制；`webui.go` 改为 `//go:embed all:emb` 并提供 `ReadAsset(name) (data, gz, err)`；`server.go` 自建静态 handler 按扩展名设置 MIME，对 `.gz` 返回 `Content-Encoding: gzip` 与 `Vary: Accept-Encoding`。`index.html` 与 `server.go` 的 `serveIndex` 同步支持。效果：812 KB → 228 KB（-72%）。
- 构建脚本（`build-windows.sh/.ps1`、`build-linux.sh`、CI windows job）在 `go build` 前执行 `go run pack_embed.go`，并加 `-buildid=`；EXE 9.08 MB → 8.39 MB，Linux 二进制 8.37 MB → 7.70 MB。
- Go：`SetMemoryLimit(48 MiB)`、`SetGCPercent(40)`；主 HTTP Transport 空闲连接 96/16 → 48/8，代理 Transport 64/16 → 32/8；图片磁盘缓存阈值 420→180（保留 120）。
- WebView2 启动参数新增 `--renderer-process-limit=1`、`--disable-background-networking`、`--disable-component-update`、`--disable-sync`、`--disable-extensions`、`--disable-default-apps`、`--disable-translate`、`--no-pings`、`--disable-domain-reliability`、`--disable-breakpad`、`--disk-cache-size=33554432`、`--media-cache-size=16777216`、`--js-flags=--max-old-space-size=96`。

## 11. v1.0.2：播放器体验、画质与「更小更快」

### 11.1 控制条、字幕避让与画质

- `app.css`（Theme v8 段）：`.player-bar` 改为 `left:50%` + `translateX(-50%)` + `width:min(840px, 100vw-20px)` 的居中窄条（padding 9/13/6，圆角 17，blur 18px）；`html.is-mini` / `.player.is-floating` 同步为 460px 居中窄条；`≤600px` 时隐藏 `.p-hide-sm`、上一集/下一集/锁定，并用 `flex:none; white-space:nowrap` 防止文字按钮换行。
- 字幕避让：`video { --cue-lift: 0px }`，`.player:not(.is-idle) video { --cue-lift:-92px }`（小屏 -84px），`video::-webkit-media-text-track-display { transform: translateY(var(--cue-lift)) }`——控制条出现时原生字幕自动上移，闲置隐藏后回落。
- `player.js`：`bindHlsQuality(hls)` 在 `MANIFEST_PARSED` 读取 `hls.levels`（height/bitrate → `1080P`/`720P`…），生成控制条画质按钮 `#mj-quality` 与弹出菜单 `#mj-quality-menu`（`自动（按网速）` + 各档位 + Mbps）；`pickQuality(idx)` 设置 `hls.nextLevel`（-1 为自动）并写入 `localStorage['mj-quality-pref']`；监听 `LEVEL_SWITCHED/SWITCHING` 更新 `autoLevelEnabled/currentLevel` 与实际档位文本（`自动·720P`）。单码率或 MP4 源隐藏按钮。

### 11.2 进度条自动续播

- `seek` 的 `change`：定位后设 `_resumeAfterSeek = true` 并立即 `video.play()`；`seeked` 时若仍处于暂停（缓冲期间被暂停）则再次 `play()`；`input` 仅做时间/进度预览。

### 11.3 固定窗口（置顶）与窗口响应

- `WindowController` 新增 `ToggleTop() bool` / `Top() bool`；`POST /api/window/top` 切换置顶，`/api/window/state` 返回 `top`。
- `main.go`：`winCtrl` 用 `sync.Mutex` 串行化窗口操作，`isFull/isMini/isTop` 改为 `atomic.Bool`；所有窗口动作直接从 HTTP goroutine 调用 Win32（去掉 900ms 的 WebView Dispatch 等待），`WM_ACTIVATE` 在 `isFull && !isMini && !isTop` 时按激活状态切换 `HWND_TOPMOST/HWND_NOTOPMOST`——全屏激活时覆盖任务栏，切走即让位；退出全屏/小窗时按 `isTop` 恢复置顶。
- `player.js`：控制条新增 `#mj-pin`（仅 `platform-windows` 显示），`togglePin()` 调 `/api/window/top`，`syncPinState()` 在打开播放器时读取 `state.top`，快捷键 `T`；`util.js` 新增 `pin` / `pin-off` / `quality` 图标。

### 11.4 首屏与体积

- 首页货架磁盘缓存：`manager.go` 新增 `home_shelves.json`（`loadHomeCache`/`saveHomeCache`+1.5s 防抖写盘）、`Warm()`（`Server.Start` 后异步预热）与 `stale-while-revalidate`（有缓存即返回，过期缓存后台刷新；`Home` 第 3 返回值 `stale`，`/api/home` 附带该字段；前端 `loadHomeFull` 遇 `stale` 时 3.5s 后静默刷新一次）。
- `index.html` 移除同步的 `hls.min.js`，`player.js` 用 `ensureHls()` 在首次进入 HLS 播放时动态加载；`vendor/hls.min.js` 换为官方 `hls.light.min.js` 1.5.20（296 KB / gzip 90 KB，原 415 KB / gzip 125 KB）。
- 构建脚本：`build-windows.sh/.ps1`、`build-linux.sh` 自动探测 UPX（`UPX_BIN` / PATH / `.tools/upx/upx-5.3.1-win64/upx.exe`）并以 `--best --lzma` 压缩产物；CI workflow 增加可选 UPX 步骤（Windows choco / Linux `upx-ucl`）。
- 结果：Windows EXE 8.39 → 2.84 MB、Linux 核心 7.70 → 2.62 MB、tar.gz 3.50 → 2.69 MB、DEB 3.51 → 2.70 MB、APK 0.49 → 0.46 MB；重启后 `/api/home` 冷首屏 3.4s → ~7ms。
### 11.5 首页空态与窗口拖动修复

- `app.js`：`loadHomeFull` 不再用空结果覆盖已渲染的货架；有启用点播源但结果为空时保持 `S.home.pending`、显示骨架并 `scheduleHomeRetry()`（最多 6 次：1.2s 起每次 +0.6s，每会话仅一轮，失败后 `noMoreRetry`）；`renderHomeView` 的骨架条件改为 `(S.home.loading || S.home.pending) && !sections.length`，并区分「有源但本次无响应」（「片源这次没有返回内容」+ 重新加载 / 查看片源）与「没有任何启用的点播源」（「片单还是空的」+ 去添加片源）。
- `manager.go`：`Home()` 首段等待 2.2s（期间已有内容就立即返回）；若仍没有任何内容则继续等待到 6s 硬上限，避免冷启动源慢时返回空首页（前端后续重试会命中已写入的源缓存）。
- `app.css` Theme v9：`.titlebar / .titlebar .drag-zone / .titlebar-spacer` 的 `-webkit-app-region` 改为 `no-drag !important` —— 原 `drag` 会让 Chromium 吞掉标题栏的 mousedown 事件，而 WebView2 宿主并不会因此移动窗口；`app.js` 的标题栏 mousedown 监听不再排除 `.brand`，整个标题栏（除按钮/输入/搜索框/片源胶囊/窗口按钮）均可拖动。
- `main.go`：`StartDrag()` 通过 `wv.Dispatch` 在 UI 线程执行 `ReleaseCapture()` + `SendMessage(WM_NCLBUTTONDOWN, HTCAPTION)`（鼠标捕获属于 UI 线程，HTTP goroutine 里调用 `ReleaseCapture` 无效，DefWindowProc 移动循环会立刻退出）；`dataPath` 用 `filepath.Abs` 绝对化（WebView2 对相对用户数据目录会白屏）；新增环境变量 `CATTV_MULTI=1` 跳过单实例互斥（多实例测试用）。


## 12. v1.0.3：画质常驻、续播根因、指针拖动、源仓扩容与 APK 签名

### 12.1 进度条「松手不续播」的根因
`player.js` 的遮罩点击监听把任何非按钮点击都当成「点击画面」调用 `togglePlay()`。拖动 `<input type="range" id="mj-seek">` 松手时浏览器会在该 input 上补发 `click`，事件冒泡到遮罩 → 刚 `play()` 又被暂停，表现就是「拉完进度条还要再点一次播放」。修复：遮罩点击监听在按钮分发之后增加 `.player-bar / .player-top / .p-pop / .p-sheet` 护栏；`seek` 的 `change` 先写 `currentTime` 再 `play()`，并保留 `seeked` 时的 `_resumeAfterSeek` 兜底。进度条可点区域由 4px 提升到 16px（CSS 背景居中 4px 轨道）。另外代理层对支持 Range 的上游正确透传 `Range / 206 / Content-Range / Accept-Ranges`，MP4 线路也能真正 seek。

### 12.2 画质按钮常驻
按钮不再 `display:none`。`bindHlsQuality()` 解析 `hls.levels`（height/bitrate），多档时菜单列出「自动 + 各档 + 码率」，选择立即 `currentLevel = idx` 并写 `mj-quality-pref`；单档 HLS / MP4 通过 `video.videoHeight` 显示当前分辨率（`360P`），菜单给出「当前线路未提供多档清晰度」提示。`video` 的 `resize` 事件同步刷新标签。

### 12.3 标题栏拖动重写（指针事件 + `/api/window/move`）
WebView2 的鼠标捕获在浏览器进程，宿主线程 `ReleaseCapture()` 无效。现在改为纯 JS 指针拖动：
- `titlebar` 上 `pointerdown`（左键、非按钮/输入/搜索/胶囊/窗口按钮）记录屏幕坐标并向 `/api/window/state` 取窗口原点；移动超过 2px 才 `setPointerCapture` 并加 `.is-dragging`；
- `pointermove` 计算 `(screenX - startX) * devicePixelRatio`，每帧最多一个在途 `POST /api/window/move {x,y}`（`x = 原点 + dx`）；
- 服务端 `winCtrl.MoveTo(x,y)` 在 `mu` 保护下忽略最大化/全屏/小窗状态，`SetWindowPos(SWP_NOSIZE|NOZORDER|NOACTIVATE)` 后同步 `frame`；`Bounds()` 提供给 `/api/window/state`；
- 拖动结束 60ms 内吞掉补发的 `click`，保证拖动品牌区不会跳回首页；未移动时不抢捕获，品牌区单击与窗口按钮保持原行为；双击空白区仍触发最大化。
- 测试：`desktop/window_ctrl_test.go` 用真实 Win32 窗口验证 `MoveTo/Bounds` 与三种拒绝状态；`desktop/internal/server/window_test.go` 验证 `/api/window/move`、`state` 与坏 JSON；浏览器端用模拟桥验证坐标、捕获与点击抑制。

### 12.4 源仓扩容与同步策略
`presets.go` / `PresetSync.java`：`PresetVersion=6`，VOD 候选 27 组 / 32 地址（`presetEntry.Group` 同站镜像归组，同步时同组只启用最快的一个），`maxPresetVOD=15`、`maxBackupVOD=3`；直播候选 7 份按声明优先级取前 `maxPresetLive=5` 份健康列表。探针并发 12、搜索 5s / 详情 4s。同步完成后立即 `m.Warm()` 预热首页。顶栏 `updateSourcePill` 分开显示影视源与直播数量；`fallbackDetail` 的同名兜底候选上限从 6 提到 10。

### 12.5 APK 签名修复
`.gitignore` 曾排除 `android/mujian-debug.keystore`，CI 每次重新 `keytool` 生成新密钥，升级安装必然 `INSTALL_FAILED_UPDATE_INCOMPATIBLE`。现在固定证书 `android/cattv.keystore`（alias `mujian`，store/key 密码 `android`）纳入版本库，本地与 CI 共用；`build-apk.sh` 缺失 keystore 直接报错而不是新生成；`apksigner` 显式开启 v1+v2+v3，并在签名后跑 `zipalign -c -p 4` 与 `apksigner verify --print-certs`。该证书与 1.0.2 相同（SHA-256 `13:15:DD:…:2C:8D`），1.0.3 可直接覆盖 1.0.2。

### 12.6 性能与体积
- 首页 `Home()`：首段等待 1.5s，硬上限 4.5s，`launched` 上限 20；未收齐时 `stale=true` 驱动前端只补拉一次；
- HLS：VOD 前向 20/40s、回看 15s、24MB；直播 12/24s、回看 20s、16MB；
- CSS Theme v10：高频小浮层去掉 `backdrop-filter` 改半透明实底，`.glass` 26px / `.glass-strong` 30px，`.p-pop/.p-sheet/.suggest` 16px；
- `main.go`：`SetMemoryLimit(32 MiB)`、`SetGCPercent(50)`，HTTP 空闲连接 32/4/30s，WebView2 只保留 4 个播放相关开关 + 失败自动回退默认参数（`newWebView` recover 后重试一次）；`proxy.go` 图片缓存阈值 180→120、保留 64 张；
- 体积：EXE 2.72 MiB（UPX）、APK 0.44 MiB、Linux tar.gz 2.57 MiB、DEB 2.58 MiB。


## 13. v1.0.4：应用内更新、两阶段搜索、源审计加固、焦点/遮罩/关闭修复

### 13.1 应用内更新（`internal/selfupdate`）
- 服务端 `Server.upd = selfupdate.New("")`，路由 `POST /api/update/download|progress|install|cancel`（`api_update.go`）；`Options.Quit` / `SetQuit` 在安装完成后结束进程（桌面 `os.Exit(0)`，headless 拒绝安装并返回 501）。
- `Manager.Start(Asset)` 校验 URL（仅 http/https）与文件名（`cleanSegment` 去掉路径分隔符与 `..`），随后在独立 goroutine 流式下载到 `<dir>/<version>/<name>.part`，每 140ms 刷新一次 `State{Phase, Version, Asset, Received, Total, Percent, SpeedBps}`（速度做 0.72/0.28 指数平滑），读完后先切 `verifying`，按 GitHub Release API 的 `digest`（`sha256:<hex>`）校验，通过才 `Rename` 成正式文件并进入 `ready`；`readyFile()` 会复查文件存在且非空。取消/中断删除 `.part` 并回到 `idle`。
- Windows `install_windows.go` 写出 `.bat`：等待当前 PID 退出 → 复制覆盖 `os.Executable()` → 启动新版本 → 自删；Linux `install_linux.go` 解包 `.tar.gz` 找到新二进制替换后重启；其它平台返回不支持。Android 为 `AppUpdater`（下载到 `cache/update/`，经 `UpdateFileProvider` 交给系统安装器）与 `AppUpdater.state()`；`ApiRouter` 暴露同名四个接口。
- 前端 `app.js` 的更新弹窗重写：`updFlow` 单一上下文 + `updPoll()` 320ms 轮询进度，按钮在「立即更新 → 下载中 N% → 正在校验 → 重启并安装 → 正在重启」之间切换；`<details>` 里保留手动下载 / 发布页；旧服务 404/405/501 时回退外链；Android 分支提示去系统安装界面。

### 13.2 搜索两阶段与相关性
- `CMS.searchPage(ctx, q, page, budget)` + `SearchMore(ctx, q, from, to)` 并行抓 2–4 页；`Manager.StreamSearch` 先下发每个源的第 1 页事件（`phase: "fast"`），再下发深层增量（`phase: "more"`），`hasCloseTitle` 命中精确片名后跳过深层页；首包慢（`lat > 2500ms`）的源也只影响自己。
- `GroupItemsForQuery(items, q)`：精确 100 / 前缀 70 / 包含 40 / 反向包含 20，再按来源覆盖数与年份排序；`/api/search` 与 Android `SourceEngine` 共用同一规则，前端 `searchTitleRank` 再排一次保证流式增量追加时顺序稳定。

### 13.3 源审计加固（`presets.go` / `PresetSync.java`）
- `PresetVersion = 7`；白名单 25 组 / 29 地址（删除森林资源 `slapibf.com` 与无尽资源 `wujinapi.com/.me`）。
- 双探针 `probeQueries = {"庆余年","甄嬛传"}`：首探针必须成功；`probeRelevance` 要求结果标题真的包含查询词；`SearchAudit` 返回 `Raw / Kept / Adult`，`Adult*100 > Raw*35` 判为成人站淘汰；`hasDirectStream` 接受 `.m3u8/.mp4/.flv/.mkv` 以及 `/share/`、`/play/` 落地页（后者由 `/api/resolve` 解析）；搜索失败重试一次；探针并发 8，搜索 10s / 详情 7s；同步状态 `details` 第一行写「启用：A、B、…」。
- `content_filter.go` / `ContentFilter.java` 扩充成人词库（`淫|骚|…|onlyfans|porn|xxx` 等）与短剧 / 爽文 / 微短剧 / 小剧场垃圾类型。
- `/api/resolve`（`api_resolve.go`）与 `ApiRouter.apiResolve` 用正则从 share 页 HTML 提取真实 `m3u8` / `mp4` 并缓存；`player.js` 对非直链先 `api.resolve()`。

### 13.4 缓存与性能
- `Home()`：首段等待 1.1s、硬上限 3.6s、单源 3.8s、fresh 8 分钟；`browseAll` 全并发 + 2.6s 收集窗口 + 45s 内存缓存（`browseCache`，`Reload` 清空，`GetWindow` 取消 6 并发信号量）；`Live()` 5 分钟内存 + 磁盘 `cache/live_channels.json`（7 天）+ 过期先回后刷（`refreshLiveAsync` 单飞）；`Detail()` 10 分钟内存缓存（上限 180–240 条）；`Warm()` 同时预热首页与直播。

### 13.5 按键失灵（焦点）三处根因
- `<input type="range">` / 按钮拖动后保持焦点：`isTextEntry(el)` 仅把 textarea、文本类 input、contentEditable 当输入态；seek / vol 在 `pointerdown` 记录 `_seeking`、`pointerup/pointercancel/change` 清并 `blur()`；`updateProgressUI` 用 `this._seeking` 而不是 `activeElement !== seek`，拖动期间时间不再冻结。
- `onKey` 只在 `inPlayer && isTextEntry(target)` 或 `activeInPlayer && isTextEntry(active)` 时进入编辑态返回；IME 的 `isComposing/keyCode 229` 仅在编辑态生效；遮罩外的输入框残留焦点会被先 `blur()` 再继续处理按键。
- `focusView(hwnd)`（`main.go`）：通过 `EnumChildWindows` + `GetClassNameW` 找 `Chrome_WidgetWin*` 子窗口并 `SetFocus`。HTTP 处理 goroutine 不是窗口所属线程，`SetFocus` 会被 Windows 忽略 —— 新增 `focusViewAsync()` 用 `wv.Dispatch` 在 UI 线程执行；`ToggleMini/ToggleFullscreen` 改调它；`framelessProc` 在 `WM_ACTIVATE`（非 `WA_INACTIVE`）时也调 `focusView`，窗口重新激活后键盘直接可用。

### 13.6 「点了没反应」
- `util.js openModal` 增加 `onClose` 回调，`close()` 是所有关闭路径（X、Esc、点遮罩、程序关闭）的唯一出口；`confirmDialog` 改为 `dismissable: true` + `onClose: () => finish(false)`，`finish` 保证 Promise 只结算一次。旧实现里点遮罩只 `finish(false)` 不关闭，会留下一个全屏 `.modal-backdrop` 拦截之后的所有点击（清空记录点确定没反应、× 点不动的直接原因）。
- `winCtrl.Close()` 直接 `PostMessageW(hwnd, WM_CLOSE, 0, 0)`（go-webview2 的 wndproc 在 `WM_CLOSE` 时 `DestroyWindow`，`WM_DESTROY` 时 `PostQuitMessage` 退出消息循环），并起一个 4 秒后 `os.Exit(0)` 的看门狗。
- 静态资源缓存：`server.go` 对 `/assets/*` 统一 `Cache-Control: no-cache`（原 `assets/vendor` 7 天、`assets/media-*` 1 天、其余 1 小时），Android `LocalServer` 同样改为 `no-cache`；未带内容哈希的 JS/CSS 不再跨版本残留。

### 13.7 测试与构建
- Go：`internal/selfupdate/selfupdate_test.go`（下载+校验+ready、校验失败、HTTP 404、取消、非法输入、digest 规范化）、`internal/server`（window/update 路由）全部通过；`go vet ./...` 干净。
- 浏览器端到端（Edge 159 + CDP）：遮罩关闭、清空记录成功/失败分支、Esc/取消、× 请求、`Ctrl+K`、无页面错误，14/14 通过。
- 三端构建：Windows EXE 2.78 MiB（UPX）、Android APK 0.45 MiB（versionName 1.0.4 / versionCode 5，v2+v3 验签 + zipalign 通过）、Linux tar.gz / DEB 2.63 MiB。


## 14. v1.0.5：APK 安装失败根因、Edge 免回退、CSP 与测试补位

### 14.1 Android「无效安装包」根因
`build-apk.sh` 用 Python 重写 APK 注入 `classes.dex` 时，把所有条目统一写成 `ZIP_DEFLATED`，`resources.arsc` 也被压缩。Android 11+ 安装器对 `targetSdk >= 30` 的包强制要求 `resources.arsc` 未压缩且 4 字节对齐（否则报「无效安装包」）。修复：重写保留每个条目的原始 `compress_type` 与 `external_attr`，`classes.dex` 用固定时间戳写入，签名前自检 `resources.arsc.compress_type == ZIP_STORED`，不满足直接构建失败。

### 14.2 Windows Edge `--app` 回退
`run()` 在创建 WebView 前用 `webviewloader.GetInstalledVersion()` 预检运行时：为空或 `newWebView` 两次失败（调参 + 默认参数）后进入 `runEdgeApp()`——按 `App Paths\msedge.exe` 注册表与三个常见安装路径定位 Edge，`--app=<url> --user-data-dir=<data>/edge-app --window-size=1380,880 --no-first-run --no-default-browser-check` 启动独立窗口并 `cmd.Wait()` 等待退出；此模式不调用 `srv.SetWindow`（窗口控制接口 501，前端降级为提示）。不再出现「白窗 + 15 秒 watchdog」的路径。

### 14.3 CSP 与内联处理器
`index.html` 增加 `Content-Security-Policy: default-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'`（`frame-ancestors` 在 meta 中无效，改由 `serveIndex` 输出 `X-Frame-Options: DENY`）。主题预绘脚本移到 `assets/js/prepaint.js`（同步加载避免白闪）；`app.js` 的 6 处内联 `onerror=` 删除，由一个 capture 阶段委托错误监听统一处理（live-logo 回退文案 / 移除断图）。Android `LocalServer` 的 assets 与桌面同源，CSP 同样生效。

### 14.4 其余
- `selfupdate.Start` 强制 https（`CATTV_ALLOW_INSECURE_UPDATE=1` 供本地测试）；Android `allowBackup=false`、`MIXED_CONTENT_NEVER_ALLOW`；hero 卡原始评分 < 6 不展示；
- 兼容旧 WebView：`.hero:has(...)` 改为 JS 渲染的 `has-poster` class，`color-mix()` 增加 fallback 声明；
- CI：Windows/Linux 任务新增 `go test ./...`，发布 job 用 `workflow_dispatch` 的 version 输入生成 tag/名称，artifact 名走 workflow 级 `VERSION` env；产物路径全部改为通配；
- 新增 `internal/source` 测试（`IsAdultContent` / `IsJunkType` / `IsSpamItem` / `CleanText` / `GroupItemsForQuery` 相关性排序），CI 与本地 `go test ./...` 全绿。


## 15. v1.0.6：分类级内容拦截、安卓适配、审计、启动与体积

### 15.1 分类级拦截（Go + Android）
- CMS 持有 `adultCatIDs/adultCatName`：解析 `ac=list` 返回的分类表时，`IsAdultCategoryName` 决定导航隐藏，`IsExplicitAdultCategory`（拒绝 预告/资讯/明星/花絮 等非正片标签）决定是否记入成人映射；
- `itemFromMap`、`parseXMLItems`、`detailFromMap`、`detailFromXML`、`safeDetail` 全部核对 `type_id/type_name` 与成人映射；成人详情报错而非回退原始字段；`Browse` 拒绝成人分类 ID；
- Android `parseXmlList` 补齐与 JSON 相同的 clean/spam/junkType/adult 过滤，分类表过滤成人项，`buildDetail` 对过滤行直接返回 null；
- 管理器层统一 `sanitizeItems/sanitizeSections/sanitizeCategories/safeDetailItem` 复检 Home/Browse/Search/Detail；磁盘缓存 `home_shelves.json` 与 `live_channels.json` 写入 `filter: "safe-v3"`，不匹配或逐条复检失败的一律丢弃；
- 直播统一 `IsAdultLiveChannel/IsJunkLiveChannel`，liveBuild 与缓存加载共用。

### 15.2 源审计
- `CMS.AuditCatalog(ctx)` 并行/串行（对通过双搜索的候选）请求 `ac=list` 与 `ac=videolist&pg=1`，返回 AdultCats/Raw/Adult/Ads；
- `probeCandidate` 判定：搜索成人占比 > 15% 或最新列表成人率 > 15% 或广告标题 > 45% 淘汰；`clean = audit.OK && Raw >= 4 && Adult <= 3% && Ads <= 15%`；排序 clean 优先；先启用 clean，干净源 < 6 时用混合源补到最多 10 个；
- 直播列表：可用频道 ≥ 20；成人频道 > 10 或 > 3% 淘汰；推广频道 > 15% 淘汰；干净列表优先。
- `PresetVersion = 9`（Go/Java 一致），升级后自动重新审计。

### 15.3 启动与性能
- 取消 `Server.Start → Warm()` 的启动预热；`NewManager`/`Reload` 不再同步读缓存；`ensureHomeCache/ensureLiveCache` 懒加载；首窗 700ms / 硬上限 3.0s；直播窗口 3.8s；
- 同步探测并发 12 → 8，且审计在双搜索通过后才执行；`Server` 启动不做任何网络请求。
- HTTP/1.1 连接池：点播 Transport 12/主机、Media 代理 16/主机；HLS VOD `maxBufferLength 30 / maxMaxBufferLength 60 / maxBufferSize 36MB / backBufferLength 20 / startFragPrefetch`。
- Android：首启 `PresetSync` 延后 900ms；home 等待 1.0s、live 3.0s。

### 15.3.1 确认框与「清空记录」修复
- 根因：双击 / 连点清空按钮时，第一击打开 `confirmDialog`，第二击落在新出现的 `.modal-backdrop` 上，`openModal` 的 `mousedown` 背景点击处理立即 `close()` 并 `resolve(false)`，弹窗秒关、历史未清；
- 修复：`confirmDialog` 改用 `dismissable: false`（只能通过「确认清空 / 取消 / × / Esc」结束），`openModal` 对背景 `mousedown` 增加 350ms 打开冷却；清空入口文案区分为「清空观看记录」「清空搜索记录」「确认清空」。CDP 回归 10/10（双击保持弹窗、背景不取消、确认清空成功、Esc 取消、片单/搜索/设置入口）。

### 15.4 体积
- Go 构建 `-tags nethttpomithttp2`（构建脚本与 CI 同步）；
- Android launcher 图标 PNG→WebP（quality 92），APK 481KB → 391KB；
- 结果（相对已发布的 v1.0.5）：EXE 2,915,840→2,770,944；APK 477,413→391,408；tar.gz 2,754,735→2,611,019；deb 2,764,544→2,622,148。
- 同版安卓适配：首启同步 16 并发/110 秒等待与 10 源兜底；根视图按 systemBars|displayCutout|ime 留安全区；原生桥 `setFullscreen` 横屏全屏；移动布局整体重排；PresetVersion 9 触发重审计。


## 16. v1.0.7：原生拖动、多弹幕源、详情页、体积与占用

### 16.1 窗口拖动（main.go）
`winCtrl.StartDrag()` 改为原生循环：`GetCursorPos` 取起点与窗口矩形，随后每 8ms 检查 `GetAsyncKeyState(VK_LBUTTON)` 与光标位移，`SetWindowPos(SWP_NOSIZE|SWP_NOZORDER|SWP_NOACTIVATE)` 跟随；最长 60s 保护。若 `isMax` 则先按光标位置还原为 `frame` 尺寸再继续拖。`/api/window/drag` 阻塞至松手并返回 `dragged`；前端 `app.js` 在 `pointermove` 超过 3px 时只调用一次 `api.window('drag')`，失败时回落到旧的 `/api/window/move` 逐帧移动。

### 16.2 多弹幕源（Go + Java）
- 新增 `danmaku.Candidates()`：并行收集 B站番剧（PGC，sim ≥ 0.75）、爱奇艺、B站投稿（UGC）、弹弹play/自建 danmu_api；缓存 10 分钟。
- 新增 `danmaku/iqiyi.go`：`search.video.iqiyi.com/o` 搜索 → `pcw-api.iqiyi.com/albums/album/avlistinfo` 分集 → `cmts.iqiyi.com/bullet/{A}/{B}/{tvid}_300_{n}.z`（zlib XML）；`fetchCandidate` 以 `iqiyi|albumId` 直接取。Java 端 `IqiyiDanmaku.java` 同逻辑。
- `Fetch` 自动顺序：自定义 → 弹弹play → B站番剧 → 爱奇艺 → B站投稿；`cacheKey` 追加 `|m3`（匹配策略版本）。`/api/danmaku/candidates` 与 `fetch` 的 `candidate` 参数贯通 Go/Java；播放器 `sheetDanmaku` 渲染「弹幕源」chips。
- 修正 PGC 误匹配：`scorePGCHit` sim < 0.75 返回 -1000。

### 16.3 详情页
`renderDetail` 增加演职员（导演 + 主演，姓名首字头像）与相关推荐（同前缀系列 → 同类型；不足 4 条时 `fillRelatedFromSearch` 调 `/api/search?related=1`，不写搜索历史）。

### 16.4 体积与占用
- 前端资源 `scripts/minify-web.mjs`（esbuild）生成 `webui/min/`，`pack_embed.go` / `build-apk.sh` 优先使用；
- Android 剔除 hls.js，走系统 WebView 原生 HLS；
- 字幕 GBK 解码改内置 `[126][190]uint16` 表（`subtitle/gbk_table.go`），移除 `golang.org/x/text`；
- 运行参数（本版）：`SetMemoryLimit(24<<20)`、`GCPercent(35)`、`--disk-cache-size=33554432`、详情缓存 120/160、图片缓存 80/48、连接池 32/10/20s、HLS 缓冲 VOD 24s/26MB 直播 12s/14MB、首页 700ms/3000ms、直播 3800ms；Android 首页 1000ms、直播 3000ms、探针 3500/5000ms。
- 体积结果：EXE 2,727,424 B；APK 284,831 B；tar.gz 2,567,073 B；deb 2,579,406 B。无窗口核心实测 27.1 MB（空闲）/ 28.1 MB（15 次首页请求后）。

## 17. v1.0.8：人物头像、相关推荐、人名搜索、三端一致

### 17.1 后端新增（Go，`desktop/internal/source`）
- `people.go`：`PeopleIndex`（`cache/people/index.json`）——首页、搜索结果、详情带 `actors/director` 的条目自动 `Remember`；名字按 `[/,，、;；|]` 切分并去括号/噪声词；精简条目只留展示字段（无简介/背景图）；上限 800 人 × 24 部、总计 6000 部；2.5s 防抖落盘。`Works(name)` 按年份/质量排序，并过滤 `[电影解说]`。
- `douban.go`：`DoubanClient` 统一处理外部元数据：`BaikePhoto`（百度百科 LemmCardApi，校验 `title==name` 且简介命中影视职业词，图片仅接受 `*.bcebos.com/*.baidu.com`，改写为 `resize,m_fill,w_240,h_240` 的 240px 缩略图）、`BaikeWorks`（摘要 `《…》` 提取最多 10 个作品名）、`Suggest/Words`（豆瓣，7 天磁盘缓存；CDN/JSON 对 Go TLS 返回挑战或空数组时通过系统 `curl` 重放，仅 https）；所有缓存 `v2` 键，空结果按 2 天过期。
- `person_search.go`：`StreamSearch` 增加独立 goroutine 支线。命中索引时立即发送 `{source:"person", phase:"person"}`，作品数 < 4 时继续 `discoverWorks` 并追加 `phase:"person-more"`；未命中且查询像人名时等待 900ms 或 `titleHit`，随后 `BaikeWorks + Words → probePersonTitles`（3 个最快 CMS 源 × 最多 6 个词，2.4s 预算，要求标题匹配且演员/导演包含该人或标题精确相等）。`titleHit` 由各源结果标题包含查询词时置位，避免把片名查询误当人名。
- `related.go`：`Related(ctx,key,id)` 取详情（缓存命中不发网络）→ `RelatedFor` 在聚合池 + 该片演员/导演的人物作品里评分（同主演 42+8(n-1) 上限 58、同导演 30、同系列 36、题材相近 18、具体题材 12(+2 宽类)、同年 8、同地区 4、同语言 2，阈值 18）；`canonTitleKey` 去掉括注与语言/画质后缀用于去重与排除自身；`isCommentaryTitle` 过滤解说/影评；同分优先有海报与高质量条目。
- `server`：`GET /api/cast/photo?name=`（302 到 `/api/image?...`，豆瓣域带 `ref=movie.douban.com`，百科域不带；miss 404）；`GET /api/related?source=&id=` 返回 `{items:[{item,reason,score}], tookMs}`。
- `proxy`：图片缓存命中时若内容是反爬 HTML 则删除重取；`fetchImage` 对百科/豆瓣域且响应为 text/html/挑战页时用系统 curl 重试（`--proto =https`、参数经 argv 不经过 shell）；图片磁盘保留 48→36。

### 17.2 前端（`desktop/webui/assets`）
- `app.js`：`cast` 列表合并导演+演员去重，卡片改为 `<button class="cast-card" data-action="cast-search">`，内部 `<img class="cast-photo" loading="lazy" src="/api/cast/photo?name=…">`，捕获阶段 `error` 事件移除失败图片露出渐变首字；`relatedForDetail` 本地评分作为即时占位（阈值 18），`fillRelatedFromAPI` 用 `/api/related` 结果整体替换并展示理由标签；`handleSearchEvent` 识别 `source==='person'`，加入 groups 并标 `g.personHit`，排序在标题相关性之后优先；`updateSearchBody` 输出演员作品口径的摘要与 chips。
- `app.css`：`.cast-grid` 自适应网格（`auto-fill minmax(88px,1fr)`，手机 76px），`.cast-avatar` 70px 圆形渐变 + 双层描边、悬停放大，`.cast-photo` 绝对铺满 `object-fit:cover`，`.poster-reason` 海报左下角玻璃标签。

### 17.3 Android（Java）
- `CastResolver`：百科头像/作品/人名判断 + 内存缓存（命中 7 天、空 30 分钟），`Net.getText` 标准 TLS 即可。
- `Related`：与 Go 同权重的静态评分器（同主演/导演/系列/题材/同年/地区/语言，解说过滤，语言版本归一，理由标签）。
- `SourceEngine`：详情 10 分钟内存缓存；`streamSearch` 派生重载 `(q,out,titleHit,searchDone,emitDone)`，结果/分页记入 `aggPool`；`probePersonWorks` 3 源 × 5 词并发探测 + 演员过滤；`related(key,id)` 用 `aggPool` 快照调用 `Related.rank`。
- `ApiRouter`：`/api/search/stream` 启人物线程（等 1.1s 且 `titleHit` 未命中则探测），引擎结束后 `join(4.2s)` 再写 `done`；`/api/cast/photo` 经 `Proxy.serveImageUrl` 复用图片缓存；`/api/related` 返回同形状 JSON；`VERSION=1.0.8`。
- 构建：`VERSION_CODE` 默认 9；前端资源来自 `desktop/webui/min`。

### 17.4 本版实测与体积
- 体积：Windows 2,769,408 B；Android APK 297,119 B；Linux tar.gz 2,608,907 B；deb 2,622,546 B。
- 实测：首页 0.11s、详情 0.19s、相关推荐 0.03s（11 条全同主演）、头像二次 < 0.01s；吴京搜索 0.06s 首事件 + 3.0s 补 9 部；余男 0.06s + 1.9s 补 7 部。
- 占用上限：Go 堆 24 MB / GC 35%；聚合池 1000；人物索引 800 人/6000 部；图片磁盘 36 张；详情缓存 120/160。

### 17.5 v1.0.8 修订（搜索提速 / 设置死锁 / 评分榜 / 英文名）
- **搜索窗口**（`source/manager.go`）：新增 `searchWindow()`（`Settings.SearchTimeoutMs`，范围 1.5–3 s，默认 2.2 s；`searchWindowOverride` 供测试），`StreamSearch` 用 `context.WithTimeout(ctx, window)` 统领所有源与人物支线；到点取消不写 `setStatus`、不 `maybeHeal`；删除每源 `SearchMore` 深页段；结果 `rememberAgg` 回填聚合池；同一 `normTitle(q)` 缓存 150 s（被窗口截断的部分结果 45 s）；`localQuickHits` 先推 `{source:"local", phase:"local"}` 事件。
- **设置死锁**（`store/store.go`）：`UpdateSettings` 不再在 `defer Unlock` 中调用 `Save()`，改为更新 `s.State.Settings` 后先 `Unlock` 再 `Save()`（`Save` 内部 `RLock`）。默认/校验范围改为 1500–3000 ms，越界或旧 4500 一律回 2200。
- **连接复用**（`main.go`）：`IdleConnTimeout` 20→120 s，`MaxIdleConnsPerHost` 10→16，`MaxIdleConns` 32→48。
- **评分榜**（`aggregate.go Ranks` / Android `SourceEngine.ranks`）：五榜 `keep` 要求 `score>0` 且有海报（新片榜另要求 year≥2020），排序 `score*100 + 小权重 tie-break`；展示前把聚合最高分写回条目的 `score`（Go `formatScore`）。
- **英文演员名**（`douban.go`、`people.go`、`app.js`、Android `CastResolver`）：能在 `splitPeople` 与 `parsePeopleNames` 中合并连续单拉丁词；`baikeTitleMatches` 接受拉丁查询在中文词条的标题/简介/摘要中出现；豆瓣匹配 `Title` 或 `SubTitle`；`latinShortName` 三段以上取首末词重试；`/api/cast/photo` 名字上限 40。
- **Android**：`Store` 默认 2200/范围 1500–3000；`SourceEngine.streamSearch` 单窗口（`latch.await(perTimeout+250)`）、删除深页、超时/SocketTimeout 不记故障、`aborted` 后不再写事件；`ApiRouter` 人物支线 join 不超过 窗口+400 ms。
- **本版实测**：首卡 0.50 s（本地速览）、冷搜索 ~2.2 s 收尾、缓存 0.02–0.13 s；设置保存 7 ms；`/api/ranks` 五榜评分降序；`Alan Rickman` 头像 200/2.7 KB。构建：EXE 2,770,944 B、APK 297,119 B、tar.gz 2,613,492 B、deb 2,627,140 B。
- **搜索预取 / 单飞 / 逐帧渲染（v1.0.8 修订追加）**：`Manager.flightMu/flights` 让同一 `normTitle(q)` 的并发 `StreamSearch` 共享首飞结果（等待者从缓存回放）；`/api/search/stream?prefetch=1` 复用同一路径但不调用 `PushSearch`；前端 `api.prefetchSearch` 在输入停顿 380ms 时预热，`scheduleSearchBodyUpdate` 用 `requestAnimationFrame` 合并多源事件重绘；Android `ApiRouter` 对 `prefetch=1` 直接回空流不写历史。实测：预取完成后回放 0.01 秒；前端真实卡片 0.28–0.50 秒。

### 17.6 进度条预览与源扩充
- **播放器预览**（`webui/assets/js/player.js`）：模板在 `.player-bar` 内新增 `#mj-seek-preview`（canvas 256×144 + 时间徽标 + 题材条）；`bind()` 在 `#mj-seek` 上监听 `pointermove/pointerleave/pointerdown/input`，`placeSeekPreview(t,ratio)` 以 `seekPreview.parentElement`（`.player-bar`）为参照把气泡夹在进度条范围内；`requestSeekThumb` → 110ms 后 `initSeekThumb()` 懒建离屏 `video.seek-thumb-video`（HLS 分支 `new Hls({maxBufferLength:4, capLevelToPlayerSize:true})`，否则直接 `src`），`seeked` 后 `drawSeekThumb()` 把帧画到 canvas；`loadEpisode`/`close` 调用 `destroySeekThumb()` 清理 hls 实例、video 与定时器。`previewLabel()` 取 `item.type` 中第一个非宽泛题材词，否则用集名。
- **预设扩充**（`source/presets.go`）：`PresetVersion 10`、`maxPresetVOD 18`、`maxBackupVOD 5`、`maxPresetLive 10`；`presetVODSources` 追加闪电/无尽/最大三项，`presetLiveLists` 追加 iptv-org 香港/台湾/澳门/中文 与 fanmingming IPv6。
- **最终构建**：EXE 2,772,992 B；APK 297,119 B；tar.gz 2,615,124 B；deb 2,630,778 B。

### 17.7 v1.0.8 第三轮（自动换源 / 连接队列 / 预览修复 / 冷启动）
- **源清单与巡检**（`source/presets.go`、`source/audit.go`、`model.PresetSyncStatus.AuditedAt`）：`PresetVersion 11`，候选 32→14（实测存活），启用 11 个唯一组 + 2 个同组异主机备用（备用挑选允许同 group 不同 host）。`AuditSources(ctx)`：并发 5 探测启用源（`probeCandidate`），`!ok` 必须替换、`latency>2s` 仅在存在快 ≥300ms 的健康候选时替换（`pickAuditReplacement` 纯函数 + 单测）；替换池 = 禁用预置项 + 未安装白名单项，按 clean/latency 排序；落库后重新 `Reload` 并回填延迟，状态写入 `auditedAt` 与 details 摘要。`AutoAuditSources()` 等启动同步结束、距上次审计 >12h 才执行，之后每 2h 检查；`POST /api/presets/audit` + 片源页「巡检换源」按钮（`watchPresetAudit` 轮询 auditedAt 变化）。`SyncPresets` 结束时把 `AuditedAt` 设为当前时间（同步本身即全量探测），Second tier 用通过探测但非 clean 的源补满 `maxPresetVOD`。
- **启动预热**（`source/warm.go`）：`WarmConnections()` 等同步结束后 1.2s 对各启用 CMS 并行搜一次「庆余年」预热 DNS/TLS，不记失败；`StreamSearch` 改为 `context.WithCancel` + 软窗口：窗口到点若已有源响应（`responded`）则取消，否则再给 1.2s 冷启动宽限（`softCancelled` 控制部分缓存 TTL 45s）。
- **图片连接队列**（`webui/assets/js/app.js` + `app.css`）：所有 `<img>` 与内联背景改为 `data-src`（`posterCard`/rank thumb/detail poster/lib thumb/live logo/cast photo/hero-bg/hero-poster/continue-thumb/detail-hero-bg），`initImageQueue()` 用 `IntersectionObserver(rootMargin 320px)` + `MutationObserver` 观察新节点；双通道 `IMG_QUEUE.hi`（2 并发）/`lo`（cast 头像 `data-img-low`，1 并发且仅 hi 为空时启动）；单图 6s 超时移除 src 并派发 error（沿用既有移除/占位逻辑）。`.bg-img` 绝对铺满父容器。
- **预览状态机**（`webui/assets/js/player.js`）：`initSeekThumb` 在 `MEDIA_ATTACHED` 后 `loadSource`（HLS 另一实例关闭 `capLevelToPlayerSize`、`startLevel 0`），`pumpSeekThumb` 每 260ms 及媒体事件触发；`paintSeekFrame` 优先 `requestVideoFrameCallback`；`seek-preview-frame` 以海报作背景；控制栏 `pointerenter` 预热；`destroySeekThumb` 清理 interval/hls/video/海报标记。
- **Android**：`PresetSync` VERSION 11、MAX_VOD 18 / MAX_BACKUP 5 / MAX_LIVE 10、14 个 VOD 候选 + 12 个直播列表、mixed 源补满 + 同组异主机备用；共享前端带入新的图片队列与预览状态机。
- **最终构建**：EXE 2,785,792 B（sha256 d8e55f46…）、APK 301,215 B（c04c1f83…）、tar.gz 2,625,335 B（d3a222a7…）、deb 2,641,340 B（50ca35a9…）。


## 18. v1.0.9：看番、跳过片头片尾、预览重写、源仓换血

### 18.1 看番（Anime hub）
- `source/aggregate.go`：新增 `AnimeCategories`（`anime / anime_jp / anime_cn / anime_west / anime_hk / anime_movie`）并写入 `categoryAliases`；`categoryName` 同时查询 `GlobalCategories` 与 `AnimeCategories`。`browseAll`、`browseSafe` 原样复用 `/api/browse?source=&cat=&page=`。
- `model.SourceConfig.Anime`（`json:"anime,omitempty"`）：番剧专源标记。`presets.go` 新增 `presetAnimeSources`（魔都动漫），以 `animeProbeQueries = {"海贼王","火影忍者"}` 探测，`maxPresetAnime=4`，另保留最多 2 个番源备用；`PresetSyncStatus.TotalPresetAnime` 记录启用数。
- 巡检与自动换源：`pickAuditReplacementFor(..., wantAnime)` 与 `healDownSource` 均按类别过滤候选并排除已占用的 host/group；`resetDownPreset()` 在全源处于冷却时复位熔断；`Home` 通过 `homeMu/homeRun` 单飞合并并发抓取。
- 前端：`app.js` 的 `renderAnime/fetchAnime/paintAnime`（`S.anime` 状态、`ANIME_CATS` 常量、`animeURL()`、动作 `anime-source/anime-cat/anime-more/anime-retry/anime-refresh`），侧栏新增 `看番`（`sparkle` 图标）；首页/发现/源仓同步后自动失效缓存。
- 冷启动：`CMS.Browse` 不再同步等待 `ensureCats`，只用 `knownCats()` 并在后台刷新；`CMS.ensureCats` 以 `catMu/catsLoading` 单飞；`SyncPresets` 结尾 `go warmCats(10s)`；统一浏览缓存对 <24 条的薄页只保留 6 秒。
- Android：`SourceEngine` 增加 `ANIME_CATS` 与 `anime_*` 别名；`PresetSync VERSION=12`、`MAX_VOD=20 / MAX_BACKUP=6 / MAX_LIVE=12 / MAX_ANIME=4`，`Candidate.anime`，番源独立挑选并写 `anime:true`；`ApiRouter.VERSION="1.0.9"`。

### 18.2 跳过片头片尾
- `model.SkipSettings`（`Skip` 字段，默认 `{enabled:true, introSec:90, outroSec:60, auto:false}`）：桌面 `store.go` 的默认状态 + `migrate()` 为旧状态补默认 + `clampSkip`（0–600）；Android `Store.defaultSettings/sanitizeSettings` 同步。
- `player.js`：模板加 `#mj-skip`（`data-p="skip-now"`）；`updateProgressUI` 调 `updateSkipUI()`（节流 120ms）按 `skipSettings()`、`hasNextEpisode()`、`isMovieLike()` 判定 `intro/outro` 模式，`btn.dataset.mode` 控制样式；`skipNow()` 执行 `currentTime = introSec` 或 `stepEpisode(1)`；`loadEpisode` 调 `resetSkipState()`。
- 设置页（`app.js`）：`skip.enabled / skip.introSec / skip.outroSec / skip.auto` 四个控件，`fmtSkipSec` 显示「关闭 / N 秒」。

### 18.3 进度条预览状态机（v2）
- `requestSeekThumb(t)`：记录 `_thumbWanted`，70 ms 防抖（`_thumbSettleTimer`）后 `pumpSeekThumb()`；同时以 `paintOnly=true` 尝试立即绘制已就绪的匹配帧。
- `pumpSeekThumb(paintOnly)`：若 `|currentTime-target|>0.45` 且非 paintOnly，按 130 ms 节流 seek 并清空 `_thumbDrawnAt`；`seeking===false && readyState>=2 && videoWidth>0` 才进入 `paintSeekFrame()`；`_thumbDrawnAt` 在 `drawSeekThumb()` 成功绘制后才写入，绘制前校验 `|currentTime-_thumbWanted|<=0.9`。
- 预热：`onPlaying()` → `warmSeekThumb()` 1.5 s 后 `initSeekThumb()`；`destroySeekThumb()` 清理 `_thumbWarmTimer/_thumbSettleTimer` 等。
- `initSeekThumb()` 的 HLS 配置 `maxBufferLength 8 / backBufferLength 0 / maxBufferSize 18MB / startFragPrefetch`；主播放器 VOD 缓冲 `backBufferLength 10 / maxBufferLength 18 / maxMaxBufferLength 36 / maxBufferSize 18MB`。
- CSS：`.seek-preview.is-loading` 流光层（`::before` 扫描 + canvas 降透明度）。

### 18.4 Hero 翻页器与交互
- `heroMarkup` 拆出 `heroSlideMarkup` 与 `.hero-pager`（`prev / .hero-dots / next`）；`switchHero(nextIdx, dir)` 150 ms 离场后用 `innerHTML` 替换 `#hero-slide` 内容并加 `.is-entering` 动画，不再 `outerHTML` 整块替换；`startHeroTimer` 改用 `switchHero(S.home.heroIndex+1)`，周期 `HERO_INTERVAL=7500ms` 同步写入 `--hero-interval` 供指示点填充动画使用；`preloadHeroNext()` 在渲染后 420ms 预取下一张背景。
- `app.css` Theme v15：`.hero-pager`、`.hero-slide` 转场、`.hero-dot i::after` 进度填充、`.anime-*` 样式、`.p-skip-btn`、`.seek-preview.is-loading`、按钮/卡片/弹窗/侧栏微交互；`prefers-reduced-motion` 与 `.reduce-motion` 关闭动画。

### 18.5 前端内存
- `S.items` 超过 900 时裁剪到 700；`S.detailCache` 通过 `trimDetailCache()` 限制 36 条。

### 18.6 v1.0.9 最终构建
- `dist/catTV-1.0.9-windows-x64.exe` 2,798,080 B；`dist/catTV-1.0.9-android.apk` 305,311 B（versionCode 10）；`dist/catTV-1.0.9-linux-x64.tar.gz` 2,641,649 B；`dist/catTV-1.0.9-linux-amd64.deb` 2,658,660 B。


## 19. v2.0.0：智能跳过、预览出帧、源池去重、直播选路

### 19.1 智能跳过片头片尾
- 新增前端模块 `desktop/webui/assets/js/skip-scan.js`：
  - 纯函数 `hashRGBA`（9×8 灰度→64 位 dHash）、`hammingHex`、`nearestSample`、`detectIntroOutro(a, b)`（从 0 秒起与从片尾起各按 0.5 秒网格匹配，连续相同≥8 秒才认定，允许 1.5 秒抖动）。
  - `SkipSampler`：在页面角落 2×2 像素静音 `<video>` 上用 hls.js（最低码率、`maxBufferLength 4`）以 16× 播放采样，先 0…min(140, dur/2) 秒，再 seek 到 `dur - min(100, dur×0.45)` 播放到结尾；返回 `{dur, intro: [[t,hash]], outro: [[t,hash]], complete}`。
- `player.js`：
  - `skipTitleKey()`（`normTitle(title)`）、`skipOverride()`（优先级 manual → smart → 默认）、`skipSettings()` 合并 `auto`；`updateSkipUI()` 用生效值并在按钮 `<em>` 标注来源。
  - `scheduleSmartSkip()`（起播 4.5 秒后，仅 VOD 剧集、多集、时长 ≥240 秒、非蜂窝网络与节省流量模式、未禁用/未手动覆盖/未缓存时）→ `runSmartSkip()`：并行采样当前集与相邻集（`SkipSampler`），比对、写入 `cattv.skip.titles.v2`（每 200 条裁剪到 150），参考集样本写 `cattv.skip.ref.v2`（24 条上限、30 天过期）；状态栏汇报结果。`findAltEpisode()` 优先同线路相邻集。
  - 自定义面板：`#mj-skip-panel`（滑杆 `data-skip="intro|outro"`、`skip-at-intro`/`skip-at-outro` 取当前进度、`skip-redetect`、`skip-reset`）；`toggleSkipPanel/paintSkipPanel/onSkipRangeInput/saveSkipManual/skipSetAt/resetSkipForTitle/redetectSkip`；手动值存 `cattv.skip.manual.v2`，优先级最高；点击守卫与 `scheduleIdle` 避免面板被当成播放点击或提前隐身。
  - 清理：`cancelSmartSkip()` 在 `loadEpisode` 与 `close` 调用，销毁采样器与定时器。
- 设置：`model.SkipSettings.Smart`（`json:"smart"`）+ 自定义 `UnmarshalJSON` 给旧状态补 `true`；`store.DefaultState` `Smart:true`；`app.js` 默认/规范化与「智能识别片头片尾」开关。
- Android：`Store.defaultSettings/sanitizeSettings` 补 `smart:true`（扫描逻辑在 WebView 内复用同一前端代码）。

### 19.2 预览解码器出帧修复
- `initSeekThumb`：HLS 配置收紧（`maxBufferLength 4 / maxBufferSize 10MB`）；`MANIFEST_PARSED` 后选最低 `bandwidth` 档为 `currentLevel`；创建即 `keepThumbAwake()`（`tv.play()`）。
- `requestSeekThumb`：在每次请求时唤醒解码器；以 `_thumbDrawnAt` 与目标差 ≤1.25 秒判定是否显示加载遮罩。
- `sleepThumbSoon()`：气泡隐藏 1.2 秒后暂停解码器（不常驻流量）。
- `pumpSeekThumb`：若当前目标帧已绘制（差 ≤1.25 秒）直接返回，避免播放推进导致反复回拉；否则在 `|cur-target|>0.5` 时 130ms 节流 seek。
- `paintSeekFrame`：通过 `requestVideoFrameCallback` 的 `meta.mediaTime` 校验目标帧，不符（seek 后偶发旧帧）则 70ms 后重试；`drawSeekThumb(posOverride)` 使用 `mediaTime`，通过才写 `_thumbDrawnAt` 与移除加载层。

### 19.3 源池全启用与按组去重
- `presets.go`：`take` 去掉 `usedGroup` 限制，仅保留 `usedHost` 去重；镜像可全部进入 `picked`；`maxPresetVOD=24`；`PresetVersion=13`；状态首行按是否有备用动态生成。
- `manager.go`：`dedupPresetGroups(entries)`——对 enabled 且 preset 的 CMS 源按 `presetGroupForAPI(API)` 分组，取延迟最低的非熔断主机（冷启动无延迟时优先已有首页缓存的条目），输出保持原顺序并跳过整组熔断的分组；非 preset / 非 CMS / 自定义 API 原样保留。调用点：`Home`、`StreamSearch`、`browseAll`、`warmCats`。
- `audit.go`：`pickAuditReplacementFor` 与白名单池构建不再把 `usedGroup` 当冲突（同组异主机可接管）。`aggregate.go`：`healDownSource` 的 `conflict` 只检查 host。
- 测试：`dedup_test.go`（最快镜像、熔断回退、全组熔断剔除）；`audit_test.go` 更新为「跳过已用主机、允许同组镜像」。
- Android `PresetSync` 保持按组唯一（Android 引擎未做查询期组去重），`VERSION=13`。

### 19.4 直播快速选路
- `app.js`：`probeLiveURL(u, 3400)` 经 `playableURL`（本地 `/api/proxy`）fetch 并校验 `#EXTM3U/#EXTINF/<playlist`；`raceLiveURLs(urls)` 返回最先成功的下标；`playLiveChannel(idx)` 变 async：多线路时先竞速，胜者排第一，全部失败 toast 提示并返回（不打开播放器）。单线路直接交给播放器。
- `player.js`：直播 HLS 清单 3500ms/0 重试、level 4000ms/0 重试、frag 6000ms/1 重试；ERROR 回调移除 live 的 `startLoad()` 循环与 `_recoveredNet` 原地重试，致命错误直接 `handleError`；handleError 直播换线延迟 120ms，`_liveRetries` 上限 1、间隔 900ms。
- `manager.go`：`liveBuild` 首次等待窗口 3800→2600ms。

### 19.5 v2.0.0 构建
- `dist/catTV-2.0.0-windows-x64.exe` 2,807,808 B；`catTV-2.0.0-android.apk` 313,582 B（versionCode 20）；`catTV-2.0.0-linux-x64.tar.gz` 2,648,683 B；`catTV-2.0.0-linux-amd64.deb` 2,666,562 B。
