package com.mujian.app;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Base64;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Iterator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Danmaku aggregation for Android: keyless Bilibili (bangumi + UGC),
 * signed DandanPlay, or a self-hosted danmu_api endpoint, plus a local
 * sent-comment pool that survives restarts.
 */
public class DanmakuService {
    private static final long CACHE_TTL_MS = 12L * 3600 * 1000;
    private static final int MAX_ITEMS = 8000;
    private static final int MAX_LOCAL_TEXT = 80;
    private static final String BILI_SEARCH = "https://api.bilibili.com/x/web-interface/search/type";
    private static final String BILI_UA = Net.DESKTOP_UA;

    private static final Pattern BRACKETS = Pattern.compile("[\\[\\(【（][^\\]\\)】）]*[\\]\\)】）]");
    private static final Pattern RELEASE_TAGS = Pattern.compile("(?i)\\b(1080p|720p|2160p|4k|bluray|blu-ray|web-dl|webrip|hdtv|x264|x265|hevc|h264|aac|hdr|remux|proper|repack)\\b");
    private static final Pattern EP_SUFFIX = Pattern.compile("(?i)(第\\s*[0-9一二两三四五六七八九十百]+\\s*[集话話期季部]|s\\d{1,2}e\\d{1,2}|s\\d{1,2}|season\\s*\\d+)");
    private static final Pattern SEASON_RE = Pattern.compile("(?i)(?:第\\s*([0-9一二两三四五六七八九十]{1,3})\\s*季|season\\s*([0-9]{1,2}))");
    private static final Pattern HTML_TAG = Pattern.compile("(?s)<[^>]+>");
    private static final Pattern COLOR_RE = Pattern.compile("^#[0-9a-fA-F]{6}$");
    private static final Pattern DM_RE = Pattern.compile("<d\\s+p=\"([^\"]*)\">(.*?)</d>", Pattern.DOTALL);
    private static final Pattern EP_NUM_RE = Pattern.compile("第\\s*(\\d{1,4})\\s*[集话期]");

    private final Store store;
    private final File cacheDir;
    private final File localFile;
    private final Object lock = new Object();
    private JSONObject local = new JSONObject();

    private String biliCookie = "";
    private long biliAt = 0;

    public DanmakuService(Store store, File cacheDir, File dataDir) {
        this.store = store;
        this.cacheDir = cacheDir;
        this.localFile = new File(dataDir, "danmaku-local.json");
        try { if (cacheDir != null && !cacheDir.exists()) cacheDir.mkdirs(); } catch (Exception ignored) {}
        loadLocal();
    }

    // ------------------------------------------------------------------ local pool

    private synchronized void loadLocal() {
        try {
            if (localFile.exists()) {
                String raw = readFileText(localFile);
                JSONObject o = JsonUtil.parseObj(raw, null);
                if (o != null) local = o;
            }
        } catch (Exception ignored) {}
    }

    private void saveLocalLocked() {
        try {
            File tmp = new File(localFile.getAbsolutePath() + ".tmp");
            try (FileOutputStream fos = new FileOutputStream(tmp)) {
                fos.write(local.toString().getBytes(StandardCharsets.UTF_8));
            }
            if (!tmp.renameTo(localFile)) {
                try (FileOutputStream fos = new FileOutputStream(localFile)) {
                    fos.write(local.toString().getBytes(StandardCharsets.UTF_8));
                }
            }
        } catch (Exception ignored) {}
    }

    public JSONArray localItems(String key) {
        synchronized (lock) {
            JSONArray a = local.optJSONArray(key);
            return a == null ? new JSONArray() : JsonUtil.copy(a);
        }
    }

    public JSONObject send(String key, String text, int mode, String color, int size, double at) throws Exception {
        key = key == null ? "" : key.trim();
        if (key.isEmpty() || key.length() > 200) throw new IOException("缺少弹幕所属影片标识");
        text = text == null ? "" : text.trim().replaceAll("\\s+", " ");
        if (text.isEmpty()) throw new IOException("弹幕内容不能为空");
        if (text.codePointCount(0, text.length()) > MAX_LOCAL_TEXT) {
            text = text.substring(0, text.offsetByCodePoints(0, MAX_LOCAL_TEXT));
        }
        if (mode != 1 && mode != 4 && mode != 5) mode = 1;
        if (color == null || !COLOR_RE.matcher(color).matches()) color = "#FFFFFF";
        if (size < 14 || size > 44) size = 24;
        if (Double.isNaN(at) || Double.isInfinite(at) || at < 0) at = 0;
        if (at > 86400 * 12) at = 86400 * 12;
        JSONObject item = new JSONObject();
        item.put("id", "local-" + System.nanoTime());
        item.put("time", Math.round(at * 100) / 100.0);
        item.put("mode", mode);
        item.put("color", color.toUpperCase(Locale.ROOT));
        item.put("size", size);
        item.put("text", text);
        item.put("source", "local");
        item.put("author", "我");
        synchronized (lock) {
            if (local.length() >= 120 && !local.has(key)) {
                Iterator<String> it = local.keys();
                if (it.hasNext()) local.remove(it.next());
            }
            JSONArray list = local.optJSONArray(key);
            if (list == null) list = new JSONArray();
            list.put(item);
            if (list.length() > 2000) {
                JSONArray cut = new JSONArray();
                for (int i = list.length() - 2000; i < list.length(); i++) cut.put(list.opt(i));
                list = cut;
            }
            local.put(key, list);
            saveLocalLocked();
        }
        return item;
    }

    public void clearLocal(String key) {
        synchronized (lock) {
            local.remove(key);
            saveLocalLocked();
        }
    }

    // ------------------------------------------------------------------ local danmaku file import

    public int importFile(String key, String fileName, byte[] data) throws Exception {
        key = key == null ? "" : key.trim();
        if (key.isEmpty() || key.length() > 200) throw new IOException("缺少弹幕所属影片标识");
        if (data == null || data.length == 0) throw new IOException("文件为空");
        if (data.length > 16 * 1024 * 1024) throw new IOException("弹幕文件超过 16 MB");
        String text = new String(data, StandardCharsets.UTF_8);
        if (!text.isEmpty() && text.charAt(0) == '\uFEFF') text = text.substring(1);
        String low = fileName == null ? "" : fileName.toLowerCase(Locale.ROOT);
        String trimmed = text.trim();
        JSONArray items = null;
        if (trimmed.startsWith("<") || low.endsWith(".xml")) items = parseBiliXmlItems(text);
        if ((items == null || items.length() == 0) && (trimmed.startsWith("{") || trimmed.startsWith("[") || low.endsWith(".json"))) {
            try { items = parseJsonItems(trimmed); } catch (Exception ignored) {}
        }
        if ((items == null || items.length() == 0) && trimmed.startsWith("<")) items = parseBiliXmlItems(text);
        if (items == null || items.length() == 0) throw new IOException("无法识别的弹幕文件：支持 B 站 XML 与 JSON（弹弹play / 通用数组）");
        if (items.length() > 8000) {
            JSONArray cut = new JSONArray();
            for (int i = 0; i < 8000; i++) cut.put(items.opt(i));
            items = cut;
        }
        synchronized (lock) {
            if (local.length() >= 120 && !local.has(key)) {
                Iterator<String> it = local.keys();
                if (it.hasNext()) local.remove(it.next());
            }
            JSONArray list = local.optJSONArray(key);
            if (list == null) list = new JSONArray();
            for (int i = 0; i < items.length(); i++) list.put(items.opt(i));
            if (list.length() > 6000) {
                JSONArray cut = new JSONArray();
                for (int i = list.length() - 6000; i < list.length(); i++) cut.put(list.opt(i));
                list = cut;
            }
            local.put(key, list);
            saveLocalLocked();
        }
        return items.length();
    }

    private static JSONArray parseBiliXmlItems(String text) {
        JSONArray out = new JSONArray();
        Matcher m = DM_RE.matcher(text);
        int seq = 0;
        while (m.find()) {
            String p = m.group(1);
            String txt = unescapeXml(m.group(2)).trim();
            if (txt.isEmpty()) continue;
            String[] parts = p.split(",", -1);
            if (parts.length < 4) continue;
            double at;
            try { at = Double.parseDouble(parts[0].trim()); } catch (Exception e) { continue; }
            int mode;
            try { mode = Integer.parseInt(parts[1].trim()); } catch (Exception e) { mode = 1; }
            if (mode == 6) mode = 1; else if (mode == 7) mode = 5;
            int size;
            try { size = Integer.parseInt(parts[2].trim()); } catch (Exception e) { size = 24; }
            if (size < 14 || size > 44) size = 24;
            long colorNum = 0xFFFFFF;
            try { colorNum = Long.parseLong(parts[3].trim()); } catch (Exception ignored) {}
            try {
                JSONObject it = new JSONObject();
                it.put("id", "import-" + seq + "-" + m.start());
                it.put("time", Math.round(at * 100) / 100.0);
                it.put("mode", mode);
                it.put("color", String.format(Locale.ROOT, "#%06X", colorNum & 0xFFFFFF));
                it.put("size", size);
                it.put("text", txt);
                it.put("source", "import");
                it.put("author", "导入");
                out.put(it);
            } catch (Exception ignored) {}
            seq++;
        }
        return out;
    }

