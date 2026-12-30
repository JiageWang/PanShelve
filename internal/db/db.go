package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
	"panshelve/internal/config"
)

var DB *sql.DB
var dbMu sync.RWMutex
var settingsMu sync.RWMutex

// GetDB 以锁保护方式读取全局连接，供后台 goroutine（如异步日志写入）安全使用。
func GetDB() *sql.DB {
	dbMu.RLock()
	defer dbMu.RUnlock()
	return DB
}

var cachedSettings *Settings

type TMDBConfig struct {
	APIKey   string `json:"apiKey"`
	Language string `json:"language"`
	Region   string `json:"region"`
}

type ProxyConfig struct {
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
}

type SchedulerConfig struct {
	Enabled               bool   `json:"enabled"`
	ScanCron              string `json:"scanCron"`
	SelfHealCron          string `json:"selfHealCron"`
	RefreshDriveCron      string `json:"refreshDriveCron"`
	MaxConcurrentDownload int    `json:"maxConcurrentDownloads"`
	AutoRetryLimit        int    `json:"autoRetryLimit"`
}

type NamingConfig struct {
	Movie string `json:"movie"`
	TV    string `json:"tv"`
}

// StrmConfig 控制本地 strm 文件树导出与播放网关：.strm 写入带签名的稳定播放地址，
// Emby / Jellyfin 扫描本地导出目录即可浏览并播放，播放时由网关实时换取网盘直链。
type StrmConfig struct {
	Enabled        bool   `json:"enabled"`        // 关闭后停止 /api/strm/play 与本地目录同步
	LocalMovieRoot string `json:"localMovieRoot"` // 本地电影 strm 导出目录，留空不导出电影
	LocalTVRoot    string `json:"localTVRoot"`    // 本地剧集 strm 导出目录，留空不导出剧集
	SyncCron       string `json:"syncCron"`       // 本地 strm 目录定时同步周期，默认 30 */2 * * *
}

const DefaultStrmSyncCron = "30 */2 * * *"

// Normalize 清洗本地 strm 目录并补齐默认同步周期。
func (c StrmConfig) Normalize() StrmConfig {
	c.LocalMovieRoot = CleanLocalPathRoot(c.LocalMovieRoot)
	c.LocalTVRoot = CleanLocalPathRoot(c.LocalTVRoot)
	if strings.TrimSpace(c.SyncCron) == "" {
		c.SyncCron = DefaultStrmSyncCron
	}
	return c
}

// PathsConfig 定义网盘内电影/剧集的媒体根目录与本地映射根目录。
// 网盘目录用于转存归位与媒体库扫描；本地目录用于把媒体库作品一键保存为 .strm 文件，
// 使 Jellyfin / Emby 可直接读取本地媒体库，而视频文件仍留在网盘。
// 目录层级与文件名模板无关。
type PathsConfig struct {
	MovieRoot      string `json:"movieRoot"`      // 网盘电影根目录，默认 "/PanShelve/movies"
	TVRoot         string `json:"tvRoot"`         // 网盘剧集根目录，默认 "/PanShelve/tv"
	LocalMovieRoot string `json:"localMovieRoot"` // 本地电影根目录，留空表示未配置映射
	LocalTVRoot    string `json:"localTVRoot"`    // 本地剧集根目录，留空表示未配置映射
}

const (
	DefaultMovieRoot = "/PanShelve/movies"
	DefaultTVRoot    = "/PanShelve/tv"
	DefaultTempRoot  = "/PanShelve/temp"

	// 本地默认路径与 docker-compose.yml 的 volumes 挂载保持一致，首次登录无需手动配置。
	DefaultLocalMovieRoot = "/media/downloads/movies"
	DefaultLocalTVRoot    = "/media/downloads/tv"
	DefaultStrmMovieRoot  = "/media/strm/movies"
	DefaultStrmTVRoot     = "/media/strm/tv"

	// LegacyDefaultMovieRoot/LegacyDefaultTVRoot 是历史默认路径，仅用于一次性配置升级与旧路径识别。
	LegacyDefaultMovieRoot = "/CloudMediaHub/movies"
	LegacyDefaultTVRoot    = "/CloudMediaHub/tv"
	LegacyDefaultTempRoot  = "/CloudMediaHub/temp"
	// PrevDefaultMovieRoot/PrevDefaultTVRoot 是上一版短路径默认值，同样做一次性升级与旧路径识别。
	PrevDefaultMovieRoot = "/movies"
	PrevDefaultTVRoot    = "/tv"
)

