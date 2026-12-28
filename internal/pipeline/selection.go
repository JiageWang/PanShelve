package pipeline

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/matching"
	"panshelve/internal/metadata"
	"panshelve/internal/models"
	"panshelve/internal/sources"
)

// maxTransferFiles 是单个转存任务允许的最大文件数，防止整季合集把队列与网盘打满。
const maxTransferFiles = 80

// TransferSelection 描述用户在转存前做出的选择：媒体类型 + 剧集季/文件范围。
type TransferSelection struct {
	MediaType       string   `json:"mediaType"`
	AllSeasons      bool     `json:"allSeasons"`
	Seasons         []int    `json:"seasons"`
	SelectedFileIDs []string `json:"selectedFileIDs"`
	ChosenFileID    string   `json:"chosenFileID"`
	ManualTitle     string   `json:"manualTitle,omitempty"` // 用户手动指定的标题/检索词
	TmdbID          int      `json:"tmdbId,omitempty"`      // 用户从候选中确认的 TMDB 作品 ID
}

// SeasonSlot 是某一季内待转存的一个集/文件槽位（自动在同集多版本中择优一个）。
type SeasonSlot struct {
	Episode    int           `json:"episode,omitempty"`
	Label      string        `json:"label"`
	Best       PreviewFile   `json:"best"`
	Candidates []PreviewFile `json:"candidates,omitempty"`
}

// SeasonGroup 是剧集按季分组后的展示与选择单元。
type SeasonGroup struct {
	Season         int          `json:"season"`
	Label          string       `json:"label"`
	Dirs           []string     `json:"dirs"`
	FullPath       string       `json:"fullPath"`
	Slots          []SeasonSlot `json:"slots"`
	SlotCount      int          `json:"slotCount"`
	TotalSize      int64        `json:"totalSize"`
	CandidateCount int          `json:"candidateCount"`
}

var (
	reSeasonWord = regexp.MustCompile(`(?i)\bseason[\s._-]*(\d{1,2})\b`)
	reSeasonCn   = regexp.MustCompile(`(?:第\s*(\d{1,2})\s*季|(\d{1,2})\s*季)`)
	reSeasonTag  = regexp.MustCompile(`(?i)(?:^|[\s._/-])S(\d{1,2})(?:E\d{1,3}|[\s._/-]|$)`)
	reSeasonEpi  = regexp.MustCompile(`(?i)\bS(\d{1,2})\s*E(\d{1,3})\b`)
	reEpisodeTag = regexp.MustCompile(`(?i)(?:^|[\s._-])E(\d{1,3})(?:[\s._-]|$)`)
	reEpisodeCn  = regexp.MustCompile(`第\s*(\d{1,3})\s*集`)
)

func atoiSafe(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// detectSeasonEpisode 从文件名与其分享内路径推断季号与集号。
// 路径用于识别「Season 01 / 第1季 / S01」目录，文件名用于识别 S01E02、第2季第3集等标记。
func detectSeasonEpisode(name, path string) (int, int) {
	full := strings.TrimSpace(name + " " + path)
	season, episode := 0, 0
	if m := reSeasonEpi.FindStringSubmatch(name); len(m) >= 3 {
		season, episode = atoiSafe(m[1]), atoiSafe(m[2])
	}
	if season == 0 {
		// 优先按目录名识别季（打包资源常把季号只写在文件夹上）
		for _, seg := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
			if m := reSeasonWord.FindStringSubmatch(seg); len(m) >= 2 {
				season = atoiSafe(m[1])
				break
			}
			if m := reSeasonCn.FindStringSubmatch(seg); len(m) >= 2 {
				season = atoiSafe(firstNonEmpty(m[1], m[2]))
				break
			}
			if m := reSeasonTag.FindStringSubmatch(seg); len(m) >= 2 {
				season = atoiSafe(m[1])
				break
			}
		}
	}
	if season == 0 {
		if m := reSeasonCn.FindStringSubmatch(full); len(m) >= 2 {
			season = atoiSafe(firstNonEmpty(m[1], m[2]))
		}
	}
	if season == 0 {
		if m := reSeasonTag.FindStringSubmatch(name); len(m) >= 2 {
			season = atoiSafe(m[1])
		}
	}
	if episode == 0 {
		if m := reEpisodeCn.FindStringSubmatch(name); len(m) >= 2 {
			episode = atoiSafe(m[1])
		}
	}
	if episode == 0 {
		if m := reEpisodeTag.FindStringSubmatch(name); len(m) >= 2 {
			episode = atoiSafe(m[1])
		}
	}
	if season < 0 {
		season = 0
	}
	if episode < 0 {
		episode = 0
	}
	return season, episode
}

