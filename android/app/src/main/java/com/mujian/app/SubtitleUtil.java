package com.mujian.app;

import java.nio.ByteBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.Charset;
import java.nio.charset.CharsetDecoder;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** Converts SRT / ASS / SSA / VTT into UTF-8 WebVTT, handling common Chinese encodings. */
public final class SubtitleUtil {
    private SubtitleUtil() {}

    private static final Pattern TIME_LINE = Pattern.compile("^\\s*(\\d{1,2}):(\\d{2}):(\\d{2})[,.](\\d{1,3})\\s*-->\\s*(\\d{1,2}):(\\d{2}):(\\d{2})[,.](\\d{1,3})");
    private static final Pattern ASS_OVERRIDE = Pattern.compile("\\{[^}]*\\}");
    private static final Pattern FONT_TAG = Pattern.compile("(?i)</?font[^>]*>");

    public static String decode(byte[] raw) {
        if (raw == null) return "";
        if (raw.length >= 3 && (raw[0] & 0xff) == 0xEF && (raw[1] & 0xff) == 0xBB && (raw[2] & 0xff) == 0xBF) {
            return new String(raw, 3, raw.length - 3, StandardCharsets.UTF_8);
        }
        if (raw.length >= 2 && (raw[0] & 0xff) == 0xFF && (raw[1] & 0xff) == 0xFE) {
            return new String(raw, 2, raw.length - 2, StandardCharsets.UTF_16LE);
        }
        if (raw.length >= 2 && (raw[0] & 0xff) == 0xFE && (raw[1] & 0xff) == 0xFF) {
            return new String(raw, 2, raw.length - 2, StandardCharsets.UTF_16BE);
        }
        try {
            CharsetDecoder dec = StandardCharsets.UTF_8.newDecoder().onMalformedInput(CodingErrorAction.REPORT).onUnmappableCharacter(CodingErrorAction.REPORT);
            return dec.decode(ByteBuffer.wrap(raw)).toString();
        } catch (CharacterCodingException e) {
            try { return new String(raw, Charset.forName("GB18030")); } catch (Exception ex) { return new String(raw, StandardCharsets.UTF_8); }
        }
    }

    private static String fmtTime(long ms) {
        if (ms < 0) ms = 0;
        long h = ms / 3600000; ms %= 3600000;
        long m = ms / 60000; ms %= 60000;
        long s = ms / 1000; ms %= 1000;
        return String.format("%02d:%02d:%02d.%03d", h, m, s, ms);
    }

    private static long clock(String h, String m, String s, String frac) {
        int ms;
        if (frac.length() == 1) ms = Integer.parseInt(frac) * 100;
        else if (frac.length() == 2) ms = Integer.parseInt(frac) * 10;
        else ms = Integer.parseInt(frac.substring(0, 3));
        return Long.parseLong(h) * 3600000 + Long.parseLong(m) * 60000 + Long.parseLong(s) * 1000 + ms;
    }

    private static String cleanLine(String l) {
        l = FONT_TAG.matcher(l).replaceAll("");
        l = ASS_OVERRIDE.matcher(l).replaceAll("");
        l = l.replace("\\N", "\n").replace("\\n", "\n");
        return l.replaceAll("[ \\t\\r]+$", "");
    }

    public static String toVTT(byte[] raw, String fileName) throws Exception {
        String text = decode(raw);
        if (text == null || text.trim().isEmpty()) throw new Exception("字幕内容为空");
        String ext = "";
        if (fileName != null && fileName.lastIndexOf('.') >= 0) ext = fileName.substring(fileName.lastIndexOf('.') + 1).toLowerCase();
        String trimmed = text.replace("\uFEFF", "").trim();
        if ("vtt".equals(ext) || trimmed.startsWith("WEBVTT")) return normalizeVtt(trimmed);
        if ("ass".equals(ext) || "ssa".equals(ext) || trimmed.contains("[Script Info]") || trimmed.contains("Dialogue:")) {
            List<String> cues = parseAss(trimmed);
            if (cues.isEmpty()) throw new Exception("ASS/SSA 中没有可用的对白");
            return "WEBVTT\n\n" + join(cues, "\n\n") + "\n";
        }
        List<String> cues = parseSrt(trimmed);
        if (cues.isEmpty()) throw new Exception("未能解析字幕时间轴");
        return "WEBVTT\n\n" + join(cues, "\n\n") + "\n";
    }

