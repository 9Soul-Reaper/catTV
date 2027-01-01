package com.mujian.app;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** OpenSubtitles REST search + smart local scoring + WebVTT cache. */
public class SubtitleService {
    private final Store store;
    private final File cacheDir;
    private static final String BASE = "https://api.opensubtitles.com/api/v1";
    private static final Pattern BRACKETS = Pattern.compile("[\\[\\(【（][^\\]\\)】）]*[\\]\\)】）]");
    private static final Pattern TAGS = Pattern.compile("(?i)\\b(1080p|720p|2160p|4k|bluray|blu-ray|web-dl|webrip|hdtv|x264|x265|hevc|h264|aac|hdr|remux|proper|repack)\\b");
    private static final Pattern SAFE_ID = Pattern.compile("^[a-zA-Z0-9_-]{3,48}$");

    public SubtitleService(Store store, File cacheDir) {
        this.store = store;
        this.cacheDir = cacheDir;
        if (!cacheDir.exists()) cacheDir.mkdirs();
    }

    private String keyOf(JSONObject sub) {
        String k = JsonUtil.str(sub, "apiKey");
        return k == null ? "" : k.trim();
    }

    private static String cleanTitle(String s) {
        if (s == null) return "";
        s = BRACKETS.matcher(s).replaceAll(" ");
        s = s.replaceAll("(?i)\\bS\\d{1,2}E\\d{1,2}\\b", " ");
        s = TAGS.matcher(s).replaceAll(" ");
        int dash = s.indexOf('-');
        if (dash > 2) s = s.substring(0, dash);
        s = s.replace('_', ' ').replace('.', ' ');
        return JsonUtil.collapse(s);
    }

    private static String norm(String s) {
        if (s == null) return "";
        StringBuilder b = new StringBuilder();
        String low = s.toLowerCase();
        for (int i = 0; i < low.length(); ) {
            int cp = low.codePointAt(i); i += Character.charCount(cp);
            if (Character.isLetterOrDigit(cp)) b.appendCodePoint(cp);
        }
        return b.toString();
    }

    private static double dice(String a, String b) {
        String x = norm(a), y = norm(b);
        if (x.isEmpty() || y.isEmpty()) return 0;
        if (x.equals(y)) return 1;
        if (x.contains(y) || y.contains(x)) {
            int lo = Math.min(x.length(), y.length()), hi = Math.max(x.length(), y.length());
            return Math.min(0.95, 0.72 + 0.2 * lo / (double) hi);
        }
        Map<String, Boolean> bx = bigrams(x), by = bigrams(y);
        if (bx.isEmpty() || by.isEmpty()) return 0;
        int inter = 0;
        for (String k : bx.keySet()) if (by.containsKey(k)) inter++;
        return 2.0 * inter / (bx.size() + by.size());
    }

    private static Map<String, Boolean> bigrams(String s) {
        Map<String, Boolean> m = new LinkedHashMap<>();
        if (s.length() == 1) { m.put(s, true); return m; }
        for (int i = 0; i + 1 < s.length(); i++) m.put(s.substring(i, i + 2), true);
        return m;
    }

    private static boolean biHint(String s) {
        String l = s.toLowerCase().replace(" ", "").replace("_", "").replace("-", "").replace(".", "");
        for (String k : new String[]{"双语", "中英", "简英", "繁英", "chs&eng", "chseng", "bilingual", "中英双字", "简繁英"}) if (l.contains(k)) return true;
        return false;
    }

    private static String[] lang(String code) {
        String c = code == null ? "" : code.trim().toLowerCase().replace('_', '-');
        switch (c) {
            case "zh-cn": case "zh-hans": case "zh": case "zhe": case "chs": return new String[]{"zh-cn", "简体中文", "12"};
            case "zh-tw": case "zh-hant": case "zht": case "cht": case "zh-hk": return new String[]{"zh-tw", "繁体中文", "9"};
            case "en": case "eng": return new String[]{"en", "English", "5"};
            case "ja": case "jpn": return new String[]{"ja", "日本語", "4"};
            case "ko": case "kor": return new String[]{"ko", "한국어", "4"};
            case "fr": case "fre": case "fra": return new String[]{"fr", "Français", "2"};
            case "de": case "ger": case "deu": return new String[]{"de", "Deutsch", "2"};
            case "es": case "spa": return new String[]{"es", "Español", "2"};
            case "ru": case "rus": return new String[]{"ru", "Русский", "2"};
            default: return c.isEmpty() ? new String[]{"unknown", "未知语言", "0"} : new String[]{c, c.toUpperCase(), "1"};
        }
    }

