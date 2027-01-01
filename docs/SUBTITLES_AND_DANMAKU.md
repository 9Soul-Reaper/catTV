# 字幕匹配与弹幕聚合

## 一、字幕（免密 Subf2m + 可选 OpenSubtitles REST v1）

### 1.1 检索

`POST /api/subtitles/search`，请求体：

```json
{
  "title": "间谍过家家", "originalTitle": "", "year": "2025", "type": "动画",
  "season": 1, "episode": 1,
  "release": "可选：发布组/片源名", "fileName": "可选：本地文件名",
  "languages": ["zh-cn", "zh-tw", "en"], "threshold": 55
}
```

流程（`desktop/internal/subtitle/service.go`）：

1. **未配置 API Key → 走免密源 Subf2m（`internal/subtitle/subf2m.go`）**：按片名访问 `searchbytitle` 解析 slug → 抓取 `/subtitles/<slug>` 列表页（按 `class='download'` 定位条目、`<ul class='scrolllist'>` 取发布名/文件名）→ 按语言均衡取样（每种语言最多 10 条、总计最多 64 条）→ 映射到同一套 `CandidateInput` 打分排序。中文条目在该站以 `chinese-bg-code` 表示（通常为简繁/中英双语），映射为 `zh-cn`。下载时请求 `/subtitles/<slug>/<lang>/<num>/download`，返回 zip 则取其中 `.srt/.ass/.ssa/.vtt` 优先级最高的文件，转 VTT 入缓存；候选 id 形如 `sf-<sha1 前 16 位>`，映射保存在字幕缓存目录的 `subf2m-index.json`。
2. 已配置 API Key → 走 OpenSubtitles：清洗片名（去括号内容、去 `S01E02` 之类标记、去发布标记词、去 `-` 之后部分），按用户语言偏好映射到 OpenSubtitles 语言码（`zh-cn` → `zh-cn`, `zh-tw` → `zh-tw`, `en` → `en` …），请求 `/subtitles?query=…&languages=…[&year=…][&season_number=…&episode_number=…]`。
3. 把每个 `attributes.files[]` 展开成候选：每条候选带 `language / release / fileName / download_count / ratings / feature_details(season_number, episode_number, year) / hearing_impaired / machine_translated / ai_translated / translated`。
4. 逐条打分（见 1.2），排序后标记唯一 `auto` 候选。

### 1.2 打分（0–100，确定性）

`ScoreCandidate`（Windows）与 `SubtitleService.score`（Android）逐项一致：

| 维度 | 上限 | 规则 |
| --- | --- | --- |
| 片名相似度 | 38 | `38 × Dice(查询片名, 候选片名)`；≥0.85 记「片名吻合」，0.55–0.85 记「片名相近」并 −4，<0.25 且候选有片名时 −14「片名可能有出入」 |
| 语言 | 14 | 语言权重（简体 12 / 繁体 9 / 英文 6 …）+ 偏好次序加成（第 1 偏好 +3、第 2 +2、第 3 +1）；命中双语特征（中英同轨）再 +2 并改名「中英双语」 |
| 集数 / 季数 | 20 | 查询有集数且候选有集数：相等 +14「集数一致」，季数相等再 +6；季数不等 −8；集数不等 −14；候选缺集数信息 −3 |
| 年份 | 8 | 相等 +8「年份一致」；不同 −10「年份不一致」 |
| 版本词 | 8 | 从查询与候选的 release + 文件名提取版本标记（`1080p / bluray / web-dl / x265 / hdr …`），按 token 重合率给 `8 × min(1, 重合率×1.15)`；重合 ≥2 个且比率 ≥0.5 记「版本信息吻合」 |
| 热度与评分 | 11 | 下载量 `min(8, 8·log10(dl+1)/6)`（≥5000 记「下载量高」）；评分 `min(3, rating/10×3)`；可信来源 +2 |
| 格式 | 3 | srt +3，ass/ssa +2.5，vtt +2，其它 +0.5 |
| 质量惩罚 | — | 机翻 −15、听障版 −5、仅外语对白 −4 |

结果夹到 `[0, 100]`，保留一位小数。标签：≥80 高度匹配、≥62 较匹配、≥45 可用、其余低匹配。每个候选返回 `reasons` 数组，界面直接展示加分与风险原因。

### 1.3 自动加载判定

```text
top.score ≥ threshold                                   （默认 55）
且（只有 1 条候选
   或 top.score − threshold ≥ 8
   或 top.score − 第二名 ≥ 3
   或 top.score ≥ 78）
```

满足则 `autoId = 候选 id`，播放器打开后自动下载并挂载；否则只列出候选等待用户点选。阈值可在「设置 → 字幕」调节（20–95）。

### 1.4 下载与格式转换