func DefaultPaths() PathsConfig {
	return PathsConfig{MovieRoot: DefaultMovieRoot, TVRoot: DefaultTVRoot}
}

// CleanPathRoot 清理用户输入的网盘目录路径：统一分隔符、去除 . / .. 与冗余斜杠，
// 统一返回以 "/" 开头的绝对路径形式；非法或空路径返回 ""。
func CleanPathRoot(raw string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	segs := []string{}
	for _, seg := range strings.Split(s, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			if len(segs) > 0 {
				segs = segs[:len(segs)-1]
			}
			continue
		}
		if len(seg) > 100 {
			seg = seg[:100]
		}
		segs = append(segs, seg)
		if len(segs) >= 8 {
			break
		}
	}
	if len(segs) == 0 {
		return ""
	}
	return "/" + strings.Join(segs, "/")
}

// CleanLocalPathRoot 清理用户输入的本地文件系统目录：支持 POSIX 绝对路径（/Volumes/Media/Movies）
// 与 Windows 绝对路径（D:/Media/Movies），统一分隔符并去除 . / .. 与冗余斜杠；
// 相对路径、文件系统根目录或含控制字符的输入返回 ""，表示未配置本地映射。
func CleanLocalPathRoot(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "\x00\r\n") {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	if strings.HasPrefix(s, "//") {
		return "" // 不支持 UNC 网络路径
	}
	prefix := ""
	if len(s) >= 3 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) && s[1] == ':' && s[2] == '/' {
		prefix = strings.ToUpper(s[:2])
		s = s[2:]
	} else if !strings.HasPrefix(s, "/") {
		return ""
	}
	clean := CleanPathRoot(s)
	if clean == "" {
		return ""
	}
	return prefix + clean
}

// Normalize 为空白或非法网盘根目录补齐默认值，并清洗可选的本地映射根目录。
func (p PathsConfig) Normalize() PathsConfig {
	p.MovieRoot = CleanPathRoot(p.MovieRoot)
	p.TVRoot = CleanPathRoot(p.TVRoot)
	if p.MovieRoot == "" {
		p.MovieRoot = DefaultMovieRoot
	}
	if p.TVRoot == "" {
		p.TVRoot = DefaultTVRoot
	}
	p.LocalMovieRoot = CleanLocalPathRoot(p.LocalMovieRoot)
	p.LocalTVRoot = CleanLocalPathRoot(p.LocalTVRoot)
	return p
}

// CloudRoot 返回指定分类的网盘根目录。
func (p PathsConfig) CloudRoot(category string) string {
	if category == "tv" {
		return p.TVRoot
	}
	return p.MovieRoot
}

// LocalRoot 返回指定分类映射的本地根目录，未配置时返回 ""。
func (p PathsConfig) LocalRoot(category string) string {
	if category == "tv" {
		return p.LocalTVRoot
	}
	return p.LocalMovieRoot
}

// TempRoot 推导转存暂存目录：优先使用电影/剧集根目录的共同父目录下的 temp；
// 两者没有共同父目录时退回默认暂存目录，避免把 temp 直接放在网盘最顶层。
func (p PathsConfig) TempRoot() string {
	p = p.Normalize()
	a := strings.Split(strings.Trim(p.MovieRoot, "/"), "/")
	b := strings.Split(strings.Trim(p.TVRoot, "/"), "/")
	common := []string{}
	for i := 0; i < len(a) && i < len(b) && a[i] == b[i]; i++ {
		common = append(common, a[i])
	}
	if len(common) == 0 || len(common) == len(a) || len(common) == len(b) {
		return DefaultTempRoot
	}
	return "/" + strings.Join(common, "/") + "/temp"
}

type Settings struct {
	TMDB      TMDBConfig      `json:"tmdb"`
	Proxy     ProxyConfig     `json:"proxy"`
	Scheduler SchedulerConfig `json:"scheduler"`
	Naming    NamingConfig    `json:"naming"`
	Paths     PathsConfig     `json:"paths"`
	Strm      StrmConfig      `json:"strm"`
}

