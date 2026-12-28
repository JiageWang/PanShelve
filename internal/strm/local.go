package strm

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/medialib"
)

// LocalPreview 描述网盘目录到本地目录的映射结果，用于保存前预览与失败原因提示。
type LocalPreview struct {
	Mapped    bool   `json:"mapped"`
	Reason    string `json:"reason,omitempty"`
	CloudRoot string `json:"cloudRoot"`
	LocalRoot string `json:"localRoot"`
	CloudPath string `json:"cloudPath"`
	LocalPath string `json:"localPath,omitempty"`
}

// LocalSaveResult 是一次「保存到本地地址」的写入结果。
type LocalSaveResult struct {
	LocalPath string   `json:"localPath"`
	CloudPath string   `json:"cloudPath"`
	LocalRoot string   `json:"localRoot"`
	Files     []string `json:"files"`
	Count     int      `json:"count"`
}

// LocalTarget 按「网盘电影/剧集根目录 → 本地电影/剧集根目录」的映射关系，
// 将媒体库作品（或指定季）的网盘目录换算为本地目标目录，不做任何写盘操作。
func LocalTarget(it *medialib.MediaItem, season int) (LocalPreview, error) {
	if it == nil {
		return LocalPreview{}, fmt.Errorf("媒体库资源不存在")
	}
	paths := db.GetSettings().Paths.Normalize()
	localRoot := paths.LocalRoot(it.Category)
	if localRoot == "" {
		label := "本地电影根目录"
		if it.Category == "tv" {
			label = "本地剧集根目录"
		}
		return LocalPreview{
			Mapped:    false,
			Reason:    fmt.Sprintf("尚未配置%s，请先在「系统设置 → 媒体根目录与本地映射」设置映射关系", label),
			CloudRoot: paths.CloudRoot(it.Category),
			CloudPath: it.FolderPath,
		}, nil
	}

	// 复用与媒体库扫描/转存归位一致的根目录识别逻辑，兼容当前默认、历史默认与用户自定义根目录
	_, relSegs, ok := drives.StripCategoryRoot(it.FolderPath, drives.GetHubFolders(it.AccountID))
	if !ok || len(relSegs) == 0 {
		return LocalPreview{
			Mapped:    false,
			Reason:    "该媒体目录不在已配置的网盘媒体根目录内，无法映射到本地地址",
			CloudRoot: paths.CloudRoot(it.Category),
			LocalRoot: localRoot,
			CloudPath: it.FolderPath,
		}, nil
	}
	cloudPath := it.FolderPath
	if season > 0 {
		if it.Category != "tv" {
			return LocalPreview{}, fmt.Errorf("仅剧集支持按季保存")
		}
		var folderName string
		for _, s := range it.Seasons {
			if s.Season == season {
				folderName = s.FolderName
				break
			}
		}
		if folderName == "" {
			return LocalPreview{}, fmt.Errorf("未找到第 %d 季目录", season)
		}
		relSegs = append(relSegs, folderName)
		cloudPath = path.Join(it.FolderPath, folderName)
	}

	clean := make([]string, 0, len(relSegs))
	for _, seg := range relSegs {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "/\\\x00\r\n") {
			return LocalPreview{}, fmt.Errorf("媒体目录包含非法路径段，已拒绝写入本地")
		}
		clean = append(clean, seg)
	}
	target, err := SafeJoinLocal(localRoot, strings.Join(clean, "/"))
	if err != nil {
		return LocalPreview{}, err
	}
	return LocalPreview{
		Mapped:    true,
		CloudRoot: paths.CloudRoot(it.Category),
		LocalRoot: localRoot,
		CloudPath: cloudPath,
		LocalPath: target,
	}, nil
}

// LocalPreviewByKey 按媒体库标识查询本地目录映射预览。
func LocalPreviewByKey(cacheKey string, season int) (LocalPreview, error) {
	it, err := medialib.Get(strings.TrimSpace(cacheKey))
	if err != nil {
		return LocalPreview{}, err
	}
	return LocalTarget(it, season)
}

