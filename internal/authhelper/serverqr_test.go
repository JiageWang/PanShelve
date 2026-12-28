package authhelper

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"panshelve/internal/drives"
)

func TestCompleteServerQRSavesImmediately(t *testing.T) {
	s := &ServerQRSession{
		ID:        "test-qr-save",
		Type:      drives.Quark,
		Name:      "夸克网盘扫码账号",
		Status:    "waiting",
		CreatedAt: time.Now(),
		token:     "dummy-token",
	}
	serverQRMu.Lock()
	serverQRSessions[s.ID] = s
	serverQRMu.Unlock()
	defer func() {
		serverQRMu.Lock()
		delete(serverQRSessions, s.ID)
		serverQRMu.Unlock()
	}()

	creds := drives.Credentials{"cookie": "__pus=scan_pus; __puus=scan_puus"}
	calls := 0
	completeServerQR(s, creds, func(name string, typ drives.DriveType, got drives.Credentials) (int64, error) {
		calls++
		if name != s.Name || typ != drives.Quark || got.Cookie() != creds.Cookie() {
			t.Errorf("保存回调参数不匹配: %q %q %q", name, typ, got.Cookie())
		}
		return 42, nil
	})

	if calls != 1 {
		t.Fatalf("保存回调应执行 1 次，实际 %d 次", calls)
	}
	if s.Status != "success" || s.AccountID != 42 || !strings.Contains(s.Message, "凭据已加密保存") {
		t.Fatalf("会话状态未更新为已保存: status=%q accountId=%d message=%q", s.Status, s.AccountID, s.Message)
	}
	pub := GetServerQR(s.ID)
	if pub == nil || pub.Status != "success" || pub.AccountID != 42 {
		t.Fatalf("状态接口未返回已保存结果: %+v", pub)
	}
	raw, err := json.Marshal(pub)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "scan_pus") || strings.Contains(string(raw), "dummy-token") {
		t.Fatalf("公开状态泄露凭据或 token: %s", raw)
	}
	if GetServerQRLive(s.ID).CredentialsCopy() == nil {
		t.Fatal("内部会话应保留凭据以支持兜底保存")
	}
	// 已保存的会话再次调用兜底保存不得重复入库
	s.EnsureSaved(func(string, drives.DriveType, drives.Credentials) (int64, error) {
		calls++
		return 99, nil
	})
	if calls != 1 {
		t.Fatalf("重复保存保护失效，回调执行 %d 次", calls)
	}
}

func TestCompleteServerQRSaveFailureMarksFailed(t *testing.T) {
	s := &ServerQRSession{
		ID:        "test-qr-fail",
		Type:      drives.Quark,
		Name:      "夸克网盘扫码账号",
		Status:    "waiting",
		CreatedAt: time.Now(),
	}
	completeServerQR(s, drives.Credentials{"cookie": "__pus=x"}, func(string, drives.DriveType, drives.Credentials) (int64, error) {
		return 0, errors.New("数据库写入失败")
	})
	if s.Status != "failed" || !strings.Contains(s.Message, "数据库写入失败") {
		t.Fatalf("保存失败时会话应转为 failed 并给出原因: status=%q message=%q", s.Status, s.Message)
	}
}
