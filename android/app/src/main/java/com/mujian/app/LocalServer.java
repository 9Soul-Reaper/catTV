package com.mujian.app;

import android.content.res.AssetManager;

import java.io.BufferedInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.util.LinkedHashMap;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/** Tiny loopback HTTP/1.1 server: serves embedded web UI and authenticates API calls. */
public class LocalServer {
    public interface Handler { void handle(Exchange ex) throws Exception; }

    private final ServerSocket server;
    private final ExecutorService pool = Executors.newCachedThreadPool();
    private final AssetManager assets;
    private final String token;
    private volatile Handler handler;
    private volatile boolean running;

    public LocalServer(AssetManager assets, String token, Handler handler) throws IOException {
        this.assets = assets;
        this.token = token;
        this.handler = handler;
        this.server = new ServerSocket(0, 80, InetAddress.getByName("127.0.0.1"));
    }

    public void setHandler(Handler h) { this.handler = h; }

    public int port() { return server.getLocalPort(); }

    public void start() {
        running = true;
        Thread t = new Thread(() -> {
            while (running) {
                try {
                    final Socket s = server.accept();
                    pool.submit(() -> serve(s));
                } catch (IOException e) {
                    if (!running) break;
                }
            }
        }, "mujian-http-accept");
        t.setDaemon(true);
        t.start();
    }

    public void stop() {
        running = false;
        try { server.close(); } catch (Exception ignored) {}
        pool.shutdownNow();
    }

    private static String readLine(InputStream in) throws IOException {
        ByteArrayOutputStream b = new ByteArrayOutputStream();
        int c;
        while ((c = in.read()) >= 0) {
            if (c == '\n') break;
            if (c != '\r') b.write(c);
            if (b.size() > 32768) break;
        }
        if (c < 0 && b.size() == 0) return null;
        return b.toString("ISO-8859-1");
    }

    private static void parseQuery(String q, Map<String, String> out) {
        if (q == null || q.isEmpty()) return;
        for (String part : q.split("&")) {
            if (part.isEmpty()) continue;
            int eq = part.indexOf('=');
            String k = eq >= 0 ? part.substring(0, eq) : part;
            String v = eq >= 0 ? part.substring(eq + 1) : "";
            try { out.put(URLDecoder.decode(k, "UTF-8"), URLDecoder.decode(v, "UTF-8")); }
            catch (Exception e) { out.put(k, v); }
        }
    }

    private boolean validToken(String t) {
        if (t == null || t.isEmpty()) return false;
        return constantTimeEquals(t, token);
    }

    private static boolean constantTimeEquals(String a, String b) {
        if (a.length() != b.length()) return false;
        int r = 0;
        for (int i = 0; i < a.length(); i++) r |= a.charAt(i) ^ b.charAt(i);
        return r == 0;
    }

    private boolean authorized(Exchange ex) {
        if (validToken(ex.header("x-mujian-token"))) return true;
        if (validToken(ex.q("token")) || validToken(ex.q("t"))) return true;
        String cookie = ex.header("cookie");
        if (!cookie.isEmpty()) {
            for (String part : cookie.split(";")) {
                String p = part.trim();
                if (p.startsWith("mj_session=")) return validToken(p.substring("mj_session=".length()));
            }
        }
        return false;
    }

