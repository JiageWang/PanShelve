package metadata

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"panshelve/internal/db"
	"panshelve/internal/models"
)

type OrganizeInput struct {
	MediaType    models.MediaType
	Title        string
	OriginalName string
	Year         int
	TmdbID       int
	TmdbOK       bool // 标题/年份/原名是否来自 TMDB 官方元数据
	Overview     string
	PosterPath   string
	Rating       float64
	Genre        string
	Season       int
	SeasonName   string
	Episode      int
	EpisodeTitle string
	Tags         models.MediaTags
	Extension    string
}

var (
	invalidChars  = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`)
	multiDots     = regexp.MustCompile(`\.{2,}`)
	multiSpace    = regexp.MustCompile(`\s+`)
	templateVar   = regexp.MustCompile(`\{(\w+)(?::(\d+)d)?\}`)
	emptyBrackets = regexp.MustCompile(`\[\s*\]|\(\s*\)|\{\s*\}`)
	hubPathPrefix = regexp.MustCompile(`^(?i:(?:panshelve|cloudmediahub)/)?(?i:movies|tv)/`)
)

func SanitizeFilename(name string) string {
	s := invalidChars.ReplaceAllString(name, " ")
	s = multiDots.ReplaceAllString(s, ".")
	s = strings.TrimLeft(s, ".")
	s = multiSpace.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)
	if len(s) > 140 {
		s = s[:140]
	}
	if s == "" {
		return "Untitled"
	}
	return s
}

func RenderTemplate(tpl string, vars map[string]string) string {
	s := templateVar.ReplaceAllStringFunc(tpl, func(match string) string {
		parts := templateVar.FindStringSubmatch(match)
		key, pad := parts[1], parts[2]
		v := vars[key]
		if v == "" {
			return ""
		}
		if pad != "" {
			width, _ := strconv.Atoi(pad)
			if n, err := strconv.Atoi(v); err == nil {
				return fmt.Sprintf("%0*d", width, n)
			}
		}
		return v
	})
	s = strings.ReplaceAll(s, "\\", "/")
	for strings.Contains(s, "//") {
		s = strings.ReplaceAll(s, "//", "/")
	}
	return strings.Trim(s, "/")
}

// normalizeExt 归一化文件扩展名，保证以小写点号开头。
func normalizeExt(ext string) string {
	if ext == "" {
		return ".mkv"
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return strings.ToLower(ext)
}

// cleanTemplateSegment 清洗模板渲染后的单段路径，去除空括号与孤立分隔符，
// 避免 tmdbId/年份等变量为空时出现 "[]" / "()" / " - " 等噪声。
func cleanTemplateSegment(s string) string {
	s = SanitizeFilename(s)
	if s == "Untitled" {
		return ""
	}
	for {
		next := emptyBrackets.ReplaceAllString(s, "")
		next = multiSpace.ReplaceAllString(next, " ")
		next = strings.TrimSpace(next)
		if next == s {
			break
		}
		s = next
	}
	s = strings.Trim(s, " -_.,")
	s = multiSpace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// organizeVars 构造模板变量表。数值为 0 时输出空串，配合 cleanTemplateSegment 省略对应标签。
func organizeVars(in OrganizeInput) map[string]string {
	num := func(n int) string {
		if n <= 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	return map[string]string{
		"title":         in.Title,
		"originalTitle": firstNonEmpty(in.OriginalName, in.Title),
		"year":          num(in.Year),
		"tmdbId":        num(in.TmdbID),
		"season":        num(in.Season),
		"episode":       num(in.Episode),
		"episodeTitle":  in.EpisodeTitle,
		"resolution":    in.Tags.Resolution,
		"source":        in.Tags.Source,
		"codec":         in.Tags.Codec,
		"audio":         in.Tags.Audio,
		"hdr":           in.Tags.HDR,
	}
}

// JellyfinFolderDirs 按 Jellyfin 规范返回相对分类根目录（movies/tv）的目录层级。
// 目录层级固定由 TMDB 权威元数据生成，与用户配置的文件名模板解耦：
//
//	电影：{title} ({year})
//	剧集：{title} ({year})/Season {season:02d}
func JellyfinFolderDirs(in OrganizeInput) []string {
	title := SanitizeFilename(firstNonEmpty(in.Title, in.OriginalName))
	if title == "" || title == "Untitled" {
		return nil
	}
	workTitle := title
	if in.Year > 0 {
		workTitle = fmt.Sprintf("%s (%d)", title, in.Year)
	}
	switch in.MediaType {
	case models.Movie:
		return []string{workTitle}
	case models.TV:
		season := in.Season
		if season <= 0 {
			season = 1
		}
		return []string{workTitle, fmt.Sprintf("Season %02d", season)}
	default:
		return nil
	}
}

// RenderNamingTemplate 按给定模板渲染文件名（含扩展名），并按 Jellyfin 规范生成目录层级。
// 命名模板只决定文件名：即使模板中含目录段或完整路径前缀，也只取最后一段作为文件名模板，
// 目录层级始终由 JellyfinFolderDirs 依据 TMDB 元数据生成；变量为空时自动清理空标签。
func RenderNamingTemplate(mediaType models.MediaType, tpl string, in OrganizeInput) ([]string, string) {
	dirs := JellyfinFolderDirs(in)
	if strings.TrimSpace(tpl) == "" {
		def := db.DefaultNaming()
		switch mediaType {
		case models.Movie:
			tpl = def.Movie
		case models.TV:
			tpl = def.TV
		default:
			tpl = "{title} ({year})"
		}
	}
	// 允许用户粘贴完整路径（CloudMediaHub/movies/...），自动剥离冗余前缀与目录段，
	// 仅保留最后一段作为文件名模板。
	tpl = hubPathPrefix.ReplaceAllString(strings.TrimSpace(tpl), "")
	if idx := strings.LastIndex(tpl, "/"); idx >= 0 {
		tpl = tpl[idx+1:]
	}
	name := cleanTemplateSegment(RenderTemplate(tpl, organizeVars(in)))
	if name == "" {
		name = SanitizeFilename(firstNonEmpty(in.Title, in.OriginalName, "Untitled"))
	}
	return dirs, name + normalizeExt(in.Extension)
}

// BuildRemotePath 根据当前用户配置的文件名模板与 Jellyfin 目录规则渲染网盘内目标路径。
// 返回目录层级（相对 CloudMediaHub/{movies,tv}）与文件名（含扩展名）。
func BuildRemotePath(in OrganizeInput) ([]string, string, error) {
	settings := db.GetSettings()
	var tpl string
	switch in.MediaType {
	case models.Movie:
		tpl = settings.Naming.Movie
	case models.TV:
		tpl = settings.Naming.TV
	default:
		return nil, "", fmt.Errorf("不支持的媒体类型: %s", in.MediaType)
	}
	dirs, fileName := RenderNamingTemplate(in.MediaType, tpl, in)
	return dirs, fileName, nil
}

// BuildRemoteFileName 生成用于网盘内重命名的标准资源文件名（不含目录），
// 包含 TMDB 名称、年份、分辨率、片源、编码、季集等信息，确保媒体库与刮削器可识别。
func BuildRemoteFileName(in OrganizeInput) string {
	title := SanitizeFilename(firstNonEmpty(in.Title, in.OriginalName))
	base := title
	if in.Year > 0 {
		base = fmt.Sprintf("%s (%d)", title, in.Year)
	}
	tags := []string{}
	for _, t := range []string{in.Tags.Resolution, in.Tags.Source, in.Tags.Codec, in.Tags.Audio, in.Tags.HDR} {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if s := SanitizeFilename(t); s != "" && s != "Untitled" {
			tags = append(tags, s)
		}
	}
	switch in.MediaType {
	case models.TV:
		season := in.Season
		if season <= 0 {
			season = 1
		}
		ep := fmt.Sprintf("S%02d", season)
		if in.Episode > 0 {
			ep += fmt.Sprintf("E%02d", in.Episode)
		}
		base += " - " + ep
		if len(tags) > 0 {
			base += " [" + strings.Join(tags, "][") + "]"
		}
	default:
		if len(tags) > 0 {
			base += " [" + strings.Join(tags, "][") + "]"
		}
	}
	ext := in.Extension
	if ext == "" {
		ext = ".mkv"
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return SanitizeFilename(base) + strings.ToLower(ext)
}

// BuildRemoteFolderNames 返回网盘内相对分类根目录（movies/tv）的作品目录层级，
// 与 RenderNamingTemplate / BuildRemotePath 共用同一套 Jellyfin 目录规则。
func BuildRemoteFolderNames(in OrganizeInput) []string {
	return JellyfinFolderDirs(in)
}

// MoveToLibrary 将文件移动/复制到媒体库，自动处理重名
func MoveToLibrary(src, dst string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	target := uniquePath(dst)
	if err := os.Rename(src, target); err == nil {
		return target, nil
	}
	// 跨设备移动时退化为复制 + 删除
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.Create(target)
	if err != nil {
		return "", err
	}
	if _, err = io.Copy(out, in); err != nil {
		_ = out.Close()
		return "", err
	}
	if err = out.Close(); err != nil {
		return "", err
	}
	_ = os.Remove(src)
	return target, nil
}

func uniquePath(dst string) string {
	if _, err := os.Stat(dst); os.IsNotExist(err) {
		return dst
	}
	ext := filepath.Ext(dst)
	base := strings.TrimSuffix(dst, ext)
	for i := 2; i < 100; i++ {
		candidate := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
	return dst
}
