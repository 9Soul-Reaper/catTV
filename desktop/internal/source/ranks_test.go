package source

import (
	"context"
	"testing"
	"time"

	"mujian/internal/model"
)

func findBoard(boards []model.RankBoard, id string) *model.RankBoard {
	for i := range boards {
		if boards[i].ID == id {
			return &boards[i]
		}
	}
	return nil
}

func TestRanksLeadByScore(t *testing.T) {
	m := &Manager{}
	m.aggItems = []model.MediaItem{
		{ID: "a:1", Source: "a", VodID: "1", Title: "高分片", Score: "9.4", Year: "2024", Type: "电影 / 剧情", Poster: "p", Remarks: "HD"},
		{ID: "a:2", Source: "a", VodID: "2", Title: "低分片", Score: "5.1", Year: "2026", Type: "电影 / 剧情", Poster: "p"},
		{ID: "a:3", Source: "a", VodID: "3", Title: "无评分片", Year: "2026", Type: "电影 / 剧情", Poster: "p"},
		{ID: "a:4", Source: "a", VodID: "4", Title: "中分片", Score: "7.8", Year: "2021", Type: "电影 / 剧情", Poster: "p"},
	}
	m.aggAt = time.Now()
	boards, _ := m.Ranks(context.Background())
	hot := findBoard(boards, "hot")
	if hot == nil || len(hot.Items) < 3 {
		t.Fatalf("hot board missing or too short: %+v", boards)
	}
	if hot.Items[0].Title != "高分片" || hot.Items[0].Score != "9.4" {
		t.Fatalf("hot #1 = %q (%s), want 高分片 9.4", hot.Items[0].Title, hot.Items[0].Score)
	}
	if hot.Items[1].Title != "中分片" || hot.Items[2].Title != "低分片" {
		t.Fatalf("hot order = %v", []string{hot.Items[0].Title, hot.Items[1].Title, hot.Items[2].Title})
	}
	for _, b := range boards {
		for _, it := range b.Items {
			if it.Title == "无评分片" {
				t.Fatalf("unrated title leaked into board %s", b.ID)
			}
		}
	}
	high := findBoard(boards, "high")
	if high == nil || high.Items[0].Title != "高分片" {
		t.Fatalf("high board = %+v", high)
	}
}
