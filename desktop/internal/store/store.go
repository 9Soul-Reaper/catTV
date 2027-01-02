package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"mujian/internal/model"
)

// Store keeps state.json, library and settings in a single atomic document.
type Store struct {
	mu       sync.RWMutex
	dir      string
	file     string
	State    model.State
	readOnly bool
}

// DefaultState returns sane first-run preferences.
func DefaultState() model.State {
	return model.State{
		Version: 1,
		Settings: model.Settings{
			Theme:           "dark",
			Accent:          "cinnabar",
			Glass:           1.0,
			ReduceMotion:    false,
			PosterProxy:     true,
			SearchTimeoutMs: 2200,
			Concurrency:     40,
			AdWarn:          model.AdWarnSettings{Enabled: true, Seconds: 8, IntervalMin: 10},
			Subtitle: model.SubtitleSettings{
				Auto:         true,
				AutoDownload: true,
				Languages:    []string{"zh-cn", "zh-tw", "en"},
				Threshold:    55,
				UserAgent:    "catTV/1.0",
			},
			Danmaku: model.DanmakuSettings{
				Enabled:    true,
				Opacity:    0.86,
				FontSize:   24,
				Speed:      1.0,
				Scroll:     true,
				Top:        true,
				Bottom:     true,
				BlockWords: []string{},
				Bilibili:   true,
			},
			Player: model.PlayerSettings{Speed: 1.0, AutoNext: true, Volume: 0.9},
			Skip:   model.SkipSettings{Enabled: true, IntroSec: 90, OutroSec: 60, Smart: true},
		},
		Library: model.Library{
			Favorites: []model.MediaItem{},
			History:   map[string]model.HistoryEntry{},
			Searches:  []string{},
		},
		Sources: []model.SourceConfig{},
	}
}

// ResolveDir picks the data directory. CATTV_DATA_DIR / MUJIAN_DATA_DIR
// make tests hermetic. Installs from before the rename keep using their
// existing %APPDATA%\Obscura folder so favourites and settings survive.
func ResolveDir() string {
	for _, env := range []string{"CATTV_DATA_DIR", "LUMEN_DATA_DIR", "MUJIAN_DATA_DIR"} {
		if d := strings.TrimSpace(os.Getenv(env)); d != "" {
			return d
		}
	}
	if d, err := os.UserConfigDir(); err == nil && d != "" {
		next := filepath.Join(d, "catTV")
		if _, err := os.Stat(next); err == nil {
			return next
		}
		// Keep using an existing folder from an earlier release so
		// favourites, history and sources survive the rename.
		for _, legacyName := range []string{"Lumen", "Shizhen", "Obscura"} {
			legacy := filepath.Join(d, legacyName)
			if _, err := os.Stat(legacy); err == nil {
				return legacy
			}
		}
		return next
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), "data")
	}
	return "data"
}

// Open loads state from dir, creating it if needed.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, file: filepath.Join(dir, "state.json"), State: DefaultState()}
	raw, err := os.ReadFile(s.file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, s.Save()
		}
		return s, err
	}
	if err := json.Unmarshal(raw, &s.State); err != nil {
		// Keep a copy of the broken file, then start clean instead of bricking startup.
		_ = os.WriteFile(s.file+".broken", raw, 0o644)
		s.State = DefaultState()
		return s, s.Save()
	}
	s.migrate()
	return s, nil
}

