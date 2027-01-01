package com.mujian.app;

import android.net.Uri;

import org.json.JSONObject;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.IDN;
import java.net.URI;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.zip.GZIPInputStream;
import java.util.zip.Inflater;
import java.util.zip.InflaterInputStream;

/** Minimal HTTP client with manual redirects, gzip/deflate handling and streaming. */
public final class Net {
    private Net() {}

    public static final String UA = "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36";
    public static final String DESKTOP_UA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36";

    public static class Resp {
        public int code;
        public HttpURLConnection conn;
        public String finalUrl;
    }

    public static Resp open(String method, String url, Map<String, String> headers, byte[] body, int connectMs, int readMs, int maxRedirects) throws IOException {
        String current = url;
        String m = method;
        byte[] payload = body;
        for (int i = 0; i <= maxRedirects; i++) {
            HttpURLConnection c = (HttpURLConnection) new URL(current).openConnection();
            c.setInstanceFollowRedirects(false);
            c.setConnectTimeout(connectMs);
            c.setReadTimeout(readMs);
            c.setRequestMethod(m);
            if (headers != null) {
                for (Map.Entry<String, String> e : headers.entrySet()) {
                    if (e.getKey() != null && e.getValue() != null) c.setRequestProperty(e.getKey(), e.getValue());
                }
            }
            if (payload != null && !"GET".equals(m) && !"HEAD".equals(m)) {
                c.setDoOutput(true);
                c.setFixedLengthStreamingMode(payload.length);
                OutputStream os = c.getOutputStream();
                os.write(payload);
                os.close();
            }
            int code = c.getResponseCode();
            if ((code == 301 || code == 302 || code == 303 || code == 307 || code == 308) && i < maxRedirects) {
                String loc = c.getHeaderField("Location");
                if (loc == null || loc.isEmpty()) {
                    Resp r = new Resp(); r.code = code; r.conn = c; r.finalUrl = current; return r;
                }
                String next = new URL(new URL(current), loc).toString();
                c.disconnect();
                current = next;
                if (code == 303 || ((code == 301 || code == 302) && !"HEAD".equals(m) && !"GET".equals(m))) {
                    m = "GET"; payload = null;
                }
                continue;
            }
            Resp r = new Resp();
            r.code = code; r.conn = c; r.finalUrl = current;
            return r;
        }
        throw new IOException("too many redirects");
    }

    public static byte[] readAll(Resp r, int maxBytes) throws IOException {
        String encoding = r.conn.getHeaderField("Content-Encoding");
        InputStream is;
        if (r.code >= 400) is = r.conn.getErrorStream(); else is = r.conn.getInputStream();
        if (is == null) return new byte[0];
        ByteArrayOutputStream bos = new ByteArrayOutputStream();
        byte[] buf = new byte[16384];
        int n, total = 0;
        try {
            while ((n = is.read(buf)) > 0) {
                total += n;
                if (total > maxBytes) throw new IOException("response exceeds limit");
                bos.write(buf, 0, n);
            }
        } finally { try { is.close(); } catch (Exception ignored) {} try { r.conn.disconnect(); } catch (Exception ignored) {} }
        byte[] raw = bos.toByteArray();
        String enc = encoding;
        if (enc != null && !enc.isEmpty() && !"identity".equalsIgnoreCase(enc.trim())) {
            byte[] decoded = decode(raw, enc);
            if (decoded != null) return decoded;
        }
        return raw;
    }

    public static byte[] decode(byte[] raw, String enc) {
        if (raw == null || raw.length == 0) return raw;
        String e = enc == null ? "" : enc.toLowerCase();
        try {
            if (e.contains("gzip")) {
                GZIPInputStream gz = new GZIPInputStream(new ByteArrayInputStream(raw));
                ByteArrayOutputStream bos = new ByteArrayOutputStream();
                byte[] buf = new byte[16384]; int n;
                while ((n = gz.read(buf)) > 0) bos.write(buf, 0, n);
                gz.close();
                return bos.toByteArray();
            }
            if (e.contains("deflate")) {
                // Try zlib wrapper first, then raw deflate (what comment.bilibili.com uses).
                try {
                    InflaterInputStream z = new InflaterInputStream(new ByteArrayInputStream(raw));
                    ByteArrayOutputStream bos = new ByteArrayOutputStream();
                    byte[] buf = new byte[16384]; int n;
                    while ((n = z.read(buf)) > 0) bos.write(buf, 0, n);
                    z.close();
                    return bos.toByteArray();
                } catch (Exception ignored) {}
                Inflater inf = new Inflater(true);
                inf.setInput(raw);
                ByteArrayOutputStream bos = new ByteArrayOutputStream();
                byte[] buf = new byte[16384];
                try {
                    while (!inf.finished()) {
                        int n = inf.inflate(buf);
                        if (n <= 0) { if (inf.needsInput() || inf.needsDictionary()) break; }
                        bos.write(buf, 0, n);
                    }
                } finally { inf.end(); }
                return bos.toByteArray();
            }
        } catch (Exception ignored) {}
        return null;
    }

