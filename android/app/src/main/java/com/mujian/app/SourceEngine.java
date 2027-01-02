package com.mujian.app;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.IOException;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.Iterator;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.concurrent.Callable;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorCompletionService;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.Semaphore;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** VOD source registry: Apple CMS JSON/XML, TVBox native sites, M3U/TXT live lists. */
public class SourceEngine {
    private final Store store;
    private final ExecutorService pool = Executors.newCachedThreadPool();
    private final Map<String, Status> statuses = new ConcurrentHashMap<>();
    private final Map<String, CacheEntry> homeCache = new ConcurrentHashMap<>();
    private final Map<String, LiveCache> liveCache = new ConcurrentHashMap<>();
    private final Map<String, JSONObject> aggPool = new LinkedHashMap<>();
    private volatile long aggAt = 0;
    private final Map<String, JSONObject> detailCache = new ConcurrentHashMap<>();
    private final Map<String, Long> detailCacheAt = new ConcurrentHashMap<>();
    private final Map<String, JSONArray> catsCache = new ConcurrentHashMap<>();
    private final Map<String, Long> catsCacheAt = new ConcurrentHashMap<>();

    public static class Status {
        public String state = "idle";
        public long latencyMs = 0;
        public String error = "";
    }

    static class CacheEntry {
        long at; JSONArray sections;
    }

    static class LiveCache {
        long at; JSONArray channels;
    }

    static class FetchResult {
        byte[] body; String finalUrl;
    }

    public SourceEngine(Store s) { this.store = s; }

    public void reload() {
        homeCache.clear();
        liveCache.clear();
        JSONArray src = store.sources();
        java.util.Set<String> keys = new java.util.HashSet<>();
        for (int i = 0; i < src.length(); i++) {
            JSONObject c = src.optJSONObject(i);
            if (c != null) keys.add(JsonUtil.str(c, "key"));
        }
        statuses.keySet().retainAll(keys);
    }

    public void setStatus(String key, String state, long latency, String error) {
        Status st = statuses.computeIfAbsent(key, k -> new Status());
        st.state = state; st.latencyMs = latency; st.error = error == null ? "" : JsonUtil.trimRunes(error, 160);
    }

    public Status status(JSONObject cfg) {
        return statuses.get(JsonUtil.str(cfg, "key"));
    }

    public JSONArray statuses() {
        JSONArray out = new JSONArray();
        JSONArray src = store.sources();
        for (int i = 0; i < src.length(); i++) {
            JSONObject c = src.optJSONObject(i);
            if (c == null) continue;
            String key = JsonUtil.str(c, "key");
            Status st = statuses.get(key);
            try {
                JSONObject o = new JSONObject();
                o.put("key", key); o.put("name", JsonUtil.str(c, "name")); o.put("kind", JsonUtil.str(c, "kind"));
                o.put("state", st == null ? "idle" : st.state);
                o.put("latencyMs", st == null ? 0 : st.latencyMs);
                o.put("error", st == null ? "" : st.error);
                o.put("enabled", JsonUtil.b(c, "enabled", true));
                o.put("searchable", "m3u".equals(JsonUtil.str(c, "kind")) ? false : JsonUtil.b(c, "searchable", true));
                o.put("builtin", false);
                out.put(o);
            } catch (Exception ignored) {}
        }
        return out;
    }

    public JSONObject findConfig(String key) {
        JSONArray src = store.sources();
        for (int i = 0; i < src.length(); i++) {
            JSONObject c = src.optJSONObject(i);
            if (c != null && key.equals(JsonUtil.str(c, "key"))) return c;
        }
        return null;
    }

    // ------------------------------------------------------------------ CMS fetch & parse

    private Map<String, String> apiHeaders(JSONObject cfg) {
        Map<String, String> custom = new LinkedHashMap<>();
        JSONObject hs = cfg.optJSONObject("headers");
        if (hs != null) {
            Iterator<String> it = hs.keys();
            while (it.hasNext()) {
                String k = it.next();
                String v = JsonUtil.str(hs, k);
                if (!k.trim().isEmpty() && !v.isEmpty()) custom.put(k, v);
            }
        }
        Map<String, String> h = Net.defaultHeaders(custom);
        if (!custom.containsKey("Referer")) {
            String o = JsonUtil.origin(JsonUtil.str(cfg, "api"));
            if (!o.isEmpty()) h.put("Referer", o + "/");
        }
        return h;
    }

    private FetchResult cmsFetch(JSONObject cfg, Map<String, String> params, int connectMs, int readMs) throws IOException {
        String url = Net.buildURL(JsonUtil.str(cfg, "api"), params);
        Net.Resp r = Net.open("GET", url, apiHeaders(cfg), null, connectMs, readMs, 5);
        byte[] body = Net.readAll(r, 8 << 20);
        if (r.code < 200 || r.code >= 300) throw new IOException("HTTP " + r.code);
        FetchResult fr = new FetchResult(); fr.body = body; fr.finalUrl = r.finalUrl; return fr;
    }

    private static String pick(JSONObject o, String... keys) {
        return JsonUtil.str(o, keys);
    }

    private static String stripHtml(String s) {
        if (s == null) return "";
        String noTags = s.replaceAll("<[^>]+>", " ");
        return JsonUtil.collapse(android.text.Html.fromHtml(noTags, android.text.Html.FROM_HTML_MODE_LEGACY).toString());
    }

    private static String resolveUrl(String base, String ref) {
        String u = Net.resolve(base, ref == null ? "" : ref.trim());
        String low = u.toLowerCase();
        return (low.startsWith("http://") || low.startsWith("https://")) ? u : "";
    }

    private static JSONObject itemFromMap(JSONObject v, JSONObject cfg, String base) {
        try {
            String vodId = pick(v, "vod_id", "id", "video_id");
            String title = ContentFilter.clean(pick(v, "vod_name", "name", "title"));
            if (vodId.isEmpty() || title.isEmpty()) return null;
            String key = JsonUtil.str(cfg, "key");
            String type = ContentFilter.clean(pick(v, "type_name", "vod_class", "type"));
            String remarks = ContentFilter.clean(pick(v, "vod_remarks", "note", "remarks", "vod_state"));
            String actors = ContentFilter.clean(pick(v, "vod_actor", "actor"));
            String director = ContentFilter.clean(pick(v, "vod_director", "director"));
            if (ContentFilter.isSpam(title) || ContentFilter.isJunkType(type) || ContentFilter.isJunkType(remarks)
                    || ContentFilter.isAdult(title, type, remarks, actors, director) || ContentFilter.isAdultType(type)) return null;
            JSONObject it = new JSONObject();
            it.put("id", key + ":" + vodId);
            it.put("source", key);
            it.put("sourceName", JsonUtil.str(cfg, "name"));
            it.put("vodId", vodId);
            it.put("title", title);
            String en = pick(v, "vod_en", "vod_sub", "en_name").trim();
            if (!en.isEmpty() && !en.equals(title) && !ContentFilter.isPinyin(en)) it.put("originalTitle", en);
            it.put("year", pick(v, "vod_year", "year"));
            it.put("type", type);
            it.put("area", ContentFilter.clean(pick(v, "vod_area", "area")));
            it.put("lang", ContentFilter.clean(pick(v, "vod_lang", "lang")));
            it.put("remarks", remarks);
            it.put("poster", resolveUrl(base, pick(v, "vod_pic", "pic", "cover", "poster")));
            it.put("description", ContentFilter.cleanDesc(stripHtml(pick(v, "vod_content", "vod_blurb", "des", "description", "vod_intro"))));
            it.put("score", pick(v, "vod_score", "vod_douban_score", "score"));
            it.put("actors", actors);
            it.put("director", director);
            it.put("duration", pick(v, "vod_duration", "duration", "vod_total"));
            it.put("updatedAt", pick(v, "vod_time", "last", "vod_pubdate", "addtime"));
            String ref = JsonUtil.origin(base);
            if (!ref.isEmpty()) it.put("ref", ref);
            return it;
        } catch (Exception e) { return null; }
    }

    private static JSONArray parseCatsFromArray(JSONArray arr) {
        JSONArray out = new JSONArray();
        if (arr == null) return out;
        for (int i = 0; i < arr.length(); i++) {
            JSONObject c = arr.optJSONObject(i);
            if (c == null) continue;
            String id = pick(c, "tid", "type_id", "id");
            String name = ContentFilter.clean(pick(c, "name", "type_name"));
            if (id.isEmpty() || name.isEmpty() || ContentFilter.isAdultCategory(name)) continue;
            try { JSONObject o = new JSONObject(); o.put("id", id); o.put("name", name); out.put(o); } catch (Exception ignored) {}
        }
        return out;
    }

    private static JSONArray limited(JSONArray arr, int n) {
        if (arr == null) return new JSONArray();
        if (arr.length() <= n) return arr;
        JSONArray out = new JSONArray();
        for (int i = 0; i < n; i++) out.put(arr.opt(i));
        return out;
    }

    private static JSONArray dedupeItems(JSONArray items) {
        JSONArray out = new JSONArray();
        java.util.Set<String> seen = new java.util.HashSet<>();
        for (int i = 0; i < items.length(); i++) {
            JSONObject it = items.optJSONObject(i);
            if (it == null) continue;
            String k = JsonUtil.str(it, "id");
            if (seen.add(k)) out.put(it);
        }
        return out;
    }

    private static class Parsed {
        JSONArray items = new JSONArray();
        JSONArray cats = new JSONArray();
        JSONObject root;
    }

    private static boolean looksXml(JSONObject cfg, byte[] body) {
        String fmt = JsonUtil.str(cfg, "format");
        if ("xml".equals(fmt)) return true;
        if ("json".equals(fmt)) return false;
        String s = new String(body, 0, Math.min(body.length, 64), StandardCharsets.UTF_8).trim();
        return s.startsWith("<");
    }

    private Parsed parseJsonList(JSONObject cfg, byte[] body, String base) throws Exception {
        Parsed p = new Parsed();
        p.root = new JSONObject(new String(body, StandardCharsets.UTF_8));
        JSONArray list = p.root.optJSONArray("list");
        JSONObject data = p.root.optJSONObject("data");
        if (list == null && data != null) list = data.optJSONArray("list");
        if (list == null && p.root.opt("data") instanceof JSONArray) list = p.root.optJSONArray("data");
        if (list != null) {
            for (int i = 0; i < list.length(); i++) {
                JSONObject v = list.optJSONObject(i);
                if (v == null) continue;
                JSONObject it = itemFromMap(v, cfg, base);
                if (it != null && playPayloadUsable(v, base)) p.items.put(it);
            }
        }
        JSONArray cls = p.root.optJSONArray("class");
        if (cls == null && data != null) cls = data.optJSONArray("class");
        p.cats = parseCatsFromArray(cls);
        return p;
    }

    private static String xmlValue(String block, String tag) {
        Pattern pat = Pattern.compile("<" + tag + "[^>]*>((?:<!\\[CDATA\\[([\\s\\S]*?)\\]\\]>)|([\\s\\S]*?))</" + tag + ">", Pattern.CASE_INSENSITIVE);
        Matcher m = pat.matcher(block);
        if (!m.find()) return "";
        String v = m.group(2) != null ? m.group(2) : m.group(3);
        if (v == null) return "";
        return android.text.Html.fromHtml(v, android.text.Html.FROM_HTML_MODE_LEGACY).toString().trim();
    }

    private Parsed parseXmlList(JSONObject cfg, byte[] body, String base) {
        Parsed p = new Parsed();
        String text = new String(body, StandardCharsets.UTF_8);
        Matcher vm = Pattern.compile("<video>([\\s\\S]*?)</video>", Pattern.CASE_INSENSITIVE).matcher(text);
        while (vm.find()) {
            String b = vm.group(1);
            String id = xmlValue(b, "id");
            String name = ContentFilter.clean(xmlValue(b, "name"));
            if (id.isEmpty() || name.isEmpty()) continue;
            String type = ContentFilter.clean(xmlValue(b, "type"));
            String note = ContentFilter.clean(xmlValue(b, "note"));
            String actors = ContentFilter.clean(xmlValue(b, "actor"));
            String director = ContentFilter.clean(xmlValue(b, "director"));
            if (ContentFilter.isSpam(name) || ContentFilter.isJunkType(type) || ContentFilter.isJunkType(note)
                    || ContentFilter.isAdult(name, type, note, actors, director) || ContentFilter.isAdultType(type)) continue;
            String pu = xmlValue(b, "play_url");
            if (!pu.trim().isEmpty() && parsePlayLines(xmlValue(b, "play_from"), pu, base).length() == 0) continue;
            try {
                JSONObject it = new JSONObject();
                String key = JsonUtil.str(cfg, "key");
                it.put("id", key + ":" + id); it.put("source", key); it.put("sourceName", JsonUtil.str(cfg, "name")); it.put("vodId", id);
                it.put("title", name); it.put("year", xmlValue(b, "year")); it.put("type", type);
                it.put("area", ContentFilter.clean(xmlValue(b, "area"))); it.put("lang", xmlValue(b, "lang")); it.put("remarks", note);
                it.put("poster", resolveUrl(base, xmlValue(b, "pic")));
                it.put("description", ContentFilter.cleanDesc(stripHtml(xmlValue(b, "des"))));
                it.put("score", xmlValue(b, "score")); it.put("actors", actors); it.put("director", director);
                it.put("updatedAt", xmlValue(b, "last"));
                String ref = JsonUtil.origin(base); if (!ref.isEmpty()) it.put("ref", ref);
                p.items.put(it);
            } catch (Exception ignored) {}
        }
        Matcher cm = Pattern.compile("<ty\\b[^>]*\\bid=\"(\\d+)\"[^>]*>([\\s\\S]*?)</ty>", Pattern.CASE_INSENSITIVE).matcher(text);
        while (cm.find()) {
            String cname = ContentFilter.clean(stripHtml(cm.group(2)));
            if (cname.isEmpty() || ContentFilter.isAdultCategory(cname)) continue;
            try { JSONObject o = new JSONObject(); o.put("id", cm.group(1)); o.put("name", cname); p.cats.put(o); } catch (Exception ignored) {}
        }
        return p;
    }

