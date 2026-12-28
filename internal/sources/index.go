package sources

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
)

// 限制同时访问外部频道的并发数，兼顾吞吐与上游限流（如 Telegram 429/503）
const maxChannelConcurrency = 12

// 单个频道抓取超时与在线搜索整体超时，避免慢频道长期阻塞搜索请求。
// 放宽超时以适配代理/弱网环境；前端兜底超时需大于 OnlineSearchTimeout。
var (
	ChannelFetchTimeout = 20 * time.Second
	OnlineSearchTimeout = 60 * time.Second
)

var channelSlots = make(chan struct{}, maxChannelConcurrency)

func acquireChannelSlot() {
	channelSlots <- struct{}{}
	time.Sleep(30 * time.Millisecond)
}

// acquireChannelSlotCtx 与 acquireChannelSlot 相同，但等待槽位时响应上下文取消（用于随时停止搜索）。
func acquireChannelSlotCtx(ctx context.Context) error {
	select {
	case channelSlots <- struct{}{}:
		time.Sleep(30 * time.Millisecond)
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseChannelSlot() { <-channelSlots }

var urlCleanRegex = regexp.MustCompile(`(?i)https?://\S+`)

const channelCols = "id, name, type, url, enabled, last_fetch_at, cursor, error, created_at"

func scanChannel(row interface{ Scan(...any) error }) (Channel, error) {
	var c Channel
	var enabled int
	var lastFetch, cursor, errMsg sql.NullString
	err := row.Scan(&c.ID, &c.Name, &c.Type, &c.URL, &enabled, &lastFetch, &cursor, &errMsg, &c.CreatedAt)
	if err != nil {
		return c, err
	}
	c.Enabled = enabled == 1
	if lastFetch.Valid {
		c.LastFetch = &lastFetch.String
	}
	if cursor.Valid {
		c.Cursor = &cursor.String
	}
	if errMsg.Valid {
		c.Error = &errMsg.String
	}
	return c, nil
}

func ListChannels() ([]Channel, error) {
	rows, err := db.DB.Query("SELECT " + channelCols + " FROM channels ORDER BY id ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Channel{}
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func GetChannel(id int64) (Channel, error) {
	return scanChannel(db.DB.QueryRow("SELECT "+channelCols+" FROM channels WHERE id = ?", id))
}

func CreateChannel(name, rawURL string) (Channel, error) {
	name, rawURL = strings.TrimSpace(name), strings.TrimSpace(rawURL)
	if name == "" || rawURL == "" {
		return Channel{}, errors.New("频道名称与地址不能为空")
	}
	rawURL = NormalizeTelegramURL(rawURL)
	if rawURL == "" {
		return Channel{}, errors.New("仅支持 Telegram 公开频道链接（t.me/频道名）")
	}
	res, err := db.DB.Exec("INSERT INTO channels (name, type, url) VALUES (?, ?, ?)", name, Telegram, rawURL)
	if err != nil {
		return Channel{}, err
	}
	id, _ := res.LastInsertId()
	core.Bus.Publish("resource", map[string]any{"action": "channel_created", "id": id})
	return GetChannel(id)
}

func UpdateChannel(id int64, patch map[string]any) (Channel, error) {
	if _, err := GetChannel(id); err != nil {
		return Channel{}, err
	}
	fields, args := []string{}, []any{}
	if v, ok := patch["name"]; ok {
		fields = append(fields, "name = ?")
		args = append(args, v)
	}
	if v, ok := patch["url"]; ok {
		u := NormalizeTelegramURL(asString(v))
		if u == "" {
			return Channel{}, errors.New("仅支持 Telegram 公开频道链接（t.me/频道名）")
		}
		fields = append(fields, "url = ?")
		args = append(args, u)
	}
	if v, ok := patch["enabled"]; ok {
		enabled := 0
		if b, ok := v.(bool); ok && b {
			enabled = 1
		}
		fields = append(fields, "enabled = ?")
		args = append(args, enabled)
	}
	if len(fields) > 0 {
		args = append(args, id)
		_, err := db.DB.Exec("UPDATE channels SET "+strings.Join(fields, ", ")+" WHERE id = ?", args...)
		if err != nil {
			return Channel{}, err
		}
	}
	return GetChannel(id)
}

func DeleteChannel(id int64) error {
	res, err := db.DB.Exec("DELETE FROM channels WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("订阅频道不存在")
	}
	return nil
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

var titleCleanPass = regexp.MustCompile(`(?i)(?:提取码|密码|passcode|pwd)\s*[:：]?\s*[A-Za-z0-9]{4,8}`)

func ExtractTitle(text, fallback string) string {
	cleaned := urlCleanRegex.ReplaceAllString(text, " ")
	for _, line := range strings.Split(cleaned, "\n") {
		line = strings.TrimSpace(titleCleanPass.ReplaceAllString(line, " "))
		if len(line) >= 3 && !strings.HasPrefix(line, "#") {
			if len(line) > 220 {
				line = line[:220]
			}
			return line
		}
	}
	return fallback
}

func SaveResources(items []*Resource) int {
	stmt, err := db.DB.Prepare(`INSERT OR IGNORE INTO resources
		(title, raw_title, media_type, year, drive_type, share_url, share_code, passcode, stoken, size_bytes, channel_id, published_at, fingerprint, link_key, score, extra_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0
	}
	defer stmt.Close()
	inserted := 0
	for _, r := range items {
		if r == nil {
			continue
		}
		res, err := stmt.Exec(r.Title, r.RawTitle, r.MediaType, nullInt(r.Year), r.DriveType, r.ShareURL,
			r.ShareCode, nullStr(r.Passcode), nullStr(r.Stoken), r.SizeBytes, r.ChannelID, r.PublishedAt,
			r.Fingerprint, LinkKey(*r), r.Score, db.ToJSON(r.Tags))
		if err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				inserted++
			}
		}
	}
	return inserted
}

func nullInt(v int) any {
	if v == 0 {
		return nil
	}
	return v
}

func nullStr(v string) any {
	if v == "" {
		return nil
	}
	return v
}

const resourceCols = "id, title, raw_title, media_type, year, drive_type, share_url, share_code, passcode, stoken, size_bytes, channel_id, published_at, fingerprint, score, extra_json, created_at"

func scanResource(row interface{ Scan(...any) error }) (Resource, error) {
	var r Resource
	var year, size sql.NullInt64
	var passcode, stoken, published, extra sql.NullString
	err := row.Scan(&r.ID, &r.Title, &r.RawTitle, &r.MediaType, &year, &r.DriveType, &r.ShareURL,
		&r.ShareCode, &passcode, &stoken, &size, &r.ChannelID, &published, &r.Fingerprint, &r.Score, &extra, &r.CreatedAt)
	if err != nil {
		return r, err
	}
	if year.Valid {
		r.Year = int(year.Int64)
	}
	if size.Valid {
		r.SizeBytes = size.Int64
	}
	if passcode.Valid {
		r.Passcode = passcode.String
	}
	if stoken.Valid {
		r.Stoken = stoken.String
	}
	if published.Valid {
		s := published.String
		r.PublishedAt = &s
	}
	db.ParseJSON(extra.String, &r.Tags)
	return r, nil
}

func GetResource(id int64) (Resource, error) {
	return scanResource(db.DB.QueryRow("SELECT "+resourceCols+" FROM resources WHERE id = ?", id))
}

type SearchParams struct {
	Keyword     string
	MediaType   MediaType
	ChannelID   int64
	Limit       int
	Online      bool
	Drives      []string
	Resolutions []string
	Sources     []string
	Languages   []string
	HDR         []string
	MinScore    int
	MinSizeMB   int
	MaxSizeGB   int
	Sort        string // score | newest | size_desc | size_asc
}

func fetchChannel(ctx context.Context, c Channel, keyword, queryTitle string, queryType MediaType, queryYear int) ([]*Resource, string, error) {
	before := ""
	if keyword == "" && c.Cursor != nil {
		before = *c.Cursor
	}
	msgs, cursor, err := scrapeTelegramFn(ctx, c.URL, keyword, before, ChannelFetchTimeout)
	if err != nil {
		return nil, "", err
	}
	texts := make([]FeedItem, 0, len(msgs))
	for _, m := range msgs {
		texts = append(texts, FeedItem{Text: m.Text, PublishedAt: m.PublishedAt})
	}
	items := []*Resource{}
	for _, entry := range texts {
		links := ExtractCloudLinks(entry.Text)
		pass := ExtractPasscode(entry.Text)
		pub := nullStr(entry.PublishedAt)
		var pubPtr *string
		if s, ok := pub.(string); ok {
			pubPtr = &s
		}
		for _, link := range links {
			passcode := link.Passcode
			if passcode == "" {
				passcode = pass
			}
			item := BuildResource(BuildParams{
				RawTitle:  ExtractTitle(entry.Text, link.ShareCode),
				DriveType: link.Drive, ShareURL: link.URL, ShareCode: link.ShareCode, Passcode: passcode,
				ChannelID: &c.ID, Published: pubPtr,
				QueryTitle: queryTitle, QueryType: queryType, QueryYear: queryYear,
			})
			if item != nil {
				items = append(items, item)
			}
		}
	}
	// 过滤已失效的分享链接（过期/删除/提取码错误），避免搜索结果展示无法转存的资源
	rawCount := len(items)
	items = FilterDeadLinksForDisplay(ctx, items)
	logLinkFilterDropped(rawCount - len(items))
	_, _ = db.DB.Exec("UPDATE channels SET last_fetch_at = datetime('now'), cursor = ?, error = NULL WHERE id = ?",
		nullStr(cursor), c.ID)
	core.LogDebug("Sources", "频道采集完成", map[string]any{"channel": c.Name, "count": len(items), "droppedDead": rawCount - len(items)})
	return items, cursor, nil
}

func ScanAllChannels() (found, inserted int, errs []string) {
	channels, err := ListChannels()
	if err != nil {
		return 0, 0, []string{err.Error()}
	}
	for _, c := range channels {
		if !c.Enabled {
			continue
		}
		acquireChannelSlot()
		items, _, err := fetchChannel(context.Background(), c, "", "", "", 0)
		releaseChannelSlot()
		if err != nil {
			msg := c.Name + ": " + core.FriendlyNetError(err)
			errs = append(errs, msg)
			_, _ = db.DB.Exec("UPDATE channels SET error = ? WHERE id = ?", msg, c.ID)
			continue
		}
		found += len(items)
		inserted += SaveResources(items)
	}
	if len(errs) > 0 {
		core.LogWarn("Sources", fmt.Sprintf("定时扫描完成，%d 个频道失败；示例：%s", len(errs), strings.Join(errs[:min(3, len(errs))], "；")))
	}
	core.Bus.Publish("resource", map[string]any{"action": "scan_complete", "found": found, "inserted": inserted, "errors": errs})
	return
}

// SearchMeta 携带在线抓取的超时与频道统计，便于 API 向前端给出明确提示。
type SearchMeta struct {
	TimedOut          bool
	ChannelsTotal     int
	ChannelsSucceeded int
	ChannelsFailed    int
	Duration          time.Duration
	Errors            []string
}

func SearchResources(p SearchParams) ([]Resource, error) {
	items, _, err := SearchResourcesWithMeta(context.Background(), p)
	return items, err
}

func SearchResourcesWithMeta(ctx context.Context, p SearchParams) ([]Resource, SearchMeta, error) {
	start := time.Now()
	meta := SearchMeta{}
	keyword := NormalizeSearchKeyword(p.Keyword)
	if p.Online {
		searchCtx, cancel := context.WithTimeout(ctx, OnlineSearchTimeout)
		defer cancel()
		channels, err := ListChannels()
		if err != nil {
			return nil, meta, err
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		all := []*Resource{}
		failures := []string{}
		total, succeeded, failed := 0, 0, 0
		for _, c := range channels {
			if !c.Enabled || (p.ChannelID > 0 && c.ID != p.ChannelID) {
				continue
			}
			total++
			wg.Add(1)
			go func(ch Channel) {
				defer wg.Done()
				acquireChannelSlot()
				defer releaseChannelSlot()
				items, _, err := fetchChannel(searchCtx, ch, keyword, keyword, p.MediaType, 0)
				mu.Lock()
				defer mu.Unlock()
				if searchCtx.Err() != nil {
					// 整体超时或客户端取消：不再写入频道错误，避免污染频道状态
					return
				}
				if err != nil {
					msg := ch.Name + ": " + core.FriendlyNetError(err)
					_, _ = db.DB.Exec("UPDATE channels SET error = ? WHERE id = ?", msg, ch.ID)
					failed++
					if len(failures) < 3 {
						failures = append(failures, msg)
					}
					return
				}
				succeeded++
				for _, it := range items {
					if MatchesSearchFilters(it, p, keyword) {
						all = append(all, it)
					}
				}
			}(c)
		}
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-searchCtx.Done():
			if ctx.Err() == nil && errors.Is(searchCtx.Err(), context.DeadlineExceeded) {
				meta.TimedOut = true
			}
			cancel() // 立即中断仍在途的频道请求
		}
		mu.Lock()
		toSave := append([]*Resource(nil), all...)
		meta.ChannelsTotal, meta.ChannelsSucceeded, meta.ChannelsFailed = total, succeeded, failed
		meta.Errors = append([]string(nil), failures...)
		mu.Unlock()
		SaveResources(toSave)
		if meta.TimedOut {
			core.LogWarn("Sources", fmt.Sprintf("在线搜索超时（>%s），已返回部分结果：%d/%d 个频道成功",
				OnlineSearchTimeout, meta.ChannelsSucceeded, meta.ChannelsTotal))
		} else if failed > 0 {
			core.LogWarn("Sources", fmt.Sprintf("在线搜索 %d 个频道，成功 %d，失败 %d；示例：%s",
				total, succeeded, failed, strings.Join(meta.Errors, "；")))
		}
	}
	meta.Duration = time.Since(start)

	out, err := queryLocalResources(p, keyword)
	if err != nil {
		return nil, meta, err
	}
	return FilterResourcesForDisplay(ctx, out), meta, nil
}

func hasFTS5() bool {
	if db.DB == nil {
		return false
	}
	var n int
	if err := db.DB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'resources_fts'`).Scan(&n); err == nil {
		return n > 0
	}
	return false
}

// ftsMatchExpr 将关键词转为 FTS5 短语表达式；trigram 分词器仅支持不少于 3 个字符的子串检索。
func ftsMatchExpr(keyword string) string {
	return `"` + strings.ReplaceAll(keyword, `"`, `""`) + `"`
}

// queryLocalResources 按条件从本地索引查询资源，供普通搜索与流式搜索共用。
func queryLocalResources(p SearchParams, keyword string) ([]Resource, error) {
	where, args := []string{}, []any{}
	if keyword != "" {
		if hasFTS5() && utf8.RuneCountInString(keyword) >= 3 {
			where = append(where, "id IN (SELECT rowid FROM resources_fts WHERE resources_fts MATCH ?)")
			args = append(args, ftsMatchExpr(keyword))
		} else {
			like := "%" + keyword + "%"
			where = append(where, "(title LIKE ? OR raw_title LIKE ?)")
			args = append(args, like, like)
		}
	}
	if p.MediaType != "" {
		where = append(where, "media_type = ?")
		args = append(args, p.MediaType)
	}
	if p.ChannelID > 0 {
		where = append(where, "channel_id = ?")
		args = append(args, p.ChannelID)
	}
	if len(p.Drives) > 0 {
		where = append(where, "drive_type IN ("+placeholders(len(p.Drives))+")")
		for _, d := range p.Drives {
			args = append(args, d)
		}
	}
	if p.MinScore > 0 && keyword == "" {
		where = append(where, "score >= ?")
		args = append(args, p.MinScore)
	}
	if p.MinSizeMB > 0 {
		where = append(where, "size_bytes >= ?")
		args = append(args, int64(p.MinSizeMB)*1024*1024)
	}
	if p.MaxSizeGB > 0 {
		where = append(where, "size_bytes > 0 AND size_bytes <= ?")
		args = append(args, int64(p.MaxSizeGB)*1024*1024*1024)
	}
	limit := p.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	scanLimit := limit * 5
	if scanLimit > 2000 {
		scanLimit = 2000
	}
	args = append(args, scanLimit)
	sql := "SELECT " + resourceCols + " FROM resources "
	if len(where) > 0 {
		sql += "WHERE " + strings.Join(where, " AND ") + " "
	}
	sql += "ORDER BY score DESC, id DESC LIMIT ?"
	rows, err := db.DB.Query(sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Resource{}
	for rows.Next() {
		r, err := scanResource(rows)
		if err != nil {
			return nil, err
		}
		if !MatchesSearchFilters(&r, p, keyword) {
			continue
		}
		if IsDeadLinkCached(LinkKey(r)) || IsDeadLinkCached(r.Fingerprint) {
			continue
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out = DedupByLink(out)
	sortResources(out, p.Sort)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func matchTagFilters(r Resource, p SearchParams) bool {
	return StrictTagMatch(r.Tags.Resolution, p.Resolutions) &&
		StrictTagMatch(r.Tags.Source, p.Sources) &&
		StrictTagMatch(r.Tags.Language, p.Languages) &&
		StrictTagMatch(r.Tags.HDR, p.HDR)
}

func sortResources(items []Resource, mode string) {
	switch mode {
	case "newest":
		sort.SliceStable(items, func(i, j int) bool {
			ni, nj := items[i].PublishedAt, items[j].PublishedAt
			if ni == nil {
				ni = &items[i].CreatedAt
			}
			if nj == nil {
				nj = &items[j].CreatedAt
			}
			if *ni != *nj {
				return *ni > *nj
			}
			return items[i].ID > items[j].ID
		})
	case "size_desc":
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].SizeBytes != items[j].SizeBytes {
				return items[i].SizeBytes > items[j].SizeBytes
			}
			return items[i].Score > items[j].Score
		})
	case "size_asc":
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].SizeBytes != items[j].SizeBytes {
				return items[i].SizeBytes < items[j].SizeBytes
			}
			return items[i].Score > items[j].Score
		})
	default:
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].Score != items[j].Score {
				return items[i].Score > items[j].Score
			}
			return items[i].ID > items[j].ID
		})
	}
}

