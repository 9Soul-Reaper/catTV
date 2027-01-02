package com.mujian.app;

import android.content.Context;
import android.content.SharedPreferences;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.Iterator;

/** Local JSON state store backed by SharedPreferences. */
public class Store {
    private final SharedPreferences sp;
    private JSONObject settings;
    private JSONObject library;
    private JSONArray sources;
    private JSONObject preset;

    public Store(Context ctx) {
        sp = ctx.getSharedPreferences("mujian_state", Context.MODE_PRIVATE);
        settings = JsonUtil.parseObj(sp.getString("settings", ""), null);
        if (settings == null) settings = defaultSettings();
        else settings = JsonUtil.deepMerge(defaultSettings(), settings);
        sanitizeSettings();
        library = JsonUtil.parseObj(sp.getString("library", ""), null);
        if (library == null) library = defaultLibrary();
        else {
            try {
                JSONObject d = defaultLibrary();
                if (!library.has("favorites")) library.put("favorites", d.optJSONArray("favorites"));
                if (!(library.opt("history") instanceof JSONObject)) library.put("history", new JSONObject());
                if (!(library.opt("searches") instanceof JSONArray)) library.put("searches", new JSONArray());
            } catch (Exception ignored) {}
        }
        sources = JsonUtil.parseArr(sp.getString("sources", "[]"));
        preset = JsonUtil.parseObj(sp.getString("preset", ""), null);
        if (preset == null) preset = new JSONObject();
        try { preset.put("version", PresetSync.VERSION); } catch (Exception ignored) {}
    }

    public static JSONObject defaultSettings() {
        try {
            JSONObject s = new JSONObject();
            s.put("theme", "dark");
            s.put("accent", "cinnabar");
            s.put("glass", 1.0);
            s.put("reduceMotion", false);
            s.put("searchTimeoutMs", 2200);
            s.put("concurrency", 40);
            s.put("posterProxy", true);
            JSONObject ad = new JSONObject();
            ad.put("enabled", true); ad.put("seconds", 8); ad.put("intervalMin", 10);
            s.put("adWarning", ad);
            JSONObject sub = new JSONObject();
            sub.put("auto", true); sub.put("autoDownload", true);
            sub.put("languages", new JSONArray().put("zh-cn").put("zh-tw").put("en"));
            sub.put("apiKey", ""); sub.put("threshold", 55); sub.put("userAgent", "Mujian/1.0");
            s.put("subtitle", sub);
            JSONObject dm = new JSONObject();
            dm.put("enabled", true); dm.put("opacity", 0.86); dm.put("fontSize", 24); dm.put("speed", 1.0);
            dm.put("scroll", true); dm.put("top", true); dm.put("bottom", true);
            dm.put("blockWords", new JSONArray());
            dm.put("bilibili", true); dm.put("dandanAppId", ""); dm.put("dandanAppSecret", ""); dm.put("customUrl", "");
            s.put("danmaku", dm);
            JSONObject pl = new JSONObject();
            pl.put("speed", 1.0); pl.put("autoNext", true); pl.put("volume", 0.9);
            s.put("player", pl);
            JSONObject sk = new JSONObject();
            sk.put("enabled", true); sk.put("introSec", 90); sk.put("outroSec", 60); sk.put("auto", false); sk.put("smart", true);
            s.put("skip", sk);
            return s;
        } catch (Exception e) { return new JSONObject(); }
    }

    public static JSONObject defaultLibrary() {
        JSONObject l = new JSONObject();
        try {
            l.put("favorites", new JSONArray());
            l.put("history", new JSONObject());
            l.put("searches", new JSONArray());
        } catch (Exception ignored) {}
        return l;
    }

    private static int clampInt(JSONObject o, String key, int def, int min, int max) {
        int v = JsonUtil.i(o, key, def);
        if (v < min || v > max) v = def;
        try { o.put(key, v); } catch (Exception ignored) {}
        return v;
    }

    private static double clampDouble(JSONObject o, String key, double def, double min, double max) {
        double v = JsonUtil.d(o, key, def);
        if (v < min || v > max) v = def;
        try { o.put(key, v); } catch (Exception ignored) {}
        return v;
    }

    private void sanitizeSettings() {
        try {
            JSONObject ad = JsonUtil.obj(settings, "adWarning");
            if (ad == null) { ad = new JSONObject(); settings.put("adWarning", ad); }
            clampInt(ad, "seconds", 8, 2, 60);
            clampInt(ad, "intervalMin", 10, 1, 120);

            JSONObject sub = JsonUtil.obj(settings, "subtitle");
            if (sub == null) { sub = new JSONObject(); settings.put("subtitle", sub); }
            clampInt(sub, "threshold", 55, 20, 95);
            if (!(sub.opt("languages") instanceof JSONArray) || sub.optJSONArray("languages").length() == 0) {
                sub.put("languages", new JSONArray().put("zh-cn").put("zh-tw").put("en"));
            }
            if (JsonUtil.str(sub, "userAgent").isEmpty()) sub.put("userAgent", "Mujian/1.0");

            JSONObject dm = JsonUtil.obj(settings, "danmaku");
            if (dm == null) { dm = new JSONObject(); settings.put("danmaku", dm); }
            clampDouble(dm, "opacity", 0.86, 0.1, 1.0);
            clampInt(dm, "fontSize", 24, 14, 44);
            clampDouble(dm, "speed", 1.0, 0.4, 3.0);
            if (!(dm.opt("blockWords") instanceof JSONArray)) dm.put("blockWords", new JSONArray());
            JSONArray cleaned = new JSONArray();
            JSONArray bw = dm.optJSONArray("blockWords");
            if (bw != null) {
                for (int i = 0; i < bw.length() && cleaned.length() < 80; i++) {
                    String w = String.valueOf(bw.opt(i)).trim();
                    if (!w.isEmpty() && w.length() <= 40) cleaned.put(w);
                }
            }
            dm.put("blockWords", cleaned);

            JSONObject pl = JsonUtil.obj(settings, "player");
            if (pl == null) { pl = new JSONObject(); settings.put("player", pl); }
            clampDouble(pl, "speed", 1.0, 0.5, 3.0);
            clampDouble(pl, "volume", 0.9, 0.0, 1.0);

            JSONObject sk = JsonUtil.obj(settings, "skip");
            if (sk == null) { sk = new JSONObject(); settings.put("skip", sk); }
            if (!sk.has("enabled")) sk.put("enabled", true);
            clampInt(sk, "introSec", 90, 0, 600);
            clampInt(sk, "outroSec", 60, 0, 600);
            if (!sk.has("auto")) sk.put("auto", false);
            if (!sk.has("smart")) sk.put("smart", true);
            clampInt(settings, "searchTimeoutMs", 2200, 1500, 3000);
            clampInt(settings, "concurrency", 40, 4, 96);
            clampDouble(settings, "glass", 1.0, 0.0, 1.6);
        } catch (Exception ignored) {}
        persistSettings();
    }

