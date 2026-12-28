package sources

import (
	"strings"
	"testing"
)

func TestResolveShareURLRejectsInvalidInput(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "http://"},
		{"沙丘2 https://pan.quark.cn/s/abc123", "http://"},
		{"https://example.com/not-a-drive", "未识别到"},
		{"https://pan.quark.cn/s/abc123 https://pan.quark.cn/s/def456", "一次只能"},
	}
	for _, c := range cases {
		_, err := ResolveShareURL(c.in)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("输入 %q 应返回包含 %q 的错误，实际: %v", c.in, c.want, err)
		}
	}
}

func TestResolveShareURLRecognizesExampleFragment(t *testing.T) {
	raw := "https://pan.quark.cn/s/01a9cde25802#/list/share/d7ee2e0cbe154afa880f18010ade57ba"
	links := ExtractCloudLinks(raw)
	if len(links) != 1 || links[0].Drive != "quark" || links[0].ShareCode != "01a9cde25802" {
		t.Fatalf("示例地址解析错误: %+v", links)
	}
	if links[0].URL != raw {
		t.Fatalf("目录片段未保留: %s", links[0].URL)
	}
}

func TestResolveShareTitle(t *testing.T) {
	if got := resolveShareTitle("沙丘2 (2024)", "01a9cde25802", "Dune.2024.2160p.mkv"); got != "沙丘2 (2024)" {
		t.Fatalf("应优先使用分享标题，实际: %q", got)
	}
	if got := resolveShareTitle("01a9cde25802", "01a9cde25802", "Dune.Part.Two.2024.2160p.WEB-DL.mkv"); !strings.Contains(got, "Dune") {
		t.Fatalf("分享标题为分享码时应从视频文件名兜底，实际: %q", got)
	}
	if got := resolveShareTitle("", "01a9cde25802", ""); got != "01a9cde25802" {
		t.Fatalf("无标题时应回退分享码，实际: %q", got)
	}
}
