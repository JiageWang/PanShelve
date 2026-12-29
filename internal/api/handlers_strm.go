package api

import (
	"net/http"
	"strconv"

	"panshelve/internal/strm"
)

// strmEnabled 统一检查设置页的 strm 开关：关闭后播放接口与本地目录同步立即停止。
func strmEnabled(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !strm.Enabled() {
			writeJSON(w, 403, map[string]any{"error": "strm 服务已在「设置 → strm 本地目录」中关闭"})
			return
		}
		next(w, r)
	}
}

// handleStrmPlay 免登录：.strm 文件内仅保存此稳定地址，播放器不会携带 Bearer 头。
// 通过 HMAC 签名限制为已授权的账号+文件，服务端实时换取网盘直链并透传 Range（支持拖动进度）。
func handleStrmPlay(w http.ResponseWriter, r *http.Request) {
	accountID, err := strconv.ParseInt(r.URL.Query().Get("a"), 10, 64)
	if err != nil {
		http.Error(w, "invalid account", http.StatusForbidden)
		return
	}
	strm.Stream(w, r, accountID, r.URL.Query().Get("f"), r.URL.Query().Get("n"))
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