func (s *Store) migrate() {
	d := DefaultState()
	if s.State.Settings.Theme == "" || s.State.Settings.Theme == "system" {
		// v1.1: the product moved to a cinema-dark default; treat the old
		// "system" placeholder as "not chosen yet" and migrate once.
		s.State.Settings.Theme = d.Settings.Theme
	}
	if s.State.Settings.Accent == "" {
		s.State.Settings.Accent = d.Settings.Accent
	}
	if s.State.Settings.Glass <= 0 || s.State.Settings.Glass > 1.6 {
		s.State.Settings.Glass = 1.0
	}
	if s.State.Settings.AdWarn.Seconds <= 0 || s.State.Settings.AdWarn.Seconds > 60 {
		s.State.Settings.AdWarn.Seconds = 8
	}
	if s.State.Settings.AdWarn.IntervalMin <= 0 {
		s.State.Settings.AdWarn.IntervalMin = 10
	}
	if len(s.State.Settings.Subtitle.Languages) == 0 {
		s.State.Settings.Subtitle.Languages = d.Settings.Subtitle.Languages
	}
	if s.State.Settings.Subtitle.Threshold < 20 || s.State.Settings.Subtitle.Threshold > 95 {
		s.State.Settings.Subtitle.Threshold = 55
	}
	if s.State.Settings.Player.Speed <= 0 {
		s.State.Settings.Player.Speed = 1.0
	}
	if s.State.Settings.Player.Volume <= 0 {
		s.State.Settings.Player.Volume = 0.9
	}
	// 1.5–3.0 s bounds the whole search stream. Old configs stored the former
	// 4.5 s (or larger) default; clamp them so upgrades turn fast immediately.
	if s.State.Settings.SearchTimeoutMs < 1500 || s.State.Settings.SearchTimeoutMs > 3000 {
		s.State.Settings.SearchTimeoutMs = 2200
	}
	if s.State.Settings.Concurrency < 1 || s.State.Settings.Concurrency > 96 {
		s.State.Settings.Concurrency = 40
	}
	dm := &s.State.Settings.Danmaku
	if dm.FontSize == 0 && dm.Opacity == 0 {
		// Old state files predate danmaku: enable it with defaults.
		dm.Enabled = true
	}
	if dm.Opacity <= 0 || dm.Opacity > 1 {
		dm.Opacity = 0.86
	}
	if dm.FontSize < 14 || dm.FontSize > 44 {
		dm.FontSize = 24
	}
	sk := &s.State.Settings.Skip
	if sk.IntroSec == 0 && sk.OutroSec == 0 && !sk.Enabled {
		// State files written before v1.0.9 have no skip block: start with
		// the defaults (90 s intro / 60 s outro, click-to-skip). Version 1
		// state also lacks the smart flag: enable it by default.
		sk.Enabled, sk.IntroSec, sk.OutroSec, sk.Smart = true, 90, 60, true
	}
	clampSkip(sk)
	if dm.Speed < 0.4 || dm.Speed > 3 {
		dm.Speed = 1.0
	}
	if dm.BlockWords == nil {
		dm.BlockWords = []string{}
	}
	if s.State.Library.Favorites == nil {
		s.State.Library.Favorites = []model.MediaItem{}
	}
	if s.State.Library.History == nil {
		s.State.Library.History = map[string]model.HistoryEntry{}
	}
	if s.State.Library.Searches == nil {
		s.State.Library.Searches = []string{}
	}
	if s.State.Sources == nil {
		s.State.Sources = []model.SourceConfig{}
	}
}

// Dir returns the data directory.
func (s *Store) Dir() string { return s.dir }

// CacheDir returns (and creates) a cache subdirectory.
func (s *Store) CacheDir(sub string) string {
	d := filepath.Join(s.dir, "cache", sub)
	_ = os.MkdirAll(d, 0o755)
	return d
}

// Save writes the state atomically.
func (s *Store) Save() error {
	s.mu.RLock()
	raw, err := json.MarshalIndent(s.State, "", "  ")
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	tmp := s.file + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.file)
}

// Snapshot returns a deep-ish copy of settings for safe reads.
func (s *Store) Settings() model.Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.State.Settings
}

// UpdateSettings merges a partial settings patch and persists it.
func (s *Store) UpdateSettings(patch map[string]any) (model.Settings, error) {
	s.mu.Lock()
	cur := s.State.Settings
	raw, _ := json.Marshal(cur)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	for k, v := range patch {
		if sub, ok := v.(map[string]any); ok {
			if base, ok := m[k].(map[string]any); ok {
				for sk, sv := range sub {
					base[sk] = sv
				}
				m[k] = base
				continue
			}
		}
		m[k] = v
	}
	merged, _ := json.Marshal(m)
	var next model.Settings
	if err := json.Unmarshal(merged, &next); err != nil {
		s.mu.Unlock()
		return cur, err
	}
	// Clamp values that directly affect UX or upstream quota.
	if next.Glass < 0 || next.Glass > 1.6 {
		next.Glass = 1.0
	}
	if next.AdWarn.Seconds < 2 || next.AdWarn.Seconds > 60 {
		next.AdWarn.Seconds = 8
	}
	if next.AdWarn.IntervalMin < 1 || next.AdWarn.IntervalMin > 120 {
		next.AdWarn.IntervalMin = 10
	}
	if next.Subtitle.Threshold < 20 || next.Subtitle.Threshold > 95 {
		next.Subtitle.Threshold = 55
	}
	if len(next.Subtitle.Languages) == 0 {
		next.Subtitle.Languages = []string{"zh-cn", "zh-tw", "en"}
	}
	if next.Player.Speed < 0.5 || next.Player.Speed > 3 {
		next.Player.Speed = 1.0
	}
	if next.SearchTimeoutMs < 1500 || next.SearchTimeoutMs > 3000 {
		next.SearchTimeoutMs = 2200
	}
	clampSkip(&next.Skip)
	if next.Concurrency < 4 || next.Concurrency > 96 {
		next.Concurrency = 40
	}
	if next.Danmaku.Opacity < 0.1 || next.Danmaku.Opacity > 1 {
		next.Danmaku.Opacity = 0.86
	}
	if next.Danmaku.FontSize < 14 || next.Danmaku.FontSize > 44 {
		next.Danmaku.FontSize = 24
	}
	if next.Danmaku.Speed < 0.4 || next.Danmaku.Speed > 3 {
		next.Danmaku.Speed = 1.0
	}
	{
		clean := make([]string, 0, len(next.Danmaku.BlockWords))
		seen := map[string]bool{}
		for _, w := range next.Danmaku.BlockWords {
			w = strings.TrimSpace(w)
			if w == "" || seen[strings.ToLower(w)] || len([]rune(w)) > 40 {
				continue
			}
			seen[strings.ToLower(w)] = true
			clean = append(clean, w)
			if len(clean) >= 80 {
				break
			}
		}
		next.Danmaku.BlockWords = clean
	}
	if next.Danmaku.DanDanUA == "" {
		next.Danmaku.DanDanUA = "Mujian/1.0"
	}
	s.State.Settings = next
	// Save() takes RLock to marshal: release the write lock first. Keeping the
	// write lock held here self-deadlocked on the very first settings save and
	// froze every later Settings() caller (search, window actions, UI buttons).
	s.mu.Unlock()
	err := s.Save()
	return next, err
}

