package source

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DoubanClient resolves two small pieces of public metadata:
//   - a celebrity's portrait (subject_suggest returns type=celebrity with img)
//   - search-suggestion words for a person name (search_suggest.words), which
//     lets a cold "搜人名" query discover that person's titles on cold start
//     before the local people index has seen any of their films.
//
// Everything is cached on disk for days and fetched with short timeouts so a
// slow or unreachable upstream can never stall the UI: callers fall back to
// the designed initial avatar or plain title search.
type doubanSuggestion struct {
	Title    string `json:"title"`
	Img      string `json:"img"`
	SubTitle string `json:"sub_title"`
	URL      string `json:"url"`
	ID       string `json:"id"`
	Type     string `json:"type"`
}

type doubanCacheFile struct {
	At    int64              `json:"at"`
	Items []doubanSuggestion `json:"items,omitempty"`
	Words []string           `json:"words,omitempty"`
}

type doubanEntry struct {
	at    time.Time
	items []doubanSuggestion
	words []string
}

type DoubanClient struct {
	client *http.Client
	dir    string
	// endpoints are overridable in tests.
	suggestURL string
	wordsURL   string
	baikeURL   string
	// noCurl forces the plain Go client (httptest URLs are http, not https).
	noCurl bool

	mu    sync.RWMutex
	cache map[string]doubanEntry // key: kind + "|" + normPerson(name)
}

const (
	doubanSugTTL   = 7 * 24 * time.Hour
	doubanWordsTTL = 3 * 24 * time.Hour
	doubanMemMax   = 600
)

func newDoubanClient(dir string) *DoubanClient {
	if dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	return &DoubanClient{
		client:     &http.Client{Timeout: 2800 * time.Millisecond},
		dir:        dir,
		cache:      map[string]doubanEntry{},
		suggestURL: "https://movie.douban.com/j/subject_suggest?q=",
		wordsURL:   "https://www.douban.com/j/search_suggest?q=",
		baikeURL:   "https://baike.baidu.com/api/openapi/BaikeLemmaCardApi?scope=103&format=json&appid=379020&bk_length=600&bk_key=",
	}
}

func doubanHash(kind, key string) string {
	// "v2" busts caches written before the curl transport fix (Go's TLS
	// fingerprint received empty arrays from douban's anti-bot layer).
	h := sha1.Sum([]byte("v2|" + kind + "|" + key))
	return hex.EncodeToString(h[:])
}

func (d *DoubanClient) cachePath(kind, key string) string {
	if d == nil || d.dir == "" {
		return ""
	}
	return filepath.Join(d.dir, "db_"+doubanHash(kind, key)+".json")
}

func (d *DoubanClient) loadDisk(kind, key string, ttl time.Duration) (doubanEntry, bool) {
	p := d.cachePath(kind, key)
	if p == "" {
		return doubanEntry{}, false
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) == 0 {
		return doubanEntry{}, false
	}
	var f doubanCacheFile
	if err := json.Unmarshal(b, &f); err != nil {
		return doubanEntry{}, false
	}
	at := time.Unix(f.At, 0)
	if f.At == 0 || time.Since(at) > ttl {
		return doubanEntry{}, false
	}
	return doubanEntry{at: at, items: f.Items, words: f.Words}, true
}

func (d *DoubanClient) store(kind, key string, ent doubanEntry) {
	if d == nil {
		return
	}
	k := kind + "|" + key
	d.mu.Lock()
	if len(d.cache) >= doubanMemMax {
		d.cache = map[string]doubanEntry{}
	}
	d.cache[k] = ent
	d.mu.Unlock()
	if p := d.cachePath(kind, key); p != "" {
		b, err := json.Marshal(doubanCacheFile{At: ent.at.Unix(), Items: ent.items, Words: ent.words})
		if err == nil {
			tmp := p + ".tmp"
			if os.WriteFile(tmp, b, 0o644) == nil {
				_ = os.Rename(tmp, p)
			}
		}
	}
}