    private void persistSettings() { sp.edit().putString("settings", settings.toString()).apply(); }
    private void persistLibrary() { sp.edit().putString("library", library.toString()).apply(); }
    private void persistSources() { sp.edit().putString("sources", sources.toString()).apply(); }
    private void persistPreset() { sp.edit().putString("preset", preset.toString()).apply(); }

    public synchronized JSONObject rawSettings() { return JsonUtil.copy(settings); }

    public synchronized void replaceSettings(JSONObject merged) {
        settings = JsonUtil.deepMerge(defaultSettings(), merged);
        sanitizeSettings();
    }

    public synchronized JSONObject library() { return JsonUtil.copy(library); }

    public synchronized void saveLibrary(JSONObject lib) {
        library = JsonUtil.copy(lib);
        persistLibrary();
    }

    public synchronized void upsertHistory(JSONObject e) {
        try {
            JSONObject item = e.optJSONObject("item");
            if (item == null || JsonUtil.str(item, "id").isEmpty()) return;
            double pos = JsonUtil.d(e, "position", 0);
            if (pos < 1) e.put("position", 0);
            e.put("updatedAt", System.currentTimeMillis());
            JSONObject hist = library.optJSONObject("history");
            if (hist == null) { hist = new JSONObject(); library.put("history", hist); }
            hist.put(JsonUtil.str(item, "id"), e);
            if (hist.length() > 120) {
                String oldest = null; long oldestAt = Long.MAX_VALUE;
                java.util.Iterator<String> it = hist.keys();
                while (it.hasNext()) {
                    String k = it.next();
                    long at = JsonUtil.l(hist.optJSONObject(k), "updatedAt", 0);
                    if (at < oldestAt) { oldestAt = at; oldest = k; }
                }
                if (oldest != null) hist.remove(oldest);
            }
            persistLibrary();
        } catch (Exception ignored) {}
    }

    public synchronized void removeHistory(String id) {
        JSONObject hist = library.optJSONObject("history");
        if (hist != null) { hist.remove(id); persistLibrary(); }
    }

    public synchronized void clearHistory() {
        try { library.put("history", new JSONObject()); persistLibrary(); } catch (Exception ignored) {}
    }

    public synchronized boolean toggleFavorite(JSONObject item) {
        try {
            String id = JsonUtil.str(item, "id");
            JSONArray favs = library.optJSONArray("favorites");
            if (favs == null) { favs = new JSONArray(); library.put("favorites", favs); }
            int found = -1;
            for (int i = 0; i < favs.length(); i++) {
                JSONObject f = favs.optJSONObject(i);
                if (f != null && id.equals(JsonUtil.str(f, "id"))) { found = i; break; }
            }
            if (found >= 0) {
                JSONArray next = new JSONArray();
                for (int i = 0; i < favs.length(); i++) if (i != found) next.put(favs.opt(i));
                library.put("favorites", next);
                persistLibrary();
                return false;
            }
            JSONArray next = new JSONArray();
            next.put(JsonUtil.copy(item));
            for (int i = 0; i < favs.length() && next.length() < 300; i++) next.put(favs.opt(i));
            library.put("favorites", next);
            persistLibrary();
            return true;
        } catch (Exception e) { return false; }
    }

    public synchronized void pushSearch(String q) {
        q = q == null ? "" : q.trim();
        if (q.isEmpty() || q.length() > 60) return;
        try {
            JSONArray old = library.optJSONArray("searches");
            if (old == null) old = new JSONArray();
            JSONArray next = new JSONArray();
            next.put(q);
            for (int i = 0; i < old.length() && next.length() < 12; i++) {
                String s = String.valueOf(old.opt(i));
                if (!s.equalsIgnoreCase(q)) next.put(s);
            }
            library.put("searches", next);
            persistLibrary();
        } catch (Exception ignored) {}
    }

    public synchronized void clearSearches() {
        try { library.put("searches", new JSONArray()); persistLibrary(); } catch (Exception ignored) {}
    }

    public synchronized JSONArray sources() { return JsonUtil.copy(sources); }

    public synchronized void setSources(JSONArray list) { sources = JsonUtil.copy(list); persistSources(); }

    public synchronized JSONObject preset() { return JsonUtil.copy(preset); }

    public synchronized void savePreset(JSONObject st) {
        try { st.put("updatedAt", System.currentTimeMillis()); } catch (Exception ignored) {}
        preset = JsonUtil.copy(st);
        persistPreset();
    }
}
