package com.mujian.app;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import java.util.zip.Inflater;

/**
 * Keyless iQiyi danmaku provider: public search, album episode list and
 * 300-second zlib-compressed bullet segments. Mirrors desktop/internal/danmaku/iqiyi.go
 * so Android shows the same 弹幕源 choices as the desktop build.
 */
final class IqiyiDanmaku {
    private static final String REF = "https://www.iqiyi.com/";
    private static final Pattern EP_SUFFIX = Pattern.compile("(?i)(第\\s*[0-9一二两三四五六七八九十百]+\\s*[集话話期季部]|s\\d{1,2}e\\d{1,2}|s\\d{1,2}|season\\s*\\d+)");
    private static final Pattern EP_NUM = Pattern.compile("第\\s*(\\d{1,4})\\s*[集话期]");
    private static final Pattern SEASON = Pattern.compile("(?i)(?:第\\s*([0-9一二两三四五六七八九十]{1,3})\\s*季|season\\s*([0-9]{1,2}))");
    private static final Pattern BRACKETS = Pattern.compile("[\\[\\(【（][^\\]\\)】）]*[\\]\\)】）]");
    private static final Pattern BULLET = Pattern.compile("(?s)<bulletInfo>(.*?)</bulletInfo>");
    private static final Pattern P_CONTENT = Pattern.compile("(?s)<content>(.*?)</content>");
    private static final Pattern P_SHOWTIME = Pattern.compile("<showTime>(.*?)</showTime>");
    private static final Pattern P_COLOR = Pattern.compile("<color>(.*?)</color>");
    private static final Pattern P_POSITION = Pattern.compile("<position>(\\d+)</position>");
    private static final Pattern P_FONT = Pattern.compile("<font>(\\d+)</font>");
    private static final Pattern P_CID = Pattern.compile("<contentId>(.*?)</contentId>");

    private IqiyiDanmaku() {}

    static class Hit { String albumId = "", title = "", channel = "", year = ""; double score; }
    static class Ep { String tvId = "", name = "", shortTitle = ""; double duration; int order; }

    private static String enc(String s) {
        try { return java.net.URLEncoder.encode(s == null ? "" : s, "UTF-8"); } catch (Exception e) { return ""; }
    }

    private static byte[] get(String url) throws IOException {
        Map<String, String> h = Net.headers("User-Agent", Net.DESKTOP_UA, "Referer", REF, "Accept", "*/*");
        return Net.getBytes(url, h, 6000, 9000, 8 << 20);
    }

    static String cleanTitle(String s) {
        if (s == null) return "";
        s = s.trim();
        s = BRACKETS.matcher(s).replaceAll(" ");
        s = EP_SUFFIX.matcher(s).replaceAll(" ");
        s = s.replace('_', ' ').replace('.', ' ');
        return s.replace('\u3000', ' ').replaceAll("\\s+", " ").trim();
    }

    private static String norm(String s) {
        if (s == null) return "";
        StringBuilder sb = new StringBuilder();
        String low = s.toLowerCase(Locale.ROOT);
        for (int i = 0; i < low.length(); ) {
            int cp = low.codePointAt(i);
            if (Character.isLetterOrDigit(cp)) sb.appendCodePoint(cp);
            i += Character.charCount(cp);
        }
        return sb.toString();
    }

    static double dice(String a, String b) {
        String x = norm(a), y = norm(b);
        if (x.isEmpty() || y.isEmpty()) return 0;
        if (x.equals(y)) return 1;
        Set<String> ba = new HashSet<>(), bb = new HashSet<>();
        int[] ca = x.codePoints().toArray(), cb = y.codePoints().toArray();
        if (ca.length == 1 || cb.length == 1) return (x.contains(y) || y.contains(x)) ? 0.7 : 0;
        for (int i = 0; i + 1 < ca.length; i++) ba.add(new String(ca, i, 2));
        for (int i = 0; i + 1 < cb.length; i++) bb.add(new String(cb, i, 2));
        int inter = 0;
        for (String k : ba) if (bb.contains(k)) inter++;
        double sim = 2.0 * inter / (ba.size() + bb.size());
        if (y.contains(x) || x.contains(y)) sim = Math.max(sim, 0.7);
        return sim;
    }