    // Hide internal CMS flags such as "jinyingyun" / "ffm3u8": labels without
    // a Chinese character are shown as 线路 N instead.
    private static String displayLineName(String name, int idx) {
        if (name == null) return "线路 " + (idx + 1);
        String n = name.trim();
        if (n.isEmpty()) return "线路 " + (idx + 1);
        boolean han = false;
        for (int i = 0; i < n.length(); ) {
            int cp = n.codePointAt(i); i += Character.charCount(cp);
            if (Character.UnicodeScript.of(cp) == Character.UnicodeScript.HAN) { han = true; break; }
        }
        if (!han && n.length() >= 3 && !n.contains(" ")) return "线路 " + (idx + 1);
        return n;
    }

    private JSONArray parsePlayLines(String rawFrom, String rawUrls, String base) {
        JSONArray lines = new JSONArray();
        if (rawUrls == null || rawUrls.isEmpty()) return lines;
        String[] froms = rawFrom == null || rawFrom.isEmpty() ? new String[0] : rawFrom.split("\\$\\$\\$", -1);
        String[] groups = rawUrls.split("\\$\\$\\$", -1);
        Map<String, Integer> names = new LinkedHashMap<>();
        for (int gi = 0; gi < groups.length; gi++) {
            String from = gi < froms.length ? froms[gi].trim() : "线路 " + (gi + 1);
            if (ContentFilter.isJunkLine(from)) continue;
            from = displayLineName(from, lines.length());
            Integer cnt = names.get(from); names.put(from, (cnt == null ? 0 : cnt) + 1);
            if (cnt != null) from = from + " (" + (cnt + 1) + ")";
            JSONArray eps = new JSONArray();
            String[] parts = groups[gi].split("#", -1);
            for (String part : parts) {
                part = part.trim();
                if (part.isEmpty()) continue;
                String name = "", link = part;
                int d = part.indexOf('$');
                if (d >= 0) { name = part.substring(0, d).trim(); link = part.substring(d + 1).trim(); }
                String u = resolveUrl(base, link);
                if (u.isEmpty()) continue;
                name = ContentFilter.cleanEpisode(name, eps.length());
                try {
                    JSONObject ep = new JSONObject(); ep.put("name", name); ep.put("url", u); ep.put("index", eps.length());
                    eps.put(ep);
                } catch (Exception ignored) {}
            }
            if (eps.length() == 0) continue;
            try { JSONObject line = new JSONObject(); line.put("from", from); line.put("episodes", eps); lines.put(line); } catch (Exception ignored) {}
        }
        return lines;
    }

    // Rows whose explicit play_url exists but resolves to zero episode URLs
    // (e.g. from="a$$$b" with url="$$$") are dropped from every list so a
    // dead-end card never reaches the home page. Rows that omit the field
    // are kept: some CMS only fill it in the detail response.
    private boolean playPayloadUsable(JSONObject v, String base) {
        boolean present = false;
        String raw = "";
        if (v.has("vod_play_url")) { present = true; raw = v.optString("vod_play_url", ""); }
        else if (v.has("play_url")) { present = true; raw = v.optString("play_url", ""); }
        if (!present || raw == null || raw.trim().isEmpty()) return true;
        return parsePlayLines(pick(v, "vod_play_from", "play_from"), raw, base).length() > 0;
    }

    private JSONObject buildDetail(JSONObject v, JSONObject cfg, String base, String id) {
        // itemFromMap already rejects adult/spam/junk rows; if it returned null
        // the whole detail is refused instead of falling back to raw values.
        JSONObject it = itemFromMap(v, cfg, base);
        if (it == null) return null;
        String key = JsonUtil.str(cfg, "key");
        try {
            if (JsonUtil.str(it, "vodId").isEmpty()) {
                it.put("id", key + ":" + id); it.put("source", key); it.put("sourceName", JsonUtil.str(cfg, "name")); it.put("vodId", id);
            }
            String from = pick(v, "vod_play_from", "play_from");
            String urls = pick(v, "vod_play_url", "play_url");
            JSONArray lines = parsePlayLines(from, urls, base);
            it.put("lines", lines);
            if (JsonUtil.str(it, "description").isEmpty()) it.put("description", ContentFilter.cleanDesc(stripHtml(pick(v, "vod_blurb", "vod_content", "des"))));
        } catch (Exception ignored) {}
        return it;
    }

    private JSONArray cmsHome(JSONObject cfg) throws Exception {
        Map<String, String> q = new LinkedHashMap<>(); q.put("ac", "videolist"); q.put("pg", "1");
        FetchResult fr = cmsFetch(cfg, q, 3500, 5000);
        Parsed p = looksXml(cfg, fr.body) ? parseXmlList(cfg, fr.body, fr.finalUrl) : parseJsonList(cfg, fr.body, fr.finalUrl);
        JSONArray items = dedupeItems(p.items);
        if (items.length() == 0) throw new IOException("源未返回任何内容");
        JSONObject sec = new JSONObject();
        String key = JsonUtil.str(cfg, "key"), name = JsonUtil.str(cfg, "name");
        sec.put("id", key + ":latest"); sec.put("title", name + " · 最新上架");
        sec.put("subtitle", "最近上新的 " + Math.min(items.length(), 12) + " 部");
        sec.put("source", key); sec.put("sourceName", name); sec.put("items", limited(items, 14));
        return new JSONArray().put(sec);
    }

    public JSONObject home(boolean builtinOnly, boolean refresh) {
        long start = System.currentTimeMillis();
        TreeMap<Integer, JSONArray> ordered = new TreeMap<>();
        if (builtinOnly) {
            JSONObject res = new JSONObject();
            try { res.put("sections", new JSONArray()); res.put("sources", statuses()); res.put("tookMs", 0); } catch (Exception ignored) {}
            return res;
        }
        JSONArray src = store.sources();
        ExecutorCompletionService<Object[]> ecs = new ExecutorCompletionService<>(pool);
        int waitN = 0, idx = 0;
        for (int i = 0; i < src.length(); i++) {
            JSONObject cfg = src.optJSONObject(i);
            if (cfg == null || !JsonUtil.b(cfg, "enabled", true) || !"cms".equals(JsonUtil.str(cfg, "kind"))) continue;
            if (idx >= 12) break;
            int slot = idx++;
            String key = JsonUtil.str(cfg, "key");
            CacheEntry ce = homeCache.get(key);
            if (ce != null && !refresh && System.currentTimeMillis() - ce.at < 240000) { ordered.put(slot, ce.sections); continue; }
            waitN++;
            final JSONObject fcfg = JsonUtil.copy(cfg);
            ecs.submit((Callable<Object[]>) () -> {
                long t0 = System.currentTimeMillis();
                try {
                    JSONArray secs = cmsHome(fcfg);
                    long lat = System.currentTimeMillis() - t0;
                    setStatus(key, lat > 2800 ? "slow" : "ready", lat, "");
                    CacheEntry nce = new CacheEntry(); nce.at = System.currentTimeMillis(); nce.sections = secs;
                    homeCache.put(key, nce);
                    return new Object[]{slot, secs};
                } catch (Exception e) {
                    setStatus(key, "error", System.currentTimeMillis() - t0, e.getMessage());
                    return new Object[]{slot, null};
                }
            });
        }
        long deadline = start + 1000;
        for (int i = 0; i < waitN; i++) {
            long left = deadline - System.currentTimeMillis();
            if (left <= 0) break;
            try {
                Future<Object[]> f = ecs.poll(left, TimeUnit.MILLISECONDS);
                if (f == null) break;
                Object[] got = f.get();
                if (got != null && got[1] != null) ordered.put((Integer) got[0], (JSONArray) got[1]);
            } catch (Exception e) { break; }
        }
        JSONArray rawSections = new JSONArray();
        JSONArray allItems = new JSONArray();
        for (Integer k : ordered.keySet()) {
            JSONArray arr = ordered.get(k);
            if (arr == null) continue;
            for (int j = 0; j < arr.length(); j++) {
                JSONObject sec = arr.optJSONObject(j);
                if (sec == null) continue;
                rawSections.put(sec);
                JSONArray its = sec.optJSONArray("items");
                if (its != null) for (int q = 0; q < its.length(); q++) { JSONObject it = its.optJSONObject(q); if (it != null) allItems.put(it); }
            }
        }
        if (allItems.length() > 0) rememberAgg(allItems);
        JSONArray sections = composeHome(rawSections, allItems);
        JSONObject res = new JSONObject();
        try {
            res.put("sections", sections); res.put("sources", statuses());
            res.put("tookMs", System.currentTimeMillis() - start);
        } catch (Exception ignored) {}
        return res;
    }

    private JSONObject cmsBrowse(JSONObject cfg, String cat, String page) throws Exception {
        if (page == null || page.isEmpty()) page = "1";
        Map<String, String> q = new LinkedHashMap<>(); q.put("ac", "videolist"); q.put("pg", page);
        if (cat != null && !cat.isEmpty() && !"latest".equals(cat) && !"all".equals(cat)) q.put("t", cat);
        FetchResult fr = cmsFetch(cfg, q, 4000, 7500);
        Parsed p = looksXml(cfg, fr.body) ? parseXmlList(cfg, fr.body, fr.finalUrl) : parseJsonList(cfg, fr.body, fr.finalUrl);
        JSONArray items = dedupeItems(p.items);
        JSONArray cats = p.cats;
        if (cats == null || cats.length() == 0) {
            try {
                Map<String, String> q2 = new LinkedHashMap<>(); q2.put("ac", "list");
                FetchResult cfr = cmsFetch(cfg, q2, 3000, 5000);
                Parsed cp = looksXml(cfg, cfr.body) ? parseXmlList(cfg, cfr.body, cfr.finalUrl) : parseJsonList(cfg, cfr.body, cfr.finalUrl);
                if (cp.cats.length() > 0) cats = cp.cats;
            } catch (Exception ignored) {}
        }
        String title = "最新更新";
        if (cat != null && !cat.isEmpty() && !"latest".equals(cat)) {
            title = cat;
            for (int i = 0; i < cats.length(); i++) {
                JSONObject c = cats.optJSONObject(i);
                if (c != null && cat.equals(JsonUtil.str(c, "id"))) { title = JsonUtil.str(c, "name"); break; }
            }
        }
        int pg = 1; try { pg = Integer.parseInt(page); } catch (Exception ignored) {}
        JSONObject res = new JSONObject();
        res.put("source", JsonUtil.str(cfg, "key")); res.put("sourceName", JsonUtil.str(cfg, "name"));
        res.put("categories", cats); res.put("title", title); res.put("page", page);
        res.put("items", items); res.put("hasMore", items.length() >= 12 && pg < 200);
        return res;
    }

    public JSONObject browse(String key, String cat, String page) throws Exception {
        if (key == null || key.isEmpty() || "all".equals(key) || "unified".equals(key)) return browseAll(cat, page);
        JSONObject cfg = findConfig(key);
        if (cfg == null) throw new IOException("该片源已失效，请刷新后重试");
        if (page == null || page.isEmpty()) page = "1";
        String c = cat == null ? "" : cat.trim();
        if ("all".equals(c)) c = "";
        boolean unified = !c.isEmpty() && CAT_ALIASES.containsKey(c);
        long t0 = System.currentTimeMillis();
        try {
            JSONObject res;
            if (unified) {
                String tid = matchCategoryTid(cachedCats(cfg), c);
                if (!tid.isEmpty()) {
                    res = cmsBrowse(cfg, tid, page);
                } else {
                    res = cmsBrowse(cfg, "", page);
                    JSONArray items = res.optJSONArray("items");
                    JSONArray kept = new JSONArray();
                    if (items != null) for (int i = 0; i < items.length(); i++) {
                        JSONObject it = items.optJSONObject(i);
                        if (it != null && categoryMatches(it, c)) kept.put(it);
                    }
                    res.put("items", kept); res.put("hasMore", false);
                }
                res.put("title", categoryName(c));
            } else {
                res = cmsBrowse(cfg, c, page);
            }
            long lat = System.currentTimeMillis() - t0;
            setStatus(key, lat > 2800 ? "slow" : "ready", lat, "");
            res.put("categories", globalCategories());
            res.put("source", key); res.put("sourceName", JsonUtil.str(cfg, "name")); res.put("page", page);
            return res;
        } catch (Exception e) { setStatus(key, "error", System.currentTimeMillis() - t0, e.getMessage()); throw e; }
    }

