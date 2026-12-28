package medialib

import (
	"fmt"
	"path"
	"strings"

	"panshelve/internal/core"
	"panshelve/internal/drives"
)

// DeleteCloud 同步删除媒体条目在网盘中对应的作品目录或媒体文件。
// 优先按 FolderPath 从分类根目录逐级定位作品目录并整目录删除；
// 若目录定位失败，则回退到删除 ParentID 下的媒体文件与元数据 sidecar。
// 返回删除的云端对象数量与第一个错误（若部分失败）。
func DeleteCloud(it *MediaItem) (int, error) {
	if it == nil {
		return 0, nil
	}
	acc, err := drives.GetAccount(it.AccountID, true)
	if err != nil {
		return 0, fmt.Errorf("读取网盘账号失败: %w", err)
	}
	adapter, ok := drives.GetAdapter(drives.DriveType(it.DriveType))
	if !ok {
		return 0, fmt.Errorf("不支持的网盘类型: %s", it.DriveType)
	}
	deleter, ok := adapter.(drives.RemoteDeleter)
	if !ok {
		return 0, fmt.Errorf("%s 暂不支持云端删除", drives.Label(drives.DriveType(it.DriveType)))
	}
	creds := acc.Credentials

	// 1) 优先删除整个作品目录（一次删除包含该作品下所有季/集与元数据文件）
	if folderID := findWorkFolder(adapter, acc, it); folderID != "" {
		if err := deleter.DeleteFile(folderID, creds); err == nil {
			core.LogInfo("MediaLib", "已删除网盘作品目录", map[string]any{
				"title": it.Title, "drive": it.DriveType, "folder": it.FolderPath,
			})
			return 1, nil
		} else {
			core.LogWarn("MediaLib", fmt.Sprintf("删除网盘作品目录失败，回退逐个删除文件: %v", err))
		}
	}

	// 2) 回退：删除所在目录中的媒体文件与 sidecar（至少包含 it.FileID）
	ids := collectDeleteFileIDs(adapter, it, creds)
	if len(ids) == 0 {
		return 0, nil
	}
	deleted, varErr := 0, error(nil)
	for _, id := range ids {
		if err := deleter.DeleteFile(id, creds); err != nil {
			if varErr == nil {
				varErr = err
			}
			continue
		}
		deleted++
	}
	if deleted > 0 {
		core.LogInfo("MediaLib", "已同步删除网盘媒体文件", map[string]any{
			"title": it.Title, "drive": it.DriveType, "count": deleted,
		})
	}
	return deleted, varErr
}

// DeleteCloudSeason 仅删除剧集某一季的网盘目录及其下所有文件。
func DeleteCloudSeason(it *MediaItem, season int) (int, error) {
	if it == nil || season <= 0 {
		return 0, nil
	}
	var target *SeasonInfo
	for i := range it.Seasons {
		if it.Seasons[i].Season == season {
			target = &it.Seasons[i]
			break
		}
	}
	if target == nil {
		return 0, fmt.Errorf("未找到第 %d 季目录", season)
	}
	acc, err := drives.GetAccount(it.AccountID, true)
	if err != nil {
		return 0, fmt.Errorf("读取网盘账号失败: %w", err)
	}
	adapter, ok := drives.GetAdapter(drives.DriveType(it.DriveType))
	if !ok {
		return 0, fmt.Errorf("不支持的网盘类型: %s", it.DriveType)
	}
	deleter, ok := adapter.(drives.RemoteDeleter)
	if !ok {
		return 0, fmt.Errorf("%s 暂不支持云端删除", drives.Label(drives.DriveType(it.DriveType)))
	}
	folderID := findFolderByPath(adapter, acc, target.FolderPath)
	if folderID == "" {
		folderID = target.FolderID
	}
	if folderID == "" {
		return 0, fmt.Errorf("定位第 %d 季目录失败: %s", season, target.FolderPath)
	}
	if err := deleter.DeleteFile(folderID, acc.Credentials); err != nil {
		return 0, fmt.Errorf("删除第 %d 季网盘目录失败: %w", season, err)
	}
	core.LogInfo("MediaLib", "已删除网盘季目录", map[string]any{
		"title": it.Title, "season": season, "drive": it.DriveType, "folder": target.FolderPath,
	})
	return 1, nil
}

// findWorkFolder 从分类根目录按 FolderPath 逐级定位作品目录 ID。
func findWorkFolder(adapter drives.Adapter, acc drives.Account, it *MediaItem) string {
	return findFolderByPath(adapter, acc, it.FolderPath)
}

// findFolderByPath 从分类根目录按配置的媒体根目录相对路径逐级定位目录 ID（兼容历史路径）。
func findFolderByPath(adapter drives.Adapter, acc drives.Account, folderPath string) string {
	folders := drives.GetHubFolders(acc.ID)
	category, rest, ok := drives.StripCategoryRoot(folderPath, folders)
	if !ok {
		return ""
	}
	current := folders.FolderForMedia(category)
	if current == "" {
		return ""
	}
	for _, seg := range rest {
		if seg == "" || strings.HasPrefix(seg, ".") {
			continue
		}
		files, err := adapter.ListFiles(current, acc.Credentials)
		if err != nil {
			return ""
		}
		found := ""
		for _, f := range files {
			if f.IsDir && strings.EqualFold(f.Name, seg) {
				found = f.ID
				break
			}
		}
		if found == "" {
			return ""
		}
		current = found
	}
	return current
}

// collectDeleteFileIDs 收集作品所在目录下的媒体文件与 sidecar，并确保主文件在内。
func collectDeleteFileIDs(adapter drives.Adapter, it *MediaItem, creds drives.Credentials) []string {
	seen := map[string]bool{}
	ids := []string{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if it.ParentID != "" {
		if files, err := adapter.ListFiles(it.ParentID, creds); err == nil {
			for _, f := range files {
				if f.IsDir {
					continue
				}
				ext := strings.ToLower(path.Ext(f.Name))
				if mediaExts[ext] || f.Name == sidecarName {
					add(f.ID)
				}
			}
		}
	}
	add(it.FileID)
	return ids
}