    private static final Set<String> RELEASE_NOISE = new HashSet<>(Arrays.asList(
            "1080p", "720p", "2160p", "480p", "4k", "hdr", "hdr10", "bluray", "bdrip", "brrip", "webrip", "webdl", "web", "dl",
            "hdtv", "dvdrip", "x264", "x265", "h264", "h265", "hevc", "avc", "aac", "ac3", "dts", "10bit", "8bit", "proper",
            "repack", "extended", "remastered", "complete", "internal", "sub", "subs", "eng", "chs", "cht", "zh", "en", "gb", "big5"));

    private static Set<String> releaseTokens(String s) {
        Set<String> out = new HashSet<>();
        if (s == null) return out;
        for (String t : s.toLowerCase().split("[^a-z0-9]+")) {
            if (t.length() >= 2 && !RELEASE_NOISE.contains(t)) out.add(t);
        }
        return out;
    }

    private static String extOf(String file, String release) {
        for (String s : new String[]{release, file}) {
            String low = s == null ? "" : s.toLowerCase();
            for (String ext : new String[]{"ass", "ssa", "srt", "vtt", "sub"}) {
                if (low.endsWith("." + ext) || low.contains("." + ext + ".") || low.contains(" " + ext + " ")) return ext;
            }
        }
        return "srt";
    }

    static class Cand {
        String id = "", title = "", language = "", languageLabel = "", format = "srt", release = "", fileName = "", provider = "opensubtitles", fileId = "";
        int downloads = 0; double rating = 0, score = 0; boolean hearing, machine, translated, auto;
        JSONArray reasons = new JSONArray();
    }

