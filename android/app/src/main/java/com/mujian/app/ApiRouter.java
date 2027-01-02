package com.mujian.app;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.File;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** Android implementation of the desktop's local HTTP API (same JSON shapes). */
public class ApiRouter implements LocalServer.Handler {
    public static final String VERSION = "1.0.9";

    private final Store store;
    private final SourceEngine engine;
    private final Proxy proxy;
    private final SubtitleService subtitles;
    private final DanmakuService danmaku;
    private final LocalServer server;
    private final long started = System.currentTimeMillis();
    /** Resolved share pages (url -> direct stream URL, or "" when none). */
    private final Map<String, String> resolveCache = new ConcurrentHashMap<>();
    private final CastResolver cast = new CastResolver();
    private static final Pattern[] RESOLVE_PATTERNS = {
            Pattern.compile("(https?://[^\\s\"'<>\\\\]+\\.m3u8(?:\\?[^\\s\"'<>\\\\]*)?)", Pattern.CASE_INSENSITIVE),
            Pattern.compile("(?i)(?:const|let|var)\\s+(?:url|playUrl|play_url|videoUrl|video_url|m3u8|streamUrl)\\s*=\\s*[\"']([^\"']+)[\"']"),
            Pattern.compile("\"(?:url|playUrl|play_url|videoUrl|video_url|m3u8|streamUrl)\"\\s*:\\s*\"([^\"]+)\""),
            Pattern.compile("[\"']([^\"']+\\.m3u8(?:\\?[^\"']*)?)[\"']"),
            Pattern.compile("[\"']([^\"']+\\.(?:mp4|flv)(?:\\?[^\"']*)?)[\"']"),
    };

    public ApiRouter(Store store, SourceEngine engine, Proxy proxy, SubtitleService subtitles,
                     DanmakuService danmaku, LocalServer server) {
        this.store = store;
        this.engine = engine;
        this.proxy = proxy;
        this.subtitles = subtitles;
        this.danmaku = danmaku;
        this.server = server;
    }

    @Override
    public void handle(Exchange ex) {
        String p = ex.path.startsWith("/api/") ? ex.path.substring(5) : ex.path;
        try {
            if (p.startsWith("window/")) { ex.sendErr(501, "window controls are unavailable in headless mode"); return; }
            if (p.startsWith("media/")) { serveMedia(ex, p); return; }
            if (p.startsWith("poster/") || p.startsWith("backdrop/")) { serveArt(ex, p); return; }
            if (p.startsWith("subtitles/file/")) { serveVtt(ex, p); return; }
            switch (p) {
                case "bootstrap": apiBootstrap(ex); break;
                case "health": apiHealth(ex); break;
                case "home": apiHome(ex); break;
                case "browse": apiBrowse(ex); break;
                case "update/check": apiUpdateCheck(ex); break;
                case "update/download": apiUpdateDownload(ex); break;
                case "update/progress": apiUpdateProgress(ex); break;
                case "update/install": apiUpdateInstall(ex); break;
                case "update/cancel": apiUpdateCancel(ex); break;
                case "resolve": apiResolve(ex); break;
                case "ranks": apiRanks(ex); break;
                case "search/stream": apiSearchStream(ex); break;
                case "search": apiSearch(ex); break;
                case "detail": apiDetail(ex); break;
                case "related": apiRelated(ex); break;
                case "cast/photo": apiCastPhoto(ex); break;
                case "live": apiLive(ex); break;
                case "sources": apiSources(ex); break;
                case "sources/import": apiSourcesImport(ex); break;
                case "sources/test": apiSourcesTest(ex); break;
                case "sources/toggle": apiSourcesToggle(ex); break;
                case "settings": apiSettings(ex); break;
                case "library": apiLibrary(ex); break;
                case "history": apiHistory(ex); break;
                case "history/clear": apiHistoryClear(ex); break;
                case "favorites": apiFavorites(ex); break;
                case "search-history/clear": apiSearchHistoryClear(ex); break;
                case "subtitles/search": apiSubtitleSearch(ex); break;
                case "subtitles/download": apiSubtitleDownload(ex); break;
                case "subtitles/convert": apiSubtitleConvert(ex); break;
                case "danmaku/candidates": apiDanmakuCandidates(ex); break;
                case "danmaku/fetch": apiDanmakuFetch(ex); break;
                case "danmaku/local": apiDanmakuLocal(ex); break;
                case "danmaku/send": apiDanmakuSend(ex); break;
                case "danmaku/import": apiDanmakuImport(ex); break;
                case "presets/status": apiPresetStatus(ex); break;
                case "presets/sync": apiPresetSync(ex); break;
                case "presets": apiPresetCatalog(ex); break;
                case "proxy": proxy.handleStream(ex); break;
                case "image": proxy.handleImage(ex); break;
                default: ex.sendErr(404, "unknown endpoint"); break;
            }
        } catch (Exception e) {
            String msg = e.getMessage() == null ? "server error" : e.getMessage();
            ex.sendErr(500, msg);
        }
    }

