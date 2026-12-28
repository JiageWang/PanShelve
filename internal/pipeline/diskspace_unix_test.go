//go:build !windows

package pipeline

import "testing"

func TestFreeDiskSpace(t *testing.T) {
	dir := t.TempDir()
	free := freeDiskSpace(dir)
	if free <= 0 {
		t.Fatalf("可用磁盘空间应大于 0，实际 %d", free)
	}
	if got := freeDiskSpace(dir + "/not-exist"); got != 0 {
		t.Fatalf("不存在目录应返回 0，实际 %d", got)
	}
}