    private static String join(List<String> list, String sep) {
        StringBuilder sb = new StringBuilder();
        for (int i = 0; i < list.size(); i++) { if (i > 0) sb.append(sep); sb.append(list.get(i)); }
        return sb.toString();
    }

    private static String normalizeVtt(String text) {
        text = text.replace("\r\n", "\n").replace("\r", "\n").replace("\uFEFF", "").trim();
        if (!text.startsWith("WEBVTT")) text = "WEBVTT\n\n" + text;
        return text + "\n";
    }

    private static List<String> parseSrt(String text) {
        List<String> cues = new ArrayList<>();
        String[] lines = text.replace("\r\n", "\n").replace("\r", "\n").split("\n", -1);
        int i = 0;
        while (i < lines.length && cues.size() < 6000) {
            Matcher m = TIME_LINE.matcher(lines[i]);
            if (!m.find()) { i++; continue; }
            long start = clock(m.group(1), m.group(2), m.group(3), m.group(4));
            long end = clock(m.group(5), m.group(6), m.group(7), m.group(8));
            i++;
            List<String> body = new ArrayList<>();
            while (i < lines.length) {
                String l = lines[i].trim();
                if (l.isEmpty()) { i++; break; }
                if (i + 1 < lines.length && l.matches("\\d+") && TIME_LINE.matcher(lines[i + 1]).find()) break;
                if (TIME_LINE.matcher(lines[i]).find()) break;
                body.add(cleanLine(lines[i]));
                i++;
            }
            String content = join(body, "\n").trim();
            if (!content.isEmpty() && end > start) cues.add(fmtTime(start) + " --> " + fmtTime(end) + "\n" + content);
        }
        return cues;
    }

    private static long assClock(String s) {
        String[] p = s.trim().split(":");
        if (p.length != 3) return -1;
        int h = parseInt(p[0]);
        int m = parseInt(p[1]);
        String sec = p[2].replace(',', '.');
        String[] sp = sec.split("\\.", -1);
        int ss = parseInt(sp[0]);
        int ms = 0;
        if (sp.length > 1) {
            String frac = sp[1];
            if (frac.length() > 3) frac = frac.substring(0, 3);
            while (frac.length() < 3) frac += "0";
            ms = parseInt(frac);
        }
        return h * 3600000L + m * 60000L + ss * 1000L + ms;
    }

    private static int parseInt(String s) {
        try { return Integer.parseInt(s.replaceAll("[^0-9-]", "")); } catch (Exception e) { return 0; }
    }

    private static List<String> parseAss(String text) {
        List<String> cues = new ArrayList<>();
        for (String raw : text.replace("\r\n", "\n").replace("\r", "\n").split("\n")) {
            String line = raw.trim();
            if (!line.startsWith("Dialogue:")) continue;
            String body = line.substring("Dialogue:".length()).trim();
            String[] f = body.split(",", 10);
            if (f.length < 10) continue;
            long start = assClock(f[1]), end = assClock(f[2]);
            if (start < 0 || end <= start) continue;
            if (f[3].toLowerCase().contains("drawing")) continue;
            String txt = ASS_OVERRIDE.matcher(f[9]).replaceAll("");
            txt = txt.replace("\\N", "\n").replace("\\n", "\n").replace("\\h", " ").replace("{", "").replace("}", "");
            StringBuilder sb = new StringBuilder();
            for (String l : txt.split("\n")) {
                String t = l.trim();
                if (t.isEmpty()) continue;
                if (sb.length() > 0) sb.append('\n');
                sb.append(t);
            }
            if (sb.length() == 0) continue;
            cues.add(fmtTime(start) + " --> " + fmtTime(end) + "\n" + sb);
            if (cues.size() >= 6000) break;
        }
        return cues;
    }
}