    // ------------------------------------------------------------------ helpers

    private static boolean isGet(Exchange ex) { return "GET".equals(ex.method); }
    private static boolean isPost(Exchange ex) { return "POST".equals(ex.method); }

    private JSONObject body(Exchange ex) {
        if (ex.body == null || ex.body.length == 0) return new JSONObject();
        JSONObject o = JsonUtil.parseObj(new String(ex.body, StandardCharsets.UTF_8), null);
        return o == null ? new JSONObject() : o;
    }

    private JSONObject publicSettings() {
        JSONObject set = store.rawSettings();
        JSONObject sub = set.optJSONObject("subtitle");
        JSONObject dm = set.optJSONObject("danmaku");
        boolean subConfigured = sub != null && !JsonUtil.str(sub, "apiKey").trim().isEmpty();
        boolean dmConfigured = dm != null && !JsonUtil.str(dm, "dandanAppId").trim().isEmpty() && !JsonUtil.str(dm, "dandanAppSecret").trim().isEmpty();
        try {
            if (sub != null) sub.put("apiKey", "");
            if (dm != null) { dm.put("dandanAppId", ""); dm.put("dandanAppSecret", ""); }
        } catch (Exception ignored) {}
        JSONObject res = new JSONObject();
        try {
            res.put("settings", set);
            res.put("subtitleKeyConfigured", subConfigured);
            res.put("danmakuKeyConfigured", dmConfigured);
        } catch (Exception ignored) {}
        return res;
    }

    private JSONObject presetStatus() {
        JSONObject st = store.preset();
        if (st == null || st.length() == 0) {
            try { st = new JSONObject(); st.put("version", PresetSync.VERSION); st.put("state", "idle"); } catch (Exception ignored) {}
        }
        return st;
    }

    // ------------------------------------------------------------------ core endpoints

    private void apiBootstrap(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        JSONObject pub = publicSettings();
        JSONObject out = new JSONObject();
        out.put("version", VERSION);
        out.put("platform", "android");
        out.put("dataDir", "");
        out.put("settings", pub.optJSONObject("settings"));
        out.put("library", store.library());
        out.put("sources", engine.statuses());
        out.put("builtin", true);
        out.put("window", false);
        out.put("webview2", "Android System WebView");
        out.put("subtitleKeyConfigured", pub.optBoolean("subtitleKeyConfigured", false));
        out.put("danmakuKeyConfigured", pub.optBoolean("danmakuKeyConfigured", false));
        out.put("preset", presetStatus());
        ex.sendJson(200, out);
    }

    private void apiHealth(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        Runtime rt = Runtime.getRuntime();
        long used = (rt.totalMemory() - rt.freeMemory()) / 1048576L;
        JSONObject out = new JSONObject();
        out.put("ok", true);
        out.put("name", "catTV");
        out.put("version", VERSION);
        out.put("platform", "android");
        out.put("uptimeSec", (System.currentTimeMillis() - started) / 1000);
        out.put("goGoroutines", Thread.activeCount());
        out.put("goHeapMB", used);
        out.put("goSysMB", rt.totalMemory() / 1048576L);
        out.put("externalMB", used);
        out.put("os", "android/" + android.os.Build.CPU_ABI);
        out.put("sources", store.sources().length());
        out.put("pid", android.os.Process.myPid());
        ex.sendJson(200, out);
    }

    private void apiHome(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        boolean builtinOnly = "1".equals(ex.q("builtin"));
        boolean refresh = "1".equals(ex.q("refresh"));
        ex.sendJson(200, engine.home(builtinOnly, refresh));
    }

    private void apiBrowse(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        String key = ex.q("source");
        if (key.isEmpty()) key = "all";
        try {
            ex.sendJson(200, engine.browse(key, ex.q("cat"), ex.q("page")));
        } catch (Exception e) {
            ex.sendErr(502, e.getMessage() == null ? "加载失败" : e.getMessage());
        }
    }

    private void apiUpdateCheck(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        ex.sendJson(200, UpdateChecker.check(ApiRouter.VERSION, "1".equals(ex.q("force"))));
    }

    // ------------------------------------------------------------------ in-app update

