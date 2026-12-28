package strm

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
)

type fakeAdapter struct {
	files   []drives.DriveFile
	link    *drives.DownloadLink
	linkHit int32
	written map[string]string
}

func (f *fakeAdapter) Type() drives.DriveType                        { return drives.Quark }
func (f *fakeAdapter) ParseShareUrl(string) *drives.ShareParseResult { return nil }
func (f *fakeAdapter) GetShareInfo(*drives.ShareParseResult, drives.Credentials) (*drives.ShareInfo, error) {
	return nil, nil
}
func (f *fakeAdapter) SaveToDrive(*drives.ShareInfo, []string, string, drives.Credentials) (*drives.SaveResult, error) {
	return nil, nil
}
func (f *fakeAdapter) ListFiles(string, drives.Credentials) ([]drives.DriveFile, error) {
	return f.files, nil
}
func (f *fakeAdapter) GetDownloadUrl(string, drives.Credentials, map[string]string) (*drives.DownloadLink, error) {
	atomic.AddInt32(&f.linkHit, 1)
	return f.link, nil
}
func (f *fakeAdapter) CheckAuth(drives.Credentials) (drives.AuthCheckResult, error) {
	return drives.AuthCheckResult{Valid: true}, nil
}
func (f *fakeAdapter) RefreshAuth(c drives.Credentials) (drives.Credentials, error) { return c, nil }
func (f *fakeAdapter) DeleteFile(string, drives.Credentials) error                  { return nil }
func (f *fakeAdapter) WriteTextFile(dirID, name, content string, _ drives.Credentials) error {
	if f.written == nil {
		f.written = map[string]string{}
	}
	f.written[name] = content
	return nil
}

func setupDB(t *testing.T) {
	t.Helper()
	t.Setenv("DATA_DIR", t.TempDir())
	config.Load()
	core.InitCrypto()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		core.FlushLogs()
		if db.DB != nil {
			_ = db.DB.Close()
			db.DB = nil
		}
	})
}

func insertAccountAndItem(t *testing.T, adapter *fakeAdapter, category, folderPath, parentID, seasonsJSON string) string {
	t.Helper()
	enc, err := core.EncryptCredential(`{"cookie":"test"}`)
	if err != nil {
		t.Fatal(err)
	}
	res, err := db.DB.Exec(`INSERT INTO drive_accounts (name, type, status, credentials_enc) VALUES (?, ?, ?, ?)`,
		"测试夸克", "quark", "ok", enc)
	if err != nil {
		t.Fatal(err)
	}
	accID, _ := res.LastInsertId()
	key := "0123456789abcdef0123456789abcdef01234567"
	base := path.Base(folderPath)
	title, year := base, 0
	if m := regexp.MustCompile(`\((\d{4})\)$`).FindStringSubmatch(base); len(m) == 2 {
		year, _ = strconv.Atoi(m[1])
		title = strings.TrimSpace(strings.TrimSuffix(base, m[0]))
	}
	_, err = db.DB.Exec(`INSERT INTO media_library (cache_key, account_id, account_name, drive_type, category, parent_id, folder_path, title, year, scraped, seasons_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)`, key, accID, "测试夸克", "quark", category, parentID, folderPath, title, year, seasonsJSON)
	if err != nil {
		t.Fatal(err)
	}
	old := drives.AllAdapters()[drives.Quark]
	drives.AllAdapters()[drives.Quark] = adapter
	t.Cleanup(func() { drives.AllAdapters()[drives.Quark] = old })
	return key
}

func TestSignVerifyAndPlayURL(t *testing.T) {
	config.C.JWTSecret = "unit-test-secret-at-least-16-chars"
	sig := Sign(7, "file-abc")
	if !Verify(7, "file-abc", sig) {
		t.Fatal("正确签名应通过")
	}
	if Verify(8, "file-abc", sig) || Verify(7, "file-xyz", sig) || Verify(7, "file-abc", sig+"x") {
		t.Fatal("篡改账号/文件/签名必须拒绝")
	}
	u := PlayURL("http://127.0.0.1:8099/", 7, "file-abc", "dune.mkv")
	if !strings.Contains(u, "/api/strm/play?") || !strings.Contains(u, "a=7") || !strings.Contains(u, "f=file-abc") || !strings.Contains(u, "s="+sig) {
		t.Fatalf("PlayURL 字段不完整: %s", u)
	}
}

func TestBaseURL(t *testing.T) {
	oldPublic, oldTrust := config.C.PublicBaseURL, config.C.TrustProxyHeaders
	t.Cleanup(func() { config.C.PublicBaseURL, config.C.TrustProxyHeaders = oldPublic, oldTrust })
	config.C.PublicBaseURL = ""
	config.C.TrustProxyHeaders = false
	r := httptest.NewRequest("GET", "/api/strm/plan", nil)
	r.Host = "192.168.1.10:8099"
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Forwarded-Host", "nas.example.com")
	// 未开启可信代理时必须忽略 X-Forwarded-*，防止伪造第三方地址
	if got := BaseURL(r); got != "http://192.168.1.10:8099" {
		t.Fatalf("不应信任 X-Forwarded-Host: %s", got)
	}
	config.C.TrustProxyHeaders = true
	if got := BaseURL(r); got != "https://nas.example.com" {
		t.Fatalf("反代地址推导错误: %s", got)
	}
	config.C.TrustProxyHeaders = false
	r.Host = "evil.example/@redirect"
	if got := BaseURL(r); !strings.HasPrefix(got, "http://127.0.0.1:") {
		t.Fatalf("非法 Host 应回退本机地址: %s", got)
	}
	config.C.PublicBaseURL = "http://10.0.0.5:9090/"
	if got := BaseURL(r); got != "http://10.0.0.5:9090" {
		t.Fatalf("PUBLIC_BASE_URL 覆盖失败: %s", got)
	}
}

