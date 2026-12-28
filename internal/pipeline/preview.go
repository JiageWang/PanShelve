package pipeline

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/metadata"
	"panshelve/internal/models"
	"panshelve/internal/sources"
)

// pathsRoot 返回预览路径应使用的电影或剧集根目录。
func pathsRoot(category string) string {
	p := db.GetSettings().Paths.Normalize()
	if category == drives.FolderTV {
		return p.TVRoot
	}
	return p.MovieRoot
}

// PreviewFile 是分享目录中一个可供转存的媒体文件候选。
type PreviewFile struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	Path        string `json:"path"`
	Recommended bool   `json:"recommended"`
	Score       int    `json:"score"`
	Reason      string `json:"reason"`
}

// PreviewPlan 是归位后的目录结构与文件名预览（按 Jellyfin 规范 + 文件命名模板渲染）。
type PreviewPlan struct {
	MediaType string   `json:"mediaType"`
	Title     string   `json:"title"`
	Year      int      `json:"year"`
	Season    int      `json:"season,omitempty"`
	Episode   int      `json:"episode,omitempty"`
	Dirs      []string `json:"dirs"`
	FileName  string   `json:"fileName"`
	FullPath  string   `json:"fullPath"`
	TmdbOK    bool     `json:"tmdbOK"`
	Note      string   `json:"note,omitempty"`
}

// JobPreview 是转存前的选择/确认信息：
// 电影列出候选供用户择一，剧集按季分组并可单选季或一次性全选。
type JobPreview struct {
	ResourceID         int64         `json:"resourceId"`
	MediaType          string        `json:"mediaType"`
	SuggestedMediaType string        `json:"suggestedMediaType"`
	DriveType          string        `json:"driveType"`
	Title              string        `json:"title"`
	NeedChoice         bool          `json:"needChoice"`
	NeedConfirm        bool          `json:"needConfirm"`
	Files              []PreviewFile `json:"files"`
	RecommendedID      string        `json:"recommendedId"`
	Seasons            []SeasonGroup `json:"seasons,omitempty"`
	Plan               *PreviewPlan  `json:"plan,omitempty"`
	Warning            string        `json:"warning,omitempty"`
	ManualTitle        string        `json:"manualTitle,omitempty"`
	TmdbID             int           `json:"tmdbId,omitempty"`
}

// noVideoDiagnostic 对无视频文件的分享给出具体诊断，避免用户误以为链接解析失败。
func noVideoDiagnostic(files []drives.ShareFile) string {
	extCount := map[string]int{}
	audio, image, other := 0, 0, 0
	for _, f := range files {
		if f.IsDir {
			continue
		}
		ext := strings.ToLower(filepath.Ext(f.Name))
		if ext == "" {
			continue
		}
		extCount[ext]++
		switch {
		case audioExts[ext]:
			audio++
		case imageExts[ext]:
			image++
		default:
			other++
		}
	}
	topExt, topN := "", 0
	for ext, n := range extCount {
		if n > topN || (n == topN && ext < topExt) {
			topExt, topN = ext, n
		}
	}
	parts := []string{}
	if audio > 0 {
		parts = append(parts, fmt.Sprintf("%d 个音频文件", audio))
	}
	if image > 0 {
		parts = append(parts, fmt.Sprintf("%d 个图片文件", image))
	}
	if other > 0 {
		parts = append(parts, fmt.Sprintf("%d 个其它文件", other))
	}
	if len(parts) == 0 {
		return "分享中没有可转存的视频或媒体文件"
	}
	suffix := ""
	if topExt != "" {
		suffix = fmt.Sprintf("（主要为 %s，共 %d 个）", topExt, topN)
	}
	return fmt.Sprintf("分享中只有 %s%s，没有可转存的影视视频文件；本系统仅支持电影/剧集视频转存", strings.Join(parts, "、"), suffix)
}

var audioExts = map[string]bool{
	".mp3": true, ".m4a": true, ".flac": true, ".wav": true, ".aac": true,
	".ogg": true, ".opus": true, ".wma": true, ".ape": true, ".alac": true,
}

var imageExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".gif": true,
	".bmp": true, ".heic": true, ".tif": true, ".tiff": true,
}

