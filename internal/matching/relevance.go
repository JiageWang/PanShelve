package matching

import (
	"regexp"
	"strings"
	"unicode"
)

var (
	// 频道文案常在标题后附剧情简介、下载说明、标签与链接，相关性判断必须只看主标题，
	// 否则「改编自《魔幻时刻》」会让《这个杀手不太冷静》被当成搜索「魔幻时刻」的命中结果。
	descMarkers = regexp.MustCompile(`(?i)(?:描述|简介|剧情|链接|下载|备注|说明|标签|关键词|字幕组|发布时间|资源简介|资源说明|改编自|翻拍自|原作|◎|丨|｜|\||\n|https?://)`)
	fieldTitle  = regexp.MustCompile(`(?i)(?:资源名称|名称|片名|标题)[ 　]*[:：][ 　]*`)
	btTitle     = regexp.MustCompile(`(?i)◎[ 　]*片[ 　]*名[ 　#：:]*(.+)`)
	bookTitle   = regexp.MustCompile(`《([^》]{2,60})》`)
	coreClean   = regexp.MustCompile(`[\s\p{P}\p{S}]+`)
	yearToken   = regexp.MustCompile(`(?:\b(?:19|20)\d{2}\b|(?:19|20)\d{2}年)`)
	hashTag     = regexp.MustCompile(`#\S+`)
	aliasSuffix = regexp.MustCompile(`[a-zぁ-んァ-ヶ가-힣]{3,}|[0-9]{3,}`)
)

// PrimaryTitle 从频道文案或原始标题中提取作品主标题，剔除描述/简介/标签/链接等噪声。
// 关键约束：只在主标题开头接受《》书名号（如《沙丘2》2160p），绝不从描述文本中
// 抽取「改编自《魔幻时刻》」这类书名号当作片名。
func PrimaryTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// BT 发布页优先取「◎片名」字段，并在下一个 ◎/栏目分隔符处截断
	if m := btTitle.FindStringSubmatch(raw); len(m) >= 2 {
		s = strings.TrimSpace(m[1])
		if loc := descMarkers.FindStringIndex(s); loc != nil && loc[0] > 0 {
			s = s[:loc[0]]
		}
		s = strings.TrimLeft(s, "# ")
	} else {
		// 先按描述/换行/栏目分隔符截断（含「描述：」「【描述】」「丨」「标签：」等）
		if loc := descMarkers.FindStringIndex(s); loc != nil && loc[0] > 0 {
			s = s[:loc[0]]
		}
		// 显式「名称：/片名：/标题：/资源名称：」字段优先
		if m := fieldTitle.FindStringIndex(s); m != nil {
			s = strings.TrimSpace(s[m[1]:])
			if loc := descMarkers.FindStringIndex(s); loc != nil && loc[0] > 0 {
				s = s[:loc[0]]
			}
		}
	}
	// 仅当《》前是短标签/标点（如「【电影】《沙丘2》」）时视为书名号片名；
	// 若《》前有较长正文，说明是简介中提到的别名/原著，截掉从《》开始的后半段。
	if m := bookTitle.FindStringIndex(s); m != nil {
		prefix := bracketRegex.ReplaceAllString(s[:m[0]], "")
		prefix = techTagsRegex.ReplaceAllString(prefix, " ")
		prefix = edgeRegex.ReplaceAllString(strings.TrimSpace(prefix), "")
		if len([]rune(prefix)) <= 8 {
			s = bookTitle.FindStringSubmatch(s[m[0]:])[1]
		} else {
			s = s[:m[0]]
		}
	}
	s = urlCleanRegex.ReplaceAllString(s, " ")
	s = passCleanRegex.ReplaceAllString(s, " ")
	s = bracketRegex.ReplaceAllString(s, " ")
	s = techTagsRegex.ReplaceAllString(s, " ")
	s = hashTag.ReplaceAllString(s, " ")
	s = noiseRegex.ReplaceAllString(s, " ")
	s = spaceRegex.ReplaceAllString(s, " ")
	s = edgeRegex.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) > 60 {
		s = strings.TrimSpace(string(runes[:60]))
	}
	return s
}

// normalizeTitleCore 归一化主标题用于相关性比较：忽略空格、标点、技术标签与年份。
func normalizeTitleCore(s string) string {
	s = ParseMediaTitle(s).CleanTitle
	s = yearToken.ReplaceAllString(s, "")
	s = coreClean.ReplaceAllString(s, "")
	return strings.ToLower(s)
}

func bigrams(s string) map[string]int {
	runes := []rune(s)
	out := map[string]int{}
	if len(runes) < 2 {
		return out
	}
	for i := 0; i < len(runes)-1; i++ {
		out[string(runes[i:i+2])]++
	}
	return out
}

func diceSimilarity(a, b string) float64 {
	ga, gb := bigrams(a), bigrams(b)
	if len(ga) == 0 || len(gb) == 0 {
		return 0
	}
	inter := 0
	for k, va := range ga {
		if vb, ok := gb[k]; ok {
			if va < vb {
				inter += va
			} else {
				inter += vb
			}
		}
	}
	total := 0
	for _, v := range ga {
		total += v
	}
	for _, v := range gb {
		total += v
	}
	if total == 0 {
		return 0
	}
	return 2 * float64(inter) / float64(total)
}

func containsHanOrLetter(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// TitleRelevance 计算搜索词与资源主标题的相关性（0~1）。
// 仅当关键词出现在资源主标题中（或高度相似）时才会得到高分；
// 只在剧情简介、别名说明中出现的关键词不会被误判为命中。
// 主标题为空或搜索词为空时返回 0，绝不默认放行。
func TitleRelevance(query, rawTitle string) float64 {
	q := normalizeTitleCore(PrimaryTitle(query))
	t := normalizeTitleCore(PrimaryTitle(rawTitle))
	if q == "" || t == "" {
		return 0
	}
	if q == t {
		return 1
	}
	qr, tr := []rune(q), []rune(t)
	if len(qr) >= 2 && strings.Contains(t, q) {
		ratio := float64(len(qr)) / float64(len(tr))
		if strings.HasPrefix(t, q) {
			// 搜索词是主标题开头：额外部分常为外文原名/别名/季集（如「沙丘2 Dune 2」），
			// 视为同一作品，不应仅因标题更长而大幅扣分。
			if aliasSuffix.MatchString(t[len(q):]) {
				return 0.96
			}
			return 0.88 + 0.10*ratio
		}
		// 搜索词出现在主标题中部：占比足够高才算相关，且不给满分
		if ratio >= 0.5 {
			return 0.7 + 0.2*ratio
		}
		return ratio
	}
	if len(tr) >= 2 && strings.Contains(q, t) {
		ratio := float64(len(tr)) / float64(len(qr))
		if ratio >= 0.6 {
			return 0.75 + 0.25*ratio
		}
	}
	if !containsHanOrLetter(q) {
		return 0
	}
	sim := diceSimilarity(q, t)
	if sim >= 0.7 {
		return sim
	}
	// 不采用「字符散落重合」判定：例如「魔幻时刻」四个字分散在无关长标题中也应判为不相关。
	return 0
}