    private void apiUpdateDownload(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        JSONObject info = UpdateChecker.check(ApiRouter.VERSION, true);
        if (!info.optBoolean("ok", false)) { ex.sendErr(502, info.optString("error", "无法连接更新服务")); return; }
        if (!info.optBoolean("hasUpdate", false)) { ex.sendErr(409, "已经是最新版本 v" + VERSION); return; }
        JSONObject pick = null;
        JSONArray assets = info.optJSONArray("assets");
        if (assets != null) {
            for (int i = 0; i < assets.length(); i++) {
                JSONObject a = assets.optJSONObject(i);
                if (a != null && "android".equals(a.optString("platform")) && a.optString("name").toLowerCase(Locale.ROOT).endsWith(".apk")) { pick = a; break; }
            }
        }
        if (pick == null) { ex.sendErr(404, "没有找到适用于 Android 的安装包"); return; }
        try {
            JSONObject st = AppUpdater.start(info.optString("version"), pick.optString("name"), pick.optString("url"), pick.optLong("size", 0));
            JSONObject o = new JSONObject();
            o.put("ok", true); o.put("state", st);
            ex.sendJson(200, o);
        } catch (Exception e) {
            ex.sendErr(400, e.getMessage() == null ? "无法开始下载" : e.getMessage());
        }
    }

    private void apiUpdateProgress(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        ex.sendJson(200, AppUpdater.state());
    }

    private void apiUpdateInstall(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        try {
            JSONObject st = AppUpdater.install();
            JSONObject o = new JSONObject();
            o.put("ok", true); o.put("state", st);
            ex.sendJson(200, o);
        } catch (Exception e) {
            ex.sendErr(500, e.getMessage() == null ? "无法安装更新" : e.getMessage());
        }
    }

    private void apiUpdateCancel(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        AppUpdater.cancel();
        JSONObject o = new JSONObject();
        o.put("ok", true); o.put("state", AppUpdater.state());
        ex.sendJson(200, o);
    }

    // ------------------------------------------------------------------ share-page resolver

    private static boolean isDirectMedia(String url) {
        String p = url.toLowerCase(Locale.ROOT);
        int q = p.indexOf('?');
        if (q >= 0) p = p.substring(0, q);
        for (String ext : new String[]{".m3u8", ".mp4", ".flv", ".mkv", ".webm", ".mov", ".ts"}) {
            if (p.endsWith(ext)) return true;
        }
        return false;
    }

    private static String extractStream(String html, String base) {
        for (Pattern re : RESOLVE_PATTERNS) {
            Matcher m = re.matcher(html);
            int n = 0;
            while (m.find() && n++ < 6) {
                String c = m.group(1);
                if (c == null) continue;
                c = c.trim().replace("\\/", "/");
                if (c.isEmpty()) continue;
                try {
                    java.net.URL abs = new java.net.URL(new java.net.URL(base), c);
                    String proto = abs.getProtocol();
                    if ("http".equals(proto) || "https".equals(proto)) return abs.toString();
                } catch (Exception ignored) {}
            }
        }
        return null;
    }

    private void apiResolve(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        String raw = ex.q("url").trim();
        if (!raw.startsWith("http://") && !raw.startsWith("https://")) { ex.sendErr(400, "播放地址无效"); return; }
        if (isDirectMedia(raw)) {
            JSONObject o = new JSONObject();
            o.put("ok", true); o.put("url", raw); o.put("direct", true);
            ex.sendJson(200, o);
            return;
        }
        String hit = resolveCache.get(raw);
        if (hit != null) {
            JSONObject o = new JSONObject();
            if (!hit.isEmpty()) { o.put("ok", true); o.put("url", hit); }
            else { o.put("ok", false); o.put("error", "没有找到可播放的视频流"); }
            ex.sendJson(200, o);
            return;
        }
        String found = null;
        try {
            java.net.URL u = new java.net.URL(raw);
            Map<String, String> h = new LinkedHashMap<>();
            h.put("User-Agent", Net.DESKTOP_UA);
            h.put("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8");
            h.put("Referer", u.getProtocol() + "://" + u.getHost() + "/");
            Net.Resp r = Net.open("GET", raw, h, null, 7000, 7000, 3);
            if (r.code >= 200 && r.code < 400) {
                String body = new String(Net.readAll(r, 512 << 10), StandardCharsets.UTF_8);
                found = extractStream(body, r.finalUrl == null ? raw : r.finalUrl);
            }
        } catch (Exception ignored) {}
        if (resolveCache.size() > 300) resolveCache.clear();
        resolveCache.put(raw, found == null ? "" : found);
        JSONObject o = new JSONObject();
        if (found != null) { o.put("ok", true); o.put("url", found); }
        else { o.put("ok", false); o.put("error", "没有找到可播放的视频流"); }
        ex.sendJson(200, o);
    }