- `POST /api/subtitles/download`（`fileId`）：
  - `sf-…` → 解 zip / 直取文件 → 转 WebVTT 入缓存；
  - 纯数字 → OpenSubtitles `/download` 取临时链接 → 下载（识别 gzip）→ 按扩展名解码 → 输出 WebVTT 文件到缓存。
  - 返回 `/api/subtitles/file/<id>.vtt`。
- `POST /api/subtitles/convert`：播放器「加载本地字幕」把文件读成 base64 上传，服务端转换后直接回传 VTT 文本（标注文件为本地字幕，不落公共缓存目录冲突）。
- 转换器 `convert.go` 支持 **SRT / WebVTT / ASS / SSA**：
  - 编码探测顺序：BOM（UTF-8 / UTF-16LE / UTF-16BE）→ UTF-8 合法性校验 → GB18030（覆盖 GBK/GB2312）→ UTF-16 启发式 → Latin-1 兜底。
  - ASS/SSA：解析 `[Events]` 的 `Dialogue:` 行，取 `Start / End / Style / Text`，去 `{\\…}` 覆盖标签，把 `\N` 换行转成 VTT 的换行，`\h` 转空格。
  - SRT：时间轴 `00:00:01,000 --> 00:00:04,000` 统一成 `00:00:01.000 --> 00:00:04.000`，去除序号行与 `X-TIMESTAMP-MAP` 之类非标准行。
  - 输出统一为带 `WEBVTT` 头的 UTF-8 文本，交给 `<track>` 渲染（空白行压缩、时间轴非法行丢弃）。

## 二、弹幕

### 2.1 多路聚合（按优先级）

`POST /api/danmaku/fetch`，请求体：

```json
{ "title": "间谍过家家", "year": "2025", "type": "动画", "season": 1, "episode": 1, "duration": 1440, "force": false }
```

| 顺序 | 来源 | 条件 | 说明 |
| --- | --- | --- | --- |
| 1 | `danmu_api`（可多个） | 设置里填了 `customUrl` | 用逗号 / 分号 / 空格 / 换行分隔多个地址，按填写顺序逐个尝试并回退。单个地址兼容弹弹play v2 协议的 `search/episodes`（失败回退 `search/anime` → `bangumi/{animeId}`）→ `comment/{episodeId}`；返回 JSON 或 XML 均可解析 |
| 2 | 弹弹play | 填了 `dandanAppId` + `dandanAppSecret` | `X-AppId / X-Timestamp / X-Signature`，签名为 `Base64(SHA-256(appId + timestamp + path + secret))`；先 `search/episodes` 取 `episodeId`，再 `comment/{episodeId}?withRelated=true&chConvert=1` |
| 3 | Bilibili（免密钥） | 默认开启 | 见 2.2 |

任何一路拿到弹幕就停止；每个 provider 独立 9 秒超时；全部失败时返回每一路的原因（`providers[]`），界面直接展示。

### 2.2 Bilibili 匹配策略

1. **番剧 / 影视库优先**：同时搜 `search_type=media_bangumi` 与 `media_ft`，对命中条目按以下规则打分（`scorePGCHit`）：
   - 片名 Dice 相似度 ×100（也对比 `org_title`），≥0.9 再 +20；
   - **分季严格匹配**：从标题解析季数（`第 N 季`、`Season N`、中文数字一~十），候选季数与请求季数不一致直接判 −1000 剔除，同季 +22；请求未给季数时按第 1 季处理。
   - 类型加成：动画类命中「番剧」+10，影视类命中「电影/电视剧/纪录片/综艺」+10；电影请求（无集数）命中多季条目额外 −8。
   - 取分数 ≥62 的前 4 个候选逐一取详情：`/pgc/view/web/season?season_id=` → 过滤 PV/预告/花絮 → 按集数在当前季内定位（标题==集号、标题含「第N集/话/期」、按序第 N 条、连续编号兜底）。
   - 用 `cid` 拉 `https://comment.bilibili.com/{cid}.xml`，按选集标注 `匹配标题`（番剧名 · 该集副标题）。
2. **UGC 兜底**：标题先经 `titleVariants()` 生成搜索变体——清理括号/季集/版本标签后的主标题，再按 `： : - · ，` 等副标题分隔符拆出主干（最多 3 个不重复变体）。关键词为每个变体的 `片名 第N集 / 第N话 / 片名`（最多 6 个查询、8 个候选），候选打分 `candidateScore`：
   - 片名相似度 ×100，≥0.9 +22，≥0.7 +10，<0.45 −45；
   - 集数特征：标题含 `第N集/E{N}/EP{N}/ N / _0N` +28；含其它集号 −35；
   - 时长：与请求时长差 ≤75s 或 ≤6% +34，≤16% +12，>38% −50；长片（>600s）遇到短片（<120s）−45；
   - 播放量 >10 万 +3。
   - 搜索接口失败或被风控时，自动改用 `x/web-interface/search/all/v2` 聚合搜索里的 `video` 分组（同一套解析）。PGC 搜索同样会遍历全部标题变体。
   - 对分数 ≥45 的前 4 个候选取分 P（`pagelist?bvid=`）：单 P 直接用；多 P 时优先按集数或标题匹配单个分 P，否则仅当分 P 总时长与请求时长相符（差 ≤90s 或 ≤15%）时合并并计算各 P 的时间偏移；否则判定「分P合集时长不匹配」跳过。