    private JSONArray cmsSearchPage(JSONObject cfg, String q, int page, int readTimeout) throws Exception {
        Map<String, String> p = new LinkedHashMap<>(); p.put("ac", "videolist"); p.put("wd", q); p.put("pg", String.valueOf(Math.max(1, page)));
        FetchResult fr = cmsFetch(cfg, p, Math.min(3500, readTimeout), readTimeout);
        Parsed parsed = looksXml(cfg, fr.body) ? parseXmlList(cfg, fr.body, fr.finalUrl) : parseJsonList(cfg, fr.body, fr.finalUrl);
        return dedupeItems(parsed.items);
    }

    private JSONArray cmsSearch(JSONObject cfg, String q, int readTimeout) throws Exception {
        return limited(cmsSearchPage(cfg, q, 1, readTimeout), 36);
    }

    /** Extra result pages (2..4): catalogues sort hits by upload time, so a
     *  well-known show hides behind same-named micro-dramas on page 1. */
    private JSONArray cmsSearchMore(JSONObject cfg, String q, int budgetMs) {
        JSONArray out = new JSONArray();
        Set<String> seen = new HashSet<>();
        int left = budgetMs;
        for (int pg = 2; pg <= 4 && left > 300; pg++) {
            long t0 = System.currentTimeMillis();
            try {
                JSONArray page = cmsSearchPage(cfg, q, pg, Math.min(2600, left));
                if (page == null || page.length() == 0) break;
                int before = out.length();
                for (int i = 0; i < page.length(); i++) {
                    JSONObject it = page.optJSONObject(i);
                    String id = it == null ? "" : JsonUtil.str(it, "id");
                    if (!id.isEmpty() && seen.add(id)) out.put(it);
                }
                if (out.length() == before) break; // page repeats / endpoint ignores pg
            } catch (Exception e) { break; }
            left -= (int) (System.currentTimeMillis() - t0);
        }
        return out;
    }

    private static boolean hasCloseTitle(JSONArray items, String q) {
        String nq = normKey(q);
        if (nq.isEmpty() || items == null) return false;
        for (int i = 0; i < items.length(); i++) {
            JSONObject it = items.optJSONObject(i);
            String nt = normKey(it == null ? "" : JsonUtil.str(it, "title"));
            if (nt.equals(nq) || nt.startsWith(nq)) return true;
        }
        return false;
    }

    private JSONObject cmsDetail(JSONObject cfg, String vodId) throws Exception {
        String[][] tries = {{"ac", "detail", "ids", vodId}, {"ac", "videolist", "ids", vodId}};
        Exception last = null;
        for (String[] kv : tries) {
            Map<String, String> q = new LinkedHashMap<>(); q.put(kv[0], kv[1]); q.put(kv[2], kv[3]);
            try {
                FetchResult fr = cmsFetch(cfg, q, 4200, 7500);
                if (looksXml(cfg, fr.body)) {
                    String text = new String(fr.body, StandardCharsets.UTF_8);
                    Matcher vm = Pattern.compile("<video>([\\s\\S]*?)</video>", Pattern.CASE_INSENSITIVE).matcher(text);
                    String chosen = null; int count = 0;
                    while (vm.find()) {
                        count++;
                        String b = vm.group(1);
                        if (vodId.equals(xmlValue(b, "id"))) { chosen = b; break; }
                        if (chosen == null) chosen = b;
                    }
                    if (chosen != null) {
                        JSONObject v = new JSONObject();
                        String id = xmlValue(chosen, "id");
                        v.put("vod_id", id.isEmpty() ? vodId : id); v.put("vod_name", xmlValue(chosen, "name"));
                        v.put("vod_pic", xmlValue(chosen, "pic")); v.put("type_name", xmlValue(chosen, "type"));
                        v.put("vod_year", xmlValue(chosen, "year")); v.put("vod_area", xmlValue(chosen, "area"));
                        v.put("vod_lang", xmlValue(chosen, "lang")); v.put("vod_remarks", xmlValue(chosen, "note"));
                        v.put("vod_actor", xmlValue(chosen, "actor")); v.put("vod_director", xmlValue(chosen, "director"));
                        v.put("vod_content", xmlValue(chosen, "des")); v.put("vod_score", xmlValue(chosen, "score"));
                        String from = xmlValue(chosen, "play_from"); String urls = xmlValue(chosen, "play_url");
                        if (urls.isEmpty()) {
                            Matcher dm = Pattern.compile("<dd\\b[^>]*flag=\"([^\"]*)\"[^>]*>([\\s\\S]*?)</dd>", Pattern.CASE_INSENSITIVE).matcher(chosen);
                            StringBuilder u = new StringBuilder(); StringBuilder f = new StringBuilder();
                            while (dm.find()) {
                                if (u.length() > 0) { u.append("$$$"); f.append("$$$"); }
                                f.append(dm.group(1));
                                String val = dm.group(2).replaceAll("(?s)<!\\[CDATA\\[|\\]\\]>", "").trim();
                                u.append(val);
                            }
                            urls = u.toString(); if (from.isEmpty()) from = f.toString();
                        }
                        v.put("vod_play_from", from); v.put("vod_play_url", urls);
                        JSONObject d = buildDetail(v, cfg, fr.finalUrl, vodId);
                        if (d != null) return d;
                        last = new IOException("该内容已被安全过滤");
                        continue;
                    }
                } else {
                    Parsed p = parseJsonList(cfg, fr.body, fr.finalUrl);
                    JSONObject chosen = null;
                    if (p.root != null) {
                        JSONArray list = p.root.optJSONArray("list");
                        JSONObject data = p.root.optJSONObject("data");
                        if (list == null && data != null) list = data.optJSONArray("list");
                        if (list != null) {
                            for (int i = 0; i < list.length(); i++) {
                                JSONObject v = list.optJSONObject(i);
                                if (v == null) continue;
                                if (chosen == null) chosen = v;
                                if (vodId.equals(pick(v, "vod_id", "id"))) { chosen = v; break; }
                            }
                        }
                    }
                    if (chosen != null) {
                        JSONObject d = buildDetail(chosen, cfg, fr.finalUrl, vodId);
                        if (d != null) return d;
                        last = new IOException("该内容已被安全过滤");
                    }
                }
            } catch (Exception e) { last = e; }
        }
        if (last != null) throw last;
        throw new IOException("无法获取详情");
    }

    public JSONObject detail(String key, String id) throws Exception {
        if (key == null || key.isEmpty()) throw new IOException("未指定片源");
        String vodId = id == null ? "" : id.replaceFirst("^" + Pattern.quote(key) + ":", "");
        String ck = key + "|" + vodId;
        JSONObject cached = detailCache.get(ck);
        Long cat = detailCacheAt.get(ck);
        if (cached != null && cat != null && System.currentTimeMillis() - cat < 600000L) return JsonUtil.copy(cached);
        JSONObject cfg = findConfig(key);
        if (cfg == null) throw new IOException("未找到该片源");
        long t0 = System.currentTimeMillis();
        try {
            JSONObject d = cmsDetail(cfg, vodId);
            long lat = System.currentTimeMillis() - t0;
            setStatus(key, lat > 2800 ? "slow" : "ready", lat, "");
            if (JsonUtil.str(d, "id").isEmpty()) d.put("id", key + ":" + vodId);
            if (JsonUtil.str(d, "source").isEmpty()) d.put("source", key);
            if (JsonUtil.str(d, "sourceName").isEmpty()) d.put("sourceName", JsonUtil.str(cfg, "name"));
            JSONArray lines = d.optJSONArray("lines");
            if (lines == null || lines.length() == 0) {
                JSONObject alt = fallbackDetail(key, d);
                if (alt != null) { cacheDetail(alt); return alt; }
            }
            cacheDetail(d);
            return d;
        } catch (Exception e) { setStatus(key, "error", System.currentTimeMillis() - t0, e.getMessage()); throw e; }
    }

    private void cacheDetail(JSONObject d) {
        if (d == null) return;
        String src = JsonUtil.str(d, "source");
        String vid = JsonUtil.str(d, "vodId");
        if (vid.isEmpty()) {
            String full = JsonUtil.str(d, "id");
            int i = full.indexOf(':');
            if (i > 0 && i + 1 < full.length()) { if (src.isEmpty()) src = full.substring(0, i); vid = full.substring(i + 1); }
        }
        if (src.isEmpty() || vid.isEmpty()) return;
        String ck = src + "|" + vid;
        if (detailCache.size() > 48) { detailCache.clear(); detailCacheAt.clear(); }
        try { detailCache.put(ck, JsonUtil.copy(d)); detailCacheAt.put(ck, System.currentTimeMillis()); } catch (Exception ignored) {}
        JSONArray one = new JSONArray();
        one.put(d);
        rememberAgg(one);
    }

    /** Ranked related titles for a detail page (see {@link Related}). */
    public JSONArray related(String key, String id) throws Exception {
        JSONObject d = detail(key, id);
        if (d == null) return new JSONArray();
        JSONArray pool = new JSONArray();
        synchronized (aggPool) {
            for (JSONObject o : aggPool.values()) pool.put(o);
        }
        return Related.rank(d, pool, 12);
    }

    /** Probes candidate titles on up to three fast sources for a person search. */
    public JSONArray probePersonWorks(String person, List<String> words) {
        JSONArray out = new JSONArray();
        if (person == null || person.trim().isEmpty() || words == null || words.isEmpty()) return out;
        final String wantPerson = CastResolver.norm(person);
        final List<JSONObject> srcs = new ArrayList<>();
        JSONArray src = store.sources();
        for (int i = 0; i < src.length(); i++) {
            JSONObject c = src.optJSONObject(i);
            if (c == null) continue;
            if (!JsonUtil.b(c, "enabled", true) || !JsonUtil.b(c, "searchable", true)) continue;
            if (!"cms".equals(JsonUtil.str(c, "kind"))) continue;
            srcs.add(JsonUtil.copy(c));
        }
        Collections.sort(srcs, new Comparator<JSONObject>() {
            @Override public int compare(JSONObject a, JSONObject b) {
                return Long.compare(latencyOf(a), latencyOf(b));
            }
        });
        int maxSrc = Math.min(3, srcs.size());
        int maxWords = Math.min(5, words.size());
        if (maxSrc == 0 || maxWords == 0) return out;
        final List<JSONObject> results = Collections.synchronizedList(new ArrayList<JSONObject>());
        final CountDownLatch latch = new CountDownLatch(maxSrc * maxWords);
        for (int s = 0; s < maxSrc; s++) {
            final JSONObject cfg = srcs.get(s);
            for (int w = 0; w < maxWords; w++) {
                final String word = words.get(w);
                pool.submit(new Runnable() {
                    @Override public void run() {
                        try {
                            JSONArray items = cmsSearch(cfg, word, 2400);
                            String nw = normKey(word);
                            for (int i = 0; i < items.length(); i++) {
                                JSONObject it = items.optJSONObject(i);
                                if (it == null) continue;
                                String title = JsonUtil.str(it, "title");
                                if (title.isEmpty() || title.contains("解说") || title.contains("影评")) continue;
                                String nt = normKey(title);
                                boolean exact = nt.equals(nw);
                                boolean near = exact || (nw.length() >= 2 && nt.contains(nw));
                                if (!near) continue;
                                boolean actor = personIn(JsonUtil.str(it, "actors"), wantPerson)
                                        || personIn(JsonUtil.str(it, "director"), wantPerson);
                                if (!actor && !exact) continue;
                                JSONObject copy = JsonUtil.copy(it);
                                try { copy.put("_weak", !actor); } catch (Exception ignored) {}
                                results.add(copy);
                            }
                        } catch (Throwable ignored) {
                        } finally {
                            latch.countDown();
                        }
                    }
                });
            }
        }
        try { latch.await(3200, TimeUnit.MILLISECONDS); } catch (InterruptedException ignored) {}
        List<JSONObject> strong = new ArrayList<>();
        List<JSONObject> weak = new ArrayList<>();
        synchronized (results) {
            for (JSONObject it : results) {
                if (it.optBoolean("_weak", false)) weak.add(it); else strong.add(it);
            }
        }
        List<JSONObject> use = strong.isEmpty() ? weak : strong;
        Map<String, JSONObject> uniq = new LinkedHashMap<>();
        for (JSONObject it : use) {
            String ck = Related.canon(JsonUtil.str(it, "title"));
            if (ck.isEmpty()) continue;
            JSONObject prev = uniq.get(ck);
            if (prev == null || qualityOf(it) > qualityOf(prev)) uniq.put(ck, it);
        }
        for (JSONObject it : uniq.values()) {
            if (out.length() >= 24) break;
            it.remove("_weak");
            out.put(it);
        }
        return out;
    }