// previewScore 与转存择优共用同一套评分口径。
func previewScore(f drives.ShareFile, mediaType models.MediaType, year int, best bool) PreviewFile {
	sr := matching.ScoreResource(f.Name, "", mediaType, year)
	score := sr.Score
	if !isSampleName(f.Name) && f.Size > 0 {
		gb := float64(f.Size) / (1024 * 1024 * 1024)
		switch {
		case gb >= 20:
			score += 8
		case gb >= 8:
			score += 5
		case gb >= 2:
			score += 2
		}
	}
	if score > 100 {
		score = 100
	}
	reason := ""
	if best {
		reason = "综合画质与体积最优"
	} else if isSampleName(f.Name) {
		reason = "疑似样例/预告，不建议转存"
	}
	return PreviewFile{
		ID: f.ID, Name: f.Name, Size: f.Size, Path: f.Path,
		Recommended: best, Score: score, Reason: reason,
	}
}

func betterCandidate(a, b PreviewFile) bool {
	if a.Recommended != b.Recommended {
		return a.Recommended
	}
	if isSampleName(a.Name) != isSampleName(b.Name) {
		return !isSampleName(a.Name)
	}
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	return a.Size > b.Size
}

// candidateVideoFiles 提取分享目录中的视频文件（无视频时退回媒体/压缩包文件）。
func candidateVideoFiles(files []drives.ShareFile) []drives.ShareFile {
	out := []drives.ShareFile{}
	for _, f := range files {
		if f.IsDir || f.Size <= 0 {
			continue
		}
		if videoExts[strings.ToLower(filepath.Ext(f.Name))] {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		for _, f := range files {
			if !f.IsDir && mediaExts[strings.ToLower(filepath.Ext(f.Name))] {
				out = append(out, f)
			}
		}
	}
	return out
}

// groupTVSeasons 将网盘分享中的视频按季与集分组，为每一集槽位择优一个版本。
// 兼容：多季文件夹、SxxExx 平铺、无集号季包、中文「第N季」命名；无法识别季号时归入第 1 季。
func groupTVSeasons(files []drives.ShareFile, res *sources.Resource) []SeasonGroup {
	candidates := candidateVideoFiles(files)
	if len(candidates) == 0 {
		return nil
	}
	// 存在正片时剔除样例/预告，避免把 sample.mkv 当成一集转存
	clean := make([]drives.ShareFile, 0, len(candidates))
	for _, f := range candidates {
		if !isSampleName(f.Name) {
			clean = append(clean, f)
		}
	}
	if len(clean) > 0 {
		candidates = clean
	}
	bestID := pickBestMediaFile(candidates, models.TV, res.Year).ID

	type slotKey struct {
		season  int
		episode int
		fileID  string
	}
	slots := map[slotKey][]PreviewFile{}
	seasonCandidateCount := map[int]int{}
	hasEpisode := false
	for _, f := range candidates {
		season, episode := detectSeasonEpisode(f.Name, f.Path)
		if season <= 0 {
			season = 1
		}
		if episode > 0 {
			hasEpisode = true
		}
		seasonCandidateCount[season]++
		pf := previewScore(f, models.TV, res.Year, f.ID == bestID)
		key := slotKey{season: season, episode: episode}
		if !hasEpisode || episode == 0 {
			// 无集号时每个文件独立成一个槽位，避免误把不同版本/季包互相覆盖
			key.episode = 0
			key.fileID = f.ID
		}
		slots[key] = append(slots[key], pf)
	}
	// 二次归一：若整体存在集号，则带集号的按 (季,集) 去重，无集号的独立成槽
	if hasEpisode {
		grouped := map[slotKey][]PreviewFile{}
		for k, list := range slots {
			if k.episode > 0 {
				k.fileID = ""
			}
			grouped[k] = append(grouped[k], list...)
		}
		slots = grouped
	}

	bySeason := map[int][]SeasonSlot{}
	for k, list := range slots {
		best := list[0]
		cands := append([]PreviewFile{}, list...)
		sort.SliceStable(cands, func(i, j int) bool { return betterCandidate(cands[i], cands[j]) })
		best = cands[0]
		best.Recommended = true
		for i := range cands {
			cands[i].Recommended = cands[i].ID == best.ID
		}
		label := best.Name
		if k.episode > 0 {
			label = fmt.Sprintf("S%02dE%02d", k.season, k.episode)
		}
		bySeason[k.season] = append(bySeason[k.season], SeasonSlot{
			Episode: k.episode, Label: label, Best: best, Candidates: cands,
		})
	}
	seasons := make([]int, 0, len(bySeason))
	for s := range bySeason {
		seasons = append(seasons, s)
	}
	sort.Ints(seasons)
	out := make([]SeasonGroup, 0, len(seasons))
	for _, s := range seasons {
		list := bySeason[s]
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].Episode != list[j].Episode {
				if list[i].Episode == 0 {
					return false
				}
				if list[j].Episode == 0 {
					return true
				}
				return list[i].Episode < list[j].Episode
			}
			return list[i].Best.Name < list[j].Best.Name
		})
		var size int64
		for _, slot := range list {
			size += slot.Best.Size
		}
		group := SeasonGroup{
			Season: s, Label: fmt.Sprintf("第 %d 季（Season %02d）", s, s),
			Slots: list, SlotCount: len(list), TotalSize: size,
			CandidateCount: seasonCandidateCount[s],
		}
		group.Dirs, group.FullPath = buildSeasonPreviewPath(res.Title, res.Year, s)
		out = append(out, group)
	}
	return out
}