    private Cand score(JSONObject q, String title, String release, String fileName, String language, int downloads, double rating,
                       boolean hearing, boolean machine, boolean translated, int season, int episode, boolean hasEpisode, int year) {
        String[] li = lang(language);
        String langKey = li[0], langLabel = li[1]; int langPrio = Integer.parseInt(li[2]);
        String qTitle = JsonUtil.str(q, "title");
        double score = 0;
        List<String> reasons = new ArrayList<>();
        List<String> cautions = new ArrayList<>();
        String hint = JsonUtil.str(q, "release") + " " + JsonUtil.str(q, "fileName") + " " + release + " " + fileName;
        boolean bilingual = biHint(hint) && (langKey.equals("zh-cn") || langKey.equals("zh-tw"));
        if (bilingual) { langLabel = "中英双语"; langPrio = 12; }

        double sim = dice(qTitle, title);
        if (title.isEmpty()) sim = Math.max(sim, dice(qTitle, release + " " + fileName) * 0.9);
        score += 38 * sim;
        if (sim >= 0.85) reasons.add("片名吻合");
        else if (sim >= 0.55) { reasons.add("片名相近"); score -= 4; }
        else if (sim < 0.25 && !title.isEmpty()) { score -= 14; cautions.add("片名可能有出入"); }

        List<String> prefs = new ArrayList<>();
        JSONArray ql = q.optJSONArray("languages");
        if (ql != null) for (int i = 0; i < ql.length(); i++) prefs.add(lang(ql.optString(i))[0]);
        if (prefs.isEmpty()) prefs.addAll(Arrays.asList("zh-cn", "zh-tw", "en"));
        int pidx = prefs.indexOf(langKey);
        if (pidx >= 0) score += langPrio + Math.max(1, 3 - pidx);
        else { score += langPrio * 0.45; cautions.add("非首选语言"); }
        if (bilingual) { reasons.add("中英双语"); score += 2; }
        else if (langKey.equals("zh-cn") || langKey.equals("zh-tw")) reasons.add(langLabel);

        int qEp = JsonUtil.i(q, "episode", 0), qSeason = JsonUtil.i(q, "season", 0);
        if (qEp > 0) {
            if (hasEpisode && episode > 0) {
                if (episode == qEp) {
                    score += 14; reasons.add("集数一致");
                    if (qSeason > 0) {
                        if (season == qSeason) { score += 6; reasons.add("季数一致"); }
                        else if (season > 0) { score -= 8; cautions.add("季数不一致"); }
                    }
                } else { score -= 14; cautions.add("集数不一致"); }
            } else score -= 3;
        }
        String qYear = JsonUtil.str(q, "year");
        if (!qYear.isEmpty() && year > 0) {
            if (String.valueOf(year).equals(qYear.trim())) { score += 8; reasons.add("年份一致"); }
            else { score -= 10; cautions.add("年份不一致"); }
        }
        Set<String> qt = releaseTokens(JsonUtil.str(q, "release") + " " + JsonUtil.str(q, "fileName"));
        Set<String> ct = releaseTokens(release + " " + fileName);
        if (!qt.isEmpty() && !ct.isEmpty()) {
            int matched = 0; for (String k : qt) if (ct.contains(k)) matched++;
            double ratio = matched / (double) Math.min(qt.size(), ct.size());
            score += 8 * Math.min(1, ratio * 1.15);
            if (matched >= 2 && ratio >= 0.5) reasons.add("版本信息吻合");
        }
        if (downloads > 0) {
            score += Math.min(8, 8 * Math.log10(downloads + 1) / 6);
            if (downloads >= 5000) reasons.add("下载量高");
        }
        if (rating > 0) score += Math.min(3, rating / 10.0 * 3);
        switch (extOf(fileName, release)) {
            case "srt": score += 3; break; case "ass": case "ssa": score += 2.5; break; case "vtt": score += 2; break; default: score += 0.5;
        }
        if (machine || translated) { score -= 15; cautions.add("机翻"); }
        if (hearing) { score -= 5; cautions.add("听障版"); }
        score = Math.max(0, Math.min(100, Math.round(score * 10) / 10.0));
        String label = score >= 80 ? "高度匹配" : score >= 62 ? "较匹配" : score >= 45 ? "可用" : "低匹配";
        Cand c = new Cand();
        c.title = title.isEmpty() ? fileName.replaceAll("\\.[a-z0-9]{2,4}$", "") : title;
        c.language = langKey; c.languageLabel = langLabel; c.format = extOf(fileName, release); c.release = release; c.fileName = fileName;
        c.downloads = downloads; c.rating = rating; c.score = score; c.hearing = hearing; c.machine = machine || translated;
        try {
            for (String r : reasons) c.reasons.put(r);
            for (String r : cautions) c.reasons.put(r);
        } catch (Exception ignored) {}
        // Label is derived by the API layer from score, keeping Cand compact.
        c.id = "tmp";
        return c;
    }

