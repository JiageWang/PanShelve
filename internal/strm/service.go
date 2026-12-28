package strm

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"panshelve/internal/core"
	"panshelve/internal/medialib"
)

// ServiceInfo 返回常驻 strm 服务的访问信息，供设置页与播放器直接读取。
// 播放列表地址携带访问令牌：持有该地址即可添加到 Emby / Jellyfin，重置令牌后旧地址失效。
func ServiceInfo(r *http.Request) map[string]any {
	base := BaseURL(r)
	token := url.QueryEscape(PlaylistToken())
	return map[string]any{
		"enabled":       Enabled(),
		"baseUrl":       base,
		"playUrl":       base + "/api/strm/play",
		"playlistUrl":   base + "/api/strm/playlist.m3u?t=" + token,
		"treeUrl":       base + "/api/strm/tree?t=" + token,
		"serviceUrl":    base + "/api/strm/service",
		"playlistToken": PlaylistToken(),
		"hint":          "将播放列表地址加入 Emby / Jellyfin（直播 M3U 或播放列表导入），媒体库变化后自动更新，无需重复导出 .strm 文件；该地址含访问令牌，请勿公开分享",
	}
}

// ServiceEntry 是 strm 常驻服务输出的一条可播放媒体记录。
type ServiceEntry struct {
	Title     string `json:"title"`
	Category  string `json:"category"`
	StrmPath  string `json:"strmPath"`
	FileName  string `json:"fileName"`
	URL       string `json:"url"`
	Size      int64  `json:"size"`
	AccountID int64  `json:"-"`
	FileID    string `json:"-"`
}

type serviceCache struct {
	entries []ServiceEntry
	exp     time.Time
}

var (
	serviceCacheMu sync.Mutex
	serviceCaches  = map[string]serviceCache{}
)

const serviceCacheTTL = 60 * time.Second

// ClearServiceCache 在账号凭据变更、媒体库变化时清空播放列表缓存，让新状态立即生效。
func ClearServiceCache() {
	serviceCacheMu.Lock()
	serviceCaches = map[string]serviceCache{}
	serviceCacheMu.Unlock()
}

// buildServiceEntries 按分类缓存媒体文件的「结构信息」，缓存键不含 baseURL；
// 播放地址在返回前按当前 baseURL 生成，避免不同 Host 请求反复触发全库网盘列举。
func buildServiceEntries(category string, scrapedOnly bool) ([]ServiceEntry, error) {
	key := fmt.Sprintf("%s|%v", category, scrapedOnly)
	serviceCacheMu.Lock()
	if c, ok := serviceCaches[key]; ok && time.Now().Before(c.exp) {
		serviceCacheMu.Unlock()
		return c.entries, nil
	}
	serviceCacheMu.Unlock()

	items, err := medialib.ListWith(category, "", scrapedOnly)
	if err != nil {
		return nil, err
	}
	out := []ServiceEntry{}
	for _, it := range items {
		entries, err := BuildPlan(it.CacheKey, 0, "")
		if err != nil {
			core.LogDebug("Strm", fmt.Sprintf("跳过媒体 %s: %v", it.Title, err))
			continue
		}
		for _, e := range entries {
			out = append(out, ServiceEntry{
				Title:     it.Title,
				Category:  it.Category,
				StrmPath:  e.StrmPath,
				FileName:  e.FileName,
				Size:      e.Size,
				AccountID: it.AccountID,
				FileID:    e.FileID,
			})
		}
	}
	serviceCacheMu.Lock()
	serviceCaches[key] = serviceCache{entries: out, exp: time.Now().Add(serviceCacheTTL)}
	serviceCacheMu.Unlock()
	return out, nil
}

func entriesWithBaseURL(entries []ServiceEntry, baseURL string) []ServiceEntry {
	out := make([]ServiceEntry, len(entries))
	for i, e := range entries {
		out[i] = e
		out[i].URL = PlayURL(baseURL, e.AccountID, e.FileID, e.FileName)
	}
	return out
}

// Playlist 实时生成 M3U 播放列表，地址长期稳定、随媒体库自动更新。
func Playlist(category string, scrapedOnly bool, baseURL string) (string, error) {
	entries, err := buildServiceEntries(category, scrapedOnly)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	for _, e := range entriesWithBaseURL(entries, baseURL) {
		label := e.Title
		if e.FileName != "" {
			label += " - " + e.FileName
		}
		label = strings.NewReplacer("\r", " ", "\n", " ", ",", "，").Replace(label)
		fmt.Fprintf(&b, "#EXTINF:-1,%s\n%s\n", label, e.URL)
	}
	return b.String(), nil
}

// Tree 返回按 Jellyfin 目录规范排列的全部可播放 strm 地址（JSON）。
func Tree(category string, scrapedOnly bool, baseURL string) (map[string]any, error) {
	entries, err := buildServiceEntries(category, scrapedOnly)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"baseUrl": baseURL,
		"count":   len(entries),
		"entries": entriesWithBaseURL(entries, baseURL),
	}, nil
}
