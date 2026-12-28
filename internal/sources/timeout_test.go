package sources

import (
	"context"
	"testing"
	"time"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
)

func TestOnlineSearchTimeoutReturnsPartially(t *testing.T) {
	config.C.DataDir = t.TempDir()
	core.InitCrypto()
	if err := db.Init(); err != nil {
		t.Fatalf("初始化数据库失败: %v", err)
	}
	defer db.DB.Close()

	// 仅测试超时收敛行为：替换抓取入口模拟阻塞频道，不放宽生产环境的 t.me 白名单。
	oldScrape := scrapeTelegramFn
	scrapeTelegramFn = func(ctx context.Context, _ string, _, _ string, _ time.Duration) ([]ScrapedMessage, string, error) {
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		case <-time.After(3 * time.Second):
			return nil, "", nil
		}
	}
	defer func() { scrapeTelegramFn = oldScrape }()

	if _, err := CreateChannel("慢频道", "https://t.me/s/slowchannel"); err != nil {
		t.Fatalf("创建频道失败: %v", err)
	}
	oldOnline, oldChannel := OnlineSearchTimeout, ChannelFetchTimeout
	OnlineSearchTimeout, ChannelFetchTimeout = 250*time.Millisecond, 2*time.Second
	defer func() { OnlineSearchTimeout, ChannelFetchTimeout = oldOnline, oldChannel }()

	start := time.Now()
	_, meta, err := SearchResourcesWithMeta(context.Background(), SearchParams{Online: true})
	if err != nil {
		t.Fatalf("在线搜索超时不应报错: %v", err)
	}
	if !meta.TimedOut {
		t.Fatalf("慢频道应触发在线搜索超时: %+v", meta)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("超时后应尽快返回，实际耗时 %s", elapsed)
	}
	if meta.ChannelsTotal != 1 {
		t.Fatalf("频道统计不正确: %+v", meta)
	}
}
