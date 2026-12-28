package strm

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/db"
	"panshelve/internal/drives"
)

func setStrmRoots(t *testing.T, movieRoot, tvRoot string) {
	t.Helper()
	s := db.GetSettings()
	s.Strm.Enabled = true
	s.Strm.LocalMovieRoot = movieRoot
	s.Strm.LocalTVRoot = tvRoot
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
}

func TestStrmLocalConfigNormalization(t *testing.T) {
	setupDB(t)
	s := db.GetSettings()
	s.Strm.LocalMovieRoot = "D:\\Media\\strm\\movies\\"
	s.Strm.LocalTVRoot = "/media/strm/tv/"
	s.Strm.SyncCron = ""
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	got := db.GetSettings().Strm
	if got.LocalMovieRoot != "D:/Media/strm/movies" || got.LocalTVRoot != "/media/strm/tv" {
		t.Fatalf("本地 strm 目录清洗失败: %+v", got)
	}
	if got.SyncCron != "30 */2 * * *" {
		t.Fatalf("默认同步周期应为 30 */2 * * *，got %q", got.SyncCron)
	}

	s.Strm.LocalMovieRoot = "relative/dir"
	s.Strm.LocalTVRoot = "//server/share"
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	got = db.GetSettings().Strm
	if got.LocalMovieRoot != "" || got.LocalTVRoot != "" {
		t.Fatalf("相对路径与 UNC 路径应被拒绝: %+v", got)
	}

	oldPublic := config.C.PublicBaseURL
	t.Cleanup(func() { config.C.PublicBaseURL = oldPublic })
	config.C.PublicBaseURL = "http://10.0.0.5:9090"
	if u := BaseURL(nil); u != "http://10.0.0.5:9090" {
		t.Fatalf("BaseURL(nil) 应返回 PUBLIC_BASE_URL，got %s", u)
	}
	config.C.PublicBaseURL = ""
	if u := BaseURL(nil); u != "http://127.0.0.1:"+strconv.Itoa(config.C.Port) {
		t.Fatalf("BaseURL(nil) 应回退本机地址，got %s", u)
	}
}

