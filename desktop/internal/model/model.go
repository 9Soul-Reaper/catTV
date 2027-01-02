package model

import "encoding/json"

// MediaItem is the normalized shape every source adapter returns.
type MediaItem struct {
	ID            string `json:"id"`
	Source        string `json:"source"`
	SourceName    string `json:"sourceName"`
	VodID         string `json:"vodId"`
	Title         string `json:"title"`
	OriginalTitle string `json:"originalTitle,omitempty"`
	Year          string `json:"year,omitempty"`
	Type          string `json:"type,omitempty"`
	Area          string `json:"area,omitempty"`
	Lang          string `json:"lang,omitempty"`
	Remarks       string `json:"remarks,omitempty"`
	Poster        string `json:"poster,omitempty"`
	Backdrop      string `json:"backdrop,omitempty"`
	Description   string `json:"description,omitempty"`
	Score         string `json:"score,omitempty"`
	Actors        string `json:"actors,omitempty"`
	Director      string `json:"director,omitempty"`
	Duration      string `json:"duration,omitempty"`
	UpdatedAt     string `json:"updatedAt,omitempty"`
	Ref           string `json:"ref,omitempty"` // upstream Referer used for posters/streams
}

// Episode is one playable unit inside a play line.
type Episode struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Index int    `json:"index"`
	Note  string `json:"note,omitempty"`
}

// PlayLine groups episodes that belong to the same upstream route (m3u8, mp4, ...).
type PlayLine struct {
	From     string    `json:"from"`
	Note     string    `json:"note,omitempty"`
	Episodes []Episode `json:"episodes"`
}

// Category is a source-defined filter entry.
type Category struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type,omitempty"`
}

// Detail is the full payload for a title.
type Detail struct {
	MediaItem
	Categories []Category `json:"categories,omitempty"`
	Lines      []PlayLine `json:"lines"`
	// Notice is set when the requested source had no playable line and the
	// detail was transparently served from another matching source.
	Notice string `json:"notice,omitempty"`
}

// Section is a home/browse shelf.
type Section struct {
	ID         string      `json:"id"`
	Title      string      `json:"title"`
	Subtitle   string      `json:"subtitle,omitempty"`
	Source     string      `json:"source"`
	SourceName string      `json:"sourceName"`
	Style      string      `json:"style,omitempty"`
	Cat        string      `json:"cat,omitempty"` // unified category id for “view all”
	Items      []MediaItem `json:"items"`
}

// RankBoard is one leaderboard returned by /api/ranks.
type RankBoard struct {
	ID       string      `json:"id"`
	Title    string      `json:"title"`
	Subtitle string      `json:"subtitle,omitempty"`
	Items    []MediaItem `json:"items"`
}

// BrowseResult is returned by /api/browse.
type BrowseResult struct {
	Source     string      `json:"source"`
	SourceName string      `json:"sourceName"`
	Categories []Category  `json:"categories,omitempty"`
	Title      string      `json:"title,omitempty"`
	Page       string      `json:"page"`
	Items      []MediaItem `json:"items"`
	HasMore    bool        `json:"hasMore"`
}

