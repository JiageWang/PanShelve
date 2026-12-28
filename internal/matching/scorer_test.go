package matching

import (
	"testing"

	"panshelve/internal/models"
)

func TestParseAndScore(t *testing.T) {
	cases := []struct {
		title string
		query string
		typ   models.MediaType
		year  int
		min   int
	}{
		{"沙丘2 Dune Part Two 2024 2160p BluRay REMUX HEVC Dolby Vision DTS-HD MA 国语中字", "沙丘", models.Movie, 2024, 85},
		{"沙丘2 2024 720p WEB-DL H.264 AAC", "沙丘", models.Movie, 2024, 60},
		{"漫长的季节 S01E01 2023 1080p WEB-DL 国语中字", "漫长的季节", models.TV, 2023, 75},
	}
	prev := 999
	for _, c := range cases {
		res := ScoreResource(c.title, c.query, c.typ, c.year)
		if res.Rejected {
			t.Fatalf("不应被排除: %s (%s)", c.title, res.Reason)
		}
		if c.title[:3] == "沙丘2 D" && res.Score < c.min {
			t.Fatalf("高规格版本评分过低: %d < %d", res.Score, c.min)
		}
		if c.title[:3] == "沙丘2 D" {
			prev = res.Score
		}
		if c.title[:3] == "沙丘2 7" && res.Score >= prev {
			t.Fatalf("低规格版本评分应低于高规格: %d >= %d", res.Score, prev)
		}
	}

	p := ParseMediaTitle("漫长的季节 S01E12 2023 1080p WEB-DL 国语")
	if p.Type != models.TV || p.Tags.Season != 1 || p.Tags.Episode != 12 || p.Year != 2023 {
		t.Fatalf("剧集解析错误: %+v", p)
	}
	if p.CleanTitle == "" || len(p.CleanTitle) > 30 {
		t.Fatalf("清洗标题异常: %q", p.CleanTitle)
	}
}

func TestNameMatchDominatesSpecs(t *testing.T) {
	spec := " (2008) 2160p REMUX HDR DTS-HD MA 国语中字"
	// 名称精确匹配 vs 名称部分匹配（规格完全相同）
	exact := ScoreResource("魔幻时刻"+spec, "魔幻时刻", "", 0)
	partial := ScoreResource("魔幻时刻 特别篇 幕后花絮合集 导演剪辑版 完整收录"+spec, "魔幻时刻", "", 0)
	// 名称同样精确匹配，仅分辨率/格式从最高降到最低
	lowSpec := ScoreResource("魔幻时刻 (2008) 480p WEB-DL H.264 AAC", "魔幻时刻", "", 0)
	if exact.Rejected || partial.Rejected || lowSpec.Rejected {
		t.Fatalf("三者均应通过相关性过滤: exact=%v partial=%v low=%v", exact.Rejected, partial.Rejected, lowSpec.Rejected)
	}
	if exact.Score <= partial.Score || exact.Score <= lowSpec.Score {
		t.Fatalf("名称匹配与规格均应正向影响评分: exact=%d partial=%d low=%d", exact.Score, partial.Score, lowSpec.Score)
	}
	nameGap := exact.Score - partial.Score
	specGap := exact.Score - lowSpec.Score
	if nameGap <= specGap {
		t.Fatalf("名称匹配度应为主要指标、分辨率/格式次之: 名称影响 %d <= 规格影响 %d", nameGap, specGap)
	}
}

func TestNoHiddenPreferenceFiltering(t *testing.T) {
	// 评分不再应用排除词、枪版、体积等偏好规则，过滤只由搜索筛选条件负责
	for _, title := range []string{
		"某电影 2024 TS 枪版 1080p",
		"某电影 样例 sample 1080p",
		"某电影 极小体积 1080p",
	} {
		if r := ScoreResource(title, "", "", 0); r.Rejected {
			t.Fatalf("评分不应隐含偏好排除: %s (%s)", title, r.Reason)
		}
	}
}