func TestStreamForwardsRangeAndHeaders(t *testing.T) {
	setupDB(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "https://pan.example/" {
			t.Errorf("缺少上游防盗链 Referer: %q", r.Header.Get("Referer"))
		}
		if r.Header.Get("Range") != "bytes=6-10" {
			t.Errorf("Range 未透传: %q", r.Header.Get("Range"))
		}
		w.Header().Set("Content-Range", "bytes 6-10/100")
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("world"))
	}))
	defer upstream.Close()
	adapter := &fakeAdapter{link: &drives.DownloadLink{URL: upstream.URL, Headers: map[string]string{"Referer": "https://pan.example/"}}}
	insertAccountAndItem(t, adapter, "movie", "CloudMediaHub/movies/沙丘 (2021)", "d1", "[]")

	bad := httptest.NewRecorder()
	Stream(bad, httptest.NewRequest("GET", "/api/strm/play?a=1&f=f1&s=invalid", nil), 1, "f1", "dune.mp4")
	if bad.Code != http.StatusForbidden {
		t.Fatalf("无效签名应 403，实际 %d", bad.Code)
	}

	req := httptest.NewRequest("GET", "/api/strm/play?a=1&f=f1&s="+Sign(1, "f1")+"&n=dune.mp4", nil)
	req.Header.Set("Range", "bytes=6-10")
	rec := httptest.NewRecorder()
	Stream(rec, req, 1, "f1", "dune.mp4")
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "world" || rec.Header().Get("Content-Range") != "bytes 6-10/100" {
		t.Fatalf("Range 代理结果不符: code=%d body=%q range=%q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Range"))
	}
}

func TestBuildPlanExportAndPublish(t *testing.T) {
	setupDB(t)
	adapter := &fakeAdapter{
		files: []drives.DriveFile{
			{ID: "f1", Name: "沙丘.2021.2160p.mkv", Size: 1024},
			{ID: "fs", Name: ".panshelve-metadata.json", Size: 100},
			{ID: "fstrm", Name: "沙丘.2021.2160p.strm", Size: 60},
		},
	}
	key := insertAccountAndItem(t, adapter, "movie", "CloudMediaHub/movies/沙丘 (2021)", "d1", "[]")

	entries, err := BuildPlan(key, 0, "http://127.0.0.1:8099")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].StrmName != "沙丘.2021.2160p.strm" ||
		entries[0].StrmPath != "沙丘 (2021)/沙丘.2021.2160p.strm" {
		t.Fatalf("strm 清单不符: %+v", entries)
	}
	if !strings.Contains(entries[0].URL, "s="+Sign(1, "f1")) {
		t.Fatalf("播放地址缺少有效签名: %s", entries[0].URL)
	}

	data, err := ExportZip("movie", true, "http://127.0.0.1:8099")
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(zr.File) != 1 {
		t.Fatalf("zip 导出异常: %v", err)
	}
	rc, _ := zr.File[0].Open()
	body, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(body) != entries[0].URL+"\n" {
		t.Fatalf("zip 内 strm 内容不符: %q", string(body))
	}

	written, errs, err := Publish(key, 0, "http://127.0.0.1:8099")
	if err != nil || written != 1 || len(errs) != 0 {
		t.Fatalf("写入网盘失败: written=%d errs=%v err=%v", written, errs, err)
	}
	if adapter.written["沙丘.2021.2160p.strm"] != entries[0].URL+"\n" {
		t.Fatalf("写入网盘内容不符: %+v", adapter.written)
	}
}

func TestBuildPlanTVSeason(t *testing.T) {
	setupDB(t)
	adapter := &fakeAdapter{
		files: []drives.DriveFile{{ID: "ep1", Name: "漫长的季节.2023.S01E01.2160p.mkv", Size: 2048}},
	}
	seasons := `[{"season":1,"folderName":"Season 01","folderPath":"CloudMediaHub/tv/漫长的季节 (2023)/Season 01","folderId":"d-s1","fileCount":1}]`
	key := insertAccountAndItem(t, adapter, "tv", "CloudMediaHub/tv/漫长的季节 (2023)", "d-root", seasons)

	entries, err := BuildPlan(key, 1, "http://127.0.0.1:8099")
	if err != nil || len(entries) != 1 ||
		entries[0].StrmPath != "漫长的季节 (2023)/Season 01/漫长的季节.2160p.S01E01.strm" {
		t.Fatalf("按季生成 strm 路径不符: err=%v entries=%+v", err, entries)
	}
	if _, err := BuildPlan(key, 2, "http://127.0.0.1:8099"); err == nil {
		t.Fatal("不存在的季应返回错误")
	}
}