// DefaultNaming 返回默认的标准文件名模板。
// 命名模板只决定文件名（不含扩展名，渲染时自动追加真实扩展名）；目录层级固定按 Jellyfin
// 规范由 metadata.JellyfinFolderDirs 依据 TMDB 元数据生成，与模板解耦：
//
//	电影：movies/{title} ({year})/{title}.{year}.{resolution}.{ext}
//	剧集：tv/{title} ({year})/Season {season:02d}/{title}.{resolution}.S{season:02d}E{episode:02d}.{ext}
//
// 支持 {title} {year} {tmdbId} {resolution} {source} {codec} {audio} {hdr}
// {season:02d} {episode:02d} {episodeTitle} 等变量。
func DefaultNaming() NamingConfig {
	return NamingConfig{
		Movie: "{title}.{year}.{resolution}",
		TV:    "{title}.{resolution}.S{season:02d}E{episode:02d}",
	}
}

// legacyDefaultNamings 列出历史版本的默认模板，用于在读取旧配置时自动升级到当前默认规范；
// 用户自定义过的模板不会被覆盖。
func legacyDefaultNamings() []NamingConfig {
	return []NamingConfig{
		{
			Movie: "{title} ({year}) [{tmdbId}]/{title} ({year}) [{resolution}][{source}][{codec}][{audio}]",
			TV:    "{title} ({year}) [{tmdbId}]/Season {season:02d}/{title} - S{season:02d}E{episode:02d} [{resolution}][{source}]",
		},
		{
			Movie: "{title} ({year})/{title} ({year})",
			TV:    "{title} ({year})/Season {season:02d}/{title} S{season:02d}E{episode:02d}",
		},
	}
}

// NamingPresets 提供常用文件名模板预设，供前端一键套用。
// 所有预设仅指定文件名；目录层级固定按 Jellyfin 规范自动生成。
func NamingPresets() map[string]NamingConfig {
	return map[string]NamingConfig{
		"standard": DefaultNaming(),
		"jellyfin": {
			Movie: "{title} ({year})",
			TV:    "{title} S{season:02d}E{episode:02d}",
		},
		"tags": {
			Movie: "{title} ({year}) [{resolution}][{source}][{codec}]",
			TV:    "{title} S{season:02d}E{episode:02d} [{resolution}][{source}]",
		},
		"tmdb": {
			Movie: "{title} ({year}) [{tmdbId}]",
			TV:    "{title} S{season:02d}E{episode:02d} [{tmdbId}]",
		},
		"simple": {
			Movie: "{title}",
			TV:    "S{season:02d}E{episode:02d}",
		},
	}
}

// Normalize 为空白命名模板补齐默认值，避免用户清空后转存归位失效。
func (n NamingConfig) Normalize() NamingConfig {
	def := DefaultNaming()
	if strings.TrimSpace(n.Movie) == "" {
		n.Movie = def.Movie
	}
	if strings.TrimSpace(n.TV) == "" {
		n.TV = def.TV
	}
	return n
}

func DefaultSettings() Settings {
	return Settings{
		TMDB: TMDBConfig{Language: "zh-CN", Region: "CN"},
		Scheduler: SchedulerConfig{
			Enabled: true, ScanCron: "0 */2 * * *", SelfHealCron: "15 */2 * * *",
			RefreshDriveCron: "0 */6 * * *", MaxConcurrentDownload: 2, AutoRetryLimit: 3,
		},
		Naming: DefaultNaming(),
		Paths: PathsConfig{
			MovieRoot: DefaultMovieRoot, TVRoot: DefaultTVRoot,
			LocalMovieRoot: DefaultLocalMovieRoot, LocalTVRoot: DefaultLocalTVRoot,
		},
		Strm: StrmConfig{
			Enabled: true, SyncCron: DefaultStrmSyncCron,
			LocalMovieRoot: DefaultStrmMovieRoot, LocalTVRoot: DefaultStrmTVRoot,
		},
	}
}

