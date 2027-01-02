package com.mujian.app;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.regex.Pattern;

/**
 * Scores related titles for a detail page: shared cast &gt; shared director &gt;
 * franchise/series &gt; same specific genre (+year/region). Unrelated rows —
 * including same-source filler and recap/commentary uploads — are dropped
 * instead of padding the shelf. Mirrors the desktop implementation so all
 * clients recommend the same titles with the same short reason label.
 */
public class Related {
    private static final int MIN_SCORE = 18;
    private static final Pattern BRACKETS = Pattern.compile("[（(\\[【][^）)\\]】]*[）)\\]】]");
    private static final Pattern SPLIT_PEOPLE = Pattern.compile("[/,，、;；|\\n\\r]+");
    private static final Pattern SPLIT_TYPES = Pattern.compile("[/,，、;；|\\s]+");
    private static final Set<String> BROAD = new HashSet<>(Arrays.asList(
            "电影", "电视剧", "动漫", "综艺", "纪录片", "短剧", "动画", "剧集", "连续剧",
            "国产剧", "港剧", "台剧", "日剧", "韩剧", "美剧", "英剧", "泰剧", "欧美剧",
            "海外剧", "微电影", "movie", "tv", "anime", "variety", "documentary"));
    private static final String[] SUFFIXES = {
            "普通话版", "国语版", "粤语版", "原声版", "中文字幕", "国语", "粤语", "原声",
            "中字", "高清", "超清", "蓝光", "hd", "bd", "tc"};

    public static JSONArray rank(JSONObject d, JSONArray pool, int limit) {
        JSONArray out = new JSONArray();
        if (d == null || pool == null) return out;
        if (limit <= 0) limit = 12;
        String title = JsonUtil.str(d, "title").trim();
        if (title.isEmpty()) return out;
        String selfCanon = canon(title);
        List<String> dActors = people(JsonUtil.str(d, "actors"));
        List<String> dDirs = people(JsonUtil.str(d, "director"));
        String dCore = core(title);
        String dSeries = seriesKey(title);
        Set<String> dTypes = types(JsonUtil.str(d, "type"));
        String dYear = JsonUtil.str(d, "year").trim();
        String dArea = JsonUtil.str(d, "area").trim();
        String dLang = JsonUtil.str(d, "lang").trim();

        Map<String, JSONObject> bestItem = new HashMap<>();
        Map<String, Integer> bestScore = new HashMap<>();
        Map<String, String> bestReason = new HashMap<>();
        Map<String, Integer> bestPoster = new HashMap<>();

        for (int i = 0; i < pool.length(); i++) {
            JSONObject it = pool.optJSONObject(i);
            if (it == null) continue;
            String t = JsonUtil.str(it, "title").trim();
            if (t.isEmpty() || isCommentary(t)) continue;
            String cn = canon(t);
            if (cn.isEmpty() || cn.equals(selfCanon)) continue;

            int score = 0;
            List<String> reasons = new ArrayList<>();

            // Cast: the strongest signal.
            String firstActor = null;
            int actorHits = 0;
            for (String a : people(JsonUtil.str(it, "actors"))) {
                String ak = CastResolver.norm(a);
                for (String da : dActors) {
                    if (!ak.isEmpty() && ak.equals(CastResolver.norm(da))) {
                        actorHits++;
                        if (firstActor == null) firstActor = a;
                        break;
                    }
                }
            }
            if (actorHits > 0) {
                score += Math.min(58, 42 + (actorHits - 1) * 8);
                reasons.add("同主演 · " + firstActor);
            }
            // Director.
            String firstDir = null;
            for (String x : people(JsonUtil.str(it, "director"))) {
                String xk = CastResolver.norm(x);
                for (String dd : dDirs) {
                    if (!xk.isEmpty() && xk.equals(CastResolver.norm(dd))) { firstDir = x; break; }
                }
                if (firstDir != null) break;
            }
            if (firstDir != null) {
                score += 30;
                reasons.add("同导演 · " + firstDir);
            }
            // Franchise / similar main title.
            String cSeries = seriesKey(t);
            String cCore = core(t);
            if (!dSeries.isEmpty() && dSeries.equals(cSeries)) {
                score += 36;
                reasons.add("同系列");
            } else if (dCore.length() >= 4 && cCore.length() >= 4 && (dCore.contains(cCore) || cCore.contains(dCore))) {
                score += 18;
                reasons.add("题材相近");
            }
            // Genre: only a specific shared genre is a signal; broad buckets alone are not.
            boolean sharedBroad = false;
            String sharedExtra = "";
            for (String ty : types(JsonUtil.str(it, "type"))) {
                if (!dTypes.contains(ty)) continue;
                if (BROAD.contains(ty)) sharedBroad = true;
                else if (sharedExtra.isEmpty()) sharedExtra = ty;
            }
            if (!sharedExtra.isEmpty()) {
                score += 12;
                if (sharedBroad) score += 2;
                reasons.add("同题材 · " + sharedExtra);
            } else if (sharedBroad) {
                score += 2;
            }
            if (!dYear.isEmpty() && dYear.equals(JsonUtil.str(it, "year").trim())) score += 8;
            if (!dArea.isEmpty() && dArea.equals(JsonUtil.str(it, "area").trim())) score += 4;
            if (!dLang.isEmpty() && dLang.equals(JsonUtil.str(it, "lang").trim())) score += 2;
            if (score < MIN_SCORE) continue;

            String reason = reasons.isEmpty() ? "相关" : reasons.get(0);
            if (reasons.size() > 1 && !reason.startsWith("同主演") && !reason.startsWith("同导演")) {
                reason = reason + " · " + reasons.get(1);
            }
            if (reason.codePointCount(0, reason.length()) > 18) {
                reason = reason.substring(0, reason.offsetByCodePoints(0, 16)) + "…";
            }

            int pr = posterRank(it);
            JSONObject prev = bestItem.get(cn);
            if (prev == null
                    || score > bestScore.get(cn)
                    || (score == bestScore.get(cn) && pr > bestPoster.get(cn))) {
                bestItem.put(cn, it);
                bestScore.put(cn, score);
                bestReason.put(cn, reason);
                bestPoster.put(cn, pr);
            }
        }

        List<JSONObject> picked = new ArrayList<>(bestItem.values());
        Collections.sort(picked, new Comparator<JSONObject>() {
            @Override
            public int compare(JSONObject a, JSONObject b) {
                String ca = canon(JsonUtil.str(a, "title"));
                String cb = canon(JsonUtil.str(b, "title"));
                int sa = bestScore.containsKey(ca) ? bestScore.get(ca) : 0;
                int sb = bestScore.containsKey(cb) ? bestScore.get(cb) : 0;
                if (sa != sb) return Integer.compare(sb, sa);
                int ya = parseInt(JsonUtil.str(a, "year"));
                int yb = parseInt(JsonUtil.str(b, "year"));
                if (ya != yb) return Integer.compare(yb, ya);
                int pa = posterRank(a);
                int pb = posterRank(b);
                if (pa != pb) return Integer.compare(pb, pa);
                return JsonUtil.str(a, "title").compareTo(JsonUtil.str(b, "title"));
            }
        });

        for (int i = 0; i < picked.size() && i < limit; i++) {
            JSONObject it = picked.get(i);
            String cn = canon(JsonUtil.str(it, "title"));
            try {
                JSONObject row = new JSONObject();
                row.put("item", it);
                row.put("reason", bestReason.containsKey(cn) ? bestReason.get(cn) : "相关");
                row.put("score", bestScore.containsKey(cn) ? bestScore.get(cn) : 0);
                out.put(row);
            } catch (Exception ignored) {}
        }
        return out;
    }

