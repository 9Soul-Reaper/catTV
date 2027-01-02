package source

import (
	"testing"

	"mujian/internal/model"
)

func relatedDetail() *model.Detail {
	return &model.Detail{
		MediaItem: model.MediaItem{
			ID: "s:1", Source: "s", SourceName: "源", VodID: "1",
			Title: "流浪地球", Year: "2019", Type: "电影 / 科幻 / 冒险", Area: "大陆", Lang: "国语",
			Actors: "吴京,屈楚萧", Director: "郭帆",
		},
	}
}

func TestScoreRelatedRejectsUnrelated(t *testing.T) {
	d := relatedDetail()
	cand := model.MediaItem{
		ID: "s:9", Source: "s", VodID: "9", Title: "甄嬛传", Year: "2011",
		Type: "电视剧 / 古装 / 宫廷", Area: "大陆", Lang: "国语", Actors: "孙俪", Director: "郑晓龙",
	}
	score, reason := scoreRelated(d, cand)
	if score >= relatedMinScore {
		t.Fatalf("unrelated scored %d (%q), threshold %d", score, reason, relatedMinScore)
	}
}

func TestScoreRelatedRanksSameActorAndSeries(t *testing.T) {
	d := relatedDetail()
	sameActor := model.MediaItem{ID: "s:2", Source: "s", VodID: "2", Title: "战狼2", Year: "2017", Type: "电影 / 动作", Actors: "吴京,弗兰克·格里罗", Director: "吴京"}
	sameSeries := model.MediaItem{ID: "s:3", Source: "s", VodID: "3", Title: "流浪地球2", Year: "2023", Type: "电影 / 科幻", Actors: "刘德华", Director: "其他导演"}
	sameYearType := model.MediaItem{ID: "s:4", Source: "s", VodID: "4", Title: "飞驰人生", Year: "2019", Type: "电影 / 喜剧", Area: "大陆", Actors: "沈腾", Director: "韩寒"}
	unrelated := model.MediaItem{ID: "s:5", Source: "s", VodID: "5", Title: "某短剧", Year: "2024", Type: "短剧", Actors: "路人甲"}

	sa, _ := scoreRelated(d, sameActor)
	ss, _ := scoreRelated(d, sameSeries)
	st, _ := scoreRelated(d, sameYearType)
	su, _ := scoreRelated(d, unrelated)
	if sa < relatedMinScore || ss < relatedMinScore {
		t.Fatalf("expected actor/series matches above threshold: actor=%d series=%d", sa, ss)
	}
	if sa <= st || ss <= st {
		t.Fatalf("actor(%d)/series(%d) should outrank same-year-type(%d)", sa, ss, st)
	}
	if su >= relatedMinScore {
		t.Fatalf("stray short drama should be filtered out, got %d", su)
	}
	_, rActor := scoreRelated(d, sameActor)
	if rActor == "" || !contains(rActor, "同主演") {
		t.Fatalf("actor reason = %q", rActor)
	}
	_, rSeries := scoreRelated(d, sameSeries)
	if !contains(rSeries, "同系列") {
		t.Fatalf("series reason = %q", rSeries)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestRelatedForSortsAndDedupes(t *testing.T) {
	m := &Manager{}
	d := relatedDetail()
	m.aggItems = []model.MediaItem{
		{ID: "s:2", Source: "s", VodID: "2", Title: "战狼2", Year: "2017", Type: "电影 / 动作", Actors: "吴京", Poster: "p2"},
		{ID: "a:2", Source: "a", VodID: "2", Title: "战狼2", Year: "2017", Type: "电影 / 动作", Actors: "吴京", Poster: "p2"},
		{ID: "s:3", Source: "s", VodID: "3", Title: "流浪地球2", Year: "2023", Type: "电影 / 科幻", Actors: "刘德华", Poster: "p3"},
		{ID: "s:4", Source: "s", VodID: "4", Title: "飞驰人生", Year: "2019", Type: "电影 / 喜剧", Actors: "沈腾", Poster: "p4"},
		{ID: "s:1", Source: "s", VodID: "1", Title: "流浪地球", Year: "2019", Type: "电影 / 科幻", Actors: "吴京", Poster: "p1"},
		{ID: "s:5", Source: "s", VodID: "5", Title: "无关短剧", Year: "2024", Type: "短剧", Actors: "路人"},
	}
	out := m.RelatedFor(d, 10)
	if len(out) < 2 {
		t.Fatalf("related len = %d", len(out))
	}
	titles := map[string]int{}
	for i, r := range out {
		titles[r.Item.Title] = i
		if r.Reason == "" {
			t.Fatalf("item %q has no reason", r.Item.Title)
		}
	}
	if _, dup := titles["流浪地球2"]; !dup {
		t.Fatal("same-series title missing")
	}
	if _, ok := titles["无关短剧"]; ok {
		t.Fatal("unrelated short drama leaked into related")
	}
	if _, ok := titles["流浪地球"]; ok {
		t.Fatal("the title itself leaked into related")
	}
	if out[0].Score < out[len(out)-1].Score {
		t.Fatalf("related not sorted by score: %+v", out)
	}
}

func TestSeriesKey(t *testing.T) {
	if seriesKey("庆余年第二季") != "庆余年" {
		t.Fatalf("seriesKey(庆余年第二季) = %q", seriesKey("庆余年第二季"))
	}
	if seriesKey("流浪地球2") != seriesKey("流浪地球") {
		t.Fatalf("franchise keys differ: %q vs %q", seriesKey("流浪地球2"), seriesKey("流浪地球"))
	}
	if seriesKey("流浪地球2") == seriesKey("三体") {
		t.Fatal("distinct titles collided")
	}
}
