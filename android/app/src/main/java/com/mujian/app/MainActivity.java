package com.mujian.app;

import android.app.Activity;
import android.app.PictureInPictureParams;
import android.content.Intent;
import android.content.pm.ActivityInfo;
import android.content.pm.PackageManager;
import android.content.res.Configuration;
import android.graphics.Color;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.util.Rational;
import android.view.View;
import android.view.WindowInsets;
import android.view.ViewGroup;
import android.view.WindowManager;
import android.webkit.ConsoleMessage;
import android.webkit.CookieManager;
import android.webkit.JavascriptInterface;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;

import java.io.File;
import java.security.SecureRandom;

/** Single-activity shell: loopback server + WebView hosting the shared Mujian UI. */
public class MainActivity extends Activity {
    private static final int REQ_FILE = 4101;

    private WebView webView;
    private FrameLayout root;
    private View customView;
    private WebChromeClient.CustomViewCallback customViewCallback;
    private ValueCallback<Uri[]> fileCallback;
    private WebChromeClient chromeClient;
    private LocalServer server;
    private String startUrl = "";
    private volatile boolean playing = false;
    private volatile boolean inPip = false;
    private int insetL = 0, insetT = 0, insetR = 0, insetB = 0;
    private boolean playerFs = false;

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        AppUpdater.init(this);
        root = new FrameLayout(this);
        root.setBackgroundColor(Color.rgb(0x07, 0x08, 0x0A));
        webView = new WebView(this);
        webView.setBackgroundColor(Color.rgb(0x07, 0x08, 0x0A));
        root.addView(webView, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        setContentView(root);

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.LOLLIPOP) {
            getWindow().setStatusBarColor(Color.rgb(0x07, 0x08, 0x0A));
            getWindow().setNavigationBarColor(Color.rgb(0x07, 0x08, 0x0A));
        }
        // Android 15 (targetSdk 35) forces edge-to-edge: without padding the
        // page is drawn under the status-bar clock and the gesture bar, so
        // the top search box and bottom nav got covered. Pad the root by the
        // system-bar / cutout / IME insets to keep every button reachable.
        root.setOnApplyWindowInsetsListener(new View.OnApplyWindowInsetsListener() {
            @Override
            public WindowInsets onApplyWindowInsets(View v, WindowInsets insets) {
                int l, t, r, b;
                if (Build.VERSION.SDK_INT >= 30) {
                    android.graphics.Insets bars = insets.getInsets(
                            WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
                    l = bars.left; t = bars.top; r = bars.right; b = bars.bottom;
                } else {
                    l = insets.getSystemWindowInsetLeft(); t = insets.getSystemWindowInsetTop();
                    r = insets.getSystemWindowInsetRight(); b = insets.getSystemWindowInsetBottom();
                }
                insetL = l; insetT = t; insetR = r; insetB = b;
                if (playerFs || customView != null) v.setPadding(0, 0, 0, 0);
                else v.setPadding(l, t, r, b);
                return insets;
            }
        });
        configureWebView();
        webView.addJavascriptInterface(new NativeBridge(), "CatTVNative");

        String token = randomToken();
        try {
            server = new LocalServer(getAssets(), token, null);
            Store store = new Store(this);
            SourceEngine engine = new SourceEngine(store);
            File cache = new File(getCacheDir(), "mujian");
            File data = new File(getFilesDir(), "mujian");
            if (!cache.exists()) cache.mkdirs();
            if (!data.exists()) data.mkdirs();
            Proxy proxy = new Proxy(new File(cache, "images"));
            SubtitleService subtitles = new SubtitleService(store, new File(cache, "subtitles"));
            DanmakuService danmaku = new DanmakuService(store, new File(cache, "danmaku"), data);
            ApiRouter router = new ApiRouter(store, engine, proxy, subtitles, danmaku, server);
            server.setHandler(router);
            server.start();
            startUrl = "http://127.0.0.1:" + server.port() + "/?token=" + token;

            // First launch: pull the built-in source pack (TVBox aggregates + IPTV lists) in the background.
            try {
                long syncedAt = JsonUtil.l(store.preset(), "syncedAt", 0);
                long presetVer = JsonUtil.l(store.preset(), "version", 0);
                // Give the WebView first paint a head start before 30+ probe
                // requests start competing for a phone's network.
                if ((syncedAt <= 0 || presetVer < PresetSync.VERSION) && !PresetSync.isRunning()) {
                    final Store fs = store;
                    final SourceEngine fe = engine;
                    webView.postDelayed(new Runnable() {
                        @Override public void run() {
                            if (!PresetSync.isRunning()) PresetSync.start(fs, fe, false);
                        }
                    }, 900);
                }
            } catch (Exception ignored) {}
        } catch (Exception e) {
            startUrl = "data:text/html;charset=utf-8," + Uri.encode(
                    "<html><body style='font-family:sans-serif;padding:32px;background:#F2EDE4;color:#1D1A16'>" +
                    "<h2>catTV启动失败</h2><p>" + (e.getMessage() == null ? "本地服务无法初始化" : e.getMessage()) + "</p></body></html>");
        }
        webView.loadUrl(startUrl);
    }