func TestTitleRelevanceAndScore(t *testing.T) {
	// 剧情简介里提到「魔幻时刻」，但主标题是《这个杀手不太冷静》，必须拒绝且不给满分
	unrelated := "名称：这个杀手不太冷静 (2022) 1080p 国语中字描述：马丽、魏翔主演的春节档喜剧，改编自《魔幻时刻》。1080p WEB-DL，国语中字，单文件直接播放。"
	res := ScoreResource(unrelated, "魔幻时刻", "", 0)
	if !res.Rejected || res.Score > 0 {
		t.Fatalf("简介命中关键词的无关资源应被拒绝: rejected=%v score=%d", res.Rejected, res.Score)
	}
	if rel := TitleRelevance("魔幻时刻", unrelated); rel >= 0.6 {
		t.Fatalf("无关资源相关性过高: %.2f", rel)
	}

	// 主标题命中关键词的高规格资源应得高分
	related := "名称：魔幻时刻(2008)【1080p 原盘REMUX】【内封简繁】描述：黑帮小喽罗备后登……"
	res = ScoreResource(related, "魔幻时刻", "", 0)
	if res.Rejected || res.Score < 85 {
		t.Fatalf("命中主标题的资源应得高分: rejected=%v score=%d", res.Rejected, res.Score)
	}
	if PrimaryTitle(related) != "魔幻时刻" {
		t.Fatalf("主标题提取异常: %q", PrimaryTitle(related))
	}
	btFormat := "◎译　　名　Too Cool to Kill / 中国版魔幻时刻◎片　　名    #这个杀手不太冷静◎年　　代　2022"
	if got := PrimaryTitle(btFormat); got != "这个杀手不太冷静" {
		t.Fatalf("发布页片名提取异常: %q", got)
	}
	// 无「描述：」标记但简介里含《魔幻时刻》时，也绝不能把书名号里的别名当成片名
	noMarker := "名称：这个杀手不太冷静 (2022) 1080p 国语中字 改编自《魔幻时刻》"
	if got := PrimaryTitle(noMarker); got != "这个杀手不太冷静" {
		t.Fatalf("描述中书名号污染主标题: %q", got)
	}
	if rel := TitleRelevance("魔幻时刻", noMarker); rel >= 0.75 {
		t.Fatalf("描述中书名号不应命中关键词: %.2f", rel)
	}
	if res := ScoreResource(noMarker, "魔幻时刻", "", 0); !res.Rejected || res.Score > 0 {
		t.Fatalf("无关片名不应得高分: rejected=%v score=%d", res.Rejected, res.Score)
	}
	// 关键词相关但非精确匹配（带日语原名后缀）时，按相关性打折，不给满分
	alias := "名称：魔幻时刻 ザ・マジックアワー (2008) 2160p REMUX 国语中字"
	aliasRes := ScoreResource(alias, "魔幻时刻", "", 0)
	if aliasRes.Rejected || aliasRes.Score <= 0 || aliasRes.Score >= 100 {
		t.Fatalf("带别名后缀的相关资源评分应介于 1~99: rejected=%v score=%d", aliasRes.Rejected, aliasRes.Score)
	}
	// 精确主标题 + 高规格可接近满分，但不应超过 100
	exact := "名称：魔幻时刻 (2008) 2160p REMUX HDR DTS-HD MA 国语中字"
	exactRes := ScoreResource(exact, "魔幻时刻", "", 0)
	if exactRes.Rejected || exactRes.Score < 90 || exactRes.Score > 100 {
		t.Fatalf("精确匹配高规格评分异常: rejected=%v score=%d", exactRes.Rejected, exactRes.Score)
	}
	if exactRes.Score <= aliasRes.Score {
		t.Fatalf("精确匹配评分应高于别名后缀: %d <= %d", exactRes.Score, aliasRes.Score)
	}
	// 主标题为空的资源不能被空白相关性默认放行
	if TitleRelevance("魔幻时刻", "【1080p REMUX 国语中字】") >= 0.75 {
		t.Fatal("空主标题不应被判为相关")
	}
}
