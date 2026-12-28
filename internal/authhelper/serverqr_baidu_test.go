package authhelper

import (
	"strings"
	"testing"

	"panshelve/internal/core"
)

func TestBaiduLoginCredentials(t *testing.T) {
	setCookies := []string{
		"BDUSS=real-bduss; path=/; domain=.baidu.com; httponly",
		"STOKEN=real-stoken; path=/; domain=.baidu.com",
		"PTOKEN=real-ptoken; path=/; domain=.baidu.com",
		"BAIDUID=ABC:FG=1; path=/; domain=baidu.com",
		"UBI=ubi-1; path=/; domain=passport.baidu.com",
		"__pus=quark; path=/; domain=.quark.cn",
	}
	creds, status, _ := baiduLoginCredentials("temp-bduss", nil, setCookies, `cb({"errInfo":{"no":"0"},"code":"0"})`)
	if status != "success" {
		t.Fatalf("换票成功应返回 success: status=%s", status)
	}
	parsed := core.ParseCookieHeader(creds.Cookie())
	for k, want := range map[string]string{
		"BDUSS": "real-bduss", "STOKEN": "real-stoken",
		"PTOKEN": "real-ptoken", "BAIDUID": "ABC:FG=1", "UBI": "ubi-1",
	} {
		if parsed[k] != want {
			t.Fatalf("百度登录 Cookie %s 丢失: got %q, want %q, parsed=%+v", k, parsed[k], want, parsed)
		}
	}
	if _, ok := parsed["__pus"]; ok {
		t.Fatalf("不应混入非百度域 Cookie: %+v", parsed)
	}

	// 换票失败（如 code=310005 验证信息已过期）时不得用临时 BDUSS 冒充登录态，
	// 且应返回 expired 让前端提示刷新二维码
	_, status, msg := baiduLoginCredentials("temp-bduss", nil, setCookies, `{"errInfo":{"no":"310005","msg":"验证信息已过期，请重新验证"},"code":"310005"}`)
	if status != "expired" || !strings.Contains(msg, "刷新二维码") {
		t.Fatalf("验证信息过期应返回 expired 与刷新提示，而非保存临时 BDUSS: status=%s msg=%q", status, msg)
	}
	// 缺少 session 时 BAIDUID 等会话 Cookie 仍应保留
	creds, status, _ = baiduLoginCredentials("temp-bduss", map[string]string{"BAIDUID": "ABC:FG=1"}, nil, `cb({"errInfo":{"no":"0"},"code":"0"})`)
	if status != "success" || core.ParseCookieHeader(creds.Cookie())["BDUSS"] != "temp-bduss" ||
		core.ParseCookieHeader(creds.Cookie())["BAIDUID"] != "ABC:FG=1" {
		t.Fatalf("应保留会话 Cookie 与临时 BDUSS 兜底: status=%s creds=%+v", status, creds)
	}

	// 百度真实响应为单双引号混用的松散 JSON，登录态放在 data.session 中且无 Set-Cookie
	looseBody := `{"errInfo":{"no":"0"},"code":"0",'data': {'session': {'bduss': 'session-bduss', 'stoken': 'session-stoken', 'ptoken': 'session-ptoken'}}}`
	creds, status, _ = baiduLoginCredentials("temp-bduss", map[string]string{"BAIDUID": "ABC:FG=1"}, nil, looseBody)
	if status != "success" {
		t.Fatalf("松散 JSON 换票应成功: status=%s", status)
	}
	parsed = core.ParseCookieHeader(creds.Cookie())
	for k, want := range map[string]string{
		"BDUSS": "session-bduss", "STOKEN": "session-stoken",
		"PTOKEN": "session-ptoken", "BAIDUID": "ABC:FG=1",
	} {
		if parsed[k] != want {
			t.Fatalf("松散 JSON 登录 Cookie %s 错误: got %q, want %q", k, parsed[k], want)
		}
	}
}

func TestBaiduLoginCredentialsRobustErrors(t *testing.T) {
	// errInfo.no 携带错误码、无 message 字段时也应归类为过期并引导刷新二维码
	_, status, msg := baiduLoginCredentialsWithStatus("temp", nil, nil,
		`cb({"errInfo":{"no":"310005"},"code":"310005"})`, 200)
	if status != "expired" || !strings.Contains(msg, "刷新二维码") {
		t.Fatalf("errInfo.no 310005 应判过期: status=%s msg=%q", status, msg)
	}
	// 数值型 code（无引号）且缺少 msg 时，应给出可诊断的错误码/响应片段而非空泛提示
	_, status, msg = baiduLoginCredentialsWithStatus("temp", nil, nil,
		`{"errno":110001,"code":110001}`, 200)
	if status != "failed" || !strings.Contains(msg, "110001") {
		t.Fatalf("数值错误码应保留诊断信息: status=%s msg=%q", status, msg)
	}
	// 3xx 跳转由 Set-Cookie 下发正式 BDUSS/STOKEN
	cookies := []string{
		"BDUSS=formal-bduss; path=/; domain=.baidu.com; httponly",
		"STOKEN=formal-stoken; path=/; domain=.baidu.com",
	}
	creds, status, _ := baiduLoginCredentialsWithStatus("temp", map[string]string{"BAIDUID": "ABC:FG=1"}, cookies, "", 302)
	if status != "success" {
		t.Fatalf("302 Set-Cookie 换票应成功: status=%s", status)
	}
	parsed := core.ParseCookieHeader(creds.Cookie())
	if parsed["BDUSS"] != "formal-bduss" || parsed["STOKEN"] != "formal-stoken" || parsed["BAIDUID"] != "ABC:FG=1" {
		t.Fatalf("302 登录 Cookie 不完整: %+v", parsed)
	}
	// 3xx 跳转但未下发 BDUSS 时不得用临时 BDUSS 冒充正式登录态
	_, status, _ = baiduLoginCredentialsWithStatus("temp", nil, nil, "", 302)
	if status != "failed" {
		t.Fatalf("302 无 BDUSS 应判失败: status=%s", status)
	}
	// 转义的 unicode 错误消息可被正确识别
	_, status, msg = baiduLoginCredentialsWithStatus("temp", nil, nil,
		`{"errInfo":{"no":"310005","msg":"\u9a8c\u8bc1\u4fe1\u606f\u5df2\u8fc7\u671f"}}`, 200)
	if status != "expired" || !strings.Contains(msg, "刷新二维码") {
		t.Fatalf("unicode 转义过期消息应判过期: status=%s msg=%q", status, msg)
	}
}

func TestBaiduTokenValue(t *testing.T) {
	if got := baiduTokenValue(`"abc\/def"`); got != "abc/def" {
		t.Fatalf("token 清洗失败: %q", got)
	}
}