// SourceStatus is a lightweight health record shown in the UI.
type SourceStatus struct {
	Key        string `json:"key"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	State      string `json:"state"` // ready, slow, error, down (circuit open), idle
	LatencyMs  int64  `json:"latencyMs"`
	Error      string `json:"error,omitempty"`
	Enabled    bool   `json:"enabled"`
	Searchable bool   `json:"searchable"`
	Builtin    bool   `json:"builtin"`
	Failures   int    `json:"failures,omitempty"`
	LastOkAt   int64  `json:"lastOkAt,omitempty"`
}

// SourceConfig persists a user-supplied or preset source.
type SourceConfig struct {
	Key        string            `json:"key"`
	Name       string            `json:"name"`
	Kind       string            `json:"kind"` // cms | m3u
	API        string            `json:"api"`
	Format     string            `json:"format,omitempty"` // auto | json | xml
	Headers    map[string]string `json:"headers,omitempty"`
	Enabled    bool              `json:"enabled"`
	Searchable bool              `json:"searchable"`
	AddedAt    int64             `json:"addedAt,omitempty"`
	Preset     bool              `json:"preset,omitempty"`
	// Anime marks a catalogue dedicated to anime / 番剧. It is only probed
	// against anime titles and is highlighted on the 看番 hub.
	Anime bool `json:"anime,omitempty"`
}

// DanmakuSettings controls the on-screen bullet-comment engine.
type DanmakuSettings struct {
	Enabled      bool     `json:"enabled"`
	Opacity      float64  `json:"opacity"`
	FontSize     int      `json:"fontSize"`
	Speed        float64  `json:"speed"`
	Scroll       bool     `json:"scroll"`
	Top          bool     `json:"top"`
	Bottom       bool     `json:"bottom"`
	BlockWords   []string `json:"blockWords"`
	Bilibili     bool     `json:"bilibili"`
	DanDanAppID  string   `json:"dandanAppId"`
	DanDanSecret string   `json:"dandanAppSecret"`
	DanDanUA     string   `json:"dandanUserAgent,omitempty"`
	CustomURL    string   `json:"customUrl"`
}

// DanmakuItem is one bullet comment. Mode: 1 scroll, 4 bottom, 5 top.
type DanmakuItem struct {
	ID     string  `json:"id"`
	Time   float64 `json:"time"`
	Mode   int     `json:"mode"`
	Color  string  `json:"color"`
	Size   int     `json:"size"`
	Text   string  `json:"text"`
	Source string  `json:"source,omitempty"`
	Author string  `json:"author,omitempty"`
}

// DanmakuProviderStatus reports how one online provider performed.
type DanmakuProviderStatus struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Count   int    `json:"count"`
	Message string `json:"message,omitempty"`
}

// DanmakuCandidate is one matched online danmaku source for the current
// title, shown as a selectable chip in the player's 弹幕源 list.
type DanmakuCandidate struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Label    string `json:"label"`
	Title    string `json:"title,omitempty"`
	Episode  string `json:"episode,omitempty"`
	Duration int    `json:"duration,omitempty"`
}

// DanmakuResult is the aggregated result of a fetch request.
type DanmakuResult struct {
	Items        []DanmakuItem           `json:"items"`
	Source       string                  `json:"source"`
	MatchedTitle string                  `json:"matchedTitle,omitempty"`
	Candidate    string                  `json:"candidate,omitempty"`
	Message      string                  `json:"message,omitempty"`
	Count        int                     `json:"count"`
	Cached       bool                    `json:"cached,omitempty"`
	Providers    []DanmakuProviderStatus `json:"providers,omitempty"`
}

// PresetSyncStatus tracks the bundled source-pack synchronization.
type PresetSyncStatus struct {
	Version          int      `json:"version"`
	State            string   `json:"state"` // idle | running | done | error
	SyncedAt         int64    `json:"syncedAt,omitempty"`
	ImportedVOD      int      `json:"importedVod"`
	ImportedLive     int      `json:"importedLive"`
	Existing         int      `json:"existing"`
	Skipped          int      `json:"skipped"`
	TotalPresetVOD   int      `json:"totalPresetVod"`
	TotalPresetAnime int      `json:"totalPresetAnime,omitempty"`
	TotalPresetLive  int      `json:"totalPresetLive"`
	BackupVOD        int      `json:"backupVod,omitempty"`
	AuditedAt        int64    `json:"auditedAt,omitempty"`
	LastError        string   `json:"lastError,omitempty"`
	Details          []string `json:"details,omitempty"`
	UpdatedAt        int64    `json:"updatedAt,omitempty"`
}

// Group merges identical titles coming from different sources.
type Group struct {
	Key    string      `json:"key"`
	Title  string      `json:"title"`
	Year   string      `json:"year,omitempty"`
	Type   string      `json:"type,omitempty"`
	Poster string      `json:"poster,omitempty"`
	Items  []MediaItem `json:"items"`
}

// SearchSourceResult is one line of the streaming search response.
type SearchSourceResult struct {
	Type      string      `json:"type"`            // result | done
	Phase     string      `json:"phase,omitempty"` // fast (page 1) | more (deep pages delta)
	Source    string      `json:"source,omitempty"`
	SourceNm  string      `json:"sourceName,omitempty"`
	LatencyMs int64       `json:"latencyMs,omitempty"`
	Error     string      `json:"error,omitempty"`
	Items     []MediaItem `json:"items,omitempty"`
	Groups    []Group     `json:"groups,omitempty"`
}

// LiveChannel is a single IPTV entry.
type LiveChannel struct {
	Name   string   `json:"name"`
	Group  string   `json:"group"`
	Logo   string   `json:"logo,omitempty"`
	URL    string   `json:"url"`
	URLs   []string `json:"urls,omitempty"`
	Source string   `json:"source,omitempty"`
}

// LiveResult is returned by /api/live.
type LiveResult struct {
	Groups   []string      `json:"groups"`
	Channels []LiveChannel `json:"channels"`
}

// AdWarnSettings controls the anti-ad scam reminder overlay.
type AdWarnSettings struct {
	Enabled     bool `json:"enabled"`
	Seconds     int  `json:"seconds"`
	IntervalMin int  `json:"intervalMin"`
}

// SubtitleSettings controls smart subtitle matching.
type SubtitleSettings struct {
	Auto         bool     `json:"auto"`
	AutoDownload bool     `json:"autoDownload"`
	Languages    []string `json:"languages"`
	APIKey       string   `json:"apiKey"`
	Threshold    int      `json:"threshold"`
	UserAgent    string   `json:"userAgent,omitempty"`
}

// PlayerSettings stores playback defaults.
type PlayerSettings struct {
	Speed    float64 `json:"speed"`
	AutoNext bool    `json:"autoNext"`
	Volume   float64 `json:"volume"`
}

// SkipSettings controls the intro / outro skip button in the player.
// IntroSec and OutroSec are seconds; 0 disables that button.
type SkipSettings struct {
	Enabled  bool `json:"enabled"`
	IntroSec int  `json:"introSec"`
	OutroSec int  `json:"outroSec"`
	Auto     bool `json:"auto"` // jump without waiting for a click
	// Smart enables automatic intro/outro detection by comparing sampled
	// frames of two episodes of the current title (see skip-scan.js).
	Smart bool `json:"smart"`
}

// UnmarshalJSON keeps Smart enabled for state files written before the flag
// existed: a plain bool would decode the missing field as false and silently
// turn smart detection off after an upgrade.
func (s *SkipSettings) UnmarshalJSON(b []byte) error {
	type alias SkipSettings
	aux := struct {
		*alias
		Smart *bool `json:"smart"`
	}{alias: (*alias)(s)}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	if aux.Smart != nil {
		s.Smart = *aux.Smart
	} else if s.Enabled || s.IntroSec > 0 || s.OutroSec > 0 {
		s.Smart = true
	}
	return nil
}

// Settings is the persisted user preference document.
type Settings struct {
	Theme           string           `json:"theme"` // system | light | dark
	Accent          string           `json:"accent"`
	Glass           float64          `json:"glass"`
	AdWarn          AdWarnSettings   `json:"adWarning"`
	Subtitle        SubtitleSettings `json:"subtitle"`
	Danmaku         DanmakuSettings  `json:"danmaku"`
	Player          PlayerSettings   `json:"player"`
	Skip            SkipSettings     `json:"skip"`
	SearchTimeoutMs int              `json:"searchTimeoutMs"`
	Concurrency     int              `json:"concurrency"`
	ReduceMotion    bool             `json:"reduceMotion"`
	PosterProxy     bool             `json:"posterProxy"`
}

// HistoryEntry is one continue-watching record.
type HistoryEntry struct {
	Item      MediaItem `json:"item"`
	Source    string    `json:"source"`
	Line      string    `json:"line"`
	Episode   int       `json:"episode"`
	EpisodeNm string    `json:"episodeName,omitempty"`
	URL       string    `json:"url,omitempty"`
	Position  float64   `json:"position"`
	Duration  float64   `json:"duration"`
	UpdatedAt int64     `json:"updatedAt"`
}

// Library stores favorites, history and local search history.
type Library struct {
	Favorites []MediaItem             `json:"favorites"`
	History   map[string]HistoryEntry `json:"history"`
	Searches  []string                `json:"searches"`
}

// State is the on-disk state document.
type State struct {
	Version  int              `json:"version"`
	Settings Settings         `json:"settings"`
	Library  Library          `json:"library"`
	Sources  []SourceConfig   `json:"sources"`
	Preset   PresetSyncStatus `json:"preset"`
}

// Bootstrap is sent to the UI at startup.
type Bootstrap struct {
	Version     string           `json:"version"`
	Platform    string           `json:"platform"`
	DataDir     string           `json:"dataDir"`
	Settings    Settings         `json:"settings"`
	Library     Library          `json:"library"`
	Sources     []SourceStatus   `json:"sources"`
	Builtin     bool             `json:"builtin"`
	Window      bool             `json:"window"`
	WebView2    string           `json:"webview2,omitempty"`
	SubtitleKey bool             `json:"subtitleKeyConfigured"`
	DanmakuKey  bool             `json:"danmakuKeyConfigured"`
	Preset      PresetSyncStatus `json:"preset"`
}

// SubtitleCandidate is a scored subtitle search hit.
type SubtitleCandidate struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Language      string   `json:"language"`
	LanguageLabel string   `json:"languageLabel"`
	Format        string   `json:"format"`
	Release       string   `json:"release,omitempty"`
	FileName      string   `json:"fileName,omitempty"`
	Downloads     int      `json:"downloads"`
	Rating        float64  `json:"rating"`
	Score         float64  `json:"score"`
	Label         string   `json:"label"`
	Reasons       []string `json:"reasons,omitempty"`
	Provider      string   `json:"provider"`
	FileID        string   `json:"fileId,omitempty"`
	HearingImp    bool     `json:"hearingImpaired,omitempty"`
	MachineTrans  bool     `json:"machineTranslated,omitempty"`
	Auto          bool     `json:"auto"`
}
