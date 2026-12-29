package strm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"panshelve/internal/core"
	"panshelve/internal/db"
)

// SyncResult 汇总一次本地 strm 目录同步的结果。
type SyncResult struct {
	Added     int      `json:"added"`
	Updated   int      `json:"updated"`
	Removed   int      `json:"removed"`
	Scanned   int      `json:"scanned"`
	Errors    []string `json:"errors"`
	ElapsedMs int64    `json:"elapsedMs"`
}

var (
	syncMu     sync.Mutex
	statusMu   sync.Mutex
	syncStatus = map[string]any{
		"lastSyncAt": "",
		"lastResult": SyncResult{},
	}
)

// SyncStatus 返回最近一次同步的时间与结果摘要，供设置页展示。
func SyncStatus() map[string]any {
	statusMu.Lock()
	defer statusMu.Unlock()
	s := db.GetSettings().Strm
	return map[string]any{
		"lastSyncAt":     syncStatus["lastSyncAt"],
		"lastResult":     syncStatus["lastResult"],
		"localMovieRoot": s.LocalMovieRoot,
		"localTVRoot":    s.LocalTVRoot,
		"syncCron":       s.SyncCron,
	}
}

// SyncNeeded 判断当前配置是否允许执行本地 strm 目录同步。
func SyncNeeded(s db.Settings) bool {
	return s.Scheduler.Enabled && s.Strm.Enabled &&
		(s.Strm.LocalMovieRoot != "" || s.Strm.LocalTVRoot != "")
}

// SyncLocal 将有效媒体库资源按当前目录与命名规范导出到电影/剧集两个本地目录，
// .strm 文件内容为签名播放地址，并清理由 PanShelve 生成但网盘中已失效的 .strm 文件。
// 若任一作品列举失败，本轮只写入成功枚举的条目，跳过清理以避免误删。
func SyncLocal(baseURL string) (SyncResult, error) {
	s := db.GetSettings().Strm
	if !s.Enabled {
		return SyncResult{}, errors.New("本地 strm 目录导出已关闭")
	}
	roots := map[string]string{}
	if s.LocalMovieRoot != "" {
		roots["movie"] = s.LocalMovieRoot
	}
	if s.LocalTVRoot != "" {
		roots["tv"] = s.LocalTVRoot
	}
	if len(roots) == 0 {
		return SyncResult{}, errors.New("尚未配置本地 strm 映射目录")
	}
	if !syncMu.TryLock() {
		return SyncResult{}, errors.New("strm 同步正在进行中，请稍后再试")
	}
	defer syncMu.Unlock()

	start := time.Now()
	res := SyncResult{Errors: []string{}}
	entries, errs, err := BuildAllEntries(baseURL)
	if err != nil {
		return res, err
	}
	res.Errors = append(res.Errors, errs...)
	keep := map[string]bool{}
	for _, e := range entries {
		root, ok := roots[e.Category]
		if !ok {
			continue
		}
		dest, err := SafeJoinLocal(root, e.StrmPath)
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("非法 strm 路径 %s: %v", e.StrmPath, err))
			continue
		}
		content := []byte(e.URL + "\n")
		old, readErr := os.ReadFile(dest)
		keep[filepath.Clean(dest)] = true
		if readErr == nil && string(old) == string(content) {
			res.Scanned++
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("创建目录失败 %s: %v", dest, err))
			continue
		}
		if err := writeFileAtomic(dest, content); err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("写入失败 %s: %v", dest, err))
			continue
		}
		if readErr == nil {
			res.Updated++
		} else {
			res.Added++
		}
	}
	res.Scanned += res.Added + res.Updated

	// fail-safe：只要本轮存在网盘列举失败，就不清理旧文件，避免瞬时故障导致片库缺集
	if len(errs) == 0 {
		for _, root := range roots {
			removed, cleanErrs := cleanLocalStrmTree(root, keep)
			res.Removed += removed
			res.Errors = append(res.Errors, cleanErrs...)
		}
	}
	res.ElapsedMs = time.Since(start).Milliseconds()
	statusMu.Lock()
	syncStatus["lastSyncAt"] = time.Now().Format("2006-01-02 15:04:05")
	syncStatus["lastResult"] = res
	statusMu.Unlock()
	if len(res.Errors) > 0 {
		core.LogWarn("Strm", fmt.Sprintf("本地 strm 同步完成（含 %d 个错误）: 新增 %d 更新 %d 清理 %d，首个错误: %s",
			len(res.Errors), res.Added, res.Updated, res.Removed, res.Errors[0]))
	} else {
		core.LogInfo("Strm", fmt.Sprintf("本地 strm 同步完成: 共 %d 个，新增 %d 更新 %d 清理 %d",
			res.Scanned, res.Added, res.Updated, res.Removed))
	}
	return res, nil
}

// isGeneratedStrm 判断 .strm 是否为 PanShelve 写入（内容含签名播放地址）。
func isGeneratedStrm(data []byte) bool {
	return strings.Contains(string(data), "/api/strm/play?")
}

// cleanLocalStrmTree 删除 PanShelve 生成且已不在目标集合中的 .strm，并清理变空的目录。
func cleanLocalStrmTree(root string, keep map[string]bool) (int, []string) {
	var dirs []string
	var errs []string
	removed := 0
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == filepath.Clean(root) {
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		if !strings.EqualFold(filepath.Ext(d.Name()), ".strm") || keep[filepath.Clean(p)] {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || !isGeneratedStrm(data) {
			return nil // 仅删除 PanShelve 生成的 strm，不触碰用户自有文件
		}
		if err := os.Remove(p); err == nil {
			removed++
		} else {
			errs = append(errs, fmt.Sprintf("清理失效 strm 失败 %s: %v", p, err))
		}
		return nil
	})
	if err != nil {
		errs = append(errs, fmt.Sprintf("遍历本地目录失败 %s: %v", root, err))
	}
	// 自底向上删除空目录，保留 root 本身
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err == nil && len(entries) == 0 {
			_ = os.Remove(dir)
		}
	}
	return removed, errs
}
