package strm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"panshelve/internal/db"
	"panshelve/internal/drives"
)

func TestLocalMappingAndSave(t *testing.T) {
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

	res, err := SaveLocal(key, 0, "http://127.0.0.1:8099")
	if err != nil || res.Count != 1 || res.LocalPath != wantDir {
		t.Fatalf("保存到本地失败: %+v err=%v", res, err)
	}
	wantFile := filepath.Join(wantDir, "沙丘.2024.2160p.strm")
	data, err := os.ReadFile(wantFile)
	if err != nil || !strings.Contains(string(data), "http://127.0.0.1:8099/api/strm/play?") || !strings.Contains(string(data), "s=") {
		t.Fatalf("生成的 strm 内容不正确: %q err=%v", string(data), err)
	}
	if _, err := os.Stat(filepath.Join(wantDir, "poster.jpg.strm")); !os.IsNotExist(err) {
		t.Fatal("非视频文件不应生成 strm")
	}

	// 由 PanShelve 生成、网盘中已不存在的旧 strm 应被清理；用户自有 strm 保留
	stale := filepath.Join(wantDir, "旧文件.strm")
	userOwn := filepath.Join(wantDir, "我的备注.strm")
	_ = os.WriteFile(stale, []byte("http://127.0.0.1:8099/api/strm/play?a=1&f=gone&s=abc\n"), 0o644)
	_ = os.WriteFile(userOwn, []byte("manual content\n"), 0o644)
	if _, err := SaveLocal(key, 0, "http://127.0.0.1:8099"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("失效的 PanShelve strm 未清理")
	}
	if _, err := os.Stat(userOwn); err != nil {
		t.Fatal("用户自有 strm 不应被删除")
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
	if _, err := SaveLocal(key, 0, "http://127.0.0.1:8099"); err == nil {
		t.Fatal("未配置本地根目录时不应写入")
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
	res, err := SaveLocal(key, 1, "http://127.0.0.1:8099")
	if err != nil || res.Count != 1 {
		t.Fatalf("按季保存到本地失败: %+v err=%v", res, err)
	}
	if _, err := os.Stat(filepath.Join(preview.LocalPath, "怪奇物语.2160p.S01E01.strm")); err != nil {
		t.Fatalf("季 strm 未写入: %v", err)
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