    private void apiRanks(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        ex.sendJson(200, engine.ranks());
    }

    private void apiDetail(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        String id = ex.q("id");
        if (id.isEmpty()) { ex.sendErr(400, "缺少影片 id"); return; }
        String key = ex.q("source");
        int colon = id.indexOf(':');
        if (colon > 0 && key.isEmpty()) key = id.substring(0, colon);
        if (key.isEmpty()) { ex.sendErr(400, "缺少片源"); return; }
        try {
            ex.sendJson(200, engine.detail(key, id));
        } catch (Exception e) {
            ex.sendErr(502, e.getMessage() == null ? "详情加载失败" : e.getMessage());
        }
    }

    private void apiSearch(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        String q = ex.q("q").trim();
        JSONArray groups = new JSONArray();
        long t0 = System.currentTimeMillis();
        if (!q.isEmpty()) {
            store.pushSearch(q);
            java.io.ByteArrayOutputStream bos = new java.io.ByteArrayOutputStream();
            engine.streamSearch(q, bos);
            JSONObject byKey = new JSONObject();
            for (String line : new String(bos.toByteArray(), StandardCharsets.UTF_8).split("\n")) {
                if (line.trim().isEmpty()) continue;
                JSONObject ev = JsonUtil.parseObj(line, null);
                if (ev == null || !"result".equals(JsonUtil.str(ev, "type"))) continue;
                JSONArray items = ev.optJSONArray("items");
                if (items == null || items.length() == 0) continue;
                for (int i = 0; i < items.length(); i++) {
                    JSONObject it = items.optJSONObject(i);
                    if (it == null) continue;
                    String title = cleanTitleForGroup(JsonUtil.str(it, "title"));
                    String gkey = groupKeyOf(title);
                    JSONObject g = byKey.optJSONObject(gkey);
                    if (g == null) {
                        g = new JSONObject();
                        g.put("title", title);
                        g.put("items", new JSONArray());
                        byKey.put(gkey, g);
                    }
                    g.getJSONArray("items").put(it);
                }
            }
            java.util.Iterator<String> it = byKey.keys();
            while (it.hasNext()) groups.put(byKey.opt(it.next()));
        }
        JSONObject out = new JSONObject();
        out.put("groups", groups);
        out.put("tookMs", System.currentTimeMillis() - t0);
        out.put("q", q);
        ex.sendJson(200, out);
    }

    private static String cleanTitleForGroup(String title) {
        if (title == null) return "";
        return title.replaceAll("[\\[\\(【（][^\\]\\)】）]*[\\]\\)】）]", "").replaceAll("\\s+", " ").trim();
    }

    private static String groupKeyOf(String title) {
        String t = title.toLowerCase();
        int i = t.indexOf("第");
        if (i > 0) return "g:" + t.substring(0, i);
        return "g:" + t;
    }

    private void apiSearchStream(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        final String q = ex.q("q").trim();
        Map<String, String> extra = new LinkedHashMap<>();
        extra.put("Cache-Control", "no-store");
        extra.put("X-Accel-Buffering", "no");
        final OutputStream out = ex.beginStream(200, "application/x-ndjson; charset=utf-8", -1, extra);
        if (q.isEmpty() || "1".equals(ex.q("prefetch"))) {
            // Prefetch from the search box is a desktop cache warmer; Android
            // answers it with an empty stream so typing never writes history.
            out.write("{\"type\":\"done\"}\n".getBytes(StandardCharsets.UTF_8));
            out.flush();
            return;
        }
        final java.util.concurrent.atomic.AtomicBoolean titleHit = new java.util.concurrent.atomic.AtomicBoolean(false);
        final java.util.concurrent.atomic.AtomicBoolean searchDone = new java.util.concurrent.atomic.AtomicBoolean(false);
        // Person branch (搜人名): resolves filmographies from Baike while the
        // title search runs and streams them as source "person".
        Thread person = new Thread(new Runnable() {
            @Override public void run() {
                try { personBranch(q, out, titleHit, searchDone); } catch (Throwable ignored) {}
            }
        }, "cattv-person-search");
        person.setDaemon(true);
        person.start();
        long t0 = System.currentTimeMillis();
        engine.streamSearch(q, out, titleHit, searchDone, false);
        int window = JsonUtil.i(store.rawSettings(), "searchTimeoutMs", 2200);
        if (window < 1500 || window > 3000) window = 2200;
        long left = window + 400L - (System.currentTimeMillis() - t0);
        if (left > 0) { try { person.join(left); } catch (InterruptedException ignored) {} }
        synchronized (out) {
            out.write("{\"type\":\"done\"}\n".getBytes(StandardCharsets.UTF_8));
            out.flush();
        }
    }