    private JSONArray parseJsonItems(String text) {
        JSONArray arr = null;
        try {
            Object root = new org.json.JSONTokener(text).nextValue();
            if (root instanceof JSONArray) arr = (JSONArray) root;
            else if (root instanceof JSONObject) {
                JSONObject o = (JSONObject) root;
                if (o.optJSONArray("comments") != null) arr = o.optJSONArray("comments");
                else if (o.optJSONArray("items") != null) arr = o.optJSONArray("items");
                else if (o.optJSONObject("data") != null) {
                    JSONObject d = o.optJSONObject("data");
                    if (d.optJSONArray("comments") != null) arr = d.optJSONArray("comments");
                    else if (d.optJSONArray("items") != null) arr = d.optJSONArray("items");
                }
            }
        } catch (Exception e) { return new JSONArray(); }
        JSONArray out = new JSONArray();
        if (arr == null) return out;
        for (int i = 0; i < arr.length(); i++) {
            JSONObject m = arr.optJSONObject(i);
            if (m == null) continue;
            String p = JsonUtil.str(m, "p");
            if (!p.isEmpty()) {
                String[] parts = p.split(",", -1);
                String txt = !JsonUtil.str(m, "m").isEmpty() ? JsonUtil.str(m, "m") : JsonUtil.str(m, "text");
                if (txt.trim().isEmpty() || parts.length < 3) continue;
                double at;
                try { at = Double.parseDouble(parts[0].trim()); } catch (Exception e) { continue; }
                int mode;
                try { mode = Integer.parseInt(parts[1].trim()); } catch (Exception e) { mode = 1; }
                if (mode == 6) mode = 1; else if (mode == 7) mode = 5;
                long colorNum = 0xFFFFFF;
                try { colorNum = Long.parseLong(parts[2].trim()); } catch (Exception ignored) {}
                try {
                    JSONObject it = new JSONObject();
                    it.put("id", "import-" + i);
                    it.put("time", Math.round(at * 100) / 100.0);
                    it.put("mode", mode);
                    it.put("color", String.format(Locale.ROOT, "#%06X", colorNum & 0xFFFFFF));
                    it.put("size", 24);
                    it.put("text", txt.trim());
                    it.put("source", "import");
                    it.put("author", "导入");
                    out.put(it);
                } catch (Exception ignored) {}
                continue;
            }
            String txt = JsonUtil.str(m, "text");
            if (txt.trim().isEmpty()) continue;
            double at = JsonUtil.d(m, "time", 0);
            int mode = JsonUtil.i(m, "mode", 1);
            if (mode != 1 && mode != 4 && mode != 5) mode = 1;
            String color = JsonUtil.str(m, "color");
            if (!COLOR_RE.matcher(color).matches()) color = "#FFFFFF";
            try {
                JSONObject it = new JSONObject();
                it.put("id", "import-" + i);
                it.put("time", Math.round(at * 100) / 100.0);
                it.put("mode", mode);
                it.put("color", color);
                it.put("size", 24);
                it.put("text", txt.trim());
                it.put("source", "import");
                it.put("author", "导入");
                out.put(it);
            } catch (Exception ignored) {}
        }
        return out;
    }

    // ------------------------------------------------------------------ title helpers

    private static boolean isWordChar(int cp) { return Character.isLetterOrDigit(cp); }

    static String cleanTitle(String s) {
        if (s == null) return "";
        s = s.trim();
        s = BRACKETS.matcher(s).replaceAll(" ");
        s = EP_SUFFIX.matcher(s).replaceAll(" ");
        s = RELEASE_TAGS.matcher(s).replaceAll(" ");
        int dash = s.indexOf('-');
        if (dash > 2) s = s.substring(0, dash);
        s = s.replace('_', ' ').replace('.', ' ');
        return s.replace('\u3000', ' ').replaceAll("\\s+", " ").trim();
    }

    private static String normStr(String s) {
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
        String x = normStr(a), y = normStr(b);
        if (x.isEmpty() || y.isEmpty()) return 0;
        if (x.equals(y)) return 1;
        if (x.codePointCount(0, x.length()) == 1 || y.codePointCount(0, y.length()) == 1) {
            return (x.contains(y) || y.contains(x)) ? 0.7 : 0;
        }
        Set<String> ba = bigrams(x), bb = bigrams(y);
        if (ba.isEmpty() || bb.isEmpty()) return 0;
        int inter = 0;
        for (String k : ba) if (bb.contains(k)) inter++;
        double sim = 2.0 * inter / (ba.size() + bb.size());
        if (y.contains(x) || x.contains(y)) sim = Math.max(sim, 0.7);
        return sim;
    }

    private static Set<String> bigrams(String s) {
        Set<String> set = new HashSet<>();
        int[] cps = s.codePoints().toArray();
        if (cps.length == 1) { set.add(s); return set; }
        for (int i = 0; i + 1 < cps.length; i++) set.add(new String(cps, i, 2));
        return set;
    }

    private static int parseSeason(String title) {
        Matcher m = SEASON_RE.matcher(title == null ? "" : title);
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
        if (raw.length() == 3) {
            int a = cn.indexOf(raw.charAt(0)), b = cn.indexOf(raw.charAt(2));
            if (raw.charAt(1) == '十' && a >= 0 && b >= 0) return (a == 9 ? 10 : a + 1) * 10 + (b == 9 ? 10 : b + 1);
        }
        return 0;
    }

    // ------------------------------------------------------------------ cache

    private static String sha1(String s) {
        try {
            MessageDigest md = MessageDigest.getInstance("SHA-1");
            byte[] d = md.digest(s.getBytes(StandardCharsets.UTF_8));
            StringBuilder sb = new StringBuilder();
            for (byte b : d) sb.append(String.format("%02x", b));
            return sb.toString();
        } catch (Exception e) { return Integer.toHexString(s.hashCode()); }
    }

    private File cacheFile(JSONObject req) {
        if (cacheDir == null) return null;
        String title = cleanTitle(JsonUtil.str(req, "title")).toLowerCase(Locale.ROOT);
        if (title.isEmpty()) title = JsonUtil.str(req, "title").trim().toLowerCase(Locale.ROOT);
        String raw = title + "|" + JsonUtil.str(req, "year").trim() + "|s" + JsonUtil.i(req, "season", 0) + "|e" + JsonUtil.i(req, "episode", 0) + "|m3";
        String ck = JsonUtil.str(req, "candidate").trim();
        if (!ck.isEmpty()) raw += "|c=" + ck;
        return new File(cacheDir, sha1(raw) + ".json");
    }

    private JSONObject readCache(JSONObject req) {
        File f = cacheFile(req);
        if (f == null || !f.exists()) return null;
        try {
            JSONObject doc = JsonUtil.parseObj(readFileText(f), null);
            if (doc == null) return null;
            JSONArray items = doc.optJSONArray("items");
            if (items == null || items.length() == 0) return null;
            long at = JsonUtil.l(doc, "at", 0) * 1000L;
            if (System.currentTimeMillis() - at > CACHE_TTL_MS) return null;
            JSONObject res = new JSONObject();
            res.put("items", items);
            res.put("count", items.length());
            res.put("source", JsonUtil.str(doc, "source"));
            res.put("matchedTitle", JsonUtil.str(doc, "matchedTitle"));
            res.put("cached", true);
            res.put("message", "已使用本地缓存");
            res.put("providers", new JSONArray());
            return res;
        } catch (Exception e) { return null; }
    }

    private void writeCache(JSONObject req, JSONObject res) {
        File f = cacheFile(req);
        if (f == null) return;
        JSONArray items = res.optJSONArray("items");
        if (items == null || items.length() == 0) return;
        try {
            JSONObject doc = new JSONObject();
            doc.put("items", items);
            doc.put("source", JsonUtil.str(res, "source"));
            doc.put("matchedTitle", JsonUtil.str(res, "matchedTitle"));
            doc.put("at", System.currentTimeMillis() / 1000);
            File tmp = new File(f.getAbsolutePath() + ".tmp");
            try (FileOutputStream fos = new FileOutputStream(tmp)) {
                fos.write(doc.toString().getBytes(StandardCharsets.UTF_8));
            }
            if (!tmp.renameTo(f)) {
                try (FileOutputStream fos = new FileOutputStream(f)) {
                    fos.write(doc.toString().getBytes(StandardCharsets.UTF_8));
                }
            }
        } catch (Exception ignored) {}
    }

    // ------------------------------------------------------------------ fetch entry

    static class Outcome {
        JSONArray items = new JSONArray();
        String matchedTitle = "";
        String err = "";
        boolean ok() { return err.isEmpty() && items.length() > 0; }
    }