// Preset returns the persisted source-pack sync status.
func (s *Store) Preset() model.PresetSyncStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.State.Preset
	st.Details = append([]string{}, st.Details...)
	return st
}

// SavePreset persists the source-pack sync status.
func (s *Store) SavePreset(st model.PresetSyncStatus) error {
	s.mu.Lock()
	st.UpdatedAt = time.Now().UnixMilli()
	s.State.Preset = st
	s.mu.Unlock()
	return s.Save()
}

// Sources returns configured external sources.
func (s *Store) Sources() []model.SourceConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.SourceConfig, len(s.State.Sources))
	copy(out, s.State.Sources)
	return out
}

// SetSources replaces the source list.
func (s *Store) SetSources(list []model.SourceConfig) error {
	s.mu.Lock()
	s.State.Sources = list
	s.mu.Unlock()
	return s.Save()
}

// Library returns a copy of library data.
func (s *Store) Library() model.Library {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := model.Library{Favorites: append([]model.MediaItem{}, s.State.Library.Favorites...), History: map[string]model.HistoryEntry{}, Searches: append([]string{}, s.State.Library.Searches...)}
	for k, v := range s.State.Library.History {
		out.History[k] = v
	}
	return out
}

// UpsertHistory records a playback checkpoint.
func (s *Store) UpsertHistory(e model.HistoryEntry) error {
	if e.Item.ID == "" {
		return errors.New("history item id is required")
	}
	s.mu.Lock()
	if e.Position < 1 && e.Duration > 0 {
		e.Position = 0
	}
	s.State.Library.History[e.Item.ID] = e
	// Keep at most 120 entries, newest first.
	if len(s.State.Library.History) > 120 {
		var oldestKey string
		var oldest int64 = 1<<62 - 1
		for k, v := range s.State.Library.History {
			if v.UpdatedAt < oldest {
				oldest, oldestKey = v.UpdatedAt, k
			}
		}
		if oldestKey != "" {
			delete(s.State.Library.History, oldestKey)
		}
	}
	s.mu.Unlock()
	return s.Save()
}

// RemoveHistory removes one record.
func (s *Store) RemoveHistory(id string) error {
	s.mu.Lock()
	delete(s.State.Library.History, id)
	s.mu.Unlock()
	return s.Save()
}

// ClearHistory clears all watch history.
func (s *Store) ClearHistory() error {
	s.mu.Lock()
	s.State.Library.History = map[string]model.HistoryEntry{}
	s.mu.Unlock()
	return s.Save()
}

// ToggleFavorite adds/removes a favorite and returns the new state.
func (s *Store) ToggleFavorite(item model.MediaItem) (bool, error) {
	s.mu.Lock()
	found := -1
	for i, f := range s.State.Library.Favorites {
		if f.ID == item.ID {
			found = i
			break
		}
	}
	added := false
	if found >= 0 {
		s.State.Library.Favorites = append(s.State.Library.Favorites[:found], s.State.Library.Favorites[found+1:]...)
	} else {
		s.State.Library.Favorites = append([]model.MediaItem{item}, s.State.Library.Favorites...)
		added = true
		if len(s.State.Library.Favorites) > 300 {
			s.State.Library.Favorites = s.State.Library.Favorites[:300]
		}
	}
	s.mu.Unlock()
	return added, s.Save()
}

// PushSearch stores a search term (max 12, deduped, newest first).
func (s *Store) PushSearch(q string) error {
	q = strings.TrimSpace(q)
	if q == "" || len([]rune(q)) > 60 {
		return nil
	}
	s.mu.Lock()
	next := []string{q}
	for _, old := range s.State.Library.Searches {
		if !strings.EqualFold(old, q) && len(next) < 12 {
			next = append(next, old)
		}
	}
	s.State.Library.Searches = next
	s.mu.Unlock()
	return s.Save()
}

// ClearSearches removes local search history.
func (s *Store) ClearSearches() error {
	s.mu.Lock()
	s.State.Library.Searches = []string{}
	s.mu.Unlock()
	return s.Save()
}

// clampSkip keeps the intro/outro skip window inside sane bounds (0…600 s).
func clampSkip(sk *model.SkipSettings) {
	if sk.IntroSec < 0 || sk.IntroSec > 600 {
		sk.IntroSec = 90
	}
	if sk.OutroSec < 0 || sk.OutroSec > 600 {
		sk.OutroSec = 60
	}
}