const schema = `
CREATE TABLE IF NOT EXISTS users (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  username TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  role TEXT NOT NULL DEFAULT 'admin',
  token_version INTEGER NOT NULL DEFAULT 0,
  must_change_password INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS drive_accounts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE,
  type TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'unknown',
  credentials_enc TEXT NOT NULL,
  extra_json TEXT NOT NULL DEFAULT '{}',
  last_check_at TEXT,
  last_error TEXT,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS channels (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  type TEXT NOT NULL DEFAULT 'telegram',
  url TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1,
  last_fetch_at TEXT,
  cursor TEXT,
  error TEXT,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS resources (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL,
  raw_title TEXT NOT NULL,
  media_type TEXT NOT NULL DEFAULT 'movie',
  year INTEGER,
  drive_type TEXT NOT NULL,
  share_url TEXT NOT NULL,
  share_code TEXT,
  passcode TEXT,
  stoken TEXT,
  size_bytes INTEGER NOT NULL DEFAULT 0,
  channel_id INTEGER,
  published_at TEXT,
  fingerprint TEXT NOT NULL UNIQUE,
  link_key TEXT NOT NULL DEFAULT '',
  score REAL NOT NULL DEFAULT 0,
  extra_json TEXT NOT NULL DEFAULT '{}',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_resources_score ON resources(score DESC);
CREATE INDEX IF NOT EXISTS idx_resources_type ON resources(media_type);
CREATE TABLE IF NOT EXISTS jobs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  type TEXT NOT NULL,
  resource_id INTEGER,
  drive_account_id INTEGER,
  status TEXT NOT NULL DEFAULT 'queued',
  stage TEXT NOT NULL DEFAULT 'queued',
  progress REAL NOT NULL DEFAULT 0,
  bytes_done INTEGER NOT NULL DEFAULT 0,
  bytes_total INTEGER NOT NULL DEFAULT 0,
  speed_bps INTEGER NOT NULL DEFAULT 0,
  error TEXT,
  retry_count INTEGER NOT NULL DEFAULT 0,
  payload_json TEXT NOT NULL DEFAULT '{}',
  target_path TEXT,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')),
  started_at TEXT,
  finished_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_jobs_status ON jobs(status, created_at DESC);
CREATE TABLE IF NOT EXISTS logs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  level TEXT NOT NULL,
  module TEXT NOT NULL,
  message TEXT NOT NULL,
  detail_json TEXT,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_logs_created ON logs(created_at DESC);
CREATE TABLE IF NOT EXISTS media_library (
  cache_key TEXT PRIMARY KEY,
  account_id INTEGER NOT NULL,
  account_name TEXT NOT NULL DEFAULT '',
  drive_type TEXT NOT NULL,
  category TEXT NOT NULL,
  parent_id TEXT NOT NULL DEFAULT '',
  file_id TEXT NOT NULL DEFAULT '',
  file_name TEXT NOT NULL DEFAULT '',
  folder_name TEXT NOT NULL DEFAULT '',
  folder_path TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL,
  original_name TEXT NOT NULL DEFAULT '',
  year INTEGER NOT NULL DEFAULT 0,
  overview TEXT NOT NULL DEFAULT '',
  poster_path TEXT NOT NULL DEFAULT '',
  rating REAL NOT NULL DEFAULT 0,
  genre TEXT NOT NULL DEFAULT '',
  resolution TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL DEFAULT '',
  size_bytes INTEGER NOT NULL DEFAULT 0,
  file_count INTEGER NOT NULL DEFAULT 0,
  tmdb_id INTEGER NOT NULL DEFAULT 0,
  scraped INTEGER NOT NULL DEFAULT 0,
  seasons_json TEXT NOT NULL DEFAULT '[]',
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_media_library_category ON media_library(category);
CREATE TABLE IF NOT EXISTS media_library_hidden (
  cache_key TEXT PRIMARY KEY,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS link_checks (
  fingerprint TEXT PRIMARY KEY,
  valid INTEGER NOT NULL DEFAULT 0,
  reason TEXT NOT NULL DEFAULT '',
  checked_at INTEGER NOT NULL DEFAULT 0
);
`