    public JSONObject fetch(JSONObject req, JSONObject cfg) {
        JSONObject res = new JSONObject();
        JSONArray providers = new JSONArray();
        try {
            res.put("items", new JSONArray());
            res.put("count", 0);
            res.put("source", "");
            res.put("matchedTitle", "");
            res.put("cached", false);
            res.put("message", "");
            res.put("providers", providers);
        } catch (Exception ignored) {}

        String rawTitle = JsonUtil.str(req, "title");
        if (rawTitle.trim().isEmpty()) {
            try { res.put("message", "缺少片名，无法匹配弹幕"); } catch (Exception ignored) {}
            return res;
        }
        if (JsonUtil.i(req, "season", 0) < 0) { try { req.put("season", 0); } catch (Exception ignored) {} }
        if (JsonUtil.i(req, "episode", 0) < 0) { try { req.put("episode", 0); } catch (Exception ignored) {} }
        String candPick = JsonUtil.str(req, "candidate").trim();
        if (!candPick.isEmpty()) return fetchCandidate(req, cfg, candPick);
        if (!JsonUtil.b(req, "force", false)) {
            JSONObject cached = readCache(req);
            if (cached != null) return cached;
        }

        List<String> msgs = new ArrayList<>();
        String custom = JsonUtil.str(cfg, "customUrl").trim();
        String appId = JsonUtil.str(cfg, "dandanAppId").trim();
        String secret = JsonUtil.str(cfg, "dandanAppSecret").trim();
        boolean bili = cfg == null || cfg.isNull("bilibili") || JsonUtil.b(cfg, "bilibili", true);

        if (!custom.isEmpty()) {
            java.util.Set<String> seenCustom = new java.util.HashSet<>();
            int ci = 0;
            for (String base : custom.split("[,，;；\\s]+")) {
                base = base.trim();
                if (base.isEmpty() || !seenCustom.add(base)) continue;
                ci++;
                String nm = ci == 1 ? "danmu_api" : "danmu_api-" + ci;
                Outcome out = fetchCustom(req, base);
                addProvider(providers, nm, out, msgs);
                if (finish(res, out, nm, msgs)) { writeCache(req, res); return res; }
            }
        }
        if (!appId.isEmpty() && !secret.isEmpty()) {
            Outcome out = fetchDandan(req, cfg);
            addProvider(providers, "弹弹play", out, msgs);
            if (finish(res, out, "弹弹play", msgs)) { writeCache(req, res); return res; }
        }
        if (bili) {
            Outcome pgc = fetchBiliPGC(req);
            addProvider(providers, "哔哩哔哩番剧", pgc, msgs);
            if (finish(res, pgc, "哔哩哔哩番剧", msgs)) { writeCache(req, res); return res; }
            Outcome iq = IqiyiDanmaku.auto(req);
            addProvider(providers, "爱奇艺", iq, msgs);
            if (finish(res, iq, "爱奇艺", msgs)) { writeCache(req, res); return res; }
            Outcome out = fetchBiliUGC(req);
            addProvider(providers, "bilibili", out, msgs);
            if (finish(res, out, "bilibili", msgs)) { writeCache(req, res); return res; }
        }
        try {
            if (providers.length() == 0) {
                res.put("message", "没有启用在线弹幕源。可在「设置 → 弹幕」打开 Bilibili 公开弹幕，或填写弹弹play / danmu_api 配置。");
            } else if (!msgs.isEmpty()) {
                res.put("message", String.join("；", msgs));
            }
        } catch (Exception ignored) {}
        return res;
    }

    private static void addProvider(JSONArray providers, String name, Outcome out, List<String> msgs) {
        try {
            JSONObject st = new JSONObject();
            st.put("name", name);
            st.put("ok", out.ok());
            st.put("count", out.items.length());
            if (out.ok()) st.put("message", out.items.length() + " 条");
            else if (!out.err.isEmpty()) { st.put("message", out.err); msgs.add(name + "：" + out.err); }
            else { st.put("message", "没有找到弹幕"); msgs.add(name + "：没有找到弹幕"); }
            providers.put(st);
        } catch (Exception ignored) {}
    }

    private static boolean finish(JSONObject res, Outcome out, String name, List<String> msgs) {
        if (!out.ok()) return false;
        try {
            JSONArray items = out.items;
            items = sortAndLimit(items);
            res.put("items", items);
            res.put("count", items.length());
            res.put("source", name);
            res.put("matchedTitle", out.matchedTitle);
            res.put("message", "已加载 " + items.length() + " 条弹幕 · " + name);
            return true;
        } catch (Exception e) { return false; }
    }

    private static JSONArray sortAndLimit(JSONArray items) {
        List<JSONObject> list = new ArrayList<>();
        for (int i = 0; i < items.length(); i++) {
            JSONObject o = items.optJSONObject(i);
            if (o != null) list.add(o);
        }
        Collections.sort(list, new Comparator<JSONObject>() {
            @Override public int compare(JSONObject a, JSONObject b) {
                return Double.compare(JsonUtil.d(a, "time", 0), JsonUtil.d(b, "time", 0));
            }
        });
        JSONArray out = new JSONArray();
        for (int i = 0; i < list.size() && i < MAX_ITEMS; i++) out.put(list.get(i));
        return out;
    }

    // ------------------------------------------------------------------ HTTP helpers

    private static String readFileText(File f) throws IOException {
        java.io.FileInputStream in = new java.io.FileInputStream(f);
        try {
            java.io.ByteArrayOutputStream bos = new java.io.ByteArrayOutputStream();
            byte[] buf = new byte[8192]; int n;
            while ((n = in.read(buf)) > 0) bos.write(buf, 0, n);
            return new String(bos.toByteArray(), StandardCharsets.UTF_8);
        } finally { try { in.close(); } catch (Exception ignored) {} }
    }

    private synchronized String ensureBiliCookie(boolean force) {
        if (!force && !biliCookie.isEmpty() && System.currentTimeMillis() - biliAt < 25 * 60 * 1000L) return biliCookie;
        try {
            Map<String, String> h = Net.headers("User-Agent", BILI_UA, "Referer", "https://www.bilibili.com/");
            String body = Net.getText("https://api.bilibili.com/x/frontend/finger/spi", h, 6000, 7000, 1 << 20);
            JSONObject m = JsonUtil.parseObj(body, null);
            JSONObject data = m == null ? null : m.optJSONObject("data");
            String b3 = data == null ? "" : JsonUtil.str(data, "b_3");
            if (!b3.isEmpty()) { biliCookie = b3; biliAt = System.currentTimeMillis(); return b3; }
        } catch (Exception ignored) {}
        return "";
    }

    private String biliGet(String url, String referer) throws IOException {
        IOException last = null;
        for (int attempt = 0; attempt < 2; attempt++) {
            String cookie = ensureBiliCookie(attempt > 0);
            Map<String, String> h = Net.headers(
                    "User-Agent", BILI_UA,
                    "Referer", referer,
                    "Accept", "application/json, text/plain, */*",
                    "Accept-Language", "zh-CN,zh;q=0.9,en;q=0.6");
            if (!cookie.isEmpty()) h.put("Cookie", "buvid3=" + cookie);
            Net.Resp r = null;
            try {
                r = Net.open("GET", url, h, null, 7000, 9000, 4);
                if (r.code == 412 || r.code == 403) {
                    try { Net.readAll(r, 4096); } catch (Exception ignored) {}
                    if (attempt == 0) continue;
                    throw new IOException("Bilibili 返回 HTTP " + r.code);
                }
                byte[] data = Net.readAll(r, 8 << 20);
                if (r.code < 200 || r.code >= 300) throw new IOException("Bilibili 返回 HTTP " + r.code);
                return new String(data, StandardCharsets.UTF_8);
            } catch (IOException e) {
                last = e;
                if (attempt == 0 && e.getMessage() != null && (e.getMessage().contains("412") || e.getMessage().contains("403"))) continue;
                throw e;
            }
        }
        throw last == null ? new IOException("Bilibili 请求失败") : last;
    }

    // ------------------------------------------------------------------ Bilibili XML parse

