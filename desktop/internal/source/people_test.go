package source

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mujian/internal/model"
)

func TestSplitPeople(t *testing.T) {
	got := splitPeople("吴京 / 张译(饰 冷锋), 李九霄、未知；吴京")
	want := []string{"吴京", "张译", "李九霄"}
	if len(got) != len(want) {
		t.Fatalf("splitPeople = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("splitPeople[%d] = %q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}
}

func TestPeopleIndexRememberPersistWorks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "index.json")
	p := loadPeopleIndex(path)
	p.Remember([]model.MediaItem{
		{ID: "s:1", Source: "s", SourceName: "源", VodID: "1", Title: "流浪地球", Year: "2019", Actors: "吴京,屈楚萧", Director: "郭帆", Description: "很长的简介"},
		{ID: "s:2", Source: "s", SourceName: "源", VodID: "2", Title: "战狼2", Year: "2017", Actors: "吴京", Director: "吴京"},
		{ID: "s:3", Source: "s", SourceName: "源", VodID: "3", Title: "长津湖", Year: "2021", Actors: "吴京 / 易烊千玺", Director: "陈凯歌"},
	})
	if !p.HasPerson("吴京") {
		t.Fatal("HasPerson(吴京) = false")
	}
	if p.HasPerson("吴") {
		t.Fatal("HasPerson should require the full name")
	}
	works := p.Works("吴京")
	if len(works) != 3 {
		t.Fatalf("Works len = %d, want 3", len(works))
	}
	if works[0].Title != "长津湖" || works[1].Title != "流浪地球" {
		t.Fatalf("Works order = %v", []string{works[0].Title, works[1].Title, works[2].Title})
	}
	if works[0].Description != "" {
		t.Fatal("slimForPeople kept description")
	}
	// Persist and reload.
	p.Flush()
	p2 := loadPeopleIndex(path)
	if got := p2.Works("吴京"); len(got) != 3 {
		t.Fatalf("reloaded works = %d", len(got))
	}
	if got := p2.Works("郭帆"); len(got) == 0 {
		t.Fatal("director not indexed")
	}
}

func TestSplitPeopleMergesWesternName(t *testing.T) {
	got := splitPeople("Alan, Sidney, Patrick, Rickman, 吴京")
	if len(got) != 2 || got[0] != "Alan Sidney Patrick Rickman" || got[1] != "吴京" {
		t.Fatalf("splitPeople merged = %v", got)
	}
	// Names that already contain a space are kept as separate people.
	got2 := splitPeople("Tom Hanks, Brad Pitt")
	if len(got2) != 2 || got2[0] != "Tom Hanks" || got2[1] != "Brad Pitt" {
		t.Fatalf("multi-word names broken: %v", got2)
	}
}