    private long latencyOf(JSONObject cfg) {
        Status st = statuses.get(JsonUtil.str(cfg, "key"));
        if (st == null || st.latencyMs <= 0 || "idle".equals(st.state)) return 4000;
        if ("error".equals(st.state) || "down".equals(st.state)) return 8000;
        return st.latencyMs;
    }

    private static boolean personIn(String raw, String wantNorm) {
        if (raw == null || raw.isEmpty() || wantNorm == null || wantNorm.isEmpty()) return false;
        String cleaned = raw.replaceAll("[（(\\[【][^）)\\]】]*[）)\\]】]", " ");
        for (String part : cleaned.split("[/,，、;；|\\n\\r]+")) {
            if (CastResolver.norm(part).equals(wantNorm)) return true;
        }
        return false;
    }

    // When a source returns metadata without any playable line, look the same
    // title up on up to ten other healthy sources and return the first detail
    // that actually carries episodes. Budgeted at ~6.5 seconds.
    private JSONObject fallbackDetail(String excludeKey, JSONObject cur) {
        String title = JsonUtil.str(cur, "title").trim();
        String nk = normKey(title);
        if (title.isEmpty() || nk.isEmpty()) return null;
        List<JSONObject> cands = new ArrayList<>();
        JSONArray src = store.sources();
        for (int i = 0; i < src.length(); i++) {
            JSONObject c = src.optJSONObject(i);
            if (c == null) continue;
            String k = JsonUtil.str(c, "key");
            if (k.equals(excludeKey) || !JsonUtil.b(c, "enabled", true) || !JsonUtil.b(c, "searchable", true)) continue;
            if (!"cms".equals(JsonUtil.str(c, "kind"))) continue;
            cands.add(JsonUtil.copy(c));
            if (cands.size() >= 10) break;
        }
        if (cands.isEmpty()) return null;
        ExecutorCompletionService<JSONObject> ecs = new ExecutorCompletionService<>(pool);
        for (final JSONObject cfg : cands) {
            ecs.submit((Callable<JSONObject>) () -> {
                try {
                    JSONArray items = cmsSearch(cfg, title, 4000);
                    String best = "";
                    for (int i = 0; i < items.length(); i++) {
                        JSONObject it = items.optJSONObject(i);
                        if (it != null && nk.equals(normKey(JsonUtil.str(it, "title")))) { best = JsonUtil.str(it, "vodId"); break; }
                    }
                    if (best.isEmpty()) return null;
                    JSONObject d = cmsDetail(cfg, best);
                    JSONArray lines = d.optJSONArray("lines");
                    if (lines == null || lines.length() == 0) return null;
                    String k = JsonUtil.str(cfg, "key");
                    if (JsonUtil.str(d, "id").isEmpty()) d.put("id", k + ":" + best);
                    if (JsonUtil.str(d, "source").isEmpty()) d.put("source", k);
                    if (JsonUtil.str(d, "sourceName").isEmpty()) d.put("sourceName", JsonUtil.str(cfg, "name"));
                    d.put("notice", "该片源暂无播放线路，已自动匹配到「" + JsonUtil.str(d, "sourceName") + "」");
                    return d;
                } catch (Exception e) { return null; }
            });
        }
        long deadline = System.currentTimeMillis() + 6500;
        for (int i = 0; i < cands.size(); i++) {
            long left = deadline - System.currentTimeMillis();
            if (left <= 0) break;
            try {
                Future<JSONObject> f = ecs.poll(left, TimeUnit.MILLISECONDS);
                if (f == null) break;
                JSONObject got = f.get();
                if (got != null) return got;
            } catch (Exception e) { break; }
        }
        return null;
    }

    // ------------------------------------------------------------------ parallel search

    private static void writeLine(OutputStream out, JSONObject o) throws IOException {
        byte[] b = (o.toString() + "\n").getBytes(StandardCharsets.UTF_8);
        synchronized (out) { out.write(b); out.flush(); }
    }

    public void streamSearch(String rawQ, OutputStream out) throws IOException {
        streamSearch(rawQ, out, null, null, true);
    }

    /**
     * Streaming search with hooks for the person-search branch: titleHit flips
     * true as soon as a result title matches the query; searchDone flips true
     * once every source answered; done is written here only when emitDone is
     * true (the caller may need to append person rows first).
     */
    public void streamSearch(String rawQ, OutputStream out, AtomicBoolean titleHit, AtomicBoolean searchDone, boolean emitDone) throws IOException {
        String q = rawQ == null ? "" : rawQ.trim();
        JSONObject done = new JSONObject();
        try { done.put("type", "done"); } catch (Exception ignored) {}
        if (q.isEmpty()) { if (emitDone) writeLine(out, done); if (searchDone != null) searchDone.set(true); return; }
        store.pushSearch(q);
        JSONObject s = store.rawSettings();
        // Whole-stream window (1.5–3 s): sources still in flight are abandoned
        // when it expires, mirroring the desktop search pacing.
        int timeout = JsonUtil.i(s, "searchTimeoutMs", 2200);
        if (timeout < 1500 || timeout > 3000) timeout = 2200;
        int limit = JsonUtil.i(s, "concurrency", 40);
        if (limit < 4) limit = 40;

        final List<JSONObject> jobs = new ArrayList<>();
        JSONArray src = store.sources();
        for (int i = 0; i < src.length(); i++) {
            JSONObject c = src.optJSONObject(i);
            if (c != null && JsonUtil.b(c, "enabled", true) && JsonUtil.b(c, "searchable", true) && "cms".equals(JsonUtil.str(c, "kind"))) jobs.add(JsonUtil.copy(c));
        }
        final int perTimeout = timeout;
        final int connectTimeout = Math.min(4000, perTimeout);
        final int semLimit = Math.max(limit, Math.min(96, jobs.size()));
        final Semaphore sem = new Semaphore(semLimit, true);
        final CountDownLatch latch = new CountDownLatch(jobs.size());
        final AtomicBoolean aborted = new AtomicBoolean(false);
        for (JSONObject fcfg : jobs) {
            final String key = JsonUtil.str(fcfg, "key");
            final String name = JsonUtil.str(fcfg, "name");
            pool.submit(() -> {
                boolean acquired = false;
                try {
                    sem.acquire(); acquired = true;
                    long t0 = System.currentTimeMillis();
                    Map<String, String> p = new LinkedHashMap<>(); p.put("ac", "videolist"); p.put("wd", q); p.put("pg", "1");
                    FetchResult fr = cmsFetch(fcfg, p, connectTimeout, perTimeout);
                    Parsed parsed = looksXml(fcfg, fr.body) ? parseXmlList(fcfg, fr.body, fr.finalUrl) : parseJsonList(fcfg, fr.body, fr.finalUrl);
                    if (aborted.get()) return;
                    JSONArray items = limited(dedupeItems(parsed.items), 36);
                    long lat = System.currentTimeMillis() - t0;
                    setStatus(key, lat > 2800 ? "slow" : "ready", lat, "");
                    rememberAgg(items);
                    if (titleHit != null && mentionsTitle(items, q)) titleHit.set(true);
                    JSONObject r = new JSONObject();
                    r.put("type", "result"); r.put("phase", "fast"); r.put("source", key); r.put("sourceName", name);
                    r.put("items", items); r.put("latencyMs", lat); r.put("error", "");
                    if (!aborted.get()) try { writeLine(out, r); } catch (IOException e) { aborted.set(true); }
                    // Deep-page probing removed in v1.0.8: it kept an empty or
                    // unmatched search "running" for seconds after every source
                    // had already replied. One page per source inside the window.
                } catch (Exception e) {
                    if (aborted.get()) return;
                    // A read timeout inside our window is our own deadline, not
                    // a broken catalogue: do not trip its health state.
                    if (e instanceof java.net.SocketTimeoutException || e.getCause() instanceof java.net.SocketTimeoutException) return;
                    if (acquired) setStatus(key, "error", 0, e.getMessage());
                    try {
                        JSONObject r = new JSONObject();
                        r.put("type", "result"); r.put("phase", "fast"); r.put("source", key); r.put("sourceName", name);
                        r.put("items", new JSONArray()); r.put("latencyMs", 0); r.put("error", JsonUtil.trimRunes(e.getMessage() == null ? "请求失败" : e.getMessage(), 140));
                        if (!aborted.get()) writeLine(out, r);
                    } catch (Exception ignored) {}
                } finally {
                    if (acquired) sem.release();
                    latch.countDown();
                }
            });
        }
        try { latch.await(perTimeout + 250L, TimeUnit.MILLISECONDS); } catch (InterruptedException ignored) {}
        aborted.set(true);
        if (searchDone != null) searchDone.set(true);
        if (emitDone) { try { writeLine(out, done); } catch (IOException ignored) {} }
    }

    private static boolean mentionsTitle(JSONArray items, String q) {
        String nq = normKey(q);
        if (nq.length() < 2 || items == null) return false;
        for (int i = 0; i < items.length(); i++) {
            JSONObject it = items.optJSONObject(i);
            if (it != null && normKey(JsonUtil.str(it, "title")).contains(nq)) return true;
        }
        return false;
    }

    // ------------------------------------------------------------------ live / M3U

    private static final Pattern ATTR_PAT = Pattern.compile("([a-zA-Z0-9_-]+)=\"([^\"]*)\"");

    public static JSONArray parseM3U(String text, String sourceKey) {
        JSONArray out = new JSONArray();
        if (text == null) return out;
        String t = text.replace("\uFEFF", "").trim();
        if (t.isEmpty()) return out;
        if (t.contains("#EXTINF")) {
            String pendingName = null, pendingGroup = null, pendingLogo = null;
            for (String raw : t.split("\\r?\\n")) {
                String line = raw.trim();
                if (line.isEmpty()) continue;
                if (line.startsWith("#EXTINF")) {
                    String name = "", group = "", logo = "";
                    Matcher am = ATTR_PAT.matcher(line);
                    while (am.find()) {
                        String k = am.group(1).toLowerCase(), v = am.group(2);
                        if ("tvg-name".equals(k)) name = v;
                        else if ("group-title".equals(k)) group = v;
                        else if ("tvg-logo".equals(k)) logo = v;
                    }
                    int comma = line.lastIndexOf(',');
                    if (comma >= 0 && comma + 1 < line.length()) {
                        String n = line.substring(comma + 1).trim();
                        if (!n.isEmpty()) name = n;
                    }
                    pendingName = name.isEmpty() ? "未命名频道" : name;
                    pendingGroup = group.isEmpty() ? "其他" : group;
                    pendingLogo = logo;
                } else if (line.startsWith("#")) {
                    // ignore other directives
                } else if (pendingName != null && (line.startsWith("http://") || line.startsWith("https://") || line.startsWith("rtmp") || line.startsWith("rtsp"))) {
                    try {
                        JSONObject c = new JSONObject();
                        c.put("name", pendingName); c.put("group", pendingGroup); c.put("logo", pendingLogo == null ? "" : pendingLogo);
                        c.put("url", line); c.put("source", sourceKey == null ? "" : sourceKey);
                        out.put(c);
                    } catch (Exception ignored) {}
                    pendingName = null;
                }
            }
        } else {
            String group = "其他";
            for (String raw : t.split("\\r?\\n")) {
                String line = raw.trim();
                if (line.isEmpty() || line.startsWith("#")) continue;
                if (line.contains("#genre#")) {
                    int comma = line.indexOf(',');
                    String g = comma > 0 ? line.substring(0, comma).trim() : line.replace("#genre#", "").trim();
                    if (!g.isEmpty()) group = g;
                    continue;
                }
                int comma = line.lastIndexOf(',');
                if (comma <= 0) continue;
                String name = line.substring(0, comma).trim();
                String url = line.substring(comma + 1).trim();
                if (!(url.startsWith("http://") || url.startsWith("https://") || url.startsWith("rtmp") || url.startsWith("rtsp"))) continue;
                try {
                    JSONObject c = new JSONObject();
                    c.put("name", name.isEmpty() ? "未命名频道" : name); c.put("group", group); c.put("logo", "");
                    c.put("url", url); c.put("source", sourceKey == null ? "" : sourceKey);
                    out.put(c);
                } catch (Exception ignored) {}
            }
        }
        return out;
    }

    private JSONArray fetchLive(JSONObject cfg) throws Exception {
        String api = JsonUtil.str(cfg, "api");
        String key = JsonUtil.str(cfg, "key");
        Net.Resp r = Net.open("GET", api, apiHeaders(cfg), null, 5000, 8000, 5);
        byte[] body = Net.readAll(r, 10 << 20);
        if (r.code < 200 || r.code >= 300) throw new IOException("HTTP " + r.code);
        JSONArray chans = parseM3U(new String(body, StandardCharsets.UTF_8), key);
        if (chans.length() == 0) throw new IOException("播放列表为空或格式不受支持");
        return chans;
    }

