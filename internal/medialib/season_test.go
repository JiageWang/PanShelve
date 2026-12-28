package medialib

import (
	"encoding/json"
	"fmt"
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

func TestBuildSeasonsSortedAndEpisodes(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()

	item := MediaItem{Category: "tv", FolderName: "绝命毒师 (2008)", FolderPath: "PanShelve/tv/绝命毒师 (2008)"}
	files := []struct {
		id, name, dir, parent string
		size                  int64
	}{
		{"f1", "绝命毒师 S10E01.mkv", "Season 10", "dir_s10", 1000},
		{"f2", "绝命毒师 S01E02.mkv", "Season 01", "dir_s01", 200},
		{"f3", "绝命毒师 S02E01.mkv", "Season 02", "dir_s02", 300},
		{"f4", "绝命毒师 S01E01.mkv", "Season 01", "dir_s01", 100},
		{"f5", "绝命毒师 S01E10.mkv", "Season 01", "dir_s01", 400},
	}
	var g workGroup
	for _, f := range files {
		g.Files = append(g.Files, collectedFile{
			ID: f.id, Name: f.name, Size: f.size, ParentID: f.parent,
			RelDir: fmt.Sprintf("绝命毒师 (2008)/%s", f.dir),
		})
	}
	seasons := buildSeasons(item, g)
	if len(seasons) != 3 {
		t.Fatalf("应聚合出 3 季, got %d", len(seasons))
	}
	for i, want := range []int{1, 2, 10} {
		if seasons[i].Season != want {
			t.Fatalf("第 %d 个季序号应为 %d, got %d (%+v)", i, want, seasons[i].Season, seasons)
		}
	}
	eps := seasons[0].Episodes
	if len(eps) != 3 {
		t.Fatalf("第一季应包含 3 集, got %d: %+v", len(eps), eps)
	}
	for i, want := range []int{1, 2, 10} {
		if eps[i].Episode != want {
			t.Fatalf("第 %d 集序号应为 %d, got %d (%+v)", i, want, eps[i].Episode, eps)
		}
	}
	if eps[0].FileName != "绝命毒师 S01E01.mkv" || eps[0].Size != 100 {
		t.Fatalf("第一集文件信息错误: %+v", eps[0])
	}
}

func TestGetSortsLegacySeasons(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()

	raw, _ := json.Marshal([]SeasonInfo{
		{Season: 3, FolderName: "Season 03"},
		{Season: 1, FolderName: "Season 01"},
		{Season: 2, FolderName: "Season 02"},
	})
	_, err := db.DB.Exec(`INSERT INTO media_library (`+itemCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		"legacykey", 1, "acc", "quark", "tv", "", "", "", "", "", "剧集", "", 2020, "", "",
		0, "", "", "", 0, 1, 1, 1, string(raw), "2026-01-01")
	if err != nil {
		t.Fatal(err)
	}
	it, err := Get("legacykey")
	if err != nil || it == nil {
		t.Fatalf("读取失败: %v, %+v", err, it)
	}
	for i, want := range []int{1, 2, 3} {
		if it.Seasons[i].Season != want {
			t.Fatalf("历史数据季列表应按升序返回, 第 %d 项 got %d (%+v)", i, it.Seasons[i].Season, it.Seasons)
		}
	}
}
