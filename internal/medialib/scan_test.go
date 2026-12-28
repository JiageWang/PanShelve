package medialib

import (
	"context"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
)

func TestGroupWorks(t *testing.T) {
	files := []collectedFile{
		{ID: "f1", Name: "沙丘.2160p.mkv", Size: 100, ParentID: "p1", RelDir: "沙丘 (2021)"},
		{ID: "f2", Name: "S01E01.mkv", Size: 30, ParentID: "p2", RelDir: "黑镜 (2011)/Season 01"},
		{ID: "f3", Name: "S01E02.mkv", Size: 40, ParentID: "p2", RelDir: "黑镜 (2011)/Season 01"},
		{ID: "f4", Name: "loose.mkv", Size: 50, ParentID: "root", RelDir: ""},
	}
	groups := groupWorks(files)
	if len(groups) != 3 {
		t.Fatalf("期望 3 组作品，实际 %d: %+v", len(groups), groups)
	}
	byKey := map[string]workGroup{}
	for _, g := range groups {
		byKey[g.RelKey] = g
	}
	if g := byKey["黑镜 (2011)"]; g.FolderName != "黑镜 (2011)" || len(g.Files) != 2 {
		t.Fatalf("剧集季目录应归到剧名作品下: %+v", g)
	}
	if g := byKey[""]; len(g.Files) != 1 || g.Files[0].ID != "f4" {
		t.Fatalf("根目录散落文件应各自成组: %+v", g)
	}
}

func TestStoreCache(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	config.Load()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()

	it := MediaItem{
		CacheKey: "k1", AccountID: 2, AccountName: "夸克", DriveType: "quark", Category: "movie",
		ParentID: "p1", FileID: "f1", FileName: "dune.mkv", FolderName: "沙丘 (2021)",
		Title: "沙丘", Year: 2021, PosterPath: "/poster.jpg", Rating: 8.0, Scraped: true, FileCount: 1,
	}
	if err := Upsert(it); err != nil {
		t.Fatal("Upsert:", err)
	}
	got, err := Get("k1")
	if err != nil || got == nil {
		t.Fatalf("Get 失败: %v %+v", err, got)
	}
	if got.Title != "沙丘" || !got.Scraped || got.Rating != 8.0 {
		t.Fatalf("缓存字段不一致: %+v", got)
	}
	pp, err := PosterPath("k1")
	if err != nil || pp != "/poster.jpg" {
		t.Fatalf("PosterPath 不正确: %q %v", pp, err)
	}
	items, err := List("movie", "沙丘")
	if err != nil || len(items) != 1 {
		t.Fatalf("List 不正确: %v %+v", err, items)
	}
	if counts := Counts(true); counts["movie"] != 1 || counts["all"] != 1 {
		t.Fatalf("Counts 不正确: %+v", counts)
	}
	// 未刮削条目默认不展示
	unscraped := it
	unscraped.CacheKey = "k2"
	unscraped.Title = "未刮削"
	unscraped.Scraped = false
	if err := Upsert(unscraped); err != nil {
		t.Fatal(err)
	}
	if items, err := List("movie", ""); err != nil || len(items) != 1 || items[0].CacheKey != "k1" {
		t.Fatalf("默认应仅展示刮削成功的条目: %v %+v", err, items)
	}
	if items, err := ListWith("movie", "", false); err != nil || len(items) != 2 {
		t.Fatalf("关闭过滤后应展示全部条目: %v %+v", err, items)
	}
	if counts := Counts(false); counts["movie"] != 2 || counts["all"] != 2 {
		t.Fatalf("Counts(false) 不正确: %+v", counts)
	}
	if err := Upsert(it); err != nil {
		t.Fatal(err)
	}
	if err := DeleteAccount(2); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get("k1"); got != nil {
		t.Fatalf("删除账号后缓存应清空: %+v", got)
	}
}

func TestPruneStaleItemsOnlyInScannedCategories(t *testing.T) {
	setupMediaLibTest(t)
	for _, it := range []MediaItem{
		{CacheKey: "kept", AccountID: 1, Category: "movie", Title: "有效"},
		{CacheKey: "stale-movie", AccountID: 1, Category: "movie", Title: "旧路径电影"},
		{CacheKey: "stale-tv", AccountID: 1, Category: "tv", Title: "旧路径剧集"},
		{CacheKey: "other-account", AccountID: 2, Category: "movie", Title: "列举失败"},
	} {
		if err := Upsert(it); err != nil {
			t.Fatal(err)
		}
	}
	if got := pruneStaleItems(map[string]bool{"kept": true}, map[string]bool{"1:movie": true}); got != 1 {
		t.Fatalf("应仅清理 1 条失效记录，实际 %d", got)
	}
	if item, _ := Get("kept"); item == nil {
		t.Fatal("本次扫描发现的条目不应被清理")
	}
	if item, _ := Get("stale-movie"); item != nil {
		t.Fatal("已不在扫描范围内的条目应被清理")
	}
	for _, key := range []string{"stale-tv", "other-account"} {
		if item, _ := Get(key); item == nil {
			t.Fatalf("未成功列举的分类 %s 不应误删", key)
		}
	}
}

func TestScanWithPrunesStaleMediaAfterRootChange(t *testing.T) {
	setupMediaLibTest(t)
	adapters := drives.AllAdapters()
	old := adapters[drives.Quark]
	adapters[drives.Quark] = &sidecarTestAdapter{}
	t.Cleanup(func() { adapters[drives.Quark] = old })

	core.InitCrypto()
	acc, err := drives.CreateAccount("测试夸克", drives.Quark, drives.Credentials{"cookie": "__pus=1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	extra := map[string]any{"hubFolders": drives.HubFolders{
		Root: "d_root", RootName: "PanShelve", Movie: "d_movies", TV: "d_tv", Temp: "d_temp",
		MovieRoot: "/PanShelve/movies", TVRoot: "/PanShelve/tv", TempRoot: "/PanShelve/temp",
	}}
	if _, err := db.DB.Exec("UPDATE drive_accounts SET extra_json = ? WHERE id = ?", db.ToJSON(extra), acc.ID); err != nil {
		t.Fatal(err)
	}
	if err := Upsert(MediaItem{
		CacheKey: "old-root-key", AccountID: acc.ID, Category: "movie",
		Title: "旧路径电影", FolderPath: "CloudMediaHub/movies/旧路径电影", Scraped: true,
	}); err != nil {
		t.Fatal(err)
	}
	res, err := scanWith(context.Background(), scanOptions{Force: true, MaxFile: 10, MaxDeep: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) > 0 {
		t.Fatalf("扫描不应报错: %+v", res.Errors)
	}
	if res.Removed != 1 {
		t.Fatalf("应清理 1 条失效媒体，实际 %d", res.Removed)
	}
	if item, _ := Get("old-root-key"); item != nil {
		t.Fatal("切换媒体根目录后旧条目仍残留")
	}
}
