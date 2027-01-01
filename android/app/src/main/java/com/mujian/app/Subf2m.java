package com.mujian.app;

import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import java.util.zip.ZipEntry;
import java.util.zip.ZipInputStream;

/**
 * Keyless subtitle provider (subf2m.co). Plain HTML listing + direct zip
 * download, so smart subtitle matching works on a fresh install without any
 * API key. Mirrors the Go implementation used by the Windows build.
 */
final class Subf2m {
    private static final String BASE = "https://subf2m.co";
    private static final Pattern HREF = Pattern.compile("class='download[^']*'\\s+href='/subtitles/([^/']+)/([a-z-]+)/(\\d+)'");
    private static final Pattern LIST = Pattern.compile("(?s)<ul class='scrolllist'>(.*?)</ul>");
    private static final Pattern LI = Pattern.compile("(?s)<li>([^<]+)</li>");
    private static final Pattern TITLE_LINK = Pattern.compile("<a\\s+href='/subtitles/([^'/]+)'[^>]*>([^<]+)</a>");
    private static final Pattern YEAR = Pattern.compile("(19\\d{2}|20\\d{2})");
    private static final Pattern EP = Pattern.compile("(?i)s(\\d{1,2})[\\s._-]*e(\\d{1,3})");
    private static final Pattern SLUG = Pattern.compile("[^a-z0-9]+");

    private Subf2m() {}

    static final class Row {
        String id = "", lang = "", langKey = "", slug = "", num = "", release = "", fileName = "";
        int season = 0, episode = 0, year = 0;
        boolean hasEpisode = false;
    }

    private static String hashId(String slug, String lang, String num) {
        try {
            MessageDigest md = MessageDigest.getInstance("SHA-1");
            byte[] d = md.digest((slug + "|" + lang + "|" + num).getBytes(StandardCharsets.UTF_8));
            StringBuilder sb = new StringBuilder("sf-");
            for (int i = 0; i < 8; i++) sb.append(String.format("%02x", d[i]));
            return sb.toString();
        } catch (Exception e) {
            return "sf-" + Integer.toHexString((slug + lang + num).hashCode());
        }
    }

    static String langKey(String seg) {
        String s = seg == null ? "" : seg.toLowerCase();
        if (s.equals("chinese-bg-code") || s.equals("chinese") || s.equals("chinese-simplified") || s.equals("chinese-simplified-bg")) return "zh-cn";
        if (s.equals("chinese-traditional") || s.equals("chinese-big5") || s.equals("chinese-t") || s.equals("chinese-trad")) return "zh-tw";
        if (s.equals("english")) return "en";
        if (s.equals("japanese")) return "ja";
        if (s.equals("korean")) return "ko";
        if (s.equals("french")) return "fr";
        if (s.equals("german")) return "de";
        if (s.equals("spanish")) return "es";
        if (s.equals("russian")) return "ru";
        return s.replace("-", "_");
    }

    static String langLabel(String key) {
        if ("zh-cn".equals(key)) return "简体中文";
        if ("zh-tw".equals(key)) return "繁体中文";
        if ("en".equals(key)) return "English";
        if ("ja".equals(key)) return "日本語";
        if ("ko".equals(key)) return "한국어";
        return key;
    }

    private static String unescape(String s) {
        return s.replace("&amp;", "&").replace("&#39;", "'").replace("&quot;", "\"")
                .replace("&lt;", "<").replace("&gt;", ">").replace("&nbsp;", " ").trim();
    }

    private static String slugify(String s) {
        return SLUG.matcher(s.toLowerCase().trim()).replaceAll("-").replaceAll("^-+|-+$", "");
    }

    private static String get(String url, String ua) throws IOException {
        return Net.getText(url, Net.headers("User-Agent", ua, "Accept", "text/html,application/xhtml+xml,*/*;q=0.8",
                "Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8"), 6000, 12000, 6 << 20);
    }

    private static String resolveSlug(String title, String ua) {
        try {
            String html = get(BASE + "/subtitles/searchbytitle?query=" + android.net.Uri.encode(title), ua);
            Matcher m = TITLE_LINK.matcher(html);
            String norm = title.toLowerCase().trim();
            String best = "";
            while (m.find()) {
                String slug = m.group(1);
                String label = unescape(m.group(2)).toLowerCase();
                if (label.equals(norm) || slugify(label).equals(slugify(norm))) return slug;
                if (best.isEmpty() && label.contains(norm)) best = slug;
            }
            if (!best.isEmpty()) return best;
        } catch (Exception ignored) {}
        return slugify(title);
    }

