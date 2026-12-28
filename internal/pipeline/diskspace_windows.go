//go:build windows

package pipeline

// freeDiskSpace 在 Windows 上无法用 syscall.Statfs 获取，返回 0 表示跳过预检。
func freeDiskSpace(string) int64 { return 0 }
