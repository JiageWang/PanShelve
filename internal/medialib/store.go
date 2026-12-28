package medialib

import (
	"database/sql"
	"encoding/json"
	"strings"

	"panshelve/internal/db"
)

const itemCols = `cache_key, account_id, account_name, drive_type, category, parent_id, file_id,
  file_name, folder_name, folder_path, title, original_name, year, overview, poster_path,
  rating, genre, resolution, source, size_bytes, file_count, tmdb_id, scraped, seasons_json, updated_at`

func scanItem(row interface{ Scan(...any) error }) (MediaItem, error) {
	var it MediaItem
	var scraped int
	var seasonsRaw string
	err := row.Scan(&it.CacheKey, &it.AccountID, &it.AccountName, &it.DriveType, &it.Category,
		&it.ParentID, &it.FileID, &it.FileName, &it.FolderName, &it.FolderPath, &it.Title,
		&it.OriginalName, &it.Year, &it.Overview, &it.PosterPath, &it.Rating, &it.Genre,
		&it.Resolution, &it.Source, &it.Size, &it.FileCount,
		&it.TmdbID, &scraped, &seasonsRaw, &it.UpdatedAt)
	it.Scraped = scraped != 0
	if seasonsRaw != "" {
		_ = json.Unmarshal([]byte(seasonsRaw), &it.Seasons)
		it.Seasons = sortSeasons(it.Seasons)
	}
	return it, err
}

// Get 读取指定缓存键的元数据；未命中时返回 (nil, nil)。
func Get(cacheKey string) (*MediaItem, error) {
	row := db.DB.QueryRow("SELECT "+itemCols+" FROM media_library WHERE cache_key = ?", cacheKey)
	it, err := scanItem(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}

// List 按分类与关键词返回媒体库条目，默认仅展示刮削成功的媒体。
func List(category, keyword string) ([]MediaItem, error) {
	return listWith(category, keyword, true)
}

// ListWith 按分类与关键词返回媒体库条目；scrapedOnly 为 true 时仅展示刮削成功的媒体。
func ListWith(category, keyword string, scrapedOnly bool) ([]MediaItem, error) {
	return listWith(category, keyword, scrapedOnly)
}

// ListAll 返回满足条件的全部媒体库条目（不截断），供 strm 全库同步等需要完整数据集的场景使用。
func ListAll(category, keyword string, scrapedOnly bool) ([]MediaItem, error) {
	return queryItems(category, keyword, scrapedOnly, false)
}

func listWith(category, keyword string, scrapedOnly bool) ([]MediaItem, error) {
	return queryItems(category, keyword, scrapedOnly, true)
}

func queryItems(category, keyword string, scrapedOnly, limited bool) ([]MediaItem, error) {
	var where []string
	var args []any
	if scrapedOnly {
		where = append(where, "scraped = 1")
	}
	if category != "" && category != "all" {
		where = append(where, "category = ?")
		args = append(args, category)
	}
	kw := strings.TrimSpace(keyword)
	if kw != "" {
		like := "%" + kw + "%"
		where = append(where, "(title LIKE ? OR original_name LIKE ? OR folder_name LIKE ? OR file_name LIKE ?)")
		args = append(args, like, like, like, like)
	}
	q := "SELECT " + itemCols + " FROM media_library"
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY year DESC, rating DESC, title ASC, cache_key ASC"
	if limited {
		q += " LIMIT 500"
	}
	rows, err := db.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MediaItem{}
	for rows.Next() {
		it, err := scanItem(rows)
		if err == nil {
			out = append(out, it)
		}
	}
	return out, rows.Err()
}

// Counts 返回各分类的条目数量；scrapedOnly 为 true 时仅统计刮削成功的媒体。
func Counts(scrapedOnly bool) map[string]int {
	out := map[string]int{"movie": 0, "tv": 0, "all": 0}
	q := "SELECT category, COUNT(*) FROM media_library"
	if scrapedOnly {
		q += " WHERE scraped = 1"
	}
	q += " GROUP BY category"
	rows, err := db.DB.Query(q)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var cat string
		var n int
		if rows.Scan(&cat, &n) == nil {
			out[cat] = n
			out["all"] += n
		}
	}
	return out
}

