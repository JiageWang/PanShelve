package sources

import (
	"context"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/models"
)

func TestLinkDedupAndStrictFilters(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()

	items := []*Resource{
		{
			Title: "沙丘2 2160p", RawTitle: "沙丘2 2160p", MediaType: "movie", DriveType: "quark",
			ShareURL: "https://pan.quark.cn/s/abc12345", ShareCode: "abc12345",
			Fingerprint: "fp-1", Score: 88, SizeBytes: 20 << 30,
			Tags: models.MediaTags{Resolution: "2160p", Source: "REMUX"},
		},
		{
			// 同一条分享链接、标题与指纹不同（历史脏数据），应被去重保留高分那条
			Title: "沙丘2 4K", RawTitle: "沙丘2 4K", MediaType: "movie", DriveType: "quark",
			ShareURL: "https://pan.quark.cn/s/abc12345?pwd=1234", ShareCode: "abc12345",
			Fingerprint: "fp-2", Score: 70, SizeBytes: 18 << 30,
			Tags: models.MediaTags{Resolution: "2160p"},
		},
		{
			Title: "沙丘2 1080p", RawTitle: "沙丘2 1080p", MediaType: "movie", DriveType: "baidu",
			ShareURL: "https://pan.baidu.com/s/xyz98765", ShareCode: "xyz98765",
			Fingerprint: "fp-3", Score: 92, SizeBytes: 8 << 30,
			Tags: models.MediaTags{Resolution: "1080p", Source: "WEB-DL"},
		},
	}
	SaveResources(items)
	MigrateDedupResources()
	_ = cacheLinkResultForTest(LinkKey(*items[0]))
	_ = cacheLinkResultForTest(LinkKey(*items[2]))

	got, err := queryLocalResources(SearchParams{Keyword: "沙丘", Resolutions: []string{"2160p"}, Drives: []string{"quark"}}, "沙丘")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Fingerprint != "fp-1" {
		t.Fatalf("同链接去重 + 严格筛选失败: %+v", got)
	}
	// 4K 与 2160p 视为同一分辨率，但不能命中 1080p
	if len(DedupByLink([]Resource{*items[0], *items[1], *items[2]})) != 2 {
		t.Fatal("相同链接未正确去重")
	}
	if !StrictTagMatch("2160p 4K HDR10", []string{"4K"}) || StrictTagMatch("2160p", []string{"1080p"}) {
		t.Fatal("分辨率词元匹配不正确")
	}
	if MatchesSearchFilters(items[0], SearchParams{Drives: []string{"baidu"}}, "") {
		t.Fatal("网盘筛选未生效")
	}
}

func cacheLinkResultForTest(key string) error {
	cacheLinkResult(key, drives.LinkCheckResult{Valid: true})
	return nil
}

func TestStreamSearchDedupAndFilter(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()

	SaveResources([]*Resource{
		{
			Title: "沙丘 2160p", RawTitle: "沙丘 2160p", MediaType: "movie", DriveType: "quark",
			ShareURL: "https://pan.quark.cn/s/aaa111", ShareCode: "aaa111",
			Fingerprint: "fp-a", Score: 90, Tags: models.MediaTags{Resolution: "2160p"},
		},
		{
			Title: "沙丘 1080p", RawTitle: "沙丘 1080p", MediaType: "movie", DriveType: "quark",
			ShareURL: "https://pan.quark.cn/s/bbb222", ShareCode: "bbb222",
			Fingerprint: "fp-b", Score: 80, Tags: models.MediaTags{Resolution: "1080p"},
		},
	})
	_ = cacheLinkResultForTest("quark:aaa111")
	_ = cacheLinkResultForTest("quark:bbb222")

	var chunks []StreamChunk
	err := StreamSearch(context.Background(), SearchParams{
		Keyword: "沙丘", Online: false, Resolutions: []string{"1080p"},
	}, func(c StreamChunk) { chunks = append(chunks, c) })
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 || len(chunks[0].Items) != 1 || chunks[0].Items[0].Fingerprint != "fp-b" {
		t.Fatalf("流式本地筛选不严格: %+v", chunks)
	}
}
