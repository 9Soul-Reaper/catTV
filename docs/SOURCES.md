# 片源协议与精选源仓

暗箱的源引擎只做一件事：把各种公开的视频接口**统一成同一种 `MediaItem`**，然后并发地问它们「有没有这部片」。

## 1. 支持的源类型

| 类型 | 说明 | 导入方式 |
| --- | --- | --- |
| `cms` | Apple CMS 风格接口，返回 JSON 或 XML | 添加片源时填接口地址（如 `https://example.com/api.php/provide/vod/`）；或导入 TVBox 配置的 `sites[].type` 为 `0`/`1` 的站点 |
| `m3u` | M3U / M3U8 / TXT 直播列表 | 填播放列表地址；或由源仓、TVBox 配置的 `lives[]` 导入 |
| `builtin` | 历史遗留的内置片库类型，现已移除（不再出现在源列表） | — |

### 1.1 CMS 接口约定

请求参数（与主流 CMS 采集接口一致）：

| 动作 | 参数 | 用途 |
| --- | --- | --- |
| 分类 | `ac=list`（部分站点 `ac=videolist` 也能带分类） | 取 `class` / 分类列表与最新更新 |
| 列表 | `ac=videolist&pg=<页>`，可选 `t=<分类 id>` | 首页区块、分类浏览 |
| 搜索 | `ac=videolist&wd=<关键词>&pg=1` | 片源搜索 |
| 详情 | `ac=detail&ids=<vod_id>`，失败回退 `ac=videolist&ids=<vod_id>` | 线路与剧集 |

> 片源的 `api` 地址不允许随意改动：引擎会先探测哪种格式（JSON / XML）可用，结果记录在该源上，避免每次请求都试错。

### 1.2 JSON 字段映射

`desktop/internal/source/cms.go` 的 `decodeItem`（Android 端 `SourceEngine.java` 同名字段）：

| 目标字段 | 优先读取的 JSON 键（按顺序取第一个非空） |
| --- | --- |
| `vodId` | `vod_id`, `id`, `video_id` |
| `title` | `vod_name`, `name`, `title` |
| `originalTitle` | `vod_en`, `vod_sub`, `en_name` |
| `year` | `vod_year`, `year` |
| `type` | `type_name`, `vod_class`, `type` |
| `area` / `lang` | `vod_area`/`area`、`vod_lang`/`lang` |
| `remarks` | `vod_remarks`, `note`, `remarks`, `vod_state` |
| `poster` | `vod_pic`, `pic`, `cover`, `poster`（相对地址按接口地址补全） |
| `backdrop` | `vod_pic_slide`, `vod_pic_thumb`, `vod_pic_big`, `pic_big`（缺省回退 `poster`） |
| `description` | `vod_content`, `vod_blurb`, `des`, `description`（去 HTML 标签与实体） |
| `score` | `vod_score`, `vod_douban_score`, `score` |
| `actors` / `director` | `vod_actor`/`actor`、`vod_director`/`director` |
| `duration` | `vod_duration`, `duration`, `vod_total` |
| `updatedAt` | `vod_time`, `last`, `vod_pubdate`, `addtime` |

线路解析：`vod_play_from` 与 `vod_play_url` 都按 `$$$` 切成多组；每一组里按 `#` 切分集数，单集形态为 `名称$地址` 或纯地址。重复的线路名自动加 `(2)`、`(3)` 后缀便于切换。部分接口把剧集放在 `vod_url` / `url`，亦作兜底。

### 1.3 XML 格式

当接口返回 `<rss>` / `<list>` 根节点时，按 XML 路径读取 `video` 或 `video/item`：

- `id` / `vod_id`、`name` / `vod_name`、`pic` / `vod_pic`、`type` / `type_name`、`year`、`area`、`lang`、`des` / `vod_content`、`actor`、`director`、`note` / `vod_remarks`、`last` / `vod_time`、`score` / `vod_score`。
- `dl/dd` 节点里「`线路名$地址`」或 `#` 分隔的剧集串与 JSON 的同构。
- 列表接口若只返回 `id`（没有标题与图片），引擎会自动对前 12 条调用 `ac=detail` 补全，避免首页出现空白卡片。