func TestCastPhotoURLEnglishFullName(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "Alan Rickman" {
			_, _ = w.Write([]byte(`{"title":"艾伦·里维曼","desc":"英国男演员、导演","abstract":"艾伦·里维曼（Alan Rickman，1946年—2016年），英国男演员。","image":"https://bkimg.cdn.bcebos.com/pic/rickman"}`))
			return
		}
		if strings.HasPrefix(r.URL.Query().Get("q"), "Alan Sidney") {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	dc := newDoubanClient(t.TempDir())
	dc.noCurl = true
	dc.baikeURL = srv.URL + "/baike?q="
	img, err := dc.CastPhotoURL(context.Background(), "Alan Sidney Patrick Rickman")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://bkimg.cdn.bcebos.com/pic/rickman?x-bce-process=image/resize,m_fill,w_240,h_240/format,f_auto"
	if img != want {
		t.Fatalf("English full name photo = %q, want %q", img, want)
	}
	// Short name directly.
	if img2, _ := dc.CastPhotoURL(context.Background(), "Alan Rickman"); img2 != want {
		t.Fatalf("English short name photo = %q", img2)
	}
}

func TestCastPhotoURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "吴京" {
			_, _ = w.Write([]byte(`[{"title":"吴京","img":"https://img9.doubanio.com/view/celebrity/m/public/p1.jpg","type":"celebrity"},{"title":"战狼2","img":"https://img1.doubanio.com/x.jpg","type":"movie"}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	dc := newDoubanClient(t.TempDir())
	dc.noCurl = true
	dc.suggestURL = srv.URL + "/sug?q="
	dc.baikeURL = srv.URL + "/baike?q=" // handler is not this path -> 404 -> no baike hit
	got, err := dc.CastPhotoURL(context.Background(), "吴京")
	if err != nil || got != "https://img9.doubanio.com/view/celebrity/m/public/p1.jpg" {
		t.Fatalf("CastPhotoURL = %q, %v", got, err)
	}
	if img, err := dc.CastPhotoURL(context.Background(), "萨日娜"); err != nil || img != "" {
		t.Fatalf("unknown person should be empty, got %q %v", img, err)
	}
	// Cached: works even after the upstream is gone.
	srv.Close()
	got2, err2 := dc.CastPhotoURL(context.Background(), "吴京")
	if err2 != nil || got2 != got {
		t.Fatalf("cached CastPhotoURL = %q, %v", got2, err2)
	}
}

func TestBaikePhotoFiltersAndResizes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("q") {
		case "余男":
			_, _ = w.Write([]byte(`{"title":"余男","desc":"中国内地女演员","abstract":"余男，中国内地女演员。","image":"https://bkimg.cdn.bcebos.com/pic/abc?x-bce-process=image/format,f_auto"}`))
		case "于谦":
			_, _ = w.Write([]byte(`{"title":"于谦","desc":"明朝政治家、军事家","abstract":"于谦，字廷益，明朝名臣。","image":"https://bkimg.cdn.bcebos.com/pic/def"}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	dc := newDoubanClient(t.TempDir())
	dc.noCurl = true
	dc.baikeURL = srv.URL + "/baike?q="
	img, err := dc.BaikePhoto(context.Background(), "余男")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://bkimg.cdn.bcebos.com/pic/abc?x-bce-process=image/resize,m_fill,w_240,h_240/format,f_auto"
	if img != want {
		t.Fatalf("BaikePhoto = %q, want %q", img, want)
	}
	if got, _ := dc.BaikePhoto(context.Background(), "于谦"); got != "" {
		t.Fatalf("non-film lemma accepted: %q", got)
	}
}

func TestBaikeWorksExtractsTitles(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("q") {
		case "吴京":
			_, _ = w.Write([]byte(`{"title":"吴京","desc":"中国内地男演员、导演","abstract":"2015年主演《战狼》，2017年自导自演《战狼2》，2019年出演《流浪地球》《流浪地球》《我和我的祖国》，获《大众电影》百花奖。"}`))
		case "张三":
			_, _ = w.Write([]byte(`{"title":"张三","desc":"明朝画家","abstract":"著有《山水图》。"}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	dc := newDoubanClient(t.TempDir())
	dc.noCurl = true
	dc.baikeURL = srv.URL + "/baike?q="
	works, err := dc.BaikeWorks(context.Background(), "吴京")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"战狼", "战狼2", "流浪地球", "我和我的祖国", "大众电影"}
	if len(works) != len(want) {
		t.Fatalf("works = %v, want %v", works, want)
	}
	for i := range want {
		if works[i] != want[i] {
			t.Fatalf("works[%d] = %q, want %q", i, works[i], want[i])
		}
	}
	if w, _ := dc.BaikeWorks(context.Background(), "张三"); len(w) != 0 {
		t.Fatalf("non-film lemma leaked works: %v", w)
	}
}

func TestBaikeThumbRejectsForeignHost(t *testing.T) {
	if got := baikeThumb("https://evil.example/a.jpg"); got != "" {
		t.Fatalf("foreign host accepted: %q", got)
	}
}

func TestNormalizeDoubanImgRejectsForeignHost(t *testing.T) {
	if got := normalizeDoubanImg("https://evil.example/x.jpg"); got != "" {
		t.Fatalf("foreign host accepted: %q", got)
	}
	if got := normalizeDoubanImg("//img1.doubanio.com/a.jpg"); got != "https://img1.doubanio.com/a.jpg" {
		t.Fatalf("protocol-relative img = %q", got)
	}
}

func TestPickProbeWords(t *testing.T) {
	got := pickProbeWords("吴京", []string{"吴京", "吴京安", "战狼2", "长津湖", "电影", "流浪地球"}, 3)
	joined := strings.Join(got, ",")
	if strings.Contains(joined, "吴京安") || strings.Contains(joined, "电影") {
		t.Fatalf("unexpected probe words: %v", got)
	}
	if len(got) != 3 || got[0] != "战狼2" || got[1] != "长津湖" || got[2] != "流浪地球" {
		t.Fatalf("probe words = %v", got)
	}
}

func TestLooksLikePersonQuery(t *testing.T) {
	for _, q := range []string{"吴京", "萨日娜", "Tom Hanks", "迪丽热巴·迪力木拉提"} {
		if !looksLikePersonQuery(q) {
			t.Fatalf("expected person-like: %q", q)
		}
	}
	for _, q := range []string{"战狼2", "电影", "流浪地球2", "a", ""} {
		if looksLikePersonQuery(q) {
			t.Fatalf("expected NOT person-like: %q", q)
		}
	}
}

func TestDoubanWordsCache(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"words": []string{"吴京", "战狼2", "长津湖"}})
	}))
	defer srv.Close()
	dc := newDoubanClient(t.TempDir())
	dc.noCurl = true
	dc.wordsURL = srv.URL + "/words?q="
	words, err := dc.Words(context.Background(), "吴京")
	if err != nil || len(words) != 3 {
		t.Fatalf("Words = %v, %v", words, err)
	}
	if _, err := os.Stat(dc.cachePath("words", normPerson("吴京"))); err != nil {
		t.Fatalf("words cache file missing: %v", err)
	}
}