func ParseManualLinks(text string) ([]Resource, error) {
	links := ExtractCloudLinks(text)
	if len(links) == 0 {
		return nil, errors.New("未识别到支持的网盘分享链接（百度/115/夸克/阿里云）")
	}
	pass := ExtractPasscode(text)
	items := []*Resource{}
	for _, link := range links {
		passcode := link.Passcode
		if passcode == "" {
			passcode = pass
		}
		r := BuildResource(BuildParams{
			RawTitle: ExtractTitle(text, link.ShareCode), DriveType: link.Drive,
			ShareURL: link.URL, ShareCode: link.ShareCode, Passcode: passcode,
		})
		if r != nil {
			items = append(items, r)
		}
	}
	SaveResources(items)
	seen := map[string]bool{}
	out := []Resource{}
	for _, r := range items {
		key := LinkKey(*r)
		if seen[key] || IsDeadLinkCached(key) || IsDeadLinkCached(r.Fingerprint) {
			continue
		}
		if got, err := GetResourceByLinkKey(key); err == nil {
			seen[key] = true
			out = append(out, got)
		} else if got, err := GetResourceByFingerprint(r.Fingerprint); err == nil {
			seen[key] = true
			out = append(out, got)
		}
	}
	return out, nil
}

func GetResourceByFingerprint(fp string) (Resource, error) {
	return scanResource(db.DB.QueryRow("SELECT "+resourceCols+" FROM resources WHERE fingerprint = ?", fp))
}