    private static int parseSeason(String title) {
        Matcher m = SEASON.matcher(title == null ? "" : title);
        if (!m.find()) return 0;
        String raw = m.group(1) != null ? m.group(1) : m.group(2);
        if (raw == null) return 0;
        try { return Integer.parseInt(raw); } catch (Exception ignored) {}
        String cn = "一二两三四五六七八九十";
        if (raw.length() == 1) { int i = cn.indexOf(raw.charAt(0)); return i < 0 ? 0 : (i == 9 ? 10 : i + 1); }
        if (raw.length() == 2) {
            int a = cn.indexOf(raw.charAt(0)), b = cn.indexOf(raw.charAt(1));
            if (raw.charAt(0) == '十' && b >= 0) return 10 + (b == 9 ? 10 : b + 1);
            if (raw.charAt(1) == '十' && a >= 0) return (a == 9 ? 10 : a + 1) * 10;
        }
        return 0;
    }

    private static boolean isEpisodeTitle(String part, int ep) {
        if (part == null) return false;
        String up = part.toUpperCase(Locale.ROOT);
        String[] pats = {"第" + ep + "集", "第" + ep + "话", "第" + ep + "期", "E" + ep, "EP" + ep};
        for (String p : pats) if (up.contains(p.toUpperCase(Locale.ROOT))) return true;
        return false;
    }

    private static double scoreHit(JSONObject req, Hit h) {
        String want = cleanTitle(JsonUtil.str(req, "title"));
        double sim = dice(want, h.title);
        if (sim < 0.6) return 0;
        double score = sim * 100;
        if (sim >= 0.9) score += 20;
        String year = JsonUtil.str(req, "year");
        if (!year.isEmpty() && year.equals(h.year)) score += 15;
        int wantSeason = JsonUtil.i(req, "season", 0);
        if (wantSeason <= 0) wantSeason = 1;
        int candSeason = parseSeason(h.title);
        if (candSeason <= 0) candSeason = 1;
        if (candSeason != wantSeason) return 0;
        String typ = JsonUtil.str(req, "type");
        if (typ.contains("电影") && h.channel.startsWith("电影")) score += 12;
        else if ((typ.contains("剧") || typ.contains("连续")) && h.channel.startsWith("电视剧")) score += 10;
        else if ((typ.contains("动漫") || typ.contains("动画")) && h.channel.startsWith("动漫")) score += 10;
        else if (typ.contains("综艺") && h.channel.startsWith("综艺")) score += 10;
        return score;
    }

    static List<Hit> hits(JSONObject req) {
        List<Hit> out = new ArrayList<>();
        String rawTitle = JsonUtil.str(req, "title").trim();
        String clean = cleanTitle(rawTitle);
        List<String> queries = new ArrayList<>();
        queries.add(clean.isEmpty() ? rawTitle : clean);
        if (!rawTitle.isEmpty() && !rawTitle.equals(clean)) queries.add(rawTitle);
        Set<String> seen = new HashSet<>();
        for (int qi = 0; qi < queries.size() && qi < 2; qi++) {
            String kw = queries.get(qi);
            if (kw.isEmpty()) continue;
            try {
                String body = new String(get("https://search.video.iqiyi.com/o?if=html5&key=" + enc(kw) + "&pageNum=1&pageSize=12"), StandardCharsets.UTF_8);
                JSONObject m = JsonUtil.parseObj(body, null);
                JSONObject data = m == null ? null : m.optJSONObject("data");
                JSONArray docs = data == null ? null : data.optJSONArray("docinfos");
                if (docs == null) continue;
                for (int i = 0; i < docs.length(); i++) {
                    JSONObject d = docs.optJSONObject(i);
                    JSONObject a = d == null ? null : d.optJSONObject("albumDocInfo");
                    if (a == null) continue;
                    String id = JsonUtil.str(a, "albumId").trim();
                    String title = cleanTitle(JsonUtil.str(a, "albumTitle"));
                    if (id.isEmpty() || "0".equals(id) || title.isEmpty() || !seen.add(id)) continue;
                    Hit h = new Hit();
                    h.albumId = id; h.title = title;
                    h.channel = JsonUtil.str(a, "channel");
                    String rel = JsonUtil.str(a, "releaseDate");
                    h.year = rel.length() >= 4 ? rel.substring(0, 4) : "";
                    h.score = scoreHit(req, h);
                    if (h.score >= 78) out.add(h);
                }
            } catch (Exception ignored) {}
            if (out.size() >= 6) break;
        }
        Collections.sort(out, new Comparator<Hit>() {
            @Override public int compare(Hit a, Hit b) { return Double.compare(b.score, a.score); }
        });
        return out;
    }

