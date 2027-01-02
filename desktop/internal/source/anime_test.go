package source

import (
	"testing"

	"mujian/internal/model"
)

func TestAnimeCategoriesResolve(t *testing.T) {
	for _, c := range AnimeCategories {
		want := c.Name
		if c.ID == "anime" {
			want = "动漫" // shared with the global category set
		}
		if categoryName(c.ID) != want {
			t.Fatalf("categoryName(%q) = %q, want %q", c.ID, categoryName(c.ID), want)
		}
		if len(categoryAliases[c.ID]) == 0 {
			t.Fatalf("anime category %q has no aliases", c.ID)
		}
	}
	cases := []struct {
		typ, cat string
		want     bool
	}{
		{"国产动漫", "anime", true},
		{"日韩动漫", "anime", true},
		{"动漫片", "anime", true},
		{"日韩动漫", "anime_jp", true},
		{"国产动漫", "anime_jp", false},
		{"国产动漫", "anime_cn", true},
		{"动漫电影", "anime_movie", true},
		{"动画片", "anime_movie", true},
		{"动作片", "anime", false},
		{"动漫", "anime", true},
	}
	for _, tc := range cases {
		it := model.MediaItem{Type: tc.typ}
		if got := categoryMatches(it, tc.cat); got != tc.want {
			t.Fatalf("categoryMatches(type=%q, cat=%q) = %v, want %v", tc.typ, tc.cat, got, tc.want)
		}
	}
	if classifyType("动漫") != "anime" {
		t.Fatalf("classifyType(动漫) = %q", classifyType("动漫"))
	}
}

func TestAnimeSourceListIsMarked(t *testing.T) {
	if len(presetAnimeSources) == 0 {
		t.Fatal("no dedicated anime sources configured")
	}
	for _, a := range presetAnimeSources {
		if a.Name == "" || a.URL == "" {
			t.Fatalf("incomplete anime entry: %+v", a)
		}
		if !nameLooksClean(a.Name) {
			t.Fatalf("anime source name rejected: %s", a.Name)
		}
	}
	if presetGroupForAPI(presetAnimeSources[0].URL) == "" {
		t.Fatal("anime source group lookup failed")
	}
}
