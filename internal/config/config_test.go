package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestValidateRejectsPlaceholderAndWeakSecrets(t *testing.T) {
	oldSecret, oldPass := os.Getenv("JWT_SECRET"), os.Getenv("INIT_ADMIN_PASSWORD")
	t.Cleanup(func() {
		_ = os.Setenv("JWT_SECRET", oldSecret)
		_ = os.Setenv("INIT_ADMIN_PASSWORD", oldPass)
	})

	cases := []struct {
		secret, pass string
		wantErr      bool
	}{
		{"please-change-this-secret-32chars", "", true},
		{"short-secret", "", true},
		{strings.Repeat("a", 48), "", false},
		{"", "admin123", true},
		{"", "Str0ng-Pass-2026!", false},
		{"", "", false},
	}
	for _, c := range cases {
		_ = os.Setenv("JWT_SECRET", c.secret)
		_ = os.Setenv("INIT_ADMIN_PASSWORD", c.pass)
		err := Validate()
		if (err != nil) != c.wantErr {
			t.Errorf("secret=%q pass=%q: wantErr=%v got=%v", c.secret, c.pass, c.wantErr, err)
		}
	}
}

func TestGeneratedSecretAndAdminPasswordPersist(t *testing.T) {
	dir := t.TempDir()
	oldData, oldSecret, oldPass := os.Getenv("DATA_DIR"), os.Getenv("JWT_SECRET"), os.Getenv("INIT_ADMIN_PASSWORD")
	t.Cleanup(func() {
		_ = os.Setenv("DATA_DIR", oldData)
		_ = os.Setenv("JWT_SECRET", oldSecret)
		_ = os.Setenv("INIT_ADMIN_PASSWORD", oldPass)
	})
	_ = os.Setenv("DATA_DIR", dir)
	_ = os.Setenv("JWT_SECRET", "")
	_ = os.Setenv("INIT_ADMIN_PASSWORD", "")

	Load()
	if len(C.JWTSecret) < 32 || !C.GeneratedAdminPass || len(C.InitAdminPass) < 12 {
		t.Fatalf("应生成随机密钥与初始密码: secretLen=%d generated=%v", len(C.JWTSecret), C.GeneratedAdminPass)
	}
	if C.AdminPassHint != filepath.Join(dir, ".init_admin_password") {
		t.Fatalf("密码文件路径异常: %s", C.AdminPassHint)
	}
	secret1, pass1 := C.JWTSecret, C.InitAdminPass
	Load()
	if C.JWTSecret != secret1 || C.InitAdminPass != pass1 {
		t.Fatal("重启后应复用已持久化的随机密钥与初始密码")
	}
	if st, err := os.Stat(C.AdminPassHint); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
		t.Fatalf("初始密码文件应存在且非 Windows 下权限为 0600: %v", err)
	}
}

func TestAllowedCDPURLOnlyLoopback(t *testing.T) {
	ok := []string{"http://127.0.0.1:9222", "http://localhost:9222", "ws://[::1]:9222/devtools/browser/x"}
	for _, u := range ok {
		if allowedCDPURL(u) == "" {
			t.Errorf("应允许本机调试地址: %s", u)
		}
	}
	bad := []string{"http://192.168.1.10:9222", "http://example.com:9222", "file:///etc/passwd", ""}
	for _, u := range bad {
		if allowedCDPURL(u) != "" {
			t.Errorf("应拒绝非本机/非法调试地址: %s", u)
		}
	}
}
