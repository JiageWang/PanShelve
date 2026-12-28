package medialib

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/metadata"
)

func setupMediaLibTest(t *testing.T) {
	t.Helper()
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.DB.Close(); config.C.DataDir = old })
}

func workGroupWithSidecar(s *metadata.Sidecar) workGroup {
	return workGroup{
		RelKey: "沙丘 (2021)", FolderName: "沙丘 (2021)", ParentID: "dir1",
		Files: []collectedFile{{
			ID: "f1", Name: "沙丘.2021.2160p.mkv", Size: 1000, ParentID: "dir1",
			RelDir: "沙丘 (2021)", Sidecar: s,
		}},
	}
}

func TestBuildItemPrefersFolderSidecar(t *testing.T) {
	setupMediaLibTest(t)
	// 无 TMDB Key，仍应直接展示文件夹内元数据
	s := db.DefaultSettings()
	s.TMDB.APIKey = ""
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	acc := drives.Account{ID: 3, Name: "夸克", Type: drives.Quark}
	sc := &metadata.Sidecar{
		Title: "沙丘", OriginalName: "Dune", Year: 2021, Overview: "文件夹中的简介",
		PosterPath: "/folder.jpg", Rating: 8.2, TmdbID: 438631, Scraped: true,
	}
	g := workGroupWithSidecar(sc)
	item, src, err := buildItem(acc, "movie", g, true)
	if err != nil || src != itemFromSidecar {
		t.Fatalf("应优先读取文件夹元数据: src=%s err=%v", src, err)
	}
	if !item.Scraped || item.Title != "沙丘" || item.Overview != "文件夹中的简介" ||
		item.PosterPath != "/folder.jpg" || item.Rating != 8.2 || item.TmdbID != 438631 {
		t.Fatalf("文件夹元数据未生效: %+v", item)
	}
}

func TestBuildItemRescanKeepsOldWhenNoNewMetadata(t *testing.T) {
	setupMediaLibTest(t)
	s := db.DefaultSettings()
	s.TMDB.APIKey = ""
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	acc := drives.Account{ID: 3, Name: "夸克", Type: drives.Quark}
	g := workGroupWithSidecar(nil)
	cached := MediaItem{
		CacheKey: groupCacheKey(acc.ID, "movie", g), AccountID: acc.ID, DriveType: "quark",
		Category: "movie", Title: "沙丘", OriginalName: "Dune", Year: 2021,
		Overview: "原来的简介", PosterPath: "/old.jpg", Rating: 8.0, TmdbID: 438631, Scraped: true,
	}
	if err := Upsert(cached); err != nil {
		t.Fatal(err)
	}
	item, src, err := buildItem(acc, "movie", g, true)
	if err != nil || src != itemKeptOld {
		t.Fatalf("重刮失败应保留原版本: src=%s err=%v", src, err)
	}
	if item.Scraped != cached.Scraped || item.Title != cached.Title || item.Overview != cached.Overview ||
		item.PosterPath != cached.PosterPath || item.Rating != cached.Rating || item.TmdbID != cached.TmdbID {
		t.Fatalf("原元数据被破坏: %+v", item)
	}
}

type sidecarTestAdapter struct {
	files    []drives.DriveFile
	download string
}

func (a *sidecarTestAdapter) Type() drives.DriveType                        { return drives.Quark }
func (a *sidecarTestAdapter) ParseShareUrl(string) *drives.ShareParseResult { return nil }
func (a *sidecarTestAdapter) GetShareInfo(*drives.ShareParseResult, drives.Credentials) (*drives.ShareInfo, error) {
	return nil, nil
}
func (a *sidecarTestAdapter) SaveToDrive(*drives.ShareInfo, []string, string, drives.Credentials) (*drives.SaveResult, error) {
	return nil, nil
}
func (a *sidecarTestAdapter) ListFiles(string, drives.Credentials) ([]drives.DriveFile, error) {
	return a.files, nil
}
func (a *sidecarTestAdapter) GetDownloadUrl(string, drives.Credentials, map[string]string) (*drives.DownloadLink, error) {
	return &drives.DownloadLink{URL: a.download}, nil
}
func (a *sidecarTestAdapter) CheckAuth(drives.Credentials) (drives.AuthCheckResult, error) {
	return drives.AuthCheckResult{}, nil
}
func (a *sidecarTestAdapter) RefreshAuth(drives.Credentials) (drives.Credentials, error) {
	return nil, nil
}

func TestCollectMediaFilesReadsSidecar(t *testing.T) {
	setupMediaLibTest(t)
	sidecar := metadata.Sidecar{
		Title: "沙丘", Year: 2021, Overview: "扫描读取", PosterPath: "/p.jpg",
		TmdbID: 438631, Scraped: true,
	}
	b, err := metadata.EncodeSidecar(sidecar)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(b)
	}))
	defer srv.Close()

	adapter := &sidecarTestAdapter{
		files: []drives.DriveFile{
			{ID: "f1", Name: "沙丘.2021.2160p.mkv", Size: 1000},
			{ID: "fs", Name: metadata.SidecarName, Size: int64(len(b))},
		},
		download: srv.URL,
	}
	old := drives.AllAdapters()[drives.Quark]
	drives.AllAdapters()[drives.Quark] = adapter
	defer func() { drives.AllAdapters()[drives.Quark] = old }()
	budget := 10
	files, err := collectMediaFiles(context.Background(), adapter, "dir1", "沙丘 (2021)", 0,
		scanOptions{MaxFile: 10, MaxDeep: 3, SidecarBudget: &budget}, drives.Credentials{})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Sidecar == nil || !files[0].Sidecar.Valid() ||
		files[0].Sidecar.Overview != "扫描读取" {
		t.Fatalf("未读取同目录元数据 sidecar: %+v", files)
	}
}