// Upsert 保存或更新一条媒体元数据缓存。
func Upsert(it MediaItem) error {
	scraped := 0
	if it.Scraped {
		scraped = 1
	}
	seasons, err := json.Marshal(it.Seasons)
	if err != nil || string(seasons) == "null" {
		seasons = []byte("[]")
	}
	_, err = db.DB.Exec(`INSERT INTO media_library (`+itemCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(cache_key) DO UPDATE SET
 account_name=excluded.account_name, drive_type=excluded.drive_type, category=excluded.category,
 parent_id=excluded.parent_id, file_id=excluded.file_id, file_name=excluded.file_name,
 folder_name=excluded.folder_name, folder_path=excluded.folder_path, title=excluded.title,
 original_name=excluded.original_name, year=excluded.year, overview=excluded.overview,
 poster_path=excluded.poster_path, rating=excluded.rating, genre=excluded.genre,
 resolution=excluded.resolution, source=excluded.source, size_bytes=excluded.size_bytes,
 file_count=excluded.file_count, tmdb_id=excluded.tmdb_id, scraped=excluded.scraped,
 seasons_json=excluded.seasons_json, updated_at=datetime('now')`,
		it.CacheKey, it.AccountID, it.AccountName, it.DriveType, it.Category, it.ParentID,
		it.FileID, it.FileName, it.FolderName, it.FolderPath, it.Title, it.OriginalName,
		it.Year, it.Overview, it.PosterPath, it.Rating, it.Genre,
		it.Resolution, it.Source, it.Size, it.FileCount, it.TmdbID, scraped, string(seasons), it.UpdatedAt)
	return err
}

// RemoveSeason 从媒体库条目的季列表中移除一季，并同步扣减文件数与体积。
// 返回更新后的条目；若已无剩余季，则删除整条作品记录并记入隐藏表。
func RemoveSeason(cacheKey string, season int) (*MediaItem, bool, error) {
	it, err := Get(cacheKey)
	if err != nil || it == nil {
		return nil, false, err
	}
	kept := make([]SeasonInfo, 0, len(it.Seasons))
	var removed *SeasonInfo
	for i := range it.Seasons {
		if it.Seasons[i].Season == season {
			removed = &it.Seasons[i]
			continue
		}
		kept = append(kept, it.Seasons[i])
	}
	if removed == nil {
		return it, false, nil
	}
	it.Seasons = kept
	it.FileCount -= removed.FileCount
	if it.FileCount < 0 {
		it.FileCount = 0
	}
	it.Size -= removed.Size
	if it.Size < 0 {
		it.Size = 0
	}
	if len(kept) == 0 {
		if _, err := Delete(cacheKey); err != nil {
			return nil, false, err
		}
		return it, true, nil
	}
	if err := Upsert(*it); err != nil {
		return nil, false, err
	}
	return it, false, nil
}

// Delete 从媒体库移除一条资源，并记入隐藏表，避免下次扫描又把它恢复出来。
// 仅移除媒体库元数据与展示条目，不删除网盘中的媒体文件本身。
func Delete(cacheKey string) (*MediaItem, error) {
	it, err := Get(cacheKey)
	if err != nil {
		return nil, err
	}
	if it == nil {
		return nil, nil
	}
	if _, err := db.DB.Exec("INSERT OR IGNORE INTO media_library_hidden (cache_key) VALUES (?)", cacheKey); err != nil {
		return nil, err
	}
	if _, err := db.DB.Exec("DELETE FROM media_library WHERE cache_key = ?", cacheKey); err != nil {
		return nil, err
	}
	return it, nil
}

// IsHidden 判断某个缓存键是否已被用户从媒体库删除。
func IsHidden(cacheKey string) bool {
	var n int
	err := db.DB.QueryRow("SELECT COUNT(*) FROM media_library_hidden WHERE cache_key = ?", cacheKey).Scan(&n)
	return err == nil && n > 0
}

// DeleteAccount 删除某个网盘账号的媒体库缓存（账号被移除时调用）。
func DeleteAccount(accountID int64) error {
	_, err := db.DB.Exec("DELETE FROM media_library WHERE account_id = ?", accountID)
	return err
}
