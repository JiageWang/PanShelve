package strm

import (
	"archive/zip"
	"bytes"
	"fmt"
	"path"
	"sort"
	"strings"

	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/matching"
	"panshelve/internal/medialib"
	"panshelve/internal/metadata"
	"panshelve/internal/models"
)

// Entry 描述一个待生成/已生成的 .strm 文件。
// StrmPath 为相对分类根（movies / tv）的规范路径，不含网盘根目录前缀。
type Entry struct {
	AccountID int64  `json:"accountId"`
	Category  string `json:"category"`
	FileID    string `json:"fileId"`
	FileName  string `json:"fileName"`
	StrmName  string `json:"strmName"`
	StrmPath  string `json:"strmPath"` // 遵循 Jellyfin 目录规范的相对路径
	FolderID  string `json:"folderId"` // 网盘中目标目录 ID
	URL       string `json:"url"`      // 写入 .strm 文件的稳定播放地址
	Size      int64  `json:"size"`
}

var strmMediaExts = map[string]bool{
	".mkv": true, ".mp4": true, ".avi": true, ".mov": true, ".ts": true, ".wmv": true,
	".m4v": true, ".iso": true,
}

// StrmName 保持原媒体文件名（含 SXXEXX / 年份 / 分辨率等规格），仅把扩展名替换为 .strm。
func StrmName(fileName string) string {
	ext := path.Ext(fileName)
	if ext == "" {
		return fileName + ".strm"
	}
	return strings.TrimSuffix(fileName, ext) + ".strm"
}

type dirTarget struct {
	ID     string
	Season int
}

// validItem 判定媒体库条目是否来自当前有效网盘扫描范围。
func validItem(it medialib.MediaItem) (drives.Account, drives.Adapter, bool) {
	if medialib.IsHidden(it.CacheKey) {
		return drives.Account{}, nil, false
	}
	acc, err := drives.GetAccount(it.AccountID, true)
	if err != nil || acc.Status != "ok" {
		return drives.Account{}, nil, false
	}
	adapter, ok := drives.GetAdapter(acc.Type)
	if !ok {
		return drives.Account{}, nil, false
	}
	cat, relSegs, ok := drives.StripCategoryRoot(it.FolderPath, drives.GetHubFolders(it.AccountID))
	if !ok || len(relSegs) == 0 || cat != it.Category {
		return drives.Account{}, nil, false
	}
	return acc, adapter, true
}

// BuildPlan 枚举媒体库某条作品（或指定季）下的媒体文件，按当前目录与命名规范生成 .strm 清单。
func BuildPlan(cacheKey string, season int, baseURL string) ([]Entry, error) {
	it, err := medialib.Get(strings.TrimSpace(cacheKey))
	if err != nil {
		return nil, err
	}
	if it == nil {
		return nil, fmt.Errorf("媒体库资源不存在")
	}
	if _, _, ok := validItem(*it); !ok {
		return nil, fmt.Errorf("媒体库资源不存在或已失效")
	}
	entries, errs := buildItemEntries(*it, season, baseURL)
	if len(errs) > 0 {
		return nil, fmt.Errorf("%s", errs[0])
	}
	return entries, nil
}

// CollectEntries 按当前规范枚举给定媒体库条目的全部有效 .strm 条目，并返回列举/命名错误。
// 无效/隐藏/旧根目录条目直接跳过，不计入 errs。
func CollectEntries(items []medialib.MediaItem, baseURL string) ([]Entry, []string) {
	var out []Entry
	var errs []string
	for _, it := range items {
		if _, _, ok := validItem(it); !ok {
			continue
		}
		entries, e := buildItemEntries(it, 0, baseURL)
		out = append(out, entries...)
		errs = append(errs, e...)
	}
	// 全局碰撞消解：不同账号/作品渲染出相同规范路径时追加确定性后缀，避免本地导出互相覆盖
	sort.Slice(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		if out[i].StrmPath != out[j].StrmPath {
			return out[i].StrmPath < out[j].StrmPath
		}
		if out[i].AccountID != out[j].AccountID {
			return out[i].AccountID < out[j].AccountID
		}
		return out[i].FileID < out[j].FileID
	})
	used := map[string]int{}
	for i := range out {
		key := out[i].Category + "/" + out[i].StrmPath
		used[key]++
		if used[key] == 1 {
			continue
		}
		ext := path.Ext(out[i].StrmName)
		out[i].StrmName = strings.TrimSuffix(out[i].StrmName, ext) + fmt.Sprintf("_%d%s", used[key], ext)
		out[i].StrmPath = path.Join(path.Dir(out[i].StrmPath), out[i].StrmName)
	}
	return out, errs
}

// BuildAllEntries 枚举媒体库中全部已刮削且来自有效网盘扫描的 .strm 条目。
// errs 非空表示至少有一个目录列举或命名失败，调用方应据此跳过失效清理。
func BuildAllEntries(baseURL string) ([]Entry, []string, error) {
	items, err := medialib.ListAll("all", "", true)
	if err != nil {
		return nil, nil, err
	}
	entries, errs := CollectEntries(items, baseURL)
	return entries, errs, nil
}

