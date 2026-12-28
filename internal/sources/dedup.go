package sources

import (
	"regexp"
	"strings"

	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/matching"
)

// LinkKeyOf 计算「同一条分享链接」的唯一身份：网盘类型 + 规范化分享码（或去协议/末尾斜杠的 URL）。
// 同一条链接在不同频道/不同标题下会被旧版 FingerprintOf（含标题）算成多条记录，
// 搜索与入库统一以 LinkKey 去重；提取码不参与身份，避免同一链接不同文案重复展示。
func LinkKeyOf(driveType, shareCode, shareURL string) string {
	d := strings.ToLower(strings.TrimSpace(driveType))
	code := strings.TrimSpace(shareCode)
	if code == "" && shareURL != "" {
		if p := drives.ParseByType(drives.DriveType(d), shareURL); p != nil {
			code = strings.TrimSpace(p.ShareCode)
			if d == "" {
				d = strings.ToLower(string(p.Drive))
			}
		}
	}
	if code == "" {
		u := strings.TrimRight(strings.TrimSpace(shareURL), "/#")
		u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
		u = strings.TrimPrefix(u, "www.")
		code = "url:" + u
	}
	return d + ":" + code
}

func LinkKey(r Resource) string {
	return LinkKeyOf(r.DriveType, r.ShareCode, r.ShareURL)
}

// DedupByLink 对相同分享链接的资源去重，保留评分最高、其次体积最大、ID 最新的记录。
// 顺序保持稳定（按首次出现位置），供调用方继续排序。
func DedupByLink(items []Resource) []Resource {
	if len(items) <= 1 {
		return items
	}
	best := map[string]int{}
	order := make([]string, 0, len(items))
	for i, r := range items {
		key := LinkKey(r)
		if key == "url:" || key == ":" {
			key = "id:" + itoa(r.ID)
		}
		prev, exists := best[key]
		if !exists {
			best[key] = i
			order = append(order, key)
			continue
		}
		if betterResource(items[i], items[prev]) {
			best[key] = i
		}
	}
	out := make([]Resource, 0, len(order))
	for _, key := range order {
		out = append(out, items[best[key]])
	}
	return out
}

func betterResource(a, b Resource) bool {
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	if a.SizeBytes != b.SizeBytes {
		return a.SizeBytes > b.SizeBytes
	}
	if (a.Title != "") != (b.Title != "") {
		return a.Title != ""
	}
	return a.ID > b.ID
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		return "-" + string(b)
	}
	return string(b)
}

var tagSplitRegex = regexp.MustCompile(`[^\p{L}\p{N}.-]+`)

func normalizeTagToken(v string) string {
	switch v {
	case "4k", "uhd", "ultrahd":
		return "2160p"
	case "fhd", "fullhd":
		return "1080p"
	case "hd":
		return "720p"
	}
	return v
}

// StrictTagMatch 严格按词元匹配标签（不再用宽泛的子串包含）。
// 例如 1080p 不会命中 2160p，720p 不会命中 1080p；4K 与 2160p 视为同一规格。
func StrictTagMatch(value string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	v := strings.TrimSpace(strings.ToLower(value))
	if v == "" {
		return false
	}
	tokens := map[string]bool{}
	for _, tk := range tagSplitRegex.Split(v, -1) {
		tk = strings.Trim(strings.ToLower(tk), ".-")
		if tk != "" {
			tokens[normalizeTagToken(tk)] = true
		}
	}
	for _, a := range allowed {
		a = strings.Trim(strings.ToLower(strings.TrimSpace(a)), ".-")
		if a == "" {
			continue
		}
		a = normalizeTagToken(a)
		if tokens[a] {
			return true
		}
		// 仅对 HD/HDR 等前缀族做词元前缀匹配（HDR 命中 HDR10 / HDR10+）
		if len(a) >= 3 && (strings.HasPrefix(a, "hdr") || strings.HasPrefix(a, "dolby")) {
			for tk := range tokens {
				if strings.HasPrefix(tk, a) {
					return true
				}
			}
		}
	}
	return false
}

