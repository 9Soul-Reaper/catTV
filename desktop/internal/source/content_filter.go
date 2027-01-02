package source

import (
	"regexp"
	"strings"
)

// Content hygiene shared by every CMS adapter: public catalogues on the
// internet are full of adult listings, gambling promos and watermark junk in
// titles/remarks/descriptions. We drop adult entries outright and strip ad
// noise from everything we show, so the grid stays safe for a living room.

var adultRe = regexp.MustCompile(`(?i)` + strings.Join([]string{
	`人妻`, `少妇`, `熟女`, `偷拍`, `自拍流出`, `流出无码`, `国产自拍`, `无码`, `有码`,
	`女优`, `巨乳`, `爆乳`, `美乳`, `嫩模`, `乱伦`, `迷奸`, `强奸`, `做爱`, `口交`, `肛交`,
	`群交`, `换妻`, `约炮`, `裸聊`, `艳照`, `三级片`, `伦理片`, `情色`, `成人片`, `成人电影`,
	`足交`, `丝袜诱惑`, `蜜臀`, `肥臀`, `大奶`, `骚妇`, `淫妻`, `淫乱`, `妓女`, `嫖娼`,
	`春药`, `迷药`, `母子乱伦`, `父女乱伦`, `继母`, `继女`, `福利姬`, `裸体`, `裸照`, `偷情`,
	`高潮`, `呻吟`, `性爱`, `性奴`, `调教`, `SM调教`, `幼女`, `未成年`, `萝莉潮`, `嫩穴`,
	`AV女优`, `无码AV`, `成人动漫`, `里番`, `H漫`, `工口`, `NTR`,
	// Expanded: the explicit vocabulary scraped catalogues actually publish.
	`淫`, `骚`, `馒头逼`, `嫩逼`, `逼逼`, `奶子`, `爆操`, `狂操`, `抽插`, `后入`, `颜射`,
	`口爆`, `内射`, `自慰`, `轮奸`, `群P`, `吃精`, `吞精`, `肉棒`, `鸡巴`, `母狗`, `一夜情`,
	`炮友`, `援交`, `包养`, `乳交`, `胸推`, `推油`, `蜜穴`, `潮吹`, `喷水`, `射精`, `精液`,
	`露点`, `露奶`, `走光`, `不雅`, `探花`, `网红流出`, `外围女`, `白虎`, `裸舞`, `裸替`,
	`肉欲`, `情欲`, `欲火`, `强暴`, `性侵`, `猥亵`, `恋童`,
	`爱豆传媒`, `麻豆`, `天美传媒`, `蜜桃传媒`, `星空传媒`, `精东`, `糖心`, `杏吧`, `海角`,
	`草榴`, `onlyfans`, `porn`, `xxx`,
	`pornhub`, `xvideos`, `xnxx`, `redtube`, `javbus`, `javlibrary`, `fc2ppv`, `fc2-ppv`,
	`无码流出`, `流出无码`, `麻豆传媒`, `蜜桃影像`, `糖心vlog`, `海角社区`, `草榴社区`,
	`国产精品`, `精品国产`, `午夜福利`, `福利视频`, `成人视频`, `成人影院`, `色情`,
}, "|"))

var adultTypeRe = regexp.MustCompile(`(` + strings.Join([]string{
	`伦理`, `福利`, `写真`, `情色`, `色情`, `成人`, `午夜`, `偷拍`, `自拍`, `无码`, `有码`,
	`三级片`, `三级`, `探花`, `网红`, `主播`, `外围`, `传媒`, `爱豆`, `麻豆`, `天美`, `蜜桃`,
	`星空`, `糖心`, `杏吧`, `海角`, `流出`, `不雅`, `女优`, `AV`, `SM`, `调教`, `人妻`,
	`少妇`, `熟女`, `萝莉`, `女同`, `男同`, `同性`, `擦边`, `辣妹`, `女神`, `美女`, `模特`,
	`直播回放`, `cosplay`, `cos`, `理论片`, `理论`, `禁片`, `限制级`, `R-18`, `R18`, `情欲`, `肉欲`, `jav`,
}, "|") + `)`)

