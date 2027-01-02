package com.mujian.app;

import java.util.regex.Pattern;

/**
 * Content hygiene for catalogue items (Java mirror of the Go package-level
 * filter). Adult listings, marketing reels and promo noise are dropped before
 * they reach any screen.
 */
final class ContentFilter {
    private ContentFilter() {}

    private static final Pattern ADULT = Pattern.compile(
            "(?i)人妻|少妇|熟女|偷拍|自拍流出|流出无码|国产自拍|无码|有码|女优|巨乳|爆乳|美乳|嫩模|乱伦|迷奸|强奸|做爱|口交|肛交|" +
            "群交|换妻|约炮|裸聊|艳照|三级片|伦理片|情色|成人片|成人电影|足交|丝袜诱惑|蜜臀|肥臀|大奶|骚妇|淫妻|淫乱|妓女|" +
            "嫖娼|春药|迷药|母子乱伦|父女乱伦|继母|继女|福利姬|裸体|裸照|偷情|高潮|呻吟|性爱|性奴|调教|SM调教|幼女|未成年|" +
            "萝莉潮|嫩穴|AV女优|无码AV|成人动漫|里番|H漫|工口|NTR|" +
            // Expanded: the explicit vocabulary scraped catalogues actually publish.
            "淫|骚|馒头逼|嫩逼|逼逼|奶子|爆操|狂操|抽插|后入|颜射|口爆|内射|自慰|轮奸|群P|吃精|吞精|肉棒|鸡巴|母狗|" +
            "一夜情|炮友|援交|包养|乳交|胸推|推油|蜜穴|潮吹|射精|精液|露点|露奶|走光|不雅|探花|网红流出|外围女|白虎|" +
            "裸舞|裸替|肉欲|情欲|欲火|强暴|性侵|猥亵|恋童|爱豆传媒|麻豆|天美传媒|蜜桃传媒|星空传媒|精东|糖心|杏吧|" +
            "海角|草榴|onlyfans|porn|xxx|pornhub|xvideos|xnxx|redtube|javbus|javlibrary|fc2ppv|fc2-ppv|" +
            "无码流出|流出无码|麻豆传媒|蜜桃影像|糖心vlog|海角社区|草榴社区|国产精品|精品国产|午夜福利|福利视频|成人视频|成人影院|色情");
    private static final Pattern ADULT_TYPE = Pattern.compile(
            "(?i)(伦理|福利|写真|情色|色情|成人|午夜|偷拍|自拍|无码|有码|三级片|三级|探花|网红|主播|外围|传媒|爱豆|麻豆|" +
            "天美|蜜桃|星空|糖心|杏吧|海角|流出|不雅|女优|AV|SM|调教|人妻|少妇|熟女|萝莉|女同|男同|同性|擦边|辣妹|女神|" +
            "美女|模特|直播回放|cosplay|cos|理论片|理论|禁片|限制级|R-18|R18|情欲|肉欲|jav)");
    private static final Pattern AD_JUNK = Pattern.compile("(?i)" +
            "请勿相信[^。！!\\n]{0,24}广告[。！!]?|请收藏[^。！!\\n]{0,20}[。！!]?|" +
            "本站[^。！!\\n]{0,18}(?:免费|播放|首发|官方)[^。！!\\n]{0,10}|" +
            "最新(?:地址|网址|域名|发布页)[:：]?\\s*\\S*|永久(?:地址|域名|可用域名)[:：]?\\s*\\S*|" +
            "(?:加|进)?(?:QQ|qq|微信|VX|vx|TG|tg)(?:群|交流群|公众号)[:：]?\\s*[A-Za-z0-9_-]*|" +
            "(?:公众号|微信号?|QQ群?)[:：]\\s*[A-Za-z0-9_-]+|https?://\\S+|www\\.[A-Za-z0-9.-]+\\S*|" +
            "[A-Za-z0-9-]+\\.(?:com|net|cc|tv|xyz|top|vip|icu|la)(?:/\\S*)?|" +
            "[【\\[][^】\\]]{0,10}(?:地址|网址|域名|广告|推广)[^】\\]]{0,10}[】\\]]");
    private static final Pattern TAIL_TAG = Pattern.compile("\\s+(?:AI|AI生成|HD国语|HD中字|HD|TC|TS|抢先版|枪版)$");
    private static final Pattern LATIN = Pattern.compile("^[A-Za-z0-9]+$");
    private static final Pattern JUNK_LINE = Pattern.compile("(?i)请收藏|最新地址|永久地址|发布页|广告|加群|公众号|微信|QQ群|福利|看片|APP|下载|官网|HTTPS?://|WWW\\.");
    private static final Pattern ADULT_CATEGORY = Pattern.compile("(伦理|理论片?|禁片|限制级|福利|写真|情色|色情|自拍|无码|有码|三级片?|成人|午夜|偷拍|美女|网红|主播|资讯|攻略|专题|演员|明星|预告|花絮|女优|探花|里番|工口|情欲|肉欲|约炮|裸)", Pattern.CASE_INSENSITIVE);
    private static final Pattern ADULT_LIVE = Pattern.compile("(?i)" +
            "成人|倫理|伦理|情色|色情|18禁|18\\+|午夜|写真|自拍|偷拍|裸聊|裸舞|约炮|三级片|三级|毛片|黄片|无码|有码|理论片|" +
            "女优|探花|里番|工口|情欲|肉欲|禁片|黑料|吃瓜|网曝|外围|楼凤|风俗|热舞|秀场|福利姬|性奴|调教|onlyfans|porn|xxx|" +
            "福利影院|午夜影院|午夜剧场|禁播|密挑|泄密|网红流出|美女主播|女主播|福利视频|福利频道|成人台|av女优|ya片|情色片|a片|黄播|福利");
    private static final Pattern JUNK_LIVE = Pattern.compile("(?i)关注.*公众号|码点|干货|推广|广告|福利|加群|代理|招商|春晚|更新时间|测试频道|测试|扫码|二维码|微信|QQ群|加Y|频道测试|占位");
    private static final String[] SPAM = {"请勿相信", "最新地址", "永久地址", "发布页", "测试频道", "本站", "广告合作", "招聘", "声明：",
            "免费看片", "看片神器", "下载APP", "下载app", "漫剧", "动态漫画"};