## 2. TVBox 配置导入

「片源 → 批量导入」或订阅地址导入支持三种形态，按以下顺序判定：

1. **单源描述**：`{"name","api","kind","format","headers"}` 或 `{"api": …}`。
2. **TVBox 配置**：
   - `sites[]`：`type` 为 `0` → XML，`1` 或缺失 → JSON；`type` 为 `3/4`（JavaScript / DEX 爬虫）或其它需要运行时的类型会被跳过并计入 `skipped`，详情里写明跳过原因；`api` 不是 http/https 的同样跳过。
   - `searchable: "0"`（或 `false`）的站点导入后标记为不可搜索（只进入首页与分类，不参与搜索并发）。
   - 按规范化后的 API 地址去重。
   - `lives[]` 的 `url` 会作为直播源一并导入。
3. **JSON 数组**：每个元素按单源描述处理。

TVBox 的 `urls[]`（远程仓库）、`ext`、`spider` 字段不执行；仓库型配置请直接贴单仓 JSON 地址。

导入结果返回：

```json
{
  "ok": true,
  "report": { "source": "tvbox", "imported": 88, "updated": 0, "skipped": 1723, "details": ["跳过 XXX：type 3 爬虫需 JS/DEX 运行时", "…"] },
  "sources": [ /* 最新片源健康状态 */ ]
}
```

## 3. 精选源仓（白名单 + 实测筛选 + 自动同步）

`desktop/internal/source/presets.go` 与 `Android PresetSync.java` 维护同一份清单。目标不是「多」，而是**少、快、干净**：只从人工白名单里挑实测能搜、能给直链、响应快的少量源，不再抓任意 TVBox 聚合站。

**点播候选（25 组 / 29 个地址，镜像同组只启用一个）**

| 组 | 名称 | 主地址 | 镜像 / 备用地址 |
| --- | --- | --- | --- |
| ffzy | 非凡影视 | `https://api.ffzyapi.com/api.php/provide/vod/` | — |
| hongniu | 红牛资源 | `https://www.hongniuzy2.com/api.php/provide/vod/` | — |
| huya | 虎牙资源 | `https://www.huyaapi.com/api.php/provide/vod/from/hym3u8` | — |
| 360 | 360影视 | `https://360zyzz.com/api.php/provide/vod/` | `https://360zy.com/api.php/provide/vod/` |
| jinying | 金鹰资源 | `https://jyzyapi.com/api.php/provide/vod/` | — |
| baidu | 百度资源 | `https://api.apibdzy.com/api.php/provide/vod/` | — |
| guangsu | 光速资源 | `https://api.guangsuapi.com/api.php/provide/vod/` | — |
| modu | 魔都资源 | `https://mdzyapi.com/api.php/provide/vod/` | — |
| ruyi | 如意资源 | `https://cj.rycjapi.com/api.php/provide/vod/` | `https://cj.rytvapi.com/...`、`https://bycj.rytvapi.com/...` |
| haohua | 豪华资源 | `https://hhzyapi.com/api.php/provide/vod/` | — |
| uku | U酷资源 | `https://api.ukuapi88.com/api.php/provide/vod/` | `https://api.ukuapi.com/...` |
| jisu | 极速资源 | `https://jszyapi.com/api.php/provide/vod/` | — |
| xinlang | 新浪点播 | `https://api.xinlangapi.com/xinlangapi.php/provide/vod/` | — |
| suoni | 索尼资源 | `https://suoniapi.com/api.php/provide/vod/` | — |
| baofeng | 暴风资源 | `https://bfzyapi.com/api.php/provide/vod/` | — |
| dytt | 电影天堂 | `https://caiji.dyttzyapi.com/api.php/provide/vod/` | — |
| subo | 速播资源 | `https://subocaiji.com/api.php/provide/vod/` | — |
| liangzi | 量子资源 | `https://cj.lziapi.com/api.php/provide/vod/` | — |
| 1080 | 1080资源 | `https://api.1080zyku.com/inc/api.php/provide/vod/` | — |
| yinghua | 樱花资源 | `https://m3u8.apiyhzy.com/api.php/provide/vod/` | — |
| kuaiche | 快车资源 | `https://caiji.kczyapi.com/api.php/provide/vod/` | — |
| maotai | 茅台资源 | `https://caiji.maotaizy.cc/api.php/provide/vod/` | — |
| ikun | iKun资源 | `https://ikunzyapi.com/api.php/provide/vod/` | — |
| tianya | 天涯资源 | `https://tyyszy.com/api.php/provide/vod/` | — |
| mozhua | 魔爪资源 | `https://mozhuazy.com/api.php/provide/vod/` | — |

