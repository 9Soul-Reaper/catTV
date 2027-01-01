//go:build windows

package main

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	testUser32         = windows.NewLazySystemDLL("user32.dll")
	procCreateWindowEx = testUser32.NewProc("CreateWindowExW")
	procDestroyWindow  = testUser32.NewProc("DestroyWindow")
	procIsWindow       = testUser32.NewProc("IsWindow")
)

func newTestWindow(t *testing.T, x, y, w, h int) uintptr {
	t.Helper()
	cls, _ := windows.UTF16PtrFromString("STATIC")
	title, _ := windows.UTF16PtrFromString("cattv-move-test")
	const wsOverlappedWindow = 0x00CF0000
	hwnd, _, err := procCreateWindowEx.Call(0,
		uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)),
		wsOverlappedWindow, uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		0, 0, 0, 0)
	if hwnd == 0 {
		t.Fatalf("CreateWindowEx failed: %v", err)
	}
	t.Cleanup(func() { _, _, _ = procDestroyWindow.Call(hwnd) })
	return hwnd
}

func TestWinCtrlMoveToAndBounds(t *testing.T) {
	hwnd := newTestWindow(t, 100, 120, 420, 320)
	c := &winCtrl{hwnd: hwnd}
	c.frame = rect{Left: 100, Top: 120, Right: 520, Bottom: 440}

	x, y, w, h := c.Bounds()
	if x != 100 || y != 120 || w != 420 || h != 320 {
		t.Fatalf("Bounds() = (%d,%d,%d,%d), want (100,120,420,320)", x, y, w, h)
	}

	if ok := c.MoveTo(240, 170); !ok {
		t.Fatal("MoveTo returned false for a normal window")
	}
	x, y, w, h = c.Bounds()
	if x != 240 || y != 170 || w != 420 || h != 320 {
		t.Fatalf("after MoveTo Bounds() = (%d,%d,%d,%d), want (240,170,420,320)", x, y, w, h)
	}
	if c.frame.Left != 240 || c.frame.Top != 170 {
		t.Fatalf("frame not updated: %+v", c.frame)
	}

	// Dragging a maximized / fullscreen / mini window must be ignored.
	c.mu.Lock()
	c.isMax = true
	c.mu.Unlock()
	if c.MoveTo(10, 10) {
		t.Fatal("MoveTo must be refused while maximized")
	}
	c.mu.Lock()
	c.isMax = false
	c.mu.Unlock()
	c.isFull.Store(true)
	if c.MoveTo(10, 10) {
		t.Fatal("MoveTo must be refused while fullscreen")
	}
	c.isFull.Store(false)
	c.isMini.Store(true)
	if c.MoveTo(10, 10) {
		t.Fatal("MoveTo must be refused while mini")
	}
	c.isMini.Store(false)

	x, y, _, _ = c.Bounds()
	if x != 240 || y != 170 {
		t.Fatalf("window moved during refused calls: (%d,%d)", x, y)
	}
}
