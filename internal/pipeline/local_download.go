package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"panshelve/internal/core"
	"panshelve/internal/drives"
	"panshelve/internal/medialib"
	"panshelve/internal/metadata"
	"panshelve/internal/strm"
)

const (
	// JobTypeLocalDownload 表示把网盘作品按原目录结构与文件名下载到本地的任务。
	// 历史转存归位任务仍使用 "download"，两者必须区分，避免删除/重试/恢复链路误判。
	JobTypeLocalDownload = "local_download"
	// StageDownloading 是下载任务的阶段名，与转存任务的四阶段区分。
	StageDownloading = "downloading"
	maxDownloadDepth = 8
)

// LocalDownloadFile 描述一个从网盘下载到本地的真实文件。
// RelPath 相对本地映射根目录，保留网盘内的目录层级与原始文件名。
type LocalDownloadFile struct {
	FileID  string `json:"fileId"`
	Name    string `json:"name"`
	RelPath string `json:"relPath"`
	Size    int64  `json:"size"`
}

// LocalDownloadPlan 是创建下载任务时固化的文件清单与目标目录。
type LocalDownloadPlan struct {
	Title     string              `json:"title"`
	CloudPath string              `json:"cloudPath"`
	LocalRoot string              `json:"localRoot"`
	LocalPath string              `json:"localPath"`
	AccountID int64               `json:"accountId"`
	Files     []LocalDownloadFile `json:"files"`
	TotalSize int64               `json:"totalSize"`
}

// BuildLocalDownloadPlan 枚举媒体库作品（或指定季）网盘目录下的全部文件，
// 按「网盘分类根目录 → 本地分类根目录」映射出本地目录结构，文件名与网盘完全一致。
func BuildLocalDownloadPlan(cacheKey string, season int) (LocalDownloadPlan, error) {
	key := strings.TrimSpace(cacheKey)
	it, err := medialib.Get(key)
	if err != nil {
		return LocalDownloadPlan{}, err
	}
	if it == nil {
		return LocalDownloadPlan{}, fmt.Errorf("媒体库资源不存在")
	}
	preview, err := strm.LocalTarget(it, season)
	if err != nil {
		return LocalDownloadPlan{}, err
	}
	if !preview.Mapped {
		return LocalDownloadPlan{}, fmt.Errorf("%s", preview.Reason)
	}
	acc, err := drives.GetAccount(it.AccountID, true)
	if err != nil {
		return LocalDownloadPlan{}, fmt.Errorf("网盘账号不存在或已解绑")
	}
	adapter, ok := drives.GetAdapter(acc.Type)
	if !ok {
		return LocalDownloadPlan{}, fmt.Errorf("不支持的网盘类型：%s", acc.Type)
	}

	type dirTarget struct{ ID string }
	var targets []dirTarget
	if season > 0 {
		for _, s := range it.Seasons {
			if s.Season == season && s.FolderID != "" {
				targets = append(targets, dirTarget{ID: s.FolderID})
				break
			}
		}
		if len(targets) == 0 {
			return LocalDownloadPlan{}, fmt.Errorf("未找到第 %d 季目录", season)
		}
	} else if it.Category == "tv" && len(it.Seasons) > 0 {
		for _, s := range it.Seasons {
			if s.FolderID != "" {
				targets = append(targets, dirTarget{ID: s.FolderID})
			}
		}
	}
	if len(targets) == 0 && it.ParentID != "" {
		targets = append(targets, dirTarget{ID: it.ParentID})
	}

	// 作品/季目录相对本地分类根目录的路径段，作为文件 RelPath 的前缀
	baseRel, err := filepath.Rel(preview.LocalRoot, preview.LocalPath)
	if err != nil {
		return LocalDownloadPlan{}, err
	}
	baseRel = strings.TrimPrefix(filepath.ToSlash(baseRel), "./")
	if baseRel == "." {
		baseRel = ""
	}

	files := []LocalDownloadFile{}
	seen := map[string]bool{}
	var walk func(dirID, relDir string, depth int) error
	walk = func(dirID, relDir string, depth int) error {
		if dirID == "" || depth > maxDownloadDepth {
			return nil
		}
		entries, err := adapter.ListFiles(dirID, acc.Credentials)
		if err != nil {
			return fmt.Errorf("读取网盘目录失败：%v", err)
		}
		for _, f := range entries {
			if f.IsDir {
				if err := walk(f.ID, path.Join(relDir, f.Name), depth+1); err != nil {
					return err
				}
				continue
			}
			// 跳过系统元数据与隐藏文件，保留视频、字幕等网盘中的实际媒体文件
			if metadata.IsSidecarName(f.Name) || strings.HasPrefix(f.Name, ".") {
				continue
			}
			rel := path.Join(baseRel, relDir, f.Name)
			if _, err := strm.SafeJoinLocal(preview.LocalRoot, rel); err != nil {
				continue
			}
			if seen[rel] {
				continue
			}
			seen[rel] = true
			files = append(files, LocalDownloadFile{
				FileID:  f.ID,
				Name:    f.Name,
				RelPath: rel,
				Size:    f.Size,
			})
		}
		return nil
	}
	for _, t := range targets {
		if err := walk(t.ID, "", 0); err != nil {
			return LocalDownloadPlan{}, err
		}
	}
	if len(files) == 0 {
		return LocalDownloadPlan{}, fmt.Errorf("该网盘目录下没有可下载的文件")
	}
	sort.Slice(files, func(i, j int) bool { return files[i].RelPath < files[j].RelPath })
	total := int64(0)
	for _, f := range files {
		total += f.Size
	}
	title := firstNonEmpty(it.Title, it.FolderName)
	if season > 0 {
		title = fmt.Sprintf("%s 第%d季", title, season)
	}
	return LocalDownloadPlan{
		Title:     title,
		CloudPath: preview.CloudPath,
		LocalRoot: preview.LocalRoot,
		LocalPath: preview.LocalPath,
		AccountID: acc.ID,
		Files:     files,
		TotalSize: total,
	}, nil
}