> 资源站会频繁换域名或关停，所以候选池故意大于名额：每次同步都会重新实测，失效的自动淘汰、新镜像自动补位；同一组的多个镜像只启用最快的一个，避免重复内容。早期版本里那批已失效的聚合站与旧 TVBox 目录导入早已清理。v1.0.4 移除了两条不适合继续保留的候选：森林资源（`slapibf.com`，实测含越界成人内容）与无尽资源（`wujinapi.com / .me`，搜索接口忽略 `wd` 参数、永远返回全量列表）。

**直播候选（7 份，按优先级取前 5 份实测可用列表）**

| 优先级 | 名称 | 地址 |
| --- | --- | --- |
| 1 | iptv-org 中国 | `https://iptv-org.github.io/iptv/countries/cn.m3u` |
| 2 | 自动测速 IPv4 | `https://live.zbds.top/tv/iptv4.m3u` |
| 3 | 光年 GNTV | `https://raw.githubusercontent.com/YueChan/Live/refs/heads/main/GNTV.m3u` |
| 4 | vbskycn IPv4 | `https://raw.githubusercontent.com/vbskycn/iptv/master/tv/iptv4.m3u` |
| 5 | Kimentanm IPTV | `https://raw.githubusercontent.com/Kimentanm/aptv/master/m3u/iptv.m3u` |
| 6 | 月辰 IPTV | `https://raw.githubusercontent.com/YueChan/Live/main/IPTV.m3u` |
| 7 | BurningC4 IPTV | `https://raw.githubusercontent.com/BurningC4/Chinese-IPTV/master/TV-IPV4.m3u` |

筛选流程（Windows / Android 一致，`PresetVersion = 9`，`maxPresetVOD = 15`，`maxBackupVOD = 3`，`maxPresetLive = 5`）：

```text
候选 = 白名单 29 个 CMS 地址（按 API 去重，同 Group 镜像归组）
  → 并发 8 路实测每个候选（搜索 10 秒 / 详情 7 秒超时，搜索失败重试一次）：
       探针 A：GET api?ac=videolist&wd=庆余年&pg=1   —— 必须成功
       探针 B：GET api?ac=videolist&wd=甄嬛传&pg=1   —— 允许空页 / 失败，但返回结果必须命中搜索词
       ① 探针 A 解析出的影片条目（已过内容过滤）必须 ≥ 3
       ② 相关系数：返回条目的标题必须真的包含搜索词（不能忽略 wd 全量返回）
       ③ 内容健康判据：搜索成人占比 > 15% → 淘汰；最新列表成人占比 > 15% 或广告标题 > 45% → 淘汰
       ④ 分类审计：ac=list 分类表中命中明确成人分类 → 记入成人分类映射（按 ID 与名称拦截条目/详情）
       ⑤ 干净源优先：最新列表成人 ≤3% 且广告标题 ≤15% 记为 clean，先启用；clean < 6 时才用过滤型混合源补位（最多 10 个）
       ④ 取一条相关命中 → 调详情接口 → 必须至少有一条 .m3u8 / .mp4 / .flv / .mkv 直链
          或 /share/、/play/ 落地页（播放器会走 /api/resolve 解析出真实地址）
  → 通过的按延迟升序排序（同一主机、同一组各只留一个）：
       前 15 个 → 启用（enabled=true）
       其余（最多 3 个）→ 备源（enabled=false，带「备用」标签）
  → 直播列表并行拉取（20 秒超时，失败重试一次），解析出 ≥20 个频道才算成功，按优先级取前 5 份
  → 若本轮 0 个点播源通过：保留现有配置，只记录 error 状态
  → 写入前清理：全部旧 preset 源 + 旧版 TVBox 聚合残留（key 以 preset-cat- 开头、名称含「刺桐」等）
  → 写 preset 状态（state / syncedAt / totalPresetVod / backupVod / totalPresetLive / details）
  → 同步完成后立即在后台预热首页货架
```