    static String clean(String s) {
        if (s == null || s.isEmpty()) return "";
        String t = s.replace('\u3000', ' ');
        t = AD_JUNK.matcher(t).replaceAll(" ");
        t = t.replaceAll("\\s+", " ").trim();
        t = TAIL_TAG.matcher(t).replaceAll("").trim();
        return t;
    }

    static String cleanDesc(String s) {
        if (s == null || s.isEmpty()) return "";
        String out = clean(s);
        String[] marks = {"请勿相信", "本站", "最新地址", "永久地址", "更多高清", "免费观看请", "手机用户请"};
        for (String m : marks) {
            int i = out.indexOf(m);
            if (i > 24) { out = out.substring(0, i).trim(); break; }
        }
        if (out.length() > 420) out = out.substring(0, 420).trim() + "…";
        return out;
    }

    static boolean isAdult(String title, String type, String remarks, String actors, String director) {
        if (ADULT.matcher(nz(title)).find() || ADULT.matcher(nz(remarks)).find()) return true;
        if (!nz(type).isEmpty() && ADULT_TYPE.matcher(nz(type)).find()) return true;
        return ADULT.matcher(nz(actors)).find() || ADULT.matcher(nz(director)).find();
    }

    /** Type/category labels that belong to adult or soft-porn sections. */
    static boolean isAdultType(String type) {
        String t = nz(type).trim();
        if (t.isEmpty()) return false;
        return ADULT_TYPE.matcher(t).find() || ADULT_CATEGORY.matcher(t).find() || ADULT.matcher(t).find();
    }

    static boolean isAdultLive(String name, String group) {
        String s = nz(name) + "\u0000" + nz(group);
        return ADULT_LIVE.matcher(s).find() || ADULT.matcher(s).find();
    }

    static boolean isJunkLive(String name, String group) {
        String s = nz(name) + "\u0000" + nz(group);
        return JUNK_LIVE.matcher(s).find();
    }

    /** Raw (uncleaned) fields carry promo noise such as mirror URLs or invite groups. */
    static boolean hasAdRaw(String title, String remarks, String desc) {
        String blob = nz(title) + " " + nz(remarks) + " " + nz(desc);
        if (AD_JUNK.matcher(blob).find()) return true;
        for (String kw : new String[]{"请勿相信", "最新地址", "永久地址", "发布页", "免费看片", "看片神器", "加群", "公众号", "QQ群", "扫码", "下载APP"}) {
            if (blob.contains(kw)) return true;
        }
        return false;
    }

    static boolean isSpam(String title) {
        String t = nz(title).trim();
        if (t.isEmpty()) return true;
        for (String kw : SPAM) if (t.contains(kw)) return true;
        return false;
    }

    /** Short-form micro-dramas (“短剧/爽文/漫剧”) and marketing reels are not real film or TV. */
    static boolean isJunkType(String type) {
        String t = nz(type);
        return t.contains("漫剧") || t.contains("动态漫画") || t.contains("短剧") || t.contains("爽文")
                || t.contains("微短剧") || t.contains("小剧场");
    }

    /** Promo-labelled play-line names ("请收藏本站", "最新地址" …). */
    static boolean isJunkLine(String s) {
        String t = nz(s).trim();
        if (t.isEmpty()) return false;
        if (t.codePointCount(0, t.length()) > 24) return true;
        return JUNK_LINE.matcher(t).find();
    }

    /** Narrow adult check used for source auditing: excludes only non-content labels
     *  such as 预告/资讯/演员/明星 while keeping every adult or erotic category. */
    static boolean isExplicitAdultCategory(String s) {
        String t = nz(s).trim();
        if (t.isEmpty()) return false;
        return ADULT_TYPE.matcher(t).find() || ADULT.matcher(t).find();
    }

    static boolean isAdultCategory(String s) {
        String t = nz(s).trim();
        if (t.isEmpty()) return true;
        return ADULT_TYPE.matcher(t).find() || ADULT.matcher(t).find() || ADULT_CATEGORY.matcher(t).find();
    }

    static String cleanEpisode(String s, int index) {
        String out = clean(s);
        if (out.isEmpty()) out = "第" + (index + 1) + "集";
        if (out.codePointCount(0, out.length()) > 40) out = out.substring(0, out.offsetByCodePoints(0, 40));
        return out;
    }

    /** All-lowercase 8+ char strings or very long run-on strings are romanisations. */
    static boolean isPinyin(String s) {
        if (s == null || !LATIN.matcher(s).matches()) return false;
        return (s.length() >= 8 && s.equals(s.toLowerCase())) || s.length() >= 18;
    }

    private static String nz(String s) { return s == null ? "" : s; }
}
