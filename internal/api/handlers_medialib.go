package api

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/medialib"
	"panshelve/internal/pipeline"
	"panshelve/internal/strm"
)

func handleListMediaLibrary(w http.ResponseWriter, r *http.Request) {
	category := r.URL.Query().Get("category")
	keyword := strings.TrimSpace(r.URL.Query().Get("keyword"))
	// 默认仅展示刮削成功的媒体；scraped=0 时可选展示全部（含未刮削条目）。
	scrapedOnly := r.URL.Query().Get("scraped") != "0"
	items, err := medialib.ListWith(category, keyword, scrapedOnly)
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"items":     items,
		"counts":    medialib.Counts(scrapedOnly),
		"allCounts": medialib.Counts(false),
	})
}

func handleDeleteMediaLibrary(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("key"))
	if len(key) != 40 || strings.ContainsAny(key, "/\\.") {
		writeJSON(w, 400, map[string]any{"error": "无效的媒体库标识"})
		return
	}
	// 支持 ?season=N 仅删除剧集某一季目录
	if seasonStr := strings.TrimSpace(r.URL.Query().Get("season")); seasonStr != "" {
		season, err := strconv.Atoi(seasonStr)
		if err != nil || season <= 0 {
			writeJSON(w, 400, map[string]any{"error": "无效的季号"})
			return
		}
		it, err := medialib.Get(key)
		if err != nil {
			errResponse(w, err)
			return
		}
		if it == nil {
			writeJSON(w, 404, map[string]any{"error": "媒体库资源不存在"})
			return
		}
		deletedCloud, err := medialib.DeleteCloudSeason(it, season)
		if err != nil {
			writeJSON(w, 502, map[string]any{"error": fmt.Sprintf("同步删除网盘季目录失败: %v", err)})
			return
		}
		_, lastSeason, err := medialib.RemoveSeason(key, season)
		if err != nil {
			errResponse(w, err)
			return
		}
		if lastSeason {
			cacheFile := filepath.Join(config.C.DataDir, "medialib", "posters", key+".jpg")
			_ = os.Remove(cacheFile)
		}
		strm.ClearLinkCache(it.AccountID)
		core.Bus.Publish("medialib", map[string]any{"action": "season_deleted", "key": key, "title": it.Title, "season": season})
		writeJSON(w, 200, map[string]any{"ok": true, "deletedCloud": deletedCloud, "showRemoved": lastSeason})
		return
	}

	it, err := medialib.Get(key)
	if err != nil {
		errResponse(w, err)
		return
	}
	if it == nil {
		writeJSON(w, 404, map[string]any{"error": "媒体库资源不存在"})
		return
	}
	// 同步删除网盘中的对应作品目录/文件；失败时保留媒体库记录，便于用户重试
	deletedCloud, err := medialib.DeleteCloud(it)
	if err != nil {
		writeJSON(w, 502, map[string]any{"error": fmt.Sprintf("同步删除网盘资源失败（媒体库记录已保留，请重试）: %v", err)})
		return
	}
	// 清理本地海报缓存与媒体库记录
	if _, err := medialib.Delete(key); err != nil {
		errResponse(w, err)
		return
	}
	cacheFile := filepath.Join(config.C.DataDir, "medialib", "posters", key+".jpg")
	_ = os.Remove(cacheFile)
	strm.ClearLinkCache(it.AccountID)
	core.Bus.Publish("medialib", map[string]any{"action": "deleted", "key": key, "title": it.Title})
	writeJSON(w, 200, map[string]any{"ok": true, "deletedCloud": deletedCloud})
}

func handleScanMediaLibrary(w http.ResponseWriter, r *http.Request) {
	force := r.URL.Query().Get("force") == "1"
	result, err := medialib.ScanContext(r.Context(), force)
	if err != nil {
		core.Bus.Publish("medialib", map[string]any{"action": "scan_complete", "error": err.Error()})
		errResponse(w, err)
		return
	}
	core.Bus.Publish("medialib", map[string]any{"action": "scan_complete", "result": result})
	writeJSON(w, 200, result)
}

// handleMediaPoster 代理 TMDB 海报并缓存到本地，供 <img> 直接使用（无需 Bearer 头）。
// key 为不可猜测的缓存键（SHA1），仅允许读取已缓存的 TMDB posterPath，避免任意 URL 代理。
func handleMediaPoster(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if len(key) != 40 || strings.ContainsAny(key, "/\\.") {
		http.NotFound(w, r)
		return
	}
	posterPath, err := medialib.PosterPath(key)
	if err != nil || posterPath == "" {
		http.NotFound(w, r)
		return
	}
	// 仅允许 TMDB 相对路径或严格的豆瓣 / TMDB 图片域名，避免任意 URL 代理
	var target string
	var headers map[string]string
	switch {
	case strings.HasPrefix(posterPath, "/") && !strings.HasPrefix(posterPath, "//") && tmdbPosterPath.MatchString(posterPath):
		target = "https://image.tmdb.org/t/p/w500" + posterPath
	case isDoubanImageURL(posterPath):
		target = posterPath
		headers = map[string]string{"Referer": "https://movie.douban.com/"}
	case isTMDBImageURL(posterPath):
		target = posterPath
	default:
		http.NotFound(w, r)
		return
	}
	cacheDir := filepath.Join(config.C.DataDir, "medialib", "posters")
	_ = os.MkdirAll(cacheDir, 0o755)
	cacheFile := filepath.Join(cacheDir, key+".jpg")
	if data, err := os.ReadFile(cacheFile); err == nil && len(data) > 0 {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(data)
		return
	}
	res, err := core.DoRequestProxied("GET", target, headers, nil, 15*time.Second)
	if err != nil || res.Status != 200 || len(res.RawBody) < 100 {
		http.NotFound(w, r)
		return
	}
	_ = os.WriteFile(cacheFile, res.RawBody, 0o644)
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(res.RawBody)
}

// handleLocalPathPreview 预览媒体库作品按根目录映射后的本地目标地址（只读，不写盘）。
func handleLocalPathPreview(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	season := queryInt(r, "season", 0)
	preview, err := strm.LocalPreviewByKey(key, season)
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, preview)
}

// handleSaveLocal 创建一条本地下载任务：按网盘目录结构与原始文件名把作品（或某一季）
// 下载到映射的本地目录，进度由任务队列实时维护。
func handleSaveLocal(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key    string `json:"key"`
		Season int    `json:"season"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求参数无效"})
		return
	}
	if len(strings.TrimSpace(req.Key)) != 40 || strings.ContainsAny(req.Key, "/\\.") {
		writeJSON(w, 400, map[string]any{"error": "无效的媒体库标识"})
		return
	}
	job, err := pipeline.EnqueueLocalDownload(req.Key, req.Season)
	if err != nil {
		errResponse(w, err)
		return
	}
	core.Bus.Publish("medialib", map[string]any{
		"action": "save_local_queued", "key": req.Key, "season": req.Season, "jobId": job.ID,
	})
	writeJSON(w, 200, map[string]any{"ok": true, "job": job})
}

func isDoubanImageURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return strings.HasPrefix(host, "img") && strings.HasSuffix(host, ".doubanio.com")
}

func isTMDBImageURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	return strings.EqualFold(u.Hostname(), "image.tmdb.org") && strings.HasPrefix(u.Path, "/t/p/")
}