// GetResourceByLinkKey 按规范化分享链接读取已入库的资源（同链接唯一）。
func GetResourceByLinkKey(key string) (Resource, error) {
	return scanResource(db.DB.QueryRow("SELECT "+resourceCols+" FROM resources WHERE link_key = ? LIMIT 1", key))
}

// LoadResourcesByLinkKeys 批量读取已入库资源，消除流式搜索中的逐条 N+1 查询。
func LoadResourcesByLinkKeys(keys []string) map[string]Resource {
	out := map[string]Resource{}
	if len(keys) == 0 || db.DB == nil {
		return out
	}
	seen := map[string]bool{}
	uniq := make([]string, 0, len(keys))
	for _, k := range keys {
		if k != "" && !seen[k] {
			seen[k] = true
			uniq = append(uniq, k)
		}
	}
	for start := 0; start < len(uniq); start += 400 {
		end := start + 400
		if end > len(uniq) {
			end = len(uniq)
		}
		batch := uniq[start:end]
		args := make([]any, len(batch))
		for i, k := range batch {
			args[i] = k
		}
		rows, err := db.DB.Query("SELECT "+resourceCols+" FROM resources WHERE link_key IN ("+placeholders(len(batch))+")", args...)
		if err != nil {
			continue
		}
		for rows.Next() {
			r, err := scanResource(rows)
			if err == nil {
				out[LinkKey(r)] = r
			}
		}
		_ = rows.Close()
	}
	return out
}

