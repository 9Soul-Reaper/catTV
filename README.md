# catTV v1.0.2 · 喵一下，开播

> 一只住在你电脑里的看片猫。轻量、快、干净、本地优先。

![catTV](https://img.shields.io/badge/version-1.0.2-F3A651?style=flat-square)
![Platforms](https://img.shields.io/badge/platform-Windows%20%7C%20Android%20%7C%20Linux-2b2b2b?style=flat-square)
![Size](https://img.shields.io/badge/Windows%20EXE-2.7%20MB-2b2b2b?style=flat-square)
![Android](https://img.shields.io/badge/Android%20APK-0.45%20MB-2b2b2b?style=flat-square)
![License](https://img.shields.io/badge/license-MIT-3c8c5a?style=flat-square)

**catTV** 是一款免费、开源、本地优先的影视聚合播放器。它不生产内容，只做一件事：把公开维护的片源接口、直播列表、字幕和弹幕，收拾成一个**打开就能看、没有广告套路、不会卡顿**的小放映厅。

- 🐱 **小到离谱**：Windows 单文件 EXE 约 **2.7 MB**（UPX 压缩），Android APK 约 **0.45 MB**，Linux 便携包约 **2.6 MB**，空载 Go 核心堆约 **1.7 MB**。
- 🧊 **真·毛玻璃**：鲜明的环境光晕 + 高饱和冷萃玻璃，顶栏、侧栏、Hero 文字卡、筛选条、详情/设置面板与弹窗都是可见的磨砂玻璃。
- ⚡ **快**：首页货架落盘 + 启动预热，重启后首屏**毫秒级**出屏并静默刷新；搜索边搜边出，起播 2–5 秒；hls.js 只在开播时按需加载。
- 🎚 **好用的播放器**：窄条居中控制条（不再挡字幕、字幕自动上移避让）、**画质切换**（1080P / 720P / 480P… 或自动）、拖动进度条**松手自动续播**、**固定窗口**按钮（默认不置顶）、播放器锁定、迷你小窗、Android 原生画中画。
- 🧹 **干净**：种子源全部实测筛选；成人词、引流广告、垃圾线路名、无效播放地址在解析层直接丢弃；起播前弹出「请勿相信视频中的广告」安全提示。
- 🧠 **智能字幕 + 多路弹幕**：Subf2m 免密钥字幕 + OpenSubtitles 可选；B 站公开弹幕 / 弹弹play / 自建 `danmu_api` / 本地弹幕文件导入，多重兜底。
- 📺 **直播不卡死**：直播清单永不缓存、分片逐块直通、卡顿看门狗 + 线路记忆，修复了「直播十几秒后卡住」的老问题。
- 🏆 **发现与榜单**：17 个统一分类跨片源去重；热播 / 新片 / 高分 / 剧集 / 动漫 五个实时榜单。

![catTV banner](docs/banner.svg)

---

## 下载安装

前往 **[Releases](https://github.com/9Soul-Reaper/catTV/releases/latest)** 下载对应平台的安装包：

| 系统 | 安装包 | 大小（约） | 说明 |
| --- | --- | --- | --- |
| Windows 10/11 x64 | `catTV-1.0.2-windows-x64.exe` | 2.7 MB | 单文件绿色版，双击即用；依赖系统 WebView2 运行时（Win11 自带，Win10 可能需要安装） |
| Android 7.0+ | `catTV-1.0.2-android.apk` | 0.45 MB | 纯 API 实现、零第三方库；支持原生画中画 |
| Linux x64（通用） | `catTV-1.0.2-linux-x64.tar.gz` | 2.6 MB | 便携包：解压后 `./catTV`，可 `bash install.sh` 装入应用菜单 |
| Linux x64（Debian/Ubuntu） | `catTV-1.0.2-linux-amd64.deb` | 2.6 MB | `sudo apt install ./catTV-1.0.2-linux-amd64.deb` |
| 校验文件 | `SHA256SUMS.txt` | < 1 KB | 所有发布资产的 SHA-256 |

> 所有安装包均从本仓库源码构建（本地与 GitHub Actions 使用同一套脚本，CI 每次推送都会在三端重新构建并跑健康检查），并附带 SHA-256 校验；你也可以按下方「从源码构建」自行编译。

### Windows

```powershell
# 双击即可；常用命令行参数：
catTV-1.0.2-windows-x64.exe                     # 正常启动（WebView2 窗口）
catTV-1.0.2-windows-x64.exe --version           # 打印版本
catTV-1.0.2-windows-x64.exe --debug             # 打开开发者工具与右键菜单
catTV-1.0.2-windows-x64.exe --data-dir D:\catTV # 指定数据目录
catTV-1.0.2-windows-x64.exe --serve --addr 127.0.0.1:8799 --token <TOKEN>  # 无窗口本地服务
```

默认数据目录为 `%APPDATA%\catTV`（若检测到旧版目录会自动沿用，收藏与观看历史不丢）。首次启动会在后台实测并同步内置精选源仓，界面不会卡在启动页。

### Android

- 下载 APK 后直接安装（设置里允许「安装未知来源应用」）。
- 若设备已有旧版本，覆盖安装即可保留数据。
- 播放时按播放器里的**小窗**按钮，或按 Home 键，会把视频切到系统画中画小窗继续播放。

### Linux

```bash
# 便携包
tar xzf catTV-1.0.2-linux-x64.tar.gz
cd catTV-1.0.2-linux-x64
./catTV                 # 启动本地服务并用默认浏览器打开界面
bash install.sh         # 可选：安装到 ~/.local/bin 并注册应用菜单

# DEB
sudo apt install ./catTV-1.0.2-linux-amd64.deb
catTV
```

Linux 版是一个零依赖的静态 Go 核心，启动后在回环地址提供内嵌网页界面并用系统默认浏览器打开；数据保存在 `~/.config/catTV`。支持 `--no-open`、`--serve`、`--data-dir`、`--version`。

---

## 核心功能

### 1. 源仓：少而精，坏了会自己换

人工维护 8 个经典 Apple CMS 白名单（非凡影视、红牛资源、虎牙资源、360 影视、金鹰资源、百度资源、光速资源、魔都资源），首次启动时逐个用「搜索 + 详情直链」实测：

- 通过的按延迟排序，前 6 个启用、其余留作**备用源**；
- 直播列表并行拉取 4 份公开 M3U，实测可用才导入；
- 点播源连续失败 2 次自动熔断冷却，后台用同样的探针验证备用源并自动顶替（源仓日志会写明「A 失效，已由 B 接管」）；
- 列表接口里 `vod_play_url` 为空的死条目、纯网页落地页线路、垃圾线路名在解析层丢弃；如果详情实在没有播放地址，会**自动去其他健康片源找同名影片**并给出提示。

### 2. 播放器：画质、字幕避让、自动续播、固定、锁定、小窗

| 功能 | 怎么用 |
| --- | --- |
| 🎚 画质切换 | 多码率 HLS 源控制条会出现画质按钮（`自动·720P` / `1080P`…），点开可选择「自动（按网速）」或任意档位并显示码率；选择会被记住，切集沿用。 |
| ▶️ 进度条自动续播 | 拖动/点击进度条松手后自动跳到新位置并继续播放；如果缓冲期间被暂停，定位完成后自动恢复。 |
| 📐 控制条不挡字幕 | 控制条为 840px 居中窄条；显示时原生字幕自动上移 92px 避让，闲置隐藏后字幕回落。 |
| 📌 固定窗口 | `T` 或控制条图钉按钮：把窗口钉在最前（切到别的窗口时仍可见）；默认不置顶，全屏时失去焦点也会让位，小窗/恢复后保留你的固定状态。 |
| 🔒 播放器锁定 | 点控制栏的锁图标，或按 `L`。锁定后所有按钮、手势、快捷键失效，只留右上角「已锁定 · 点击解锁」；点它或再按 `L` 解锁，防误触必备。 |
| 🪟 迷你小窗 | 点控制栏的画中画图标，或按 `P`。Windows 桌面端会切换成 **460×272 置顶迷你窗口**（右下角，隐藏多余控件只留进度与播放）；浏览器/无原生窗口环境自动降级为**页内悬浮小窗**（380×214 可还原）。 |
| 📱 Android 画中画 | Android 8.0+ 点小窗按钮，或播放中按 Home 键，进入系统 PiP 小窗；页面自动切到纯视频+弹幕布局。 |
| ⌨️ 快捷键 | `Space/K` 播放暂停 · `←/→` ±5s（Shift ±30s）· `↑/↓` 音量 · `F` 全屏 · `M` 静音 · `S` 字幕 · `D` 弹幕 · `L` 锁定 · `P` 小窗 · `T` 固定窗口 · `Esc` 逐级退回。 |
| 🔁 线路容错 | 播放失败自动换线；主清单缓存 8s、点播清单 25s、**直播清单永不缓存**，卡顿看门狗自动追直播边缘并换线。 |
| ⚠️ 安全提示 | 起播弹窗提醒「请勿相信视频中的广告」，可关闭且不再强行弹出。 |

### 3. 字幕与弹幕

- **字幕**：免密钥的 Subf2m 检索 + OpenSubtitles 官方 API（可填自己的 Key）；自动按片名/季/集/时长打分匹配，自动转 VTT，支持手动搜索、时间轴 ±0.5s 微调与本地文件加载。
- **弹幕**：B 站公开弹幕（番剧/影视库 + UGC 多路搜索变体 + 备用搜索端点）、弹弹play 开放弹幕（AppId/Secret）、可填多个自建 `danmu_api` 地址顺序回退；支持**导入本地弹幕**（B 站 XML / 弹弹play JSON / 通用 JSON）；在线失败不会清空已有弹幕。全端 Canvas 弹幕引擎，可调不透明度、字号、速度、屏蔽词。

### 4. 发现、分类与榜单

- 首页 = **今日精选 Hero** + 最新上架 + 热门电影 / 热播剧集 / 人气动漫 / 综艺纪录，书架支持**左右箭头**翻页与**鼠标拖拽**滑动；
- 发现页 17 个统一分类（电影、电视剧、动漫、综艺、纪录片、短剧、动作、喜剧、爱情、科幻、悬疑、犯罪、恐怖、战争、奇幻、动画电影、全部）自动映射到各源的分类 id，跨源去重；
- 排行榜根据多源收录数、评分、年份、画质信息实时加权：**热播榜 / 新片榜 / 高分榜 / 剧集榜 / 动漫榜**。

### 5. 检查更新

- 启动约 2 秒后自动向 [GitHub Releases](https://github.com/9Soul-Reaper/catTV/releases/latest) 查询最新版本，发现更新会弹出窗口，展示**新版本号、当前版本、发布日期、Markdown 更新说明**以及按平台排序的**直接下载按钮**和「前往发布页」入口；
- 可以选择「跳过此版本」（记住选择，设置页可随时手动「检查更新」）；
- 三端均已实现：Windows/Linux 通过 Go 核心查询，Android 通过 `UpdateChecker` 查询；更新源可用环境变量 `CATTV_UPDATE_FEED` 指向镜像或自建 JSON。

---

## 界面预览

运行后你会看到「深夜放映厅」主题：近黑底色 + 暖琥珀点缀 + 细描边毛玻璃，右侧海报 Hero、光束标题条、金/银/铜榜牌，以及浅色「暖纸」主题与四种点缀色（朱砂 / 松绿 / 靛蓝 / 赭石），全部可在设置里切换。

> 界面截图位于仓库 `docs/screenshots/`（本地构建与端到端测试时生成），包含首页、发现、榜单、详情、播放器、播放器锁定、小窗、更新弹窗与手机视口。

### 宣传动画

- `docs/promo.html`：单文件 Canvas 2D 宣传片（1920×1080 · 56 秒 · 10 个分镜），浏览器直接打开即可播放（空格暂停、R 重播、F 全屏）；
- 底部「⏺ 录制 WebM」会从头自动播放并按画布原始分辨率录成视频，自带 WebAudio 合成的轻节拍（可静音），录完自动下载；用 ffmpeg 转成 H.264 + AAC 的 MP4 即可投稿 B 站。

---

## v1.0.2 更新说明

- 🩹 **首页不再误报「片单还是空的」**：冷启动时服务端最多等 6 秒收集源站（原 2.2 秒就返回空）；前端显示骨架并自动重试 6 次，不用空结果覆盖已有货架；只有确实没有启用任何点播源时才提示「去添加片源」，有源但全没响应会显示「片源这次没有返回内容」+ 重试按钮。
- 🪟 **窗口可以拖动**：标题栏不再被 `-webkit-app-region: drag` 吞掉鼠标事件，改为 JS 驱动（含左上角品牌区）；拖动在界面线程释放鼠标捕获后交给系统移动窗口，双击标题栏仍可最大化。
- 🎚 **控制条不再挡字幕**：控制条改为 840px 居中窄条、更矮更轻；显示时原生字幕自动上移 92px 避让（小屏 84px），隐藏后回落；按钮重新分组，手机宽度自动收起次要按钮。
- ▶️ **进度条松手自动续播**：拖动/点击进度条后立即定位并调用播放；缓冲期间若被暂停，`seeked` 后自动恢复，不再需要手动再点播放。
- 🎬 **画质切换**：多码率 HLS 自动列出 1080P / 720P / 480P…（附码率），可手动锁定或交还自动，记住偏好；单码率 / MP4 自动隐藏按钮。
- 📌 **固定窗口**：默认不再强制置顶，全屏失焦自动让位；新增控制条图钉按钮与 `T` 快捷键（`POST /api/window/top`），状态随原生窗口实时同步；窗口操作不再绕道页面线程（原先最坏 900ms 延迟）。
- ⚡ **首屏毫秒级 + 体积大减**：首页货架落盘并在启动时预热，重启后首屏 ~7ms（原 3.4s），随后静默刷新；hls.js 改为按需加载并换 light 构建（gzip 125KB → 90KB）；UPX 压缩使 Windows EXE **8.39 → 2.84 MB**（−66%）、Linux 核心 7.70 → 2.62 MB、tar.gz 3.50 → 2.69 MB、DEB 3.51 → 2.70 MB、APK 0.49 → 0.46 MB。

## v1.0.1 更新说明

- 🔧 按键失灵修复；🧊 真·毛玻璃（Theme v7）；📦 体积与占用继续下降（网页资源构建期 gzip 预压缩嵌入 812→228 KB，EXE 9.08→8.39 MB，内存上限 48 MiB）。

## v1.0.0 更新说明

首个正式版本：catTV 品牌与小猫图标、播放器锁定、迷你小窗 / Android 画中画、检查更新弹窗、Linux 端与 DEB、Theme v5/v6、数据修复、版本统一。

完整记录见 [CHANGELOG.md](CHANGELOG.md)。

---

## 从源码构建

```bash
# 目录
desktop/          Go 核心（Windows WebView2 壳 + Linux 浏览器宿主 + 本地 HTTP API）
desktop/webui/    内嵌前端（原生 ESM，无构建步骤，hls.js light 按需加载 + CSS 主题）
android/          纯 Java Android 壳（WebView + 本地服务复刻 /api/*）
branding/         SVG 图标与生成的 ico / PNG
scripts/          构建脚本（Windows / Linux / 图标生成）
docs/             架构、源协议、字幕弹幕、更新日志与横幅

# Windows（Go 1.23+，Git Bash / Linux 交叉编译）
# 脚本会自动检测 upx（PATH 或 ../.tools/upx/upx-5.3.1-win64/upx.exe，也可用 UPX_BIN 指定）并压缩 EXE
bash scripts/build-windows.sh          # → dist/catTV-1.0.2-windows-x64.exe（约 2.8 MB）
# 若需自定义 EXE 图标资源：go install github.com/akavel/rsrc@v0.10.2
#   cd desktop && rsrc -ico ../branding/icon.ico -arch amd64 -o rsrc_windows_amd64.syso

# Linux（在 Linux / WSL 或交叉编译；同样自动 UPX 压缩核心）
bash scripts/build-linux.sh            # → dist/catTV-1.0.2-linux-x64.tar.gz + .deb

# Android（JDK 17 + Android SDK platforms;android-35 + build-tools 35，无需 Gradle）
export ANDROID_SDK_ROOT=/path/to/android-sdk
bash android/scripts/build-apk.sh      # → android/build/catTV-1.0.2-android.apk

# 图标重建（需要 playwright-core 与 Chromium/Edge）
node scripts/gen-icons.js
```

CI 位于 `.github/workflows/build.yml`：推送 `main` 或 `v*` 标签时自动构建三端安装包（含可选 UPX 压缩）、跑健康检查，`workflow_dispatch` 时生成 `SHA256SUMS.txt` 并发布到 Releases。

更多文档：[架构说明](docs/ARCHITECTURE.md) · [片源协议与源仓](docs/SOURCES.md) · [字幕与弹幕](docs/SUBTITLES_AND_DANMAKU.md) · [变更记录](CHANGELOG.md) · [第三方组件](THIRD_PARTY.md)

---

## 说明与边界

- catTV **不提供、不托管、不存储、不分发**任何影视文件；所有内容均来自你本机网络可访问的公开接口，请遵守当地法律法规，支持正版。
- 片源自带的片头贴片、画面水印由上游视频流决定，客户端无法从画面中抹除；我们做的是解析层清洗、过滤垃圾条目、优先直链与安全提示。
- 公开 CMS / IPTV 地址生命周期不稳定，源仓同步会自动淘汰并切换；如果某天所有源都失效，可在「片源」页导入你自己的 Apple CMS / M3U 地址。
- Android 端通过编译、打包与签名校验；不同厂商 ROM 的画中画与后台策略可能略有差异。

## License

[MIT](LICENSE) © 9Soul-Reaper · 界面与源引擎为原创实现，第三方组件见 [THIRD_PARTY.md](THIRD_PARTY.md)。
