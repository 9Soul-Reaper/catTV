package com.mujian.app;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.IOException;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.Callable;
import java.util.concurrent.ExecutorCompletionService;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;

/**
 * Curated built-in source pack (mirrors the desktop policy):
 *   1. probe every whitelisted Apple-CMS candidate with a real search + direct
 *      m3u8/mp4 detail check;
 *   2. enable the fastest healthy few (at most MAX_VOD, one per host) and keep
 *      the next few healthy ones disabled as an automatic standby pool;
 *   3. verify and keep the public IPTV playlists;
 *   4. replace previous preset entries + prune legacy aggregate leftovers,
 *      leaving user-added sources untouched. If nothing passes, the previous
 *      list is kept instead of being wiped.
 */
public final class PresetSync {
    private PresetSync() {}

    public static final int VERSION = 13;
    private static final int MAX_VOD = 20;
    private static final int MAX_BACKUP = 6;
    private static final int MAX_LIVE = 12;
    private static final int MAX_ANIME = 4;
    private static final String[] PROBE_QUERIES = {"庆余年", "甄嬛传"};
    private static final String[] ANIME_PROBE_QUERIES = {"海贼王", "火影忍者"};

    private static volatile boolean running = false;

    // Verified live at build time (search hits + direct streams). Re-probed on
    // every sync; dead ones drop out automatically. Third column groups
    // mirrors of one catalogue so only one mirror is enabled.
    // Verified live on 2027-01-02 (desktop and Android share the same pack).
    // Dead / query-ignoring entries (U酷 502、最大资源忽略搜索词) were dropped.
    private static final String[][] VOD_CONFIGS = {
            {"非凡影视", "https://api.ffzyapi.com/api.php/provide/vod/", "ffzy"},
            {"红牛资源", "https://www.hongniuzy2.com/api.php/provide/vod/", "hongniu"},
            {"虎牙资源", "https://www.huyaapi.com/api.php/provide/vod/from/hym3u8", "huya"},
            {"360影视", "https://360zy.com/api.php/provide/vod/", "360"},
            {"360影视", "https://360zyzz.com/api.php/provide/vod/", "360"},
            {"金鹰资源", "https://jyzyapi.com/api.php/provide/vod/", "jinying"},
            {"百度资源", "https://api.apibdzy.com/api.php/provide/vod/", "baidu"},
            {"光速资源", "https://api.guangsuapi.com/api.php/provide/vod/", "guangsu"},
            {"魔都资源", "https://mdzyapi.com/api.php/provide/vod/", "modu"},
            {"如意资源", "https://cj.rytvapi.com/api.php/provide/vod/", "ruyi"},
            {"如意资源", "https://bycj.rytvapi.com/api.php/provide/vod/", "ruyi"},
            {"豪华资源", "https://hhzyapi.com/api.php/provide/vod/", "haohua"},
            {"暴风资源", "https://apibfzy.com/api.php/provide/vod/", "baofeng"},
            {"暴风资源", "https://bfzy2.tv/api.php/provide/vod/", "baofeng"},
            {"优质资源", "https://api.yyzy-tv.vip/inc/apijson.php", "youzhi"},
            {"iQIYI资源", "https://www.iqiyizyapi.com/api.php/provide/vod/", "iqiyi"}
    };

    // Dedicated anime catalogues (看番 hub). Unreachable ones are dropped by
    // the same probe; the hub still aggregates every source's anime section.
    private static final String[][] ANIME_CONFIGS = {
            {"魔都动漫", "https://caiji.moduapi.cc/api.php/provide/vod/", "modudongman"}
    };

