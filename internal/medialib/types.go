package medialib

import "sync"

// EpisodeInfo 描述一季中已收录的一集（来自网盘媒体文件，可选补充 TMDB 官方集名）。
type EpisodeInfo struct {
	Episode  int    `json:"episode"`
	Name     string `json:"name"`
	FileName string `json:"fileName"`
	AirDate  string `json:"airDate"`
	Size     int64  `json:"size"`
}

// SeasonInfo 描述剧集下的一季，用于媒体库剧集两层目录（剧名 → 季 → 集）。
type SeasonInfo struct {
	Season       int           `json:"season"`
	FolderName   string        `json:"folderName"`
	FolderPath   string        `json:"folderPath"`
	FolderID     string        `json:"folderId"`
	Name         string        `json:"name"`
	Overview     string        `json:"overview"`
	PosterPath   string        `json:"posterPath"`
	AirDate      string        `json:"airDate"`
	EpisodeCount int           `json:"episodeCount"`
	FileCount    int           `json:"fileCount"`
	Size         int64         `json:"size"`
	Episodes     []EpisodeInfo `json:"episodes,omitempty"`
}

// MediaItem 是媒体库中的一条作品记录（电影/剧集），元数据缓存于本地 SQLite，
// 并同步在网盘媒体同目录下写入 metadata.json 便于其它播放器复用。
type MediaItem struct {
	CacheKey     string       `json:"cacheKey"`
	AccountID    int64        `json:"accountId"`
	AccountName  string       `json:"accountName"`
	DriveType    string       `json:"driveType"`
	Category     string       `json:"category"` // movie | tv
	ParentID     string       `json:"parentId"`
	FileID       string       `json:"fileId"`
	FileName     string       `json:"fileName"`
	FolderName   string       `json:"folderName"`
	FolderPath   string       `json:"folderPath"`
	Title        string       `json:"title"`
	OriginalName string       `json:"originalName"`
	Year         int          `json:"year"`
	Overview     string       `json:"overview"`
	PosterPath   string       `json:"posterPath"` // TMDB 海报路径，前端经 /api/medialib/poster 代理
	Rating       float64      `json:"rating"`
	Genre        string       `json:"genre"`
	Resolution   string       `json:"resolution"`
	Source       string       `json:"source"`
	Size         int64        `json:"size"`
	FileCount    int          `json:"fileCount"`
	TmdbID       int          `json:"tmdbId"`
	Scraped      bool         `json:"scraped"`
	Seasons      []SeasonInfo `json:"seasons,omitempty"`
	UpdatedAt    string       `json:"updatedAt"`
}

// ScanResult 汇总一次扫描的结果。
type ScanResult struct {
	Accounts int      `json:"accounts"`
	Found    int      `json:"found"`
	Scraped  int      `json:"scraped"` // 本次在线刮削获得并更新的条目数
	Sidecar  int      `json:"sidecar"` // 直接读取文件夹内元数据的条目数
	Cached   int      `json:"cached"`  // 复用本地缓存的条目数
	Kept     int      `json:"kept"`    // 重新刮削未拿到新元数据、保留原版本的条目数
	Removed  int      `json:"removed"` // 本次扫描清理的失效媒体条目数
	Errors   []string `json:"errors"`
	Elapsed  int64    `json:"elapsedMs"`
}

// scanOptions 控制扫描行为。
type scanOptions struct {
	Force         bool
	MaxFile       int
	MaxDeep       int
	SidecarBudget *int
	BudgetMu      *sync.Mutex
}
