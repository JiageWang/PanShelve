package pipeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/strm"
)

// errJobCancelled 表示任务被用户主动删除，执行链路应立即退出，
// 不更新为失败状态、不触发自动补位。
var errJobCancelled = errors.New("任务已取消")

func checkCancelled(jobID int64) error {
	if Q.IsCancelled(jobID) {
		return errJobCancelled
	}
	return nil
}

// DeleteJob 删除任务记录，并同步删除该任务在网盘中产生的文件与文件夹
// （包含 temp 暂存文件与归位后的作品/季目录）。仅删除本任务产出的对象，
// 不触碰媒体根目录与分类根目录。
func DeleteJob(id int64) error {
	j, err := GetJob(id)
	if err != nil {
		return err
	}
	if Q.IsRunning(id) {
		Q.Cancel(id)
		// 等待在途执行在阶段边界退出，避免边删除边继续创建目录/文件。
		deadline := time.Now().Add(3 * time.Second)
		for Q.IsRunning(id) && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
		}
		if Q.IsRunning(id) {
			return fmt.Errorf("任务正在执行中，请稍候再试")
		}
		Q.clearCancelled(id)
	}
	if err := deleteJobCloud(j); err != nil {
		core.LogWarn("Pipeline", fmt.Sprintf("删除任务 #%d 的网盘文件失败: %v", id, err))
	}
	if err := deleteJobLocal(j); err != nil {
		core.LogWarn("Pipeline", fmt.Sprintf("删除任务 #%d 的本地下载文件失败: %v", id, err))
	}
	if _, err := db.DB.Exec("DELETE FROM jobs WHERE id = ?", id); err != nil {
		return err
	}
	core.Bus.Publish("job", map[string]any{"action": "deleted", "job": j})
	return nil
}

// deleteJobCloud 删除任务产出目录与文件；定位不到账号或网盘对象时静默跳过，
// 确保失败任务（可能从未落地任何文件）也能被顺利删除。
func deleteJobCloud(j Job) error {
	// 本地下载任务只把网盘文件拉到本地，不产生云端文件，删除任务时绝不触碰网盘
	if j.Type == JobTypeLocalDownload {
		return nil
	}
	cp := loadCheckpoint(j.Payload)
	accountID := cp.AccountID
	if accountID <= 0 && j.DriveAccountID != nil {
		accountID = *j.DriveAccountID
	}
	if accountID <= 0 {
		return nil
	}
	acc, err := drives.GetAccount(accountID, true)
	if err != nil {
		return nil
	}
	adapter, ok := drives.GetAdapter(acc.Type)
	if !ok {
		return nil
	}
	deleter, ok := adapter.(drives.RemoteDeleter)
	if !ok {
		return nil
	}
	creds := acc.Credentials

	deleteDir := func(cloudPath string) {
		dirID := locateJobCloudFolder(adapter, acc, cloudPath)
		if dirID == "" {
			return
		}
		if derr := deleter.DeleteFile(dirID, creds); derr != nil {
			core.LogWarn("Pipeline", fmt.Sprintf("删除任务归位目录失败: %v", derr))
		} else {
			core.LogInfo("Pipeline", "删除任务时已同步删除网盘目录", map[string]any{"jobId": j.ID, "path": cloudPath})
		}
	}
	deleteTempFile := func(f *drives.DriveFile) {
		if f == nil || f.ID == "" {
			return
		}
		if derr := deleter.DeleteFile(f.ID, creds); derr != nil {
			core.LogWarn("Pipeline", fmt.Sprintf("删除任务暂存文件失败: %v", derr))
		} else {
			core.LogInfo("Pipeline", "删除任务时已同步删除网盘文件", map[string]any{"jobId": j.ID, "file": f.Name})
		}
	}

	if len(cp.Items) > 0 {
		// 批量任务（按季/全季）：逐季删除归位目录，并清理 temp 中可能残留的落地文件。
		seenDir := map[string]bool{}
		for _, it := range cp.Items {
			if it.CloudPath != "" {
				if dirID := locateJobCloudFolder(adapter, acc, it.CloudPath); dirID != "" && !seenDir[dirID] {
					seenDir[dirID] = true
					deleteDir(it.CloudPath)
				}
			}
		}
		for _, it := range cp.Items {
			deleteTempFile(it.RemoteFile)
		}
		return nil
	}

	// 1) 归位后的作品/季目录：一次删除整个目录及其下全部文件与元数据 sidecar
	cloudPath := firstNonEmpty(cp.CloudPath, deref(j.TargetPath))
	deleteDir(cloudPath)

	// 2) temp 中可能残留的落地文件：已归位时该 fid 通常已不存在，网盘接口按幂等成功处理。
	deleteTempFile(cp.RemoteFile)
	return nil
}

