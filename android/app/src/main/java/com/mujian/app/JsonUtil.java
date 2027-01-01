package com.mujian.app;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.Iterator;

/** Small JSON helpers with Go-backend-compatible semantics. */
public final class JsonUtil {
    private JsonUtil() {}

    public static String str(JSONObject o, String key) {
        if (o == null || !o.has(key) || o.isNull(key)) return "";
        Object v = o.opt(key);
        if (v == null || v == JSONObject.NULL) return "";
        if (v instanceof Number) {
            double d = ((Number) v).doubleValue();
            if (d == Math.rint(d) && Math.abs(d) < 1e15) return String.valueOf((long) d);
            return String.valueOf(d);
        }
        if (v instanceof JSONArray) {
            JSONArray a = (JSONArray) v;
            StringBuilder sb = new StringBuilder();
            for (int i = 0; i < a.length(); i++) {
                String s = String.valueOf(a.opt(i));
                if (!s.isEmpty() && !"null".equals(s)) {
                    if (sb.length() > 0) sb.append(" / ");
                    sb.append(s);
                }
            }
            return sb.toString().trim();
        }
        return String.valueOf(v).trim();
    }

    public static String str(JSONObject o, String... keys) {
        for (String k : keys) {
            String v = str(o, k);
            if (!v.isEmpty() && !"null".equals(v)) return v;
        }
        return "";
    }

    public static int i(JSONObject o, String key, int def) {
        if (o == null || !o.has(key) || o.isNull(key)) return def;
        Object v = o.opt(key);
        if (v instanceof Number) return ((Number) v).intValue();
        try { return Integer.parseInt(String.valueOf(v).trim()); } catch (Exception e) { return def; }
    }

    public static long l(JSONObject o, String key, long def) {
        if (o == null || !o.has(key) || o.isNull(key)) return def;
        Object v = o.opt(key);
        if (v instanceof Number) return ((Number) v).longValue();
        try { return Long.parseLong(String.valueOf(v).trim()); } catch (Exception e) { return def; }
    }

    public static double d(JSONObject o, String key, double def) {
        if (o == null || !o.has(key) || o.isNull(key)) return def;
        Object v = o.opt(key);
        if (v instanceof Number) return ((Number) v).doubleValue();
        try { return Double.parseDouble(String.valueOf(v).trim()); } catch (Exception e) { return def; }
    }

    public static boolean b(JSONObject o, String key, boolean def) {
        if (o == null || !o.has(key) || o.isNull(key)) return def;
        Object v = o.opt(key);
        if (v instanceof Boolean) return (Boolean) v;
        String s = String.valueOf(v).trim();
        if ("1".equals(s) || "true".equalsIgnoreCase(s)) return true;
        if ("0".equals(s) || "false".equalsIgnoreCase(s)) return false;
        return def;
    }

    public static JSONObject obj(JSONObject o, String key) {
        if (o == null) return null;
        Object v = o.opt(key);
        return v instanceof JSONObject ? (JSONObject) v : null;
    }

    public static JSONArray arr(JSONObject o, String key) {
        if (o == null) return null;
        Object v = o.opt(key);
        return v instanceof JSONArray ? (JSONArray) v : null;
    }

    public static JSONObject parseObj(String s, JSONObject def) {
        if (s == null || s.trim().isEmpty()) return def;
        try { return new JSONObject(s); } catch (Exception e) { return def; }
    }

    public static JSONArray parseArr(String s) {
        if (s == null || s.trim().isEmpty()) return new JSONArray();
        try { return new JSONArray(s); } catch (Exception e) { return new JSONArray(); }
    }

    public static JSONObject copy(JSONObject src) {
        if (src == null) return new JSONObject();
        try { return new JSONObject(src.toString()); } catch (Exception e) { return new JSONObject(); }
    }

    public static JSONArray copy(JSONArray src) {
        if (src == null) return new JSONArray();
        try { return new JSONArray(src.toString()); } catch (Exception e) { return new JSONArray(); }
    }

    /** Recursive merge of patch into target; arrays and scalars replace. */
    public static JSONObject deepMerge(JSONObject target, JSONObject patch) {
        JSONObject out = copy(target);
        if (patch == null) return out;
        Iterator<String> it = patch.keys();
        while (it.hasNext()) {
            String k = it.next();
            Object pv = patch.opt(k);
            Object tv = out.opt(k);
            if (pv instanceof JSONObject && tv instanceof JSONObject && !(k.equals("blockWords"))) {
                try { out.put(k, deepMerge((JSONObject) tv, (JSONObject) pv)); } catch (Exception ignored) {}
            } else {
                try { out.put(k, pv); } catch (Exception ignored) {}
            }
        }
        return out;
    }

    public static String trimRunes(String s, int max) {
        if (s == null) return "";
        if (s.codePointCount(0, s.length()) <= max) return s;
        int end = s.offsetByCodePoints(0, max);
        return s.substring(0, end) + "…";
    }

    public static String collapse(String s) {
        if (s == null) return "";
        return s.replace('\u3000', ' ').replaceAll("\\s+", " ").trim();
    }

    public static String stripTags(String s) {
        if (s == null) return "";
        return android.text.Html.fromHtml(s.replaceAll("(?s)<[^>]+>", ""), android.text.Html.FROM_HTML_MODE_LEGACY).toString().trim();
    }

    public static String origin(String raw) {
        try {
            java.net.URI u = java.net.URI.create(raw);
            if (u.getScheme() == null || u.getHost() == null) return "";
            String scheme = u.getScheme();
            String host = u.getHost();
            int port = u.getPort();
            return scheme + "://" + host + (port > 0 ? ":" + port : "");
        } catch (Exception e) { return ""; }
    }
}
