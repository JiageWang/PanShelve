package pipeline

import (
	"errors"
	"strings"
	"testing"
)

func TestRetryStageMaxThreeAttempts(t *testing.T) {
	calls := 0
	_, err := retryStage("转存", func() (any, error) {
		calls++
		return nil, errors.New("网络波动")
	})
	if err == nil || !strings.Contains(err.Error(), "已尝试 3 次") {
		t.Fatalf("应返回 3 次尝试后的错误: %v", err)
	}
	if calls != 3 {
		t.Fatalf("最多尝试 3 次，实际 %d 次", calls)
	}
}

func TestRetryStageStopsOnSuccess(t *testing.T) {
	calls := 0
	got, err := retryStage("下载", func() (string, error) {
		calls++
		if calls < 2 {
			return "", errors.New("临时失败")
		}
		return "ok", nil
	})
	if err != nil || got != "ok" || calls != 2 {
		t.Fatalf("应在第 2 次成功: got=%q err=%v calls=%d", got, err, calls)
	}
}

func TestRetryStageSkipsAuthErrors(t *testing.T) {
	calls := 0
	_, err := retryStage("转存", func() (any, error) {
		calls++
		return nil, errors.New("未配置网盘账号，请先登录")
	})
	if err == nil || calls != 1 {
		t.Fatalf("账号/配置错误不应重试: calls=%d err=%v", calls, err)
	}
}