// cached returns a fresh-ish entry, ignoring TTL (for offline fallback).
func (d *DoubanClient) lookup(kind, key string, ttl time.Duration) (doubanEntry, bool) {
	if d == nil {
		return doubanEntry{}, false
	}
	k := kind + "|" + key
	d.mu.RLock()
	ent, ok := d.cache[k]
	d.mu.RUnlock()
	if ok && time.Since(ent.at) <= ttl {
		return ent, true
	}
	if entDisk, ok := d.loadDisk(kind, key, ttl); ok {
		d.mu.Lock()
		d.cache[k] = entDisk
		d.mu.Unlock()
		return entDisk, true
	}
	return doubanEntry{}, false
}

func doubanCurlBinary() string {
	if p, err := exec.LookPath("curl"); err == nil && p != "" {
		return p
	}
	if runtime.GOOS == "windows" {
		for _, c := range []string{"C:/Windows/System32/curl.exe", "C:/Windows/Sysnative/curl.exe"} {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c
			}
		}
	}
	return ""
}

// getJSONViaCurl fetches douban metadata through the system curl. Douban's
// anti-bot layer serves empty arrays/challenge pages to Go's TLS fingerprint
// while answering OpenSSL (curl / browsers) normally, so curl is preferred
// and the plain Go client is only a fallback when curl is unavailable.
func (d *DoubanClient) getJSONViaCurl(ctx context.Context, rawurl string, timeout time.Duration) ([]byte, error) {
	bin := doubanCurlBinary()
	if bin == "" {
		return nil, errors.New("curl not available")
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := []string{
		"-sS", "--fail", "--max-time", strconv.Itoa(int(timeout.Seconds())),
		"--max-filesize", "1048576",
		"--proto", "=https", "--proto-redir", "=https",
		"-A", defaultUA,
		"-H", "Accept: application/json, text/plain, */*",
		"-e", "https://movie.douban.com/",
		"--", rawurl,
	}
	out, err := exec.CommandContext(cctx, bin, args...).Output()
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DoubanClient) getJSONGo(ctx context.Context, rawurl, referer string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 2400*time.Millisecond)
	defer cancel()
	req, rerr := http.NewRequestWithContext(cctx, http.MethodGet, rawurl, nil)
	if rerr != nil {
		return nil, rerr
	}
	req.Header.Set("User-Agent", defaultUA)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, rerr := d.client.Do(req)
	if rerr != nil {
		return nil, rerr
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("meta http " + resp.Status)
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if rerr != nil {
		return nil, rerr
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" || (!strings.HasPrefix(trimmed, "[") && !strings.HasPrefix(trimmed, "{")) {
		return nil, errors.New("meta: unexpected response")
	}
	return body, nil
}

func (d *DoubanClient) getJSON(ctx context.Context, rawurl string) ([]byte, error) {
	if !d.noCurl && doubanCurlBinary() != "" {
		body, err := d.getJSONViaCurl(ctx, rawurl, 2400*time.Millisecond)
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(string(body))
		if trimmed == "" || (!strings.HasPrefix(trimmed, "[") && !strings.HasPrefix(trimmed, "{")) {
			return nil, errors.New("douban: unexpected response")
		}
		return body, nil
	}
	return d.getJSONGo(ctx, rawurl, "https://movie.douban.com/")
}

// Suggest returns celebrities/titles matching a name. Cached for 7 days.
func (d *DoubanClient) Suggest(ctx context.Context, name string) ([]doubanSuggestion, error) {
	key := normPerson(name)
	if key == "" {
		return nil, errors.New("empty name")
	}
	if ent, ok := d.lookup("sug", key, doubanSugTTL); ok {
		return ent.items, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 2400*time.Millisecond)
	defer cancel()
	body, err := d.getJSON(cctx, d.suggestURL+url.QueryEscape(strings.TrimSpace(name)))
	if err != nil {
		return nil, err
	}
	var items []doubanSuggestion
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, err
	}
	at := time.Now()
	if len(items) == 0 {
		// An empty answer may be transient throttling; retry after ~2 days.
		at = at.Add(-(doubanSugTTL - 48*time.Hour))
	}
	d.store("sug", key, doubanEntry{at: at, items: items})
	return items, nil
}

// Words returns the search-suggestion terms (related names & titles).
func (d *DoubanClient) Words(ctx context.Context, name string) ([]string, error) {
	key := normPerson(name)
	if key == "" {
		return nil, errors.New("empty name")
	}
	if ent, ok := d.lookup("words", key, doubanWordsTTL); ok {
		return ent.words, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 2400*time.Millisecond)
	defer cancel()
	body, err := d.getJSON(cctx, d.wordsURL+url.QueryEscape(strings.TrimSpace(name)))
	if err != nil {
		return nil, err
	}
	var doc struct {
		Words []string `json:"words"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	d.store("words", key, doubanEntry{at: time.Now(), words: doc.Words})
	return doc.Words, nil
}

func isLatinKey(key string) bool {
	if key == "" {
		return false
	}
	for _, r := range key {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

// latinShortName turns "Alan Sidney Patrick Rickman" into "Alan Rickman"
// (first + last word) so a full-name cast field still finds the common name.
func latinShortName(name string) string {
	parts := strings.Fields(strings.TrimSpace(name))
	if len(parts) < 3 {
		return ""
	}
	for _, p := range parts {
		for _, r := range p {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
				return ""
			}
		}
	}
	return parts[0] + " " + parts[len(parts)-1]
}

// baikeTitleMatches accepts either the exact lemma title or, for a Latin
// query (e.g. "Alan Rickman"), a Chinese lemma whose text names that person.
func baikeTitleMatches(doc baikeDoc, key string) bool {
	if normPerson(doc.Title) == key {
		return true
	}
	if !isLatinKey(key) {
		return false
	}
	return strings.Contains(normPerson(doc.Title+" "+doc.Desc+" "+doc.Abstract), key)
}

func normalizeDoubanImg(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return ""
	}
	if strings.HasPrefix(u, "//") {
		u = "https:" + u
	}
	parsed, err := url.Parse(u)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if !strings.HasSuffix(host, "doubanio.com") && !strings.HasSuffix(host, "douban.com") {
		return ""
	}
	return u
}

type baikeDoc struct {
	Title       string `json:"title"`
	Desc        string `json:"desc"`
	Abstract    string `json:"abstract"`
	Image       string `json:"image"`
	AbstractPic string `json:"abstractPic"`
}

var filmProfessionWords = []string{
	"演员", "导演", "艺人", "歌手", "主持人", "配音", "表演", "出演", "主演", "电影",
	"电视剧", "影视", "模特", "相声", "喜剧", "戏剧", "京剧", "舞蹈", "编剧", "制片",
	"action", "actor", "actress", "director", "singer",
}

func looksLikeFilmPerson(doc baikeDoc) bool {
	blob := strings.ToLower(doc.Desc + " " + doc.Abstract)
	for _, w := range filmProfessionWords {
		if strings.Contains(blob, w) {
			return true
		}
	}
	return false
}

// baikeThumb bounds the portrait to a 240px square on Baidu's image CDN so
// cast cards never download full-size (300 KB+) headshots.
func baikeThumb(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if !strings.HasSuffix(host, ".bcebos.com") && !strings.HasSuffix(host, ".baidu.com") &&
		!strings.HasSuffix(host, ".bdimg.com") && !strings.HasSuffix(host, ".bdstatic.com") {
		return ""
	}
	return "https://" + u.Host + u.Path + "?x-bce-process=image/resize,m_fill,w_240,h_240/format,f_auto"
}

// BaikePhoto resolves a portrait from Baidu Baike's lemma card API. It is the
// primary source: accurate for Chinese film/TV cast and not rate-limited like
// douban's suggest endpoint. Cross-discipline lemmas (e.g. 于谦 the Ming
// official) are rejected unless the summary mentions a film/TV profession.
func (d *DoubanClient) BaikePhoto(ctx context.Context, name string) (string, error) {
	if d == nil {
		return "", nil
	}
	name = strings.TrimSpace(name)
	key := normPerson(name)
	if key == "" {
		return "", errors.New("empty name")
	}
	if ent, ok := d.lookup("baike", key, doubanSugTTL); ok {
		if len(ent.words) > 0 {
			return ent.words[0], nil
		}
		return "", nil
	}
	body, err := d.getJSONGo(ctx, d.baikeURL+url.QueryEscape(name), "https://baike.baidu.com/")
	if err != nil {
		return "", err
	}
	var doc baikeDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", err
	}
	at := time.Now()
	img := ""
	if baikeTitleMatches(doc, key) && looksLikeFilmPerson(doc) {
		raw := doc.Image
		if raw == "" {
			raw = doc.AbstractPic
		}
		img = baikeThumb(raw)
	}
	if img == "" {
		// Mark the miss; retry after ~2 days (short TTL) in case the lemma is created later.
		at = at.Add(-(doubanSugTTL - 48*time.Hour))
		d.store("baike", key, doubanEntry{at: at, words: []string{}, items: []doubanSuggestion{}})
		return "", nil
	}
	d.store("baike", key, doubanEntry{at: at, words: []string{img}})
	return img, nil
}

// BaikeWorks extracts titles mentioned in the lemma's abstract (《...》) so a
// cold person search can probe those titles on the movie sources even when
// douban's suggestion endpoint is throttled.
func (d *DoubanClient) BaikeWorks(ctx context.Context, name string) ([]string, error) {
	if d == nil {
		return nil, nil
	}
	name = strings.TrimSpace(name)
	key := normPerson(name)
	if key == "" {
		return nil, errors.New("empty name")
	}
	if ent, ok := d.lookup("baikew", key, doubanSugTTL); ok {
		out := make([]string, len(ent.words))
		copy(out, ent.words)
		return out, nil
	}
	body, err := d.getJSONGo(ctx, d.baikeURL+url.QueryEscape(name), "https://baike.baidu.com/")
	if err != nil {
		return nil, err
	}
	var doc baikeDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	var works []string
	seen := map[string]bool{}
	if baikeTitleMatches(doc, key) && looksLikeFilmPerson(doc) {
		rest := doc.Abstract
		for len(works) < 10 {
			i := strings.Index(rest, "《")
			if i < 0 {
				break
			}
			sub := rest[i+len("《"):]
			j := strings.Index(sub, "》")
			if j < 0 {
				break
			}
			w := strings.TrimSpace(sub[:j])
			rest = sub[j+len("》"):]
			n := len([]rune(w))
			if n < 2 || n > 24 || strings.ContainsAny(w, "《》\n") {
				continue
			}
			if seen[w] {
				continue
			}
			seen[w] = true
			works = append(works, w)
		}
	}
	at := time.Now()
	if len(works) == 0 {
		at = at.Add(-(doubanSugTTL - 48*time.Hour))
	}
	d.store("baikew", key, doubanEntry{at: at, words: works})
	out := make([]string, len(works))
	copy(out, works)
	return out, nil
}

// CastPhotoURL resolves a portrait URL for an actor/director name. Baidu
// Baike is tried first, then douban subject_suggest as a fallback. An empty
// string with nil error means "definitively not found"; a non-nil error means
// upstream was unreachable (callers treat both as fallback-to-initial).
func (d *DoubanClient) CastPhotoURL(ctx context.Context, name string) (string, error) {
	if d == nil {
		return "", nil
	}
	name = strings.TrimSpace(name)
	if n := len([]rune(name)); n < 2 || n > 40 {
		return "", errors.New("invalid name")
	}
	// English full names ("Alan Sidney Patrick Rickman") first try the short
	// form ("Alan Rickman"); each variant is attempted on Baike then douban.
	names := []string{name}
	if alt := latinShortName(name); alt != "" {
		names = append(names, alt)
	}
	for _, n := range names {
		if img, berr := d.BaikePhoto(ctx, n); berr == nil && img != "" {
			return img, nil
		}
	}
	var lastErr error
	for _, n := range names {
		items, err := d.Suggest(ctx, n)
		if err != nil {
			lastErr = err
			continue
		}
		want := normPerson(n)
		// Prefer exact-name celebrity entries (Chinese title or English
		// subtitle); fall back to a celebrity whose title starts with it.
		fallback := ""
		for _, it := range items {
			if it.Type != "" && it.Type != "celebrity" {
				continue
			}
			img := normalizeDoubanImg(it.Img)
			if img == "" {
				continue
			}
			nt := normPerson(it.Title)
			ns := normPerson(it.SubTitle)
			if nt == want || (ns != "" && ns == want) {
				return img, nil
			}
			if fallback == "" && want != "" && strings.HasPrefix(nt, want) && len([]rune(nt)) <= len([]rune(want))+2 {
				fallback = img
			}
		}
		if fallback != "" {
			return fallback, nil
		}
	}
	if lastErr != nil && len(names) == 1 {
		return "", lastErr
	}
	return "", nil
}