// ftsSchema 为资源标题建立 FTS5 trigram 虚表，支持中文/拉丁子串检索；
// 外部内容表配合触发器与 resources 保持同步，不额外占用一份正文存储。
const ftsSchema = `
CREATE VIRTUAL TABLE IF NOT EXISTS resources_fts USING fts5(
  title, raw_title, content='resources', content_rowid='id', tokenize='trigram'
);
CREATE TRIGGER IF NOT EXISTS resources_fts_ai AFTER INSERT ON resources BEGIN
  INSERT INTO resources_fts(rowid, title, raw_title) VALUES (new.id, new.title, new.raw_title);
END;
CREATE TRIGGER IF NOT EXISTS resources_fts_ad AFTER DELETE ON resources BEGIN
  INSERT INTO resources_fts(resources_fts, rowid, title, raw_title) VALUES ('delete', old.id, old.title, old.raw_title);
END;
CREATE TRIGGER IF NOT EXISTS resources_fts_au AFTER UPDATE OF title, raw_title ON resources BEGIN
  INSERT INTO resources_fts(resources_fts, rowid, title, raw_title) VALUES ('delete', old.id, old.title, old.raw_title);
  INSERT INTO resources_fts(rowid, title, raw_title) VALUES (new.id, new.title, new.raw_title);
END;
`

