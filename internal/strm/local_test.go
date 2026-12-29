package strm

import (
	"path/filepath"
	"strings"
	"testing"

	"panshelve/internal/db"
	"panshelve/internal/drives"
)

func TestLocalMappingAndPreview(t *testing.T) {
	setupDB(t)
	orig := db.GetSettings().Paths
	t.Cleanup(func() {
		s := db.GetSettings()
		s.Paths = orig
		_ = db.SaveSettings(s)
	})

	base := t.TempDir()
	localMovies := filepath.Join(base, "本地电影")
	localTV := filepath.Join(base, "本地剧集")
	s := db.GetSettings()
	s.Paths.LocalMovieRoot = localMovies + "\\"
	s.Paths.LocalTVRoot = localTV
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	if got := db.GetSettings().Paths.LocalMovieRoot; got != filepath.ToSlash(localMovies) {
		t.Fatalf("本地电影根目录清洗失败: %s", got)
	}

	adapter := &fakeAdapter{files: []drives.DriveFile{
		{ID: "f-movie", Name: "沙丘.2024.2160p.mkv", Size: 2048},
		{ID: "f-poster", Name: "poster.jpg", Size: 10},
	}}
	// 历史默认网盘目录也应正确映射到新的本地根目录
	key := insertAccountAndItem(t, adapter, "movie", "CloudMediaHub/movies/沙丘 (2024)", "dir-1", "[]")

	preview, err := LocalPreviewByKey(key, 0)
	if err != nil || !preview.Mapped {
		t.Fatalf("本地映射预览失败: %+v err=%v", preview, err)
	}
	wantDir := filepath.Join(localMovies, "沙丘 (2024)")
	if preview.LocalPath != wantDir || preview.CloudRoot != db.DefaultMovieRoot || preview.LocalRoot != filepath.ToSlash(localMovies) {
		t.Fatalf("映射结果不正确: %+v", preview)
	}

	// 未配置本地根目录时明确提示，不写盘
	s.Paths.LocalMovieRoot = ""
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	p2, err := LocalPreviewByKey(key, 0)
	if err != nil || p2.Mapped || !strings.Contains(p2.Reason, "本地电影根目录") {
		t.Fatalf("未配置映射应给出明确原因: %+v err=%v", p2, err)
	}
}

func TestLocalMappingSeasonAndTraversal(t *testing.T) {
	setupDB(t)
	orig := db.GetSettings().Paths
	t.Cleanup(func() {
		s := db.GetSettings()
		s.Paths = orig
		_ = db.SaveSettings(s)
	})

	localTV := filepath.Join(t.TempDir(), "TV")
	s := db.GetSettings()
	s.Paths.LocalTVRoot = localTV
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	seasons := `[{"season":1,"folderName":"Season 01","folderId":"season-1"}]`
	adapter := &fakeAdapter{files: []drives.DriveFile{
		{ID: "f-ep", Name: "怪奇物语.2160p.S01E01.mkv", Size: 1024},
	}}
	key := insertAccountAndItem(t, adapter, "tv", "PanShelve/tv/怪奇物语 (2016)", "dir-tv", seasons)

	preview, err := LocalPreviewByKey(key, 1)
	if err != nil || !preview.Mapped || preview.LocalPath != filepath.Join(localTV, "怪奇物语 (2016)", "Season 01") {
		t.Fatalf("季目录本地映射不正确: %+v err=%v", preview, err)
	}

	// 含上跳路径段的网盘目录必须拒绝映射
	_, err = db.DB.Exec(`UPDATE media_library SET folder_path = ? WHERE cache_key = ?`, "PanShelve/tv/../../etc", key)
	if err != nil {
		t.Fatal(err)
	}
	p, err := LocalPreviewByKey(key, 0)
	if err != nil || p.Mapped {
		t.Fatalf("路径穿越目录应被拒绝: %+v err=%v", p, err)
	}
	if _, err := SafeJoinLocal(localTV, "../../etc/passwd"); err == nil {
		t.Fatal("SafeJoinLocal 必须拒绝目录上跳")
	}
	if _, err := SafeJoinLocal(localTV, "sub/../放映室"); err == nil {
		t.Fatal("SafeJoinLocal 必须拒绝中间上跳段")
	}
	if got, err := SafeJoinLocal(localTV, "sub//放映室"); err != nil || got != filepath.Join(localTV, "sub", "放映室") {
		t.Fatalf("SafeJoinLocal 正常相对路径异常: %s err=%v", got, err)
	}
}