实测结果（2027-01，Windows）：

- 2027-01-02 v1.0.6 在受限网络实测：29 个候选 13 个健康，去重后启用 10 个影视源（金鹰、红牛、如意、豪华、魔都、非凡、光速、虎牙、360、百度）+ 1 个备用（U 酷）；5 份可用直播列表为 iptv-org 中国 167、自动测速 IPv4 291、光年 GNTV 160、vbskycn IPv4 291、BurningC4 58（Kimentanm 因 44/122 推广频道淘汰，月辰 0 可用频道跳过）。首页 6 货架 60 条、直播 593 频道经成人词扫描命中 0。在可正常访问国内资源站的网络下，候选池按延迟/干净度填满 15 个名额并保留最多 3 个备用。
- 首页聚合冷启动先到先显示（1.1 秒首段窗口 / 3.6 秒硬上限），未收齐时返回 `stale=true` 让前端补拉一次；同步完成后磁盘缓存命中约 0–1ms（6 个货架 58 条）。
- 自动熔断测试：某源连续 2 次请求失败后状态变为 `down` 并进入 4 分钟冷却；后台探针验证备用源可用后将其启用、故障源置为停用。

### 3.1 内容过滤（`content_filter.go` / `ContentFilter.java`）

- **丢弃**：标题/类型/备注/演员/导演命中成人词库，或类型属于伦理/福利/写真/自拍等；标题含 `漫剧 / 动态漫画 / 免费看片 / 看片神器 / 下载APP` 等营销词；类型/备注为「漫剧 / 动态漫画 / 短剧推广 / 爽文 / 微短剧 / 小剧场」；标题是站点公告/测试条目。
- **清洗**：去掉 `请勿相信…广告`、`最新地址…`、`永久域名…`、加群/公众号、网址与域名尾巴、`[地址]` 标记；压缩多余空格；去掉尾部 `AI / HD / 枪版` 等生产标记；去掉全小写 8 位以上或无空格的拼音假英文名（`originalTitle`）。
- **线路与集数**：线路名命中 `请收藏 / 最新地址 / 广告 / 加群 / 公众号 / 看片 / APP / 网址` 或长度 >24 字 → 整条线路丢弃；集数名走同一套清洗，空名补「第 N 集」。
- **分类**：CMS 返回的分类表中成人/福利/写真/美女/主播/资讯/攻略/演员等条目直接剔除，不进入统一分类映射。
- **描述**：截断 `请勿相信 / 本站 / 最新地址 …` 之后的推广段，超过 420 字截断。
- **首页**：优先展示带海报的条目（≥6 条带图时过滤无图项），每源最多 12 部。

## 4. 直播列表解析