    private void personBranch(String q, OutputStream out, java.util.concurrent.atomic.AtomicBoolean titleHit,
                              java.util.concurrent.atomic.AtomicBoolean searchDone) throws Exception {
        if (!cast.looksLikePerson(q)) return;
        long t0 = System.currentTimeMillis();
        List<String> raw = cast.works(q);
        if (raw == null || raw.isEmpty()) return;
        String nq = normPersonText(q);
        List<String> titles = new ArrayList<>();
        Set<String> seen = new HashSet<>();
        for (String t : raw) {
            String x = t == null ? "" : t.trim();
            String nx = normPersonText(x);
            if (nx.isEmpty() || nx.equals(nq) || nx.contains(nq) || !seen.add(nx)) continue;
            int n = x.codePointCount(0, x.length());
            if (n < 2 || n > 24) continue;
            titles.add(x);
            if (titles.size() >= 5) break;
        }
        if (titles.isEmpty()) return;
        // Let the title search prove this is a title query first: if any result
        // title contains what was typed, do not probe filmography words.
        long waitStart = System.currentTimeMillis();
        while (System.currentTimeMillis() - waitStart < 1100) {
            if (titleHit.get()) return;
            if (searchDone.get()) break;
            try { Thread.sleep(70); } catch (InterruptedException e) { return; }
        }
        if (titleHit.get()) return;
        JSONArray items = engine.probePersonWorks(q, titles);
        if (items == null || items.length() == 0) return;
        JSONObject ev = new JSONObject();
        ev.put("type", "result");
        ev.put("phase", "person");
        ev.put("source", "person");
        ev.put("sourceName", "演员作品");
        ev.put("items", items);
        ev.put("latencyMs", System.currentTimeMillis() - t0);
        ev.put("error", "");
        byte[] line = (ev.toString() + "\n").getBytes(StandardCharsets.UTF_8);
        synchronized (out) { out.write(line); out.flush(); }
    }

