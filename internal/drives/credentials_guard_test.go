package drives

import (
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
)

func TestValidateCredentialsRejectsEmptyAndPartialQuark(t *testing.T) {
	if err := ValidateCredentials(Quark, Credentials{}); err == nil {
		t.Fatal("空凭据必须被拒绝")
	}
	if err := ValidateCredentials(Quark, Credentials{"cookie": ""}); err == nil {
		t.Fatal("仅含空值的凭据必须被拒绝")
	}
	if err := ValidateCredentials(Quark, Credentials{"cookie": "ctoken=abc; other=1"}); err == nil {
		t.Fatal("缺少 __pus/__puus 的夸克 Cookie 不得覆盖已保存登录态")
	}
	if err := ValidateCredentials(Quark, Credentials{"cookie": "__pus=long-lived; __puus=sig"}); err != nil {
		t.Fatalf("完整夸克凭据应通过: %v", err)
	}
	if err := ValidateCredentials(Aliyun, Credentials{"accessToken": "tok"}); err != nil {
		t.Fatalf("阿里云盘 accessToken 凭据应通过: %v", err)
	}
}

func TestPersistQuarkCookieUpdateHandlesPUSRotation(t *testing.T) {
	config.C.DataDir = t.TempDir()
	core.InitCrypto()
	if err := db.Init(); err != nil {
		t.Fatalf("初始化数据库失败: %v", err)
	}
	defer db.DB.Close()

	oldCookie := "__pus=pus-old; __puus=puus-old; ctoken=c1"
	acc, err := CreateAccount("夸克测试", Quark, Credentials{"cookie": oldCookie}, nil)
	if err != nil {
		t.Fatalf("创建账号失败: %v", err)
	}

	// 服务端续签同时轮换长效 __pus 与短期 __puus。
	rotated := Credentials{"cookie": "__pus=pus-new; __puus=puus-new; ctoken=c1"}
	persistQuarkCookieUpdate(rotated, oldCookie)

	got, err := GetAccount(acc.ID, true)
	if err != nil {
		t.Fatalf("读取账号失败: %v", err)
	}
	if got.Credentials.Cookie() != rotated.Cookie() {
		t.Fatalf("轮换后的 Cookie 未回写: %s", got.Credentials.Cookie())
	}
}