- **M3U / M3U8**：识别 `#EXTINF:...,属性 name="…" group-title="…" tvg-logo="…"`，下一行非 `#` 行为地址（可为相对地址，按列表 URL 补全）；`group-title` 为空归入「其他」。
- **TXT**：`分组名,#genre#` 行切换当前分组，其后 `频道名,地址` 逐行读取（按最后一个逗号切分，地址需以 http/https/rtmp/rtsp 开头）。
- **同名频道合并**：频道名先经 `canonicalChannelName` 规范化——去掉括号内容（`(720p)`、`（高清）`）、清晰度后缀（HD/FHD/超清/4K/1080P…）、连接符与空格，`CCTV-1综合` 归一为 `cctv1`。规范化后相同的频道合并成一条，`urls` 最多保留 6 条线路（首条为 `url`）。
- 合并去重键为「规范化频道名」，URL 级去重键为「小写频道名|URL」；分组取首次出现的分组。分组排序为：央视 → 卫视 → 4K/8K → 地方 → 电影 → 纪录 → 综合 → 新闻 → 体育 → 少儿/动漫 → 音乐，其余分组按名称排序。
- 含「测试」「备用」「福利」「关注公众号」「更新时间」等明显非频道名称的分组与条目会被过滤；`zonghe`/`general`/`undefined` 分别归一为「综合」「综合」「其他」。
- 直播聚合结果缓存 5 分钟内存 + 7 天磁盘（`cache/live_channels.json`）；磁盘缓存过期时先返回旧数据，再由单个后台任务刷新（单飞）；`GET /api/live?refresh=1` 强制重取。`/api/live` 的等待窗口 6 秒，慢列表不阻塞其它列表展示。
- **线路健康记忆（前端）**：播放器把每条 IPTV URL 的成功/失败写入 `localStorage('mj-live-health')`（最多 80 条）；下次点开频道时，近 24 小时内失败且未恢复的线路排到最后、成功过的排最前。

## 5. 健康状态与失败语义

| 状态 | 触发 | 界面表现 |
| --- | --- | --- |
| `ready` | 探测成功且耗时 ≤ 2800 ms | 绿点 + 毫秒数 |
| `slow` | 探测成功但耗时 > 2800 ms | 黄点 + 「较慢」 |
| `error` | 网络错误、HTTP 非 2xx、响应不是可解析的 CMS 内容 | 红点 + 失败原因，搜索时也会显示 |
| `down` | 预设点播源连续失败 2 次（熔断） | 「已熔断 · 自动切换」，首页与搜索跳过直到冷却结束 |
| `idle` | 尚未探测 | 灰点 |

所有远程请求都带独立的 context 超时（分类/首页 6–7 秒、详情与搜索 7–8 秒、直播列表 20 秒），单源失败不影响其它源；错误信息会裁剪到 140 字符后传给界面，避免把整段 HTML 错误页塞进状态条。`SourceStatus` 额外输出 `failures` 与 `lastOkAt`。

### 5.1 自动接管（`healDownSource`）

1. 某个 preset 点播源进入 `down` → `maybeHeal` 单飞触发（同 key 3 分钟内不重复）。
2. 候选顺序：先是配置里 `preset && cms && !enabled` 的备用源，其次是白名单中尚未安装的源。
3. 对每个候选执行同样的双片名探针（相关性 + 成人占比 + 详情直链/落地页）；第一个通过的即接管：故障源 `enabled=false`，备用源启用（已存在则启用，否则新增 preset 条目），写入「自动切换片源：A 失效，已由 B 接管」到 `preset.details` 并 `Reload`。
4. 全部候选都不通过 → 故障源冷却时间再延长 10 分钟，等待下次重试。
5. 同步流程运行期间不执行接管，避免互相覆盖。

## 6. 并发上限

`settings.concurrency` 控制同时进行的搜索请求数（默认 40，允许 4–96；Android 端相同）。单源超时由 `searchTimeoutMs` 决定（默认 7000 ms）。流式搜索只要某个源返回就立刻写出，不会等最慢的源：先是各源第 1 页（`phase: "fast"`），随后补 2–4 页深层结果（`phase: "more"`），命中精确片名后跳过深层翻页；结果按片名相关性（精确 / 前缀 / 包含 / 反向包含）再按来源覆盖数排序。界面的状态条把尚未返回的源实时标为「搜索中 / 超时未返回」。

## 人物头像与作品名（v1.0.8）

