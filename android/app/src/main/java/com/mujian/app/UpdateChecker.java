package com.mujian.app;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.LinkedHashMap;
import java.util.Map;

/** Compares the installed Android version with the latest GitHub release. */
public class UpdateChecker {
    public static final String FEED = "https://api.github.com/repos/9Soul-Reaper/catTV/releases/latest";

    private static volatile JSONObject cache;
    private static volatile long cacheAt = 0;

    public static JSONObject check(String current, boolean force) {
        long now = System.currentTimeMillis();
        JSONObject hit = cache;
        if (!force && hit != null && now - cacheAt < 600000 && current.equals(hit.optString("current"))) return hit;
        JSONObject res = new JSONObject();
        try {
            res.put("ok", false);
            res.put("current", current);
            res.put("hasUpdate", false);
            Map<String, String> h = new LinkedHashMap<>();
            h.put("Accept", "application/vnd.github+json, application/json");
            h.put("User-Agent", "catTV/" + current + " Android");
            String body = Net.getText(FEED, h, 5000, 8000, 1 << 20);
            JSONObject raw = new JSONObject(body);
            String ver = extractVersion(raw.optString("tag_name", ""));
            if (ver.isEmpty()) ver = extractVersion(raw.optString("version", ""));
            if (ver.isEmpty()) {
                String msg = raw.optString("message", "");
                res.put("error", msg.isEmpty() ? "发布信息里没有版本号" : "更新服务：" + msg);
                return res;
            }
            res.put("version", ver);
            res.put("name", raw.optString("name", ""));
            String notes = raw.optString("body", "");
            if (notes.isEmpty()) notes = raw.optString("notes", "");
            res.put("notes", notes);
            String url = raw.optString("html_url", "");
            if (url.isEmpty()) url = raw.optString("url", "");
            res.put("url", url);
            res.put("publishedAt", raw.optString("published_at", ""));
            JSONArray assets = new JSONArray();
            JSONArray ra = raw.optJSONArray("assets");
            if (ra != null) {
                for (int i = 0; i < ra.length(); i++) {
                    JSONObject a = ra.optJSONObject(i);
                    if (a == null) continue;
                    String n = a.optString("name", "");
                    String u = a.optString("browser_download_url", "");
                    if (u.isEmpty()) continue;
                    assets.put(classify(n, u, a.optLong("size", 0)));
                }
            }
            JSONArray rf = raw.optJSONArray("files");
            if (rf != null) {
                for (int i = 0; i < rf.length(); i++) {
                    JSONObject a = rf.optJSONObject(i);
                    if (a != null && !a.optString("url", "").isEmpty()) assets.put(a);
                }
            }
            res.put("assets", assets);
            res.put("hasUpdate", newer(ver, current));
            res.put("ok", true);
            cache = res;
            cacheAt = now;
            return res;
        } catch (Exception e) {
            try {
                res.put("ok", false);
                res.put("error", "无法连接更新服务");
            } catch (Exception ignored) {}
            return res;
        }
    }

    private static String extractVersion(String s) {
        if (s == null) return "";
        s = s.trim();
        java.util.regex.Matcher m = java.util.regex.Pattern.compile("\\d+(?:\\.\\d+){1,3}").matcher(s);
        if (m.find()) return m.group();
        return s.replaceFirst("^[vV]+", "");
    }

    private static int[] parts(String v) {
        v = v == null ? "" : v.trim().replaceFirst("^[vV]+", "");
        String[] segs = v.split("\\.");
        int[] out = new int[segs.length];
        for (int i = 0; i < segs.length; i++) {
            String d = segs[i].replaceAll("[^0-9]", "");
            try { out[i] = d.isEmpty() ? 0 : Integer.parseInt(d); } catch (Exception e) { out[i] = 0; }
        }
        return out;
    }

    private static boolean newer(String latest, String current) {
        int[] a = parts(latest), b = parts(current);
        int n = Math.max(a.length, b.length);
        for (int i = 0; i < n; i++) {
            int x = i < a.length ? a[i] : 0;
            int y = i < b.length ? b[i] : 0;
            if (x != y) return x > y;
        }
        return false;
    }

    private static String platformOf(String name) {
        String n = name == null ? "" : name.toLowerCase(java.util.Locale.ROOT);
        if (n.endsWith(".exe")) return "windows";
        if (n.endsWith(".apk")) return "android";
        if (n.endsWith(".deb") || n.endsWith(".appimage") || n.contains("linux")) return "linux";
        return "other";
    }

    private static String labelOf(String name, String platform) {
        String n = name == null ? "" : name.toLowerCase(java.util.Locale.ROOT);
        if (n.contains("sha256") || n.contains("checksum")) return "SHA-256 校验文件";
        if ("windows".equals(platform)) return "Windows x64 安装包（单文件 EXE）";
        if ("android".equals(platform)) return "Android 安装包（APK）";
        if ("linux".equals(platform)) return n.endsWith(".deb") ? "Linux x64 安装包（DEB）" : "Linux x64 便携包（tar.gz）";
        return name;
    }

    private static JSONObject classify(String name, String url, long size) {
        JSONObject o = new JSONObject();
        try {
            String p = platformOf(name);
            o.put("name", name);
            o.put("url", url);
            o.put("size", size);
            o.put("platform", p);
            o.put("label", labelOf(name, p));
        } catch (Exception ignored) {}
        return o;
    }
}
