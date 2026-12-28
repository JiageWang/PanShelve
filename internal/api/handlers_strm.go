package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"panshelve/internal/auth"
	"panshelve/internal/strm"
)

// strmAccess 允许已登录用户，或持有播放列表访问令牌的播放器访问服务地址与清单；
// 无凭证时拒绝，避免全库片名与播放链接被未授权枚举。
func strmAccess(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := auth.Authenticate(r); ok || strm.VerifyPlaylistToken(r.URL.Query().Get("t")) {
			next(w, r)
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "缺少播放列表访问令牌，请在「设置 → strm 常驻服务」复制完整地址"})
	}
}

// strmEnabled 统一检查设置页的 strm 服务开关：关闭后所有播放/清单/导出接口立即停止。
func strmEnabled(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !strm.Enabled() {
			writeJSON(w, 403, map[string]any{"error": "strm 服务已在「设置 → strm 常驻服务」中关闭"})
			return
		}
		next(w, r)
	}
}

// handleStrmService 常驻服务入口：返回对外服务地址、播放列表地址与开关状态（需登录或持有访问令牌）。
func handleStrmService(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, strm.ServiceInfo(r))
}

// handleStrmPlaylist 按媒体库实时生成 M3U 播放列表，供 Emby / Jellyfin 长期订阅，无需导出 .strm 文件。
func handleStrmPlaylist(w http.ResponseWriter, r *http.Request) {
	category := r.URL.Query().Get("category")
	if category == "" {
		category = "all"
	}
	scrapedOnly := r.URL.Query().Get("scraped") != "0"
	data, err := strm.Playlist(category, scrapedOnly, strm.BaseURL(r))
	if err != nil {
		errResponse(w, err)
		return
	}
	w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=60")
	w.WriteHeader(200)
	_, _ = w.Write([]byte(data))
}

// handleStrmTree 返回按 Jellyfin 目录规范排列的全部 strm 地址清单。
func handleStrmTree(w http.ResponseWriter, r *http.Request) {
	category := r.URL.Query().Get("category")
	if category == "" {
		category = "all"
	}
	scrapedOnly := r.URL.Query().Get("scraped") != "0"
	data, err := strm.Tree(category, scrapedOnly, strm.BaseURL(r))
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, data)
}

// handleStrmPlay 免登录：.strm 文件内仅保存此稳定地址，播放器不会携带 Bearer 头。
// 通过 HMAC 签名限制为已授权的账号+文件，服务端实时换取网盘直链并透传 Range。
func handleStrmPlay(w http.ResponseWriter, r *http.Request) {
	accountID, err := strconv.ParseInt(r.URL.Query().Get("a"), 10, 64)
	if err != nil {
		http.Error(w, "invalid account", http.StatusForbidden)
		return
	}
	strm.Stream(w, r, accountID, r.URL.Query().Get("f"), r.URL.Query().Get("n"))
}

func handleStrmPlan(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	season := queryInt(r, "season", 0)
	entries, err := strm.BuildPlan(key, season, strm.BaseURL(r))
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"baseUrl": strm.BaseURL(r),
		"items":   entries,
	})
}

// handleStrmFile 导出单个 .strm 文件（仅允许导出属于该媒体库条目的文件）。
func handleStrmFile(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	season := queryInt(r, "season", 0)
	fileID := strings.TrimSpace(r.URL.Query().Get("file"))
	entries, err := strm.BuildPlan(key, season, strm.BaseURL(r))
	if err != nil {
		errResponse(w, err)
		return
	}
	var chosen *strm.Entry
	for i := range entries {
		if entries[i].FileID == fileID {
			chosen = &entries[i]
			break
		}
	}
	if chosen == nil {
		writeJSON(w, 404, map[string]any{"error": "该文件不属于当前媒体库条目"})
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(chosen.StrmName))
	_, _ = w.Write([]byte(chosen.URL + "\n"))
}

// handleStrmExport 按 Jellyfin 目录结构打包导出媒体库全部 .strm 文件（兼容旧用法）。
func handleStrmExport(w http.ResponseWriter, r *http.Request) {
	category := r.URL.Query().Get("category")
	if category == "" {
		category = "all"
	}
	scrapedOnly := r.URL.Query().Get("scraped") != "0"
	data, err := strm.ExportZip(category, scrapedOnly, strm.BaseURL(r))
	if err != nil {
		errResponse(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=panshelve-strm-%s.zip", category))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

// handleStrmPublish 将 .strm 文件写入网盘对应作品目录。
func handleStrmPublish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key    string `json:"key"`
		Season int    `json:"season"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求参数无效"})
		return
	}
	written, errs, err := strm.Publish(req.Key, req.Season, strm.BaseURL(r))
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"written": written, "errors": errs})
}

// handleStrmSync 手动触发本地 strm 目录同步，按当前命名规范刷新电影/剧集 .strm 文件树。
func handleStrmSync(w http.ResponseWriter, r *http.Request) {
	res, err := strm.SyncLocal(strm.BaseURL(r))
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// handleStrmSyncStatus 返回最近一次同步结果与当前本地目录配置。
func handleStrmSyncStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, strm.SyncStatus())
}
