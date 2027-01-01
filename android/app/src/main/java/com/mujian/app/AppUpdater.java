package com.mujian.app;

import android.app.Activity;
import android.content.Intent;
import android.net.Uri;
import android.os.Build;
import android.provider.Settings;

import org.json.JSONObject;

import java.io.File;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;

/**
 * In-app APK downloader + installer. Mirrors the desktop self-update: the file
 * is downloaded inside the app with live progress and then handed to the
 * system package installer (Android always asks the user to confirm the
 * install; that confirmation screen cannot be skipped by third-party apps).
 */
public final class AppUpdater {
    private AppUpdater() {}

    private static volatile Activity activity;
    private static final Object LOCK = new Object();
    private static String phase = "idle";
    private static String version = "";
    private static String asset = "";
    private static String error = "";
    private static long received = 0;
    private static long total = 0;
    private static long speed = 0;
    private static File file = null;
    private static volatile boolean cancel = false;

    public static void init(Activity a) { activity = a; }

    public static JSONObject state() {
        JSONObject o = new JSONObject();
        synchronized (LOCK) {
            try {
                o.put("phase", phase);
                if (!version.isEmpty()) o.put("version", version);
                if (!asset.isEmpty()) o.put("asset", asset);
                o.put("received", received);
                o.put("total", total);
                double pct = total > 0 ? Math.min(100.0, received * 100.0 / total) : 0;
                o.put("percent", pct);
                o.put("speedBps", speed);
                if (!error.isEmpty()) o.put("error", error);
            } catch (Exception ignored) {}
        }
        return o;
    }

    public static void cancel() {
        cancel = true;
        synchronized (LOCK) {
            if ("downloading".equals(phase) || "verifying".equals(phase)) {
                phase = "idle";
                error = "";
            }
        }
    }

    public static JSONObject start(final String ver, final String name, final String url, final long size) throws Exception {
        final Activity act = activity;
        if (act == null) throw new Exception("界面尚未就绪");
        if (url == null || !(url.startsWith("https://") || url.startsWith("http://"))) throw new Exception("更新包地址无效");
        String safe = Net.safeName(name == null || name.isEmpty() ? "catTV-update.apk" : name);
        if (!safe.toLowerCase(java.util.Locale.ROOT).endsWith(".apk")) safe = safe + ".apk";
        synchronized (LOCK) {
            cancel = true;
            cancel = false;
            phase = "downloading";
            version = ver == null ? "" : ver;
            asset = safe;
            error = "";
            received = 0;
            total = size > 0 ? size : 0;
            speed = 0;
            file = null;
        }
        final String fname = safe;
        new Thread(() -> download(act, url, fname, size), "cattv-updater").start();
        return state();
    }

    private static void download(Activity act, String url, String name, long expect) {
        File dir = new File(act.getFilesDir(), "updates");
        if (!dir.exists()) dir.mkdirs();
        File part = new File(dir, name + ".part");
        File target = new File(dir, name);
        HttpURLConnection conn = null;
        try {
            conn = (HttpURLConnection) new URL(url).openConnection();
            conn.setInstanceFollowRedirects(true);
            conn.setConnectTimeout(15000);
            conn.setReadTimeout(30000);
            conn.setRequestProperty("User-Agent", "catTV-updater/" + ApiRouter.VERSION);
            conn.setRequestProperty("Accept", "application/octet-stream");
            int code = conn.getResponseCode();
            if (code != 200) throw new Exception("下载失败：服务器返回 " + code);
            long len = conn.getContentLengthLong();
            if (len <= 0) len = expect;
            synchronized (LOCK) { total = len; }
            InputStream in = conn.getInputStream();
            FileOutputStream out = new FileOutputStream(part);
            byte[] buf = new byte[64 * 1024];
            long rec = 0, lastRec = 0, lastAt = System.currentTimeMillis(), lastUi = 0;
            double sp = 0;
            int n;
            while ((n = in.read(buf)) > 0) {
                if (cancel) break;
                out.write(buf, 0, n);
                rec += n;
                long now = System.currentTimeMillis();
                if (now - lastUi >= 200) {
                    long dt = now - lastAt;
                    if (dt >= 200) {
                        double inst = (rec - lastRec) * 1000.0 / dt;
                        sp = sp == 0 ? inst : sp * 0.72 + inst * 0.28;
                        lastRec = rec;
                        lastAt = now;
                    }
                    synchronized (LOCK) { received = rec; speed = (long) sp; }
                    lastUi = now;
                }
            }
            out.close();
            in.close();
            if (cancel) {
                part.delete();
                synchronized (LOCK) { if ("downloading".equals(phase)) phase = "idle"; }
                return;
            }
            synchronized (LOCK) { received = rec; speed = 0; phase = "verifying"; }
            if (target.exists()) target.delete();
            if (!part.renameTo(target)) throw new Exception("保存更新包失败");
            synchronized (LOCK) { total = rec > 0 ? rec : total; phase = "ready"; file = target; }
        } catch (Exception e) {
            part.delete();
            synchronized (LOCK) { phase = "error"; error = e.getMessage() == null ? "下载失败" : e.getMessage(); }
        } finally {
            if (conn != null) conn.disconnect();
        }
    }

    public static JSONObject install() throws Exception {
        final Activity act = activity;
        if (act == null) throw new Exception("界面尚未就绪");
        File apk;
        synchronized (LOCK) {
            if (!"ready".equals(phase) || file == null || !file.exists()) throw new Exception("更新包还没有下载完成");
            apk = file;
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            if (!act.getPackageManager().canRequestPackageInstalls()) {
                Intent i = new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:" + act.getPackageName()));
                i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
                act.startActivity(i);
                throw new Exception("请在系统设置里允许 catTV 安装未知应用，返回后再点一次安装");
            }
        }
        Uri uri = UpdateFileProvider.uriFor(act, apk);
        Intent intent = new Intent(Intent.ACTION_VIEW);
        intent.setDataAndType(uri, "application/vnd.android.package-archive");
        intent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION | Intent.FLAG_ACTIVITY_NEW_TASK);
        act.startActivity(intent);
        synchronized (LOCK) { phase = "installing"; }
        return state();
    }
}
