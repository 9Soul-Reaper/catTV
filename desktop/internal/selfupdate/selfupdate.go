// Package selfupdate downloads a newer catTV release inside the app and
// installs it in place, so users never have to leave the app for a browser.
package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Asset describes the release file to download for the running platform.
type Asset struct {
	Version string `json:"version"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Size    int64  `json:"size"`
	Digest  string `json:"digest"` // "sha256:<hex>" (GitHub release API) or ""
}

// State is the JSON payload returned by /api/update/progress.
type State struct {
	Phase    string  `json:"phase"` // idle | downloading | verifying | ready | installing | error
	Version  string  `json:"version,omitempty"`
	Asset    string  `json:"asset,omitempty"`
	Received int64   `json:"received"`
	Total    int64   `json:"total"`
	Percent  float64 `json:"percent"`
	SpeedBps int64   `json:"speedBps"`
	Error    string  `json:"error,omitempty"`
}

// Manager owns the single in-flight update download.
type Manager struct {
	mu     sync.Mutex
	dir    string
	st     State
	cancel context.CancelFunc
	file   string
}

// New creates a manager that stages downloads under dir.
func New(dir string) *Manager {
	if strings.TrimSpace(dir) == "" {
		dir = filepath.Join(os.TempDir(), "catTV-update")
	}
	return &Manager{dir: dir, st: State{Phase: "idle"}}
}

var versionSanitize = regexp.MustCompile(`[^0-9A-Za-z._-]`)

func cleanSegment(s, fallback string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\\", "_")
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, "..", "_")
	s = versionSanitize.ReplaceAllString(s, "_")
	if s == "" {
		return fallback
	}
	return s
}

// State returns a snapshot of the current progress.
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st
}

// Cancel aborts an in-flight download (the partial file is removed by the
// download goroutine).
func (m *Manager) Cancel() {
	m.mu.Lock()
	cancel := m.cancel
	if m.st.Phase == "downloading" || m.st.Phase == "verifying" {
		m.st = State{Phase: "idle"}
	}
	m.cancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Start begins downloading the given asset. A previous download is cancelled.
func (m *Manager) Start(a Asset) error {
	if strings.TrimSpace(a.URL) == "" {
		return errors.New("缺少更新包地址")
	}
	u, err := url.Parse(strings.TrimSpace(a.URL))
	if err != nil || u == nil || u.Host == "" {
		return errors.New("更新包地址无效")
	}
	// Update payloads are executable code; plain http would let any on-path
	// attacker swap the binary before the same-channel digest check runs.
	// CATTV_ALLOW_INSECURE_UPDATE=1 exists only for local end-to-end testing.
	if u.Scheme != "https" && os.Getenv("CATTV_ALLOW_INSECURE_UPDATE") != "1" {
		return errors.New("更新包地址必须为 https，已拒绝下载")
	}
	ver := cleanSegment(a.Version, "new")
	name := cleanSegment(a.Name, "catTV-update-"+ver)
	if name == "" {
		return errors.New("更新包文件名无效")
	}
	epDir := filepath.Join(m.dir, ver)
	if err := os.MkdirAll(epDir, 0o755); err != nil {
		return fmt.Errorf("无法创建更新目录: %v", err)
	}
	target := filepath.Join(epDir, name)

	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	if m.cancel != nil {
		m.cancel()
	}
	m.cancel = cancel
	m.file = ""
	m.st = State{Phase: "downloading", Version: a.Version, Asset: name, Total: a.Size}
	m.st.Total = a.Size
	m.mu.Unlock()

	go m.run(ctx, a, target)
	return nil
}

func (m *Manager) fail(err error) {
	m.mu.Lock()
	if m.st.Phase == "downloading" || m.st.Phase == "verifying" {
		m.st.Phase = "error"
		m.st.Error = err.Error()
	}
	m.mu.Unlock()
}

func (m *Manager) run(ctx context.Context, a Asset, target string) {
	part := target + ".part"
	_ = os.Remove(part)
	_ = os.Remove(target)

	client := &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		m.fail(errors.New("更新地址无效"))
		return
	}
	req.Header.Set("User-Agent", "catTV-updater/"+a.Version)
	req.Header.Set("Accept", "application/octet-stream")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		m.fail(errors.New("下载失败：无法连接更新服务器"))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		m.fail(fmt.Errorf("下载失败：服务器返回 %d", resp.StatusCode))
		return
	}
	out, err := os.Create(part)
	if err != nil {
		m.fail(errors.New("无法写入更新文件"))
		return
	}
	total := resp.ContentLength
	if total <= 0 {
		total = a.Size
	}
	m.mu.Lock()
	m.st.Total = total
	m.mu.Unlock()

	hasher := sha256.New()
	buf := make([]byte, 64<<10)
	var received int64
	start := time.Now()
	lastAt := start
	var lastRec int64
	var speed float64
	lastFlush := time.Time{}

	flush := func(force bool) {
		now := time.Now()
		if !force && now.Sub(lastFlush) < 140*time.Millisecond {
			return
		}
		lastFlush = now
		el := now.Sub(lastAt).Seconds()
		if el > 0.05 {
			inst := float64(received-lastRec) / el
			if speed == 0 {
				speed = inst
			} else {
				speed = speed*0.72 + inst*0.28
			}
			lastAt = now
			lastRec = received
		}
		m.mu.Lock()
		if m.st.Phase == "downloading" || m.st.Phase == "verifying" {
			m.st.Received = received
			m.st.Total = total
			if total > 0 {
				p := float64(received) * 100 / float64(total)
				if p > 100 {
					p = 100
				}
				m.st.Percent = p
			}
			m.st.SpeedBps = int64(speed)
		}
		m.mu.Unlock()
	}

	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				out.Close()
				_ = os.Remove(part)
				m.fail(errors.New("写入更新文件失败"))
				return
			}
			hasher.Write(buf[:n])
			received += int64(n)
			flush(false)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			_ = os.Remove(part)
			if ctx.Err() != nil {
				m.mu.Lock()
				if m.st.Phase == "downloading" || m.st.Phase == "verifying" {
					m.st = State{Phase: "idle"}
				}
				m.mu.Unlock()
				return
			}
			m.fail(errors.New("下载中断，请重试"))
			return
		}
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(part)
		m.fail(errors.New("保存更新文件失败"))
		return
	}
	flush(true)

	m.mu.Lock()
	if m.st.Phase == "downloading" {
		m.st.Phase = "verifying"
		m.st.Percent = 100
		m.st.Received = received
		if total <= 0 {
			m.st.Total = received
		}
	}
	m.mu.Unlock()

	if want := normalizeDigest(a.Digest); want != "" {
		got := hex.EncodeToString(hasher.Sum(nil))
		if !strings.EqualFold(got, want) {
			_ = os.Remove(part)
			m.fail(errors.New("更新包校验未通过，已放弃安装"))
			return
		}
	}
	if err := os.Rename(part, target); err != nil {
		_ = os.Remove(part)
		m.fail(errors.New("保存更新文件失败"))
		return
	}
	m.mu.Lock()
	if m.st.Phase == "verifying" || m.st.Phase == "downloading" {
		m.st.Phase = "ready"
		m.st.Received = received
		m.st.Percent = 100
		m.file = target
		m.cancel = nil
	}
	m.mu.Unlock()
}

func normalizeDigest(d string) string {
	d = strings.TrimSpace(strings.ToLower(d))
	d = strings.TrimPrefix(d, "sha256:")
	if len(d) != 64 {
		return ""
	}
	for _, r := range d {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return ""
		}
	}
	return d
}

// readyFile returns the verified download path when installation may proceed.
func (m *Manager) readyFile() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.Phase != "ready" || m.file == "" {
		return "", errors.New("更新包还没有下载完成")
	}
	if st, err := os.Stat(m.file); err != nil || st.IsDir() || st.Size() == 0 {
		m.st.Phase = "error"
		m.st.Error = "更新文件已丢失，请重新下载"
		return "", errors.New(m.st.Error)
	}
	return m.file, nil
}

func (m *Manager) setInstalling() {
	m.mu.Lock()
	m.st.Phase = "installing"
	m.mu.Unlock()
}

func (m *Manager) setInstallError(msg string) {
	m.mu.Lock()
	m.st.Phase = "error"
	m.st.Error = msg
	m.mu.Unlock()
}