    static JSONArray parseBiliDM(String raw, long cid, double offset, String source) {
        JSONArray out = new JSONArray();
        if (raw == null) return out;
        if (raw.startsWith("\ufeff")) raw = raw.substring(1);
        raw = raw.trim();
        Matcher m = DM_RE.matcher(raw);
        int idx = 0;
        while (m.find()) {
            String p = m.group(1);
            String text = m.group(2);
            idx++;
            String[] fields = p.split(",");
            if (fields.length < 4) continue;
            double t;
            try { t = Double.parseDouble(fields[0].trim()); } catch (Exception e) { continue; }
            if (t < 0) continue;
            int modeRaw;
            try { modeRaw = Integer.parseInt(fields[1].trim()); } catch (Exception e) { modeRaw = 1; }
            int mode;
            switch (modeRaw) {
                case 1: case 2: case 3: case 6: mode = 1; break;
                case 4: mode = 4; break;
                case 5: mode = 5; break;
                default: continue;
            }
            int size;
            try { size = Integer.parseInt(fields[2].trim()); } catch (Exception e) { size = 25; }
            if (size < 14 || size > 44) size = 25;
            String color = "#FFFFFF";
            try {
                long cnum = Long.parseLong(fields[3].trim());
                if (cnum > 0x202020 && cnum <= 0xFFFFFF) color = String.format(Locale.ROOT, "#%06X", cnum);
            } catch (Exception ignored) {}
            text = text.trim();
            if (text.startsWith("<![CDATA[") && text.endsWith("]]>")) text = text.substring(9, text.length() - 3);
            text = unescapeXml(text).replace('\u3000', ' ').replaceAll("\\s+", " ").trim();
            if (text.isEmpty()) continue;
            if (text.codePointCount(0, text.length()) > 140) text = text.substring(0, text.offsetByCodePoints(0, 140));
            try {
                JSONObject o = new JSONObject();
                o.put("id", "bili-" + cid + "-" + idx);
                o.put("time", Math.round((t + offset) * 100) / 100.0);
                o.put("mode", mode);
                o.put("color", color);
                o.put("size", size);
                o.put("text", text);
                o.put("source", source);
                out.put(o);
            } catch (Exception ignored) {}
        }
        return out;
    }

    private static String unescapeXml(String s) {
        if (s == null) return "";
        return s.replace("&lt;", "<").replace("&gt;", ">").replace("&quot;", "\"")
                .replace("&apos;", "'").replace("&#39;", "'")
                .replace("&#x27;", "'").replace("&nbsp;", " ")
                .replace("&amp;", "&");
    }

    private JSONArray fetchPageDM(String referer, long cid, double offset) throws IOException {
        Map<String, String> h = Net.headers(
                "User-Agent", BILI_UA,
                "Referer", referer,
                "Accept", "application/xml,text/xml,*/*",
                "Accept-Encoding", "gzip, deflate");
        Net.Resp r = Net.open("GET", "https://comment.bilibili.com/" + cid + ".xml", h, null, 7000, 9000, 4);
        if (r.code < 200 || r.code >= 300) {
            try { Net.readAll(r, 1024); } catch (Exception ignored) {}
            throw new IOException("弹幕文件返回 HTTP " + r.code);
        }
        byte[] raw = Net.readAll(r, 12 << 20);
        JSONArray items = parseBiliDM(new String(raw, StandardCharsets.UTF_8), cid, offset, "bilibili");
        if (items.length() == 0) throw new IOException("该视频没有可用弹幕（可能已关闭弹幕或需要登录）");
        return items;
    }

    // ------------------------------------------------------------------ Bilibili PGC (bangumi / film)

    static class PgcHit { long seasonId; String title = ""; String orgTitle = ""; String typeName = ""; double score; }
    static class PgcEpisode { long cid; long epId; String title = ""; String longTitle = ""; int duration; }
    static class BiliVideo { String bvid = ""; String title = ""; int duration; int play; String author = ""; }
    static class BiliPage { long cid; int page; String part = ""; int duration; }

    private List<PgcHit> searchPGC(String searchType, String keyword) throws IOException {
        String url = BILI_SEARCH + "?search_type=" + enc(searchType) + "&keyword=" + enc(keyword) + "&page=1";
        String body = biliGet(url, "https://search.bilibili.com/");
        JSONObject m = JsonUtil.parseObj(body, null);
        if (m == null) throw new IOException("Bilibili 番剧搜索响应解析失败");
        long code = JsonUtil.l(m, "code", 0);
        if (code != 0) throw new IOException("Bilibili 番剧搜索失败（" + code + " " + JsonUtil.str(m, "message") + "）");
        JSONObject data = m.optJSONObject("data");
        JSONArray arr = data == null ? null : data.optJSONArray("result");
        List<PgcHit> out = new ArrayList<>();
        if (arr == null) return out;
        for (int i = 0; i < arr.length(); i++) {
            JSONObject rm = arr.optJSONObject(i);
            if (rm == null) continue;
            long sid = JsonUtil.l(rm, "season_id", 0);
            String title = cleanBiliTitle(JsonUtil.str(rm, "title"));
            if (sid == 0 || title.isEmpty()) continue;
            PgcHit h = new PgcHit();
            h.seasonId = sid; h.title = title;
            h.orgTitle = cleanBiliTitle(JsonUtil.str(rm, "org_title"));
            h.typeName = JsonUtil.str(rm, "season_type_name");
            out.add(h);
        }
        return out;
    }

    private static String cleanBiliTitle(String s) {
        s = HTML_TAG.matcher(s == null ? "" : s).replaceAll("");
        s = unescapeXml(s).replace('\u3000', ' ');
        return s.replaceAll("\\s+", " ").trim();
    }

    private static double scorePGCHit(JSONObject req, PgcHit h) {
        String qTitle = JsonUtil.str(req, "title");
        double sim = dice(qTitle, h.title);
        if (sim < 0.55) sim = Math.max(sim, dice(qTitle, h.orgTitle));
        if (sim < 0.75) return -1000;
        double score = sim * 100;
        if (sim >= 0.9) score += 20;
        int sn = parseSeason(h.title);
        int candSeason = sn == 0 ? 1 : sn;
        int wantSeason = JsonUtil.i(req, "season", 0);
        if (wantSeason <= 0) wantSeason = 1;
        if (candSeason != wantSeason) return -1000;
        score += 22;
        String typ = JsonUtil.str(req, "type");
        if (typ.contains("动画") || typ.contains("动漫") || typ.contains("番")) {
            if ("番剧".equals(h.typeName)) score += 10;
        } else if (typ.contains("电影") || typ.contains("剧") || typ.contains("综艺") || typ.contains("纪录")) {
            if ("电影".equals(h.typeName) || "电视剧".equals(h.typeName) || "纪录片".equals(h.typeName) || "综艺".equals(h.typeName)) score += 10;
        }
        if (JsonUtil.i(req, "episode", 0) == 0 && sn > 1) score -= 8;
        return score;
    }

    private String[] seasonEpisodes(long seasonId, List<PgcEpisode> eps) throws IOException {
        String body = biliGet("https://api.bilibili.com/pgc/view/web/season?season_id=" + seasonId, "https://www.bilibili.com/");
        JSONObject m = JsonUtil.parseObj(body, null);
        if (m == null) throw new IOException("Bilibili 番剧详情解析失败");
        long code = JsonUtil.l(m, "code", 0);
        if (code != 0) throw new IOException("Bilibili 番剧详情失败（" + code + "）");
        JSONObject result = m.optJSONObject("result");
        if (result == null) throw new IOException("番剧详情为空");
        String title = JsonUtil.str(result, "title");
        JSONArray epArr = result.optJSONArray("episodes");
        if (epArr != null) {
            for (int i = 0; i < epArr.length(); i++) {
                JSONObject em = epArr.optJSONObject(i);
                if (em == null) continue;
                long cid = JsonUtil.l(em, "cid", 0);
                if (cid <= 0) continue;
                PgcEpisode e = new PgcEpisode();
                e.cid = cid; e.epId = JsonUtil.l(em, "ep_id", 0);
                e.title = JsonUtil.str(em, "title");
                e.longTitle = cleanBiliTitle(JsonUtil.str(em, "long_title"));
                e.duration = (int) (JsonUtil.l(em, "duration", 0) / 1000);
                eps.add(e);
            }
        }
        if (eps.isEmpty()) throw new IOException("番剧没有可用剧集");
        return new String[]{title};
    }

    private static boolean isEpisodeTitle(String part, int ep) {
        if (part == null) return false;
        String up = part.toUpperCase(Locale.ROOT);
        String[] pats = {"第" + ep + "集", "第" + ep + "话", "第" + ep + "期", "E" + ep, "EP" + ep, " P" + ep};
        for (String p : pats) if (up.contains(p.toUpperCase(Locale.ROOT))) return true;
        return false;
    }

    private static PgcEpisode pickPGCEpisode(JSONObject req, List<PgcEpisode> eps) {
        List<PgcEpisode> clean = new ArrayList<>();
        for (PgcEpisode e : eps) {
            String t = (e.title + " " + e.longTitle).toUpperCase(Locale.ROOT);
            if (t.contains("PV") || t.contains("预告") || t.contains("花絮")) continue;
            clean.add(e);
        }
        if (clean.isEmpty()) return null;
        int want = JsonUtil.i(req, "episode", 0);
        if (want > 0) {
            for (PgcEpisode e : clean) if (e.title.trim().equals(String.valueOf(want))) return e;
            for (PgcEpisode e : clean) if (isEpisodeTitle(e.longTitle, want) || isEpisodeTitle(e.title, want)) return e;
            if (want <= clean.size()) return clean.get(want - 1);
            for (PgcEpisode e : clean) {
                try { if (Integer.parseInt(e.title.trim()) == want) return e; } catch (Exception ignored) {}
            }
            return null;
        }
        for (PgcEpisode e : clean) {
            if (e.title.contains("原版") || e.title.contains("国语") || e.title.contains("中文")) return e;
        }
        return clean.get(0);
    }

