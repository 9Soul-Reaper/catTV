package source

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mujian/internal/model"
)

func TestAdultCategoryAndLiveFilters(t *testing.T) {
	for _, name := range []string{"理论片", "伦理片", "福利", "写真", "成人动漫", "情色"} {
		if !IsAdultCategoryName(name) {
			t.Errorf("IsAdultCategoryName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"电影", "连续剧", "综艺", "动漫", "纪录片"} {
		if IsAdultCategoryName(name) {
			t.Errorf("IsAdultCategoryName(%q) = true, want false", name)
		}
	}
	if !IsAdultLiveChannel("午夜剧场", "影视") || !IsAdultLiveChannel("CCTV-1", "成人频道") {
		t.Error("adult live channel/group was not detected")
	}
	if IsAdultLiveChannel("CCTV-1 综合", "央视") {
		t.Error("CCTV-1 flagged as adult")
	}
	if !IsJunkLiveChannel("福利电影", "综合") {
		t.Error("promo live group was not detected")
	}
}

func TestItemFilteredByAdultCategoryIDEvenWithCleanTitle(t *testing.T) {
	c := NewCMS(model.SourceConfig{Key: "t", Name: "test", Kind: "cms", API: "http://127.0.0.1/"}, http.DefaultClient)
	body := `{"class":[{"type_id":1,"type_name":"电影"},{"type_id":20,"type_name":"理论片"}],"list":[
		{"vod_id":1,"vod_name":"普通电影","type_id":1,"type_name":"电影","vod_play_url":"第1集$https://x/1.m3u8"},
		{"vod_id":2,"vod_name":"秘密花园","type_id":20,"type_name":"理论片","vod_play_url":"第1集$https://x/2.m3u8"}
	]}`
	items, cats, _, err := c.parseJSONItems([]byte(body), "http://127.0.0.1/")
	if err != nil {
		t.Fatal(err)
	}
	if len(cats) != 1 || cats[0].Name != "电影" {
		t.Fatalf("cats = %+v, want only 电影", cats)
	}
	if len(items) != 1 || items[0].VodID != "1" {
		t.Fatalf("items = %+v, want only vod 1 (adult category row dropped)", items)
	}
	if !c.isAdultCatID("20") {
		t.Fatal("adult category id 20 was not remembered")
	}
	// A detail whose row belongs to the adult category must be refused.
	if d := c.detailFromMap(map[string]any{
		"vod_id": 2, "vod_name": "秘密花园", "type_id": 20, "type_name": "理论片",
		"vod_play_url": "第1集$https://x/2.m3u8",
	}, "http://127.0.0.1/", "2"); d != nil {
		t.Fatalf("adult detail leaked: %+v", d)
	}
}

func TestXMLItemsAndDetailFiltered(t *testing.T) {
	c := NewCMS(model.SourceConfig{Key: "t", Name: "test", Kind: "cms", API: "http://127.0.0.1/"}, http.DefaultClient)
	body := `<?xml version="1.0"?><rss><list>
		<video><id>1</id><name>正常影片</name><type>电影</type><play_url>第1集$https://x/1.m3u8</play_url></video>
		<video><id>2</id><name>秘密花园</name><type>理论片</type><play_url>第1集$https://x/2.m3u8</play_url></video>
	</list></rss>`
	items, _, _, err := c.parseXMLItems([]byte(body), "http://127.0.0.1/")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].VodID != "1" {
		t.Fatalf("xml items = %+v, want only vod 1", items)
	}
	c2 := NewCMS(model.SourceConfig{Key: "t2", Name: "test", Kind: "cms", API: "http://127.0.0.1/"}, http.DefaultClient)
	d := c2.detailFromXML(&xmlCMS{List: []xmlVideo{{
		ID: "9", Name: "秘密花园", Type: "理论片", PlayFrom: "a", PlayURL: "第1集$https://x/9.m3u8",
	}}}, "http://127.0.0.1/", "9")
	if d != nil {
		t.Fatalf("adult xml detail leaked: %+v", d)
	}
}

func TestAuditCatalogCountsAdultCatsRowsAndAds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch r.URL.Query().Get("ac") {
		case "list":
			_, _ = w.Write([]byte(`{"class":[
				{"type_id":1,"type_name":"电影"},{"type_id":2,"type_name":"连续剧"},
				{"type_id":20,"type_name":"理论片"},{"type_id":21,"type_name":"福利"}]}`))
		default:
			_, _ = w.Write([]byte(`{"list":[
				{"vod_id":1,"vod_name":"普通新片","type_name":"电影","type_id":1},
				{"vod_id":2,"vod_name":"另一部新片","type_name":"连续剧","type_id":2},
				{"vod_id":3,"vod_name":"秘密花园","type_name":"理论片","type_id":20},
				{"vod_id":4,"vod_name":"普通新片2","type_name":"电影","type_id":1,"vod_remarks":"请收藏本站最新地址"}
			]}`))
		}
	}))
	defer srv.Close()
	c := NewCMS(model.SourceConfig{Key: "a", Name: "audit", Kind: "cms", API: srv.URL + "/api.php/provide/vod/"}, srv.Client())
	au := c.AuditCatalog(context.Background())
	if !au.OK {
		t.Fatal("audit did not run")
	}
	if au.Raw != 4 || au.Adult != 1 {
		t.Fatalf("audit raw=%d adult=%d, want 4/1", au.Raw, au.Adult)
	}
	if au.Ads == 0 {
		t.Fatal("ad row was not detected")
	}
	joined := strings.Join(au.AdultCats, ",")
	if !strings.Contains(joined, "理论片") || !strings.Contains(joined, "福利") {
		t.Fatalf("adult categories = %v", au.AdultCats)
	}
}

func TestDetailRejectsAdultRowFromLiveServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"list":[{"vod_id":7,"vod_name":"秘密花园","type_name":"理论片","vod_play_url":"第1集$https://x/7.m3u8"}]}`))
	}))
	defer srv.Close()
	c := NewCMS(model.SourceConfig{Key: "a", Name: "audit", Kind: "cms", API: srv.URL + "/api.php/provide/vod/"}, srv.Client())
	if d, err := c.Detail(context.Background(), "7"); err == nil || d != nil {
		t.Fatalf("adult detail should fail, got d=%+v err=%v", d, err)
	}
}