    public JSONObject search(JSONObject q) {
        JSONObject res = new JSONObject();
        try {
            JSONObject sub = store.rawSettings().optJSONObject("subtitle");
            String key = keyOf(sub);
            String title = cleanTitle(JsonUtil.str(q, "title"));
            if (title.isEmpty()) title = cleanTitle(JsonUtil.str(q, "fileName").replaceAll("\\.[a-z0-9]{2,4}$", ""));
            if (title.isEmpty()) { res.put("configured", true); res.put("candidates", new JSONArray()); res.put("autoId", ""); res.put("message", "缺少片名，无法搜索字幕"); return res; }
            List<String> apiLangs = new ArrayList<>(); Set<String> allowed = new HashSet<>();
            JSONArray ql = q.optJSONArray("languages");
            if (ql != null && ql.length() > 0) {
                for (int i = 0; i < ql.length(); i++) {
                    String k = lang(ql.optString(i))[0];
                    if (!"unknown".equals(k) && allowed.add(k) && apiLangs.size() < 6) apiLangs.add(k);
                }
            }
            if (apiLangs.isEmpty()) { apiLangs.addAll(Arrays.asList("zh-cn", "zh-tw", "en")); allowed.addAll(apiLangs); }
            String ua0 = JsonUtil.str(sub, "userAgent"); if (ua0.isEmpty()) ua0 = "Mujian/1.0";
            List<Cand> cands = new ArrayList<>();
            if (key.isEmpty()) {
                // No API key: use the keyless community provider (same as desktop).
                cands = searchKeyless(q, title, allowed, ua0);
            } else {
            Map<String, String> params = new LinkedHashMap<>();
            params.put("query", title); params.put("languages", join(apiLangs, ","));
            int y = parseIntSafe(JsonUtil.str(q, "year")); if (y > 1900 && y < 2100) params.put("year", String.valueOf(y));
            int ep = JsonUtil.i(q, "episode", 0), season = JsonUtil.i(q, "season", 0);
            if (ep > 0) { params.put("season_number", String.valueOf(season)); params.put("episode_number", String.valueOf(ep)); }
            String ua = ua0;
            Net.Resp r = Net.open("GET", BASE + "/subtitles?" + query(params), Net.headers("Api-Key", key, "User-Agent", ua, "Accept", "application/json"), null, 6000, 12000, 3);
            byte[] body = Net.readAll(r, 6 << 20);
            if (r.code == 401 || r.code == 403) { res.put("configured", true); res.put("candidates", new JSONArray()); res.put("autoId", ""); res.put("message", "OpenSubtitles 拒绝了请求：请检查 API Key 是否有效"); return res; }
            if (r.code == 429) { res.put("configured", true); res.put("candidates", new JSONArray()); res.put("autoId", ""); res.put("message", "字幕服务请求过于频繁，请稍后再试"); return res; }
            if (r.code < 200 || r.code >= 300) { res.put("configured", true); res.put("candidates", new JSONArray()); res.put("autoId", ""); res.put("message", "字幕服务返回 HTTP " + r.code); return res; }
            JSONObject root = new JSONObject(new String(body, StandardCharsets.UTF_8));
            JSONArray data = root.optJSONArray("data");
            if (data != null) {
                for (int i = 0; i < data.length() && cands.size() < 60; i++) {
                    JSONObject item = data.optJSONObject(i);
                    if (item == null) continue;
                    JSONObject attrs = item.optJSONObject("attributes");
                    if (attrs == null) continue;
                    JSONObject feature = attrs.optJSONObject("feature_details");
                    if (feature == null) feature = new JSONObject();
                    String langCode = JsonUtil.str(attrs, "language");
                    String lk = lang(langCode)[0];
                    if (!allowed.contains(lk)) continue;
                    JSONArray files = attrs.optJSONArray("files");
                    if (files == null) continue;
                    String release = JsonUtil.str(attrs, "release");
                    String fTitle = JsonUtil.str(feature, "title", "movie_name", "parent_title");
                    if (fTitle.isEmpty()) fTitle = title;
                    int sNum = JsonUtil.i(feature, "season_number", 0), eNum = JsonUtil.i(feature, "episode_number", 0);
                    int year = JsonUtil.i(feature, "year", 0);
                    for (int fi = 0; fi < files.length() && fi < 4 && cands.size() < 60; fi++) {
                        JSONObject fm = files.optJSONObject(fi);
                        if (fm == null) continue;
                        String fid = JsonUtil.str(fm, "file_id");
                        String fname = JsonUtil.str(fm, "file_name");
                        if (fid.isEmpty()) continue;
                        Cand c = score(q, fTitle, release, fname, langCode, JsonUtil.i(attrs, "download_count", 0), JsonUtil.d(attrs, "ratings", 0),
                                JsonUtil.b(attrs, "hearing_impaired", false), JsonUtil.b(attrs, "machine_translated", false) || JsonUtil.b(attrs, "ai_translated", false),
                                JsonUtil.b(attrs, "translated", false), sNum, eNum, eNum > 0, year);
                        c.id = "os-" + fid; c.fileId = fid;
                        cands.add(c);
                    }
                }
            }
            }
            Collections.sort(cands, (a, b) -> Double.compare(b.score, a.score));
            int threshold = JsonUtil.i(q, "threshold", JsonUtil.i(sub, "threshold", 55));
            boolean auto = !cands.isEmpty() && cands.get(0).score >= threshold && (cands.size() == 1 || cands.get(0).score - threshold >= 8 || cands.get(0).score - cands.get(1).score >= 3 || cands.get(0).score >= 78);
            if (auto) cands.get(0).auto = true;
            JSONArray arr = new JSONArray(); String autoId = auto ? cands.get(0).id : "";
            for (Cand c : cands) {
                JSONObject o = new JSONObject();
                o.put("id", c.id); o.put("title", c.title); o.put("language", c.language); o.put("languageLabel", c.languageLabel);
                o.put("format", c.format); o.put("release", c.release); o.put("fileName", c.fileName); o.put("downloads", c.downloads);
                o.put("rating", c.rating); o.put("score", c.score);
                o.put("label", c.score >= 80 ? "高度匹配" : c.score >= 62 ? "较匹配" : c.score >= 45 ? "可用" : "低匹配");
                o.put("reasons", c.reasons); o.put("provider", c.provider); o.put("fileId", c.fileId);
                o.put("hearingImpaired", c.hearing); o.put("machineTranslated", c.machine); o.put("auto", c.auto);
                arr.put(o);
            }
            res.put("configured", true); res.put("candidates", arr); res.put("autoId", autoId); res.put("threshold", threshold); res.put("message", "");
        } catch (Exception e) {
            try { res.put("configured", true); res.put("candidates", new JSONArray()); res.put("autoId", ""); res.put("message", e.getMessage() == null ? "字幕搜索失败" : e.getMessage()); } catch (Exception ignored) {}
        }
        return res;
    }

