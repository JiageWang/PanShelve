package authhelper

import (
	"strings"
	"testing"

	"panshelve/internal/drives"
)

func TestNormalizeCredentials(t *testing.T) {
	p := BrowserPayload{
		Cookies: []BrowserCookie{
			{Name: "BDUSS", Value: "fake-bduss-value"},
			{Name: "BAIDUID", Value: "fake-uid"},
		},
		LocalStorage: map[string]map[string]string{
			"https://pan.baidu.com": {"bdstoken": "abcdef123456"},
		},
	}
	creds, err := NormalizeCredentials(drives.Baidu, p)
	if err != nil || creds["bdstoken"] != "abcdef123456" || !strings.Contains(creds["cookie"], "BDUSS=fake-bduss-value") {
		t.Fatalf("百度凭据归一化失败: %+v %v", creds, err)
	}
	masked := MaskCredentials(creds)
	if strings.Contains(masked["cookie"], "fake-bduss-value") {
		t.Fatal("凭据脱敏失败")
	}

	_, err = NormalizeCredentials(drives.Quark, BrowserPayload{Cookies: []BrowserCookie{{Name: "other", Value: "x"}}})
	if err == nil {
		t.Fatal("缺少夸克 Cookie 时应报错")
	}

	ali, err := NormalizeCredentials(drives.Aliyun, BrowserPayload{
		LocalStorage: map[string]map[string]string{
			"https://www.alipan.com": {"token": `{"access_token":"at_123","refresh_token":"rt_456"}`},
		},
	})
	if err != nil || ali["accessToken"] != "at_123" || ali["refreshToken"] != "rt_456" {
		t.Fatalf("阿里云盘 token 提取失败: %+v %v", ali, err)
	}
}
