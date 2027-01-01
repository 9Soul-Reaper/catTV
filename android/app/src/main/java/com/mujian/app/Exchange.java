package com.mujian.app;

import org.json.JSONObject;

import java.io.IOException;
import java.io.OutputStream;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.util.LinkedHashMap;
import java.util.Map;

/** One parsed HTTP request/response on the loopback server. */
public class Exchange {
    public Socket socket;
    public String method = "GET";
    public String rawTarget = "/";
    public String path = "/";
    public Map<String, String> query = new LinkedHashMap<>();
    public Map<String, String> headers = new LinkedHashMap<>();
    public byte[] body = new byte[0];
    public OutputStream rawOut;
    public boolean head;
    public boolean streamed;

    public String q(String k) { String v = query.get(k); return v == null ? "" : v; }
    public String header(String k) { String v = headers.get(k.toLowerCase()); return v == null ? "" : v; }

    private static String reason(int code) {
        switch (code) {
            case 200: return "OK";
            case 204: return "No Content";
            case 206: return "Partial Content";
            case 301: return "Moved Permanently";
            case 302: return "Found";
            case 304: return "Not Modified";
            case 400: return "Bad Request";
            case 401: return "Unauthorized";
            case 403: return "Forbidden";
            case 404: return "Not Found";
            case 405: return "Method Not Allowed";
            case 416: return "Range Not Satisfiable";
            case 500: return "Internal Server Error";
            case 502: return "Bad Gateway";
            case 503: return "Service Unavailable";
            default: return "OK";
        }
    }

    private void writeHead(int code, String contentType, long contentLength, Map<String, String> extra) throws IOException {
        StringBuilder sb = new StringBuilder();
        sb.append("HTTP/1.1 ").append(code).append(' ').append(reason(code)).append("\r\n");
        sb.append("Connection: close\r\n");
        if (contentType != null) sb.append("Content-Type: ").append(contentType).append("\r\n");
        if (contentLength >= 0) sb.append("Content-Length: ").append(contentLength).append("\r\n");
        if (extra != null) {
            for (Map.Entry<String, String> e : extra.entrySet()) {
                if (e.getKey() != null && e.getValue() != null && !e.getKey().equalsIgnoreCase("Connection") && !e.getKey().equalsIgnoreCase("Content-Type") && !e.getKey().equalsIgnoreCase("Content-Length")) {
                    sb.append(e.getKey()).append(": ").append(e.getValue()).append("\r\n");
                }
            }
        }
        sb.append("\r\n");
        rawOut.write(sb.toString().getBytes(StandardCharsets.ISO_8859_1));
    }

    public synchronized void sendBytes(int code, String contentType, byte[] data, Map<String, String> extra) {
        try {
            writeHead(code, contentType, data == null ? 0 : data.length, extra);
            if (!head && data != null && data.length > 0) rawOut.write(data);
            rawOut.flush();
        } catch (IOException ignored) {}
    }

    public void sendJson(int code, JSONObject obj) {
        sendBytes(code, "application/json; charset=utf-8", obj.toString().getBytes(StandardCharsets.UTF_8), null);
    }

    public void sendErr(int code, String message) {
        try { JSONObject o = new JSONObject(); o.put("ok", false); o.put("error", message == null ? "error" : message); sendJson(code, o); }
        catch (Exception ignored) {}
    }

    public void sendText(int code, String text) {
        sendBytes(code, "text/plain; charset=utf-8", (text == null ? "" : text).getBytes(StandardCharsets.UTF_8), null);
    }

    /** Writes headers for a streaming body and hands back the raw output stream. */
    public synchronized OutputStream beginStream(int code, String contentType, long contentLength, Map<String, String> extra) throws IOException {
        writeHead(code, contentType, contentLength, extra);
        rawOut.flush();
        streamed = true;
        return rawOut;
    }
}
