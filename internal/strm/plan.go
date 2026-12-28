package strm

import (
	"archive/zip"
	"bytes"
	"fmt"
	"path"
	"sort"
	"strings"

	"panshelve/internal/core"
	"panshelve/internal/drives"
	"panshelve/internal/medialib"
)

// Entry 描述一个待生成/已生成的 .strm 文件。
type Entry struct {
	FileID   string `json:"fileId"`
	FileName string `json:"fileName"`
	StrmName string `json:"strmName"`
	StrmPath string `json:"strmPath"` // 遵循 Jellyfin 目录规范的路径
	FolderID string `json:"folderId"` // 网盘中目标目录 ID
	URL      string `json:"url"`      // 写入 .strm 文件的稳定播放地址
	Size     int64  `json:"size"`
}

var strmMediaExts = map[string]bool{
	".mkv": true, ".mp4": true, ".avi": true, ".mov": true, ".ts": true, ".wmv": true,
	".m4v": true, ".iso": true,
}

// StrmName 保持原媒体文件名（含 SXXEXX / 年份 / 分辨率等规格），仅把扩展名替换为 .strm，
// 这样 Emby / Jellyfin 能按文件名直接解析标题、季集与画质。
func StrmName(fileName string) string {
	ext := path.Ext(fileName)
	if ext == "" {
		return fileName + ".strm"
	}
	return strings.TrimSuffix(fileName, ext) + ".strm"
}

type dirTarget struct {
	ID      string
	RelPath string
}

// BuildPlan 枚举媒体库某条作品（或指定季）下的媒体文件，生成对应的 .strm 清单。
func BuildPlan(cacheKey string, season int, baseURL string) ([]Entry, error) {
	it, err := medialib.Get(strings.TrimSpace(cacheKey))
	if err != nil {
		return nil, err
	}
	if it == nil {
		return nil, fmt.Errorf("媒体库资源不存在")
	}
	acc, err := drives.GetAccount(it.AccountID, true)
	if err != nil {
		return nil, fmt.Errorf("网盘账号不存在或已解绑")
	}
	adapter, ok := drives.GetAdapter(acc.Type)
	if !ok {
		return nil, fmt.Errorf("不支持的网盘类型：%s", acc.Type)
	}
	var targets []dirTarget
	if season > 0 {
		found := false
		for _, s := range it.Seasons {
			if s.Season == season {
				p := s.FolderPath
				if p == "" {
					p = path.Join(it.FolderPath, s.FolderName)
				}
				targets = append(targets, dirTarget{ID: s.FolderID, RelPath: p})
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("未找到第 %d 季目录", season)
		}
	} else if it.Category == "tv" && len(it.Seasons) > 0 {
		for _, s := range it.Seasons {
			p := s.FolderPath
			if p == "" {
				p = path.Join(it.FolderPath, s.FolderName)
			}
			targets = append(targets, dirTarget{ID: s.FolderID, RelPath: p})
		}
	} else {
		targets = append(targets, dirTarget{ID: it.ParentID, RelPath: it.FolderPath})
	}

	var out []Entry
	seen := map[string]bool{}
	for _, t := range targets {
		if t.ID == "" {
			continue
		}
		files, err := adapter.ListFiles(t.ID, acc.Credentials)
		if err != nil {
			return nil, fmt.Errorf("读取网盘目录失败：%v", err)
		}
		for _, f := range files {
			if f.IsDir || !strmMediaExts[strings.ToLower(path.Ext(f.Name))] {
				continue
			}
			name := StrmName(f.Name)
			sp := path.Join(t.RelPath, name)
			if seen[sp] {
				continue
			}
			seen[sp] = true
			out = append(out, Entry{
				FileID:   f.ID,
				FileName: f.Name,
				StrmName: name,
				StrmPath: sp,
				FolderID: t.ID,
				URL:      PlayURL(baseURL, it.AccountID, f.ID, f.Name),
				Size:     f.Size,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StrmPath < out[j].StrmPath })
	return out, nil
}

// ExportZip 将媒体库全部（或指定分类）已刮削作品的 .strm 文件按 Jellyfin 目录结构打包。
func ExportZip(category string, scrapedOnly bool, baseURL string) ([]byte, error) {
	items, err := medialib.ListWith(category, "", scrapedOnly)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	count := 0
	for _, it := range items {
		entries, err := BuildPlan(it.CacheKey, 0, baseURL)
		if err != nil {
			core.LogWarn("Strm", fmt.Sprintf("跳过 %s: %v", it.Title, err))
			continue
		}
		for _, e := range entries {
			fh := &zip.FileHeader{Name: e.StrmPath, Method: zip.Deflate}
			fh.Flags |= 0x800 // UTF-8 文件名，避免中文目录在 Emby/Jellyfin 解压后乱码
			f, err := zw.CreateHeader(fh)
			if err != nil {
				continue
			}
			_, _ = f.Write([]byte(e.URL + "\n"))
			count++
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, fmt.Errorf("没有可导出的已刮削媒体，请先扫描网盘媒体库")
	}
	return buf.Bytes(), nil
}

// Publish 将 .strm 文件写入网盘对应作品目录，供挂载该网盘的 Emby / Jellyfin 直接读取。
func Publish(cacheKey string, season int, baseURL string) (int, []string, error) {
	it, err := medialib.Get(strings.TrimSpace(cacheKey))
	if err != nil {
		return 0, nil, err
	}
	if it == nil {
		return 0, nil, fmt.Errorf("媒体库资源不存在")
	}
	if !drives.SupportsTextUpload(drives.DriveType(it.DriveType)) {
		return 0, nil, fmt.Errorf("当前网盘不支持写入 .strm 文件，请使用「导出 strm」下载后自行放置")
	}
	entries, err := BuildPlan(cacheKey, season, baseURL)
	if err != nil {
		return 0, nil, err
	}
	acc, err := drives.GetAccount(it.AccountID, true)
	if err != nil {
		return 0, nil, err
	}
	written, errs := 0, []string{}
	for _, e := range entries {
		if err := drives.WriteTextFileOverwrite(acc.Type, e.FolderID, e.StrmName, e.URL+"\n", acc.Credentials); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", e.StrmName, err))
			continue
		}
		written++
	}
	ClearServiceCache()
	return written, errs, nil
}