// deleteJobLocal 删除「保存到本地」任务已落地的文件，并清理因此变空的父目录。
// 仅删除任务清单内且经 SafeJoinLocal 校验的路径，绝不删除 localRoot 本身。
func deleteJobLocal(j Job) error {
	if j.Type != JobTypeLocalDownload || j.Payload == nil {
		return nil
	}
	root := payloadStr(j.Payload, "localRoot")
	if root == "" {
		return nil
	}
	raw, ok := j.Payload["files"]
	if !ok {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	var files []LocalDownloadFile
	if err := json.Unmarshal(b, &files); err != nil {
		return err
	}
	cleanRoot := filepath.Clean(root)
	dirs := map[string]bool{}
	removed := 0
	for _, f := range files {
		dest, err := strm.SafeJoinLocal(cleanRoot, f.RelPath)
		if err != nil {
			continue
		}
		if err := os.Remove(dest); err != nil {
			if !os.IsNotExist(err) {
				core.LogWarn("Pipeline", fmt.Sprintf("删除任务本地文件失败 %s: %v", dest, err))
			}
			continue
		}
		removed++
		for dir := filepath.Dir(dest); dir != cleanRoot && strings.HasPrefix(dir, cleanRoot+string(os.PathSeparator)); dir = filepath.Dir(dir) {
			dirs[dir] = true
		}
	}
	// 按路径长度降序清理空目录，避免留下层层空壳
	list := make([]string, 0, len(dirs))
	for d := range dirs {
		list = append(list, d)
	}
	sort.Slice(list, func(i, j int) bool { return len(list[i]) > len(list[j]) })
	for _, d := range list {
		_ = os.Remove(d) // 目录非空时失败属正常，忽略
	}
	if removed > 0 {
		core.LogInfo("Pipeline", "删除任务时已同步删除本地文件", map[string]any{"jobId": j.ID, "count": removed, "root": cleanRoot})
	}
	return nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// locateJobCloudFolder 从形如「夸克网盘/movies/沙丘2 (2024)/沙丘2.2024.2160p.mkv」
// 的路径中剥离网盘标签与媒体根目录，再从分类根目录逐级定位作品/季目录 ID。
// 同时兼容自定义根目录与历史 /CloudMediaHub、/PanShelve 任务路径。
func locateJobCloudFolder(adapter drives.Adapter, acc drives.Account, cloudPath string) string {
	if cloudPath == "" {
		return ""
	}
	rel := strings.Trim(cloudPath, "/")
	// 去掉开头的网盘标签，如 "夸克网盘/"
	if idx := strings.Index(rel, "/"); idx > 0 {
		head := rel[:idx]
		for _, t := range []drives.DriveType{drives.Quark, drives.Baidu, drives.Pan115, drives.Aliyun} {
			if strings.EqualFold(head, drives.Label(t)) {
				rel = rel[idx+1:]
				break
			}
		}
	}
	folders := drives.GetHubFolders(acc.ID)
	category, segs, ok := drives.StripCategoryRoot(rel, folders)
	if !ok || len(segs) < 2 || len(segs) > 6 {
		return ""
	}
	// 最后一段为文件名，其余为目录层级（至少保留作品目录一层）
	dirSegs := segs[:len(segs)-1]
	current := folders.FolderForMedia(category)
	if current == "" {
		return ""
	}
	for _, seg := range dirSegs {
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