| 用途 | 来源 | 说明 |
| --- | --- | --- |
| 演员/导演头像（主） | 百度百科 `baike.baidu.com/api/openapi/BaikeLemmaCardApi` | 公开词条名片接口；仅当词条标题与姓名一致、且简介/摘要含影视职业词时采用；图片只接受 `*.bcebos.com` / `*.baidu.com`，在 CDN 上裁成 240×240（约 10–30 KB）。 |
| 人物头像（兜底） | 豆瓣 `movie.douban.com/j/subject_suggest` | 仅 `type=celebrity` 且标题精确匹配；图片经本地图片代理（需 `Referer: https://movie.douban.com/`）；接口/CDN 对 Go 客户端有反爬时由系统 `curl` 重放。豆瓣对高频请求会返回空数组，因此只作为兜底并缓存 2 天后重试。 |
| 人名 → 作品名 | 百度百科摘要 `abstract` 中 `《…》`；豆瓣 `www.douban.com/j/search_suggest` | 作品名再拿到片源站按标题搜索，只保留 `actors/director` 含该人的条目（或标题精确相等），因此不会把同名/无关条目算作该演员作品。 |

所有头像与外部元数据只做只读查询，请求带 2.5–3 秒超时，失败时不显示任何占位错误图；头像图片由本地图片缓存（`cache/images/`，最多 36 张）与浏览器缓存（7 天）承担，不额外常驻内存。

### 英文演员名（v1.0.8 修订）
- 逗号拆开的英文全名（如 `Alan,Sidney,Patrick,Rickman`）在 Go `splitPeople` 与前端 `parsePeopleNames` 中合并为单个姓名后再查询。
- 百度百科允许用英文名查中文词条：要求标题精确匹配，或词条的标题/简介/摘要正文包含该英文名（去掉空格标点后比较），并仍要求简介命中影视职业词；三段及以上英文名会用「首词+末词」简称再尝试一次。
- 豆瓣 `subject_suggest` 除中文标题外也匹配 `sub_title`（英文名），图片仍需 `Referer: https://movie.douban.com/` 经本地代理取得。

### v1.0.8 源扩充

| 类型 | 新增 | 状态 |
| --- | --- | --- |
| 影视（CMS） | 闪电资源 `sdzyapi.com`、无尽资源 `api.wujinapi.me`、最大资源 `api.zuidapi.com` | 候选池 29→32；启用上限 15→18、备份 3→5；当前网络同步时 3 个新源未过探测/审计，留待后续同步复测。 |
| 直播（M3U） | iptv-org 香港 / 台湾 / 澳门 / 中文（`languages/zho.m3u`）、fanmingming IPv6（`fanmingming/live`） | 列表 7→12，启用上限 5→10；同步后启用 9 个（澳门列表未过审计）。 |

### v1.0.8 源状态修订（2026-01-02 实测）
- 内置候选精简为 14 个（12 个唯一组）：非凡、红牛、虎牙、360zy.com / 360zyzz.com、金鹰、百度、光速、魔都、如意 cj.rytvapi.com / bycj.rytvapi.com、豪华、U酷、最大。实测启用 11 个（最大因搜索忽略关键词被剔除，仍留在候选中；360zyzz 与 bycj 作为同组备用）。
- 已删除的失效候选：极速、新浪、索尼、暴风、电影天堂、速播、量子、1080、樱花、快车、茅台、iKun、天涯、魔爪、闪电、无尽（403）、天空、卧龙/黑木耳/快车（返回网页或跳转页）、小猫咪/快看/极光/鱼乐/豆瓣/好资源/快手（超时或 502）、海外看/快帆/乐视（TLS 中断或 502）。
- 巡检策略：启用源无响应或搜索探测 >2 秒即替换/停用；替换候选必须通过同一套探测（搜索命中 + 成人占比 + 直链校验），慢源只接受快 300ms 以上者；没有可用替换时，失效源会被停用而不是留在列表里拖慢每次搜索。


