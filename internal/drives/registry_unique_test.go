package drives

import (
	"strings"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
)

func TestCreateAccountRejectsSecondAccountOfSameType(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	core.InitCrypto()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()

	creds := Credentials{"cookie": "__pus=long-lived; __puus=sig; ctoken=c1"}
	first, err := CreateAccount("夸克主账号", Quark, creds, nil)
	if err != nil {
		t.Fatalf("首次创建失败: %v", err)
	}
	if _, err := CreateAccount("夸克备用账号", Quark, creds, nil); err == nil {
		t.Fatal("同一网盘类型必须只允许登录一个账号")
	} else if !strings.Contains(err.Error(), "仅允许一个账号") {
		t.Fatalf("错误提示应说明单账号限制: %v", err)
	}

	// 其他网盘类型不受影响
	if _, err := CreateAccount("百度账号", Baidu, Credentials{"cookie": "BDUSS=abc"}, nil); err != nil {
		t.Fatalf("不同类型网盘应允许独立登录: %v", err)
	}
	accounts, err := ListAccounts(false)
	if err != nil || len(accounts) != 2 {
		t.Fatalf("账号数量异常: %d, err=%v", len(accounts), err)
	}
	// 覆盖凭据应保留原账号 ID，不新增账号
	updated, err := UpdateCredentials(first.ID, Credentials{"cookie": "__pus=rotated; __puus=sig2; ctoken=c1"}, nil)
	if err != nil || updated.ID != first.ID {
		t.Fatalf("重新授权应覆盖原账号: %v, id=%d", err, updated.ID)
	}
}
