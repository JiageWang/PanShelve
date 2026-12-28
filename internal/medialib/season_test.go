package medialib

import (
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/db"
)

func TestBuildSeasonsTwoLevel(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()

	item := MediaItem{
		Category: "tv", FolderName: "绝命毒师 (2008)", FolderPath: "PanShelve/tv/绝命毒师 (2008)",
		TmdbID: 1396,
	}
	g := workGroup{Files: []collectedFile{
		{ID: "f1", Name: "绝命毒师 S01E01.mkv", Size: 100, ParentID: "dir_s01", RelDir: "绝命毒师 (2008)/Season 01"},
		{ID: "f2", Name: "绝命毒师 S01E02.mkv", Size: 200, ParentID: "dir_s01", RelDir: "绝命毒师 (2008)/Season 01"},
		{ID: "f3", Name: "绝命毒师 S02E01.mkv", Size: 300, ParentID: "dir_s02", RelDir: "绝命毒师 (2008)/Season 02"},
	}}
	seasons := buildSeasons(item, g)
	if len(seasons) != 2 {
		t.Fatalf("应聚合出 2 季, got %d: %+v", len(seasons), seasons)
	}
	if seasons[0].Season != 1 || seasons[0].FolderName != "Season 01" || seasons[0].FileCount != 2 ||
		seasons[0].Size != 300 || seasons[0].FolderID != "dir_s01" ||
		seasons[0].FolderPath != "PanShelve/tv/绝命毒师 (2008)/Season 01" {
		t.Fatalf("第一季聚合错误: %+v", seasons[0])
	}
	if seasons[1].Season != 2 || seasons[1].FolderName != "Season 02" || seasons[1].FileCount != 1 ||
		seasons[1].FolderID != "dir_s02" {
		t.Fatalf("第二季聚合错误: %+v", seasons[1])
	}
}