    /** Lists candidate rows; each row is already filtered/mapped to our language keys. */
    static List<Row> list(String title, java.util.Set<String> allowed, String ua, File cacheDir) throws Exception {
        List<Row> out = new ArrayList<>();
        String slug = resolveSlug(title, ua);
        if (slug.isEmpty()) return out;
        String html = get(BASE + "/subtitles/" + slug, ua);
        Map<String, Integer> perLang = new LinkedHashMap<>();
        String[] chunks = html.split("<li class='item");
        for (int i = 1; i < chunks.length && out.size() < 64; i++) {
            String chunk = chunks[i];
            Matcher hm = HREF.matcher(chunk);
            if (!hm.find()) continue;
            String lSlug = hm.group(1), lLang = hm.group(2), lNum = hm.group(3);
            String key = langKey(lLang);
            if (allowed != null && allowed.size() > 1 && !allowed.contains(key)) continue;
            int rank = perLang.containsKey(key) ? perLang.get(key) : 0;
            if (rank >= 10) continue;
            perLang.put(key, rank + 1);
            Row r = new Row();
            r.slug = lSlug; r.lang = lLang; r.langKey = key; r.num = lNum;
            r.id = hashId(lSlug, lLang, lNum);
            Matcher lm = LIST.matcher(chunk);
            if (lm.find()) {
                Matcher li = LI.matcher(lm.group(1));
                List<String> lines = new ArrayList<>();
                while (li.find() && lines.size() < 4) {
                    String v = unescape(li.group(1));
                    if (!v.isEmpty()) lines.add(v);
                }
                if (!lines.isEmpty()) { r.release = lines.get(0); r.fileName = lines.size() > 1 ? lines.get(1) : lines.get(0); }
            }
            for (String ln : new String[]{r.release, r.fileName}) {
                Matcher em = EP.matcher(ln);
                if (em.find()) {
                    r.season = Integer.parseInt(em.group(1));
                    r.episode = Integer.parseInt(em.group(2));
                    r.hasEpisode = true;
                    break;
                }
            }
            Matcher ym = YEAR.matcher(r.release);
            if (ym.find()) r.year = Integer.parseInt(ym.group(1));
            out.add(r);
        }
        // Persist the id -> download coordinates map so download() works after a restart.
        try {
            JSONObject ix = loadIndex(cacheDir);
            for (Row r : out) ix.put(r.id, r.slug + "|" + r.lang + "|" + r.num + "|" + (r.fileName == null ? "" : r.fileName));
            saveIndex(cacheDir, ix);
        } catch (Exception ignored) {}
        return out;
    }

    private static JSONObject loadIndex(File cacheDir) {
        JSONObject o = new JSONObject();
        try {
            File f = new File(cacheDir, "subf2m-index.json");
            if (f.exists()) {
                byte[] b = readAll(f);
                o = new JSONObject(new String(b, StandardCharsets.UTF_8));
            }
        } catch (Exception ignored) {}
        return o;
    }

    private static void saveIndex(File cacheDir, JSONObject o) {
        try {
            File f = new File(cacheDir, "subf2m-index.json");
            File tmp = new File(cacheDir, "subf2m-index.tmp");
            FileOutputStream fo = new FileOutputStream(tmp);
            fo.write(o.toString().getBytes(StandardCharsets.UTF_8));
            fo.close();
            tmp.renameTo(f);
        } catch (Exception ignored) {}
    }

    private static byte[] readAll(File f) throws IOException {
        FileInputStream in = new FileInputStream(f);
        try {
            ByteArrayOutputStream bos = new ByteArrayOutputStream();
            byte[] buf = new byte[8192];
            int n;
            while ((n = in.read(buf)) > 0) bos.write(buf, 0, n);
            return bos.toByteArray();
        } finally {
            try { in.close(); } catch (Exception ignored) {}
        }
    }

    /** Downloads the zip for a listed row and returns {bytes, fileName}. */
    static Object[] fetch(String id, File cacheDir, String ua) throws Exception {
        JSONObject ix = loadIndex(cacheDir);
        String raw = JsonUtil.str(ix, id);
        if (raw.isEmpty()) throw new IOException("字幕条目已过期，请重新匹配");
        String[] parts = raw.split("\\|", -1);
        if (parts.length < 3) throw new IOException("无效的字幕条目");
        String url = BASE + "/subtitles/" + parts[0] + "/" + parts[1] + "/" + parts[2] + "/download";
        Net.Resp resp = Net.open("GET", url, Net.headers("User-Agent", ua, "Accept", "*/*"), null, 6000, 15000, 3);
        byte[] body = Net.readAll(resp, 8 << 20);
        if (resp.code < 200 || resp.code >= 300) throw new IOException("字幕下载返回 HTTP " + resp.code);
        String fallbackName = parts.length > 3 && !parts[3].isEmpty() ? parts[3] : "subtitle.srt";
        if (body.length > 4 && body[0] == 'P' && body[1] == 'K') {
            return unzip(body, fallbackName);
        }
        return new Object[]{body, fallbackName};
    }

    private static Object[] unzip(byte[] body, String fallbackName) throws IOException {
        byte[] best = null;
        String bestName = "";
        int bestRank = 0;
        ZipInputStream zs = new ZipInputStream(new java.io.ByteArrayInputStream(body));
        try {
            ZipEntry e;
            while ((e = zs.getNextEntry()) != null) {
                if (e.isDirectory()) continue;
                String n = e.getName().toLowerCase();
                int rank = n.endsWith(".srt") ? 3 : (n.endsWith(".ass") || n.endsWith(".ssa")) ? 2 : n.endsWith(".vtt") ? 1 : 0;
                if (rank == 0) continue;
                ByteArrayOutputStream bos = new ByteArrayOutputStream();
                byte[] buf = new byte[8192];
                int total = 0, n2;
                while ((n2 = zs.read(buf)) > 0) {
                    total += n2;
                    if (total > (6 << 20)) break;
                    bos.write(buf, 0, n2);
                }
                if (total == 0) continue;
                if (best == null || rank > bestRank) {
                    best = bos.toByteArray();
                    bestName = new File(e.getName()).getName();
                    bestRank = rank;
                }
            }
        } finally {
            try { zs.close(); } catch (Exception ignored) {}
        }
        if (best == null) throw new IOException("压缩包里没有可用的字幕文件");
        return new Object[]{best, bestName.isEmpty() ? fallbackName : bestName};
    }
}
