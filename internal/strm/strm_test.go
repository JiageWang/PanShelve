package strm

import (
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
	linkFn  func() *drives.DownloadLink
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
	if f.linkFn != nil {
		return f.linkFn(), nil
	}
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
	linkMu.Lock()
	links = map[string]cacheEntry{}
	flights = map[string]*linkFlight{}
	linkMu.Unlock()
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
	oldTrust, oldPort := config.C.TrustProxyHeaders, config.C.Port
	baseMu.Lock()
	oldHost, oldScheme := observedHost, observedScheme
	observedHost, observedScheme = "", ""
	baseMu.Unlock()
	t.Cleanup(func() {
		config.C.TrustProxyHeaders, config.C.Port = oldTrust, oldPort
		baseMu.Lock()
		observedHost, observedScheme = oldHost, oldScheme
		baseMu.Unlock()
	})
	config.C.TrustProxyHeaders = false
	config.C.Port = 8099

	// 无请求且尚未观测过地址时，自动取本机地址与运行端口
	if got := BaseURL(nil); !strings.HasPrefix(got, "http://") || !strings.HasSuffix(got, ":8099") {
		t.Fatalf("无请求回退地址异常: %s", got)
	}

	r := httptest.NewRequest("GET", "/api/strm/play", nil)
	r.Host = "192.168.1.10:8099"
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Forwarded-Host", "nas.example.com")
	// 未开启可信代理时必须忽略 X-Forwarded-*，防止伪造第三方地址
	if got := BaseURL(r); got != "http://192.168.1.10:8099" {
		t.Fatalf("不应信任 X-Forwarded-Host: %s", got)
	}
	// 定时同步复用最近一次访问地址，避免 .strm 地址在手动/定时之间漂移
	if got := BaseURL(nil); got != "http://192.168.1.10:8099" {
		t.Fatalf("定时同步应复用运行地址: %s", got)
	}
	config.C.TrustProxyHeaders = true
	if got := BaseURL(r); got != "https://nas.example.com" {
		t.Fatalf("反代地址推导错误: %s", got)
	}
	if got := BaseURL(nil); got != "https://nas.example.com" {
		t.Fatalf("定时同步应复用反代地址: %s", got)
	}
	config.C.TrustProxyHeaders = false
	r.Host = "evil.example/@redirect"
	if got := BaseURL(r); got != "https://nas.example.com" {
		t.Fatalf("非法 Host 不应覆盖已观测地址: %s", got)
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

func TestStreamParallelLargeRange(t *testing.T) {
	oldMin, oldChunk, oldWorkers := parallelPlayMinBytes, parallelPlayChunk, parallelPlayWorkers
	parallelPlayMinBytes, parallelPlayChunk, parallelPlayWorkers = 512, 64, 3
	defer func() {
		parallelPlayMinBytes, parallelPlayChunk, parallelPlayWorkers = oldMin, oldChunk, oldWorkers
	}()

	setupDB(t)
	payload := strings.Repeat("strm-parallel-data-", 200)
	var hits int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		rng := r.Header.Get("Range")
		if !strings.HasPrefix(rng, "bytes=") {
			http.Error(w, "range required", 400)
			return
		}
		parts := strings.SplitN(strings.TrimPrefix(rng, "bytes="), "-", 2)
		from, _ := strconv.Atoi(parts[0])
		to := len(payload) - 1
		if parts[1] != "" {
			if n, err := strconv.Atoi(parts[1]); err == nil && n < to {
				to = n
			}
		}
		w.Header().Set("Content-Range", "bytes "+strconv.Itoa(from)+"-"+strconv.Itoa(to)+"/"+strconv.Itoa(len(payload)))
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte(payload[from : to+1]))
	}))
	defer upstream.Close()
	adapter := &fakeAdapter{link: &drives.DownloadLink{URL: upstream.URL}}
	insertAccountAndItem(t, adapter, "movie", "CloudMediaHub/movies/沙丘 (2021)", "d1", "[]")

	req := httptest.NewRequest("GET", "/api/strm/play?a=1&f=f1&s="+Sign(1, "f1"), nil)
	req.Header.Set("Range", "bytes=0-")
	rec := httptest.NewRecorder()
	Stream(rec, req, 1, "f1", "dune.mp4")
	if rec.Code != http.StatusPartialContent || rec.Body.String() != payload {
		t.Fatalf("并发播放输出不一致: code=%d len=%d want=%d", rec.Code, rec.Body.Len(), len(payload))
	}
	if rec.Header().Get("Content-Range") != "bytes 0-"+strconv.Itoa(len(payload)-1)+"/"+strconv.Itoa(len(payload)) {
		t.Fatalf("响应头 Content-Range 异常: %q", rec.Header().Get("Content-Range"))
	}
	if hits < 3 {
		t.Fatalf("大区间应并发请求多个 Range，实际 %d 次", hits)
	}
}

func TestStreamParallelUsesRefreshedLink(t *testing.T) {
	oldMin, oldChunk, oldWorkers := parallelPlayMinBytes, parallelPlayChunk, parallelPlayWorkers
	parallelPlayMinBytes, parallelPlayChunk, parallelPlayWorkers = 512, 64, 3
	defer func() {
		parallelPlayMinBytes, parallelPlayChunk, parallelPlayWorkers = oldMin, oldChunk, oldWorkers
	}()

	setupDB(t)
	payload := strings.Repeat("strm-refresh-data-", 200)
	var expiredHits, freshHits int32
	expired := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&expiredHits, 1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer expired.Close()
	fresh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&freshHits, 1)
		rng := r.Header.Get("Range")
		if !strings.HasPrefix(rng, "bytes=") {
			http.Error(w, "range required", http.StatusBadRequest)
			return
		}
		parts := strings.SplitN(strings.TrimPrefix(rng, "bytes="), "-", 2)
		from, _ := strconv.Atoi(parts[0])
		to := len(payload) - 1
		if parts[1] != "" {
			if n, err := strconv.Atoi(parts[1]); err == nil && n < to {
				to = n
			}
		}
		w.Header().Set("Content-Range", "bytes "+strconv.Itoa(from)+"-"+strconv.Itoa(to)+"/"+strconv.Itoa(len(payload)))
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte(payload[from : to+1]))
	}))
	defer fresh.Close()

	var calls int32
	adapter := &fakeAdapter{linkFn: func() *drives.DownloadLink {
		if atomic.AddInt32(&calls, 1) == 1 {
			return &drives.DownloadLink{URL: expired.URL}
		}
		return &drives.DownloadLink{URL: fresh.URL}
	}}
	insertAccountAndItem(t, adapter, "movie", "CloudMediaHub/movies/沙丘 (2021)", "d1", "[]")

	req := httptest.NewRequest("GET", "/api/strm/play?a=1&f=f1&s="+Sign(1, "f1"), nil)
	req.Header.Set("Range", "bytes=0-")
	rec := httptest.NewRecorder()
	Stream(rec, req, 1, "f1", "dune.mp4")
	if rec.Code != http.StatusPartialContent || rec.Body.String() != payload {
		t.Fatalf("直链刷新后并发播放输出不一致: code=%d len=%d want=%d", rec.Code, rec.Body.Len(), len(payload))
	}
	if atomic.LoadInt32(&expiredHits) != 1 || atomic.LoadInt32(&freshHits) < 3 {
		t.Fatalf("刷新后分片应使用新直链: expired=%d fresh=%d", atomic.LoadInt32(&expiredHits), atomic.LoadInt32(&freshHits))
	}
}