// PreviewJob 解析分享目录并构造转存前的选择/确认信息；不产生任何转存或网盘写入。
// selection 可为空；传入时按用户选择的媒体类型重新计算候选、季分组与归位预览。
func PreviewJob(resourceID, accountID int64, selection ...*TransferSelection) (*JobPreview, error) {
	res, err := sources.GetResource(resourceID)
	if err != nil {
		return nil, err
	}
	var sel TransferSelection
	if len(selection) > 0 && selection[0] != nil {
		sel = *selection[0]
	}
	suggested := string(res.MediaType)
	if validMediaType(sel.MediaType) {
		res.MediaType = models.MediaType(sel.MediaType)
	} else {
		sel.MediaType = suggested
	}
	driveType := drives.DriveType(res.DriveType)
	adapter, ok := drives.GetAdapter(driveType)
	if !ok {
		return nil, fmt.Errorf("不支持的网盘类型: %s", res.DriveType)
	}
	account, err := resolvePreviewAccount(driveType, accountID)
	if err != nil {
		return nil, err
	}
	share := drives.ParseShareFromURL(driveType, res.ShareURL, res.ShareCode, res.Passcode)
	info, err := adapter.GetShareInfo(share, account.Credentials)
	if err != nil {
		return nil, fmt.Errorf("解析分享链接失败（资源可能已失效）: %w", err)
	}
	if res.Stoken != "" {
		info.Stoken = res.Stoken
	}
	if len(info.Files) == 0 {
		return nil, fmt.Errorf("分享中没有可转存的文件")
	}

	candidates := candidateVideoFiles(info.Files)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("%s", noVideoDiagnostic(info.Files))
	}
	best := pickBestMediaFile(info.Files, res.MediaType, res.Year)
	files := make([]PreviewFile, 0, min(len(candidates), 100))
	for _, f := range candidates {
		if len(files) >= 100 {
			break
		}
		files = append(files, previewScore(f, res.MediaType, res.Year, best.ID != "" && f.ID == best.ID))
	}

	out := &JobPreview{
		ResourceID:         res.ID,
		MediaType:          string(res.MediaType),
		SuggestedMediaType: suggested,
		DriveType:          string(driveType),
		Title:              res.Title,
		NeedChoice:         res.MediaType != models.TV && len(files) > 1,
		NeedConfirm:        res.MediaType == models.TV,
		Files:              files,
		RecommendedID:      best.ID,
		ManualTitle:        sel.ManualTitle,
		TmdbID:             sel.TmdbID,
	}

	chosenName := best.Name
	if chosenName == "" && len(files) > 0 {
		chosenName = files[0].Name
	}
	seasonNum := 1
	if res.MediaType == models.TV {
		out.Seasons = groupTVSeasons(info.Files, &res)
		if len(out.Seasons) > 0 {
			seasonNum = out.Seasons[0].Season
			// 若预览状态下用户已勾选了季，以第一个勾选项作为示例目录
			if sel.AllSeasons {
				seasonNum = out.Seasons[0].Season
			} else if len(sel.Seasons) > 0 {
				for _, g := range out.Seasons {
					if containsInt(sel.Seasons, g.Season) {
						seasonNum = g.Season
						break
					}
				}
			}
			if len(out.Seasons) > 1 {
				out.NeedConfirm = true
			}
		}
	}
	ext := strings.ToLower(filepath.Ext(chosenName))
	if ext == "" {
		ext = ".mkv"
	}
	in := buildOrganizeInput(&res, chosenName, ext, &sel)
	if res.MediaType == models.TV && seasonNum > 0 {
		in.Season = seasonNum
		if in.TmdbOK {
			if s := metadataSeasonName(in.TmdbID, seasonNum); s != "" {
				in.SeasonName = s
			}
		}
		dirs, fileName, _ := metadata.BuildRemotePath(in)
		category := drives.FolderTV
		out.Plan = &PreviewPlan{
			MediaType: string(res.MediaType), Title: in.Title, Year: in.Year,
			Season: seasonNum, Dirs: dirs, FileName: fileName, TmdbOK: in.TmdbOK,
			FullPath: strings.Trim(pathsRoot(category), "/") + "/" + strings.Join(append(append([]string{}, dirs...), fileName), "/"),
		}
	} else {
		dirs, fileName, err := metadata.BuildRemotePath(in)
		if err != nil {
			return nil, fmt.Errorf("渲染归位路径失败: %w", err)
		}
		category := categoryForMedia(res.MediaType)
		out.Plan = &PreviewPlan{
			MediaType: string(res.MediaType), Title: in.Title, Year: in.Year,
			Season: in.Season, Episode: in.Episode,
			Dirs: dirs, FileName: fileName, TmdbOK: in.TmdbOK,
			FullPath: strings.Trim(pathsRoot(category), "/") + "/" + strings.Join(append(append([]string{}, dirs...), fileName), "/"),
		}
	}
	if res.MediaType == models.TV {
		// 季目录统一使用 TMDB 清洗后的标题/年份，避免频道描述文本污染目录预览
		for i := range out.Seasons {
			g := &out.Seasons[i]
			g.Dirs, g.FullPath = buildSeasonPreviewPath(out.Plan.Title, out.Plan.Year, g.Season)
		}
	}
	if !out.Plan.TmdbOK {
		out.NeedConfirm = true
		out.Plan.Note = "未从 TMDB 获取权威元数据：请在下方手动输入标题并选择确认，确认后再转存；否则文件将暂存 PanShelve/temp"
	} else if res.MediaType == models.TV {
		totalSlots := 0
		for _, g := range out.Seasons {
			totalSlots += g.SlotCount
		}
		out.Plan.Note = fmt.Sprintf("共识别 %d 季 · %d 个待转存文件；按季选择后可一次性转存所有季，目录遵循 Jellyfin 规范", len(out.Seasons), totalSlots)
	}
	return out, nil
}

func metadataSeasonName(tmdbID, season int) string {
	if s := metadata.GetTmdbSeason(tmdbID, season); s != nil {
		return s.Name
	}
	return ""
}

func categoryForMedia(t models.MediaType) string {
	switch t {
	case models.TV:
		return drives.FolderTV
	default:
		return drives.FolderMovie
	}
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func seasonNameSuffix(name string) string {
	if name == "" {
		return ""
	}
	return "（" + name + "）"
}

func resolvePreviewAccount(driveType drives.DriveType, accountID int64) (*drives.Account, error) {
	if accountID > 0 {
		if a, err := drives.GetAccount(accountID, true); err == nil && a.Type == driveType {
			return &a, nil
		}
	}
	if a, err := drives.FindAccountByType(driveType); err == nil && a != nil {
		return a, nil
	}
	return nil, fmt.Errorf("未配置 %s 账号，请先在「网盘授权」中添加并登录", drives.Label(driveType))
}

// chosenFileFromPayload 读取用户在预览弹窗中选定的分享文件（若提供）。
func chosenFileFromPayload(payload map[string]any) drives.ShareFile {
	raw, ok := payload["chosenFile"]
	if !ok || raw == nil {
		return drives.ShareFile{}
	}
	var f drives.ShareFile
	b, err := json.Marshal(raw)
	if err != nil {
		return f
	}
	_ = json.Unmarshal(b, &f)
	return f
}
