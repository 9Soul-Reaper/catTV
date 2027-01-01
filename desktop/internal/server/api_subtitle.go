package server

import (
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"strings"
	"unicode/utf8"

	"mujian/internal/subtitle"
)

func (s *Server) apiSubtitleSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var q subtitle.Query
	if err := decodeJSON(r, &q); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := s.st.Settings().Subtitle
	// A key is optional: without one, search falls back to the keyless
	// community provider inside the subtitle service.
	if len(q.Languages) == 0 {
		q.Languages = cfg.Languages
	}
	if q.Threshold <= 0 {
		q.Threshold = cfg.Threshold
	}
	cands, _, err := s.sub.Search(r.Context(), q, cfg)
	if err != nil {
		msg := err.Error()
		writeJSON(w, http.StatusOK, map[string]any{"configured": true, "candidates": []any{}, "autoId": "", "message": msg})
		return
	}
	autoID := ""
	if len(cands) > 0 && cands[0].Auto {
		autoID = cands[0].ID
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"configured": true, "candidates": cands, "autoId": autoID,
		"threshold": q.Threshold, "message": "",
	})
}

func (s *Server) apiSubtitleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in struct {
		FileID   string `json:"fileId"`
		FileName string `json:"fileName"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(in.FileID) == "" {
		writeErr(w, http.StatusBadRequest, "缺少字幕 fileId")
		return
	}
	cfg := s.st.Settings().Subtitle
	id, err := s.sub.Download(r.Context(), in.FileID, in.FileName, cfg)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, subtitle.ErrNotConfigured) {
			status = http.StatusBadRequest
		}
		writeErr(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "url": "/api/subtitles/file/" + id + ".vtt"})
}

func (s *Server) apiSubtitleFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/subtitles/file/")
	name = strings.TrimSuffix(name, ".vtt")
	p, ok := s.sub.VTTPath(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(raw)
}

func (s *Server) apiSubtitleConvert(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in struct {
		FileName string `json:"fileName"`
		Content  string `json:"contentBase64"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	raw, err := base64.StdEncoding.DecodeString(in.Content)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "字幕内容不是有效的 base64")
		return
	}
	if len(raw) > 8<<20 {
		writeErr(w, http.StatusRequestEntityTooLarge, "字幕文件超过 8 MiB")
		return
	}
	vtt, err := subtitle.ToVTT(raw, in.FileName)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !utf8.ValidString(vtt) {
		writeErr(w, http.StatusBadRequest, "字幕编码无法识别")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "vtt": vtt})
}