    private Outcome fetchBiliPGC(JSONObject req) {
        Outcome out = new Outcome();
        if (JsonUtil.i(req, "season", 0) <= 1) {
            int sn = parseSeason(JsonUtil.str(req, "title"));
            if (sn > 0) { try { req.put("season", sn); } catch (Exception ignored) {} }
        }
        String title = cleanTitle(JsonUtil.str(req, "title"));
        if (title.isEmpty()) title = JsonUtil.str(req, "title").trim();
        Map<Long, Boolean> seen = new HashMap<>();
        List<PgcHit> hits = new ArrayList<>();
        for (String st : new String[]{"media_bangumi", "media_ft"}) {
            List<PgcHit> list;
            try { list = searchPGC(st, title); } catch (Exception e) { continue; }
            long forcedSeason = JsonUtil.l(req, "forcedSeason", 0L);
            for (PgcHit h : list) {
                if (forcedSeason > 0 && h.seasonId != forcedSeason) continue;
                if (seen.containsKey(h.seasonId)) continue;
                seen.put(h.seasonId, true);
                h.score = scorePGCHit(req, h);
                if (forcedSeason <= 0 && h.score < -500) continue;
                hits.add(h);
            }
        }
        if (hits.isEmpty()) { out.err = "Bilibili 番剧/影视库没有匹配条目"; return out; }
        Collections.sort(hits, new Comparator<PgcHit>() {
            @Override public int compare(PgcHit a, PgcHit b) { return Double.compare(b.score, a.score); }
        });
        String lastErr = null;
        long forcedSeason2 = JsonUtil.l(req, "forcedSeason", 0L);
        for (int i = 0; i < hits.size() && i < 4; i++) {
            PgcHit h = hits.get(i);
            if (forcedSeason2 <= 0 && h.score < 62) break;
            try {
                List<PgcEpisode> eps = new ArrayList<>();
                String seasonTitle = seasonEpisodes(h.seasonId, eps)[0];
                PgcEpisode ep = pickPGCEpisode(req, eps);
                if (ep == null) { lastErr = "《" + seasonTitle + "》没有第 " + JsonUtil.i(req, "episode", 0) + " 集"; continue; }
                JSONArray items = fetchPageDM("https://www.bilibili.com/bangumi/play/ep" + ep.epId, ep.cid, 0);
                String label = seasonTitle;
                if (!ep.longTitle.isEmpty()) label += " · " + ep.longTitle;
                else if (!ep.title.isEmpty()) label += " · 第" + ep.title + "集";
                out.items = items; out.matchedTitle = label;
                return out;
            } catch (Exception e) { lastErr = e.getMessage(); }
        }
        out.err = lastErr == null ? "Bilibili 番剧/影视库没有可用弹幕" : lastErr;
        return out;
    }

    // ------------------------------------------------------------------ Bilibili UGC fallback

    private List<BiliVideo> searchVideos(String keyword) throws IOException {
        String url = BILI_SEARCH + "?search_type=video&keyword=" + enc(keyword) + "&page=1";
        String body = biliGet(url, "https://search.bilibili.com/");
        JSONObject m = JsonUtil.parseObj(body, null);
        if (m == null) throw new IOException("Bilibili 搜索响应解析失败");
        long code = JsonUtil.l(m, "code", 0);
        if (code != 0) {
            String msg = JsonUtil.str(m, "message");
            if (msg.isEmpty()) msg = "被风控拦截";
            throw new IOException("Bilibili 搜索失败（" + code + " " + msg + "）");
        }
        JSONObject data = m.optJSONObject("data");
        JSONArray arr = data == null ? null : data.optJSONArray("result");
        List<BiliVideo> out = new ArrayList<>();
        if (arr == null) return out;
        for (int i = 0; i < arr.length(); i++) {
            JSONObject rm = arr.optJSONObject(i);
            if (rm == null) continue;
            String bvid = JsonUtil.str(rm, "bvid");
            String title = cleanBiliTitle(JsonUtil.str(rm, "title"));
            if (bvid.isEmpty() || title.isEmpty()) continue;
            BiliVideo v = new BiliVideo();
            v.bvid = bvid; v.title = title;
            v.duration = parseBiliDuration(JsonUtil.str(rm, "duration"));
            v.play = (int) JsonUtil.l(rm, "play", 0);
            v.author = JsonUtil.str(rm, "author");
            out.add(v);
        }
        return out;
    }

    private static int parseBiliDuration(String s) {
        int n = 0;
        for (String p : (s == null ? "" : s).trim().split(":")) {
            try { n = n * 60 + Integer.parseInt(p.trim()); } catch (Exception ignored) {}
        }
        return n;
    }

    private static double candidateScore(JSONObject req, BiliVideo v) {
        double score = 0;
        double sim = dice(JsonUtil.str(req, "title"), v.title);
        score += sim * 100;
        if (sim >= 0.9) score += 22;
        else if (sim >= 0.7) score += 10;
        else if (sim < 0.45) score -= 45;
        int ep = JsonUtil.i(req, "episode", 0);
        if (ep > 0) {
            String upper = v.title.toUpperCase(Locale.ROOT);
            String[] pats = {"第" + ep + "集", "第" + ep + "话", "第" + ep + "期", "E" + ep, "EP" + ep, String.format(Locale.ROOT, " %02d", ep), String.format(Locale.ROOT, "_%02d", ep)};
            boolean matched = false;
            for (String p : pats) if (upper.contains(p.toUpperCase(Locale.ROOT))) { matched = true; break; }
            if (matched) score += 28;
            else {
                Matcher m = EP_NUM_RE.matcher(v.title);
                if (m.find()) {
                    try { if (Integer.parseInt(m.group(1)) != ep) score -= 35; } catch (Exception ignored) {}
                }
            }
        }
        double reqDur = JsonUtil.d(req, "duration", 0);
        if (reqDur > 0 && v.duration > 0) {
            double diff = Math.abs((double) v.duration - reqDur);
            double ratio = diff / Math.max(reqDur, 1);
            if (diff <= 75 || ratio <= 0.06) score += 34;
            else if (ratio <= 0.16) score += 12;
            else if (ratio > 0.38) score -= 50;
            if (reqDur > 600 && v.duration < 120) score -= 45;
        } else if (v.duration > 0) {
            score += Math.min(10, Math.log10(v.duration + 1) * 4);
        }
        if (v.play > 100000) score += 3;
        return score;
    }

    private List<BiliPage> biliPages(String bvid) throws IOException {
        String body = biliGet("https://api.bilibili.com/x/player/pagelist?bvid=" + enc(bvid), "https://www.bilibili.com/video/" + bvid);
        JSONObject m = JsonUtil.parseObj(body, null);
        if (m == null) throw new IOException("Bilibili 分P响应解析失败");
        long code = JsonUtil.l(m, "code", 0);
        if (code != 0) throw new IOException("Bilibili 分P信息失败（" + code + "）");
        JSONArray arr = m.optJSONArray("data");
        List<BiliPage> out = new ArrayList<>();
        if (arr != null) {
            for (int i = 0; i < arr.length(); i++) {
                JSONObject pm = arr.optJSONObject(i);
                if (pm == null) continue;
                BiliPage p = new BiliPage();
                p.cid = JsonUtil.l(pm, "cid", 0);
                p.page = JsonUtil.i(pm, "page", 0);
                p.part = JsonUtil.str(pm, "part");
                p.duration = JsonUtil.i(pm, "duration", 0);
                if (p.cid > 0) out.add(p);
            }
        }
        if (out.isEmpty()) throw new IOException("视频没有可用分P");
        return out;
    }

    private static boolean closeDuration(double a, double b) {
        if (a <= 0 || b <= 0) return false;
        double diff = Math.abs(a - b);
        return diff <= 90 || diff / Math.max(a, b) <= 0.15;
    }

