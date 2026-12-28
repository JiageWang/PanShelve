package sources

import (
	"context"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/db"
	"panshelve/internal/drives"
)

func TestStreamSearchLocal(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()

	SaveResources([]*Resource{{
		Title: "沙丘 2160p", RawTitle: "沙丘 2160p", MediaType: "movie",
		DriveType: "quark", ShareURL: "https://pan.quark.cn/s/abc12345", ShareCode: "abc12345",
		Fingerprint: "fp-stream-1", Score: 88,
	}})
	// 测试链接并非真实分享，预置有效缓存避免触发外网探测
	cacheLinkResult("fp-stream-1", drives.LinkCheckResult{Valid: true})

	var chunks []StreamChunk
	err := StreamSearch(context.Background(), SearchParams{Keyword: "沙丘", Online: false}, func(c StreamChunk) {
		chunks = append(chunks, c)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 || chunks[0].Type != "local" || len(chunks[0].Items) != 1 || chunks[1].Type != "done" {
		t.Fatalf("本地流式搜索帧异常: %+v", chunks)
	}
	if chunks[0].Items[0].ID == 0 {
		t.Fatal("推送的资源应带真实数据库 ID")
	}
}

func TestStreamSearchStopImmediately(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()

	_, _ = db.DB.Exec("INSERT INTO channels (name, type, url, enabled) VALUES (?,?,?,1)", "测试频道", Telegram, "https://t.me/s/stream_test")
	ctx, cancel := context.WithCancel(context.Background())
	var done bool
	err := StreamSearch(ctx, SearchParams{Online: true}, func(c StreamChunk) {
		if c.Type == "start" {
			cancel() // 模拟用户点「停止搜索」
		}
		if c.Type == "done" && c.Stopped {
			done = true
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !done {
		t.Fatal("取消后应立即推送 stopped 完成帧")
	}
}
