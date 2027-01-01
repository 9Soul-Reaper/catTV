package source

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"mujian/internal/model"
)

// M3U adapts M3U/M3U8 playlists and TVBox TXT live lists into live channels.
type M3U struct {
	cfg    model.SourceConfig
	client *http.Client

	mu     sync.RWMutex
	chans  []model.LiveChannel
	loaded time.Time
}

// NewM3U builds an IPTV adapter.
func NewM3U(cfg model.SourceConfig, client *http.Client) *M3U {
	return &M3U{cfg: cfg, client: client}
}

func (m *M3U) Key() string  { return m.cfg.Key }
func (m *M3U) Name() string { return m.cfg.Name }
func (m *M3U) Kind() string { return "m3u" }

func (m *M3U) Home(ctx context.Context) ([]model.Section, error) { return nil, nil }
func (m *M3U) Browse(ctx context.Context, category, page string) (model.BrowseResult, error) {
	return model.BrowseResult{Source: m.cfg.Key, SourceName: m.cfg.Name, Page: "1"}, nil
}
func (m *M3U) Search(ctx context.Context, q string) ([]model.MediaItem, error) { return nil, nil }
func (m *M3U) Detail(ctx context.Context, id string) (*model.Detail, error) {
	return nil, errors.New("直播源不提供点播详情")
}

var attrRe = regexp.MustCompile(`([a-zA-Z0-9_-]+)="([^"]*)"`)

// ParseM3U parses extended M3U and TVBox TXT playlists.
func ParseM3U(raw, sourceKey string) []model.LiveChannel {
	text := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if text == "" {
		return nil
	}
	if strings.Contains(text, "#EXTINF") {
		return parseM3U8(text, sourceKey)
	}
	return parseTXTLive(text, sourceKey)
}

func parseM3U8(text, sourceKey string) []model.LiveChannel {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []model.LiveChannel
	var pending *model.LiveChannel
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXTINF") {
			attrs := map[string]string{}
			for _, m := range attrRe.FindAllStringSubmatch(line, -1) {
				attrs[strings.ToLower(m[1])] = m[2]
			}
			name := strings.TrimSpace(attrs["tvg-name"])
			if idx := strings.LastIndex(line, ","); idx >= 0 {
				if n := strings.TrimSpace(line[idx+1:]); n != "" {
					name = n
				}
			}
			if name == "" {
				name = "未命名频道"
			}
			group := strings.TrimSpace(attrs["group-title"])
			if group == "" {
				group = "其他"
			}
			pending = &model.LiveChannel{Name: name, Group: group, Logo: attrs["tvg-logo"], Source: sourceKey}
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if pending != nil && (strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") || strings.HasPrefix(line, "rtmp") || strings.HasPrefix(line, "rtsp")) {
			pending.URL = line
			out = append(out, *pending)
			pending = nil
		}
	}
	return out
}

func parseTXTLive(text, sourceKey string) []model.LiveChannel {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []model.LiveChannel
	group := "其他"
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.Contains(line, "#genre#") {
			parts := strings.SplitN(line, ",", 2)
			if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
				group = strings.TrimSpace(parts[0])
			}
			continue
		}
		comma := strings.LastIndex(line, ",")
		if comma <= 0 {
			continue
		}
		name, u := strings.TrimSpace(line[:comma]), strings.TrimSpace(line[comma+1:])
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "rtmp") && !strings.HasPrefix(u, "rtsp") {
			continue
		}
		out = append(out, model.LiveChannel{Name: name, Group: group, URL: u, Source: sourceKey})
	}
	return out
}

// Live fetches and caches the playlist.
func (m *M3U) Live(ctx context.Context) ([]model.LiveChannel, error) {
	m.mu.RLock()
	if len(m.chans) > 0 && time.Since(m.loaded) < 10*time.Minute {
		out := make([]model.LiveChannel, len(m.chans))
		copy(out, m.chans)
		m.mu.RUnlock()
		return out, nil
	}
	m.mu.RUnlock()
	ctx, cancel := withTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, _, _, err := fetchBytes(ctx, m.client, m.cfg.API, defaultHeaders(m.cfg.Headers), 12<<20)
	if err != nil {
		return nil, err
	}
	chans := ParseM3U(string(raw), m.cfg.Key)
	if len(chans) == 0 {
		return nil, errors.New("播放列表为空或格式不受支持")
	}
	m.mu.Lock()
	m.chans = chans
	m.loaded = time.Now()
	m.mu.Unlock()
	return chans, nil
}