    private static List<BiliPage> pickPages(JSONObject req, List<BiliPage> pages, List<Double> offsets) {
        double total = 0;
        for (BiliPage p : pages) total += p.duration;
        int ep = JsonUtil.i(req, "episode", 0);
        double reqDur = JsonUtil.d(req, "duration", 0);
        if (pages.size() == 1) { offsets.add(0.0); return new ArrayList<>(pages); }
        if (ep > 0) {
            for (BiliPage p : pages) if (p.page == ep) { offsets.add(0.0); return Collections.singletonList(p); }
            for (BiliPage p : pages) if (isEpisodeTitle(p.part, ep)) { offsets.add(0.0); return Collections.singletonList(p); }
            if (ep == 1 && pages.size() > 12) { offsets.add(0.0); return Collections.singletonList(pages.get(0)); }
        }
        if (pages.size() <= 12) {
            if (reqDur > 0 && closeDuration(total, reqDur)) {
                double acc = 0;
                for (BiliPage p : pages) { offsets.add(acc); acc += p.duration; }
                return new ArrayList<>(pages);
            }
            if (closeDuration(pages.get(0).duration, reqDur)) { offsets.add(0.0); return Collections.singletonList(pages.get(0)); }
            if (reqDur <= 0 && pages.size() <= 4) {
                double acc = 0;
                for (BiliPage p : pages) { offsets.add(acc); acc += p.duration; }
                return new ArrayList<>(pages);
            }
        }
        return null;
    }

    private Outcome fetchBiliUGC(JSONObject req) {
        Outcome out = new Outcome();
        String forcedBvid = JsonUtil.str(req, "forcedBvid").trim();
        if (!forcedBvid.isEmpty()) {
            try {
                List<BiliPage> pages = biliPages(forcedBvid);
                List<Double> offsets = new ArrayList<>();
                List<BiliPage> sel = pickPages(req, pages, offsets);
                if (sel == null) { out.err = "该视频是分P合集，时长不匹配当前影片"; return out; }
                JSONArray all = new JSONArray();
                for (int i = 0; i < sel.size(); i++) {
                    JSONArray part = fetchPageDM("https://www.bilibili.com/video/" + forcedBvid, sel.get(i).cid, offsets.get(i));
                    for (int j = 0; j < part.length(); j++) all.put(part.opt(j));
                }
                if (all.length() == 0) { out.err = "该视频没有可用弹幕（可能已关闭弹幕或需要登录）"; return out; }
                out.items = all;
                out.matchedTitle = JsonUtil.str(req, "title");
                return out;
            } catch (Exception e) {
                out.err = e.getMessage() == null ? "Bilibili 弹幕加载失败" : e.getMessage();
                return out;
            }
        }
        String title = cleanTitle(JsonUtil.str(req, "title"));
        if (title.isEmpty()) title = JsonUtil.str(req, "title").trim();
        int ep = JsonUtil.i(req, "episode", 0);
        List<String> queries = new ArrayList<>();
        if (ep > 0) {
            queries.add(title + " 第" + ep + "集");
            queries.add(title + " 第" + ep + "话");
            queries.add(title);
        } else queries.add(title);
        List<BiliVideo> vids = new ArrayList<>();
        Set<String> seen = new HashSet<>();
        String lastErr = null;
        for (String q : queries) {
            try {
                for (BiliVideo v : searchVideos(q)) {
                    if (seen.add(v.bvid)) vids.add(v);
                }
            } catch (Exception e) { lastErr = e.getMessage(); }
            if (vids.size() >= 8) break;
        }
        if (vids.isEmpty()) {
            out.err = lastErr == null ? "Bilibili 没有搜索到相关视频" : lastErr;
            return out;
        }
        final List<BiliVideo> ranked = new ArrayList<>(vids);
        final Map<String, Double> scores = new HashMap<>();
        for (BiliVideo v : ranked) scores.put(v.bvid, candidateScore(req, v));
        Collections.sort(ranked, new Comparator<BiliVideo>() {
            @Override public int compare(BiliVideo a, BiliVideo b) { return Double.compare(scores.get(b.bvid), scores.get(a.bvid)); }
        });
        String firstErr = null;
        int tried = 0;
        for (BiliVideo v : ranked) {
            if (scores.get(v.bvid) < 45) continue;
            if (tried >= 4) break;
            tried++;
            try {
                List<BiliPage> pages = biliPages(v.bvid);
                List<Double> offsets = new ArrayList<>();
                List<BiliPage> sel = pickPages(req, pages, offsets);
                if (sel == null) { if (firstErr == null) firstErr = "视频《" + v.title + "》是分P合集，时长不匹配当前影片"; continue; }
                JSONArray all = new JSONArray();
                for (int i = 0; i < sel.size(); i++) {
                    JSONArray part = fetchPageDM("https://www.bilibili.com/video/" + v.bvid, sel.get(i).cid, offsets.get(i));
                    for (int j = 0; j < part.length(); j++) all.put(part.opt(j));
                }
                if (all.length() == 0) throw new IOException("没有可用弹幕");
                out.items = all; out.matchedTitle = v.title;
                return out;
            } catch (Exception e) { if (firstErr == null) firstErr = e.getMessage(); }
        }
        out.err = firstErr == null ? "Bilibili 没有与当前影片足够匹配的视频" : firstErr;
        return out;
    }

    private Outcome fetchBilibili(JSONObject req) {
        Outcome pgc = fetchBiliPGC(req);
        if (pgc.ok()) return pgc;
        Outcome ugc = fetchBiliUGC(req);
        if (ugc.ok()) return ugc;
        return new Outcome() {{
            err = ugc.err != null && !ugc.err.isEmpty() ? ugc.err : pgc.err;
        }};
    }

    // ------------------------------------------------------------------ DandanPlay (signed)

    private String signedDandanGet(JSONObject cfg, String path, String query) throws IOException {
        String appId = JsonUtil.str(cfg, "dandanAppId").trim();
        String secret = JsonUtil.str(cfg, "dandanAppSecret").trim();
        String ts = String.valueOf(System.currentTimeMillis() / 1000);
        String sig;
        try {
            MessageDigest md = MessageDigest.getInstance("SHA-256");
            byte[] d = md.digest((appId + ts + path + secret).getBytes(StandardCharsets.UTF_8));
            sig = Base64.getEncoder().encodeToString(d);
        } catch (Exception e) { throw new IOException("签名失败"); }
        String ua = JsonUtil.str(cfg, "dandanUa").trim();
        if (ua.isEmpty()) ua = "Mujian/1.0";
        String url = "https://api.dandanplay.net" + path + (query.isEmpty() ? "" : "?" + query);
        Map<String, String> h = Net.headers("User-Agent", ua, "Accept", "application/json", "X-AppId", appId, "X-Timestamp", ts, "X-Signature", sig);
        Net.Resp r = Net.open("GET", url, h, null, 7000, 9000, 3);
        byte[] data = Net.readAll(r, 10 << 20);
        if (r.code < 200 || r.code >= 300) {
            String body = new String(data, StandardCharsets.UTF_8);
            JSONObject m = JsonUtil.parseObj(body, null);
            String msg = m == null ? "" : JsonUtil.str(m, "errorMessage");
            throw new IOException("弹弹play 返回 HTTP " + r.code + (msg.isEmpty() ? "" : "：" + msg));
        }
        return new String(data, StandardCharsets.UTF_8);
    }

