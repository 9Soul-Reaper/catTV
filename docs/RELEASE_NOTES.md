# catTV v1.0.5 · 安卓「无效安装包」根因修复 + 无 WebView2 也能开

> 紧急修复版：此前 1.0.3 / 1.0.4 的 APK 在 Android 11+ 上报「无效安装包」的根因是打包时 `resources.arsc` 被压缩（Android 11+ 拒绝该形态）——本版已修复并在签名前自检；Windows 没装 WebView2 运行时时自动改用系统自带的 Edge 窗口，双击即用、全程无需下载。同签名可直接覆盖升级，数据不丢。

## 📱 安卓「无效安装包」根因修复

- **根因**：打包脚本在把 `classes.dex` 注入 APK 时用 Python 重写了整个压缩包，把 `resources.arsc` 从未压缩改成了压缩存储。Android 11+ 的安装器对 `targetSdk ≥ 30` 的包强制要求 `resources.arsc` 未压缩且 4 字节对齐，违反即报「无效安装包」，与系统里看到的提示完全一致；
- **修复**：重写时保留每个条目的原始存储方式（`resources.arsc` 保持 STORED），`classes.dex` 以固定时间戳写入，并在签名前增加自检——`resources.arsc` 若被压缩直接构建失败；
- **验证**：`resources.arsc compress_type = 0`（未压缩）、`zipalign -c -p 4` 通过、v2 + v3 签名验证通过、`versionName 1.0.5 / versionCode 6`；
- 从 1.0.3 / 1.0.4 可直接覆盖安装（同一把签名证书），收藏、观看记录、片源全部保留。

## 🪟 Windows：没有 WebView2 运行时也能直接开

- 启动时先用 `GetAvailableCoreWebView2BrowserVersionString` 预检运行时，缺失或初始化失败时**不再卡 15 秒后报错**，而是自动改用系统自带的 **Edge `--app` 窗口**（无地址栏、独立任务栏图标、独立 profile 目录）打开界面，关闭窗口即退出应用；
- Edge 是 Windows 10/11 出厂自带的组件，所以这条路**零下载、零安装**；
- 代价：此模式下「置顶 / 迷你小窗」不可用（点击会提示）；安装 WebView2 Runtime 后自动回到完整体验。

## 🛡 安全收紧

- 更新包地址**强制 https**（`CATTV_ALLOW_INSECURE_UPDATE=1` 仅本地测试生效），哈希校验不再可能被明文通道替换绕过；
- 页面启用**严格 CSP**：`script-src 'self'`，主题预绘脚本移到独立文件，所有内联 `onerror=` 事件处理器改为一个委托式错误监听；`X-Frame-Options: DENY`；
- Android：`allowBackup=false`、`MIXED_CONTENT_NEVER_ALLOW`；
- 首页精选不再展示采集站的占位低分（低于 6 分的原始分不显示，避免「评分 2.0」这类误导）。

## 🧓 旧设备兼容 + 工程加固

- CSS 的 `:has()`（Chrome 105+）改为 JS 渲染的 `has-poster` class，`color-mix()`（Chrome 111+）加了 fallback 颜色——老版本系统 WebView 也能正常渲染；
- CI 在 Windows / Linux 任务中新增 `go test ./...`；发布任务改为读取 `workflow_dispatch` 的版本输入，产物与 Release 命名不再写死版本号；
- 新增 source 包单元测试（成人 / 垃圾 / 广告内容过滤与搜索相关性排序）。

## 下载

| 平台 | 文件 | 说明 |
| --- | --- | --- |
| Windows 10/11 x64 | `catTV-1.0.5-windows-x64.exe` | 单文件绿色版，约 2.78 MiB，双击即用 |
| Android 7.0+ | `catTV-1.0.5-android.apk` | 约 0.46 MiB，**修复 Android 11+ 安装失败**；从 1.0.3/1.0.4 可直接覆盖 |
| Linux x64 便携 | `catTV-1.0.5-linux-x64.tar.gz` | 解压 `./catTV`，可 `bash install.sh` 注册菜单 |
| Linux x64 Debian/Ubuntu | `catTV-1.0.5-linux-amd64.deb` | `sudo apt install ./catTV-1.0.5-linux-amd64.deb` |
| 校验 | `SHA256SUMS.txt` | 全部资产的 SHA-256 |

## 验证摘要

- **APK**：`resources.arsc compress_type = 0`（未压缩，Android 11+ 硬性要求）、`zipalign -c -p 4` 通过、v2 + v3 签名验证通过（证书 SHA-256 `1315ddfc…02c8d`）、`versionName 1.0.5 / versionCode 6`、minSdk 24 / targetSdk 35。
- **Go**：`go test ./...` 全部通过（selfupdate 下载/校验/取消、server 窗口路由、source 过滤与相关性排序），`go vet ./...` 干净。
- **浏览器端到端**（Edge 159 + CDP）：严格 CSP 下页面 7/7 通过——应用启动、主题预绘生效、首页货架渲染（5 块）、确认弹窗、无 CSP 违规、无页面错误。
- **Windows**：`--version` = `catTV 1.0.5`；EXE 2.78 MiB（UPX）。
- **Linux**：tar.gz 2.63 MiB、DEB 2.63 MiB。
