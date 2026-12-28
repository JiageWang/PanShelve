package sources

import (
	"strings"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/db"
)

func TestNormalizeSearchKeyword(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"名称：生化危机：爆发夜 SDR 内封简中字幕 描述：救命奔赴渥太华市的医疗递送员布莱恩", "生化危机：爆发夜 SDR 内封简中字幕"},
		{"沙丘 2160p\nhttps://pan.quark.cn/s/abc123 提取码:1234", "沙丘 2160p"},
		{"  《奥本海默》BluRay 1080p  ", "《奥本海默》BluRay 1080p"},
		{"", ""},
	}
	for _, tc := range cases {
		got := NormalizeSearchKeyword(tc.in)
		if got != tc.want {
			t.Errorf("NormalizeSearchKeyword(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	long := strings.Repeat("电", 100)
	if got := NormalizeSearchKeyword(long); len([]rune(got)) > 48 {
		t.Errorf("关键词未截断: len=%d", len([]rune(got)))
	}
}

func TestQueryLocalFiltersDescriptionOnlyMatches(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()

	SaveResources([]*Resource{
		{
			Title: "魔幻时刻", RawTitle: "名称：魔幻时刻(2008) 1080p 描述：黑帮喜剧",
			MediaType: "movie", DriveType: "quark", ShareURL: "https://pan.quark.cn/s/abc12345",
			ShareCode: "abc12345", Fingerprint: "fp-magic-hour", Score: 95,
		},
		{
			Title: "这个杀手不太冷静", RawTitle: "名称：这个杀手不太冷静 (2022) 描述：改编自《魔幻时刻》",
			MediaType: "movie", DriveType: "quark", ShareURL: "https://pan.quark.cn/s/def67890",
			ShareCode: "def67890", Fingerprint: "fp-other-movie", Score: 100,
		},
	})
	got, err := queryLocalResources(SearchParams{Keyword: "魔幻时刻"}, "魔幻时刻")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Fingerprint != "fp-magic-hour" {
		t.Fatalf("简介命中关键词的无关资源应被过滤: %+v", got)
	}
}

func TestQueryLocalRecomputesRelevanceScore(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.DB.Close(); config.C.DataDir = old }()

	SaveResources([]*Resource{
		{
			Title: "魔幻时刻", RawTitle: "名称：魔幻时刻 ザ・マジックアワー (2008) 2160p REMUX 国语中字",
			MediaType: "movie", DriveType: "quark", ShareURL: "https://pan.quark.cn/s/abc12345",
			ShareCode: "abc12345", Fingerprint: "fp-alias", Score: 100,
		},
		{
			Title: "这个杀手不太冷静", RawTitle: "名称：这个杀手不太冷静 (2022) 1080p 国语中字 改编自《魔幻时刻》",
			MediaType: "movie", DriveType: "quark", ShareURL: "https://pan.quark.cn/s/def67890",
			ShareCode: "def67890", Fingerprint: "fp-unrelated", Score: 100,
		},
	})
	got, err := queryLocalResources(SearchParams{Keyword: "魔幻时刻"}, "魔幻时刻")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Fingerprint != "fp-alias" {
		t.Fatalf("历史 100 分无关记录应被过滤: %+v", got)
	}
	// 带原名后缀的相关资源应按相关性打折，不再展示虚假的 100 分
	if got[0].Score >= 100 || got[0].Score <= 0 {
		t.Fatalf("别名后缀资源评分应按相关性打折: %d", got[0].Score)
	}
}
