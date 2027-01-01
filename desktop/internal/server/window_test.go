package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeWindow struct {
	moveX, moveY   int
	moves          int
	refuse         bool
	bx, by, bw, bh int
}

func (f *fakeWindow) Minimize()                    {}
func (f *fakeWindow) ToggleMaximize() bool         { return false }
func (f *fakeWindow) Close()                       {}
func (f *fakeWindow) StartDrag()                   {}
func (f *fakeWindow) ToggleFullscreen() bool       { return false }
func (f *fakeWindow) Maximized() bool              { return false }
func (f *fakeWindow) Fullscreen() bool             { return false }
func (f *fakeWindow) ToggleMini() bool             { return false }
func (f *fakeWindow) Mini() bool                   { return false }
func (f *fakeWindow) ToggleTop() bool              { return false }
func (f *fakeWindow) Top() bool                    { return false }
func (f *fakeWindow) Bounds() (int, int, int, int) { return f.bx, f.by, f.bw, f.bh }
func (f *fakeWindow) MoveTo(x, y int) bool {
	if f.refuse {
		return false
	}
	f.moveX, f.moveY = x, y
	f.moves++
	return true
}

func TestApiWindowMove(t *testing.T) {
	fw := &fakeWindow{bx: 30, by: 40, bw: 1380, bh: 880}
	s := &Server{opt: Options{Window: fw}}

	req := httptest.NewRequest(http.MethodPost, "/api/window/move", strings.NewReader(`{"x":240,"y":170}`))
	rec := httptest.NewRecorder()
	s.apiWindow(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if fw.moves != 1 || fw.moveX != 240 || fw.moveY != 170 {
		t.Fatalf("MoveTo calls=%d pos=(%d,%d), want 1 (240,170)", fw.moves, fw.moveX, fw.moveY)
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["ok"] != true || resp["moved"] != true {
		t.Fatalf("unexpected response: %v", resp)
	}

	// Refused move (maximized window) still answers 200 with moved=false.
	fw.refuse = true
	req = httptest.NewRequest(http.MethodPost, "/api/window/move", strings.NewReader(`{"x":1,"y":2}`))
	rec = httptest.NewRecorder()
	s.apiWindow(rec, req)
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if rec.Code != http.StatusOK || resp["moved"] != false {
		t.Fatalf("refused move: status=%d resp=%v", rec.Code, resp)
	}

	// Malformed JSON is rejected without touching the window.
	req = httptest.NewRequest(http.MethodPost, "/api/window/move", strings.NewReader(`not-json`))
	rec = httptest.NewRecorder()
	s.apiWindow(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad body status = %d, want 400", rec.Code)
	}
	if fw.moves != 1 {
		t.Fatalf("malformed request moved the window")
	}
}

func TestApiWindowStateIncludesBounds(t *testing.T) {
	fw := &fakeWindow{bx: 30, by: 40, bw: 1380, bh: 880}
	s := &Server{opt: Options{Window: fw}}
	req := httptest.NewRequest(http.MethodPost, "/api/window/state", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	s.apiWindow(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var resp struct {
		OK     bool `json:"ok"`
		X      int  `json:"x"`
		Y      int  `json:"y"`
		Width  int  `json:"width"`
		Height int  `json:"height"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.X != 30 || resp.Y != 40 || resp.Width != 1380 || resp.Height != 880 {
		t.Fatalf("unexpected state: %+v", resp)
	}
}
