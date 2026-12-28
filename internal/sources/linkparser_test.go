package sources

import (
	"testing"

	"panshelve/internal/drives"
)

func TestExtractCloudLinks(t *testing.T) {
	text := `沙丘2 2160p
百度：https://pan.baidu.com/s/1AbCdEfGh?pwd=1234 提取码：5678
115：https://115.com/s/abcdefg?password=8888
夸克：https://pan.quark.cn/s/xyz123?pwd=abcd
阿里：https://www.aliyundrive.com/s/qwerasdf 提取码：9z8x
`
	links := ExtractCloudLinks(text)
	if len(links) != 4 {
		t.Fatalf("应识别 4 条链接，实际 %d: %+v", len(links), links)
	}
	want := map[drives.DriveType]string{
		drives.Baidu: "1234", drives.Pan115: "8888", drives.Quark: "abcd", drives.Aliyun: "9z8x",
	}
	for _, l := range links {
		if l.Passcode != want[l.Drive] {
			t.Fatalf("%s 提取码错误: %s != %s", l.Drive, l.Passcode, want[l.Drive])
		}
	}
	if ExtractPasscode("提取码：ab12") != "ab12" {
		t.Fatal("上下文提取码解析失败")
	}
}

func TestExtractCloudLinksGluedURLs(t *testing.T) {
	texts := []string{
		"https://www.aliyundrive.com/s/sMgdpgeE4cX夸克备用：https://pan.quark.cn/s/760f0ad76fba🔍",
		"https://pan.quark.cn/s/477dc4a67d85百度链接：https://pan.baidu.com/s/1NSSplX-tsQ4_qVLp-zonUA?pwd=72jm阿里链接：https://www.alipan.com/s/h4m5ARcxnT6🔍",
		"https://pan.quark.cn/s/b45e878c6607https://pan.baidu.com/s/1OOUG11pSby0q2b8x4JkiaA?pwd=6666",
	}
	want := [][]struct {
		drive drives.DriveType
		url   string
		code  string
	}{
		{
			{drives.Aliyun, "https://www.aliyundrive.com/s/sMgdpgeE4cX", "sMgdpgeE4cX"},
			{drives.Quark, "https://pan.quark.cn/s/760f0ad76fba", "760f0ad76fba"},
		},
		{
			{drives.Quark, "https://pan.quark.cn/s/477dc4a67d85", "477dc4a67d85"},
			{drives.Baidu, "https://pan.baidu.com/s/1NSSplX-tsQ4_qVLp-zonUA?pwd=72jm", "1NSSplX-tsQ4_qVLp-zonUA"},
			{drives.Aliyun, "https://www.alipan.com/s/h4m5ARcxnT6", "h4m5ARcxnT6"},
		},
		{
			{drives.Quark, "https://pan.quark.cn/s/b45e878c6607", "b45e878c6607"},
			{drives.Baidu, "https://pan.baidu.com/s/1OOUG11pSby0q2b8x4JkiaA?pwd=6666", "1OOUG11pSby0q2b8x4JkiaA"},
		},
	}
	for i, text := range texts {
		links := ExtractCloudLinks(text)
		if len(links) != len(want[i]) {
			t.Fatalf("用例 %d 应识别 %d 条链接，实际 %d: %+v", i, len(want[i]), len(links), links)
		}
		for j, w := range want[i] {
			got := links[j]
			if got.Drive != w.drive || got.URL != w.url || got.ShareCode != w.code {
				t.Fatalf("用例 %d 链接 %d 不匹配: got=%+v want=%+v", i, j, got, w)
			}
		}
	}
	// 按网盘类型从整段粘连串中解析，必须返回该类型自身的纯净链接
	glued := "https://www.aliyundrive.com/s/sMgdpgeE4cX夸克备用：https://pan.quark.cn/s/760f0ad76fba🔍"
	p := drives.ParseByType(drives.Quark, glued)
	if p == nil || p.URL != "https://pan.quark.cn/s/760f0ad76fba" || p.ShareCode != "760f0ad76fba" {
		t.Fatalf("按类型清洗粘连链接失败: %+v", p)
	}
	gluedASCII := "https://pan.quark.cn/s/b45e878c6607https://pan.baidu.com/s/1OOUG11pSby0q2b8x4JkiaA?pwd=6666"
	p = drives.ParseByType(drives.Quark, gluedASCII)
	if p == nil || p.URL != "https://pan.quark.cn/s/b45e878c6607" || p.ShareCode != "b45e878c6607" {
		t.Fatalf("按类型清洗无分隔粘连链接失败: %+v", p)
	}
}