    // GitHub-hosted lists use jsDelivr CDN URLs: raw.githubusercontent.com
    // dropped connections when 20+ lists were fetched at once. 月辰 / 澳门 /
    // Kimentanm were removed (zero usable or mostly promo channels).
    private static final String[][] LIVE_LISTS = {
            {"iptv-org 中国", "https://iptv-org.github.io/iptv/countries/cn.m3u"},
            {"自动测速 IPv4", "https://live.zbds.top/tv/iptv4.m3u"},
            {"光年 GNTV", "https://cdn.jsdelivr.net/gh/YueChan/Live@main/GNTV.m3u"},
            {"vbskycn IPv4", "https://cdn.jsdelivr.net/gh/vbskycn/iptv@master/tv/iptv4.m3u"},
            {"itvlist 自动刷新", "https://cdn.jsdelivr.net/gh/mzky/checklist@master/itvlist.m3u"},
            {"zbefine 综合", "https://cdn.jsdelivr.net/gh/zbefine/iptv@main/iptv.m3u"},
            {"suxuang IPv4", "https://cdn.jsdelivr.net/gh/suxuang/myIPTV@main/ipv4.m3u"},
            {"BigBigGrandG 集合", "https://cdn.jsdelivr.net/gh/BigBigGrandG/IPTV-URL@release/Gather.m3u"},
            {"Guovin 自动测速", "https://cdn.jsdelivr.net/gh/Guovin/iptv-api@gd/output/result.m3u"},
            {"epg.pw 大陆频道", "https://epg.pw/test_channels.m3u"},
            {"iptv-org 新闻", "https://iptv-org.github.io/iptv/categories/news.m3u"},
            {"iptv-org 娱乐", "https://iptv-org.github.io/iptv/categories/entertainment.m3u"},
            {"iptv-org 中文", "https://iptv-org.github.io/iptv/languages/zho.m3u"},
            {"iptv-org 少儿", "https://iptv-org.github.io/iptv/categories/kids.m3u"},
            {"iptv-org 动漫", "https://iptv-org.github.io/iptv/categories/animation.m3u"},
            {"vamoschuck 茶客", "https://cdn.jsdelivr.net/gh/vamoschuck/TV@main/M3U"},
            {"iptv-org 香港", "https://iptv-org.github.io/iptv/countries/hk.m3u"},
            {"iptv-org 台湾", "https://iptv-org.github.io/iptv/countries/tw.m3u"},
            {"BurningC4 IPTV", "https://cdn.jsdelivr.net/gh/BurningC4/Chinese-IPTV@master/TV-IPV4.m3u"},
            {"xykt 国产直播", "https://xykt-fix.github.io/unf.m3u"},
            {"YanG 集合", "https://cdn.jsdelivr.net/gh/YanG-1989/m3u@main/Gather.m3u"},
            {"fanmingming IPv6", "https://cdn.jsdelivr.net/gh/fanmingming/live@main/tv/m3u/ipv6.m3u"}
    };

    private static final String[] JUNK_NAMES = {"伦理", "成人", "情色", "18禁", "福利", "国产自拍", "午夜"};
    private static final String[] LEGACY_AGG_PREFIX = {"建安", "豪华", "虎牙", "百度", "U酷", "量子", "暴风", "非凡", "红牛", "金鹰", "光速", "魔都",
            "360", "天涯", "无尽", "黑木耳", "索尼", "快看", "卧龙", "新浪", "极速", "天空", "闪电", "优质", "茅台", "樱花", "哔嘀", "影库", "大米", "泡菜", "骑士"};

    public static boolean isRunning() { return running; }

    public static void start(final Store store, final SourceEngine engine, final boolean force) {
        synchronized (PresetSync.class) {
            if (running) return;
            running = true;
        }
        new Thread(() -> {
            try { runSync(store, engine); }
            catch (Exception e) { safeError(store, e.getMessage()); }
            finally { running = false; }
        }, "mujian-preset-sync").start();
    }

    private static void safeError(Store store, String msg) {
        try {
            JSONObject st = store.preset();
            st.put("version", VERSION); st.put("state", "error");
            st.put("lastError", msg == null ? "同步失败" : msg);
            store.savePreset(st);
        } catch (Exception ignored) {}
    }

