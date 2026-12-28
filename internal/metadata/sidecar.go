package metadata

import (
	"encoding/json"
	"strings"
	"time"
)

// SidecarName 是随媒体文件一同存放在网盘作品目录下的元数据文件名。
// 转存归位与媒体库扫描共用该文件，媒体库展示时优先读取其中的权威元数据。
// LegacySidecarName 仅用于兼容旧版本已写入网盘的 sidecar，新归位一律写 SidecarName。
const (
	SidecarName       = ".panshelve-metadata.json"
	LegacySidecarName = ".cmh-metadata.json"
)

// IsSidecarName 判断文件名是否为当前或历史元数据 sidecar。
func IsSidecarName(name string) bool {
	return name == SidecarName || name == LegacySidecarName
}

// Sidecar 描述存放在媒体文件夹中的元数据快照（全部来自 TMDB）。
type Sidecar struct {
	Title        string  `json:"title"`
	OriginalName string  `json:"originalName,omitempty"`
	Year         int     `json:"year,omitempty"`
	Overview     string  `json:"overview,omitempty"`
	PosterPath   string  `json:"posterPath,omitempty"`
	Rating       float64 `json:"rating,omitempty"`
	Genre        string  `json:"genre,omitempty"`
	Resolution   string  `json:"resolution,omitempty"`
	Source       string  `json:"source,omitempty"`
	TmdbID       int     `json:"tmdbId,omitempty"`
	Category     string  `json:"category,omitempty"`
	Scraped      bool    `json:"scraped"`
	ScrapedAt    string  `json:"scrapedAt,omitempty"`
}

// Valid 判断 sidecar 是否包含可用的刮削结果，避免把空文件或残缺文件当成权威元数据。
func (s *Sidecar) Valid() bool {
	if s == nil || !s.Scraped || strings.TrimSpace(s.Title) == "" {
		return false
	}
	return s.TmdbID > 0 || strings.TrimSpace(s.Overview) != "" || strings.TrimSpace(s.PosterPath) != ""
}

// EncodeSidecar 序列化元数据 sidecar，便于写入网盘同目录。
func EncodeSidecar(s Sidecar) ([]byte, error) {
	if s.ScrapedAt == "" {
		s.ScrapedAt = time.Now().Format(time.RFC3339)
	}
	return json.MarshalIndent(s, "", "  ")
}

// DecodeSidecar 解析网盘中的元数据 sidecar 内容。
func DecodeSidecar(raw []byte) (*Sidecar, error) {
	var s Sidecar
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// SidecarFromOrganizeInput 由已刮削的归位输入构造同目录元数据 sidecar。
// 仅在 TmdbOK 为 true（元数据确实来自 TMDB）时标记 scraped。
func SidecarFromOrganizeInput(in OrganizeInput, category string) Sidecar {
	return Sidecar{
		Title:        in.Title,
		OriginalName: in.OriginalName,
		Year:         in.Year,
		Overview:     in.Overview,
		PosterPath:   in.PosterPath,
		Rating:       in.Rating,
		Genre:        in.Genre,
		Resolution:   in.Tags.Resolution,
		Source:       in.Tags.Source,
		TmdbID:       in.TmdbID,
		Category:     category,
		Scraped:      in.TmdbOK,
		ScrapedAt:    time.Now().Format(time.RFC3339),
	}
}

// SidecarFromMediaItem 由媒体库条目构造同目录元数据 sidecar（用于重新刮削后覆盖更新）。
func SidecarFromMediaItem(it MediaItemSnapshot) Sidecar {
	return Sidecar{
		Title:        it.Title,
		OriginalName: it.OriginalName,
		Year:         it.Year,
		Overview:     it.Overview,
		PosterPath:   it.PosterPath,
		Rating:       it.Rating,
		Genre:        it.Genre,
		Resolution:   it.Resolution,
		Source:       it.Source,
		TmdbID:       it.TmdbID,
		Category:     it.Category,
		Scraped:      it.Scraped,
		ScrapedAt:    time.Now().Format(time.RFC3339),
	}
}

// MediaItemSnapshot 避免 metadata 包反向依赖 medialib，同时复用 sidecar 构造逻辑。
type MediaItemSnapshot struct {
	Category     string
	Title        string
	OriginalName string
	Year         int
	Overview     string
	PosterPath   string
	Rating       float64
	Genre        string
	Resolution   string
	Source       string
	TmdbID       int
	Scraped      bool
}
