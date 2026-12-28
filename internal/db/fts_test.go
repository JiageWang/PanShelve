package db

import (
	"encoding/json"
	"strings"
	"testing"

	"panshelve/internal/config"
)

func setupDBTest(t *testing.T) {
	t.Helper()
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = DB.Close()
		config.C.DataDir = old
	})
}

func TestFTS5TrigramAndUniqueLinkKey(t *testing.T) {
	setupDBTest(t)
	_, err := DB.Exec(`INSERT INTO resources (title, raw_title, drive_type, share_url, fingerprint, link_key)
		VALUES (?, ?, 'quark', 'https://pan.quark.cn/s/aaa', 'fp-a', 'quark:aaa')`,
		"沙丘：第二部分", "[电影] 沙丘：第二部分 4K")
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := DB.QueryRow(`SELECT COUNT(*) FROM resources_fts WHERE resources_fts MATCH '"沙丘："'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("FTS5 中文子串检索失败: n=%d err=%v", n, err)
	}
	if _, err := DB.Exec(`UPDATE resources SET title = ?, raw_title = ? WHERE link_key = 'quark:aaa'`, "星际穿越", "星际穿越"); err != nil {
		t.Fatal(err)
	}
	if err := DB.QueryRow(`SELECT COUNT(*) FROM resources_fts WHERE resources_fts MATCH '"沙丘："'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("更新后旧 FTS 索引未清理: n=%d err=%v", n, err)
	}
	if err := DB.QueryRow(`SELECT COUNT(*) FROM resources_fts WHERE resources_fts MATCH '"星际穿越"'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("更新后新 FTS 索引未写入: n=%d err=%v", n, err)
	}
	if _, err := DB.Exec(`DELETE FROM resources WHERE link_key = 'quark:aaa'`); err != nil {
		t.Fatal(err)
	}
	if err := DB.QueryRow(`SELECT COUNT(*) FROM resources_fts WHERE resources_fts MATCH '"星际穿越"'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("删除后 FTS 索引未清理: n=%d err=%v", n, err)
	}
	_, err = DB.Exec(`INSERT INTO resources (title, raw_title, drive_type, share_url, fingerprint, link_key)
		VALUES ('沙丘：第二部分', '沙丘：第二部分', 'quark', 'https://pan.quark.cn/s/aaa', 'fp-a', 'quark:aaa')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = DB.Exec(`INSERT INTO resources (title, raw_title, drive_type, share_url, fingerprint, link_key)
		VALUES ('另一标题', '另一标题', 'quark', 'https://pan.quark.cn/s/bbb', 'fp-b', 'quark:aaa')`)
	if err == nil {
		t.Fatal("同 link_key 应被唯一索引拒绝")
	}
}

func TestGetSettingsNoMatchRules(t *testing.T) {
	setupDBTest(t)
	s := GetSettings()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "matchRules") {
		t.Fatalf("设置中不应包含匹配与筛选偏好字段: %s", b)
	}
}