// buildSeasonPreviewPath 用 TMDB 清洗后的标题与年份渲染季目录预览。
func buildSeasonPreviewPath(title string, year, season int) ([]string, string) {
	in := metadata.OrganizeInput{
		MediaType: models.TV, Title: title, Year: year, Season: season, Episode: 1,
		Extension: ".mkv",
	}
	dirs, fileName, err := metadata.BuildRemotePath(in)
	if err != nil {
		dirs = metadata.JellyfinFolderDirs(in)
		fileName = fmt.Sprintf("S%02dE01.mkv", season)
	}
	full := strings.Trim(db.GetSettings().Paths.TVRoot, "/") + "/" + strings.Join(append(append([]string{}, dirs...), fileName), "/")
	return dirs, full
}

func selectionFromPayload(payload map[string]any, fallback models.MediaType) TransferSelection {
	var sel TransferSelection
	sel.MediaType = payloadStr(payload, "mediaType")
	if !validMediaType(sel.MediaType) {
		sel.MediaType = string(fallback)
	}
	sel.AllSeasons = boolFromAny(payload["allSeasons"])
	sel.Seasons = intsFromAny(payload["seasons"])
	sel.SelectedFileIDs = stringsFromAny(payload["selectedFileIDs"])
	sel.ChosenFileID = payloadStr(payload, "chosenFileID")
	if sel.ChosenFileID == "" {
		if cf := chosenFileFromPayload(payload); cf.ID != "" {
			sel.ChosenFileID = cf.ID
		}
	}
	sel.ManualTitle = strings.TrimSpace(payloadStr(payload, "manualTitle"))
	sel.TmdbID = intFromAny(payload["tmdbId"])
	return sel
}

func validMediaType(s string) bool {
	switch models.MediaType(s) {
	case models.Movie, models.TV:
		return true
	default:
		return false
	}
}