func buildItemEntries(it medialib.MediaItem, season int, baseURL string) ([]Entry, []string) {
	acc, adapter, ok := validItem(it)
	if !ok {
		return nil, nil
	}
	settings := db.GetSettings()
	var targets []dirTarget
	if season > 0 {
		found := false
		for _, s := range it.Seasons {
			if s.Season == season {
				targets = append(targets, dirTarget{ID: s.FolderID, Season: s.Season})
				found = true
				break
			}
		}
		if !found {
			return nil, []string{fmt.Sprintf("未找到第 %d 季目录", season)}
		}
	} else if it.Category == "tv" && len(it.Seasons) > 0 {
		seasons := append([]medialib.SeasonInfo(nil), it.Seasons...)
		sort.Slice(seasons, func(i, j int) bool { return seasons[i].Season < seasons[j].Season })
		for _, s := range seasons {
			targets = append(targets, dirTarget{ID: s.FolderID, Season: s.Season})
		}
	} else {
		targets = append(targets, dirTarget{ID: it.ParentID})
	}

	var out []Entry
	var errs []string
	used := map[string]bool{}
	for _, t := range targets {
		if t.ID == "" {
			continue
		}
		files, err := adapter.ListFiles(t.ID, acc.Credentials)
		if err != nil {
			errs = append(errs, fmt.Sprintf("读取网盘目录失败 %s: %v", it.Title, err))
			continue
		}
		// 按文件 ID 排序保证同名冲突后缀的确定性
		sort.Slice(files, func(i, j int) bool { return files[i].ID < files[j].ID })
		var sInfo *medialib.SeasonInfo
		if it.Category == "tv" {
			for i := range it.Seasons {
				if it.Seasons[i].Season == t.Season {
					sInfo = &it.Seasons[i]
					break
				}
			}
		}
		for _, f := range files {
			if f.IsDir || !strmMediaExts[strings.ToLower(path.Ext(f.Name))] {
				continue
			}
			mt := models.Movie
			tpl := settings.Naming.Movie
			if it.Category == "tv" {
				mt = models.TV
				tpl = settings.Naming.TV
			}
			parsed := matching.ParseMediaTitle(f.Name)
			tags := parsed.Tags
			if tags.Resolution == "" {
				tags.Resolution = it.Resolution
			}
			if tags.Source == "" {
				tags.Source = it.Source
			}
			in := metadata.OrganizeInput{
				MediaType:    mt,
				Title:        it.Title,
				OriginalName: it.OriginalName,
				Year:         it.Year,
				TmdbID:       it.TmdbID,
				Season:       t.Season,
				Episode:      tags.Episode,
				Tags:         tags,
				Extension:    path.Ext(f.Name),
			}
			if mt == models.TV {
				in.Season = t.Season
				if in.Season <= 0 {
					in.Season = tags.Season
				}
				if in.Episode <= 0 && sInfo != nil {
					for _, ep := range sInfo.Episodes {
						if strings.EqualFold(ep.FileName, f.Name) {
							in.Episode = ep.Episode
							break
						}
					}
				}
				if in.Episode <= 0 {
					core.LogWarn("Strm", fmt.Sprintf("无法识别季集号，跳过 %s", f.Name))
					continue
				}
				if sInfo != nil {
					for _, ep := range sInfo.Episodes {
						if ep.Episode == in.Episode {
							in.EpisodeTitle = ep.Name
							break
						}
					}
				}
			}
			if in.Season <= 0 && mt == models.TV {
				core.LogWarn("Strm", fmt.Sprintf("无法识别季号，跳过 %s", f.Name))
				continue
			}
			dirs, rendered := metadata.RenderNamingTemplate(mt, tpl, in)
			renderedExt := path.Ext(rendered)
			name := strings.TrimSuffix(rendered, renderedExt) + ".strm"
			rel := path.Join(append(append([]string{}, dirs...), name)...)
			for suffix := 2; used[rel]; suffix++ {
				name = strings.TrimSuffix(rendered, renderedExt) + fmt.Sprintf("_%d.strm", suffix)
				rel = path.Join(append(append([]string{}, dirs...), name)...)
			}
			used[rel] = true
			out = append(out, Entry{
				AccountID: it.AccountID,
				Category:  it.Category,
				FileID:    f.ID,
				FileName:  f.Name,
				StrmName:  name,
				StrmPath:  rel,
				FolderID:  t.ID,
				URL:       PlayURL(baseURL, it.AccountID, f.ID, f.Name),
				Size:      f.Size,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StrmPath < out[j].StrmPath })
	return out, errs
}

// ExportZip 将媒体库全部（或指定分类）有效作品的 .strm 文件按 Jellyfin 目录结构打包。
func ExportZip(category string, scrapedOnly bool, baseURL string) ([]byte, error) {
	items, err := medialib.ListWith(category, "", scrapedOnly)
	if err != nil {
		return nil, err
	}
	entries, _ := CollectEntries(items, baseURL)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	count := 0
	for _, e := range entries {
		prefix := "movies"
		if e.Category == "tv" {
			prefix = "tv"
		}
		fh := &zip.FileHeader{Name: prefix + "/" + e.StrmPath, Method: zip.Deflate}
		fh.Flags |= 0x800 // UTF-8 文件名，避免中文目录在 Emby/Jellyfin 解压后乱码
		f, err := zw.CreateHeader(fh)
		if err != nil {
			continue
		}
		_, _ = f.Write([]byte(e.URL + "\n"))
		count++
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
