//go:build windows

package authhelper

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsCookieMasterKey(t *testing.T) {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		t.Skip("LOCALAPPDATA 未设置")
	}
	state := filepath.Join(local, "Google", "Chrome", "User Data", "Local State")
	if _, err := os.Stat(state); err != nil {
		t.Skip("未找到 Chrome Local State")
	}
	key := cookieMasterKey(state)
	if len(key) != 32 {
		t.Fatalf("DPAPI 解出的 AES 密钥长度应为 32，实际 %d", len(key))
	}
}