func Init() error {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=synchronous(NORMAL)",
		filepath.Join(config.C.DataDir, "app.db"))
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	dbMu.Lock()
	DB = conn
	dbMu.Unlock()
	// WAL 模式下读写可并发；放宽连接数消除全局单连接瓶颈，写锁由 busy_timeout 协调。
	DB.SetMaxOpenConns(4)
	DB.SetMaxIdleConns(4)
	settingsMu.Lock()
	cachedSettings = nil
	settingsMu.Unlock()
	if _, err = DB.Exec(schema); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}
	// 兼容已存在的旧库：补齐剧集季目录字段与资源链接去重键
	if _, err = DB.Exec(`ALTER TABLE media_library ADD COLUMN seasons_json TEXT NOT NULL DEFAULT '[]'`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		return fmt.Errorf("migrate media_library.seasons_json: %w", err)
	}
	if _, err = DB.Exec(`ALTER TABLE resources ADD COLUMN link_key TEXT NOT NULL DEFAULT ''`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		return fmt.Errorf("migrate resources.link_key: %w", err)
	}
	if _, err = DB.Exec(`CREATE INDEX IF NOT EXISTS idx_resources_link_key ON resources(link_key)`); err != nil {
		return fmt.Errorf("migrate idx_resources_link_key: %w", err)
	}
	if _, err = DB.Exec(`ALTER TABLE users ADD COLUMN token_version INTEGER NOT NULL DEFAULT 0`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		return fmt.Errorf("migrate users.token_version: %w", err)
	}
	if _, err = DB.Exec(`ALTER TABLE users ADD COLUMN must_change_password INTEGER NOT NULL DEFAULT 0`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		return fmt.Errorf("migrate users.must_change_password: %w", err)
	}
	if _, err = DB.Exec(`ALTER TABLE jobs ADD COLUMN speed_bps INTEGER NOT NULL DEFAULT 0`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		return fmt.Errorf("migrate jobs.speed_bps: %w", err)
	}
	// 同链接只保留评分最高、体积最大的一条，再建立条件唯一索引以彻底杜绝重复入库
	if _, err = DB.Exec(`DELETE FROM resources WHERE link_key <> '' AND id NOT IN (
		SELECT id FROM (
			SELECT id, ROW_NUMBER() OVER (PARTITION BY link_key ORDER BY score DESC, size_bytes DESC, id DESC) AS rn
			FROM resources WHERE link_key <> ''
		) WHERE rn = 1)`); err != nil {
		slog.Debug("忽略历史 link_key 去重失败", "error", err)
	}
	if _, err = DB.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_resources_link_key_unique ON resources(link_key) WHERE link_key <> ''`); err != nil {
		return fmt.Errorf("migrate idx_resources_link_key_unique: %w", err)
	}
	// 每种网盘仅允许一个账号：合并历史同类型重复账号后再建立唯一索引
	if err = dedupeDriveAccounts(); err != nil {
		return fmt.Errorf("migrate drive_accounts unique type: %w", err)
	}
	if _, err = DB.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_drive_accounts_type ON drive_accounts(type)`); err != nil {
		return fmt.Errorf("migrate idx_drive_accounts_type: %w", err)
	}
	// FTS5 虚表仅在首次创建时全量重建，之后由触发器增量维护
	var ftsExists int
	_ = DB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'resources_fts'`).Scan(&ftsExists)
	if ftsExists == 0 {
		if _, err = DB.Exec(ftsSchema); err == nil {
			_, _ = DB.Exec(`INSERT INTO resources_fts(resources_fts) VALUES('rebuild')`)
		} else {
			slog.Warn("FTS5 索引初始化失败，检索回退 LIKE", "error", err)
		}
	}
	// 移除历史音乐分类遗留字段（旧库兼容，新库无此列时忽略）
	for _, col := range []string{"artist", "album"} {
		if _, err = DB.Exec(`ALTER TABLE media_library DROP COLUMN ` + col); err != nil &&
			!strings.Contains(err.Error(), "no such column") {
			slog.Debug("忽略旧字段清理失败", "column", col, "error", err)
		}
	}
	// 存量库升级：补齐与 compose volumes 对齐的空本地/strm 目录，免手动配置
	migrateDefaultLocalPaths()
	slog.Info("database initialized", "path", dsn)
	return nil
}

// migrateDefaultLocalPaths 仅为历史设置中空缺的本地下载目录与 strm 导出目录补默认值。
// 已自定义的路径原样保留，不影响用户配置。
func migrateDefaultLocalPaths() {
	var raw string
	if err := DB.QueryRow("SELECT value FROM settings WHERE key = 'app_settings'").Scan(&raw); err != nil {
		return
	}
	var s Settings
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return
	}
	changed := false
	if strings.TrimSpace(s.Paths.LocalMovieRoot) == "" {
		s.Paths.LocalMovieRoot = DefaultLocalMovieRoot
		changed = true
	}
	if strings.TrimSpace(s.Paths.LocalTVRoot) == "" {
		s.Paths.LocalTVRoot = DefaultLocalTVRoot
		changed = true
	}
	if strings.TrimSpace(s.Strm.LocalMovieRoot) == "" {
		s.Strm.LocalMovieRoot = DefaultStrmMovieRoot
		changed = true
	}
	if strings.TrimSpace(s.Strm.LocalTVRoot) == "" {
		s.Strm.LocalTVRoot = DefaultStrmTVRoot
		changed = true
	}
	if !changed {
		return
	}
	if err := SaveSettings(s); err != nil {
		slog.Warn("迁移本地默认目录失败", "error", err)
	}
}

// dedupeDriveAccounts 合并旧库中同一网盘类型的多个账号，避免建立 type 唯一索引时失败。
// 优先保留 status='ok' 且 id 最小的账号，并把历史任务与媒体库引用迁移到保留账号。
func dedupeDriveAccounts() error {
	rows, err := DB.Query(`SELECT id, type, status FROM drive_accounts ORDER BY id ASC`)
	if err != nil {
		return err
	}
	type acc struct {
		id     int64
		typ    string
		status string
	}
	all := []acc{}
	for rows.Next() {
		var a acc
		if err := rows.Scan(&a.id, &a.typ, &a.status); err != nil {
			rows.Close()
			return err
		}
		all = append(all, a)
	}
	rows.Close()
	keep := map[string]int64{}
	for _, a := range all {
		cur, exists := keep[a.typ]
		if !exists {
			keep[a.typ] = a.id
			continue
		}
		// 已保留有效账号时不再替换；否则优先保留有效账号
		var curStatus string
		_ = DB.QueryRow(`SELECT status FROM drive_accounts WHERE id = ?`, cur).Scan(&curStatus)
		if curStatus == "ok" || a.status != "ok" {
			continue
		}
		keep[a.typ] = a.id
	}
	for _, a := range all {
		keeper := keep[a.typ]
		if keeper == a.id {
			continue
		}
		if _, err := DB.Exec(`UPDATE media_library SET account_id = ? WHERE account_id = ?`, keeper, a.id); err != nil {
			return err
		}
		if _, err := DB.Exec(`UPDATE jobs SET drive_account_id = ? WHERE drive_account_id = ?`, keeper, a.id); err != nil {
			return err
		}
		if _, err := DB.Exec(`DELETE FROM drive_accounts WHERE id = ?`, a.id); err != nil {
			return err
		}
		slog.Info("merged duplicate drive account", "type", a.typ, "removed", a.id, "kept", keeper)
	}
	return nil
}

func GetSettings() Settings {
	settingsMu.RLock()
	if cachedSettings != nil {
		s := *cachedSettings
		settingsMu.RUnlock()
		return s
	}
	settingsMu.RUnlock()

	s := DefaultSettings()
	if DB == nil {
		return s
	}
	var raw string
	if err := DB.QueryRow("SELECT value FROM settings WHERE key = 'app_settings'").Scan(&raw); err == nil {
		_ = json.Unmarshal([]byte(raw), &s)
	}
	s.Naming = s.Naming.Normalize()
	s.Paths = s.Paths.Normalize()
	s.Strm = s.Strm.Normalize()
	_ = migrateLegacyNaming(&s.Naming)
	settingsMu.Lock()
	cachedSettings = &s
	settingsMu.Unlock()
	return s
}

// migrateLegacyNaming 将历史默认模板自动升级到当前默认规范，返回是否发生了升级。
// 只做内存升级，不触碰 SQLite 连接，避免单连接下的查询死锁。
func migrateLegacyNaming(n *NamingConfig) bool {
	def := DefaultNaming()
	changed := false
	for _, legacy := range legacyDefaultNamings() {
		if strings.TrimSpace(n.Movie) == legacy.Movie && n.Movie != def.Movie {
			n.Movie = def.Movie
			changed = true
		}
		if strings.TrimSpace(n.TV) == legacy.TV && n.TV != def.TV {
			n.TV = def.TV
			changed = true
		}
	}
	return changed
}

// UpgradeLegacyNaming 在服务启动时把持久化的历史默认模板一次性升级到当前默认规范。
// 用户自定义过的模板保持原样。
func UpgradeLegacyNaming() {
	s := DefaultSettings()
	var raw string
	if err := DB.QueryRow("SELECT value FROM settings WHERE key = 'app_settings'").Scan(&raw); err != nil {
		return
	}
	_ = json.Unmarshal([]byte(raw), &s)
	if !migrateLegacyNaming(&s.Naming) {
		return
	}
	if b, err := json.Marshal(s); err == nil {
		_, _ = DB.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('app_settings', ?, datetime('now'))
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = datetime('now')`, string(b))
	}
}