    private static int parseInt(String s) {
        try {
            String d = s.replaceAll("[^0-9]", "");
            if (d.isEmpty()) return 0;
            return Integer.parseInt(d.length() > 4 ? d.substring(0, 4) : d);
        } catch (Exception e) {
            return 0;
        }
    }

    private static int posterRank(JSONObject it) {
        String p = JsonUtil.str(it, "poster").trim().toLowerCase(Locale.ROOT);
        return p.isEmpty() || p.startsWith("data:") ? 0 : 1;
    }

    private static boolean isCommentary(String title) {
        String t = title.toLowerCase(Locale.ROOT);
        return t.contains("电影解说") || t.contains("影视解说") || t.contains("电视剧解说")
                || t.contains("剧情解说") || t.contains("解说") || t.contains("影评");
    }

    private static List<String> people(String raw) {
        List<String> out = new ArrayList<>();
        if (raw == null || raw.trim().isEmpty()) return out;
        String cleaned = BRACKETS.matcher(raw).replaceAll(" ");
        for (String part : SPLIT_PEOPLE.split(cleaned)) {
            String n = part.trim();
            if (n.codePointCount(0, n.length()) < 2) continue;
            if (!out.contains(n)) out.add(n);
        }
        return out;
    }

    private static Set<String> types(String raw) {
        Set<String> out = new HashSet<>();
        if (raw == null) return out;
        for (String part : SPLIT_TYPES.split(raw)) {
            String t = part.trim().toLowerCase(Locale.ROOT);
            if (!t.isEmpty()) out.add(t);
        }
        return out;
    }

    static String core(String title) {
        String t = title == null ? "" : title.trim();
        int cut = t.length();
        for (char c : new char[]{':', '：', '·', '—', '(', '（', '[', '【', '_'}) {
            int i = t.indexOf(c);
            if (i > 0 && i < cut) cut = i;
        }
        return t.substring(0, cut).trim();
    }

    static String seriesKey(String title) {
        String c = core(title);
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < c.length(); ) {
            int cp = c.codePointAt(i);
            i += Character.charCount(cp);
            if (Character.isLetterOrDigit(cp)) b.appendCodePoint(Character.toLowerCase(cp));
        }
        StringBuilder r = new StringBuilder(b);
        while (r.length() > 0) {
            int end = r.length();
            int cp = r.codePointBefore(end);
            boolean strip = false;
            if (Character.isDigit(cp)) strip = true;
            else if (r.codePointCount(0, end) > 3) {
                char ch = (char) cp;
                if ("季部集篇章下上第".indexOf(ch) >= 0) strip = true;
                else if ("一二三四五六七八九十".indexOf(ch) >= 0 && r.codePointCount(0, end) >= 2) {
                    int prev = r.codePointBefore(end - Character.charCount(cp));
                    if (prev == '第' || prev == '之') strip = true;
                }
            }
            if (!strip) break;
            r.setLength(end - Character.charCount(cp));
        }
        return r.toString();
    }

    static String canon(String title) {
        String t = BRACKETS.matcher(title == null ? "" : title).replaceAll("");
        String base = CastResolver.norm(t);
        boolean changed = true;
        while (changed) {
            changed = false;
            for (String suf : SUFFIXES) {
                if (base.endsWith(suf) && base.codePointCount(0, base.length()) > suf.codePointCount(0, suf.length()) + 1) {
                    base = base.substring(0, base.length() - suf.length());
                    changed = true;
                }
            }
        }
        return base.isEmpty() ? CastResolver.norm(title == null ? "" : title) : base;
    }
}