func TestSyncLocalWritesUpdatesAndCleansStale(t *testing.T) {
	setupDB(t)
	base := t.TempDir()
	movieRoot := filepath.Join(base, "movies")
	tvRoot := filepath.Join(base, "tv")
	setStrmRoots(t, movieRoot, tvRoot)

	adapter := &planFakeAdapter{
		filesByDir: map[string][]drives.DriveFile{
			"dir-m":   {{ID: "f1", Name: "沙丘.2024.2160p.mkv", Size: 100}},
			"dir-s01": {{ID: "e1", Name: "怪奇物语.2160p.S01E01.mkv", Size: 100}},
		},
		errDirs: map[string]bool{},
	}
	accID := insertPlanAccount(t, adapter, "ok")
	seasons := `[{"season":1,"folderName":"Season 01","folderId":"dir-s01","episodes":[]}]`
	insertPlanItem(t, accID, "movie", "PanShelve/movies/沙丘 (2024)", "dir-m", "沙丘", 2024, "[]")
	insertPlanItem(t, accID, "tv", "PanShelve/tv/怪奇物语 (2016)", "dir-tv", "怪奇物语", 2016, seasons)

	res, err := SyncLocal("http://127.0.0.1:8099")
	if err != nil || res.Added != 2 || len(res.Errors) != 0 {
		t.Fatalf("首次同步失败: %+v err=%v", res, err)
	}
	movieFile := filepath.Join(movieRoot, "沙丘 (2024)", "沙丘.2024.2160p.strm")
	tvFile := filepath.Join(tvRoot, "怪奇物语 (2016)", "Season 01", "怪奇物语.2160p.S01E01.strm")
	data, err := os.ReadFile(movieFile)
	if err != nil || !strings.Contains(string(data), "/api/strm/play?") {
		t.Fatalf("电影 strm 内容错误: %q err=%v", string(data), err)
	}
	if _, err := os.Stat(tvFile); err != nil {
		t.Fatalf("剧集 strm 未写入: %v", err)
	}

	// 修改网盘文件名后同步：旧规范名清除、新文件生成，用户自有 strm 保留
	adapter.filesByDir["dir-m"] = []drives.DriveFile{{ID: "f1", Name: "沙丘.2024.1080p.mkv", Size: 100}}
	userOwn := filepath.Join(movieRoot, "沙丘 (2024)", "我的备注.strm")
	if err := os.WriteFile(userOwn, []byte("manual content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = SyncLocal("http://127.0.0.1:8099")
	if err != nil || res.Removed < 1 || res.Added < 1 {
		t.Fatalf("更新同步结果异常: %+v err=%v", res, err)
	}
	if _, err := os.Stat(movieFile); !os.IsNotExist(err) {
		t.Fatal("失效的 PanShelve strm 未清理")
	}
	if _, err := os.Stat(filepath.Join(movieRoot, "沙丘 (2024)", "沙丘.2024.1080p.strm")); err != nil {
		t.Fatalf("新命名 strm 未写入: %v", err)
	}
	if _, err := os.Stat(userOwn); err != nil {
		t.Fatal("用户自有 strm 不应被删除")
	}
	if _, err := SafeJoinLocal(movieRoot, "../../etc/passwd"); err == nil {
		t.Fatal("路径穿越必须被拒绝")
	}
}

func TestSyncLocalSkipsCleanupOnListError(t *testing.T) {
	setupDB(t)
	movieRoot := filepath.Join(t.TempDir(), "movies")
	setStrmRoots(t, movieRoot, "")

	adapter := &planFakeAdapter{
		filesByDir: map[string][]drives.DriveFile{
			"dir-ok":  {{ID: "f-ok", Name: "沙丘.2024.2160p.mkv", Size: 100}},
			"dir-err": {{ID: "f-err", Name: "失效.2024.2160p.mkv", Size: 100}},
		},
		errDirs: map[string]bool{"dir-err": true},
	}
	accID := insertPlanAccount(t, adapter, "ok")
	insertPlanItem(t, accID, "movie", "PanShelve/movies/沙丘 (2024)", "dir-ok", "沙丘", 2024, "[]")
	insertPlanItem(t, accID, "movie", "PanShelve/movies/失效 (2024)", "dir-err", "失效", 2024, "[]")

	staleDir := filepath.Join(movieRoot, "失效 (2024)")
	if err := os.MkdirAll(staleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(staleDir, "失效.2024.2160p.strm")
	if err := os.WriteFile(stale, []byte("http://127.0.0.1:8099/api/strm/play?a=1&f=old&s=abc\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := SyncLocal("http://127.0.0.1:8099")
	if err != nil || len(res.Errors) == 0 {
		t.Fatalf("列举失败应记录错误: %+v err=%v", res, err)
	}
	if _, err := os.Stat(filepath.Join(movieRoot, "沙丘 (2024)", "沙丘.2024.2160p.strm")); err != nil {
		t.Fatalf("正常作品未写入: %v", err)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatal("列举失败时不能清理已有 strm，避免误删")
	}
}

func TestSyncLocalRequiresRoot(t *testing.T) {
	setupDB(t)
	setStrmRoots(t, "", "")
	if _, err := SyncLocal("http://127.0.0.1:8099"); err == nil {
		t.Fatal("未配置本地目录时应返回明确错误")
	}
}

func TestSyncTriggerEligibility(t *testing.T) {
	setupDB(t)
	s := db.DefaultSettings()
	s.Strm.LocalMovieRoot = ""
	s.Strm.LocalTVRoot = ""
	if SyncNeeded(s) {
		t.Fatal("未配置目录时不应触发同步")
	}
	s.Strm.LocalMovieRoot = "/media/movies"
	if !SyncNeeded(s) {
		t.Fatal("仅配置电影目录时也应触发同步")
	}
	s.Strm.Enabled = false
	if SyncNeeded(s) {
		t.Fatal("strm 服务关闭时不应触发同步")
	}
	s.Strm.Enabled = true
	s.Scheduler.Enabled = false
	if SyncNeeded(s) {
		t.Fatal("定时任务关闭时不应触发同步")
	}
}
