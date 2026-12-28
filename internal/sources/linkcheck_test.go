package sources

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"panshelve/internal/drives"
)

func TestFilterDeadLinksCached(t *testing.T) {
	linkCacheMu.Lock()
	linkCache = map[string]linkCheckEntry{}
	linkLoaded = true
	linkCacheMu.Unlock()

	// 无缓存时不触发网络探测（maxLive=0），全部保留
	items := []*Resource{
		{Title: "A", Fingerprint: "fp-a", ShareURL: "https://pan.quark.cn/s/aaaa"},
		{Title: "B", Fingerprint: "fp-b", ShareURL: "https://pan.quark.cn/s/bbbb"},
	}
	got := FilterDeadLinks(context.Background(), items, 0)
	if len(got) != 2 {
		t.Fatalf("未缓存项不应被过滤: %d", len(got))
	}

	// 标记 A 失效后，缓存命中应剔除 A、保留 B
	MarkLinkDead("fp-a", "分享已失效")
	got = FilterDeadLinks(context.Background(), items, 0)
	if len(got) != 1 || got[0].Fingerprint != "fp-b" {
		t.Fatalf("失效链接未被过滤: %+v", got)
	}
	if !IsDeadLinkCached("fp-a") || IsDeadLinkCached("fp-b") {
		t.Fatal("缓存状态不正确")
	}
}

func TestFilterDeadLinksForDisplayChecksAll(t *testing.T) {
	linkCacheMu.Lock()
	linkCache = map[string]linkCheckEntry{}
	linkLoaded = true
	linkCacheMu.Unlock()

	old := checkOneLinkFn
	defer func() { checkOneLinkFn = old }()
	var probed int32
	checkOneLinkFn = func(_ context.Context, r *Resource) drives.LinkCheckResult {
		atomic.AddInt32(&probed, 1)
		if strings.HasPrefix(r.Fingerprint, "bad-") {
			return drives.LinkCheckResult{Dead: true, Reason: "分享已失效"}
		}
		return drives.LinkCheckResult{Valid: true}
	}

	items := make([]*Resource, 0, 20)
	for i := 0; i < 10; i++ {
		items = append(items, &Resource{
			Title: "ok", Fingerprint: "ok-" + string(rune('a'+i)),
			ShareURL: "https://pan.quark.cn/s/ok" + string(rune('a'+i)), DriveType: "quark",
		})
		items = append(items, &Resource{
			Title: "bad", Fingerprint: "bad-" + string(rune('a'+i)),
			ShareURL: "https://pan.quark.cn/s/bad" + string(rune('a'+i)), DriveType: "quark",
		})
	}
	got := FilterDeadLinksForDisplay(context.Background(), items)
	if atomic.LoadInt32(&probed) != 20 {
		t.Fatalf("展示前应探测全部 20 条未缓存链接，实际探测 %d 条", probed)
	}
	if len(got) != 10 {
		t.Fatalf("应过滤全部 10 条失效链接，实际保留 %d 条", len(got))
	}
	for _, it := range got {
		if strings.HasPrefix(it.Fingerprint, "bad-") {
			t.Fatalf("失效链接未被过滤: %s", it.Fingerprint)
		}
	}
}

// TestFilterDeadLinksConcurrent 验证大量相同/不同链接并发探测时无共享切片写入竞争。
func TestFilterDeadLinksConcurrent(t *testing.T) {
	linkCacheMu.Lock()
	linkCache = map[string]linkCheckEntry{}
	linkLoaded = true
	linkCacheMu.Unlock()

	old := checkOneLinkFn
	defer func() { checkOneLinkFn = old }()
	checkOneLinkFn = func(_ context.Context, r *Resource) drives.LinkCheckResult {
		if strings.HasPrefix(r.ShareURL, "https://pan.quark.cn/s/bad") {
			return drives.LinkCheckResult{Dead: true, Reason: "已失效"}
		}
		return drives.LinkCheckResult{Valid: true}
	}
	items := make([]*Resource, 0, 120)
	for i := 0; i < 120; i++ {
		tag := "ok"
		if i%3 == 0 {
			tag = "bad"
		}
		items = append(items, &Resource{
			Title: tag, Fingerprint: tag + "-" + string(rune('a'+i%26)),
			ShareURL: "https://pan.quark.cn/s/" + tag + string(rune('a'+i%26)), DriveType: "quark",
		})
	}
	got := FilterDeadLinksForDisplay(context.Background(), items)
	for _, it := range got {
		if strings.HasPrefix(it.ShareURL, "https://pan.quark.cn/s/bad") {
			t.Fatalf("失效链接未被过滤: %s", it.ShareURL)
		}
	}
}
