//go:build windows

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
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"mujian/internal/danmaku"
	"mujian/internal/proxy"
	"mujian/internal/server"
	"mujian/internal/source"
	"mujian/internal/store"
	"mujian/internal/subtitle"
)

const appVersion = "1.0.8"

var (
	user32               = windows.NewLazySystemDLL("user32.dll")
	dwmapi               = windows.NewLazySystemDLL("dwmapi.dll")
	procSetWindowLongPtr = user32.NewProc("SetWindowLongPtrW")
	procGetWindowLongPtr = user32.NewProc("GetWindowLongPtrW")
	procSetWindowPos     = user32.NewProc("SetWindowPos")
	procShowWindow       = user32.NewProc("ShowWindow")
	procMonitorFromWin   = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfo   = user32.NewProc("GetMonitorInfoW")
	procGetWindowRect    = user32.NewProc("GetWindowRect")
	procGetCursorPos     = user32.NewProc("GetCursorPos")
	procGetAsyncKeyState = user32.NewProc("GetAsyncKeyState")
	procReleaseCapture   = user32.NewProc("ReleaseCapture")
	procSendMessageW     = user32.NewProc("SendMessageW")
	procPostMessageW     = user32.NewProc("PostMessageW")
	procMessageBoxW      = user32.NewProc("MessageBoxW")
	procSetForeground    = user32.NewProc("SetForegroundWindow")
	procSetFocus         = user32.NewProc("SetFocus")
	procEnumChildWindows = user32.NewProc("EnumChildWindows")
	procGetClassNameW    = user32.NewProc("GetClassNameW")
	procDwmSetAttr       = dwmapi.NewProc("DwmSetWindowAttribute")
	procCallWindowProcW  = user32.NewProc("CallWindowProcW")
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	procCreateMutexW     = kernel32.NewProc("CreateMutexW")
)

// focusView moves keyboard focus onto the WebView2 child window. Calling
// SetFocus on the top-level frame (what fullscreen/mini toggles used to do)
// can leave focus on the frame itself, after which Space/F/L silently stop
// reaching the page until the user clicks inside the video again.
func focusView(hwnd uintptr) {
	if child := webviewChild(hwnd); child != 0 {
		_, _, _ = procSetFocus.Call(child)
		return
	}
	_, _, _ = procSetFocus.Call(hwnd)
}

// webviewChild finds the Chromium widget window hosted inside the frame.
func webviewChild(hwnd uintptr) uintptr {
	var found uintptr
	cb := syscall.NewCallback(func(child, _ uintptr) uintptr {
		var buf [64]uint16
		n, _, _ := procGetClassNameW.Call(child, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n > 0 {
			cls := syscall.UTF16ToString(buf[:n])
			if strings.HasPrefix(cls, "Chrome_WidgetWin") {
				found = child
				return 0
			}
		}
		return 1
	})
	_, _, _ = procEnumChildWindows.Call(hwnd, cb, 0)
	return found
}

// singleInstanceHandle keeps the named mutex alive for the process lifetime.
var singleInstanceHandle uintptr

// acquireSingleInstance returns false when another Obscura window already owns
// the mutex, so a second launch focuses instead of fighting over WebView2 data.
func acquireSingleInstance() bool {
	name, _ := windows.UTF16PtrFromString("Local\\catTVSingleInstance")
	h, _, err := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return true
	}
	if err == windows.ERROR_ALREADY_EXISTS {
		return false
	}
	singleInstanceHandle = h
	return true
}

