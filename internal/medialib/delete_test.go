package medialib

import (
	"context"
	"strings"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
)

func TestDeleteAndHidden(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()

	it := MediaItem{
		CacheKey:   "0123456789abcdef0123456789abcdef01234567",
		AccountID:  7,
		DriveType:  "quark",
		Category:   "movie",
		Title:      "沙丘",
		Year:       2021,
		PosterPath: "https://img9.doubanio.com/view/photo/s_ratio_poster/public/p1.jpg",
		Scraped:    true,
		UpdatedAt:  "2026-01-01 00:00:00",
	}
	if err := Upsert(it); err != nil {
		t.Fatal(err)
	}
	if got, err := Get(it.CacheKey); err != nil || got == nil || got.Title != "沙丘" {
		t.Fatalf("缓存写入失败: got=%+v err=%v", got, err)
	}
	deleted, err := Delete(it.CacheKey)
	if err != nil || deleted == nil || deleted.Title != "沙丘" {
		t.Fatalf("删除失败: deleted=%+v err=%v", deleted, err)
	}
	if got, _ := Get(it.CacheKey); got != nil {
		t.Fatal("删除后仍可读取到条目")
	}
	if !IsHidden(it.CacheKey) {
		t.Fatal("删除后应记入隐藏表，避免下次扫描复活")
	}
	if _, err := Delete(it.CacheKey); err != nil {
		t.Fatal(err)
	}
	// 扫描时隐藏条目应被跳过
	if _, err := scanWith(context.Background(), scanOptions{Force: true, MaxFile: 10, MaxDeep: 1}); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(it.CacheKey); got != nil {
		t.Fatal("隐藏条目不应被扫描恢复")
	}
}

func TestRemoveSeason(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()

	it := MediaItem{
		CacheKey:  "abcdef0123456789abcdef0123456789abcdef01",
		AccountID: 7, DriveType: "quark", Category: "tv", Title: "绝命毒师", Year: 2008,
		FileCount: 3, Size: 300, Scraped: true,
		Seasons: []SeasonInfo{
			{Season: 1, FolderName: "Season 01", FolderPath: "CloudMediaHub/tv/绝命毒师 (2008)/Season 01", FileCount: 2, Size: 200},
			{Season: 2, FolderName: "Season 02", FolderPath: "CloudMediaHub/tv/绝命毒师 (2008)/Season 02", FileCount: 1, Size: 100},
		},
	}
	if err := Upsert(it); err != nil {
		t.Fatal(err)
	}
	updated, showRemoved, err := RemoveSeason(it.CacheKey, 1)
	if err != nil || showRemoved || updated == nil {
		t.Fatalf("删除第一季失败: updated=%+v removed=%v err=%v", updated, showRemoved, err)
	}
	if len(updated.Seasons) != 1 || updated.Seasons[0].Season != 2 || updated.FileCount != 1 || updated.Size != 100 {
		t.Fatalf("删除第一季后统计错误: %+v", updated)
	}
	updated, showRemoved, err = RemoveSeason(it.CacheKey, 2)
	if err != nil || !showRemoved {
		t.Fatalf("删除最后一季应移除整剧: removed=%v err=%v", showRemoved, err)
	}
	if got, _ := Get(it.CacheKey); got != nil {
		t.Fatal("所有季删除后应移除作品记录")
	}
}

func TestScanAndDeleteUseConfiguredMediaRoot(t *testing.T) {
	setupMediaLibTest(t)
	paths := db.GetSettings().Paths.Normalize()
	if got := drives.CategoryRootForAccount(0, "movie"); got != strings.Trim(paths.MovieRoot, "/") {
		t.Fatalf("扫描电影根目录与配置不一致: %s vs %s", got, paths.MovieRoot)
	}
	if got := drives.CategoryRootForAccount(0, "tv"); got != strings.Trim(paths.TVRoot, "/") {
		t.Fatalf("扫描剧集根目录与配置不一致: %s vs %s", got, paths.TVRoot)
	}
	core.InitCrypto()
	acc, err := drives.CreateAccount("测试夸克", drives.Quark, drives.Credentials{"cookie": "__pus=1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	extra := map[string]any{"hubFolders": drives.HubFolders{
		Root: "d_root", Movie: "d_movies", TV: "d_tv", Temp: "d_temp",
		MovieRoot: paths.MovieRoot, TVRoot: paths.TVRoot,
	}}
	if _, err := db.DB.Exec("UPDATE drive_accounts SET extra_json = ? WHERE id = ?", db.ToJSON(extra), acc.ID); err != nil {
		t.Fatal(err)
	}
	adapter := &sidecarTestAdapter{files: []drives.DriveFile{{ID: "d_work", Name: "沙丘 (2021)", IsDir: true}}}
	for _, folderPath := range []string{"PanShelve/movies/沙丘 (2021)", "CloudMediaHub/movies/沙丘 (2021)", "movies/沙丘 (2021)"} {
		if got := findFolderByPath(adapter, acc, folderPath); got != "d_work" {
			t.Fatalf("路径 %s 应定位到 d_work，实际 %q", folderPath, got)
		}
	}
}