    static JSONArray candidates(JSONObject req) {
        JSONArray out = new JSONArray();
        List<Hit> list = hits(req);
        for (int i = 0; i < list.size() && i < 3; i++) {
            Hit h = list.get(i);
            try {
                JSONObject o = new JSONObject();
                o.put("id", "iqiyi|" + h.albumId); o.put("provider", "iqiyi");
                o.put("label", "爱奇艺 · " + h.title); o.put("title", h.title);
                out.put(o);
            } catch (Exception ignored) {}
        }
        return out;
    }

    private static double parseDuration(String s) {
        s = s == null ? "" : s.trim();
        if (s.isEmpty()) return 0;
        if (s.contains(":")) {
            double total = 0;
            for (String p : s.split(":")) {
                try { total = total * 60 + Double.parseDouble(p.trim()); } catch (Exception e) { return 0; }
            }
            return total;
        }
        try { return Double.parseDouble(s); } catch (Exception e) { return 0; }
    }

    private static List<Ep> episodes(String albumId) throws IOException {
        String body = new String(get("https://pcw-api.iqiyi.com/albums/album/avlistinfo?aid=" + enc(albumId) + "&page=1&size=60"), StandardCharsets.UTF_8);
        JSONObject m = JsonUtil.parseObj(body, null);
        JSONObject data = m == null ? null : m.optJSONObject("data");
        JSONArray arr = data == null ? null : data.optJSONArray("epsodelist");
        List<Ep> out = new ArrayList<>();
        if (arr == null) return out;
        for (int i = 0; i < arr.length(); i++) {
            JSONObject e = arr.optJSONObject(i);
            if (e == null) continue;
            String tv = JsonUtil.str(e, "tvId").trim();
            String name = cleanTitle(JsonUtil.str(e, "name"));
            if (tv.isEmpty() || "0".equals(tv) || name.isEmpty()) continue;
            if (name.contains("预告") || name.contains("花絮") || name.contains("片花") || name.contains("特辑")) continue;
            Ep ep = new Ep();
            ep.tvId = tv; ep.name = name;
            ep.shortTitle = cleanTitle(JsonUtil.str(e, "shortTitle"));
            ep.duration = parseDuration(JsonUtil.str(e, "duration"));
            ep.order = JsonUtil.i(e, "order", 0);
            if (ep.order <= 0) {
                Matcher mm = EP_NUM.matcher(name);
                if (mm.find()) { try { ep.order = Integer.parseInt(mm.group(1)); } catch (Exception ignored) {} }
            }
            out.add(ep);
        }
        return out;
    }

    private static Ep pickEpisode(JSONObject req, List<Ep> eps) throws IOException {
        if (eps.isEmpty()) throw new IOException("这部作品在爱奇艺没有可播放分集");
        int want = JsonUtil.i(req, "episode", 0);
        if (want > 0) {
            for (Ep e : eps) if (e.order == want) return e;
            for (Ep e : eps) if (isEpisodeTitle(e.name, want)) return e;
            if (want <= eps.size() && eps.size() > 1) return eps.get(want - 1);
            throw new IOException("爱奇艺没有第 " + want + " 集");
        }
        double dur = JsonUtil.d(req, "duration", 0);
        if (dur > 0 && eps.size() > 1) {
            Ep best = eps.get(0);
            double bestDiff = Double.MAX_VALUE;
            for (Ep e : eps) {
                if (e.duration <= 0) continue;
                double d = Math.abs(e.duration - dur);
                if (d < bestDiff) { bestDiff = d; best = e; }
            }
            if (bestDiff < Double.MAX_VALUE) return best;
        }
        return eps.get(0);
    }

    private static String unescape(String s) {
        return s.replace("&lt;", "<").replace("&gt;", ">").replace("&quot;", "\"")
                .replace("&#39;", "'").replace("&apos;", "'").replace("&amp;", "&");
    }

    private static String pick(Pattern p, String body, String def) {
        Matcher m = p.matcher(body);
        return m.find() ? m.group(1) : def;
    }