// SaveLocal 将某部作品（或剧集某一季）的 .strm 播放文件按目录映射一键写入本地文件系统。
// 保留为 strm 导出旧入口；媒体库「保存到本地」现走 pipeline 真实文件下载任务。
// 仅写入体积很小的 .strm 文本文件，不下载任何视频文件；播放器读取该本地目录即可直接播放。
func SaveLocal(cacheKey string, season int, baseURL string) (LocalSaveResult, error) {
	key := strings.TrimSpace(cacheKey)
	it, err := medialib.Get(key)
	if err != nil {
		return LocalSaveResult{}, err
	}
	preview, err := LocalTarget(it, season)
	if err != nil {
		return LocalSaveResult{}, err
	}
	if !preview.Mapped {
		return LocalSaveResult{}, fmt.Errorf("%s", preview.Reason)
	}
	entries, err := BuildPlan(key, season, baseURL)
	if err != nil {
		return LocalSaveResult{}, err
	}
	if len(entries) == 0 {
		return LocalSaveResult{}, fmt.Errorf("该目录下没有可生成 .strm 的媒体文件")
	}
	if err := os.MkdirAll(preview.LocalPath, 0o755); err != nil {
		return LocalSaveResult{}, fmt.Errorf("创建本地目录失败: %w", err)
	}

	written := make([]string, 0, len(entries))
	writtenNames := make(map[string]bool, len(entries))
	for _, e := range entries {
		name := e.StrmName
		if name == "" || name == "." || name == ".." || path.Base(name) != name || strings.ContainsAny(name, "/\\\x00\r\n") {
			continue
		}
		dest, err := SafeJoinLocal(preview.LocalPath, name)
		if err != nil {
			continue
		}
		if err := writeFileAtomic(dest, []byte(e.URL+"\n")); err != nil {
			return LocalSaveResult{}, fmt.Errorf("写入 %s 失败: %w", name, err)
		}
		written = append(written, dest)
		writtenNames[name] = true
	}
	if len(written) == 0 {
		return LocalSaveResult{}, fmt.Errorf("没有成功写入的 .strm 文件，请检查文件名是否合法")
	}
	// 清理同一作品目录内由 PanShelve 生成、但网盘中已不存在的旧 .strm，避免播放器读到失效条目
	removeStaleLocalStrm(preview.LocalPath, writtenNames)

	return LocalSaveResult{
		LocalPath: preview.LocalPath,
		CloudPath: preview.CloudPath,
		LocalRoot: preview.LocalRoot,
		Files:     written,
		Count:     len(written),
	}, nil
}

// SafeJoinLocal 将相对路径安全拼接到本地根目录内，拒绝任何形式的上跳与绝对路径覆盖。
func SafeJoinLocal(root, rel string) (string, error) {
	cleanRoot := filepath.Clean(root)
	rel = strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/"), "/")
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return "", fmt.Errorf("目标路径超出本地根目录，已拒绝写入")
		}
	}
	rel = path.Clean("/" + rel)
	rel = strings.TrimPrefix(rel, "/")
	target := cleanRoot
	if rel != "" && rel != "." {
		target = filepath.Join(cleanRoot, filepath.FromSlash(rel))
	}
	check, err := filepath.Rel(cleanRoot, target)
	if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("目标路径超出本地根目录，已拒绝写入")
	}
	return target, nil
}

func writeFileAtomic(dest string, data []byte) error {
	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".panshelve-strm-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, dest)
}

func removeStaleLocalStrm(dir string, keep map[string]bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || keep[e.Name()] || !strings.EqualFold(path.Ext(e.Name()), ".strm") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		// 仅删除由 PanShelve 生成的 strm（含签名播放地址），不触碰用户自己的文件
		if err == nil && strings.Contains(string(data), "/api/strm/play?") {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