    // Lists every online source that matches the title so the player can show
    // a 弹幕源 picker (same contract as the Go backend).
    public JSONArray candidates(JSONObject req, JSONObject cfg) {
        JSONArray out = new JSONArray();
        String title = cleanTitle(JsonUtil.str(req, "title"));
        if (title.isEmpty()) title = JsonUtil.str(req, "title").trim();
        if (title.isEmpty()) return out;
        int ep = JsonUtil.i(req, "episode", 0);
        try {
            if (JsonUtil.i(req, "season", 0) <= 1) {
                int sn = parseSeason(JsonUtil.str(req, "title"));
                if (sn > 0) req.put("season", sn);
            }
            Map<Long, Boolean> seen = new HashMap<>();
            List<PgcHit> hits = new ArrayList<>();
            for (String st : new String[]{"media_bangumi", "media_ft"}) {
                List<PgcHit> list;
                try { list = searchPGC(st, title); } catch (Exception e) { continue; }
                for (PgcHit h : list) {
                    if (seen.containsKey(h.seasonId)) continue;
                    seen.put(h.seasonId, true);
                    h.score = scorePGCHit(req, h);
                    if (h.score >= 62) hits.add(h);
                }
            }
            Collections.sort(hits, new Comparator<PgcHit>() {
                @Override public int compare(PgcHit a, PgcHit b) { return Double.compare(b.score, a.score); }
            });
            for (int i = 0; i < hits.size() && i < 3; i++) {
                PgcHit h = hits.get(i);
                JSONObject o = new JSONObject();
                o.put("id", "pgc|" + h.seasonId); o.put("provider", "bilibili-pgc");
                o.put("label", "哔哩哔哩番剧 · " + h.title); o.put("title", h.title);
                out.put(o);
            }
        } catch (Exception ignored) {}
        try {
            JSONArray iq = IqiyiDanmaku.candidates(req);
            for (int i = 0; i < iq.length(); i++) out.put(iq.opt(i));
        } catch (Exception ignored) {}
        try {
            List<String> queries = new ArrayList<>();
            if (ep > 0) { queries.add(title + " 第" + ep + "集"); queries.add(title + " 第" + ep + "话"); }
            queries.add(title);
            List<BiliVideo> vids = new ArrayList<>();
            Set<String> seen = new HashSet<>();
            for (String q : queries) {
                try { for (BiliVideo v : searchVideos(q)) if (seen.add(v.bvid)) vids.add(v); } catch (Exception ignored) {}
                if (vids.size() >= 14) break;
            }
            final List<BiliVideo> ranked = new ArrayList<>(vids);
            final Map<String, Double> scores = new HashMap<>();
            for (BiliVideo v : ranked) scores.put(v.bvid, candidateScore(req, v));
            Collections.sort(ranked, new Comparator<BiliVideo>() {
                @Override public int compare(BiliVideo a, BiliVideo b) { return Double.compare(scores.get(b.bvid), scores.get(a.bvid)); }
            });
            int added = 0;
            for (BiliVideo v : ranked) {
                if (added >= 6 || scores.get(v.bvid) < 45) break;
                JSONObject o = new JSONObject();
                o.put("id", "bili|" + v.bvid); o.put("provider", "bilibili");
                o.put("label", "哔哩哔哩 · " + v.title); o.put("title", v.title); o.put("duration", v.duration);
                out.put(o); added++;
            }
        } catch (Exception ignored) {}
        try {
            String appId = JsonUtil.str(cfg, "dandanAppId").trim();
            String secret = JsonUtil.str(cfg, "dandanAppSecret").trim();
            if (!appId.isEmpty() && !secret.isEmpty()) {
                String q = "anime=" + enc(title) + (ep > 0 ? "&episode=" + ep : "");
                JSONObject m = JsonUtil.parseObj(signedDandanGet(cfg, "/api/v2/search/episodes", q), null);
                JSONArray animes = m == null ? null : m.optJSONArray("animes");
                int added = 0;
                if (animes != null) {
                    for (int i = 0; i < animes.length() && added < 3; i++) {
                        JSONObject a = animes.optJSONObject(i);
                        if (a == null) continue;
                        JSONArray eps = a.optJSONArray("episodes");
                        if (eps == null || eps.length() == 0) continue;
                        JSONObject e = eps.optJSONObject(0);
                        if (e == null) continue;
                        String eid = JsonUtil.str(e, "episodeId");
                        if (eid.isEmpty()) continue;
                        JSONObject o = new JSONObject();
                        o.put("id", "dandan|" + eid); o.put("provider", "dandan");
                        o.put("label", "弹弹play · " + JsonUtil.str(a, "animeTitle")); o.put("title", JsonUtil.str(a, "animeTitle"));
                        out.put(o); added++;
                    }
                }
            }
        } catch (Exception ignored) {}
        return out;
    }

    private JSONObject fetchCandidate(JSONObject req, JSONObject cfg, String cand) {
        JSONObject res = new JSONObject();
        try {
            res.put("items", new JSONArray()); res.put("count", 0); res.put("source", "");
            res.put("matchedTitle", ""); res.put("candidate", cand); res.put("message", ""); res.put("providers", new JSONArray());
        } catch (Exception ignored) {}
        if (!JsonUtil.b(req, "force", false)) {
            JSONObject cached = readCache(req);
            if (cached != null) { try { cached.put("candidate", cand); } catch (Exception ignored) {} return cached; }
        }
        String[] p = cand.split("\\|");
        Outcome out = new Outcome();
        String name = "";
        try {
            if (p.length >= 2 && "pgc".equals(p[0])) {
                name = "哔哩哔哩番剧";
                req.put("forcedSeason", Long.parseLong(p[1]));
                out = fetchBiliPGC(req);
            } else if (p.length >= 2 && "bili".equals(p[0])) {
                name = "哔哩哔哩";
                req.put("forcedBvid", p[1]);
                out = fetchBiliUGC(req);
            } else if (p.length >= 2 && "dandan".equals(p[0])) {
                name = "弹弹play";
                out = fetchDandanEpisode(cfg, p[1], JsonUtil.str(req, "title"));
            } else if (p.length >= 2 && "iqiyi".equals(p[0])) {
                name = "爱奇艺";
                out = IqiyiDanmaku.fetch(req, p[1]);
            } else {
                res.put("message", "未知的弹幕源");
                return res;
            }
        } catch (Exception e) {
            try { res.put("message", e.getMessage() == null ? "弹幕源加载失败" : e.getMessage()); } catch (Exception ignored) {}
            return res;
        }
        if (!out.ok()) {
            try { res.put("message", out.err.isEmpty() ? "没有可用弹幕" : out.err); } catch (Exception ignored) {}
            return res;
        }
        try {
            JSONArray items = sortAndLimit(out.items);
            res.put("items", items); res.put("count", items.length()); res.put("source", name);
            res.put("matchedTitle", out.matchedTitle.isEmpty() ? JsonUtil.str(req, "title") : out.matchedTitle);
            res.put("message", "已加载 " + items.length() + " 条弹幕 · " + name);
            writeCache(req, res);
        } catch (Exception ignored) {}
        return res;
    }

    private Outcome fetchDandanEpisode(JSONObject cfg, String episodeId, String title) {
        Outcome out = new Outcome();
        try {
            String cbody = signedDandanGet(cfg, "/api/v2/comment/" + enc(episodeId), "withRelated=true&chConvert=1");
            JSONObject cm = JsonUtil.parseObj(cbody, null);
            JSONArray comments = cm == null ? null : cm.optJSONArray("comments");
            JSONArray items = new JSONArray();
            if (comments != null) {
                for (int i = 0; i < comments.length(); i++) {
                    JSONObject c = comments.optJSONObject(i);
                    if (c == null) continue;
                    String[] pp = JsonUtil.str(c, "p").split(",");
                    if (pp.length < 3) continue;
                    double t; try { t = Double.parseDouble(pp[0]); } catch (Exception e) { continue; }
                    int mode = 1; try { mode = Integer.parseInt(pp[1]); } catch (Exception ignored) {}
                    if (mode != 4 && mode != 5) mode = 1;
                    String color = "#FFFFFF";
                    try {
                        long cnum = Long.parseLong(pp[2]);
                        if (cnum > 0x202020 && cnum <= 0xFFFFFF) color = String.format(Locale.ROOT, "#%06X", cnum);
                    } catch (Exception ignored) {}
                    String text = JsonUtil.str(c, "m").replaceAll("\\s+", " ").trim();
                    if (text.isEmpty()) continue;
                    JSONObject o = new JSONObject();
                    o.put("id", "dandan-" + JsonUtil.str(c, "cid") + "-" + i);
                    o.put("time", Math.round(t * 100) / 100.0);
                    o.put("mode", mode); o.put("color", color); o.put("size", 25);
                    o.put("text", text); o.put("source", "dandanplay");
                    items.put(o);
                }
            }
            if (items.length() == 0) { out.err = "弹弹play 没有可用弹幕"; return out; }
            out.items = items; out.matchedTitle = title;
            return out;
        } catch (Exception e) {
            out.err = e.getMessage() == null ? "弹弹play 请求失败" : e.getMessage();
            return out;
        }
    }