    public static byte[] getBytes(String url, Map<String, String> headers, int connectMs, int readMs, int maxBytes) throws IOException {
        Resp r = open("GET", url, headers, null, connectMs, readMs, 6);
        if (r.code < 200 || r.code >= 300) {
            try { readAll(r, 2048); } catch (Exception ignored) {}
            throw new IOException("HTTP " + r.code);
        }
        return readAll(r, maxBytes);
    }

    public static String getText(String url, Map<String, String> headers, int connectMs, int readMs, int maxBytes) throws IOException {
        return new String(getBytes(url, headers, connectMs, readMs, maxBytes), StandardCharsets.UTF_8);
    }

    public static Map<String, String> headers(String... kv) {
        Map<String, String> h = new LinkedHashMap<>();
        for (int i = 0; i + 1 < kv.length; i += 2) if (kv[i] != null && kv[i + 1] != null) h.put(kv[i], kv[i + 1]);
        return h;
    }

    public static Map<String, String> defaultHeaders(Map<String, String> custom) {
        Map<String, String> h = new LinkedHashMap<>();
        h.put("User-Agent", DESKTOP_UA);
        h.put("Accept", "application/json,text/plain,*/*");
        h.put("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.6");
        if (custom != null) for (Map.Entry<String, String> e : custom.entrySet()) if (e.getKey() != null && !e.getKey().trim().isEmpty() && e.getValue() != null) h.put(e.getKey(), e.getValue());
        return h;
    }

    public static String buildURL(String api, Map<String, String> params) {
        if (api == null) return "";
        try {
            Uri u = Uri.parse(api.trim());
            Map<String, String> merged = new LinkedHashMap<>();
            for (String name : u.getQueryParameterNames()) merged.put(name, u.getQueryParameter(name));
            if (params != null) merged.putAll(params);
            StringBuilder sb = new StringBuilder();
            sb.append(u.getScheme()).append("://").append(u.getEncodedAuthority()).append(u.getEncodedPath() == null ? "" : u.getEncodedPath());
            if (!merged.isEmpty()) {
                sb.append('?');
                boolean first = true;
                for (Map.Entry<String, String> e : merged.entrySet()) {
                    if (!first) sb.append('&');
                    first = false;
                    sb.append(Uri.encode(e.getKey())).append('=').append(Uri.encode(e.getValue() == null ? "" : e.getValue()));
                }
            }
            return sb.toString();
        } catch (Exception e) { return api; }
    }

    public static String normalizeApi(String raw) {
        if (raw == null) return "";
        String s = raw.trim();
        if (s.isEmpty()) return "";
        if (!s.contains("://")) s = "https://" + s;
        try {
            URI uri = new URI(s);
            String scheme = uri.getScheme();
            String authority = uri.getRawAuthority();
            if (scheme == null || authority == null) return s;
            String user = uri.getRawUserInfo();
            String host = uri.getHost();
            int port = uri.getPort();
            if (host == null) {
                String a = authority;
                int at = a.lastIndexOf('@');
                if (at >= 0) { user = a.substring(0, at); a = a.substring(at + 1); }
                int colon = a.lastIndexOf(':');
                if (colon > 0 && !a.endsWith("]")) { try { port = Integer.parseInt(a.substring(colon + 1)); } catch (Exception ignored) {} host = a.substring(0, colon); }
                else host = a;
            }
            try { host = IDN.toASCII(host); } catch (Exception ignored) {}
            String path = uri.getRawPath() == null ? "" : uri.getRawPath();
            String query = uri.getRawQuery();
            StringBuilder sb = new StringBuilder();
            sb.append(scheme).append("://");
            if (user != null && !user.isEmpty()) sb.append(user).append('@');
            sb.append(host);
            if (port > 0) sb.append(':').append(port);
            sb.append(path);
            if (query != null && !query.isEmpty()) sb.append('?').append(query);
            return sb.toString();
        } catch (Exception e) { return s; }
    }

    public static String resolve(String base, String ref) {
        if (ref == null) return "";
        String r = ref.trim();
        if (r.isEmpty()) return "";
        if (r.startsWith("//")) {
            try { return new URI(base).getScheme() + ":" + r; } catch (Exception e) { return "https:" + r; }
        }
        try {
            URL u = new URL(new URL(base), r);
            return u.toString();
        } catch (Exception e) { return r; }
    }

    public static byte[] postJson(String url, JSONObject body, Map<String, String> headers, int connectMs, int readMs) throws IOException {
        Map<String, String> h = defaultHeaders(headers);
        h.put("Content-Type", "application/json");
        Resp r = open("POST", url, h, body.toString().getBytes(StandardCharsets.UTF_8), connectMs, readMs, 3);
        byte[] data = readAll(r, 4 << 20);
        if (r.code < 200 || r.code >= 300) throw new IOException("HTTP " + r.code + " " + new String(data, StandardCharsets.UTF_8));
        return data;
    }

    public static String sha1Hex(String s) {
        try {
            java.security.MessageDigest md = java.security.MessageDigest.getInstance("SHA-1");
            byte[] d = md.digest(s.getBytes(StandardCharsets.UTF_8));
            StringBuilder sb = new StringBuilder();
            for (byte b : d) sb.append(String.format("%02x", b));
            return sb.toString();
        } catch (Exception e) { return Integer.toHexString(s.hashCode()); }
    }

    public static String safeName(String s) {
        if (s == null) return "";
        return s.trim();
    }
}