// adJunkRe matches the promotional noise that CMS sites inject into titles,
// remarks and summaries: URLs, invite groups, mirror domains and so on.
var adJunkRe = regexp.MustCompile(`(?i)` + strings.Join([]string{
	`请勿相信[^。！!\n]{0,24}广告[。！!]?`,
	`请收藏[^。！!\n]{0,20}[。！!]?`,
	`本站[^。！!\n]{0,18}(?:免费|播放|首发|官方)[^。！!\n]{0,10}`,
	`最新(?:地址|网址|域名|发布页)[:：]?\s*\S*`,
	`永久(?:地址|域名|可用域名)[:：]?\s*\S*`,
	`(?:加|进)?(?:QQ|qq|微信|VX|vx|TG|tg)(?:群|交流群|公众号)[:：]?\s*[A-Za-z0-9_-]*`,
	`(?:公众号|微信号?|QQ群?)[:：]\s*[A-Za-z0-9_-]+`,
	`https?://\S+`,
	`www\.[A-Za-z0-9.-]+\S*`,
	`[A-Za-z0-9-]+\.(?:com|net|cc|tv|xyz|top|vip|icu|la)(?:/\S*)?`,
	`[【\[][^】\]]{0,10}(?:地址|网址|域名|广告|推广)[^】\]]{0,10}[】\]]`,
}, "|"))

// tailTagRe drops trailing production marks some CMS sites append to titles
// such as "  AI" or "  HD" (kept only when they are a real edition name).
var tailTagRe = regexp.MustCompile(`\s+(?:AI|AI生成|HD国语|HD中字|HD|TC|TS|抢先版|枪版)$`)

// CleanText removes promo junk and collapses whitespace.
func CleanText(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\u3000", " ")
	s = adJunkRe.ReplaceAllString(s, " ")
	s = strings.Join(strings.Fields(s), " ")
	s = tailTagRe.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// CleanDescription trims promo paragraphs from long synopses.
func CleanDescription(s string) string {
	if s == "" {
		return ""
	}
	out := CleanText(s)
	// Cut from the first obvious promo sentence onward.
	for _, mark := range []string{"请勿相信", "本站", "最新地址", "永久地址", "更多高清", "免费观看请", "手机用户请"} {
		if i := strings.Index(out, mark); i > 24 {
			out = strings.TrimSpace(out[:i])
			break
		}
	}
	if len([]rune(out)) > 420 {
		r := []rune(out)
		out = strings.TrimSpace(string(r[:420])) + "…"
	}
	return out
}

// IsAdultContent reports whether the metadata clearly belongs to adult fare.
func IsAdultContent(title, typ, remarks, actors, dir string) bool {
	if adultRe.MatchString(title) || adultRe.MatchString(remarks) {
		return true
	}
	if typ != "" && adultTypeRe.MatchString(typ) {
		return true
	}
	if adultRe.MatchString(actors) || adultRe.MatchString(dir) {
		return true
	}
	return false
}

// IsSpamItem catches non-video junk: site notices, test rows, bare URLs.
func IsSpamItem(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return true
	}
	for _, kw := range []string{"请勿相信", "最新地址", "永久地址", "发布页", "测试频道", "本站", "广告合作", "招聘", "声明：", "免费看片", "看片神器", "下载APP", "下载app", "漫剧", "动态漫画", "进群", "加群"} {
		if strings.Contains(t, kw) {
			return true
		}
	}
	return false
}

// IsJunkType reports whether a category label describes short-form vertical
// micro-dramas / marketing reels rather than proper film or TV. Catalogue
// sites are flooded with AI-generated "爽文短剧", which drown out real shows
// in search results, so they are dropped before reaching any screen.
func IsJunkType(typ string) bool {
	for _, k := range []string{"漫剧", "动态漫画", "短剧", "爽文", "微短剧", "小剧场"} {
		if strings.Contains(typ, k) {
			return true
		}
	}
	return false
}

// junkLineRe matches promo noise CMS sites use as play-line labels
// ("请收藏本站", "最新地址", "福利线路" …).
var junkLineRe = regexp.MustCompile(`(?i)请收藏|最新地址|永久地址|发布页|广告|加群|公众号|微信|QQ群|福利|看片|APP|下载|官网|HTTPS?://|WWW\.`)

