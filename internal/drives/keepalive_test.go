package drives

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
)

func TestBaiduRefreshAuthRenewsSession(t *testing.T) {
	oldAPI, oldPassport := baiduAPI, baiduPassportAuth
	defer func() { baiduAPI, baiduPassportAuth = oldAPI, oldPassport }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/disk/main"):
			w.Write([]byte(`window.locals = {"isLogin":1,"userInfo":{"bdstoken":"fresh-bdstoken"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	passport := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Cookie"), "BDUSS=long-lived") {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Add("Set-Cookie", "STOKEN=renewed-stoken; path=/; domain=.baidu.com")
		w.Header().Add("Set-Cookie", "PTOKEN=renewed-ptoken; path=/; domain=.baidu.com")
		w.Write([]byte(`{"errno":0}`))
	}))
	defer passport.Close()

	baiduAPI, baiduPassportAuth = srv.URL, passport.URL
	adapter := &baiduAdapter{}
	creds := Credentials{"cookie": "BDUSS=long-lived; STOKEN=old-stoken", "bdstoken": "old"}
	out, err := adapter.RefreshAuth(creds)
	if err != nil {
		t.Fatal(err)
	}
	jar := core.ParseCookieHeader(out.Cookie())
	if out["bdstoken"] != "fresh-bdstoken" || jar["STOKEN"] != "renewed-stoken" || jar["BDUSS"] != "long-lived" {
		t.Fatalf("百度免扫码续期失败: bdstoken=%s jar=%+v", out["bdstoken"], jar)
	}
}

func TestAliyunCheckAuthAutoRefreshesAccessToken(t *testing.T) {
	old := aliyunAPI
	defer func() { aliyunAPI = old }()
	refreshes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token/refresh":
			refreshes++
			w.Write([]byte(`{"access_token":"new-at","refresh_token":"new-rt","drive_id":"d1","user_id":"u1"}`))
		case "/v2/user/get":
			if r.Header.Get("Authorization") == "Bearer new-at" {
				w.Write([]byte(`{"user_id":"u1","nick_name":"tester"}`))
			} else {
				w.Write([]byte(`{"code":"AccessTokenExpired","message":"AccessToken is invalid"}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	aliyunAPI = srv.URL

	adapter := &aliyunAdapter{}
	res, err := adapter.CheckAuth(Credentials{"accessToken": "old-at", "refreshToken": "old-rt"})
	if err != nil || !res.Valid || res.Refreshed == nil || res.Refreshed["accessToken"] != "new-at" || refreshes != 1 {
		t.Fatalf("阿里云盘 access_token 过期应自动续签: %+v err=%v refreshes=%d", res, err, refreshes)
	}
}

// TestKeepAliveAccountNoSelfDeadlock 验证保活失败后走完整检测时不会因重复申请账号锁而自死锁。
func TestKeepAliveAccountNoSelfDeadlock(t *testing.T) {
	oldAPI, oldToken, oldFallback := aliyunAPI, aliyunTokenAPI, aliyunTokenAPIFallback
	oldDB, oldDataDir, oldSecret := db.DB, config.C.DataDir, config.C.JWTSecret
	defer func() {
		aliyunAPI, aliyunTokenAPI, aliyunTokenAPIFallback = oldAPI, oldToken, oldFallback
		db.DB, config.C.DataDir, config.C.JWTSecret = oldDB, oldDataDir, oldSecret
		core.InitCrypto()
	}()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token/refresh":
			w.Write([]byte(`{"code":"InvalidRefreshToken","message":"refresh_token is invalid"}`))
		case "/v2/user/get":
			w.Write([]byte(`{"code":"AccessTokenExpired","message":"AccessToken is invalid. AccessTokenExpired"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	aliyunAPI, aliyunTokenAPI, aliyunTokenAPIFallback = srv.URL, srv.URL, srv.URL

	config.C.DataDir = t.TempDir()
	config.C.JWTSecret = "deadlock-test-secret-0123456789"
	core.InitCrypto()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close() }()
	creds, err := core.EncryptCredential(`{"accessToken":"old-at","refreshToken":"old-rt","driveId":"d1"}`)
	if err != nil {
		t.Fatal(err)
	}
	res, err := db.DB.Exec(`INSERT INTO drive_accounts (name, type, status, credentials_enc) VALUES (?, ?, 'expired', ?)`, "aliyun-test", string(Aliyun), creds)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()

	done := make(chan struct{})
	go func() {
		keepAliveAccount(id)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("keepAliveAccount 自死锁：持账号锁时重复申请同一把锁")
	}
}