    /** Keyless search via subf2m, scored with the exact same matcher. */
    private List<Cand> searchKeyless(JSONObject q, String title, Set<String> allowed, String ua) {
        List<Cand> cands = new ArrayList<>();
        try {
            List<Subf2m.Row> rows = Subf2m.list(title, allowed, ua, cacheDir);
            for (Subf2m.Row r : rows) {
                if (cands.size() >= 64) break;
                Cand c = score(q, title, r.release, r.fileName, r.langKey, 0, 0, false, false, false, r.season, r.episode, r.hasEpisode, r.year);
                c.id = r.id; c.fileId = r.id; c.provider = "subf2m";
                cands.add(c);
            }
        } catch (Exception ignored) {}
        return cands;
    }

    private JSONObject downloadKeyless(String fileId, String fileName) throws Exception {
        if (!SAFE_ID.matcher(fileId).matches()) throw new IOException("无效的字幕文件 ID");
        JSONObject sub = store.rawSettings().optJSONObject("subtitle");
        String ua = JsonUtil.str(sub, "userAgent"); if (ua.isEmpty()) ua = "Mujian/1.0";
        File existing = vttFile(fileId);
        if (existing == null) {
            Object[] got = Subf2m.fetch(fileId, cacheDir, ua);
            String name = fileName == null || fileName.isEmpty() ? String.valueOf(got[1]) : fileName;
            String vtt = SubtitleUtil.toVTT((byte[]) got[0], name);
            File out = new File(cacheDir, fileId + ".vtt");
            File tmp = new File(cacheDir, fileId + ".tmp");
            FileOutputStream fo = new FileOutputStream(tmp);
            fo.write(vtt.getBytes(StandardCharsets.UTF_8));
            fo.close();
            tmp.renameTo(out);
        }
        JSONObject res = new JSONObject();
        res.put("ok", true); res.put("id", fileId); res.put("url", "/api/subtitles/file/" + fileId + ".vtt");
        return res;
    }

    private static int parseIntSafe(String s) { try { return Integer.parseInt(s.trim()); } catch (Exception e) { return 0; } }

