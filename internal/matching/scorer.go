package matching

import (
	"regexp"
	"strconv"
	"strings"

	"panshelve/internal/models"
)

type labeledPattern struct {
	name string
	re   *regexp.Regexp
}

var (
	resolutions = []labeledPattern{
		{"2160p", regexp.MustCompile(`(?i)\b(2160p|4k|uhd)\b`)},
		{"1080p", regexp.MustCompile(`(?i)\b1080p\b`)},
		{"720p", regexp.MustCompile(`(?i)\b720p\b`)},
		{"480p", regexp.MustCompile(`(?i)\b480p\b`)},
	}
	sourcesList = []labeledPattern{
		{"REMUX", regexp.MustCompile(`(?i)\bremux\b`)},
		{"BluRay", regexp.MustCompile(`(?i)\b(bluray|blu-ray|bd25|bd50|bd66|bd100)\b`)},
		{"WEB-DL", regexp.MustCompile(`(?i)\b(web-dl|webdl|webrip|web)\b`)},
		{"HDTV", regexp.MustCompile(`(?i)\bhdtv\b`)},
		{"DVDRip", regexp.MustCompile(`(?i)\b(dvdrip|dvd)\b`)},
	}
	codecs = []labeledPattern{
		{"AV1", regexp.MustCompile(`(?i)\bav1\b`)},
		{"H.265", regexp.MustCompile(`(?i)\b(h\.?265|hevc|x265)\b`)},
		{"H.264", regexp.MustCompile(`(?i)\b(h\.?264|avc|x264)\b`)},
	}
	audios = []labeledPattern{
		{"Dolby Atmos", regexp.MustCompile(`(?i)\batmos\b`)},
		{"DTS-HD MA", regexp.MustCompile(`(?i)\b(dts-hd|dts hd|dtshd)\b`)},
		{"TrueHD", regexp.MustCompile(`(?i)\btruehd\b`)},
		{"FLAC", regexp.MustCompile(`(?i)\bflac\b`)},
		{"DTS", regexp.MustCompile(`(?i)\bdts\b`)},
		{"AAC", regexp.MustCompile(`(?i)\baac\b`)},
	}
	hdrs = []labeledPattern{
		{"Dolby Vision", regexp.MustCompile(`(?i)\b(dolby\s*vision|dv)\b`)},
		{"HDR10+", regexp.MustCompile(`(?i)\bhdr10\+\b`)},
		{"HDR", regexp.MustCompile(`(?i)\bhdr\b`)},
	}
	sizeRegex     = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(GB|G|MB|M)\b`)
	seasonEpRegex = regexp.MustCompile(`(?i)\bS(\d{1,2})\s*E(\d{1,3})\b`)
	cnSeasonRegex = regexp.MustCompile(`第\s*(\d{1,2})\s*季`)
	updateEpRegex = regexp.MustCompile(`(?:更新至|全|共)\s*(\d{1,3})\s*集`)
	yearRegex     = regexp.MustCompile(`(?:19|20)\d{2}`)
	bracketRegex  = regexp.MustCompile(`[\[\(【（][^\]\)】）]*[\]\)】）]`)
	noiseRegex    = regexp.MustCompile(`(?i)[._]+`)
	// ASCII 技术标签用 \b 边界；中文标签（如「国语」「中字」）在 Go regexp 中与 \b 不匹配，单独分支处理。
	techTagsRegex  = regexp.MustCompile(`(?i)(?:\b(2160p|1080p|720p|4k|uhd|bluray|blu-ray|web-dl|webdl|webrip|remux|hdtv|x264|x265|h\.264|h\.265|hevc|av1|dts-hd(?:\s*ma)?|truehd|atmos|aac|flac|hdr10\+|hdr|dolby[\s-]vision|S\d{1,2}E\d{1,3}|DDP5\.1|DD5\.1)\b|(第\d+季|更新至\d+集|全\d+集|国语|中字|简中|繁中|双语|中英|外挂字幕|内封字幕|原盘|特效双语|特效字幕|高码率|高码|无水印))`)
	urlCleanRegex  = regexp.MustCompile(`(?i)https?://\S+`)
	passCleanRegex = regexp.MustCompile(`(?i)(?:提取码|密码|passcode|pwd)\s*[:：]?\s*\w+`)
	spaceRegex     = regexp.MustCompile(`\s{2,}`)
	edgeRegex      = regexp.MustCompile(`^[\s\-–—:：|·]+|[\s\-–—:：|·]+$`)
)

func matchFirst(raw string, list []labeledPattern) string {
	for _, p := range list {
		if p.re.MatchString(raw) {
			return p.name
		}
	}
	return ""
}

type ParsedTitle struct {
	CleanTitle string
	Year       int
	Type       models.MediaType
	Tags       models.MediaTags
}