// UpgradeLegacyPaths 在服务启动时把仍停留在上一版默认值的媒体根目录一次性升级到当前默认，
// 使媒体库扫描与转存目录保持一致的全新默认路径；用户自定义过的路径保持原样。
func UpgradeLegacyPaths() {
	s := DefaultSettings()
	var raw string
	if err := DB.QueryRow("SELECT value FROM settings WHERE key = 'app_settings'").Scan(&raw); err != nil {
		return
	}
	_ = json.Unmarshal([]byte(raw), &s)
	oldDefaults := [][2]string{
		{LegacyDefaultMovieRoot, LegacyDefaultTVRoot},
		{PrevDefaultMovieRoot, PrevDefaultTVRoot},
	}
	matched := false
	for _, pair := range oldDefaults {
		if s.Paths.MovieRoot == pair[0] && s.Paths.TVRoot == pair[1] {
			matched = true
			break
		}
	}
	if !matched {
		return
	}
	// 仅升级网盘默认根目录，保留用户已配置的本地映射根目录
	s.Paths.MovieRoot = DefaultMovieRoot
	s.Paths.TVRoot = DefaultTVRoot
	if b, err := json.Marshal(s); err == nil {
		_, _ = DB.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('app_settings', ?, datetime('now'))
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = datetime('now')`, string(b))
	}
	settingsMu.Lock()
	cachedSettings = nil
	settingsMu.Unlock()
}

func SaveSettings(s Settings) error {
	s.Naming = s.Naming.Normalize()
	s.Paths = s.Paths.Normalize()
	s.Strm = s.Strm.Normalize()
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = DB.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('app_settings', ?, datetime('now'))
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = datetime('now')`, string(b))
	if err == nil {
		cp := s
		settingsMu.Lock()
		cachedSettings = &cp
		settingsMu.Unlock()
	}
	return err
}

func ParseJSON(raw string, dst any) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	_ = json.Unmarshal([]byte(raw), dst)
}

func ToJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}