// EnqueueLocalDownload 创建一条下载任务并立即入队，进度由任务队列统一维护与推送。
func EnqueueLocalDownload(cacheKey string, season int) (Job, error) {
	plan, err := BuildLocalDownloadPlan(cacheKey, season)
	if err != nil {
		return Job{}, err
	}
	payload := map[string]any{
		"title":     plan.Title,
		"key":       strings.TrimSpace(cacheKey),
		"season":    season,
		"accountId": plan.AccountID,
		"cloudPath": plan.CloudPath,
		"localRoot": plan.LocalRoot,
		"localPath": plan.LocalPath,
		"files":     plan.Files,
		"totalSize": plan.TotalSize,
	}
	return EnqueueJob(JobTypeLocalDownload, 0, plan.AccountID, payload)
}

// executeDownloadJob 按任务固化的文件清单逐个换取网盘直链并流式下载到本地，
// 支持断点续传与失败重试；已完整落地的文件会自动跳过。
func executeDownloadJob(j Job) error {
	p := j.Payload
	if p == nil {
		p = map[string]any{}
	}
	root := payloadStr(p, "localRoot")
	if root == "" {
		return fmt.Errorf("任务缺少本地下载目录")
	}
	raw, ok := p["files"]
	if !ok {
		return fmt.Errorf("任务缺少待下载文件清单")
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	var files []LocalDownloadFile
	if err := json.Unmarshal(b, &files); err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("任务没有可下载的文件")
	}
	total := payloadInt(p, "totalSize")
	if total <= 0 {
		for _, f := range files {
			total += f.Size
		}
	}

	accountID := payloadInt(p, "accountId")
	if j.DriveAccountID != nil && *j.DriveAccountID > 0 {
		accountID = *j.DriveAccountID
	}
	acc, err := drives.GetAccount(accountID, true)
	if err != nil {
		return fmt.Errorf("网盘账号不存在或已解绑")
	}
	adapter, ok := drives.GetAdapter(acc.Type)
	if !ok {
		return fmt.Errorf("不支持的网盘类型：%s", acc.Type)
	}

	// 删除任务时通过取消 context 中断正在下载的文件流
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if Q.IsCancelled(j.ID) {
					cancel()
					return
				}
			}
		}
	}()

	type progressSample struct {
		at    time.Time
		bytes int64
	}
	var samples []progressSample
	// report 使用最近约 12 秒的滑动窗口计算实时下载速率，避免瞬时抖动或跳过已完成文件导致速度虚高。
	report := func(done int64, ratio float64, resetSpeed bool) {
		if ctx.Err() != nil || Q.IsCancelled(j.ID) {
			return
		}
		if ratio > 0.99 {
			ratio = 0.99
		}
		now := time.Now()
		if resetSpeed {
			samples = nil
		}
		samples = append(samples, progressSample{at: now, bytes: done})
		for len(samples) > 2 && now.Sub(samples[0].at) > 12*time.Second {
			samples = samples[1:]
		}
		var speed int64
		if len(samples) >= 2 {
			first := samples[0]
			if dt := now.Sub(first.at).Seconds(); dt >= 0.4 {
				speed = int64(float64(done-first.bytes) / dt)
			}
		}
		UpdateJobWithSpeed(j.ID, "running", StageDownloading, ratio, done, total, speed, nil, stringPtr(root))
	}
	completed := int64(0)
	for _, f := range files {
		if err := checkCancelled(j.ID); err != nil {
			return err
		}
		dest, err := strm.SafeJoinLocal(root, f.RelPath)
		if err != nil {
			return fmt.Errorf("下载路径不安全：%s", f.RelPath)
		}
		if f.Size > 0 {
			if st, err := os.Stat(dest); err == nil && st.Size() == f.Size {
				completed += f.Size
				ratio := 1.0
				if total > 0 {
					ratio = float64(completed) / float64(total)
				}
				report(completed, ratio, true)
				continue
			}
		}
		// 断点续传时文件可能已有部分字节，速度窗口应从该基线起算，避免恢复瞬间虚高
		var existing int64
		if st, serr := os.Stat(dest); serr == nil {
			existing = st.Size()
		}
		report(completed+existing, downloadRatio(completed+existing, total), true)
		link, err := adapter.GetDownloadUrl(f.FileID, acc.Credentials, nil)
		if err != nil {
			return fmt.Errorf("获取 %s 的下载直链失败：%w", f.Name, err)
		}
		if link == nil || link.URL == "" {
			return fmt.Errorf("网盘未返回 %s 的下载直链", f.Name)
		}
		err = Download(ctx, DownloadOptions{
			URL:          link.URL,
			Dest:         dest,
			Headers:      link.Headers,
			ExpectedSize: f.Size,
			OnProgress: func(done, _ int64) {
				report(completed+done, downloadRatio(completed+done, total), false)
			},
		})
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				return errJobCancelled
			}
			return fmt.Errorf("下载 %s 失败：%w", f.Name, err)
		}
		if f.Size > 0 {
			completed += f.Size
		} else if st, err := os.Stat(dest); err == nil {
			completed += st.Size()
		}
		report(completed, downloadRatio(completed, total), true)
	}
	if err := checkCancelled(j.ID); err != nil {
		return err
	}
	UpdateJobWithSpeed(j.ID, "completed", StageCompleted, 1, total, total, 0, nil, stringPtr(root))
	core.LogInfo("Pipeline", "网盘文件已下载到本地", map[string]any{
		"jobId": j.ID, "localPath": root, "files": len(files), "bytes": total,
	})
	return nil
}

func downloadRatio(done, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return float64(done) / float64(total)
}