const (
	gwlStyle       = ^uintptr(15) // -16
	wsPopup        = 0x80000000
	wsThickFrame   = 0x00040000
	wsMinimizeBox  = 0x00020000
	wsMaximizeBox  = 0x00010000
	wsSysMenu      = 0x00080000
	wsClipChildren = 0x02000000
	wsClipSiblings = 0x04000000
	wsVisible      = 0x10000000

	swShow     = 5
	swMinimize = 6

	swpNoSize      = 0x0001
	swpNoMove      = 0x0002
	swpNoZOrder    = 0x0004
	swpNoActivate  = 0x0010
	swpFrameChange = 0x0020
	swpShowWindow  = 0x0040

	monitorDefaultToNearest = 2
	wmNCLButtonDown         = 0x00A1
	wmClose                 = 0x0010
	htCaption               = 2
	vkLButton               = 0x01
	wmActivate              = 0x0006
	waInactive              = 0

	gwlpWndProc    = ^uintptr(3) // -4
	wmNCCalcSize   = 0x0083
	wmEraseBkgnd   = 0x0014
	dwmwaCorner    = 33
	dwmwaBorder    = 34
	dwmColorNone   = 0xFFFFFFFE
	hwndTopmost    = ^uintptr(0) // (HWND)-1
	hwndNotTopmost = ^uintptr(1) // (HWND)-2
)

// framelessProc makes the client area cover the whole window (no white DWM
// frame around the page) while WS_THICKFRAME still provides resize borders.
var (
	prevWndProc uintptr
	currentWin  *winCtrl
)