func ParseMediaTitle(raw string) ParsedTitle {
	tags := models.MediaTags{
		Resolution: matchFirst(raw, resolutions),
		Source:     matchFirst(raw, sourcesList),
		Codec:      matchFirst(raw, codecs),
		Audio:      matchFirst(raw, audios),
		HDR:        matchFirst(raw, hdrs),
	}
	if strings.Contains(raw, "国语") || strings.Contains(raw, "中文") || strings.Contains(raw, "中字") ||
		strings.Contains(raw, "简中") || strings.Contains(raw, "繁中") || strings.Contains(raw, "双语") {
		tags.Language = "中文"
	} else if strings.Contains(raw, "英语") || strings.Contains(raw, "英文") || strings.Contains(raw, "原声") {
		tags.Language = "英文"
	}
	if m := sizeRegex.FindStringSubmatch(raw); len(m) >= 3 {
		val, _ := strconv.ParseFloat(m[1], 64)
		unit := strings.ToUpper(m[2])
		tags.SizeText = m[0]
		if unit == "MB" || unit == "M" {
			tags.ParsedSize = int64(val * 1024 * 1024)
		} else {
			tags.ParsedSize = int64(val * 1024 * 1024 * 1024)
		}
	}
	if m := seasonEpRegex.FindStringSubmatch(raw); len(m) >= 3 {
		tags.Season, _ = strconv.Atoi(m[1])
		tags.Episode, _ = strconv.Atoi(m[2])
	} else {
		if m := cnSeasonRegex.FindStringSubmatch(raw); len(m) >= 2 {
			tags.Season, _ = strconv.Atoi(m[1])
		}
		if m := updateEpRegex.FindStringSubmatch(raw); len(m) >= 2 {
			tags.Episode, _ = strconv.Atoi(m[1])
		}
		if tags.Season > 0 || strings.Contains(raw, "更新至") || strings.Contains(raw, "剧集") {
			tags.SeasonText = "S" + pad2(tags.Season)
		}
	}
	year := 0
	if m := yearRegex.FindString(raw); m != "" {
		year, _ = strconv.Atoi(m)
	}

	typ := models.Movie
	if tags.Season > 0 || tags.SeasonText != "" {
		typ = models.TV
	}

	clean := urlCleanRegex.ReplaceAllString(raw, " ")
	clean = passCleanRegex.ReplaceAllString(clean, " ")
	clean = bracketRegex.ReplaceAllString(clean, " ")
	clean = techTagsRegex.ReplaceAllString(clean, " ")
	clean = noiseRegex.ReplaceAllString(clean, " ")
	clean = spaceRegex.ReplaceAllString(clean, " ")
	clean = edgeRegex.ReplaceAllString(clean, "")
	clean = strings.TrimSpace(clean)
	if len(clean) > 220 {
		clean = clean[:220]
	}
	if clean == "" {
		clean = strings.TrimSpace(raw[:min(80, len(raw))])
	}
	return ParsedTitle{CleanTitle: clean, Year: year, Type: typ, Tags: tags}
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

type ScoreResult struct {
	Score    int
	Rejected bool
	Reason   string
	Parsed   ParsedTitle
}

// ScoreResource 以标题相关性与固定规格质量计算资源分，不应用任何用户偏好规则；
// 资源过滤只由搜索筛选条件负责。
func ScoreResource(rawTitle string, queryTitle string, queryType models.MediaType, queryYear int) ScoreResult {
	p := ParseMediaTitle(rawTitle)

	// 关键词搜索时先按「作品主标题」判定相关性，避免剧情简介里提到关键词的无关资源混入结果。
	relevance := 1.0
	if queryTitle != "" {
		relevance = TitleRelevance(queryTitle, rawTitle)
		if relevance < 0.75 {
			return ScoreResult{Rejected: true, Reason: "标题与搜索词不匹配", Parsed: p}
		}
	}

	// 规格质量分：分辨率、片源、编码、音频、HDR 与年份/类型命中，仅作为次要排序指标。
	quality := 40
	switch strings.ToLower(p.Tags.Resolution) {
	case "2160p", "4k":
		quality += 24
	case "1080p":
		quality += 18
	case "720p":
		quality += 12
	case "480p":
		quality += 6
	}
	if p.Tags.HDR != "" {
		quality += 8
	}
	switch p.Tags.Source {
	case "REMUX", "BluRay":
		quality += 14
	case "WEB-DL":
		quality += 10
	case "HDTV":
		quality += 6
	case "DVDRip":
		quality += 2
	}
	if p.Tags.Codec == "H.265" || p.Tags.Codec == "AV1" {
		quality += 5
	}
	if strings.Contains(p.Tags.Audio, "DTS-HD") || strings.Contains(p.Tags.Audio, "TrueHD") ||
		strings.Contains(p.Tags.Audio, "Atmos") || p.Tags.Audio == "FLAC" {
		quality += 6
	}
	if queryYear > 0 && p.Year == queryYear {
		quality += 10
	}
	if queryType != "" && p.Type == queryType {
		quality += 8
	}
	if quality > 100 {
		quality = 100
	}
	// 评分以「名称匹配度」为主要指标（90%），分辨率、视频格式、片源等规格次之（10%）。
	// 无关键词时（如定时扫描入库）按规格质量分给出基础分；有关键词时按相关性主导合成，
	// 避免高规格但片名只沾边的资源压过片名精确匹配的资源。
	if queryTitle == "" {
		return ScoreResult{Score: quality, Parsed: p}
	}
	score := int(0.90*100*relevance + 0.10*float64(quality) + 0.5)
	if score > 100 {
		score = 100
	}
	return ScoreResult{Score: score, Parsed: p}
}
