package server

import (
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"mujian/internal/danmaku"
	"mujian/internal/source"
)

func (s *Server) apiRanks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	boards, at := s.mgr.Ranks(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"boards": boards, "updatedAt": at.Unix(), "took": time.Since(at).Milliseconds(),
	})
}

func (s *Server) apiDanmakuImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in struct {
		Key           string `json:"key"`
		FileName      string `json:"fileName"`
		ContentBase64 string `json:"contentBase64"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.ContentBase64))
	if err != nil || len(raw) == 0 {
		writeErr(w, http.StatusBadRequest, "弹幕文件内容无效")
		return
	}
	n, err := s.dm.ImportFile(in.Key, in.FileName, raw)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "imported": n, "items": s.dm.Local(in.Key)})
}

// apiDanmakuCandidates returns the online danmaku sources matching a title so
// the player can offer a 弹幕源 picker instead of a single automatic match.
func (s *Server) apiDanmakuCandidates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req danmaku.FetchRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := s.st.Settings().Danmaku
	list := s.dm.Candidates(r.Context(), req, cfg)
	if list == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "candidates": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "candidates": list})
}

func (s *Server) apiDanmakuFetch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req danmaku.FetchRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := s.st.Settings().Danmaku
	res := s.dm.Fetch(r.Context(), req, cfg)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) apiDanmakuLocal(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		writeErr(w, http.StatusBadRequest, "缺少 key")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"items": s.dm.Local(key), "key": key})
	case http.MethodDelete:
		if err := s.dm.ClearLocal(key); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) apiDanmakuSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in struct {
		Key   string  `json:"key"`
		Text  string  `json:"text"`
		Mode  int     `json:"mode"`
		Color string  `json:"color"`
		Size  int     `json:"size"`
		Time  float64 `json:"time"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	item, err := s.dm.Send(in.Key, in.Text, in.Mode, in.Color, in.Size, in.Time)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item": item, "count": len(s.dm.Local(in.Key))})
}

func (s *Server) apiPresetStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": s.mgr.PresetStatus(), "presetVersion": source.PresetVersion,
		"sources": s.mgr.Sources(), "configs": s.mgr.SourceConfigs(),
	})
}

func (s *Server) apiPresetSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.mgr.StartPresetSync(true)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": s.mgr.PresetStatus()})
}

func (s *Server) apiPresetCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"catalog": source.PresetCatalog(), "status": s.mgr.PresetStatus()})
}