func boolFromAny(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return strings.EqualFold(x, "true") || x == "1"
	case float64:
		return x != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	default:
		return false
	}
}

func intFromAny(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case string:
		return atoiSafe(strings.TrimSpace(n))
	default:
		return 0
	}
}

func intsFromAny(v any) []int {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]int, 0, len(arr))
	for _, x := range arr {
		switch n := x.(type) {
		case float64:
			out = append(out, int(n))
		case int:
			out = append(out, n)
		case int64:
			out = append(out, int(n))
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
				out = append(out, n)
			}
		}
	}
	return out
}

func stringsFromAny(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		if s := strings.TrimSpace(fmt.Sprint(x)); s != "" && s != "<nil>" {
			out = append(out, s)
		}
	}
	return out
}

// selectTransferFiles 根据转存前选择从分享文件清单中解析出真正需要转存的文件。
// 统一用于预览与执行，保证用户勾选与实际落地逐条一致。
func selectTransferFiles(info *drives.ShareInfo, res *sources.Resource, sel TransferSelection) []drives.ShareFile {
	candidates := candidateVideoFiles(info.Files)
	if len(candidates) == 0 {
		return nil
	}
	byID := map[string]drives.ShareFile{}
	for _, f := range candidates {
		byID[f.ID] = f
	}
	pickByID := func(ids []string) []drives.ShareFile {
		out := []drives.ShareFile{}
		seen := map[string]bool{}
		for _, id := range ids {
			if f, ok := byID[id]; ok && !seen[id] {
				seen[id] = true
				out = append(out, f)
			}
		}
		return out
	}

	switch models.MediaType(sel.MediaType) {
	case models.TV:
		groups := groupTVSeasons(info.Files, res)
		want := map[int]bool{}
		if sel.AllSeasons {
			for _, g := range groups {
				want[g.Season] = true
			}
		} else if len(sel.Seasons) > 0 {
			for _, s := range sel.Seasons {
				want[s] = true
			}
		} else if len(sel.SelectedFileIDs) == 0 && sel.ChosenFileID == "" {
			// 未显式选择时默认转存第 1 季（保持向后兼容）
			if len(groups) > 0 {
				want[groups[0].Season] = true
			}
		}
		explicit := map[string]bool{}
		for _, id := range sel.SelectedFileIDs {
			explicit[id] = true
		}
		if sel.ChosenFileID != "" {
			explicit[sel.ChosenFileID] = true
		}
		out := []drives.ShareFile{}
		seen := map[string]bool{}
		for _, g := range groups {
			if len(want) > 0 && !want[g.Season] {
				continue
			}
			for _, slot := range g.Slots {
				if len(explicit) > 0 {
					// 用户可在季内指定具体集/版本
					found := false
					for _, c := range slot.Candidates {
						if explicit[c.ID] && !seen[c.ID] {
							seen[c.ID] = true
							out = append(out, byID[c.ID])
							found = true
							break
						}
					}
					if !found && explicit[slot.Best.ID] && !seen[slot.Best.ID] {
						seen[slot.Best.ID] = true
						out = append(out, byID[slot.Best.ID])
					}
					continue
				}
				if f, ok := byID[slot.Best.ID]; ok && !seen[f.ID] {
					seen[f.ID] = true
					out = append(out, f)
				}
			}
		}
		if len(out) == 0 && len(explicit) > 0 {
			out = pickByID(append([]string{}, sel.SelectedFileIDs...))
		}
		return capFiles(out)

	default: // movie
		if sel.ChosenFileID != "" {
			return pickByID([]string{sel.ChosenFileID})
		}
		if len(sel.SelectedFileIDs) > 0 {
			return pickByID(sel.SelectedFileIDs[:1])
		}
		best := pickBestMediaFile(info.Files, models.Movie, res.Year)
		if best.ID == "" {
			return nil
		}
		return []drives.ShareFile{best}
	}
}

func capFiles(files []drives.ShareFile) []drives.ShareFile {
	if len(files) > maxTransferFiles {
		return files[:maxTransferFiles]
	}
	return files
}
