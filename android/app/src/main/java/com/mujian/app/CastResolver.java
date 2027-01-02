package com.mujian.app;

import org.json.JSONObject;

import java.net.URL;
import java.net.URLEncoder;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;

/**
 * Resolves cast portraits and filmography hints from Baidu Baike's public
 * lemma card API — the same primary source the desktop build uses. Android's
 * standard TLS stack gets normal answers, so no external tool is needed.
 *
 * Results (including misses) are cached in memory: hits for a week, misses
 * for 30 minutes so a transient failure can retry next session.
 */
public class CastResolver {
    private static final String ENDPOINT =
            "https://baike.baidu.com/api/openapi/BaikeLemmaCardApi?scope=103&format=json&appid=379020&bk_length=600&bk_key=";
    private static final long POS_TTL = 7L * 24 * 3600 * 1000;
    private static final long NEG_TTL = 30L * 60 * 1000;
    private static final String[] FILM_WORDS = {
            "演员", "导演", "艺人", "歌手", "主持人", "配音", "表演", "出演", "主演", "电影",
            "电视剧", "影视", "模特", "相声", "喜剧", "戏剧", "京剧", "舞蹈", "编剧", "制片",
            "action", "actor", "actress", "director", "singer",
    };

    static final class Entry {
        final long at;
        final String photo;
        final List<String> works;

        Entry(long at, String photo, List<String> works) {
            this.at = at;
            this.photo = photo;
            this.works = works;
        }
    }

    private final Map<String, Entry> cache = new ConcurrentHashMap<>();

    static String norm(String s) {
        if (s == null) return "";
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < s.length(); ) {
            int cp = s.codePointAt(i);
            i += Character.charCount(cp);
            if (Character.isLetterOrDigit(cp)) b.appendCodePoint(Character.toLowerCase(cp));
        }
        return b.toString();
    }

    /** True for 2-12 Han characters (with optional middle dot) or a Latin full name. */
    public boolean looksLikePerson(String q) {
        if (q == null) return false;
        String t = q.trim();
        int n = t.codePointCount(0, t.length());
        if (n < 2 || n > 20) return false;
        int han = 0, latin = 0, extra = 0;
        for (int i = 0; i < t.length(); ) {
            int cp = t.codePointAt(i);
            i += Character.charCount(cp);
            Character.UnicodeScript sc = Character.UnicodeScript.of(cp);
            if (sc == Character.UnicodeScript.HAN) han++;
            else if (Character.isLetter(cp)) latin++;
            else if (Character.isDigit(cp)) return false;
            else if (cp == ' ' || cp == '·' || cp == '.' || cp == '\'' || cp == '-') extra++;
            else return false;
        }
        if (han >= 2 && han <= 12 && latin == 0) return true;
        return han == 0 && latin >= 3 && extra >= 1;
    }

    /** Portrait URL for a cast/crew name, or "" when unknown/unavailable. */
    public String photo(String name) {
        Entry e = load(name);
        return e == null ? "" : e.photo;
    }

    /** Titles mentioned in the lemma abstract (《…》), in reading order. */
    public List<String> works(String name) {
        Entry e = load(name);
        return e == null ? Collections.<String>emptyList() : e.works;
    }

    private Entry load(String name) {
        if (name == null) return null;
        String trimmed = name.trim();
        String key = norm(trimmed);
        if (key.isEmpty()) return null;
        Entry cur = cache.get(key);
        long now = System.currentTimeMillis();
        if (cur != null && now - cur.at < (cur.photo.isEmpty() && cur.works.isEmpty() ? NEG_TTL : POS_TTL)) {
            return cur;
        }
        String photo = "";
        List<String> works = Collections.emptyList();
        try {
            String url = ENDPOINT + URLEncoder.encode(trimmed, "UTF-8");
            Map<String, String> h = new LinkedHashMap<>();
            h.put("User-Agent", Net.DESKTOP_UA);
            h.put("Accept", "application/json, text/plain, */*");
            String text = Net.getText(url, h, 2500, 3000, 512 << 10);
            if (text != null && text.startsWith("{")) {
                JSONObject doc = new JSONObject(text);
                String title = JsonUtil.str(doc, "title");
                String desc = JsonUtil.str(doc, "desc");
                String abs = JsonUtil.str(doc, "abstract");
                if (norm(title).equals(key) && looksLikeFilmPerson(desc + " " + abs)) {
                    photo = normalizePhoto(JsonUtil.str(doc, "image"));
                    if (photo.isEmpty()) photo = normalizePhoto(JsonUtil.str(doc, "abstractPic"));
                    works = extractWorks(abs);
                }
            }
        } catch (Throwable ignored) {}
        Entry ent = new Entry(now, photo, works);
        if (cache.size() > 600) cache.clear();
        cache.put(key, ent);
        return ent;
    }

    private static boolean looksLikeFilmPerson(String blob) {
        String s = blob == null ? "" : blob.toLowerCase(Locale.ROOT);
        for (String w : FILM_WORDS) {
            if (s.contains(w)) return true;
        }
        return false;
    }

    private static String normalizePhoto(String raw) {
        if (raw == null) return "";
        String u = raw.trim();
        if (u.isEmpty()) return "";
        if (u.startsWith("//")) u = "https:" + u;
        try {
            URL url = new URL(u);
            String host = url.getHost().toLowerCase(Locale.ROOT);
            if (!(host.endsWith(".bcebos.com") || host.endsWith(".baidu.com")
                    || host.endsWith(".bdimg.com") || host.endsWith(".bdstatic.com"))) {
                return "";
            }
            String path = url.getPath() == null ? "" : url.getPath();
            // Bound the portrait to a 240px square on the CDN (full-size headshots
            // are 300 KB+; the resized JPEG is ~20 KB).
            return "https://" + url.getHost() + path
                    + "?x-bce-process=image/resize,m_fill,w_240,h_240/format,f_auto";
        } catch (Exception e) {
            return "";
        }
    }

    private static List<String> extractWorks(String abs) {
        List<String> out = new ArrayList<>();
        if (abs == null) return out;
        String rest = abs;
        while (out.size() < 8) {
            int i = rest.indexOf('《');
            if (i < 0) break;
            int j = rest.indexOf('》', i + 1);
            if (j < 0) break;
            String w = rest.substring(i + 1, j).trim();
            rest = rest.substring(j + 1);
            int n = w.codePointCount(0, w.length());
            if (n < 2 || n > 24 || w.contains("《") || w.contains("》") || out.contains(w)) continue;
            out.add(w);
        }
        return out;
    }
}