// MatchesSearchFilters 统一执行所有搜索筛选条件，供本地索引与流式在线结果共用，
// 确保 SSE 推送的每一条资源都严格满足当前筛选条件。
func MatchesSearchFilters(r *Resource, p SearchParams, keyword string) bool {
	if p.MediaType != "" && r.MediaType != p.MediaType {
		return false
	}
	if p.ChannelID > 0 && (r.ChannelID == nil || *r.ChannelID != p.ChannelID) {
		return false
	}
	if len(p.Drives) > 0 {
		ok := false
		for _, d := range p.Drives {
			if strings.EqualFold(strings.TrimSpace(d), strings.TrimSpace(r.DriveType)) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if p.MinSizeMB > 0 && r.SizeBytes < int64(p.MinSizeMB)*1024*1024 {
		return false
	}
	if p.MaxSizeGB > 0 && (r.SizeBytes <= 0 || r.SizeBytes > int64(p.MaxSizeGB)*1024*1024*1024) {
		return false
	}
	if !StrictTagMatch(r.Tags.Resolution, p.Resolutions) ||
		!StrictTagMatch(r.Tags.Source, p.Sources) ||
		!StrictTagMatch(r.Tags.Language, p.Languages) ||
		!StrictTagMatch(r.Tags.HDR, p.HDR) {
		return false
	}
	if keyword != "" {
		ev := matching.ScoreResource(firstNonEmpty(r.RawTitle, r.Title), keyword, "", 0)
		if ev.Rejected || ev.Score < p.MinScore {
			return false
		}
		r.Score = ev.Score
	} else if p.MinScore > 0 && r.Score < p.MinScore {
		return false
	}
	return true
}

// MigrateDedupResources 幂等清理历史库中的同链接重复记录，并为 link_key 建唯一索引。
// 保留评分最高/体积最大的那条，其余删除，避免搜索结果重复展示同一分享链接。
func MigrateDedupResources() int {
	if db.DB == nil {
		return 0
	}
	rows, err := db.DB.Query("SELECT id, title, drive_type, share_code, share_url, size_bytes, score, link_key, fingerprint FROM resources")
	if err != nil {
		return 0
	}
	type rowInfo struct {
		id      int64
		key     string
		size    int64
		score   float64
		title   string
		linkKey string
		fp      string
	}
	candidates := map[string][]rowInfo{}
	var staleFingerprints []string
	for rows.Next() {
		var ri rowInfo
		var drive, code, shareURL string
		if err := rows.Scan(&ri.id, &ri.title, &drive, &code, &shareURL, &ri.size, &ri.score, &ri.linkKey, &ri.fp); err != nil {
			continue
		}
		ri.key = LinkKeyOf(drive, code, shareURL)
		if ri.key == "url:" || ri.key == ":" {
			ri.key = "id:" + itoa(ri.id)
		}
		if ri.linkKey != ri.key && ri.fp != "" {
			staleFingerprints = append(staleFingerprints, ri.fp)
		}
		candidates[ri.key] = append(candidates[ri.key], ri)
	}
	_ = rows.Close()

	removed := 0
	for _, group := range candidates {
		keeper := group[0]
		for _, r := range group[1:] {
			if betterResource(Resource{Score: int(r.score), SizeBytes: r.size, Title: r.title, ID: r.id},
				Resource{Score: int(keeper.score), SizeBytes: keeper.size, Title: keeper.title, ID: keeper.id}) {
				keeper = r
			}
		}
		for _, r := range group {
			if r.id == keeper.id {
				if r.linkKey != keeper.key {
					_, _ = db.DB.Exec("UPDATE resources SET link_key = ? WHERE id = ?", keeper.key, r.id)
				}
				continue
			}
			if res, err := db.DB.Exec("DELETE FROM resources WHERE id = ?", r.id); err == nil {
				if n, _ := res.RowsAffected(); n > 0 {
					removed++
					if r.fp != "" {
						staleFingerprints = append(staleFingerprints, r.fp)
					}
				}
			}
		}
	}
	for _, fp := range staleFingerprints {
		_, _ = db.DB.Exec("DELETE FROM link_checks WHERE fingerprint = ?", fp)
	}
	_, _ = db.DB.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_resources_link_key_unique ON resources(link_key) WHERE link_key <> ''")
	if removed > 0 {
		core.LogInfo("Sources", "已按分享链接清理重复资源", map[string]any{"removed": removed})
	}
	return removed
}