    public JSONObject live() { return live(false); }

    public JSONObject live(boolean refresh) {
        long start = System.currentTimeMillis();
        JSONArray src = store.sources();
        ExecutorCompletionService<JSONArray> ecs = new ExecutorCompletionService<>(pool);
        int n = 0;
        for (int i = 0; i < src.length(); i++) {
            JSONObject cfg = src.optJSONObject(i);
            if (cfg == null || !"m3u".equals(JsonUtil.str(cfg, "kind")) || !JsonUtil.b(cfg, "enabled", true)) continue;
            final String key = JsonUtil.str(cfg, "key");
            final JSONObject fcfg = JsonUtil.copy(cfg);
            LiveCache lc = liveCache.get(key);
            if (!refresh && lc != null && System.currentTimeMillis() - lc.at < 600000) {
                JSONObject res = new JSONObject();
                // Cached: collect directly below.
                n++;
                final JSONArray cached = lc.channels;
                ecs.submit((Callable<JSONArray>) () -> cached);
                continue;
            }
            n++;
            ecs.submit((Callable<JSONArray>) () -> {
                long t0 = System.currentTimeMillis();
                try {
                    JSONArray chans = fetchLive(fcfg);
                    long lat = System.currentTimeMillis() - t0;
                    setStatus(key, lat > 2800 ? "slow" : "ready", lat, "");
                    LiveCache nlc = new LiveCache(); nlc.at = System.currentTimeMillis(); nlc.channels = chans;
                    liveCache.put(key, nlc);
                    return chans;
                } catch (Exception e) {
                    setStatus(key, "error", System.currentTimeMillis() - t0, e.getMessage());
                    return new JSONArray();
                }
            });
        }
        JSONArray all = new JSONArray();
        long deadline = start + 3000;
        for (int i = 0; i < n; i++) {
            long left = deadline - System.currentTimeMillis();
            if (left <= 0) break;
            try {
                Future<JSONArray> f = ecs.poll(left, TimeUnit.MILLISECONDS);
                if (f == null) break;
                JSONArray got = f.get();
                if (got != null) for (int j = 0; j < got.length(); j++) all.put(got.opt(j));
            } catch (Exception e) { break; }
        }
        // Normalize group names, drop adult/promo groups and channels, dedupe by name+group, rank recognizable groups first.
        Map<String, JSONObject> seenCh = new LinkedHashMap<>();
        java.util.Set<String> seenUrl = new java.util.HashSet<>();
        for (int i = 0; i < all.length(); i++) {
            JSONObject c = all.optJSONObject(i);
            if (c == null) continue;
            String g = JsonUtil.str(c, "group").trim();
            if (g.isEmpty() || "undefined".equalsIgnoreCase(g)) g = "其他";
            if ("zonghe".equalsIgnoreCase(g) || "general".equalsIgnoreCase(g)) g = "综合";
            String name = JsonUtil.str(c, "name");
            if (ContentFilter.isAdultLive(name, g) || ContentFilter.isJunkLive(name, g)) continue;
            String url = JsonUtil.str(c, "url");
            String nameKey = canonicalChannelName(name);
            String urlKey = nameKey + "|" + url.trim().toLowerCase();
            if (nameKey.isEmpty()) nameKey = "ch:" + urlKey;
            // Same channel name from several playlists merges into one entry with
            // multiple stream URLs, so playback can fall back to the next URL.
            JSONObject existing = seenCh.get(nameKey);
            if (existing != null) {
                if (!seenUrl.contains(urlKey)) {
                    seenUrl.add(urlKey);
                    JSONArray urls = existing.optJSONArray("urls");
                    if (urls == null) { urls = new JSONArray(); try { existing.put("urls", urls); } catch (Exception ignored) {} }
                    if (urls.length() == 0 && !url.isEmpty()) urls.put(JsonUtil.str(existing, "url"));
                    if (urls.length() < 6 && !url.isEmpty()) urls.put(url);
                }
                continue;
            }
            if (!seenUrl.add(urlKey)) continue;
            try {
                c.put("group", g);
                JSONArray urls = new JSONArray();
                if (!url.isEmpty()) urls.put(url);
                c.put("urls", urls);
            } catch (Exception ignored) {}
            seenCh.put(nameKey, c);
        }
        List<JSONObject> list = new ArrayList<>(seenCh.values());
        java.util.Set<String> groupSet = new java.util.TreeSet<>();
        for (JSONObject c : list) groupSet.add(JsonUtil.str(c, "group"));
        Collections.sort(list, (a, b) -> {
            int ra = groupRank(JsonUtil.str(a, "group")), rb = groupRank(JsonUtil.str(b, "group"));
            if (ra != rb) return ra - rb;
            int g = JsonUtil.str(a, "group").compareTo(JsonUtil.str(b, "group"));
            if (g != 0) return g;
            return JsonUtil.str(a, "name").compareTo(JsonUtil.str(b, "name"));
        });
        List<String> groups = new ArrayList<>(groupSet);
        Collections.sort(groups, (a, b) -> {
            int ra = groupRank(a), rb = groupRank(b);
            if (ra != rb) return ra - rb;
            return a.compareTo(b);
        });
        JSONArray channels = new JSONArray();
        for (JSONObject c : list) channels.put(c);
        JSONArray gArr = new JSONArray();
        for (String g : groups) gArr.put(g);
        JSONObject res = new JSONObject();
        try { res.put("groups", gArr); res.put("channels", channels); res.put("sources", statuses()); } catch (Exception ignored) {}
        return res;
    }

    private static int groupRank(String g) {
        String low = g.toLowerCase();
        if (g.contains("央视") || low.contains("cctv")) return 1;
        if (g.contains("卫视")) return 2;
        if (low.contains("4k") || low.contains("8k")) return 3;
        if (g.contains("地方")) return 4;
        if (g.contains("电影")) return 5;
        if (g.contains("纪录")) return 6;
        if (g.contains("综合")) return 7;
        if (g.contains("新闻") || low.contains("news")) return 8;
        if (g.contains("体育")) return 9;
        if (g.contains("少儿") || g.contains("动漫") || g.contains("动画")) return 10;
        if (g.contains("音乐") || g.contains("DJ")) return 11;
        return 30;
    }

    // ------------------------------------------------------------------ unified categories / aggregate / ranks

    static final String[][] GLOBAL_CATS = {
            {"all", "全部"}, {"movie", "电影"}, {"series", "电视剧"}, {"anime", "动漫"}, {"variety", "综艺"},
            {"doc", "纪录片"}, {"short", "短剧"}, {"action", "动作"}, {"comedy", "喜剧"}, {"romance", "爱情"},
            {"scifi", "科幻"}, {"suspense", "悬疑"}, {"crime", "犯罪"}, {"horror", "恐怖"}, {"war", "战争"},
            {"fantasy", "奇幻"}, {"animation", "动画电影"}
    };
    private static final Map<String, String[]> CAT_ALIASES = new LinkedHashMap<>();
    static {
        CAT_ALIASES.put("movie", new String[]{"电影", "动作片", "喜剧片", "爱情片", "科幻片", "恐怖片", "剧情片", "战争片", "犯罪片", "奇幻片", "惊悚片", "悬疑片", "灾难片", "武侠片", "古装片", "冒险片", "歌舞片", "家庭片", "历史片", "传记片"});
        CAT_ALIASES.put("series", new String[]{"电视剧", "连续剧", "国产剧", "大陆剧", "内地剧", "港台剧", "香港剧", "台湾剧", "港剧", "台剧", "欧美剧", "美国剧", "韩剧", "韩国剧", "日剧", "日本剧", "泰国剧", "海外剧", "其他剧", "海外剧场"});
        CAT_ALIASES.put("anime", new String[]{"动漫", "动画", "国产动漫", "日韩动漫", "日本动漫", "欧美动漫", "港台动漫", "海外动漫", "番剧", "国创", "动漫片", "动漫电影", "动画电影", "动画片"});
        CAT_ALIASES.put("anime_jp", new String[]{"日韩动漫", "日本动漫", "日漫", "日韩"});
        CAT_ALIASES.put("anime_cn", new String[]{"国产动漫", "国漫", "国产动画", "国创"});
        CAT_ALIASES.put("anime_west", new String[]{"欧美动漫", "欧美动画"});
        CAT_ALIASES.put("anime_hk", new String[]{"港台动漫", "香港动漫", "台湾动漫", "港澳台动漫", "海外动漫"});
        CAT_ALIASES.put("anime_movie", new String[]{"动漫电影", "动画电影", "动画片", "剧场版"});
        CAT_ALIASES.put("variety", new String[]{"综艺", "大陆综艺", "港台综艺", "日韩综艺", "欧美综艺", "真人秀", "晚会"});
        CAT_ALIASES.put("doc", new String[]{"纪录片", "记录片", "纪录"});
        CAT_ALIASES.put("short", new String[]{"短剧"});
        CAT_ALIASES.put("action", new String[]{"动作片", "动作"});
        CAT_ALIASES.put("comedy", new String[]{"喜剧片", "喜剧"});
        CAT_ALIASES.put("romance", new String[]{"爱情片", "爱情"});
        CAT_ALIASES.put("scifi", new String[]{"科幻片", "科幻"});
        CAT_ALIASES.put("suspense", new String[]{"悬疑片", "悬疑", "惊悚"});
        CAT_ALIASES.put("crime", new String[]{"犯罪片", "犯罪"});
        CAT_ALIASES.put("horror", new String[]{"恐怖片", "恐怖"});
        CAT_ALIASES.put("war", new String[]{"战争片", "战争"});
        CAT_ALIASES.put("fantasy", new String[]{"奇幻片", "奇幻"});
        CAT_ALIASES.put("animation", new String[]{"动画片", "动画电影"});
    }

    static JSONArray globalCategories() {
        JSONArray out = new JSONArray();
        for (String[] c : GLOBAL_CATS) {
            try { JSONObject o = new JSONObject(); o.put("id", c[0]); o.put("name", c[1]); out.put(o); } catch (Exception ignored) {}
        }
        return out;
    }

    // Chips of the 看番 hub; ids are valid `cat` values for /api/browse.
    static final String[][] ANIME_CATS = {
            {"anime", "全部番剧"}, {"anime_jp", "日韩动漫"}, {"anime_cn", "国产动漫"},
            {"anime_west", "欧美动漫"}, {"anime_hk", "港台动漫"}, {"anime_movie", "剧场版"}
    };

    static String categoryName(String id) {
        for (String[] c : GLOBAL_CATS) if (c[0].equals(id)) return c[1];
        for (String[] c : ANIME_CATS) if (c[0].equals(id)) return c[1];
        return "";
    }

    static String classifyType(String t) {
        if (t == null) return "";
        t = t.trim();
        if (t.isEmpty()) return "";
        if (t.contains("短剧")) return "short";
        if (t.contains("纪录") || t.contains("记录片")) return "doc";
        if (t.contains("动漫") || t.contains("动画") || t.contains("番剧") || t.contains("国创")) return "anime";
        if (t.contains("综艺") || t.contains("真人秀")) return "variety";
        if (t.contains("电影") || t.endsWith("片")) return "movie";
        if (t.contains("剧")) return "series";
        return "";
    }

    static String matchCategoryTid(JSONArray cats, String key) {
        String[] al = CAT_ALIASES.get(key);
        if (al == null || cats == null) return "";
        for (String a : al) for (int i = 0; i < cats.length(); i++) {
            JSONObject c = cats.optJSONObject(i);
            if (c != null && a.equals(JsonUtil.str(c, "name"))) return JsonUtil.str(c, "id");
        }
        for (String a : al) for (int i = 0; i < cats.length(); i++) {
            JSONObject c = cats.optJSONObject(i);
            if (c != null && JsonUtil.str(c, "name").contains(a)) return JsonUtil.str(c, "id");
        }
        return "";
    }

    static boolean categoryMatches(JSONObject item, String key) {
        if (key == null || key.isEmpty() || "all".equals(key)) return true;
        String t = JsonUtil.str(item, "type");
        if ("movie".equals(key) || "series".equals(key) || "anime".equals(key) || "variety".equals(key) || "doc".equals(key) || "short".equals(key))
            return key.equals(classifyType(t));
        String[] al = CAT_ALIASES.get(key);
        if (al != null) for (String a : al) if (t.contains(a)) return true;
        return false;
    }