// IsJunkLineName reports whether a play-line label is advertising junk.
func IsJunkLineName(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	if len([]rune(s)) > 24 {
		return true // real labels are short (“非凡云”、“线路1”); long ones are promo sentences
	}
	return junkLineRe.MatchString(s)
}

// IsExplicitAdultCategory is the narrow form used for source auditing and for
// remembering a source's adult category ids: it excludes merely non-content
// labels such as 预告/花絮/资讯/解说 while keeping every adult/erotic one.
func IsExplicitAdultCategory(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	return adultTypeRe.MatchString(t) || adultRe.MatchString(t)
}

// IsAdultCategoryName reports whether a CMS class label belongs to adult or
// junk categories that should never appear in navigation.
func IsAdultCategoryName(s string) bool {
	if strings.TrimSpace(s) == "" {
		return true
	}
	if adultTypeRe.MatchString(s) || adultRe.MatchString(s) {
		return true
	}
	for _, k := range []string{"福利", "写真", "美女", "网红", "主播", "直播回放", "解说", "资讯", "攻略", "专题", "演员", "明星", "预告", "花絮"} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

// adultLiveRe matches IPTV channel names / groups that are adult or erotic.
// It is applied to both the channel name and its group label.
var adultLiveRe = regexp.MustCompile(`(?i)` + strings.Join([]string{
	`成人`, `倫理`, `伦理`, `情色`, `色情`, `18禁`, `18\+`, `午夜`, `写真`, `自拍`, `偷拍`,
	`裸聊`, `裸舞`, `约炮`, `三级片`, `三级`, `毛片`, `黄片`, `无码`, `有码`, `理论片`,
	`女优`, `探花`, `里番`, `工口`, `情欲`, `肉欲`, `禁片`, `黑料`, `吃瓜`, `网曝`, `外围`,
	`楼凤`, `风俗`, `热舞`, `秀场`, `福利姬`, `性奴`, `调教`, `onlyfans`, `porn`, `xxx`,
	`福利影院`, `午夜影院`, `午夜剧场`, `禁播`, `密挑`, `泄密`, `网红流出`, `美女主播`,
	`女主播`, `福利视频`, `福利频道`, `成人台`, `av女优`, `ya片`, `情色片`, `a片`, `黄播`,
}, "|"))

// junkLiveRe matches promotional / spam IPTV groups and channels.
var junkLiveRe = regexp.MustCompile(`(?i)关注.*公众号|码点|干货|推广|广告|福利|加群|代理|招商|春晚|更新时间|测试频道|测试|扫码|二维码|微信|QQ群|加Y|频道测试|占位`)

// IsAdultLiveChannel reports whether an IPTV channel (by name or group) is adult.
func IsAdultLiveChannel(name, group string) bool {
	s := name + "\x00" + group
	return adultLiveRe.MatchString(s) || adultRe.MatchString(s)
}

// IsJunkLiveChannel reports whether an IPTV group/channel is promotional noise.
func IsJunkLiveChannel(name, group string) bool {
	s := name + "\x00" + group
	return junkLiveRe.MatchString(s)
}

// CleanEpisodeName strips ads from an episode label and keeps a sensible
// fallback when the result is empty.
func CleanEpisodeName(s string, index int) string {
	out := CleanText(s)
	if out == "" {
		return "第" + itoaSimple(index+1) + "集"
	}
	if len([]rune(out)) > 40 {
		out = string([]rune(out)[:40])
	}
	return out
}

var latinOnlyRe = regexp.MustCompile(`^[A-Za-z0-9]+$`)

// looksLikePinyin catches romanisations some catalogues put in the "en name"
// field (e.g. "baodaoximile", "kaixinchuichuiStorygaotadengshen"). They are
// noise for a Chinese UI, so blank them out. Real alternate titles such as
// "The Matrix" keep their spaces and survive.
func looksLikePinyin(s string) bool {
	if !latinOnlyRe.MatchString(s) {
		return false
	}
	// All-lowercase strings of 8+ chars ("baodaoximile") or very long run-on
	// strings ("kaixinchuichuiStorygaotadengshen") are romanisations.
	return (len(s) >= 8 && s == strings.ToLower(s)) || len(s) >= 18
}
