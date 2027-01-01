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
            "海角|草榴|onlyfans|porn|xxx");
    private static final Pattern ADULT_TYPE = Pattern.compile(
            "(?i)(伦理|福利|写真|情色|色情|成人|午夜|偷拍|自拍|无码|有码|三级片|三级|探花|网红|主播|外围|传媒|爱豆|麻豆|" +
            "天美|蜜桃|星空|糖心|杏吧|海角|流出|不雅|女优|AV|SM|调教|人妻|少妇|熟女|萝莉|女同|男同|同性|擦边|辣妹|女神|" +
            "美女|模特|直播回放|cosplay|cos)");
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
    private static final Pattern ADULT_CATEGORY = Pattern.compile("(伦理|福利|写真|情色|自拍|无码|有码|三级片|色情|成人|午夜|偷拍|美女|网红|主播|资讯|攻略|专题|演员|明星|预告|花絮)", Pattern.CASE_INSENSITIVE);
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
