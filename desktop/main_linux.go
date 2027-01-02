//go:build linux

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"mujian/internal/danmaku"
	"mujian/internal/proxy"
	"mujian/internal/server"
	"mujian/internal/source"
	"mujian/internal/store"
	"mujian/internal/subtitle"
)

const appVersion = "1.0.9"

// Linux build: the same local server and embedded web UI as the Windows
// build, hosted in the user's default browser. Opening the URL makes catTV
// feel like a regular desktop app while keeping the binary tiny and
// dependency-free (no WebKit/GTK runtime needed).
func main() {
	debug.SetMemoryLimit(48 << 20)
	debug.SetGCPercent(40)
	var (
		serve     = flag.Bool("serve", false, "run the local server without opening a browser")
		addr      = flag.String("addr", "", "listen address, e.g. 127.0.0.1:8799 (default: random free port)")
		token     = flag.String("token", "", "fixed session token (testing only)")
		dbgFlag   = flag.Bool("debug", false, "accepted for CLI parity with the Windows build")
		dataDir   = flag.String("data-dir", "", "override data directory")
		logFile   = flag.String("log", "", "write logs to this file")
		version   = flag.Bool("version", false, "print version and exit")
		noOpen    = flag.Bool("no-open", false, "do not launch the default browser")
		noBrowser = flag.Bool("browser", true, "open the UI in the default browser")
	)
	flag.Parse()
	_ = dbgFlag
	_ = noBrowser
	if *version {
		fmt.Println("catTV", appVersion)
		return
	}
	if *logFile != "" {
		if f, err := os.OpenFile(*logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			defer f.Close()
			log.SetOutput(io.MultiWriter(f))
		}
	}
	if *dataDir != "" {
		_ = os.Setenv("CATTV_DATA_DIR", *dataDir)
	}
	if err := runLinux(*serve, *addr, *token, *noOpen); err != nil {
		log.Println("fatal:", err)
		fmt.Fprintln(os.Stderr, "catTV 启动失败：", err)
		os.Exit(1)
	}
}

func runLinux(serve bool, addr, token string, noOpen bool) error {
	dir := store.ResolveDir()
	st, err := store.Open(dir)
	if err != nil {
		return fmt.Errorf("无法打开数据目录 %s: %w", dir, err)
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          96,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	client := &http.Client{Transport: tr}
	mgr := source.NewManager(st, client)
	px := proxy.New(st.CacheDir("images"))
	sub := subtitle.NewService(client, st.CacheDir("subtitles"))
	dm := danmaku.New(client, st.CacheDir("danmaku"), dir)
	srv := server.New(st, mgr, px, sub, dm, server.Options{Version: appVersion, Token: token})

	if _, err := srv.Start(addr); err != nil {
		return fmt.Errorf("无法启动本地服务: %w", err)
	}
	mgr.AutoSyncPresets()
	mgr.AutoAuditSources()
	mgr.WarmConnections()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}()

	if serve {
		log.Printf("catTV %s headless on %s", appVersion, srv.Addr())
		fmt.Printf("CATTV_URL=%s\nCATTV_TOKEN=%s\nMUJIAN_URL=%s\nMUJIAN_TOKEN=%s\n",
			srv.URL(false), srv.Token(), srv.URL(false), srv.Token())
		_ = os.Stdout.Sync()
	} else {
		srv.SetQuit(func() { os.Exit(0) })
		uiURL := srv.URL(true)
		fmt.Printf("catTV %s · 本地服务 %s\n", appVersion, srv.Addr())
		fmt.Printf("界面地址：%s\n", uiURL)
		if noOpen {
			fmt.Println("已指定 --no-open：请手动在浏览器中打开上面的界面地址。")
		} else if displayMissing() {
			fmt.Println("未检测到图形桌面（DISPLAY / WAYLAND_DISPLAY），请手动复制上面的地址到浏览器打开。")
		} else if err := exec.Command("xdg-open", uiURL).Start(); err != nil {
			fmt.Println("无法调用 xdg-open，请手动在浏览器中打开上面的界面地址。")
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	return nil
}

func displayMissing() bool {
	return os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == ""
}