    private static String join(List<String> list, String sep) {
        StringBuilder sb = new StringBuilder();
        for (int i = 0; i < list.size(); i++) { if (i > 0) sb.append(sep); sb.append(list.get(i)); }
        return sb.toString();
    }

    private static String query(Map<String, String> params) {
        StringBuilder sb = new StringBuilder();
        for (Map.Entry<String, String> e : params.entrySet()) {
            if (sb.length() > 0) sb.append('&');
            sb.append(android.net.Uri.encode(e.getKey())).append('=').append(android.net.Uri.encode(e.getValue()));
        }
        return sb.toString();
    }

    public File vttFile(String id) {
        if (id == null || !SAFE_ID.matcher(id).matches()) return null;
        File f = new File(cacheDir, id + ".vtt");
        return f.exists() && f.length() > 0 ? f : null;
    }

    public JSONObject download(String fileId, String fileName) throws Exception {
        if (fileId != null && fileId.startsWith("sf-")) return downloadKeyless(fileId, fileName);
        if (fileId == null || !fileId.matches("\\d{1,12}")) throw new IOException("无效的字幕文件 ID");
        JSONObject sub = store.rawSettings().optJSONObject("subtitle");
        String key = keyOf(sub);
        if (key.isEmpty()) throw new IOException("尚未配置 OpenSubtitles API Key");
        String id = "os-" + fileId;
        File existing = vttFile(id);
        if (existing == null) {
            String ua = JsonUtil.str(sub, "userAgent"); if (ua.isEmpty()) ua = "Mujian/1.0";
            JSONObject payload = new JSONObject(); payload.put("file_id", Long.parseLong(fileId));
            byte[] resp = Net.postJson(BASE + "/download", payload, Net.headers("Api-Key", key, "User-Agent", ua, "Accept", "application/json"), 6000, 15000);
            JSONObject dl = new JSONObject(new String(resp, StandardCharsets.UTF_8));
            String link = JsonUtil.str(dl, "link");
            String rname = JsonUtil.str(dl, "file_name");
            if (link.isEmpty()) throw new IOException(JsonUtil.str(dl, "message").isEmpty() ? "未返回下载链接（可能今日下载额度已用完）" : JsonUtil.str(dl, "message"));
            if (!rname.isEmpty()) fileName = rname;
            Map<String, String> h = Net.headers("User-Agent", ua, "Accept", "*/*", "Accept-Encoding", "identity");
            Net.Resp lr = Net.open("GET", link, h, null, 6000, 15000, 5);
            byte[] raw = Net.readAll(lr, 14 << 20);
            if (lr.code < 200 || lr.code >= 300) throw new IOException("字幕文件地址返回 HTTP " + lr.code);
            byte[] head = new byte[Math.min(2, raw.length)];
            System.arraycopy(raw, 0, head, 0, head.length);
            byte[] gz = Net.decode(raw, "gzip");
            if (gz != null && (head.length == 2 && (head[0] & 0xff) == 0x1f && (head[1] & 0xff) == 0x8b)) raw = gz;
            String vtt = SubtitleUtil.toVTT(raw, fileName == null ? "" : fileName);
            File out = new File(cacheDir, id + ".vtt");
            File tmp = new File(cacheDir, id + ".tmp");
            FileOutputStream fo = new FileOutputStream(tmp); fo.write(vtt.getBytes(StandardCharsets.UTF_8)); fo.close();
            tmp.renameTo(out);
        }
        JSONObject res = new JSONObject();
        res.put("ok", true); res.put("id", id); res.put("url", "/api/subtitles/file/" + id + ".vtt");
        return res;
    }

    public JSONObject convert(JSONObject in) throws Exception {
        String fn = JsonUtil.str(in, "fileName");
        byte[] raw = android.util.Base64.decode(JsonUtil.str(in, "contentBase64"), android.util.Base64.DEFAULT);
        if (raw.length > (8 << 20)) throw new IOException("字幕文件超过 8 MiB");
        String vtt = SubtitleUtil.toVTT(raw, fn);
        JSONObject res = new JSONObject();
        res.put("ok", true); res.put("vtt", vtt);
        return res;
    }
}
