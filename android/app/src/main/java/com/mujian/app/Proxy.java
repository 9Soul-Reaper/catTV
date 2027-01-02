package com.mujian.app;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** Same-origin media/image relay for HLS rewriting, Referer/UA injection and disk poster cache. */
public class Proxy {
    private final File imgDir;
    private static final Pattern URI_ATTR = Pattern.compile("(?i)URI=\"([^\"]+)\"");

    public Proxy(File cacheDir) {
        imgDir = new File(cacheDir, "images");
        if (!imgDir.exists()) imgDir.mkdirs();
    }

    private static String validTarget(String raw) throws IOException {
        if (raw == null) throw new IOException("missing url");
        raw = raw.trim();
        if (!(raw.startsWith("http://") || raw.startsWith("https://"))) throw new IOException("only http/https urls are supported");
        URL u = new URL(raw);
        String host = u.getHost();
        if (host == null || host.isEmpty()) throw new IOException("bad host");
        if ("169.254.169.254".equals(host) || host.endsWith(".metadata.google.internal") || "metadata".equals(host)) throw new IOException("target host is not allowed");
        return raw;
    }

    private static String proxied(String target, String ref, String ua) {
        String q = "url=" + android.net.Uri.encode(target) + (ref != null && !ref.isEmpty() ? "&ref=" + android.net.Uri.encode(ref) : "") + (ua != null && !ua.isEmpty() ? "&ua=" + android.net.Uri.encode(ua) : "");
        return "/api/proxy?" + q;
    }

    public static String rewritePlaylist(String body, String baseUrl, String ref, String ua) {
        StringBuilder out = new StringBuilder(body.length() + 512);
        for (String raw : body.replace("\r\n", "\n").split("\n", -1)) {
            String line = raw.trim();
            if (line.isEmpty()) { out.append("\n"); continue; }
            if (line.startsWith("#")) {
                if (line.toUpperCase().contains("URI=")) {
                    Matcher m = URI_ATTR.matcher(line);
                    StringBuffer sb = new StringBuffer();
                    while (m.find()) {
                        String uri = m.group(1);
                        if (uri.startsWith("data:") || uri.startsWith("skd:") || uri.startsWith("mqtt:")) continue;
                        String abs = absUrl(baseUrl, uri);
                        if (abs.isEmpty()) continue;
                        m.appendReplacement(sb, Matcher.quoteReplacement("URI=\"" + proxied(abs, ref, ua) + "\""));
                    }
                    m.appendTail(sb);
                    line = sb.toString();
                }
                out.append(line).append("\n");
                continue;
            }
            String abs = absUrl(baseUrl, line);
            if (!abs.isEmpty()) out.append(proxied(abs, ref, ua)).append("\n");
        }
        return out.toString();
    }

    private static String absUrl(String base, String ref) {
        try {
            String u = new URL(new URL(base), ref.trim()).toString();
            return (u.startsWith("http://") || u.startsWith("https://")) ? u : "";
        } catch (Exception e) { return ""; }
    }

    private HttpURLConnection openUpstream(String method, String url, String ref, String ua, Exchange ex, int connectMs, int readMs) throws IOException {
        String current = url;
        for (int i = 0; i < 8; i++) {
            HttpURLConnection c = (HttpURLConnection) new URL(current).openConnection();
            c.setInstanceFollowRedirects(false);
            c.setConnectTimeout(connectMs);
            c.setReadTimeout(readMs);
            c.setRequestMethod(method);
            c.setRequestProperty("User-Agent", ua == null || ua.isEmpty() ? Net.DESKTOP_UA : ua);
            if (ref != null && !ref.isEmpty()) c.setRequestProperty("Referer", ref);
            c.setRequestProperty("Accept", "*/*");
            c.setRequestProperty("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.6");
            c.setRequestProperty("Accept-Encoding", "identity");
            for (String h : new String[]{"Range", "If-Range", "If-None-Match", "If-Modified-Since"}) {
                String v = ex.header(h);
                if (!v.isEmpty()) c.setRequestProperty(h, v);
            }
            int code = c.getResponseCode();
            if ((code == 301 || code == 302 || code == 303 || code == 307 || code == 308) && i < 7) {
                String loc = c.getHeaderField("Location");
                if (loc == null || loc.isEmpty()) return c;
                current = new URL(new URL(current), loc).toString();
                c.disconnect();
                continue;
            }
            return c;
        }
        throw new IOException("too many redirects");
    }