func framelessProc(hwnd, msg, wp, lp uintptr) uintptr {
	switch msg {
	case wmNCCalcSize:
		if wp != 0 {
			return 0
		}
	case wmEraseBkgnd:
		return 1
	case wmActivate:
		// Fullscreen keeps the top z-order (so it covers the taskbar) only
		// while it is the active window. Unless the user pinned the window,
		// switching to another app drops topmost so the player never stays
		// glued above everything.
		if c := currentWin; c != nil && c.hwnd == hwnd && c.isFull.Load() && !c.isMini.Load() && !c.isTop.Load() {
			if wp&0xFFFF == waInactive {
				_, _, _ = procSetWindowPos.Call(c.hwnd, hwndNotTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
			} else {
				_, _, _ = procSetWindowPos.Call(c.hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
			}
		}
	}
	r, _, _ := procCallWindowProcW.Call(prevWndProc, hwnd, msg, wp, lp)
	// Whenever the frame becomes active again (taskbar click, Alt+Tab, bring
	// to front, modal-less switch back), hand keyboard focus to the WebView
	// child on the UI thread. Otherwise focus can stay on the frame and every
	// shortcut silently stops working until the page is clicked again.
	if msg == wmActivate && wp&0xFFFF != waInactive {
		focusView(hwnd)
	}
	return r
}

type rect struct{ Left, Top, Right, Bottom int32 }

func (r rect) width() int32  { return r.Right - r.Left }
func (r rect) height() int32 { return r.Bottom - r.Top }

type monitorInfo struct {
	CbSize    uint32
	RcMonitor rect
	RcWork    rect
	DwFlags   uint32
}

type point struct{ X, Y int32 }

// winCtrl implements server.WindowController on top of a frameless WebView2 window.
type winCtrl struct {
	wv     webview2.WebView
	hwnd   uintptr
	style  uintptr
	frame  rect
	mu     sync.Mutex
	isMax    bool
	isFull   atomic.Bool
	isMini   atomic.Bool
	isTop    atomic.Bool
	dragging atomic.Bool
}

func newWinCtrl(wv webview2.WebView) *winCtrl {
	c := &winCtrl{wv: wv, hwnd: uintptr(wv.Window())}
	c.style = wsPopup | wsThickFrame | wsMinimizeBox | wsMaximizeBox | wsSysMenu | wsClipChildren | wsClipSiblings | wsVisible
	_, _, _ = procSetWindowLongPtr.Call(c.hwnd, gwlStyle, c.style)
	// Subclass the window so WM_NCCALCSIZE reports zero non-client area: the
	// page then fills the entire window and no frame/background strip (the
	// white line above the titlebar) can show through.
	wndProc := syscall.NewCallback(framelessProc)
	if old, _, _ := procSetWindowLongPtr.Call(c.hwnd, gwlpWndProc, wndProc); old != 0 {
		prevWndProc = old
	}
	_, _, _ = procSetWindowPos.Call(c.hwnd, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpFrameChange|swpShowWindow)
	// Windows 11 rounded corners (ignored on Windows 10) and no outer border line.
	pref := int32(2)
	_, _, _ = procDwmSetAttr.Call(c.hwnd, dwmwaCorner, uintptr(unsafe.Pointer(&pref)), 4)
	none := int32(-2) // DWMWA_COLOR_NONE (0xFFFFFFFE)
	_, _, _ = procDwmSetAttr.Call(c.hwnd, dwmwaBorder, uintptr(unsafe.Pointer(&none)), 4)
	c.saveFrame()
	currentWin = c
	return c
}

// Window actions run directly from the HTTP handler goroutine: Win32 window
// calls are safe from any thread, and skipping the WebView2 dispatch keeps
// them instant (the dispatch path could stall up to 900 ms when the page
// thread was busy, which made rapid pin / fullscreen clicks feel dead).
// focusViewAsync hands keyboard focus back to the WebView child on the UI
// thread. SetFocus from an HTTP handler goroutine is silently ignored by
// Windows (a thread may only focus windows it created), which left shortcuts
// dead after fullscreen / mini toggles and window refocus until the user
// clicked inside the page again.
func (c *winCtrl) focusViewAsync() {
	c.wv.Dispatch(func() { focusView(c.hwnd) })
}

func (c *winCtrl) currentRect() rect {
	var r rect
	_, _, _ = procGetWindowRect.Call(c.hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

func (c *winCtrl) saveFrame() {
	if r := c.currentRect(); r.width() > 100 && r.height() > 100 {
		c.frame = r
	}
}

func (c *winCtrl) monitor(work bool) (rect, bool) {
	hm, _, _ := procMonitorFromWin.Call(c.hwnd, monitorDefaultToNearest)
	mi := monitorInfo{CbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
	ok, _, _ := procGetMonitorInfo.Call(hm, uintptr(unsafe.Pointer(&mi)))
	if ok == 0 {
		return rect{}, false
	}
	if work {
		return mi.RcWork, true
	}
	return mi.RcMonitor, true
}

func (c *winCtrl) place(r rect, flags uintptr) {
	_, _, _ = procSetWindowPos.Call(c.hwnd, 0, uintptr(r.Left), uintptr(r.Top), uintptr(r.width()), uintptr(r.height()), flags)
}

func (c *winCtrl) Minimize() {
	_, _, _ = procShowWindow.Call(c.hwnd, swMinimize)
}

func (c *winCtrl) ToggleMaximize() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.isFull.Load() || c.isMini.Load() {
		return false
	}
	if c.isMax {
		c.isMax = false
		c.place(c.frame, swpNoZOrder|swpFrameChange|swpShowWindow)
	} else {
		if r := c.currentRect(); r.width() > 100 && r.height() > 100 {
			c.frame = r
		}
		if work, ok := c.monitor(true); ok {
			c.isMax = true
			c.place(work, swpNoZOrder|swpFrameChange|swpShowWindow)
		}
	}
	return c.isMax
}

func (c *winCtrl) Maximized() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.isMax
}

func (c *winCtrl) Fullscreen() bool { return c.isFull.Load() }

// ToggleMini switches between the normal window and a compact always-on-top
// thumbnail window placed in the bottom-right corner of the work area. The
// page receives /api/window/mini and switches to its compact player layout.
func (c *winCtrl) ToggleMini() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.isMini.Load() {
		z := uintptr(hwndNotTopmost)
		if c.isTop.Load() {
			z = hwndTopmost
		}
		_, _, _ = procSetWindowPos.Call(c.hwnd, z, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		c.isMini.Store(false)
		c.place(c.frame, swpNoZOrder|swpFrameChange|swpShowWindow)
		_, _, _ = procSetForeground.Call(c.hwnd)
		c.focusViewAsync()
		return false
	}
	if c.isFull.Load() {
		_, _, _ = procSetWindowPos.Call(c.hwnd, hwndNotTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		c.isFull.Store(false)
		_, _, _ = procSetWindowLongPtr.Call(c.hwnd, gwlStyle, c.style)
	}
	c.isMax = false
	if r := c.currentRect(); r.width() > 100 && r.height() > 100 {
		c.frame = r
	}
	if work, ok := c.monitor(true); ok {
		w, h := int32(460), int32(272)
		margin := int32(28)
		x, y := work.Right-w-margin, work.Bottom-h-margin
		if x < work.Left {
			x = work.Left
		}
		if y < work.Top {
			y = work.Top
		}
		c.isMini.Store(true)
		_, _, _ = procSetWindowPos.Call(c.hwnd, hwndTopmost, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpShowWindow)
		_, _, _ = procSetForeground.Call(c.hwnd)
		c.focusViewAsync()
	}
	return c.isMini.Load()
}

func (c *winCtrl) Mini() bool { return c.isMini.Load() }

// Bounds reports the window rectangle in physical screen pixels.
func (c *winCtrl) Bounds() (int, int, int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.currentRect()
	return int(r.Left), int(r.Top), int(r.width()), int(r.height())
}

// MoveTo repositions the normal window while the page drags the titlebar.
// Maximized / fullscreen / mini windows ignore the request.
func (c *winCtrl) MoveTo(x, y int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.isFull.Load() || c.isMini.Load() || c.isMax {
		return false
	}
	r := c.currentRect()
	w, h := r.width(), r.height()
	if w <= 0 || h <= 0 {
		return false
	}
	_, _, _ = procSetWindowPos.Call(c.hwnd, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoSize|swpNoZOrder|swpNoActivate)
	c.frame = rect{Left: int32(x), Top: int32(y), Right: int32(x) + w, Bottom: int32(y) + h}
	return true
}

// ToggleTop pins the window above other applications (always-on-top).
// Off by default: the player only stays above other windows when the user
// presses the pin button (or while it is in mini / fullscreen mode).
func (c *winCtrl) ToggleTop() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.isTop.Store(!c.isTop.Load())
	top := c.isTop.Load()
	if top || c.isFull.Load() || c.isMini.Load() {
		_, _, _ = procSetWindowPos.Call(c.hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	} else {
		_, _, _ = procSetWindowPos.Call(c.hwnd, hwndNotTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	}
	return top
}

func (c *winCtrl) Top() bool { return c.isTop.Load() }

func (c *winCtrl) ToggleFullscreen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.isMini.Load() {
		// Snap back to the normal window before attempting fullscreen.
		_, _, _ = procSetWindowPos.Call(c.hwnd, hwndNotTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		c.isMini.Store(false)
		c.place(c.frame, swpNoZOrder|swpFrameChange|swpShowWindow)
	}
	if c.isFull.Load() {
		// Leave topmost first so the restored window can sit under others
		// — unless the user explicitly pinned it.
		z := uintptr(hwndNotTopmost)
		if c.isTop.Load() {
			z = hwndTopmost
		}
		_, _, _ = procSetWindowPos.Call(c.hwnd, z, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		c.isFull.Store(false)
		_, _, _ = procSetWindowLongPtr.Call(c.hwnd, gwlStyle, c.style)
		c.place(c.frame, swpNoZOrder|swpFrameChange|swpShowWindow)
		_, _, _ = procSetForeground.Call(c.hwnd)
		c.focusViewAsync()
		return false
	}
	if !c.isMax {
		if r := c.currentRect(); r.width() > 100 && r.height() > 100 {
			c.frame = r
		}
	}
	if mon, ok := c.monitor(false); ok {
		c.isFull.Store(true)
		c.isMax = false
		fullStyle := uintptr(wsPopup | wsVisible | wsClipChildren | wsClipSiblings)
		_, _, _ = procSetWindowLongPtr.Call(c.hwnd, gwlStyle, fullStyle)
		c.place(mon, swpNoZOrder|swpFrameChange|swpShowWindow)
		// Own the foreground so keyboard shortcuts keep reaching the page
		// while fullscreen (otherwise Esc/F appear dead). Fullscreen covers
		// the taskbar while active; WM_ACTIVATE drops topmost when the user
		// switches away, unless the window was explicitly pinned.
		_, _, _ = procSetWindowPos.Call(c.hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
		_, _, _ = procSetForeground.Call(c.hwnd)
		c.focusViewAsync()
	}
	return c.isFull.Load()
}

func (c *winCtrl) StartDrag() {
	// Move the window with the mouse cursor until the left button is released.
	// WebView2 keeps mouse capture in its own process, so neither
	// -webkit-app-region nor a synthesized WM_NCLBUTTONDOWN moves the frame;
	// a per-pointermove HTTP round trip also stalls whenever the page or the
	// local connection is busy (the "sometimes draggable" report). A short
	// native loop polling the cursor is independent of the page and the
	// network, so dragging behaves the same every time.
	if c.isFull.Load() || c.isMini.Load() {
		return
	}
	if !c.dragging.CompareAndSwap(false, true) {
		return
	}
	defer c.dragging.Store(false)

	var p0 point
	if r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&p0))); r == 0 {
		return
	}
	c.mu.Lock()
	if c.isMax {
		// Native title bars restore a maximized window under the cursor on
		// drag; do the same so a maximized window can be dragged too.
		c.isMax = false
		fr := c.frame
		if fr.width() < 240 || fr.height() < 180 {
			fr = rect{Left: 0, Top: 0, Right: 1280, Bottom: 820}
		}
		w, h := fr.width(), fr.height()
		x := int(p0.X) - int(w)/2
		y := int(p0.Y) - 10
		if y < 0 {
			y = 0
		}
		restored := rect{Left: int32(x), Top: int32(y), Right: int32(x) + w, Bottom: int32(y) + h}
		c.frame = restored
		c.place(restored, swpNoZOrder|swpFrameChange|swpShowWindow)
	}
	cur := c.currentRect()
	c.mu.Unlock()
	if cur.width() < 100 || cur.height() < 100 {
		return
	}
	x0, y0 := cur.Left, cur.Top
	w, h := cur.width(), cur.height()
	sx, sy := p0.X, p0.Y
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		state, _, _ := procGetAsyncKeyState.Call(vkLButton)
		if state&0x8000 == 0 {
			break // button released
		}
		var p point
		if r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&p))); r != 0 {
			dx, dy := p.X-sx, p.Y-sy
			c.mu.Lock()
			if !c.isFull.Load() && !c.isMini.Load() {
				next := rect{Left: x0 + dx, Top: y0 + dy, Right: x0 + dx + w, Bottom: y0 + dy + h}
				if next != c.frame {
					c.frame = next
					c.place(next, swpNoSize|swpNoZOrder|swpNoActivate)
				}
			}
			c.mu.Unlock()
		}
		time.Sleep(8 * time.Millisecond)
	}
	c.focusViewAsync()
}