    // ---------------------------------------------------------------- native bridge (PiP)
    private class NativeBridge {
        @JavascriptInterface
        public boolean isPipSupported() {
            return Build.VERSION.SDK_INT >= Build.VERSION_CODES.O
                    && getPackageManager().hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE);
        }

        @JavascriptInterface
        public void setPlaying(boolean p) {
            playing = p;
        }

        @JavascriptInterface
        public void enterPip() {
            runOnUiThread(new Runnable() {
                @Override public void run() { enterPipMode(); }
            });
        }

        @JavascriptInterface
        public void setFullscreen(final boolean on) {
            runOnUiThread(new Runnable() {
                @Override public void run() { applyPlayerFullscreen(on); }
            });
        }

        @JavascriptInterface
        public void exitPip() {
            runOnUiThread(new Runnable() {
                @Override public void run() {
                    try {
                        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && isInPictureInPictureMode()) moveTaskToBack(true);
                    } catch (Exception ignored) {}
                }
            });
        }
    }

    private void enterPipMode() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return;
        try {
            if (!getPackageManager().hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE)) return;
            PictureInPictureParams params = new PictureInPictureParams.Builder()
                    .setAspectRatio(new Rational(16, 9))
                    .build();
            enterPictureInPictureMode(params);
        } catch (Exception ignored) {}
    }

    @Override
    public void onUserLeaveHint() {
        super.onUserLeaveHint();
        if (playing && !inPip) enterPipMode();
    }

    @Override
    public void onPictureInPictureModeChanged(boolean isInPictureInPictureMode, Configuration newConfig) {
        super.onPictureInPictureModeChanged(isInPictureInPictureMode, newConfig);
        inPip = isInPictureInPictureMode;
        if (webView != null) {
            webView.evaluateJavascript("(function(){try{window.__catPip&&window.__catPip(" + (inPip ? "true" : "false") + ");}catch(e){}})()", null);
        }
    }

    private static String randomToken() {
        byte[] b = new byte[16];
        new SecureRandom().nextBytes(b);
        StringBuilder sb = new StringBuilder();
        for (byte x : b) sb.append(String.format("%02x", x));
        return sb.toString();
    }

    private void configureWebView() {
        WebSettings ws = webView.getSettings();
        ws.setJavaScriptEnabled(true);
        ws.setDomStorageEnabled(true);
        ws.setDatabaseEnabled(true);
        ws.setMediaPlaybackRequiresUserGesture(false);
        ws.setAllowFileAccess(false);
        ws.setAllowContentAccess(true);
        ws.setJavaScriptCanOpenWindowsAutomatically(false);
        ws.setSupportMultipleWindows(false);
        ws.setLoadWithOverviewMode(false);
        ws.setUseWideViewPort(true);
        // The page is served from http://127.0.0.1 (not a secure context), so
        // this only matters if the page ever navigates to an https origin;
        // never allow it to pull cleartext subresources then.
        ws.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        ws.setCacheMode(WebSettings.LOAD_DEFAULT);
        ws.setTextZoom(100);
        ws.setUserAgentString(ws.getUserAgentString() + " Mujian/" + ApiRouter.VERSION + " Android");
        CookieManager.getInstance().setAcceptCookie(true);
        webView.setOverScrollMode(View.OVER_SCROLL_NEVER);
        webView.setScrollBarStyle(View.SCROLLBARS_INSIDE_OVERLAY);

        webView.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
                Uri u = request.getUrl();
                String host = u.getHost() == null ? "" : u.getHost();
                if ("127.0.0.1".equals(host) || "localhost".equals(host)) return false;
                try { startActivity(new Intent(Intent.ACTION_VIEW, u)); } catch (Exception ignored) {}
                return true;
            }

            @Override
            public void onPageFinished(WebView view, String url) {
                // nothing: the SPA handles routing itself
            }
        });

        chromeClient = new WebChromeClient() {
            @Override
            public boolean onConsoleMessage(ConsoleMessage m) {
                return true;
            }

            @Override
            public void onShowCustomView(View view, CustomViewCallback callback) {
                if (customView != null) { callback.onCustomViewHidden(); return; }
                customView = view;
                customViewCallback = callback;
                FrameLayout.LayoutParams lp = new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT);
                root.addView(view, lp);
                webView.setVisibility(View.GONE);
                getWindow().addFlags(WindowManager.LayoutParams.FLAG_FULLSCREEN);
                applyPlayerFullscreen(true);
            }

            @Override
            public void onHideCustomView() {
                if (customView == null) return;
                root.removeView(customView);
                customView = null;
                webView.setVisibility(View.VISIBLE);
                getWindow().clearFlags(WindowManager.LayoutParams.FLAG_FULLSCREEN);
                applyPlayerFullscreen(false);
                if (customViewCallback != null) {
                    try { customViewCallback.onCustomViewHidden(); } catch (Exception ignored) {}
                    customViewCallback = null;
                }
            }

            @Override
            public boolean onShowFileChooser(WebView view, ValueCallback<Uri[]> callback, FileChooserParams params) {
                if (fileCallback != null) { fileCallback.onReceiveValue(null); }
                fileCallback = callback;
                try {
                    Intent i = new Intent(Intent.ACTION_GET_CONTENT);
                    i.addCategory(Intent.CATEGORY_OPENABLE);
                    i.setType("*/*");
                    startActivityForResult(Intent.createChooser(i, "选择字幕文件"), REQ_FILE);
                    return true;
                } catch (Exception e) {
                    fileCallback = null;
                    return false;
                }
            }
        };
        webView.setWebChromeClient(chromeClient);
    }

    /** Enter/leave landscape immersive player fullscreen (rotates the phone
     *  even when the system auto-rotate lock is on). */
    private void applyPlayerFullscreen(boolean on) {
        if (on) {
            playerFs = true;
            try { setRequestedOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE); } catch (Exception ignored) {}
            getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
            root.setPadding(0, 0, 0, 0);
            hideSystemBars();
        } else {
            if (!playerFs && customView == null) return;
            playerFs = false;
            try { setRequestedOrientation(ActivityInfo.SCREEN_ORIENTATION_FULL_SENSOR); } catch (Exception ignored) {}
            getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
            showSystemBars();
            root.setPadding(insetL, insetT, insetR, insetB);
        }
    }

    private void hideSystemBars() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.LOLLIPOP) {
            View decor = getWindow().getDecorView();
            decor.setSystemUiVisibility(View.SYSTEM_UI_FLAG_FULLSCREEN
                    | View.SYSTEM_UI_FLAG_HIDE_NAVIGATION
                    | View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY
                    | View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN
                    | View.SYSTEM_UI_FLAG_LAYOUT_HIDE_NAVIGATION
                    | View.SYSTEM_UI_FLAG_LAYOUT_STABLE);
        }
    }

    private void showSystemBars() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.LOLLIPOP) {
            getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_LAYOUT_STABLE);
        }
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        if (requestCode == REQ_FILE) {
            Uri[] result = null;
            if (resultCode == RESULT_OK && data != null && data.getData() != null) {
                result = new Uri[]{data.getData()};
            }
            if (fileCallback != null) {
                fileCallback.onReceiveValue(result);
                fileCallback = null;
            }
            return;
        }
        super.onActivityResult(requestCode, resultCode, data);
    }

    @Override
    public void onBackPressed() {
        if (playerFs && customView == null) {
            applyPlayerFullscreen(false);
            if (webView != null) webView.evaluateJavascript("(function(){try{window.__catFsChanged&&window.__catFsChanged(false);}catch(e){}})()", null);
            return;
        }
        if (customView != null) {
            webView.evaluateJavascript("(function(){try{document.fullscreenElement&&document.exitFullscreen&&document.exitFullscreen();}catch(e){}})()", null);
            if (customViewCallback != null) {
                try { customViewCallback.onCustomViewHidden(); } catch (Exception ignored) {}
            }
            if (chromeClient != null) chromeClient.onHideCustomView();
            return;
        }
        if (webView != null && webView.canGoBack()) {
            webView.goBack();
            return;
        }
        super.onBackPressed();
    }

    @Override
    protected void onPause() {
        if (playerFs && customView == null && !isInPictureInPictureMode()) {
            applyPlayerFullscreen(false);
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && isInPictureInPictureMode()) {
            // Keep the video playing while the activity lives inside the PiP window.
            super.onPause();
            return;
        }
        if (webView != null) {
            webView.onPause();
            webView.evaluateJavascript("(function(){try{var v=document.querySelector('video');if(v&&!v.paused){v.pause();}}catch(e){}})()", null);
        }
        super.onPause();
    }

    @Override
    protected void onResume() {
        super.onResume();
        if (webView != null) webView.onResume();
    }

    @Override
    protected void onDestroy() {
        try { if (webView != null) { webView.loadUrl("about:blank"); webView.destroy(); } } catch (Exception ignored) {}
        try { if (server != null) server.stop(); } catch (Exception ignored) {}
        super.onDestroy();
    }
}