    private Outcome fetchDandan(JSONObject req, JSONObject cfg) {
        Outcome out = new Outcome();
        try {
            String title = cleanTitle(JsonUtil.str(req, "title"));
            if (title.isEmpty()) title = JsonUtil.str(req, "title").trim();
            String q = "anime=" + enc(title);
            int ep = JsonUtil.i(req, "episode", 0);
            if (ep > 0) q += "&episode=" + ep;
            String body = signedDandanGet(cfg, "/api/v2/search/episodes", q);
            JSONObject m = JsonUtil.parseObj(body, null);
            if (m == null) throw new IOException("弹弹play 响应解析失败");
            JSONArray animes = m.optJSONArray("animes");
            if (animes == null || animes.length() == 0) { out.err = "弹弹play 没有搜索到相关条目"; return out; }
            // pick the best anime
            int bestIdx = -1; double bestSim = 0;
            for (int i = 0; i < animes.length(); i++) {
                JSONObject a = animes.optJSONObject(i);
                if (a == null) continue;
                double sim = dice(JsonUtil.str(req, "title"), JsonUtil.str(a, "animeTitle"));
                if (sim > bestSim) { bestSim = sim; bestIdx = i; }
            }
            if (bestIdx < 0 || bestSim < 0.5) { out.err = "弹弹play 没有足够匹配的条目"; return out; }
            JSONObject anime = animes.optJSONObject(bestIdx);
            JSONArray eps = anime == null ? null : anime.optJSONArray("episodes");
            if (eps == null || eps.length() == 0) { out.err = "弹弹play 条目没有剧集"; return out; }
            String episodeId = "";
            String epTitle = "";
            if (ep > 0) {
                for (int i = 0; i < eps.length(); i++) {
                    JSONObject e = eps.optJSONObject(i);
                    if (e == null) continue;
                    String t = JsonUtil.str(e, "episodeTitle");
                    if (isEpisodeTitle(t, ep) || t.trim().equals(String.valueOf(ep))) { episodeId = JsonUtil.str(e, "episodeId"); epTitle = t; break; }
                }
                if (episodeId.isEmpty() && ep <= eps.length()) {
                    JSONObject e = eps.optJSONObject(ep - 1);
                    if (e != null) { episodeId = JsonUtil.str(e, "episodeId"); epTitle = JsonUtil.str(e, "episodeTitle"); }
                }
            } else {
                JSONObject e = eps.optJSONObject(0);
                if (e != null) { episodeId = JsonUtil.str(e, "episodeId"); epTitle = JsonUtil.str(e, "episodeTitle"); }
            }
            if (episodeId.isEmpty()) { out.err = "弹弹play 没有匹配到剧集"; return out; }
            String cbody = signedDandanGet(cfg, "/api/v2/comment/" + enc(episodeId), "withRelated=true&chConvert=1");
            JSONObject cm = JsonUtil.parseObj(cbody, null);
            JSONArray comments = cm == null ? null : cm.optJSONArray("comments");
            JSONArray items = new JSONArray();
            if (comments != null) {
                for (int i = 0; i < comments.length(); i++) {
                    JSONObject c = comments.optJSONObject(i);
                    if (c == null) continue;
                    String[] p = JsonUtil.str(c, "p").split(",");
                    if (p.length < 3) continue;
                    double t; try { t = Double.parseDouble(p[0]); } catch (Exception e) { continue; }
                    int mode = 1; try { mode = Integer.parseInt(p[1]); } catch (Exception ignored) {}
                    if (mode != 4 && mode != 5) mode = 1;
                    String color = "#FFFFFF";
                    try {
                        long cnum = Long.parseLong(p[2]);
                        if (cnum > 0x202020 && cnum <= 0xFFFFFF) color = String.format(Locale.ROOT, "#%06X", cnum);
                    } catch (Exception ignored) {}
                    String text = JsonUtil.str(c, "m").replaceAll("\\s+", " ").trim();
                    if (text.isEmpty()) continue;
                    JSONObject o = new JSONObject();
                    o.put("id", "dandan-" + JsonUtil.str(c, "cid") + "-" + i);
                    o.put("time", Math.round(t * 100) / 100.0);
                    o.put("mode", mode); o.put("color", color); o.put("size", 25);
                    o.put("text", text); o.put("source", "dandanplay");
                    items.put(o);
                }
            }
            if (items.length() == 0) { out.err = "弹弹play 没有可用弹幕"; return out; }
            String label = JsonUtil.str(anime, "animeTitle") + (epTitle.isEmpty() ? "" : " · " + epTitle);
            out.items = items; out.matchedTitle = label;
            return out;
        } catch (Exception e) {
            out.err = e.getMessage() == null ? "弹弹play 请求失败" : e.getMessage();
            return out;
        }
    }

    // ------------------------------------------------------------------ danmu_api (self-hosted compatible)

    private static String customPrefix(String base) {
        base = base == null ? "" : base.trim().replaceAll("/+$", "");
        if (base.isEmpty()) return "";
        if (!base.contains("://")) base = "http://" + base;
        int i = base.toLowerCase(Locale.ROOT).indexOf("/api/v2");
        if (i > 0) return base.substring(0, i + 7);
        return base + "/api/v2";
    }

    private Outcome fetchCustom(JSONObject req, String base) {
        Outcome out = new Outcome();
        try {
            String prefix = customPrefix(base);
            if (prefix.isEmpty()) { out.err = "danmu_api 地址为空"; return out; }
            String title = cleanTitle(JsonUtil.str(req, "title"));
            if (title.isEmpty()) title = JsonUtil.str(req, "title").trim();
            int ep = JsonUtil.i(req, "episode", 0);
            String q = "anime=" + enc(title) + (ep > 0 ? "&episode=" + ep : "");
            String body = Net.getText(prefix + "/search/episodes?" + q, Net.headers("User-Agent", "Mujian/1.0", "Accept", "application/json"), 7000, 9000, 8 << 20);
            String episodeId = pickCustomEpisode(body);
            String label = "";
            if (episodeId.isEmpty()) {
                String b2 = Net.getText(prefix + "/search/anime?keyword=" + enc(title), Net.headers("User-Agent", "Mujian/1.0"), 7000, 9000, 8 << 20);
                String animeId = pickCustomAnimeId(b2, JsonUtil.str(req, "title"));
                if (!animeId.isEmpty()) {
                    String b3 = Net.getText(prefix + "/bangumi/" + enc(animeId), Net.headers("User-Agent", "Mujian/1.0"), 7000, 9000, 8 << 20);
                    episodeId = pickCustomEpisode(b3);
                }
                if (episodeId.isEmpty()) { out.err = "danmu_api 没有搜索到相关条目"; return out; }
            }
            String cbody = Net.getText(prefix + "/comment/" + enc(episodeId) + "?withRelated=true", Net.headers("User-Agent", "Mujian/1.0"), 7000, 12000, 12 << 20);
            JSONArray items;
            String trimmed = cbody.trim();
            if (trimmed.startsWith("{")) {
                items = itemsFromDandanComments(JsonUtil.parseObj(trimmed, null), "danmu_api");
            } else {
                items = parseBiliDM(trimmed, 0, 0, "danmu_api");
            }
            if (items.length() == 0) { out.err = "danmu_api 没有可用弹幕"; return out; }
            out.items = items; out.matchedTitle = label;
            return out;
        } catch (Exception e) {
            out.err = e.getMessage() == null ? "danmu_api 请求失败" : e.getMessage();
            return out;
        }
    }

    private static JSONArray findAnimes(JSONObject m) {
        if (m == null) return null;
        JSONArray a = m.optJSONArray("animes");
        if (a != null) return a;
        Object data = m.opt("data");
        if (data instanceof JSONObject) { JSONArray b = ((JSONObject) data).optJSONArray("animes"); if (b != null) return b; }
        if (data instanceof JSONArray) return (JSONArray) data;
        return null;
    }

    private static String pickCustomAnimeId(String body, String title) {
        JSONObject m = JsonUtil.parseObj(body.trim(), null);
        JSONArray animes = findAnimes(m);
        if (animes == null) return "";
        int best = -1; double bestSim = 0;
        for (int i = 0; i < animes.length(); i++) {
            JSONObject a = animes.optJSONObject(i);
            if (a == null) continue;
            double sim = dice(title, JsonUtil.str(a, "animeTitle"));
            if (sim > bestSim) { bestSim = sim; best = i; }
        }
        if (best < 0 || bestSim < 0.5) return "";
        return JsonUtil.str(animes.optJSONObject(best), "animeId");
    }

    private static String pickCustomEpisode(String body) {
        JSONObject m = JsonUtil.parseObj(body.trim(), null);
        JSONArray animes = findAnimes(m);
        if (animes == null) return "";
        for (int i = 0; i < animes.length(); i++) {
            JSONObject a = animes.optJSONObject(i);
            if (a == null) continue;
            JSONArray eps = a.optJSONArray("episodes");
            if (eps == null) continue;
            for (int j = 0; j < eps.length(); j++) {
                JSONObject e = eps.optJSONObject(j);
                if (e == null) continue;
                String id = JsonUtil.str(e, "episodeId");
                if (!id.isEmpty()) return id;
            }
        }
        return "";
    }

    private static JSONArray itemsFromDandanComments(JSONObject m, String source) {
        JSONArray out = new JSONArray();
        if (m == null) return out;
        JSONArray comments = m.optJSONArray("comments");
        if (comments == null) return out;
        for (int i = 0; i < comments.length(); i++) {
            JSONObject c = comments.optJSONObject(i);
            if (c == null) continue;
            String[] p = JsonUtil.str(c, "p").split(",");
            if (p.length < 3) continue;
            double t; try { t = Double.parseDouble(p[0]); } catch (Exception e) { continue; }
            int mode = 1; try { mode = Integer.parseInt(p[1]); } catch (Exception ignored) {}
            if (mode != 4 && mode != 5) mode = 1;
            String color = "#FFFFFF";
            try {
                long cnum = Long.parseLong(p[2]);
                if (cnum > 0x202020 && cnum <= 0xFFFFFF) color = String.format(Locale.ROOT, "#%06X", cnum);
            } catch (Exception ignored) {}
            String text = JsonUtil.str(c, "m").replaceAll("\\s+", " ").trim();
            if (text.isEmpty()) continue;
            try {
                JSONObject o = new JSONObject();
                o.put("id", source + "-" + JsonUtil.str(c, "cid") + "-" + i);
                o.put("time", Math.round(t * 100) / 100.0);
                o.put("mode", mode); o.put("color", color); o.put("size", 25);
                o.put("text", text); o.put("source", source);
                out.put(o);
            } catch (Exception ignored) {}
        }
        return out;
    }

    private static String enc(String s) {
        try { return URLEncoder.encode(s == null ? "" : s, "UTF-8"); }
        catch (Exception e) { return s == null ? "" : s; }
    }
}
