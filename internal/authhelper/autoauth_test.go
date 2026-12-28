package authhelper

import (
	"net/url"
	"strings"
	"testing"

	"panshelve/internal/drives"
)

func TestBookmarklet(t *testing.T) {
	s, err := StartAutoSession(drives.Quark, "测试夸克")
	if err != nil {
		t.Fatal(err)
	}
	bm := Bookmarklet(s.ID, "http://192.168.1.10:8099")
	if !strings.HasPrefix(bm, "javascript:") {
		t.Fatal("书签脚本必须以 javascript: 开头")
	}
	decoded, err := url.PathUnescape(strings.TrimPrefix(bm, "javascript:"))
	if err != nil {
		t.Fatalf("书签编码无法解码: %v", err)
	}
	for _, want := range []string{"http://192.168.1.10:8099", s.ID, "/api/auth/auto/", "/collect", "/qr", "getQR", "toDataURL", "document.cookie", "localStorage"} {
		if !strings.Contains(decoded, want) {
			t.Errorf("书签脚本缺少 %q", want)
		}
	}
	if strings.Contains(bm, `href="`) || strings.Contains(bm, `"`) {
		t.Error("书签脚本必须转义双引号")
	}
}

func TestSetAutoQR(t *testing.T) {
	s, err := StartAutoSession(drives.Quark, "扫码测试")
	if err != nil {
		t.Fatal(err)
	}
	if err := SetAutoQR(s.ID, "javascript:alert(1)"); err == nil {
		t.Fatal("非图片 dataURL 应被拒绝")
	}
	if err := SetAutoQR(s.ID, "data:image/svg+xml;base64,PHN2Zz4="); err == nil {
		t.Fatal("SVG 不应被接受")
	}
	png := "data:image/png;base64,iVBORw0KGgo="
	if err := SetAutoQR(s.ID, png); err != nil {
		t.Fatalf("合法二维码被拒绝: %v", err)
	}
	if got := s.Public().QRData; got != png {
		t.Fatalf("二维码内容不一致: %q", got)
	}
	if err := SetAutoQR("not-exists", png); err == nil {
		t.Fatal("不存在的会话应被拒绝")
	}
}

func TestCollectAutoSession(t *testing.T) {
	s, err := StartAutoSession(drives.Quark, "测试夸克")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CollectAutoSession(s.ID, BrowserPayload{Cookie: "a=1"}); err == nil {
		t.Fatal("无效 Cookie 应被拒绝")
	}
	creds, err := CollectAutoSession(s.ID, BrowserPayload{Cookie: "__pus=p1; __puus=p2"})
	if err != nil {
		t.Fatalf("采集有效凭据失败: %v", err)
	}
	if creds["cookie"] == "" || s.Status != "success" {
		t.Fatalf("采集状态异常: %+v", s.Public())
	}
	pub := s.Public()
	if pub.Credentials != nil || pub.Status != "success" {
		t.Fatalf("Public 不应暴露凭据: %+v", pub)
	}
}