3. 结果按时间升序，最多保留 8000 条。

### 2.3 解析与缓存

- XML 解析：`<d p="时间,模式,字号,颜色,时间戳,弹幕池,发送者,弹幕ID">文本</d>`；模式 1/2/3/6 → 滚动，4 → 底部，5 → 顶部，其它（代码/高级弹幕）丢弃；颜色十进制转 `#RRGGBB`（过暗颜色回退白色）；字号夹到 14–44；文本去 CDATA、反转义、压空白、截断 140 字。
- 缓存键：`sha1(清洗后片名|年份|s季|e集)`，文件位于 `cache/danmaku/<key>.json`，TTL 12 小时；命中直接返回并标注 `cached:true`。请求里 `force:true` 可绕过缓存。
- 本地弹幕池：`danmaku-local.json`，键为播放器计算的 `dmKey()`（影片 id + 线路 + 集数）；单键最多 2000 条，池最多 120 个键（超出淘汰最早插入的键）；重启后仍在。
- `POST /api/danmaku/send`：文本压空白、截断 80 字；模式限定 1/4/5；颜色校验 `#RRGGBB`；时间夹到 0–12 小时。返回写入后的条目与当前本地计数。
- `POST /api/danmaku/import`：`{key, fileName, contentBase64}`，解析本地弹幕文件并追加到该 key 的本地池（≤16 MB、单次 ≤8000 条、单键上限 6000 条），返回 `{ok, imported, items}`。支持三种格式：
  - B 站 XML：`<d p="时间,模式,字号,颜色,…">文本</d>`（模式 6→滚动、7→顶部）；
  - 弹弹play JSON：`{"comments":[{"p":"时间,模式,颜色","m":"文本"}]}`；
  - 通用 JSON：`{"items":[{"time":1.2,"text":"…","mode":1,"color":"#FFFFFF"}]}` 或顶层数组。

### 2.4 渲染引擎（`webui/assets/js/danmaku.js`）

- 单个 `<canvas>`，`devicePixelRatio` 上限 2，`alpha:true, desynchronized:true`；每条弹幕都是 canvas 文本，**不创建 DOM 节点**。
- 三条轨道池：`scroll / top / bottom`，每个轨道记录「空闲时间」，新弹幕选择最早可用的轨道，避免重叠；滚动轨道时长 `8.2s / 速度系数`，到右边缘完全消失后回收。
- 弹幕按时间顺序发射，时间由 `<video>` 的 `currentTime` 驱动，所以暂停、拖动、倍速都会自动同步；暂停或卡顿超过 2.2 秒后不再补发历史弹幕（防洪泛）；`ResizeObserver` 变化时重算轨道；页面隐藏时停止请求动画帧。
- 选项：不透明度 0.1–1、字号 14–44、速度 0.4–3.0、滚动/顶部/底部开关、屏蔽词（字幕串匹配，保存前裁剪为最多 80 个、每个 ≤40 字）。
- 自身发送的弹幕立即进入本地池并参与同一渲染管线，不需要等下次拉取。

### 2.5 界面交互

- 播放器底部 `弹` 按钮或快捷键 `D` 打开弹幕面板（移动端为底部抽屉）。
- 面板包含：开关、在线/本地计数、刷新（强制重取）、失败原因与跳转到弹幕设置、发送框（内容 + 颜色 + 模式）、显示参数滑杆、分类型开关、屏蔽词输入、**导入弹幕文件**（B 站 XML / JSON）。
- 在线请求失败或没有匹配时不会清空画面上已有弹幕（保留上一批在线或本地条目），状态条会提示可重试或导入文件；设置页里 `customUrl` 支持填写多个 `danmu_api` 地址。
- 快捷键（同时匹配 `e.key` 与 `e.code`，中文输入法激活时依然有效）：`Space` / `K` 播放暂停、`←/→` 快退/快进 5 秒（按住 `Shift` 为 30 秒，直播禁用）、`↑/↓` 音量 ±5%、`F` 全屏、`M` 静音、`S` 字幕面板（直播禁用）、`D` 开关弹幕；`Esc` 依序关闭弹幕面板 → 退出全屏 → 关闭播放器；全局 `Ctrl+K` 聚焦搜索框。点击播放器按钮后会自动失焦，避免空格同时触发按钮与快捷键。