    private static JSONArray parseBullets(byte[] raw) {
        byte[] xml = raw;
        if (raw.length > 0 && (raw[0] & 0xFF) == 0x78) {
            try {
                Inflater inf = new Inflater();
                inf.setInput(raw);
                ByteArrayOutputStream bos = new ByteArrayOutputStream();
                byte[] buf = new byte[8192];
                while (!inf.finished()) {
                    int n = inf.inflate(buf);
                    if (n <= 0) break;
                    bos.write(buf, 0, n);
                    if (bos.size() > (8 << 20)) break;
                }
                inf.end();
                xml = bos.toByteArray();
            } catch (Exception ignored) {}
        }
        String text = new String(xml, StandardCharsets.UTF_8);
        JSONArray out = new JSONArray();
        Matcher bm = BULLET.matcher(text);
        int idx = 0;
        while (bm.find()) {
            String b = bm.group(1);
            String content = unescape(pick(P_CONTENT, b, "").trim());
            if (content.isEmpty()) continue;
            double t;
            try { t = Double.parseDouble(pick(P_SHOWTIME, b, "0").trim()); } catch (Exception e) { continue; }
            if (t < 0) continue;
            if (content.length() > 140) content = content.substring(0, 140);
            int pos = 0;
            try { pos = Integer.parseInt(pick(P_POSITION, b, "0").trim()); } catch (Exception ignored) {}
            int mode = pos == 1 ? 5 : pos == 2 ? 4 : 1;
            String color = "#FFFFFF";
            String c = pick(P_COLOR, b, "").trim();
            if (c.length() == 6) {
                try { Long.parseLong(c, 16); color = "#" + c.toUpperCase(Locale.ROOT); } catch (Exception ignored) {}
            }
            int font = 25;
            try { font = Integer.parseInt(pick(P_FONT, b, "25").trim()); } catch (Exception ignored) {}
            if (font < 14 || font > 44) font = 25;
            String cid = pick(P_CID, b, "").trim();
            if (cid.isEmpty()) cid = String.valueOf(idx);
            try {
                JSONObject o = new JSONObject();
                o.put("id", "iqiyi-" + cid);
                o.put("time", Math.round(t * 100) / 100.0);
                o.put("mode", mode); o.put("color", color); o.put("size", font);
                o.put("text", content); o.put("source", "iqiyi");
                out.put(o);
            } catch (Exception ignored) {}
            idx++;
        }
        return out;
    }

    /** Fetches every 300s segment of the matched episode of one album. */
    static DanmakuService.Outcome fetch(JSONObject req, String albumId) {
        DanmakuService.Outcome out = new DanmakuService.Outcome();
        try {
            List<Ep> eps = episodes(albumId);
            Ep ep = pickEpisode(req, eps);
            if (ep.tvId.length() < 4) { out.err = "爱奇艺分集编号无效"; return out; }
            String a = ep.tvId.substring(ep.tvId.length() - 4, ep.tvId.length() - 2);
            String b = ep.tvId.substring(ep.tvId.length() - 2);
            int pages = ep.duration > 0 ? (int) Math.ceil(ep.duration / 300.0) : 1;
            if (pages < 1) pages = 1;
            if (pages > 40) pages = 40;
            JSONArray all = new JSONArray();
            for (int p = 1; p <= pages; p++) {
                byte[] raw;
                try {
                    raw = get("https://cmts.iqiyi.com/bullet/" + a + "/" + b + "/" + ep.tvId + "_300_" + p + ".z");
                } catch (IOException ioe) {
                    if (p == 1) { out.err = "爱奇艺弹幕分片请求失败"; return out; }
                    break;
                }
                JSONArray items = parseBullets(raw);
                if (items.length() == 0) { if (p == 1) break; else continue; }
                for (int i = 0; i < items.length(); i++) all.put(items.opt(i));
                if (all.length() >= 16000) break;
                if (ep.duration > 0 && (double) p * 300 >= ep.duration + 300) break;
            }
            if (all.length() == 0) { out.err = "爱奇艺这一集没有弹幕"; return out; }
            out.items = all;
            String label = ep.name.isEmpty() ? (ep.shortTitle.isEmpty() ? JsonUtil.str(req, "title") : ep.shortTitle) : ep.name;
            out.matchedTitle = label;
            return out;
        } catch (Exception e) {
            out.err = e.getMessage() == null ? "爱奇艺弹幕加载失败" : e.getMessage();
            return out;
        }
    }

    static DanmakuService.Outcome auto(JSONObject req) {
        DanmakuService.Outcome out = new DanmakuService.Outcome();
        List<Hit> list = hits(req);
        if (list.isEmpty()) { out.err = "爱奇艺没有匹配条目"; return out; }
        String lastErr = null;
        for (int i = 0; i < list.size() && i < 2; i++) {
            DanmakuService.Outcome o = fetch(req, list.get(i).albumId);
            if (o.ok()) return o;
            if (!o.err.isEmpty()) lastErr = o.err;
        }
        out.err = lastErr == null ? "爱奇艺没有可用弹幕" : lastErr;
        return out;
    }
}