    private static boolean isPlaylistUrl(String raw, URL u) {
        String low = u.getPath() == null ? "" : u.getPath().toLowerCase();
        String rawLow = raw.toLowerCase();
        return low.endsWith(".m3u8") || low.endsWith(".m3u") || rawLow.contains(".m3u8?") || rawLow.endsWith(".m3u8");
    }

    public void handleStream(Exchange ex) {
        if (!"GET".equals(ex.method) && !"HEAD".equals(ex.method)) { ex.sendErr(405, "method not allowed"); return; }
        String rawUrl = ex.q("url");
        try {
            rawUrl = validTarget(rawUrl);
        } catch (Exception e) { ex.sendErr(400, "bad target: " + e.getMessage()); return; }
        String ref = ex.q("ref");
        String ua = ex.q("ua");
        HttpURLConnection c = null;
        try {
            c = openUpstream(ex.method, rawUrl, ref, ua, ex, 9000, 18000);
            int code = c.getResponseCode();
            String finalUrl = c.getURL().toString();
            String ct = c.getContentType() == null ? "" : c.getContentType().toLowerCase();
            URL fu = new URL(finalUrl);
            boolean playlist = !"HEAD".equals(ex.method) && (isPlaylistUrl(rawUrl, fu) || ct.contains("mpegurl") || ct.contains("application/vnd.apple"));
            if (code >= 400) {
                InputStream es = c.getErrorStream();
                byte[] errBody = new byte[0];
                if (es != null) { ByteArrayOutputStream b = new ByteArrayOutputStream(); byte[] buf = new byte[2048]; int n; while ((n = es.read(buf)) > 0 && b.size() < 4096) b.write(buf, 0, n); errBody = b.toByteArray(); }
                ex.sendBytes(code, "text/plain; charset=utf-8", errBody, null);
                return;
            }
            if (playlist) {
                Net.Resp nr = new Net.Resp();
                nr.code = code; nr.conn = c; nr.finalUrl = finalUrl;
                byte[] body = Net.readAll(nr, 8 << 20);
                String text = new String(body, java.nio.charset.StandardCharsets.UTF_8);
                String rewritten = rewritePlaylist(text, finalUrl, ref, ua);
                Map<String, String> extra = new LinkedHashMap<>();
                extra.put("Cache-Control", "no-store");
                ex.sendBytes(200, "application/vnd.apple.mpegurl", rewritten.getBytes(java.nio.charset.StandardCharsets.UTF_8), extra);
                return;
            }
            // Peek prefix to catch extension-less HLS manifests.
            InputStream in = c.getInputStream();
            byte[] buf = new byte[32768];
            int first = in.read(buf);
            if (first > 0) {
                String head = new String(buf, 0, Math.min(first, 16), java.nio.charset.StandardCharsets.UTF_8).trim();
                if (head.startsWith("#EXTM3U")) {
                    ByteArrayOutputStream bos = new ByteArrayOutputStream();
                    bos.write(buf, 0, first);
                    byte[] more = new byte[16384]; int n;
                    while ((n = in.read(more)) > 0) { bos.write(more, 0, n); if (bos.size() > (8 << 20)) break; }
                    String rewritten = rewritePlaylist(bos.toString("UTF-8"), finalUrl, ref, ua);
                    Map<String, String> extra = new LinkedHashMap<>(); extra.put("Cache-Control", "no-store");
                    ex.sendBytes(200, "application/vnd.apple.mpegurl", rewritten.getBytes(java.nio.charset.StandardCharsets.UTF_8), extra);
                    return;
                }
            }
            Map<String, String> extra = new LinkedHashMap<>();
            String upstreamCt = c.getContentType();
            String len = c.getHeaderField("Content-Length");
            String range = c.getHeaderField("Content-Range");
            String acceptRanges = c.getHeaderField("Accept-Ranges");
            extra.put("Cache-Control", "no-store");
            if (range != null) extra.put("Content-Range", range);
            if (acceptRanges != null) extra.put("Accept-Ranges", acceptRanges);
            long contentLength = -1;
            if (len != null) { try { contentLength = Long.parseLong(len.trim()); } catch (Exception ignored) {} }
            if (first > 0 && contentLength > 0) {
                // The peek may already have consumed bytes; account for them only when we know length.
                // We already read the first chunk, so stream without trusting Content-Length if it mismatches.
            }
            java.io.OutputStream out = ex.beginStream(code, upstreamCt == null ? "application/octet-stream" : upstreamCt, contentLength, extra);
            if (!ex.head) {
                if (first > 0) { out.write(buf, 0, first); out.flush(); }
                byte[] more = new byte[65536]; int n;
                while ((n = in.read(more)) > 0) { out.write(more, 0, n); }
                out.flush();
            }
            if (ex.head && len == null) { /* header already sent */ }
            try { in.close(); } catch (Exception ignored) {}
        } catch (Exception e) {
            if (!ex.streamed) ex.sendErr(502, "upstream error: " + e.getMessage());
        } finally { if (c != null) try { c.disconnect(); } catch (Exception ignored) {} }
    }