    private static String normKey(String s) {
        if (s == null) return "";
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < s.length(); ) {
            int cp = s.codePointAt(i); i += Character.charCount(cp);
            if (Character.isLetterOrDigit(cp)) b.appendCodePoint(Character.toLowerCase(cp));
        }
        return b.toString();
    }

    private static int qualityOf(JSONObject it) {
        int q = 0;
        if (!JsonUtil.str(it, "poster").isEmpty()) q += 4;
        if (!JsonUtil.str(it, "description").isEmpty()) q += 2;
        if (!JsonUtil.str(it, "remarks").isEmpty()) q += 1;
        if (!JsonUtil.str(it, "year").isEmpty()) q += 1;
        if (parseScore(JsonUtil.str(it, "score")) > 0) q += 1;
        return q;
    }

    static double parseScore(String s) {
        if (s == null) return 0;
        s = s.trim();
        int i = 0;
        while (i < s.length() && ((s.charAt(i) >= '0' && s.charAt(i) <= '9') || s.charAt(i) == '.')) i++;
        if (i == 0) return 0;
        try { double f = Double.parseDouble(s.substring(0, i)); if (f > 10) f /= 10; return Math.max(f, 0); } catch (Exception e) { return 0; }
    }

    private static int yearOf(String s) {
        if (s == null) return 0;
        int n = 0;
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            if (c < '0' || c > '9') break;
            n = n * 10 + (c - '0');
            if (n > 9999) return 0;
        }
        return n;
    }

    private void rememberAgg(JSONArray items) {
        if (items == null || items.length() == 0) return;
        synchronized (aggPool) {
            for (int i = 0; i < items.length(); i++) {
                JSONObject it = items.optJSONObject(i);
                if (it == null) continue;
                if (JsonUtil.str(it, "title").trim().isEmpty() || JsonUtil.str(it, "vodId").trim().isEmpty()) continue;
                String k = JsonUtil.str(it, "source") + "|" + JsonUtil.str(it, "vodId");
                JSONObject old = aggPool.get(k);
                if (old == null || qualityOf(it) > qualityOf(old)) aggPool.put(k, it);
            }
            while (aggPool.size() > 1200) {
                Iterator<String> it = aggPool.keySet().iterator();
                if (it.hasNext()) { it.next(); it.remove(); } else break;
            }
            aggAt = System.currentTimeMillis();
        }
    }

    private JSONArray composeHome(JSONArray rawSections, JSONArray all) {
        if (all == null || all.length() == 0) return new JSONArray();
        Map<String, JSONObject> seen = new LinkedHashMap<>();
        for (int i = 0; i < all.length(); i++) {
            JSONObject it = all.optJSONObject(i);
            if (it == null) continue;
            String k = normKey(JsonUtil.str(it, "title"));
            if (k.isEmpty()) continue;
            JSONObject prev = seen.get(k);
            if (prev == null || qualityOf(it) > qualityOf(prev)) seen.put(k, it);
        }
        if (seen.isEmpty()) return new JSONArray();
        List<JSONObject> entries = new ArrayList<>(seen.values());
        JSONArray out = new JSONArray();
        List<JSONObject> heroCand = new ArrayList<>();
        for (JSONObject it : entries) {
            if (!JsonUtil.str(it, "poster").isEmpty() && (!JsonUtil.str(it, "description").isEmpty() || !JsonUtil.str(it, "remarks").isEmpty())) {
                heroCand.add(it);
                if (heroCand.size() >= 36) break;
            }
        }
        if (!heroCand.isEmpty()) {
            JSONArray hero = new JSONArray();
            int step = heroCand.size() > 6 ? heroCand.size() / 6 : 1;
            for (int i = 0; i < heroCand.size() && hero.length() < 6; i += step) hero.put(heroCand.get(i));
            try {
                JSONObject sec = new JSONObject();
                sec.put("id", "home-hero"); sec.put("title", "今日精选"); sec.put("subtitle", "从今晚的片单里挑了六部");
                sec.put("source", "all"); sec.put("sourceName", "全部片源"); sec.put("style", "hero"); sec.put("cat", "all"); sec.put("items", hero);
                out.put(sec);
            } catch (Exception ignored) {}
        }
        try {
            JSONArray latest = new JSONArray();
            for (JSONObject it : entries) { latest.put(it); if (latest.length() >= 18) break; }
            JSONObject sec = new JSONObject();
            sec.put("id", "home-latest"); sec.put("title", "最新上架"); sec.put("subtitle", "刚刚更新的电影与剧集");
            sec.put("source", "all"); sec.put("sourceName", "全部片源"); sec.put("cat", "all"); sec.put("items", latest);
            out.put(sec);
        } catch (Exception ignored) {}
        String[][] boards = {{"movie", "热门电影", "电影与各类型片，按更新热度排序"}, {"series", "热播剧集", "国产剧、海外剧与短剧一次看完"},
                {"anime", "人气动漫", "番剧、国创与动画电影"}, {"variety", "综艺纪录", "综艺、真人秀与纪录片"}};
        for (String[] d : boards) {
            JSONArray items = new JSONArray();
            for (JSONObject it : entries) {
                String b = classifyType(JsonUtil.str(it, "type"));
                if ("variety".equals(d[0])) {
                    if (b.equals("variety") && items.length() < 8) items.put(it);
                    else if (b.equals("doc") && items.length() < 16) items.put(it);
                } else if (d[0].equals(b)) items.put(it);
                if (items.length() >= 16) break;
            }
            if (items.length() < 3) continue;
            try {
                JSONObject sec = new JSONObject();
                sec.put("id", "home-" + d[0]); sec.put("title", d[1]); sec.put("subtitle", d[2]);
                sec.put("source", "all"); sec.put("sourceName", "全部片源"); sec.put("cat", d[0]); sec.put("items", items);
                out.put(sec);
            } catch (Exception ignored) {}
        }
        if (out.length() <= 1 && rawSections != null && rawSections.length() > 0) return rawSections;
        return out;
    }

    private JSONArray cachedCats(JSONObject cfg) {
        String key = JsonUtil.str(cfg, "key");
        long now = System.currentTimeMillis();
        synchronized (catsCache) {
            JSONArray hit = catsCache.get(key);
            Long at = catsCacheAt.get(key);
            if (hit != null && hit.length() > 0 && at != null && now - at < 600000) return hit;
        }
        JSONArray cats = new JSONArray();
        try {
            Map<String, String> q = new LinkedHashMap<>(); q.put("ac", "list");
            FetchResult fr = cmsFetch(cfg, q, 2500, 5000);
            Parsed p = looksXml(cfg, fr.body) ? parseXmlList(cfg, fr.body, fr.finalUrl) : parseJsonList(cfg, fr.body, fr.finalUrl);
            if (p.cats != null && p.cats.length() > 0) cats = p.cats;
        } catch (Exception ignored) {}
        if (cats.length() == 0) {
            try {
                Map<String, String> q = new LinkedHashMap<>(); q.put("ac", "videolist"); q.put("pg", "1");
                FetchResult fr = cmsFetch(cfg, q, 2500, 5000);
                Parsed p = looksXml(cfg, fr.body) ? parseXmlList(cfg, fr.body, fr.finalUrl) : parseJsonList(cfg, fr.body, fr.finalUrl);
                if (p.cats != null && p.cats.length() > 0) cats = p.cats;
            } catch (Exception ignored) {}
        }
        if (cats.length() > 0) {
            synchronized (catsCache) { catsCache.put(key, cats); catsCacheAt.put(key, now); }
        }
        return cats;
    }

    public JSONObject browseAll(String cat, String page) throws Exception {
        if (page == null || page.isEmpty()) page = "1";
        String catKey = cat == null ? "" : cat.trim();
        if ("all".equals(catKey)) catKey = "";
        String name = catKey.isEmpty() ? "全部片源" : categoryName(catKey);
        if (name.isEmpty()) { name = "全部片源"; catKey = ""; }
        JSONArray src = store.sources();
        List<JSONObject> targets = new ArrayList<>();
        for (int i = 0; i < src.length(); i++) {
            JSONObject c = src.optJSONObject(i);
            if (c != null && JsonUtil.b(c, "enabled", true) && "cms".equals(JsonUtil.str(c, "kind"))) targets.add(JsonUtil.copy(c));
        }
        if (targets.isEmpty()) throw new IOException("没有可用的点播片源，请在片源管理中检查");
        final String fcat = catKey, fpage = page;
        ExecutorCompletionService<JSONArray> ecs = new ExecutorCompletionService<>(pool);
        for (final JSONObject cfg : targets) {
            ecs.submit((Callable<JSONArray>) () -> {
                String key = JsonUtil.str(cfg, "key");
                long t0 = System.currentTimeMillis();
                try {
                    String tid = "";
                    boolean localFilter = false;
                    if (!fcat.isEmpty()) {
                        tid = matchCategoryTid(cachedCats(cfg), fcat);
                        if (tid.isEmpty()) localFilter = true;
                    }
                    JSONObject br = cmsBrowse(cfg, tid, fpage);
                    long lat = System.currentTimeMillis() - t0;
                    setStatus(key, lat > 2800 ? "slow" : "ready", lat, "");
                    JSONArray items = br.optJSONArray("items");
                    JSONArray kept = new JSONArray();
                    if (items != null) for (int i = 0; i < items.length(); i++) {
                        JSONObject it = items.optJSONObject(i);
                        if (it == null) continue;
                        if (localFilter && !categoryMatches(it, fcat)) continue;
                        kept.put(it);
                    }
                    JSONObject meta = new JSONObject();
                    meta.put("items", kept); meta.put("hasMore", br.optBoolean("hasMore", false));
                    return new JSONArray().put(meta);
                } catch (Exception e) {
                    setStatus(key, "error", System.currentTimeMillis() - t0, e.getMessage());
                    return null;
                }
            });
        }
        Map<String, JSONObject> merged = new LinkedHashMap<>();
        boolean hasMore = false; int ok = 0;
        long deadline = System.currentTimeMillis() + 6000;
        for (int i = 0; i < targets.size(); i++) {
            long left = deadline - System.currentTimeMillis();
            if (left <= 0) break;
            try {
                Future<JSONArray> f = ecs.poll(left, TimeUnit.MILLISECONDS);
                if (f == null) break;
                JSONArray got = f.get();
                if (got == null) continue;
                ok++;
                JSONObject meta = got.optJSONObject(0);
                if (meta == null) continue;
                if (meta.optBoolean("hasMore", false)) hasMore = true;
                JSONArray items = meta.optJSONArray("items");
                if (items != null) for (int q = 0; q < items.length(); q++) {
                    JSONObject it = items.optJSONObject(q);
                    if (it == null) continue;
                    String k = normKey(JsonUtil.str(it, "title"));
                    if (k.isEmpty()) continue;
                    JSONObject prev = merged.get(k);
                    if (prev == null || qualityOf(it) > qualityOf(prev)) merged.put(k, it);
                }
            } catch (Exception e) { break; }
        }
        if (ok == 0 && merged.isEmpty()) throw new IOException("所有片源都没有响应，请稍后重试");
        List<JSONObject> rows = new ArrayList<>(merged.values());
        if (!catKey.isEmpty()) {
            Collections.sort(rows, (a, b) -> {
                int qa = qualityOf(a), qb = qualityOf(b);
                if (qa != qb) return qb - qa;
                return Double.compare(parseScore(JsonUtil.str(b, "score")), parseScore(JsonUtil.str(a, "score")));
            });
        }
        JSONArray items = new JSONArray();
        for (int i = 0; i < rows.size() && i < 60; i++) items.put(rows.get(i));
        if (items.length() > 0) rememberAgg(items);
        JSONObject res = new JSONObject();
        res.put("source", "all"); res.put("sourceName", "全部片源");
        res.put("categories", globalCategories()); res.put("title", name); res.put("page", page);
        res.put("items", items); res.put("hasMore", hasMore);
        return res;
    }

    public JSONObject ranks() {
        JSONArray items;
        long at;
        synchronized (aggPool) {
            items = new JSONArray();
            for (JSONObject o : aggPool.values()) items.put(o);
            at = aggAt;
        }
        if (items.length() == 0) {
            home(false, false);
            synchronized (aggPool) {
                items = new JSONArray();
                for (JSONObject o : aggPool.values()) items.put(o);
                at = aggAt;
            }
        }
        Map<String, JSONObject> rows = new LinkedHashMap<>();
        Map<String, Double> scores = new LinkedHashMap<>();
        Map<String, Integer> srcCount = new LinkedHashMap<>();
        Map<String, Integer> years = new LinkedHashMap<>();
        for (int i = 0; i < items.length(); i++) {
            JSONObject it = items.optJSONObject(i);
            if (it == null) continue;
            String k = normKey(JsonUtil.str(it, "title"));
            if (k.isEmpty()) continue;
            JSONObject cur = rows.get(k);
            double sc = parseScore(JsonUtil.str(it, "score"));
            int yr = yearOf(JsonUtil.str(it, "year"));
            if (cur == null) {
                rows.put(k, it); srcCount.put(k, 1); scores.put(k, sc); years.put(k, yr);
            } else {
                srcCount.put(k, srcCount.get(k) + 1);
                if (qualityOf(it) > qualityOf(cur)) rows.put(k, it);
                if (sc > scores.get(k)) scores.put(k, sc);
                if (yr > years.get(k)) years.put(k, yr);
            }
        }
        List<String> keys = new ArrayList<>(rows.keySet());
        JSONArray boards = new JSONArray();
        boards.put(buildBoard("hot", "热播榜", "按片源提供的豆瓣评分排序 · 同分参考收录与年份", keys, rows, scores, srcCount, years, "hot"));
        boards.put(buildBoard("new", "新片榜", "近年新片 · 按豆瓣评分排序", keys, rows, scores, srcCount, years, "new"));
        boards.put(buildBoard("high", "高分榜", "豆瓣高分 · 按评分由高到低", keys, rows, scores, srcCount, years, "high"));
        boards.put(buildBoard("series", "剧集榜", "连续剧与短剧 · 按豆瓣评分排序", keys, rows, scores, srcCount, years, "series"));
        boards.put(buildBoard("anime", "动漫榜", "番剧、国创与动画电影 · 按豆瓣评分排序", keys, rows, scores, srcCount, years, "anime"));
        JSONArray outBoards = new JSONArray();
        for (int i = 0; i < boards.length(); i++) {
            JSONObject b = boards.optJSONObject(i);
            if (b != null && b.optJSONArray("items") != null && b.optJSONArray("items").length() > 0) outBoards.put(b);
        }
        JSONObject res = new JSONObject();
        try { res.put("boards", outBoards); res.put("updatedAt", at / 1000); res.put("took", 0); } catch (Exception ignored) {}
        return res;
    }

    private JSONObject buildBoard(String id, String title, String sub, List<String> keys, Map<String, JSONObject> rows,
                                  Map<String, Double> scores, Map<String, Integer> srcCount, Map<String, Integer> years, String mode) {
        List<String> poolItems = new ArrayList<>();
        for (String k : keys) {
            JSONObject it = rows.get(k);
            if (it == null) continue;
            boolean poster = !JsonUtil.str(it, "poster").isEmpty();
            double sc = scores.get(k) == null ? 0 : scores.get(k);
            int yr = years.get(k) == null ? 0 : years.get(k);
            String bucket = classifyType(JsonUtil.str(it, "type"));
            if ("new".equals(mode)) { if (!poster || sc <= 0 || yr < 2020) continue; }
            else if ("series".equals(mode)) { if (!poster || sc <= 0 || !("series".equals(bucket) || "short".equals(bucket))) continue; }
            else if ("anime".equals(mode)) { if (!poster || sc <= 0 || !"anime".equals(bucket)) continue; }
            else { if (!poster || sc <= 0) continue; }
            poolItems.add(k);
        }
        Collections.sort(poolItems, (a, b) -> Double.compare(boardScore(b, mode, rows, scores, srcCount, years), boardScore(a, mode, rows, scores, srcCount, years)));
        JSONArray items = new JSONArray();
        for (int i = 0; i < poolItems.size() && i < 20; i++) {
            String k = poolItems.get(i);
            JSONObject one = JsonUtil.copy(rows.get(k));
            double sc = scores.get(k) == null ? 0 : scores.get(k);
            if (sc > 0) { try { one.put("score", sc == Math.floor(sc) ? String.valueOf((int) sc) : String.valueOf(Math.round(sc * 10) / 10.0)); } catch (Exception ignored) {} }
            items.put(one);
        }
        JSONObject o = new JSONObject();
        try { o.put("id", id); o.put("title", title); o.put("subtitle", sub); o.put("items", items); } catch (Exception ignored) {}
        return o;
    }

    private static double boardScore(String k, String mode, Map<String, JSONObject> rows, Map<String, Double> scores, Map<String, Integer> srcCount, Map<String, Integer> years) {
        JSONObject it = rows.get(k);
        double sc = scores.get(k) == null ? 0 : scores.get(k);
        int src = srcCount.get(k) == null ? 0 : srcCount.get(k);
        int yr = years.get(k) == null ? 2000 : years.get(k);
        int q = it == null ? 0 : qualityOf(it);
        if ("new".equals(mode)) return sc * 100.0 + yr * 0.6 + src * 2.0;
        if ("high".equals(mode)) return sc * 100.0 + src * 2.0 + (yr - 2000) * 0.1;
        if ("series".equals(mode) || "anime".equals(mode)) return sc * 100.0 + src * 3.0 + (yr - 2000) * 0.2;
        return sc * 100.0 + src * 3.0 + (yr - 2000) * 0.3 + q;
    }

    // ------------------------------------------------------------------ channel name canonicalisation

    private static final Pattern CH_PAREN = Pattern.compile("[\\(\\[（【][^\\)\\]）】]*[\\)\\]）】]");
    private static final Pattern CH_QUAL = Pattern.compile("(?i)(?:hd|fhd|uhd|sd|超清|高清|标清|蓝光|流畅|4k|8k|1080p?|720p?|576p?|480p?)$");
    private static final Pattern CH_SEP = Pattern.compile("[\\s\\-_·.．+＋]+");
    private static final Pattern CH_CCTV = Pattern.compile("^(cctv\\d{1,2})综合$");

    static String canonicalChannelName(String name) {
        if (name == null) return "";
        String s = name.trim();
        if (s.isEmpty()) return "";
        s = CH_PAREN.matcher(s).replaceAll("");
        for (int i = 0; i < 3; i++) {
            String t = CH_QUAL.matcher(s.trim()).replaceAll("").trim();
            if (t.equals(s) || t.isEmpty()) break;
            s = t;
        }
        s = CH_SEP.matcher(s.toLowerCase()).replaceAll("");
        Matcher m = CH_CCTV.matcher(s);
        if (m.matches()) s = m.group(1);
        return s;
    }

    // ------------------------------------------------------------------ source CRUD / import / probe

    private JSONObject sourceFromInput(JSONObject in, String kind, String format) {
        try {
            String name = JsonUtil.str(in, "name");
            String api = Net.normalizeApi(JsonUtil.str(in, "api"));
            if (api.isEmpty()) api = Net.normalizeApi(JsonUtil.str(in, "url"));
            if (api.isEmpty()) return null;
            String low = api.toLowerCase();
            if (kind == null || kind.isEmpty() || "auto".equals(kind)) {
                if (low.contains(".m3u") || low.contains(".m3u8") || low.endsWith(".txt")) kind = "m3u"; else kind = "cms";
            }
            if ("live".equals(kind)) kind = "m3u";
            JSONObject cfg = new JSONObject();
            if (name.isEmpty()) {
                try { name = new java.net.URL(api).getHost(); } catch (Exception e) { name = "未命名片源"; }
            }
            cfg.put("name", name.trim());
            cfg.put("api", api);
            cfg.put("kind", kind);
            cfg.put("format", "m3u".equals(kind) ? "auto" : (format == null || format.isEmpty() ? "auto" : format.toLowerCase()));
            cfg.put("enabled", true);
            boolean searchable = true;
            if ("m3u".equals(kind)) searchable = false;
            else if (in.has("searchable") && !in.isNull("searchable")) searchable = JsonUtil.b(in, "searchable", true);
            cfg.put("searchable", searchable);
            if (in.opt("headers") instanceof JSONObject) cfg.put("headers", in.optJSONObject("headers"));
            cfg.put("addedAt", System.currentTimeMillis() / 1000);
            cfg.put("key", ("m3u".equals(kind) ? "live-" : "cms-") + Net.sha1Hex(api).substring(0, 8));
            if (in.optBoolean("preset", false)) cfg.put("preset", true);
            return cfg;
        } catch (Exception e) { return null; }
    }

    private static int indexByApi(JSONArray list, String api) {
        String norm = Net.normalizeApi(api).toLowerCase();
        for (int i = 0; i < list.length(); i++) {
            JSONObject c = list.optJSONObject(i);
            if (c != null && norm.equals(Net.normalizeApi(JsonUtil.str(c, "api")).toLowerCase())) return i;
        }
        return -1;
    }

    /** Upserts one cfg into list; returns 1=new, 2=updated, 0=invalid. */
    private int upsert(JSONArray list, JSONObject cfg) {
        if (cfg == null) return 0;
        String api = JsonUtil.str(cfg, "api");
        int idx = indexByApi(list, api);
        try {
            if (idx >= 0) {
                JSONObject old = list.optJSONObject(idx);
                cfg.put("key", JsonUtil.str(old, "key"));
                if (old.has("addedAt")) cfg.put("addedAt", old.opt("addedAt"));
                if (old.optBoolean("preset", false)) cfg.put("preset", true);
                list.put(idx, cfg);
                return 2;
            }
            list.put(cfg);
            return 1;
        } catch (Exception e) { return 0; }
    }

    public JSONObject addSource(JSONObject in) throws Exception {
        String api = JsonUtil.str(in, "api");
        if (api.isEmpty()) throw new IOException("请填写片源地址");
        JSONObject cfg = sourceFromInput(in, JsonUtil.str(in, "kind"), JsonUtil.str(in, "format"));
        if (cfg == null) throw new IOException("片源地址无效");
        String napi = JsonUtil.str(cfg, "api");
        if (!(napi.startsWith("http://") || napi.startsWith("https://"))) throw new IOException("片源地址必须是有效的 http/https 链接");
        JSONArray list = store.sources();
        int r = upsert(list, cfg);
        if (r == 0) throw new IOException("无法保存片源");
        store.setSources(list); reload();
        JSONObject res = new JSONObject();
        res.put("ok", true); res.put("source", cfg); res.put("added", r == 1); res.put("sources", statuses());
        return res;
    }

    public boolean deleteSource(String key) {
        JSONArray list = store.sources();
        JSONArray next = new JSONArray(); boolean removed = false;
        for (int i = 0; i < list.length(); i++) {
            JSONObject c = list.optJSONObject(i);
            if (c == null) continue;
            if (key != null && key.equals(JsonUtil.str(c, "key"))) { removed = true; continue; }
            next.put(c);
        }
        if (removed) { store.setSources(next); reload(); }
        return removed;
    }

    public boolean toggleSource(String key, boolean enabled) {
        JSONArray list = store.sources();
        boolean found = false;
        for (int i = 0; i < list.length(); i++) {
            JSONObject c = list.optJSONObject(i);
            if (c != null && key != null && key.equals(JsonUtil.str(c, "key"))) {
                try { c.put("enabled", enabled); } catch (Exception ignored) {}
                found = true;
            }
        }
        if (found) { store.setSources(list); }
        return found;
    }

    public JSONObject importContent(String rawContent) {
        JSONObject resp = new JSONObject();
        JSONObject report = new JSONObject();
        JSONArray details = new JSONArray();
        try {
            String content = rawContent == null ? "" : rawContent.trim().replace("\uFEFF", "");
            if (content.isEmpty()) throw new IOException("内容为空");
            JSONObject root = new JSONObject(content);
            JSONArray list = store.sources();
            int imported = 0, updated = 0, skipped = 0;
            String sourceType = "tvbox";
            JSONArray sites = root.optJSONArray("sites");
            if (root.optJSONArray("sources") != null) {
                sourceType = "mujian";
                JSONArray arr = root.optJSONArray("sources");
                for (int i = 0; i < arr.length(); i++) {
                    JSONObject sm = arr.optJSONObject(i);
                    if (sm == null) { skipped++; continue; }
                    JSONObject cfg = sourceFromInput(sm, JsonUtil.str(sm, "kind"), JsonUtil.str(sm, "format"));
                    int r = upsert(list, cfg);
                    if (r == 1) imported++; else if (r == 2) updated++; else skipped++;
                }
            } else if (sites != null) {
                for (int i = 0; i < sites.length(); i++) {
                    JSONObject sm = sites.optJSONObject(i);
                    if (sm == null) { skipped++; continue; }
                    String type = JsonUtil.str(sm, "type");
                    String api = JsonUtil.str(sm, "api").trim();
                    String name = JsonUtil.str(sm, "name", "key", "title");
                    if (!(type.equals("0") || type.equals("1")) || !(api.startsWith("http://") || api.startsWith("https://"))) {
                        skipped++;
                        continue;
                    }
                    JSONObject in = new JSONObject();
                    in.put("name", name); in.put("api", api); in.put("kind", "cms");
                    in.put("format", "0".equals(type) ? "xml" : "json");
                    String sv = JsonUtil.str(sm, "searchable");
                    in.put("searchable", !("0".equals(sv) || "false".equalsIgnoreCase(sv)));
                    JSONObject cfg = sourceFromInput(in, "cms", "0".equals(type) ? "xml" : "json");
                    int r = upsert(list, cfg);
                    if (r == 1) { imported++; details.put("已导入 " + JsonUtil.str(cfg, "name")); }
                    else if (r == 2) updated++;
                    else skipped++;
                    if (imported + updated >= 220) { skipped++; }
                }
                JSONArray lives = root.optJSONArray("lives");
                if (lives != null) {
                    for (int i = 0; i < lives.length(); i++) {
                        JSONObject lm = lives.optJSONObject(i);
                        if (lm == null) continue;
                        String u = JsonUtil.str(lm, "url");
                        if (!(u.startsWith("http://") || u.startsWith("https://"))) continue;
                        String low = u.toLowerCase();
                        if (!(low.contains(".m3u") || low.contains(".m3u8") || low.endsWith(".txt"))) continue;
                        JSONObject in = new JSONObject();
                        in.put("name", JsonUtil.str(lm, "name", "group")); in.put("api", u); in.put("kind", "m3u");
                        JSONObject cfg = sourceFromInput(in, "m3u", "auto");
                        int r = upsert(list, cfg);
                        if (r == 1) imported++; else if (r == 2) updated++; else skipped++;
                    }
                }
            } else if (!JsonUtil.str(root, "api", "url").isEmpty()) {
                sourceType = "single";
                JSONObject cfg = sourceFromInput(root, JsonUtil.str(root, "kind", "type"), JsonUtil.str(root, "format"));
                int r = upsert(list, cfg);
                if (r == 1) imported++; else if (r == 2) updated++; else skipped++;
            } else {
                throw new IOException("未识别的源格式：支持 TVBox 配置、catTV源包、单源 JSON");
            }
            if (imported + updated == 0) {
                resp.put("ok", false); resp.put("error", "没有可导入的原生 CMS 站点（type 3/4 爬虫需要运行时）");
            } else {
                store.setSources(list); reload();
                resp.put("ok", true); resp.put("sources", statuses());
            }
            report.put("source", sourceType); report.put("imported", imported); report.put("updated", updated);
            report.put("skipped", skipped); report.put("details", details);
            resp.put("report", report);
        } catch (Exception e) {
            try {
                resp.put("ok", false); resp.put("error", e.getMessage() == null ? "导入失败" : e.getMessage());
                report.put("source", "unknown"); report.put("imported", 0); report.put("updated", 0); report.put("skipped", 0); report.put("details", details);
                resp.put("report", report);
            } catch (Exception ignored) {}
        }
        return resp;
    }

    public JSONObject importUrl(String url) {
        JSONObject resp = new JSONObject();
        try {
            String u = url == null ? "" : url.trim();
            if (!(u.startsWith("http://") || u.startsWith("https://"))) throw new IOException("订阅地址必须是 http/https 链接");
            Net.Resp r = Net.open("GET", u, Net.defaultHeaders(null), null, 5000, 9000, 5);
            byte[] body = Net.readAll(r, 6 << 20);
            if (r.code < 200 || r.code >= 300) throw new IOException("下载订阅失败：HTTP " + r.code);
            String text = new String(body, StandardCharsets.UTF_8).trim().replace("\uFEFF", "");
            if (text.startsWith("#EXTM3U") || text.contains("#genre#")) {
                JSONObject in = new JSONObject();
                in.put("api", r.finalUrl); in.put("kind", "m3u");
                String host = ""; try { host = new java.net.URL(r.finalUrl).getHost(); } catch (Exception ignored) {}
                in.put("name", "直播 · " + host);
                JSONArray list = store.sources();
                int added = upsert(list, sourceFromInput(in, "m3u", "auto"));
                store.setSources(list); reload();
                JSONObject report = new JSONObject();
                report.put("source", "m3u"); report.put("imported", added == 1 ? 1 : 0); report.put("updated", added == 2 ? 1 : 0); report.put("skipped", 0);
                report.put("details", new JSONArray().put("已添加直播源"));
                resp.put("ok", true); resp.put("report", report); resp.put("sources", statuses());
                return resp;
            }
            resp = importContent(text);
            if (resp.optJSONObject("report") != null) resp.getJSONObject("report").put("details", new JSONArray().put("订阅来源：" + r.finalUrl));
            return resp;
        } catch (Exception e) {
            try { resp.put("ok", false); resp.put("error", e.getMessage() == null ? "下载订阅失败" : e.getMessage()); } catch (Exception ignored) {}
            return resp;
        }
    }

    private JSONObject probe(JSONObject cfg, int readMs) {
        JSONObject res = new JSONObject();
        long t0 = System.currentTimeMillis();
        try {
            String kind = JsonUtil.str(cfg, "kind");
            if ("m3u".equals(kind)) {
                JSONArray chans = fetchLive(cfg);
                long lat = System.currentTimeMillis() - t0;
                res.put("ok", chans.length() > 0); res.put("latencyMs", lat);
                res.put("message", "可用 · " + chans.length() + " 个频道"); res.put("error", "");
                return res;
            }
            Map<String, String> q = new LinkedHashMap<>(); q.put("ac", "videolist"); q.put("pg", "1");
            FetchResult fr = cmsFetch(cfg, q, Math.min(4000, readMs), readMs);
            Parsed p = looksXml(cfg, fr.body) ? parseXmlList(cfg, fr.body, fr.finalUrl) : parseJsonList(cfg, fr.body, fr.finalUrl);
            long lat = System.currentTimeMillis() - t0;
            int n = p.items.length();
            if (n == 0) {
                res.put("ok", false); res.put("latencyMs", lat); res.put("message", "未返回内容");
                res.put("error", "源可访问但没有返回影片，可能不是 Apple CMS 接口");
            } else {
                res.put("ok", true); res.put("latencyMs", lat);
                res.put("message", lat > 2500 ? "可用 · 较慢 · " + n + " 条" : "可用 · " + n + " 条"); res.put("error", "");
            }
        } catch (Exception e) {
            long lat = System.currentTimeMillis() - t0;
            try { res.put("ok", false); res.put("latencyMs", lat); res.put("message", "连接失败"); res.put("error", e.getMessage() == null ? "连接失败" : e.getMessage()); } catch (Exception ignored) {}
        }
        return res;
    }

    public JSONObject testSource(JSONObject in) {
        String api = Net.normalizeApi(JsonUtil.str(in, "api"));
        String kind = JsonUtil.str(in, "kind");
        if (kind.isEmpty()) {
            String low = api.toLowerCase();
            kind = (low.contains(".m3u") || low.endsWith(".txt")) ? "m3u" : "cms";
        }
        JSONObject cfg = new JSONObject();
        try {
            cfg.put("api", api); cfg.put("name", JsonUtil.str(in, "name")); cfg.put("kind", kind);
            cfg.put("format", JsonUtil.str(in, "format")); cfg.put("headers", in.opt("headers"));
        } catch (Exception ignored) {}
        return probe(cfg, 8000);
    }

    public JSONObject testConfig(JSONObject cfg) { return probe(cfg, 7000); }

    /** Seeds a health status without issuing a request (used right after probing). */
    public void seedStatus(String key, String state, long latencyMs) {
        Status st = new Status();
        st.state = state; st.latencyMs = latencyMs;
        statuses.put(key, st);
    }

    /** Real search probe used by PresetSync to curate the built-in source set. */
    /**
     * Raw catalogue audit: adult category names declared by the class list and
     * adult/ad rows among the latest uploads. Filters keep the UI clean; the
     * audit lets the sync step decline catalogues that are adult or ad-heavy.
     */
    public JSONObject catalogAudit(JSONObject cfg) {
        JSONObject res = new JSONObject();
        JSONArray adultCats = new JSONArray();
        boolean ok = false;
        int raw = 0, adult = 0, ads = 0;
        try {
            Map<String, String> q = new LinkedHashMap<>(); q.put("ac", "list");
            FetchResult fr = cmsFetch(cfg, q, 3500, 5000);
            ok = true;
            String text = new String(fr.body, StandardCharsets.UTF_8);
            java.util.Set<String> seen = new java.util.HashSet<>();
            if (looksXml(cfg, fr.body)) {
                Matcher cm = Pattern.compile("<ty\\b[^>]*>([\\s\\S]*?)</ty>", Pattern.CASE_INSENSITIVE).matcher(text);
                while (cm.find()) {
                    String n = ContentFilter.clean(stripHtml(cm.group(1)));
                    if (!n.isEmpty() && ContentFilter.isExplicitAdultCategory(n) && seen.add(n)) adultCats.put(n);
                }
            } else {
                JSONObject root = new JSONObject(text);
                JSONArray cls = root.optJSONArray("class");
                JSONObject data = root.optJSONObject("data");
                if (cls == null && data != null) cls = data.optJSONArray("class");
                if (cls != null) for (int i = 0; i < cls.length(); i++) {
                    JSONObject c = cls.optJSONObject(i); if (c == null) continue;
                    String n = ContentFilter.clean(pick(c, "name", "type_name"));
                    if (!n.isEmpty() && ContentFilter.isExplicitAdultCategory(n) && seen.add(n)) adultCats.put(n);
                }
            }
        } catch (Exception ignored) {}
        try {
            Map<String, String> q = new LinkedHashMap<>(); q.put("ac", "videolist"); q.put("pg", "1");
            FetchResult fr = cmsFetch(cfg, q, 3500, 5000);
            ok = true;
            String text = new String(fr.body, StandardCharsets.UTF_8);
            if (looksXml(cfg, fr.body)) {
                Matcher vm = Pattern.compile("<video>([\\s\\S]*?)</video>", Pattern.CASE_INSENSITIVE).matcher(text);
                while (vm.find()) {
                    String b = vm.group(1);
                    String t = xmlValue(b, "name"); if (t.trim().isEmpty()) continue;
                    raw++;
                    String typ = xmlValue(b, "type"), note = xmlValue(b, "note");
                    if (ContentFilter.isAdult(t, typ, note, xmlValue(b, "actor"), xmlValue(b, "director"))
                            || ContentFilter.isAdultType(typ)) adult++;
                    if (ContentFilter.hasAdRaw(t, note, xmlValue(b, "des"))) ads++;
                }
            } else {
                JSONObject root = new JSONObject(text);
                JSONArray list = root.optJSONArray("list");
                JSONObject data = root.optJSONObject("data");
                if (list == null && data != null) list = data.optJSONArray("list");
                if (list == null && root.opt("data") instanceof JSONArray) list = root.optJSONArray("data");
                if (list != null) for (int i = 0; i < list.length(); i++) {
                    JSONObject v = list.optJSONObject(i); if (v == null) continue;
                    String t = pick(v, "vod_name", "name", "title"); if (t.trim().isEmpty()) continue;
                    raw++;
                    String typ = pick(v, "type_name", "vod_class", "type"), note = pick(v, "vod_remarks", "note", "remarks", "vod_state");
                    if (ContentFilter.isAdult(t, typ, note, pick(v, "vod_actor", "actor"), pick(v, "vod_director", "director"))
                            || ContentFilter.isAdultType(typ)) adult++;
                    if (ContentFilter.hasAdRaw(t, note, pick(v, "vod_content", "vod_blurb", "des", "description"))) ads++;
                }
            }
        } catch (Exception ignored) {}
        try {
            res.put("ok", ok); res.put("adultCats", adultCats);
            res.put("raw", raw); res.put("adult", adult); res.put("ads", ads);
        } catch (Exception ignored) {}
        return res;
    }

    public JSONObject searchProbe(JSONObject cfg, String q) {
        JSONObject res = new JSONObject();
        long t0 = System.currentTimeMillis();
        try {
            JSONArray items = cmsSearch(cfg, q, 5000);
            int n = items == null ? 0 : items.length();
            res.put("ok", true);
            res.put("items", n);
            // Relevance: probes reject sites that ignore `wd` and just dump their
            // latest uploads.
            int relevant = 0;
            JSONObject matched = null;
            for (int i = 0; i < n; i++) {
                JSONObject it = items.optJSONObject(i);
                if (it != null && JsonUtil.str(it, "title").contains(q)) {
                    relevant++;
                    if (matched == null) matched = it;
                }
            }
            res.put("relevant", relevant);
            // Landing pages (iqiyi.com/v_xxx.html …) cannot be played by the
            // player. Check the matched hit's detail for a direct media URL.
            boolean direct = false;
            if (n > 0) {
                JSONObject first = matched != null ? matched : items.optJSONObject(0);
                String vodId = first == null ? "" : JsonUtil.str(first, "vodId");
                if (!vodId.isEmpty()) {
                    try {
                        JSONObject d = cmsDetail(cfg, vodId);
                        JSONArray lines = d == null ? null : d.optJSONArray("lines");
                        if (lines != null) {
                            outer:
                            for (int i = 0; i < lines.length(); i++) {
                                JSONObject ln = lines.optJSONObject(i);
                                JSONArray eps = ln == null ? null : ln.optJSONArray("episodes");
                                if (eps == null) continue;
                                for (int j = 0; j < eps.length(); j++) {
                                    JSONObject ep = eps.optJSONObject(j);
                                    String u = ep == null ? "" : JsonUtil.str(ep, "url").toLowerCase();
                                    if (u.contains(".m3u8") || u.contains(".mp4") || u.contains(".flv") || u.contains(".mkv") || u.startsWith("/api/proxy")
                                            || u.contains("/share/") || u.contains("/play/")) { direct = true; break outer; }
                                }
                            }
                        }
                    } catch (Exception ignored) {}
                }
            }
            res.put("direct", direct);
            res.put("latencyMs", System.currentTimeMillis() - t0);
        } catch (Exception e) {
            try {
                res.put("ok", false);
                res.put("items", 0);
                res.put("latencyMs", System.currentTimeMillis() - t0);
                res.put("error", e.getMessage() == null ? "失败" : e.getMessage());
            } catch (Exception ignored) {}
        }
        return res;
    }
}