### v1.0.9 源仓（2027-01-02 实测）

| 类型 | 变更 | 实测结果 |
| --- | --- | --- |
| 点播（删除） | U酷资源 `api.ukuapi88.com`、最大资源 `api.zuidapi.com` | U酷 Bad Gateway；最大资源忽略 `wd` 返回最新列表（`ignore` 判定）。两者已从桌面与 Android 候选清单移除。 |
| 点播（新增） | 暴风资源 `apibfzy.com` / `bfzy2.tv`（同组镜像）、优质资源 `api.yyzy-tv.vip/inc/apijson.php`、iQIYI资源 `www.iqiyizyapi.com` | 17 个候选 17 个健康；最终启用 13 个点播源 + 3 个备用（360zyzz、bycj.rytvapi、bfzy2）。 |
| 番剧专源（新增） | 魔都动漫 `caiji.moduapi.cc`（`anime:true`） | 动漫分类：国产/日韩/欧美/港台/动漫电影（里番分类由适配器屏蔽）；searchProbe「海贼王」7 条命中、直链可用；樱花 `m3u8.apiyhzy.com`（超时）与 NT动漫 `www.ntyou.com`（502）未纳入候选。 |
| 直播（删除） | 月辰 IPTV（0 可用）、iptv-org 澳门（6 可用）、Kimentanm IPTV（推广 44/122） | 不满足 ≥20 可用频道或推广占比 ≤15% 规则，已从候选移除。 |
| 直播（新增/改址） | itvlist 自动刷新、zbefine 综合、suxuang IPv4、BigBigGrandG 集合、Guovin 自动测速、epg.pw 大陆频道、iptv-org 娱乐/少儿/动漫/新闻、vamoschuck 茶客、xykt 国产直播、YanG 集合 | 全部改走 `cdn.jsdelivr.net/gh/<repo>@<branch>/...`；最终启用 12 个列表（708 个去重频道、44 个分组）。 |

- **分类探针**：番剧专源使用 `animeProbeQueries = {"海贼王","火影忍者"}`，其余仍用 `{"庆余年","甄嬛传"}`；`probeCandidate` 的两条搜索、直链校验与目录审计规则不变。
- **巡检/自动换源**：`pickAuditReplacementFor(wantAnime)` 与 `healDownSource` 仅在同类别候选中选择，且跳过已启用源占用的 host/group；番剧槽位不会旁落到综合源。
- **冷却复位**：`resetDownPreset()` 在所有点播源处于熔断窗口时复位，避免瞬时网络抖动导致 4 分钟空页。


### v2.0.0 源仓策略（2027-01-02 复测）

- **全部健康源默认启用**：`SyncPresets` 不再把同资源库镜像压成「备用」。当轮干跑：17 个候选（16 点播 + 1 番剧）→ 16 个健康 → **启用 15 个点播源 + 1 个番剧源 + 0 备用 + 12 个直播列表**。百度资源 `api.apibdzy.com` 本轮搜索探针超时被自动跳过（不计入启用），下次同步/巡检可再纳入。
- **同组镜像启用但只请求一次**：360（360zy.com + 360zyzz.com）、如意（cj.rytvapi.com + bycj.rytvapi.com）、暴风（bfzy2.tv + apibfzy.com）三组镜像全部默认启用；`dedupPresetGroups` 在每个查询（首页 / 搜索 / 统一浏览 / 分类预热）按组挑一个延迟最低的健康主机，主站熔断则自动换同组另一台，所以源列表更全但并发请求从 16 降到 10 个目标。
- **直播选路**：12 个直播列表、1799 个去重频道（90 个分组）来自本地缓存；点击频道时前端并发探测该频道 1–6 条线路的 m3u8，最快可用线路直接起播；死链较多的频道（IPTV 公共列表常态）不再长时间转圈，全挂时 ~3 秒内提示换台。
- **巡检/换源**：允许同组异主机镜像接管失效源；若同组仍有健康启用源，仅停用失效源即可。