    private void serve(Socket sock) {
        OutputStream out = null;
        try {
            sock.setSoTimeout(20000);
            sock.setTcpNoDelay(true);
            BufferedInputStream in = new BufferedInputStream(sock.getInputStream(), 16384);
            out = sock.getOutputStream();
            String reqLine = readLine(in);
            if (reqLine == null) return;
            String[] parts = reqLine.split(" ");
            if (parts.length < 2) return;
            Exchange ex = new Exchange();
            ex.socket = sock; ex.rawOut = out; ex.method = parts[0].toUpperCase(Locale.ROOT); ex.rawTarget = parts[1];
            ex.head = "HEAD".equals(ex.method);
            String target = parts[1];
            try { target = new java.net.URI(target).getRawPath() == null ? "/" : new java.net.URI(target).getRawPath(); } catch (Exception ignored) {}
            int qi = target.indexOf('?');
            // Query is parsed from rawTarget to preserve percent-encoding.
            int rq = ex.rawTarget.indexOf('?');
            String rawPath = rq >= 0 ? ex.rawTarget.substring(0, rq) : ex.rawTarget;
            try { ex.path = URLDecoder.decode(rawPath, "UTF-8"); } catch (Exception e) { ex.path = rawPath; }
            if (ex.path.isEmpty()) ex.path = "/";
            if (rq >= 0) parseQuery(ex.rawTarget.substring(rq + 1), ex.query);

            String line;
            int contentLength = 0;
            while ((line = readLine(in)) != null && !line.isEmpty()) {
                int ci = line.indexOf(':');
                if (ci > 0) {
                    String k = line.substring(0, ci).trim().toLowerCase(Locale.ROOT);
                    String v = line.substring(ci + 1).trim();
                    ex.headers.put(k, v);
                    if ("content-length".equals(k)) { try { contentLength = Integer.parseInt(v); } catch (Exception ignored) {} }
                }
            }
            if (contentLength > 0) {
                if (contentLength > (16 << 20)) { ex.sendErr(413, "payload too large"); return; }
                byte[] body = new byte[contentLength];
                int off = 0;
                while (off < contentLength) {
                    int n = in.read(body, off, contentLength - off);
                    if (n < 0) break;
                    off += n;
                }
                ex.body = body;
            }

            String path = ex.path;
            if ("/".equals(path) || "/index.html".equals(path)) {
                Map<String, String> extra = new LinkedHashMap<>();
                if (validToken(ex.q("token"))) {
                    extra.put("Set-Cookie", "mj_session=" + token + "; Path=/; HttpOnly; SameSite=Strict; Max-Age=604800");
                } else if (!authorized(ex)) {
                    ex.sendText(403, "Mujian local session required");
                    return;
                }
                byte[] html = readAsset("web/index.html");
                if (html == null) { ex.sendText(500, "UI assets missing"); return; }
                extra.put("Cache-Control", "no-cache");
                extra.put("X-Content-Type-Options", "nosniff");
                ex.sendBytes(200, "text/html; charset=utf-8", html, extra);
                return;
            }
            if (!authorized(ex)) {
                if (path.startsWith("/api/")) ex.sendErr(401, "unauthorized local session"); else ex.sendText(403, "forbidden");
                return;
            }
            if ("/favicon.ico".equals(path) || "/favicon.svg".equals(path)) {
                serveAsset(ex, "web/assets/img/icon.svg", "image/svg+xml; charset=utf-8", "public, max-age=86400");
                return;
            }
            if (path.startsWith("/assets/")) {
                if (path.contains("..")) { ex.sendText(404, "not found"); return; }
                String rel = path.substring(1);
                String ct = mime(rel);
                // No stale UI cache: bundle assets are unhashed, so an updated
                // APK must not keep serving the previous build's js/css.
                String cache = "no-cache";
                serveAsset(ex, "web/" + rel, ct, cache);
                return;
            }
            if (path.startsWith("/api/")) {
                handler.handle(ex);
                return;
            }
            ex.sendText(404, "not found");
        } catch (Exception e) {
            try { if (out != null) { Exchange ex = new Exchange(); ex.rawOut = out; ex.sendErr(500, e.getMessage() == null ? "server error" : e.getMessage()); } } catch (Exception ignored) {}
        } finally {
            try { sock.close(); } catch (Exception ignored) {}
        }
    }

    private static String mime(String path) {
        String p = path.toLowerCase(Locale.ROOT);
        if (p.endsWith(".html")) return "text/html; charset=utf-8";
        if (p.endsWith(".css")) return "text/css; charset=utf-8";
        if (p.endsWith(".js") || p.endsWith(".mjs")) return "application/javascript; charset=utf-8";
        if (p.endsWith(".svg")) return "image/svg+xml; charset=utf-8";
        if (p.endsWith(".png")) return "image/png";
        if (p.endsWith(".jpg") || p.endsWith(".jpeg")) return "image/jpeg";
        if (p.endsWith(".webp")) return "image/webp";
        if (p.endsWith(".mp4")) return "video/mp4";
        if (p.endsWith(".json")) return "application/json; charset=utf-8";
        if (p.endsWith(".woff2")) return "font/woff2";
        return "application/octet-stream";
    }

    public void serveAsset(Exchange ex, String assetPath, String contentType, String cacheControl) {
        try {
            byte[] data = readAsset(assetPath);
            if (data == null) { ex.sendBytes(404, "text/plain; charset=utf-8", "not found".getBytes(StandardCharsets.UTF_8), null); return; }
            Map<String, String> extra = new LinkedHashMap<>();
            if (cacheControl != null) extra.put("Cache-Control", cacheControl);
            extra.put("X-Content-Type-Options", "nosniff");
            ex.sendBytes(200, contentType, data, extra);
        } catch (Exception e) { ex.sendBytes(404, "text/plain; charset=utf-8", "not found".getBytes(StandardCharsets.UTF_8), null); }
    }

    public byte[] readAsset(String assetPath) {
        try (InputStream is = assets.open(assetPath)) {
            ByteArrayOutputStream bos = new ByteArrayOutputStream();
            byte[] buf = new byte[16384]; int n;
            while ((n = is.read(buf)) > 0) bos.write(buf, 0, n);
            return bos.toByteArray();
        } catch (Exception e) { return null; }
    }
}
