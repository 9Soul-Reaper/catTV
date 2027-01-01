# 第三方组件与许可

catTV（catTV，仓库目录沿用历史名 `mujian`）自身的全部源代码（`desktop/`、`android/`、`webui/` 界面、脚本与文档）以 MIT 许可发布，见 [LICENSE](LICENSE)。

## 随应用分发或链接的组件

| 组件 | 用途 | 许可 | 位置 |
| --- | --- | --- | --- |
| [hls.js](https://github.com/video-dev/hls.js) 1.5.20 | 浏览器内解析 HLS（MSE） | Apache-2.0 | `desktop/webui/assets/vendor/hls.min.js`（同时打入 APK） |
| [go-webview2](https://github.com/jchv/go-webview2) | Go 封装的 WebView2 绑定（Windows 窗口与 IPC） | MIT | Go 模块依赖 |
| [akavel/rsrc](https://github.com/akavel/rsrc) | 仅构建期：把 `branding/icon.ico` 编成 `desktop/rsrc.syso` 嵌入 EXE 图标（不随二进制分发） | MIT | 构建工具 |
| [go-winloader](https://github.com/jchv/go-winloader) | go-webview2 的间接依赖（加载 WebView2Loader） | MIT | Go 模块间接依赖 |
| [golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys) | Win32 API 调用（窗口样式、注册表、进程） | BSD-3-Clause | Go 模块依赖 |
| [golang.org/x/text](https://pkg.go.dev/golang.org/x/text) | 字符编码（GBK/GB18030 解码字幕） | BSD-3-Clause | Go 模块依赖 |
| Microsoft Edge WebView2 Runtime | Windows 端界面渲染（系统组件，不随应用分发） | Microsoft 许可条款 | 用户系统自带或由微软官方安装器安装 |

Android 端**不包含任何第三方库**：界面使用系统 WebView，网络使用 `HttpURLConnection`，JSON 使用平台自带的 `org.json`，本地服务使用 `ServerSocket`。APK 中同样包含上面这份 `hls.min.js`。

## 内置影片与素材

无。v1.1 起已移除全部演示片、内置片库与海报资源；首页内容全部来自用户启用或源仓实测通过的公开接口。

## 不随应用分发的服务

以下能力由用户自行配置或由公开服务提供，本项目不包含其代码，也不对其可用性负责：

| 服务 | 用途 | 说明 |
| --- | --- | --- |
| OpenSubtitles REST API v1 | 在线字幕检索与下载 | 需要用户自备 API Key；受其服务条款约束 |
| Bilibili 公开接口（搜索、分P、番剧详情、弹幕 XML） | 弹幕匹配 | 免登录公开接口，可能限流；弹幕版权归原作者与平台所有 |
| 弹弹play 开放平台 API | 弹幕匹配（可选） | 需要用户自备 AppId / AppSecret；使用其 v2 签名协议 |
| `danmu_api` | 自建弹幕聚合服务（可选） | 用户自行部署并填写地址 |
| Apple CMS 白名单与公开 IPTV 列表 | 内置源仓同步 | 第三方公开地址，清单见 `docs/SOURCES.md`；本项目只解析 CMS JSON 与 M3U/TXT，不执行 JS/DEX 爬虫；仅供学习交流，内容版权归原站点所有 |

## 数据与外部服务说明

- 字幕免密检索默认使用公开字幕社区 Subf2m（`subf2m.co`）的公开页面与下载链接；OpenSubtitles 为可选增强，需用户自备 API Key。
- 弹幕默认使用 B 站公开接口；弹弹play 与自建 `danmu_api` 为可选增强。
- 应用自身不托管、不分发上述服务的任何内容，相关商标与内容归各自权利人所有。
