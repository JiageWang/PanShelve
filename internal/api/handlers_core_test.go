package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
)

func TestEmptyCredentialUpdateCannotWipeAccount(t *testing.T) {
	config.C.DataDir = t.TempDir()
	core.InitCrypto()
	if err := db.Init(); err != nil {
		t.Fatalf("初始化数据库失败: %v", err)
	}
	defer db.DB.Close()

	acc, err := drives.CreateAccount("夸克测试", drives.Quark,
		drives.Credentials{"cookie": "__pus=pus-1; __puus=puus-1"}, nil)
	if err != nil {
		t.Fatalf("创建账号失败: %v", err)
	}

	req := httptest.NewRequest(http.MethodPut, "/api/drives/1/credentials", strings.NewReader(`{}`))
	req.SetPathValue("id", "1")
	rec := httptest.NewRecorder()
	handleUpdateDriveCredentials(rec, req)
	if rec.Code != 400 {
		t.Fatalf("空凭据更新应返回 400，实际 %d: %s", rec.Code, rec.Body.String())
	}

	got, err := drives.GetAccount(acc.ID, true)
	if err != nil {
		t.Fatalf("读取账号失败: %v", err)
	}
	if got.Credentials.Cookie() != "__pus=pus-1; __puus=puus-1" {
		t.Fatalf("已保存登录态被清空: %s", got.Credentials.Cookie())
	}

	part := httptest.NewRequest(http.MethodPut, "/api/drives/1/credentials",
		strings.NewReader(`{"cookie":"ctoken=only"}`))
	part.SetPathValue("id", "1")
	rec2 := httptest.NewRecorder()
	handleUpdateDriveCredentials(rec2, part)
	if rec2.Code != 400 {
		t.Fatalf("残缺夸克 Cookie 更新应返回 400，实际 %d: %s", rec2.Code, rec2.Body.String())
	}
}
