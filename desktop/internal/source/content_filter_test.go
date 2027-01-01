package source

import (
	"testing"

	"mujian/internal/model"
)

func TestIsAdultContent(t *testing.T) {
	cases := []struct {
		title, typ, remarks, actors, dir string
		want                             bool
	}{
		{"庆余年", "国产剧", "全46集", "张若昀", "孙皓", false},
		{"三体", "科幻", "HD", "", "", false},
		{"深夜档福利合集", "伦理片", "高清中字", "", "", true},
		{"麻豆传媒出品", "理论片", "", "", "", true},
		{" Playboy 摄影写真", "写真", "", "", "", true},
	}
	for _, c := range cases {
		if got := IsAdultContent(c.title, c.typ, c.remarks, c.actors, c.dir); got != c.want {
			t.Errorf("IsAdultContent(%q,%q,%q,%q,%q) = %v, want %v", c.title, c.typ, c.remarks, c.actors, c.dir, got, c.want)
		}
	}
}

func TestIsJunkTypeAndSpam(t *testing.T) {
	if !IsJunkType("短剧") || !IsJunkType("微短剧") || !IsJunkType("爽文短剧") {
		t.Error("short-drama types must be junk")
	}
	if IsJunkType("国产剧") || IsJunkType("科幻片") {
		t.Error("normal categories must not be junk")
	}
	if !IsSpamItem("今日更新完整版点击进群观看") {
		t.Error("promo titles must be spam")
	}
	if IsSpamItem("漫长的季节") {
		t.Error("normal titles must not be spam")
	}
}

func TestCleanText(t *testing.T) {
	if got := CleanText("  庆余年  最新地址 www.example.com 请收藏  "); got != "庆余年" {
		t.Errorf("CleanText promo leak = %q", got)
	}
	if got := CleanText(""); got != "" {
		t.Errorf("CleanText empty = %q", got)
	}
}

func TestGroupItemsForQueryRanking(t *testing.T) {
	q := "庆余年"
	items := []model.MediaItem{
		{ID: "b", Title: "庆余年之大赵逍遥王", VodID: "b", Year: "2021"},
		{ID: "a", Title: "庆余年", VodID: "a", Year: "2019"},
		{ID: "c", Title: "与凤行", VodID: "c", Year: "2024"},
	}
	groups := GroupItemsForQuery(items, q)
	if len(groups) != 3 {
		t.Fatalf("groups = %d, want 3", len(groups))
	}
	// Exact title first, contained near-name second, unrelated last.
	if groups[0].Title != "庆余年" {
		t.Fatalf("first group = %q, want exact match first", groups[0].Title)
	}
	if len(groups[0].Items) != 1 || groups[0].Items[0].ID != "a" {
		t.Fatalf("exact group items = %+v", groups[0].Items)
	}
	if groups[1].Title != "庆余年之大赵逍遥王" {
		t.Fatalf("second group = %q", groups[1].Title)
	}
	if groups[2].Title != "与凤行" {
		t.Fatalf("unrelated group should be last, got %q", groups[2].Title)
	}
}

func TestGroupItemsForQueryPrefix(t *testing.T) {
	groups := GroupItemsForQuery([]model.MediaItem{
		{ID: "x", Title: "庆余年第二季", VodID: "x"},
		{ID: "y", Title: "庆余年第二季", VodID: "y", Source: "s2"},
	}, "庆余年")
	if len(groups) != 1 || groups[0].Title != "庆余年第二季" || len(groups[0].Items) != 2 {
		t.Fatalf("prefix groups = %+v", groups)
	}
}
