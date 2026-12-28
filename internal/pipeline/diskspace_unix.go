//go:build !windows

package pipeline

import "syscall"

// freeDiskSpace 返回 path 所在卷的可用字节数；获取失败时返回 0（表示未知，跳过预检）。
func freeDiskSpace(path string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0
	}
	return int64(st.Bavail) * int64(st.Bsize)
}