    private static String normPersonText(String s) {
        if (s == null) return "";
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < s.length(); ) {
            int cp = s.codePointAt(i);
            i += Character.charCount(cp);
            if (Character.isLetterOrDigit(cp)) b.appendCodePoint(Character.toLowerCase(cp));
        }
        return b.toString();
    }

    /** Cast portrait: serve through the local image cache when Baike knows the person. */
    private void apiCastPhoto(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        String name = ex.q("name").trim();
        int n = name.codePointCount(0, name.length());
        if (n < 2 || n > 40) { ex.sendErr(404, "not found"); return; }
        String img = cast.photo(name);
        if (img == null || img.isEmpty()) { ex.sendErr(404, "not found"); return; }
        proxy.serveImageUrl(ex, img, "");
    }

    /** Related titles ranked from the local aggregate pool with a short reason each. */
    private void apiRelated(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        String key = ex.q("source").trim();
        String id = ex.q("id").trim();
        int colon = id.indexOf(':');
        if (colon > 0 && key.isEmpty()) key = id.substring(0, colon);
        if (key.isEmpty() || id.isEmpty()) { ex.sendErr(400, "缺少片源或影片 id"); return; }
        long t0 = System.currentTimeMillis();
        JSONArray items;
        try { items = engine.related(key, id); } catch (Exception e) { items = new JSONArray(); }
        JSONObject out = new JSONObject();
        out.put("items", items == null ? new JSONArray() : items);
        out.put("tookMs", System.currentTimeMillis() - t0);
        ex.sendJson(200, out);
    }

    private void apiLive(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        ex.sendJson(200, engine.live("1".equals(ex.q("refresh"))));
    }

    // ------------------------------------------------------------------ sources

    private void apiSources(Exchange ex) throws Exception {
        switch (ex.method) {
            case "GET": {
                JSONObject out = new JSONObject();
                out.put("statuses", engine.statuses());
                out.put("configs", store.sources());
                ex.sendJson(200, out);
                break;
            }
            case "POST": {
                try {
                    ex.sendJson(200, engine.addSource(body(ex)));
                } catch (Exception e) {
                    ex.sendErr(400, e.getMessage() == null ? "添加失败" : e.getMessage());
                }
                break;
            }
            case "DELETE": {
                String key = ex.q("key");
                if (!engine.deleteSource(key)) { ex.sendErr(404, "片源不存在或为内置片库"); return; }
                JSONObject out = new JSONObject();
                out.put("ok", true);
                out.put("sources", engine.statuses());
                ex.sendJson(200, out);
                break;
            }
            default: ex.sendErr(405, "method not allowed");
        }
    }

    private void apiSourcesImport(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        JSONObject in = body(ex);
        String url = JsonUtil.str(in, "url").trim();
        String content = JsonUtil.str(in, "content").trim();
        if (!url.isEmpty()) {
            ex.sendJson(200, engine.importUrl(url));
        } else if (!content.isEmpty()) {
            ex.sendJson(200, engine.importContent(content));
        } else {
            ex.sendErr(400, "请提供订阅地址或配置内容");
        }
    }

    private void apiSourcesTest(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        JSONObject in = body(ex);
        if (JsonUtil.str(in, "api").trim().isEmpty()) { ex.sendErr(400, "请填写片源地址"); return; }
        ex.sendJson(200, engine.testSource(in));
    }

    private void apiSourcesToggle(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        JSONObject in = body(ex);
        String key = JsonUtil.str(in, "key");
        boolean enabled = JsonUtil.b(in, "enabled", false);
        if (!engine.toggleSource(key, enabled)) { ex.sendErr(404, "片源不存在"); return; }
        JSONObject out = new JSONObject();
        out.put("ok", true);
        out.put("sources", engine.statuses());
        ex.sendJson(200, out);
    }

    // ------------------------------------------------------------------ settings & library

    private void apiSettings(Exchange ex) throws Exception {
        if ("GET".equals(ex.method)) { ex.sendJson(200, publicSettings()); return; }
        if (!"PUT".equals(ex.method)) { ex.sendErr(405, "method not allowed"); return; }
        JSONObject patch = body(ex);
        boolean clearKey = patch.optBoolean("clearSubtitleKey", false);
        patch.remove("clearSubtitleKey");
        boolean clearDm = patch.optBoolean("clearDanmakuKey", false);
        patch.remove("clearDanmakuKey");

        JSONObject subPatch = patch.optJSONObject("subtitle");
        if (subPatch != null) {
            if (subPatch.has("apiKey") && JsonUtil.str(subPatch, "apiKey").trim().isEmpty() && !clearKey) subPatch.remove("apiKey");
            if (clearKey) subPatch.put("apiKey", "");
        } else if (clearKey) {
            JSONObject o = new JSONObject(); o.put("apiKey", ""); patch.put("subtitle", o);
        }
        JSONObject dmPatch = patch.optJSONObject("danmaku");
        if (dmPatch != null) {
            for (String f : new String[]{"dandanAppId", "dandanAppSecret"}) {
                if (dmPatch.has(f) && JsonUtil.str(dmPatch, f).trim().isEmpty() && !clearDm) dmPatch.remove(f);
            }
            if (clearDm) { dmPatch.put("dandanAppId", ""); dmPatch.put("dandanAppSecret", ""); }
        } else if (clearDm) {
            JSONObject o = new JSONObject(); o.put("dandanAppId", ""); o.put("dandanAppSecret", "");
            patch.put("danmaku", o);
        }
        JSONObject merged = JsonUtil.deepMerge(store.rawSettings(), patch);
        store.replaceSettings(merged);
        ex.sendJson(200, publicSettings());
    }

    private void apiLibrary(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        ex.sendJson(200, store.library());
    }

    private void apiHistory(Exchange ex) throws Exception {
        if (isPost(ex)) {
            JSONObject e = body(ex);
            JSONObject item = e.optJSONObject("item");
            if (item == null || JsonUtil.str(item, "id").isEmpty()) { ex.sendErr(400, "缺少影片信息"); return; }
            store.upsertHistory(e);
            JSONObject out = new JSONObject(); out.put("ok", true);
            ex.sendJson(200, out);
        } else if ("DELETE".equals(ex.method)) {
            String id = ex.q("id");
            if (id.isEmpty()) { ex.sendErr(400, "缺少 id"); return; }
            store.removeHistory(id);
            JSONObject out = new JSONObject(); out.put("ok", true);
            ex.sendJson(200, out);
        } else ex.sendErr(405, "method not allowed");
    }

    private void apiHistoryClear(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        store.clearHistory();
        JSONObject out = new JSONObject(); out.put("ok", true);
        ex.sendJson(200, out);
    }

    private void apiFavorites(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        JSONObject item = body(ex);
        if (JsonUtil.str(item, "id").isEmpty()) { ex.sendErr(400, "缺少影片 id"); return; }
        boolean added = store.toggleFavorite(item);
        JSONObject out = new JSONObject();
        out.put("ok", true);
        out.put("added", added);
        out.put("library", store.library());
        ex.sendJson(200, out);
    }

    private void apiSearchHistoryClear(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        store.clearSearches();
        JSONObject out = new JSONObject(); out.put("ok", true);
        ex.sendJson(200, out);
    }

    // ------------------------------------------------------------------ subtitles

    private void apiSubtitleSearch(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        ex.sendJson(200, subtitles.search(body(ex)));
    }

    private void apiSubtitleDownload(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        JSONObject in = body(ex);
        String fileId = JsonUtil.str(in, "fileId").trim();
        if (fileId.isEmpty()) { ex.sendErr(400, "缺少字幕 fileId"); return; }
        try {
            ex.sendJson(200, subtitles.download(fileId, JsonUtil.str(in, "fileName")));
        } catch (Exception e) {
            String msg = e.getMessage() == null ? "字幕下载失败" : e.getMessage();
            ex.sendErr(msg.contains("尚未配置") ? 400 : 502, msg);
        }
    }

    private void apiSubtitleConvert(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        try {
            ex.sendJson(200, subtitles.convert(body(ex)));
        } catch (Exception e) {
            ex.sendErr(400, e.getMessage() == null ? "字幕转换失败" : e.getMessage());
        }
    }

    private void serveVtt(Exchange ex, String p) {
        if (!isGet(ex) && !"HEAD".equals(ex.method)) { ex.sendErr(405, "method not allowed"); return; }
        String name = p.substring("subtitles/file/".length());
        if (name.endsWith(".vtt")) name = name.substring(0, name.length() - 4);
        File f = subtitles.vttFile(name);
        if (f == null) { ex.sendText(404, "not found"); return; }
        try {
            byte[] data = readFile(f);
            Map<String, String> extra = new LinkedHashMap<>();
            extra.put("Cache-Control", "public, max-age=86400");
            ex.sendBytes(200, "text/vtt; charset=utf-8", data, extra);
        } catch (Exception e) { ex.sendText(404, "not found"); }
    }

    // ------------------------------------------------------------------ danmaku

    private void apiDanmakuCandidates(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        JSONObject req = body(ex);
        JSONObject cfg = store.rawSettings().optJSONObject("danmaku");
        JSONObject out = new JSONObject();
        out.put("ok", true);
        out.put("candidates", danmaku.candidates(req, cfg));
        ex.sendJson(200, out);
    }

    private void apiDanmakuFetch(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        JSONObject req = body(ex);
        JSONObject cfg = store.rawSettings().optJSONObject("danmaku");
        ex.sendJson(200, danmaku.fetch(req, cfg));
    }

    private void apiDanmakuLocal(Exchange ex) throws Exception {
        String key = ex.q("key").trim();
        if (key.isEmpty()) { ex.sendErr(400, "缺少 key"); return; }
        if (isGet(ex)) {
            JSONObject out = new JSONObject();
            out.put("items", danmaku.localItems(key));
            out.put("key", key);
            ex.sendJson(200, out);
        } else if ("DELETE".equals(ex.method)) {
            danmaku.clearLocal(key);
            JSONObject out = new JSONObject(); out.put("ok", true);
            ex.sendJson(200, out);
        } else ex.sendErr(405, "method not allowed");
    }

    private void apiDanmakuImport(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        JSONObject in = body(ex);
        byte[] raw;
        try {
            raw = android.util.Base64.decode(JsonUtil.str(in, "contentBase64").trim(), android.util.Base64.DEFAULT);
        } catch (Exception e) {
            ex.sendErr(400, "弹幕文件内容无效"); return;
        }
        String key = JsonUtil.str(in, "key");
        try {
            int n = danmaku.importFile(key, JsonUtil.str(in, "fileName"), raw);
            JSONObject out = new JSONObject();
            out.put("ok", true); out.put("imported", n); out.put("items", danmaku.localItems(key.trim()));
            ex.sendJson(200, out);
        } catch (Exception e) {
            ex.sendErr(400, e.getMessage() == null ? "导入弹幕失败" : e.getMessage());
        }
    }

    private void apiDanmakuSend(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        JSONObject in = body(ex);
        String key = JsonUtil.str(in, "key");
        try {
            JSONObject item = danmaku.send(key, JsonUtil.str(in, "text"), JsonUtil.i(in, "mode", 1),
                    JsonUtil.str(in, "color"), JsonUtil.i(in, "size", 24), JsonUtil.d(in, "time", 0));
            JSONObject out = new JSONObject();
            out.put("ok", true);
            out.put("item", item);
            out.put("count", danmaku.localItems(key.trim()).length());
            ex.sendJson(200, out);
        } catch (Exception e) {
            ex.sendErr(400, e.getMessage() == null ? "发送失败" : e.getMessage());
        }
    }

    // ------------------------------------------------------------------ preset pack

    private void apiPresetStatus(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        JSONObject out = new JSONObject();
        out.put("status", presetStatus());
        out.put("presetVersion", PresetSync.VERSION);
        out.put("sources", engine.statuses());
        out.put("configs", store.sources());
        ex.sendJson(200, out);
    }

    private void apiPresetSync(Exchange ex) throws Exception {
        if (!isPost(ex)) { ex.sendErr(405, "method not allowed"); return; }
        PresetSync.start(store, engine, true);
        JSONObject out = new JSONObject();
        out.put("ok", true);
        out.put("status", presetStatus());
        ex.sendJson(200, out);
    }

    private void apiPresetCatalog(Exchange ex) throws Exception {
        if (!isGet(ex)) { ex.sendErr(405, "method not allowed"); return; }
        JSONObject out = new JSONObject();
        out.put("catalog", new JSONObject());
        out.put("status", presetStatus());
        ex.sendJson(200, out);
    }

    // ------------------------------------------------------------------ artwork & media

    private void serveArt(Exchange ex, String p) throws Exception {
        if (!isGet(ex) && !"HEAD".equals(ex.method)) { ex.sendErr(405, "method not allowed"); return; }
        boolean wide = p.startsWith("backdrop/");
        String name = p.substring(wide ? "backdrop/".length() : "poster/".length());
        if (name.endsWith(".svg")) name = name.substring(0, name.length() - 4);
        String asset = Builtin.artAsset(name, wide);
        if (asset == null) { ex.sendText(404, "not found"); return; }
        server.serveAsset(ex, asset, "image/svg+xml; charset=utf-8", "public, max-age=86400");
    }

    private void serveMedia(Exchange ex, String p) throws Exception {
        if (!isGet(ex) && !"HEAD".equals(ex.method)) { ex.sendErr(405, "method not allowed"); return; }
        if (!p.endsWith("/sintel-10s.mp4")) { ex.sendText(404, "not found"); return; }
        byte[] data = server.readAsset("web/assets/media-sintel.mp4");
        if (data == null || data.length == 0) { ex.sendText(404, "embedded demo media missing"); return; }
        String range = ex.header("range");
        if (range != null && range.startsWith("bytes=")) {
            String spec = range.substring(6).trim();
            int dash = spec.indexOf('-');
            long start = 0, end = data.length - 1;
            try {
                if (dash > 0) {
                    start = Long.parseLong(spec.substring(0, dash));
                    if (dash + 1 < spec.length()) end = Long.parseLong(spec.substring(dash + 1));
                } else if (dash == 0 && spec.length() > 1) {
                    long suffix = Long.parseLong(spec.substring(1));
                    start = Math.max(0, data.length - suffix);
                }
            } catch (Exception e) { start = 0; end = data.length - 1; }
            if (start < 0) start = 0;
            if (end >= data.length) end = data.length - 1;
            if (start > end) {
                Map<String, String> extra = new LinkedHashMap<>();
                extra.put("Content-Range", "bytes */" + data.length);
                ex.sendBytes(416, "text/plain; charset=utf-8", new byte[0], extra);
                return;
            }
            int len = (int) (end - start + 1);
            byte[] part = new byte[len];
            System.arraycopy(data, (int) start, part, 0, len);
            Map<String, String> extra = new LinkedHashMap<>();
            extra.put("Accept-Ranges", "bytes");
            extra.put("Content-Range", "bytes " + start + "-" + end + "/" + data.length);
            extra.put("Cache-Control", "public, max-age=86400");
            ex.sendBytes(206, "video/mp4", "HEAD".equals(ex.method) ? new byte[0] : part, extra);
            return;
        }
        Map<String, String> extra = new LinkedHashMap<>();
        extra.put("Accept-Ranges", "bytes");
        extra.put("Cache-Control", "public, max-age=86400");
        ex.sendBytes(200, "video/mp4", "HEAD".equals(ex.method) ? new byte[0] : data, extra);
    }

    private static byte[] readFile(File f) throws IOException {
        java.io.FileInputStream in = new java.io.FileInputStream(f);
        try {
            java.io.ByteArrayOutputStream bos = new java.io.ByteArrayOutputStream();
            byte[] buf = new byte[16384]; int n;
            while ((n = in.read(buf)) > 0) bos.write(buf, 0, n);
            return bos.toByteArray();
        } finally { try { in.close(); } catch (Exception ignored) {} }
    }
}