func (c *winCtrl) Close() {
	// Post WM_CLOSE straight to the frame window. go-webview2 destroys the
	// window on WM_CLOSE and its WM_DESTROY handler quits the message loop, so
	// this exits cleanly without relying on the UI-thread dispatch queue (which
	// could be dropped while the page thread was busy — leaving the X dead).
	// A watchdog force-exits a few seconds later in case the message loop is
	// already wedged, so pressing X always closes the app.
	_, _, _ = procPostMessageW.Call(c.hwnd, wmClose, 0, 0)
	go func() {
		time.Sleep(4 * time.Second)
		os.Exit(0)
	}()
}

func messageBox(title, text string) {
	t, _ := windows.UTF16PtrFromString(title)
	m, _ := windows.UTF16PtrFromString(text)
	_, _, _ = procMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
}

func webView2Version() string {

	for _, key := range []string{
		`SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`,
		`SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`,
	} {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, key, registry.QUERY_VALUE)
		if err == nil {
			v, _, verr := k.GetStringValue("pv")
			_ = k.Close()
			if verr == nil && v != "" {
				return v
			}
		}
	}
	return ""
}

// findEdgeExe locates the system Microsoft Edge browser. Edge ships with
// Windows 10/11, so it is the natural zero-install fallback host when the
// WebView2 runtime is missing (LTSC, stripped images, old builds).
func findEdgeExe() string {
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`, registry.QUERY_VALUE); err == nil {
		v, _, verr := k.GetStringValue("")
		_ = k.Close()
		if verr == nil && v != "" {
			if _, statErr := os.Stat(v); statErr == nil {
				return v
			}
		}
	}
	prog := func(env string) string { p := os.Getenv(env); if p == "" { return "" }; return p }
	for _, p := range []string{
		filepath.Join(prog("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(prog("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(prog("LOCALAPPDATA"), "Microsoft", "Edge", "Application", "msedge.exe"),
	} {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// runEdgeApp opens the UI in a dedicated Edge `--app` window (no address
// bar, taskbar icon, its own profile dir). It returns when that window is
// closed; the deferred server shutdown then ends the process. Window
// controls (pin / mini / native fullscreen) are unavailable in this mode —
// the page already degrades them to informational toasts.
func runEdgeApp(srv *server.Server, dir string) error {
	edge := findEdgeExe()
	if edge == "" {
		return fmt.Errorf("未检测到 WebView2 运行时，也没有找到 Microsoft Edge。请安装 WebView2 Runtime 后重试，或运行 catTV --serve 用浏览器访问")
	}
	profile := filepath.Join(dir, "edge-app")
	if err := os.MkdirAll(profile, 0o755); err != nil {
		profile = dir
	}
	cmd := exec.Command(edge,
		"--app="+srv.URL(true),
		"--user-data-dir="+profile,
		"--window-size=1380,880",
		"--no-first-run",
		"--no-default-browser-check",
	)
	log.Printf("webview2 runtime unavailable: opening Edge app window (%s)", edge)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("无法启动 Edge： %v", err)
	}
	messageBox("catTV", "未检测到 WebView2 运行时，已改用 Edge 窗口运行。\n窗口置顶 / 迷你小窗在此模式不可用；安装 Microsoft Edge WebView2 Runtime 后可获得完整体验。")
	_ = cmd.Wait()
	return nil
}

func newWebView(dataPath string, debug bool) (wv webview2.WebView) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("webview2 init panic: %v", r)
			wv = nil
		}
	}()
	return webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     debug,
		AutoFocus: true,
		DataPath:  dataPath,
		WindowOptions: webview2.WindowOptions{
			Title: "catTV", Width: 1380, Height: 880, Center: true,
		},
	})
}

func main() {
	runtime.LockOSThread()
	// Keep the resident footprint low and predictable: soft 32 MiB Go heap
	// ceiling and a slightly more eager GC. The heavy lifting (decoding,
	// rendering) happens in WebView2, so the Go side stays tiny.
	debug.SetMemoryLimit(24 << 20)
	debug.SetGCPercent(35)
	var (
		serve   = flag.Bool("serve", false, "run headless local server without a window")
		addr    = flag.String("addr", "", "listen address, e.g. 127.0.0.1:8799 (default: random free port)")
		token   = flag.String("token", "", "fixed session token (testing only)")
		debug   = flag.Bool("debug", false, "enable WebView2 devtools and context menu")
		dataDir = flag.String("data-dir", "", "override data directory")
		logFile = flag.String("log", "", "write logs to this file")
		version = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()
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
		_ = os.Setenv("MUJIAN_DATA_DIR", *dataDir)
	}
	if err := run(*serve, *addr, *token, *debug); err != nil {
		log.Println("fatal:", err)
		if !*serve {
			messageBox("catTV", "启动失败：\n"+err.Error())
		}
		os.Exit(1)
	}
}

func run(serve bool, addr, token string, debug bool) error {
	dir := store.ResolveDir()
	st, err := store.Open(dir)
	if err != nil {
		return fmt.Errorf("无法打开数据目录 %s: %w", dir, err)
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          48,
		MaxIdleConnsPerHost:   16,
		// Catalogue searches reuse the TLS connections that home/browse just
		// opened. A 20 s idle timeout meant the first search almost always paid
		// a fresh DNS+TCP+TLS handshake for every source (0.3–0.8 s each).
		IdleConnTimeout:       120 * time.Second,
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
	// Pull the bundled VOD/live pack in the background on first launch or when
	// the pack version changes; the UI polls /api/presets/status and refreshes.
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
		fmt.Printf("MUJIAN_URL=%s\nMUJIAN_TOKEN=%s\n", srv.URL(false), srv.Token())
		os.Stdout.Sync()
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		<-ctx.Done()
		return nil
	}

	// In-app update: the server swaps the downloaded build in place and then
	// ends this process so the helper script can replace the file and relaunch.
	srv.SetQuit(func() { os.Exit(0) })

	if os.Getenv("CATTV_MULTI") == "" && !acquireSingleInstance() {
		messageBox("catTV", "catTV已经在运行。\n请在任务栏中切换到已打开的窗口。")
		return nil
	}

	// Allow autoplay after explicit user action and avoid throttling audio when
	// the window is in the background. Must be set before WebView2 starts.
	// Autoplay + no background throttling, plus footprint trimming: a single
	// renderer process, no background networking/sync/updater, small disk and
	// media caches and a tighter V8 old-space cap keep msedgewebview2.exe
	// children and the %LOCALAPPDATA% cache comfortably small.
	// Keep only flags that directly affect playback behaviour. Long lists of
	// Chromium switches caused some WebView2 runtime builds to crash while
	// starting the browser process, and the memory savings were marginal
	// compared to keeping the renderer alive on every machine.
	args := []string{
		"--autoplay-policy=no-user-gesture-required",
		"--disable-background-timer-throttling",
		"--disable-renderer-backgrounding",
		"--disable-backgrounding-occluded-windows",
		"--disk-cache-size=33554432",
	}
	if prev := os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS"); prev != "" {
		args = append(args, prev)
	}
	_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", strings.Join(args, " "))

	dataPath := filepath.Join(dir, "webview2")
	if base, err := os.UserCacheDir(); err == nil && base != "" && os.Getenv("MUJIAN_DATA_DIR") == "" && os.Getenv("CATTV_DATA_DIR") == "" {
		dataPath = filepath.Join(base, "catTV", "WebView2")
	}
	// WebView2 rejects a relative user-data folder (the page silently stays
	// blank), so resolve the folder to an absolute path first.
	if abs, err := filepath.Abs(dataPath); err == nil {
		dataPath = abs
	}
	_ = os.MkdirAll(dataPath, 0o755)

	log.Printf("webview2: creating (data=%s)", dataPath)
	var wv webview2.WebView
	// Pre-check the runtime so a missing install fails fast into the Edge
	// fallback instead of surfacing as a blank window plus a 15s watchdog.
	if ver, verr := webviewloader.GetInstalledVersion(); verr == nil && strings.TrimSpace(ver) == "" {
		log.Printf("webview2: runtime not installed")
	} else {
		wv = newWebView(dataPath, debug)
		if wv == nil {
			// Some WebView2 runtimes reject one of the optional browser switches.
			// Retry once with the stock environment so the app still opens.
			log.Printf("webview2: tuned init failed, retrying with default arguments")
			_ = os.Unsetenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS")
			time.Sleep(250 * time.Millisecond)
			wv = newWebView(dataPath, debug)
		}
	}
	if wv == nil {
		// Zero-install fallback: open the UI in an Edge --app window.
		return runEdgeApp(srv, dir)
	}
	log.Printf("webview2: ready")
	ctrl := newWinCtrl(wv)
	srv.SetWindow(ctrl, webView2Version())
	wv.Navigate(srv.URL(true))
	// If WebView2 fails to start, go-webview2 waits forever in its message
	// loop and the user only sees an empty window. Watch for the first request
	// and show an actionable message instead of hanging silently.
	go func() {
		time.Sleep(15 * time.Second)
		if !srv.Alive() {
			messageBox("catTV · WebView2", "页面没有响应。请安装或修复 Microsoft Edge WebView2 Runtime，关闭其它占用同一数据目录的窗口后重试；如果仍不行，可运行 `catTV-1.0.0-windows-x64.exe --serve` 用浏览器访问。")
			os.Exit(1)
		}
	}()
	wv.Run()
	return nil
}