    private static String cleanName(String s) {
        if (s == null) return "";
        s = s.replace('┃', ' ');
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < s.length(); ) {
            int cp = s.codePointAt(i); i += Character.charCount(cp);
            if (Character.isLetterOrDigit(cp) || cp == ' ') b.appendCodePoint(cp);
            else if ("-_.·&+/()".indexOf(cp) >= 0) b.appendCodePoint(cp);
        }
        String out = JsonUtil.collapse(b.toString());
        while (out.length() > 0 && "-_.·&+/() ".indexOf(out.charAt(0)) >= 0) out = out.substring(1);
        while (out.length() > 0 && "-_.·&+/() ".indexOf(out.charAt(out.length() - 1)) >= 0) out = out.substring(0, out.length() - 1);
        if (out.codePointCount(0, out.length()) > 22) out = out.substring(0, out.offsetByCodePoints(0, 22));
        return out.isEmpty() ? "内置片源" : out;
    }

    private static boolean nameLooksClean(String s) {
        for (String j : JUNK_NAMES) if (s.contains(j)) return false;
        return true;
    }

    /** Old TVBox aggregate leftovers imported by pre-1.2 builds. */
    private static boolean isLegacyAggregate(JSONObject c) {
        String key = JsonUtil.str(c, "key");
        if (key.startsWith("preset-cat-") || key.endsWith("-cat")) return true;
        if (!"cms".equals(JsonUtil.str(c, "kind"))) return false;
        String n = JsonUtil.str(c, "name").trim();
        if (n.contains("刺桐")) return true;
        for (String p : LEGACY_AGG_PREFIX) {
            if (n.startsWith(p + "资源") && n.contains(" ")) return true;
        }
        return false;
    }

    /** Primary probe must match the query and expose a playable stream; the
     *  secondary probe tolerates an empty page (a catalogue may lack that show)
     *  but rejects rows that ignore the query. */
    private static boolean probePass(JSONObject r, boolean primary) {
        if (r == null) return false;
        if (!r.optBoolean("ok", false)) return !primary;
        int items = r.optInt("items", 0);
        if (items == 0) return !primary;
        if (r.optInt("relevant", 0) < 1) return false;
        return !primary || r.optBoolean("direct", false);
    }

    private static class Candidate {
        String name, api, format, group;
        boolean searchable = true;
        boolean anime = false; // dedicated anime catalogue
        boolean ok = false;
        boolean clean = false; // audited: no adult categories, almost no adult rows
        int items = 0;
        int adultCats = 0;
        long latency = 0;
    }

    private static class LivePick {
        String name, url;
        int chans;
        int adult = 0;
        int junk = 0;
        boolean clean = true;
    }

    /** Adds a candidate if its host/group is new and dst is below cap. */
    private static boolean tryTake(Candidate c, List<Candidate> dst, int cap, Set<String> usedHost, Set<String> usedGroup) {
        if (dst.size() >= cap) return false;
        String host = "";
        try { host = new URL(c.api).getHost().toLowerCase(); } catch (Exception ignored) {}
        if (host.isEmpty()) return false;
        String group = (c.group == null || c.group.isEmpty()) ? host : c.group;
        if (usedHost.contains(host) || usedGroup.contains(group)) return false;
        usedHost.add(host);
        usedGroup.add(group);
        dst.add(c);
        return true;
    }

    private static void runSync(Store store, SourceEngine engine) {
        JSONArray details = new JSONArray();
        JSONObject state = new JSONObject();
        try {
            state.put("version", VERSION); state.put("state", "running"); state.put("details", details);
        } catch (Exception ignored) {}
        store.savePreset(state);

        // ---------- 1) curated candidate list ----------
        List<Candidate> candidates = new ArrayList<>();
        Set<String> seenApi = new HashSet<>();
        for (String[] cfgEntry : VOD_CONFIGS) {
            String api = Net.normalizeApi(cfgEntry[1]);
            String lower = api.toLowerCase();
            if (api.isEmpty() || seenApi.contains(lower) || !nameLooksClean(cfgEntry[0])) continue;
            seenApi.add(lower);
            Candidate c = new Candidate();
            c.name = cfgEntry[0]; c.api = api; c.format = "json"; c.searchable = true;
            c.group = cfgEntry.length > 2 ? cfgEntry[2] : "";
            candidates.add(c);
        }
        for (String[] cfgEntry : ANIME_CONFIGS) {
            String api = Net.normalizeApi(cfgEntry[1]);
            String lower = api.toLowerCase();
            if (api.isEmpty() || seenApi.contains(lower) || !nameLooksClean(cfgEntry[0])) continue;
            seenApi.add(lower);
            Candidate c = new Candidate();
            c.name = cfgEntry[0]; c.api = api; c.format = "json"; c.searchable = true; c.anime = true;
            c.group = cfgEntry.length > 2 ? cfgEntry[2] : "";
            candidates.add(c);
        }
        if (candidates.isEmpty()) {
            try {
                state.put("state", "error");
                state.put("lastError", "没有可用的候选点播源");
                details.put("没有可用的候选点播源");
            } catch (Exception ignored) {}
            store.savePreset(state);
            return;
        }
        try { details.put("从 " + candidates.size() + " 个精选候选中实测筛选（探针片名：庆余年、甄嬛传）"); } catch (Exception ignored) {}

        // ---------- 2) probe candidates in parallel ----------
        int threads = Math.min(16, candidates.size());
        ExecutorService pool = Executors.newFixedThreadPool(threads);
        for (final Candidate c : candidates) {
            pool.submit(() -> {
                try {
                    JSONObject cfg = new JSONObject();
                    cfg.put("key", "probe"); cfg.put("name", c.name); cfg.put("kind", "cms");
                    cfg.put("api", c.api); cfg.put("format", c.format); cfg.put("enabled", true);
                    // Two different shows: a real catalogue answers both, a site
                    // that ignores the search term returns nothing relevant.
                    JSONObject r1 = engine.searchProbe(cfg, c.anime ? ANIME_PROBE_QUERIES[0] : PROBE_QUERIES[0]);
                    JSONObject r2 = engine.searchProbe(cfg, c.anime ? ANIME_PROBE_QUERIES[1] : PROBE_QUERIES[1]);
                    boolean ok = probePass(r1, true) && probePass(r2, false);
                    // Catalogue audit: reject adult sections, adult-heavy or ad-heavy
                    // latest uploads even when mainstream searches look clean.
                    JSONObject audit = engine.catalogAudit(cfg);
                    int raw = audit.optInt("raw", 0), adult = audit.optInt("adult", 0), ads = audit.optInt("ads", 0);
                    boolean audited = audit.optBoolean("ok", false);
                    JSONArray ac = audit.optJSONArray("adultCats");
                    int adultCats = ac == null ? 0 : ac.length();
                    if (ok && raw >= 4 && adult * 100 > raw * 15) ok = false;
                    if (ok && raw >= 6 && ads * 100 > raw * 45) ok = false;
                    c.ok = ok;
                    // Clean = latest uploads are virtually adult-free and ad-light.
                    // Nearly every public catalogue has an 伦理片 section; those
                    // categories and their rows are filtered in SourceEngine.
                    c.clean = ok && audited && raw >= 4 && adult * 100 <= raw * 3 && ads * 100 <= raw * 15;
                    c.adultCats = adultCats;
                    c.items = r1.optInt("items", 0);
                    c.latency = r1.optLong("latencyMs", 0) + r2.optLong("latencyMs", 0);
                } catch (Exception ignored) {}
            });
        }
        pool.shutdown();
        // Every probe carries its own 5s search / 7.5s detail timeout; wait for
        // all of them instead of cutting the pool off mid-probe (48s used to
        // drop the last batches on slow mobile networks -> zero sources).
        try { pool.awaitTermination(110, TimeUnit.SECONDS); } catch (InterruptedException ignored) {}

        Collections.sort(candidates, new Comparator<Candidate>() {
            @Override public int compare(Candidate a, Candidate b) {
                if (a.ok != b.ok) return a.ok ? -1 : 1;
                if (a.ok && a.clean != b.clean) return a.clean ? -1 : 1;
                if ((a.items > 0) != (b.items > 0)) return a.items > 0 ? -1 : 1;
                return Long.compare(a.latency, b.latency);
            }
        });
        List<Candidate> picked = new ArrayList<>();
        List<Candidate> backup = new ArrayList<>();
        Set<String> usedHost = new HashSet<>();
        Set<String> usedGroup = new HashSet<>();
        int reachable = 0, cleanOk = 0;
        for (Candidate c : candidates) {
            if (c.ok) { reachable++; if (c.clean) cleanOk++; }
        }
        // Purely clean catalogues first (audited, no adult category). Mixed
        // catalogues are data-filtered everywhere and only fill in when fewer
        // than six clean sources survive the network probe.
        for (Candidate c : candidates) {
            if (c.anime || !c.ok || !c.clean) continue;
            tryTake(c, picked, MAX_VOD, usedHost, usedGroup);
        }
        // Second tier: catalogues that passed the search/adult-ratio/direct
        // stream probes but are not "clean" enough for the first tier. Rows
        // are still filtered individually, so fill the cap instead of leaving
        // the user with a short source list.
        if (picked.size() < MAX_VOD) {
            for (Candidate c : candidates) {
                if (c.anime || !c.ok || c.clean) continue;
                if (picked.size() >= MAX_VOD) break;
                tryTake(c, picked, MAX_VOD, usedHost, usedGroup);
            }
        }
        // Dedicated anime catalogues: any healthy one (group unique), up to
        // MAX_ANIME enabled plus two standby entries.
        List<Candidate> pickedAnime = new ArrayList<>();
        List<Candidate> backupAnime = new ArrayList<>();
        for (Candidate c : candidates) {
            if (!c.anime || !c.ok) continue;
            if (pickedAnime.size() < MAX_ANIME) {
                tryTake(c, pickedAnime, MAX_ANIME, usedHost, usedGroup);
            } else if (backupAnime.size() < 2) {
                backupAnime.add(c);
            }
        }
        // Standby pool: healthy leftovers, including a same-group mirror on a
        // different host (fastest replacement when its primary dies).
        Set<String> backupHost = new HashSet<>();
        for (Candidate c : candidates) {
            if (c.anime || !c.ok || backup.size() >= MAX_BACKUP) continue;
            String host = "";
            try { host = new URL(c.api).getHost().toLowerCase(); } catch (Exception ignored) {}
            if (host.isEmpty() || usedHost.contains(host) || backupHost.contains(host)) continue;
            backupHost.add(host);
            backup.add(c);
        }
        if (cleanOk > 0) {
            try { details.put("安全审计：干净源 " + cleanOk + " 个，启用 " + picked.size() + " 个（成人分类/成人条目与广告标题已拦截）"); } catch (Exception ignored) {}
        }

        // Offline / slow-network fallback: probes can all time out on mobile
        // data while the sites themselves still work later. Never leave a
        // first-run user with an empty home screen: enable a conservative
        // static subset instead, and let the next sync replace it.
        boolean fallback = false;
        if (picked.isEmpty()) {
            List<Candidate> fb = new ArrayList<>();
            Set<String> fh = new HashSet<>(), fg = new HashSet<>();
            for (Candidate c : candidates) {
                if (c.anime) continue;
                String host = "";
                try { host = new URL(c.api).getHost().toLowerCase(); } catch (Exception ignored) {}
                if (host.isEmpty() || !fh.add(host)) continue;
                String group = (c.group == null || c.group.isEmpty()) ? host : c.group;
                if (!fg.add(group)) continue;
                fb.add(c);
                if (fb.size() >= 10) break;
            }
            if (fb.isEmpty()) {
                try {
                    state.put("state", "error");
                    state.put("lastError", "没有可用的候选点播源");
                    details.put("没有可用的候选点播源");
                } catch (Exception ignored) {}
                store.savePreset(state);
                return;
            }
            picked = fb;
            fallback = true;
            try { details.put("网络较慢或受限，本轮实测未全部返回，已先启用 " + fb.size() + " 个候选片源"); } catch (Exception ignored) {}
        }

        // ---------- 3) live lists in parallel ----------
        ExecutorService lpool = Executors.newFixedThreadPool(Math.max(1, LIVE_LISTS.length));
        ExecutorCompletionService<LivePick> lecs = new ExecutorCompletionService<>(lpool);
        for (final String[] lv : LIVE_LISTS) {
            lecs.submit((Callable<LivePick>) () -> {
                try {
                    Map<String, String> h = Net.defaultHeaders(null);
                    Net.Resp r = Net.open("GET", lv[1], h, null, 8000, 18000, 4);
                    byte[] body = Net.readAll(r, 8 << 20);
                    if (r.code < 200 || r.code >= 300) throw new IOException("HTTP " + r.code);
                    JSONArray chans = SourceEngine.parseM3U(new String(body, StandardCharsets.UTF_8), "");
                    int n = chans.length();
                    int adultN = 0, junkN = 0;
                    for (int k = 0; k < n; k++) {
                        JSONObject ch = chans.optJSONObject(k);
                        if (ch == null) continue;
                        String cname = JsonUtil.str(ch, "name"), cgroup = JsonUtil.str(ch, "group");
                        if (ContentFilter.isAdultLive(cname, cgroup)) { adultN++; continue; }
                        if (ContentFilter.isJunkLive(cname, cgroup)) junkN++;
                    }
                    int usable = n - adultN - junkN;
                    if (usable < 20) {
                        synchronized (details) { try { details.put("直播列表 " + lv[0] + " 可用频道过少（" + usable + "），已跳过"); } catch (Exception ignored) {} }
                        return null;
                    }
                    if (adultN > 0 && (adultN > 10 || adultN * 100 > n * 3)) {
                        synchronized (details) { try { details.put("直播列表 " + lv[0] + " 含 " + adultN + " 个成人频道，已淘汰"); } catch (Exception ignored) {} }
                        return null;
                    }
                    if (junkN > 0 && junkN * 100 > n * 15) {
                        synchronized (details) { try { details.put("直播列表 " + lv[0] + " 推广频道过多（" + junkN + "/" + n + "），已淘汰"); } catch (Exception ignored) {} }
                        return null;
                    }
                    if (adultN > 0) {
                        synchronized (details) { try { details.put("直播列表 " + lv[0] + " 含 " + adultN + " 个成人频道（已屏蔽）"); } catch (Exception ignored) {} }
                    }
                    LivePick lp = new LivePick();
                    lp.name = lv[0]; lp.url = Net.normalizeApi(lv[1]); lp.chans = usable;
                    lp.adult = adultN; lp.junk = junkN; lp.clean = adultN == 0;
                    return lp;
                } catch (Exception e) {
                    synchronized (details) { try { details.put("直播列表 " + lv[0] + " 拉取失败：" + e.getMessage()); } catch (Exception ignored) {} }
                    return null;
                }
            });
        }
        lpool.shutdown();
        List<LivePick> healthyLive = new ArrayList<>();
        long ldeadline = System.currentTimeMillis() + 24000;
        for (int i = 0; i < LIVE_LISTS.length; i++) {
            long left = ldeadline - System.currentTimeMillis();
            if (left <= 0) break;
            try {
                Future<LivePick> f = lecs.poll(left, TimeUnit.MILLISECONDS);
                if (f == null) break;
                LivePick lp = f.get();
                if (lp != null) healthyLive.add(lp);
            } catch (Exception e) { break; }
        }
        // Clean lists (zero adult channels) keep declared priority and fill the
        // slots first; lists with filtered adult channels only fill remaining.
        List<LivePick> pickedLive = new ArrayList<>();
        for (int pass = 0; pass < 2; pass++) {
            for (String[] lv : LIVE_LISTS) {
                for (LivePick lp : healthyLive) {
                    if (lp.name == null || !lp.name.equals(lv[0])) continue;
                    if ((lp.adult == 0) != (pass == 0)) continue;
                    if (pickedLive.size() < MAX_LIVE) pickedLive.add(lp);
                    else {
                        synchronized (details) { try { details.put("直播列表「" + lp.name + "」可用（" + lp.chans + " 频道），超出 " + MAX_LIVE + " 个上限"); } catch (Exception ignored) {} }
                    }
                    break;
                }
            }
        }

        // ---------- 4) assemble the new source list ----------
        JSONArray old = store.sources();
        JSONArray next = new JSONArray();
        Set<String> userApis = new HashSet<>();
        int prunedLegacy = 0;
        for (int i = 0; i < old.length(); i++) {
            JSONObject c = old.optJSONObject(i);
            if (c == null) continue;
            if (c.optBoolean("preset", false)) continue;
            if (isLegacyAggregate(c)) { prunedLegacy++; continue; }
            next.put(c);
            userApis.add(Net.normalizeApi(JsonUtil.str(c, "api")).toLowerCase());
        }
        int importedVod = 0, importedLive = 0, skipped = 0;
        for (LivePick lv : pickedLive) {
            String low = lv.url.toLowerCase();
            if (userApis.contains(low)) continue;
            try {
                JSONObject cfg = new JSONObject();
                cfg.put("key", "preset-live-" + Net.sha1Hex(lv.url).substring(0, 8));
                cfg.put("name", "直播 · " + lv.name);
                cfg.put("kind", "m3u"); cfg.put("api", lv.url); cfg.put("format", "auto");
                cfg.put("enabled", true); cfg.put("searchable", false); cfg.put("preset", true);
                cfg.put("addedAt", System.currentTimeMillis() / 1000);
                next.put(cfg);
                importedLive++;
                details.put("直播列表「" + lv.name + "」" + lv.chans + " 个频道");
            } catch (Exception ignored) {}
        }
        for (Candidate c : picked) {
            String low = c.api.toLowerCase();
            if (userApis.contains(low)) continue;
            try {
                JSONObject cfg = new JSONObject();
                cfg.put("key", "preset-cms-" + Net.sha1Hex(c.api).substring(0, 8));
                cfg.put("name", c.name); cfg.put("kind", "cms"); cfg.put("api", c.api); cfg.put("format", c.format);
                cfg.put("enabled", true); cfg.put("searchable", c.searchable); cfg.put("preset", true);
                cfg.put("addedAt", System.currentTimeMillis() / 1000);
                next.put(cfg);
                importedVod++;
            } catch (Exception ignored) {}
        }
        for (Candidate c : backup) {
            String low = c.api.toLowerCase();
            if (userApis.contains(low)) continue;
            try {
                JSONObject cfg = new JSONObject();
                cfg.put("key", "preset-cms-" + Net.sha1Hex(c.api).substring(0, 8));
                cfg.put("name", c.name); cfg.put("kind", "cms"); cfg.put("api", c.api); cfg.put("format", c.format);
                cfg.put("enabled", false); cfg.put("searchable", c.searchable); cfg.put("preset", true);
                cfg.put("addedAt", System.currentTimeMillis() / 1000);
                next.put(cfg);
                details.put("备用源 " + c.name + "（自动接管故障线路）");
            } catch (Exception ignored) {}
        }
        List<String> animeNames = new ArrayList<>();
        for (Candidate c : pickedAnime) {
            String low = c.api.toLowerCase();
            if (userApis.contains(low)) continue;
            try {
                JSONObject cfg = new JSONObject();
                cfg.put("key", "preset-cms-" + Net.sha1Hex(c.api).substring(0, 8));
                cfg.put("name", c.name); cfg.put("kind", "cms"); cfg.put("api", c.api); cfg.put("format", c.format);
                cfg.put("enabled", true); cfg.put("searchable", true); cfg.put("preset", true); cfg.put("anime", true);
                cfg.put("addedAt", System.currentTimeMillis() / 1000);
                next.put(cfg);
                animeNames.add(c.name);
            } catch (Exception ignored) {}
        }
        for (Candidate c : backupAnime) {
            String low = c.api.toLowerCase();
            if (userApis.contains(low)) continue;
            try {
                JSONObject cfg = new JSONObject();
                cfg.put("key", "preset-cms-" + Net.sha1Hex(c.api).substring(0, 8));
                cfg.put("name", c.name); cfg.put("kind", "cms"); cfg.put("api", c.api); cfg.put("format", c.format);
                cfg.put("enabled", false); cfg.put("searchable", true); cfg.put("preset", true); cfg.put("anime", true);
                cfg.put("addedAt", System.currentTimeMillis() / 1000);
                next.put(cfg);
            } catch (Exception ignored) {}
        }
        if (!animeNames.isEmpty()) {
            StringBuilder an = new StringBuilder("番剧源（看番栏目）：");
            for (int i = 0; i < animeNames.size(); i++) { if (i > 0) an.append("、"); an.append(animeNames.get(i)); }
            try { details.put(an.toString()); } catch (Exception ignored) {}
        }
        if (prunedLegacy > 0) { try { details.put("已清理 " + prunedLegacy + " 个旧版聚合残留源"); } catch (Exception ignored) {} }
        // Keep any source the user added while we were probing. Old preset
        // entries are deliberately skipped so a failed source cannot survive
        // as a ghost and exceed the cap.
        for (int i = 0; i < old.length(); i++) {
            JSONObject c = old.optJSONObject(i);
            if (c == null || c.optBoolean("preset", false) || isLegacyAggregate(c)) continue;
            String low = Net.normalizeApi(JsonUtil.str(c, "api")).toLowerCase();
            if (userApis.add(low)) next.put(c);
        }
        skipped = Math.max(0, candidates.size() - picked.size() - backup.size());
        store.setSources(next);
        engine.reload();

        // Seed health status for the freshly probed sources.
        for (Candidate c : picked) {
            engine.seedStatus("preset-cms-" + Net.sha1Hex(c.api).substring(0, 8), c.latency > 2800 ? "slow" : "ready", c.latency);
        }
        for (Candidate c : pickedAnime) {
            engine.seedStatus("preset-cms-" + Net.sha1Hex(c.api).substring(0, 8), c.latency > 2800 ? "slow" : "ready", c.latency);
        }
        for (LivePick lv : pickedLive) {
            engine.seedStatus("preset-live-" + Net.sha1Hex(lv.url).substring(0, 8), "ready", 200);
        }

        int totalVod = 0, totalAnime = 0, totalLive = 0, backupCount = 0;
        for (int i = 0; i < next.length(); i++) {
            JSONObject c = next.optJSONObject(i);
            if (c == null || !c.optBoolean("preset", false)) continue;
            if ("m3u".equals(JsonUtil.str(c, "kind"))) totalLive++;
            else if (c.optBoolean("anime", false)) { if (c.optBoolean("enabled", true)) totalAnime++; else backupCount++; }
            else if (c.optBoolean("enabled", true)) totalVod++;
            else backupCount++;
        }
        try {
            JSONArray newDetails = new JSONArray();
            newDetails.put("实测 " + candidates.size() + " 个候选：" + reachable + " 个健康，启用 " + totalVod + " 个点播源 + " + totalAnime + " 个番剧源 + " + backupCount + " 个备用 + " + totalLive + " 个直播列表");
            for (int i = 0; i < details.length() && newDetails.length() < 24; i++) newDetails.put(details.opt(i));
            state.put("version", VERSION);
            state.put("state", totalVod > 0 ? "done" : "error");
            state.put("syncedAt", System.currentTimeMillis() / 1000);
            state.put("importedVod", importedVod); state.put("importedLive", importedLive);
            state.put("existing", 0); state.put("skipped", skipped);
            state.put("totalPresetVod", totalVod); state.put("totalPresetAnime", totalAnime);
            state.put("totalPresetLive", totalLive); state.put("backupVod", backupCount);
            state.put("details", newDetails);
            state.put("lastError", fallback ? "网络较慢或受限，已启用候选片源兜底，稍后可重新同步" : (totalVod > 0 ? "" : "本轮没有实测通过的点播源，请稍后重试"));
        } catch (Exception ignored) {}
        store.savePreset(state);
    }
}