// RepairResourceLinks 修复历史数据中多条网盘链接粘连导致的 share_url 与 drive_type 不一致。
func RepairResourceLinks() int {
	rows, err := db.DB.Query("SELECT id, drive_type, share_url, share_code, raw_title FROM resources")
	if err != nil {
		return 0
	}
	type fix struct {
		id    int64
		drive drives.DriveType
		url   string
		code  string
		fp    string
	}
	var fixes []fix
	for rows.Next() {
		var id int64
		var typ, shareURL, code string
		var rawTitle sql.NullString
		if err := rows.Scan(&id, &typ, &shareURL, &code, &rawTitle); err != nil {
			continue
		}
		p := drives.ParseByType(drives.DriveType(typ), shareURL)
		if p == nil || p.ShareCode == "" || (p.URL == shareURL && p.ShareCode == code) {
			continue
		}
		fixes = append(fixes, fix{
			id: id, drive: drives.DriveType(typ), url: p.URL, code: p.ShareCode,
			fp: FingerprintOf(drives.DriveType(typ), p.ShareCode, rawTitle.String),
		})
	}
	_ = rows.Close()
	for _, f := range fixes {
		_, _ = db.DB.Exec("UPDATE resources SET share_url = ?, share_code = ?, fingerprint = ?, link_key = ? WHERE id = ?",
			f.url, f.code, f.fp, LinkKeyOf(string(f.drive), f.code, f.url), f.id)
	}
	MigrateDedupResources()
	if len(fixes) > 0 {
		core.LogInfo("Sources", "已修复粘连分享链接", map[string]any{"count": len(fixes)})
	}
	return len(fixes)
}
