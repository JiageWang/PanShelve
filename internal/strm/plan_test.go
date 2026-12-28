package strm

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/medialib"
)

type planFakeAdapter struct {
	*fakeAdapter
	filesByDir map[string][]drives.DriveFile
	errDirs    map[string]bool
}

func (f *planFakeAdapter) ListFiles(dirID string, _ drives.Credentials) ([]drives.DriveFile, error) {
	if f.errDirs[dirID] {
		return nil, errors.New("网盘列举失败")
	}
	return f.filesByDir[dirID], nil
}

func insertPlanAccount(t *testing.T, adapter drives.Adapter, status string) int64 {
	t.Helper()
	enc, err := core.EncryptCredential(`{"cookie":"test"}`)
	if err != nil {
		t.Fatal(err)
	}
	res, err := db.DB.Exec(`INSERT INTO drive_accounts (name, type, status, credentials_enc) VALUES (?, ?, ?, ?)`,
		"测试夸克", "quark", status, enc)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	old := drives.AllAdapters()[drives.Quark]
	drives.AllAdapters()[drives.Quark] = adapter
	t.Cleanup(func() { drives.AllAdapters()[drives.Quark] = old })
	return id
}

var planItemSeq atomic.Int64

func insertPlanItem(t *testing.T, accID int64, category, folderPath, parentID, title string, year int, seasonsJSON string) string {
	t.Helper()
	key := fmt.Sprintf("%040x", planItemSeq.Add(1))
	_, err := db.DB.Exec(`INSERT INTO media_library (cache_key, account_id, account_name, drive_type, category, parent_id, folder_path, title, year, scraped, seasons_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)`, key, accID, "测试夸克", "quark", category, parentID, folderPath, title, year, seasonsJSON)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestBuildPlanStandardNamingAndCollision(t *testing.T) {
	setupDB(t)
	adapter := &planFakeAdapter{filesByDir: map[string][]drives.DriveFile{
		"dir-m": {
			{ID: "f1", Name: "沙丘.2024.2160p.BluRay.mkv", Size: 100},
			{ID: "f2", Name: "poster.jpg", Size: 10},
			{ID: "f3", Name: "沙丘.2024.2160p.BluRay.mkv", Size: 100},
		},
		"dir-s01": {
			{ID: "e1", Name: "怪奇物语.2160p.S01E01.mkv", Size: 100},
			{ID: "e2", Name: "未知剧集.mkv", Size: 100},
			{ID: "e3", Name: "怪奇物语.2160p.S01E02.mkv", Size: 100},
		},
	}}
	accID := insertPlanAccount(t, adapter, "ok")
	seasons := `[{"season":1,"folderName":"Season 01","folderId":"dir-s01","episodes":[{"episode":1,"name":"第一章","fileName":"怪奇物语.2160p.S01E01.mkv"}]}]`
	movieKey := insertPlanItem(t, accID, "movie", "PanShelve/movies/沙丘 (2024)", "dir-m", "沙丘", 2024, "[]")
	tvKey := insertPlanItem(t, accID, "tv", "PanShelve/tv/怪奇物语 (2016)", "dir-tv", "怪奇物语", 2016, seasons)

	entries, err := BuildPlan(movieKey, 0, "http://127.0.0.1:8099")
	if err != nil || len(entries) != 2 {
		t.Fatalf("电影计划应包含 2 个规范 strm，got %+v err=%v", entries, err)
	}
	if entries[0].StrmPath != "沙丘 (2024)/沙丘.2024.2160p.strm" ||
		entries[0].StrmName != "沙丘.2024.2160p.strm" {
		t.Fatalf("电影命名与目录规范错误: %+v", entries[0])
	}
	if entries[1].StrmName != "沙丘.2024.2160p_2.strm" {
		t.Fatalf("同名冲突应追加确定性后缀，got %+v", entries[1])
	}

	tvEntries, err := BuildPlan(tvKey, 1, "http://127.0.0.1:8099")
	if err != nil || len(tvEntries) != 2 {
		t.Fatalf("剧集计划应包含 2 个可识别分集，got %+v err=%v", tvEntries, err)
	}
	if tvEntries[0].StrmPath != "怪奇物语 (2016)/Season 01/怪奇物语.2160p.S01E01.strm" ||
		tvEntries[1].StrmName != "怪奇物语.2160p.S01E02.strm" {
		t.Fatalf("剧集命名与目录规范错误: %+v", tvEntries)
	}
}

func TestBuildPlanFiltersInvalidItems(t *testing.T) {
	setupDB(t)
	adapter := &planFakeAdapter{
		filesByDir: map[string][]drives.DriveFile{
			"dir-ok":  {{ID: "f-ok", Name: "沙丘.2024.2160p.mkv", Size: 100}},
			"dir-old": {{ID: "f-old", Name: "旧目录.2024.2160p.mkv", Size: 100}},
			"dir-hid": {{ID: "f-hid", Name: "隐藏.2024.2160p.mkv", Size: 100}},
		},
		errDirs: map[string]bool{},
	}
	okAcc := insertPlanAccount(t, adapter, "ok")
	insertPlanItem(t, okAcc, "movie", "PanShelve/movies/沙丘 (2024)", "dir-ok", "沙丘", 2024, "[]")
	insertPlanItem(t, okAcc, "movie", "OldRoot/movies/旧目录 (2024)", "dir-old", "旧目录", 2024, "[]")
	hiddenKey := insertPlanItem(t, okAcc, "movie", "PanShelve/movies/隐藏 (2024)", "dir-hid", "隐藏", 2024, "[]")
	if _, err := db.DB.Exec(`INSERT INTO media_library_hidden (cache_key) VALUES (?)`, hiddenKey); err != nil {
		t.Fatal(err)
	}

	entries, errs, err := BuildAllEntries("http://127.0.0.1:8099")
	if err != nil || len(errs) != 0 || len(entries) != 1 || entries[0].FileID != "f-ok" {
		t.Fatalf("仅应返回有效条目: entries=%+v errs=%v err=%v", entries, errs, err)
	}
	if entries[0].Category != "movie" || entries[0].AccountID != okAcc {
		t.Fatalf("Entry 缺少分类/账号信息: %+v", entries[0])
	}

	if _, err := db.DB.Exec(`UPDATE drive_accounts SET status = 'error' WHERE id = ?`, okAcc); err != nil {
		t.Fatal(err)
	}
	entries, _, err = BuildAllEntries("http://127.0.0.1:8099")
	if err != nil || len(entries) != 0 {
		t.Fatalf("失效账号不应导出任何 strm: entries=%+v err=%v", entries, err)
	}
	if _, err := db.DB.Exec(`UPDATE drive_accounts SET status = 'ok' WHERE id = ?`, okAcc); err != nil {
		t.Fatal(err)
	}

	adapter.errDirs["dir-ok"] = true
	_, errs, err = BuildAllEntries("http://127.0.0.1:8099")
	if err != nil || len(errs) == 0 {
		t.Fatalf("列举失败应记入 errs: errs=%v err=%v", errs, err)
	}
}

func TestExportZipKeepsCategoryPrefix(t *testing.T) {
	setupDB(t)
	adapter := &planFakeAdapter{filesByDir: map[string][]drives.DriveFile{
		"dir-m": {{ID: "f1", Name: "沙丘.2024.2160p.mkv", Size: 100}},
	}}
	accID := insertPlanAccount(t, adapter, "ok")
	insertPlanItem(t, accID, "movie", "PanShelve/movies/沙丘 (2024)", "dir-m", "沙丘", 2024, "[]")

	data, err := ExportZip("all", true, "http://127.0.0.1:8099")
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(zr.File) != 1 {
		t.Fatalf("ZIP 应包含 1 个 strm: err=%v", err)
	}
	if zr.File[0].Name != "movies/沙丘 (2024)/沙丘.2024.2160p.strm" {
		t.Fatalf("ZIP 应保留分类目录前缀，got %s", zr.File[0].Name)
	}
}

func TestBuildAllEntriesBeyond500Items(t *testing.T) {
	setupDB(t)
	adapter := &planFakeAdapter{filesByDir: map[string][]drives.DriveFile{}, errDirs: map[string]bool{}}
	accID := insertPlanAccount(t, adapter, "ok")
	for i := 0; i < 505; i++ {
		id := fmt.Sprintf("dir-%d", i)
		adapter.filesByDir[id] = []drives.DriveFile{{ID: "f-" + id, Name: "沙丘.2024.2160p.mkv", Size: 100}}
		insertPlanItem(t, accID, "movie", fmt.Sprintf("PanShelve/movies/沙丘%d (2024)", i), id, fmt.Sprintf("沙丘%d", i), 2024, "[]")
	}
	entries, errs, err := BuildAllEntries("http://127.0.0.1:8099")
	if err != nil || len(errs) != 0 || len(entries) != 505 {
		t.Fatalf("超过 500 部作品不应截断: entries=%d errs=%v err=%v", len(entries), errs, err)
	}
}

func TestCollectEntriesGlobalCollision(t *testing.T) {
	setupDB(t)
	adapter := &planFakeAdapter{filesByDir: map[string][]drives.DriveFile{
		"dir-a": {{ID: "fa", Name: "沙丘.2024.2160p.mkv", Size: 100}},
		"dir-b": {{ID: "fb", Name: "沙丘.2024.2160p.mkv", Size: 100}},
	}, errDirs: map[string]bool{}}
	accID := insertPlanAccount(t, adapter, "ok")
	k1 := insertPlanItem(t, accID, "movie", "PanShelve/movies/沙丘 (2024)", "dir-a", "沙丘", 2024, "[]")
	k2 := insertPlanItem(t, accID, "movie", "PanShelve/movies/沙丘 (2024)", "dir-b", "沙丘", 2024, "[]")

	items := []medialib.MediaItem{}
	for _, k := range []string{k1, k2} {
		it, err := medialib.Get(k)
		if err != nil || it == nil {
			t.Fatal(err)
		}
		items = append(items, *it)
	}
	entries, errs := CollectEntries(items, "http://127.0.0.1:8099")
	if len(errs) != 0 || len(entries) != 2 || entries[0].StrmPath == entries[1].StrmPath {
		t.Fatalf("跨作品同名应全局避让: entries=%+v errs=%v", entries, errs)
	}
}