    public void handleImage(Exchange ex) {
        serveImageUrl(ex, ex.q("url"), ex.q("ref"));
    }

    /** Fetch a validated http(s) image through the local cache and relay it. */
    public void serveImageUrl(Exchange ex, String rawUrl, String ref) {
        try {
            rawUrl = validTarget(rawUrl);
            File cache = new File(imgDir, Net.sha1Hex(rawUrl) + ".img");
            byte[] data = null;
            if (cache.exists() && cache.length() > 0) {
                data = java.nio.file.Files.readAllBytes(cache.toPath());
            }
            if (data == null) {
                Map<String, String> h = new LinkedHashMap<>();
                h.put("User-Agent", Net.DESKTOP_UA);
                h.put("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8");
                if (ref != null && !ref.isEmpty()) h.put("Referer", ref);
                Net.Resp r = Net.open("GET", rawUrl, h, null, 5000, 12000, 6);
                data = Net.readAll(r, 8 << 20);
                if (r.code < 200 || r.code >= 300 || data.length == 0) throw new IOException("image HTTP " + r.code);
                if (data.length > 6 << 20) throw new IOException("image too large");
                try { File tmp = new File(cache.getAbsolutePath() + ".tmp"); FileOutputStream fo = new FileOutputStream(tmp); fo.write(data); fo.close(); tmp.renameTo(cache); } catch (Exception ignored) {}
            }
            String ct = "image/jpeg";
            if (data.length >= 4 && data[0] == (byte) 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G') ct = "image/png";
            else if (data.length >= 3 && data[0] == 'G' && data[1] == 'I' && data[2] == 'F') ct = "image/gif";
            else if (data.length >= 12 && data[8] == 'W' && data[9] == 'E' && data[10] == 'B' && data[11] == 'P') ct = "image/webp";
            else {
                String head = new String(data, 0, Math.min(data.length, 300), java.nio.charset.StandardCharsets.UTF_8).trim();
                if (head.startsWith("<svg") || head.startsWith("<?xml") || head.contains("<svg")) ct = "image/svg+xml";
            }
            Map<String, String> extra = new LinkedHashMap<>();
            extra.put("Cache-Control", "public, max-age=604800, immutable");
            ex.sendBytes(200, ct, data, extra);
        } catch (Exception e) {
            ex.sendBytes(502, "text/plain; charset=utf-8", ("image fetch failed: " + e.getMessage()).getBytes(java.nio.charset.StandardCharsets.UTF_8), null);
        }
    }
}
