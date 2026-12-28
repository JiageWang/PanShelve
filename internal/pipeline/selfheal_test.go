package pipeline

import "testing"

func TestIsConfigOrAuthError(t *testing.T) {
	yes := []string{
		"未配置 夸克网盘 账号，请先在「网盘授权」中添加并登录",
		"登录态已失效，请重新授权",
		"Cookie 过期",
		"未配置 TMDB API Key",
		"未配置媒体库路径",
		"unauthorized: token expired",
	}
	for _, s := range yes {
		if !isConfigOrAuthError(s) {
			t.Errorf("应识别为配置/凭据错误: %q", s)
		}
	}
	no := []string{
		"分享链接已失效",
		"HTTP 404",
		"下载中断: connection reset",
		"文件不存在",
	}
	for _, s := range no {
		if isConfigOrAuthError(s) {
			t.Errorf("不应识别为配置/凭据错误: %q", s)
		}
	}
}
