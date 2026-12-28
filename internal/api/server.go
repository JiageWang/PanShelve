package api

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"panshelve/internal/auth"
	"panshelve/internal/authhelper"
	"panshelve/internal/config"
	"panshelve/internal/core"
)

func NewHandler(staticFS fs.FS) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "time": core.NowISO(), "sseClients": core.Bus.ClientCount()})
	})
	mux.HandleFunc("POST /api/auth/login", handleLogin)
	mux.HandleFunc("POST /api/auth/logout", handleLogout)

	guard := auth.Middleware
	// SSE 走 EventSource，同域请求自动携带登录 Cookie（panshelve_token），
	// 统一经过鉴权，避免未授权来源订阅全局日志与任务事件。
	mux.HandleFunc("GET /api/events", guard(handleSSE))
	mux.HandleFunc("POST /api/auth/password", guard(handleChangePassword))
	mux.HandleFunc("GET /api/settings", guard(handleGetSettings))
	mux.HandleFunc("PUT /api/settings", guard(handleSaveSettings))
	mux.HandleFunc("GET /api/settings/naming/presets", guard(handleNamingPresets))
	mux.HandleFunc("POST /api/settings/naming/preview", guard(handleNamingPreview))
	mux.HandleFunc("POST /api/proxy/test", guard(handleProxyTest))

	mux.HandleFunc("GET /api/drives", guard(handleListDrives))
	mux.HandleFunc("POST /api/drives", guard(handleCreateDrive))
	mux.HandleFunc("POST /api/drives/{id}/check", guard(handleCheckDrive))
	mux.HandleFunc("PUT /api/drives/{id}/credentials", guard(handleUpdateDriveCredentials))
	mux.HandleFunc("DELETE /api/drives/{id}", guard(handleDeleteDrive))

	// 三种登录方式：浏览器自动获取、扫码登录、手动输入 Token/Cookie
	mux.HandleFunc("POST /api/auth/browser/auto", guard(handleBrowserAuto))
	mux.HandleFunc("POST /api/auth/browser/window", guard(handleBrowserWindowStart))
	mux.HandleFunc("GET /api/auth/browser/window/{id}", guard(handleBrowserWindowStatus))
	mux.HandleFunc("POST /api/auth/qr/start", guard(handleServerQRStart))
	mux.HandleFunc("GET /api/auth/qr/{id}", guard(handleServerQRStatus))
	mux.HandleFunc("/auth/qr/", guard(authhelper.HandleServerQRPage))

	mux.HandleFunc("GET /api/channels", guard(handleListChannels))
	mux.HandleFunc("POST /api/channels", guard(handleCreateChannel))
	mux.HandleFunc("POST /api/channels/import", guard(handleImportChannels))
	mux.HandleFunc("PUT /api/channels/{id}", guard(handleUpdateChannel))
	mux.HandleFunc("DELETE /api/channels/{id}", guard(handleDeleteChannel))
	mux.HandleFunc("POST /api/channels/scan", guard(handleScanChannels))

	mux.HandleFunc("GET /api/search", guard(handleSearch))
	mux.HandleFunc("GET /api/search/stream", guard(handleSearchStream))
	mux.HandleFunc("POST /api/search/parse", guard(handleParseLinks))
	mux.HandleFunc("POST /api/search/parse-share", guard(handleParseShare))
	mux.HandleFunc("GET /api/resources", guard(handleListResources))
	mux.HandleFunc("GET /api/tmdb/search", guard(handleTmdbSearch))
	mux.HandleFunc("GET /api/tmdb/candidates", guard(handleTmdbCandidates))
	mux.HandleFunc("GET /api/tmdb/poster", guard(handleTmdbPoster))

	mux.HandleFunc("GET /api/jobs", guard(handleListJobs))
	mux.HandleFunc("POST /api/jobs", guard(handleCreateJob))
	mux.HandleFunc("POST /api/jobs/preview", guard(handleJobPreview))
	mux.HandleFunc("POST /api/jobs/{id}/retry", guard(handleRetryJob))
	mux.HandleFunc("POST /api/jobs/{id}/resume", guard(handleResumeJob))
	mux.HandleFunc("POST /api/jobs/{id}/pause", guard(handlePauseJob))
	mux.HandleFunc("DELETE /api/jobs/{id}", guard(handleDeleteJob))

	mux.HandleFunc("GET /api/medialib", guard(handleListMediaLibrary))
	mux.HandleFunc("POST /api/medialib/scan", guard(handleScanMediaLibrary))
	mux.HandleFunc("DELETE /api/medialib/{key}", guard(handleDeleteMediaLibrary))
	mux.HandleFunc("GET /api/medialib/poster", guard(handleMediaPoster))
	mux.HandleFunc("GET /api/medialib/local-preview", guard(handleLocalPathPreview))
	mux.HandleFunc("POST /api/medialib/save-local", guard(handleSaveLocal))

	// strm 常驻服务：提供长期可访问的服务地址与播放列表，由设置页开关统一控制；
	// 播放地址免登录（带 HMAC 签名），清单/服务信息需登录或播放列表访问令牌，导出/写入需登录。
	mux.HandleFunc("GET /api/strm/service", strmAccess(handleStrmService))
	mux.HandleFunc("GET /api/strm/playlist.m3u", strmEnabled(strmAccess(handleStrmPlaylist)))
	mux.HandleFunc("GET /api/strm/tree", strmEnabled(strmAccess(handleStrmTree)))
	mux.HandleFunc("GET /api/strm/play", strmEnabled(handleStrmPlay))
	mux.HandleFunc("GET /api/strm/plan", guard(strmEnabled(handleStrmPlan)))
	mux.HandleFunc("GET /api/strm/file", guard(strmEnabled(handleStrmFile)))
	mux.HandleFunc("GET /api/strm/export", guard(strmEnabled(handleStrmExport)))
	mux.HandleFunc("POST /api/strm/publish", guard(strmEnabled(handleStrmPublish)))
	mux.HandleFunc("POST /api/strm/sync", guard(handleStrmSync))
	mux.HandleFunc("GET /api/strm/sync/status", guard(handleStrmSyncStatus))

	mux.HandleFunc("GET /api/logs", guard(handleListLogs))

	// 内嵌前端与浏览器授权助手静态文件
	mux.Handle("/", spaHandler(staticFS))

	return withCORS(withRecover(mux))
}

// withCORS 收敛跨域策略：仅允许同源（含反向代理后的同源）与 CORS_ORIGINS 显式配置的来源。
func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimRight(r.Header.Get("Origin"), "/")
		if origin != "" {
			scheme := "http"
			if r.TLS != nil || (config.C.TrustProxyHeaders && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")) {
				scheme = "https"
			}
			self := scheme + "://" + r.Host
			allowed := origin == self
			for _, o := range config.C.CORSOrigins {
				if origin == o {
					allowed = true
					break
				}
			}
			if allowed {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				slog.Error("request panic", "path", r.URL.Path, "panic", v)
				writeJSON(w, 500, map[string]any{"error": "服务器内部错误"})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func spaHandler(dist fs.FS) http.HandlerFunc {
	fileServer := http.FileServer(http.FS(dist))
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSON(w, 404, map[string]any{"error": "接口不存在"})
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if st, err := fs.Stat(dist, p); err == nil && !st.IsDir() {
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		if data, err := fs.ReadFile(dist, "index.html"); err == nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("PanShelve API 已启动。"))
	}
}

func handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]any{"error": "streaming unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	ch, remove := core.Bus.AddClient()
	defer remove()
	_, _ = w.Write([]byte("event: connected\ndata: {\"ok\":true}\n\n"))
	flusher.Flush()
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case frame := <-ch:
			_, _ = w.Write(frame)
			flusher.Flush()
		case <-ticker.C:
			_, _ = w.Write([]byte(": ping\n\n"))
			flusher.Flush()
		}
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// maxRequestBodyBytes 限制 JSON 请求体上限，避免超大请求耗尽内存。
const maxRequestBodyBytes = 2 << 20

func readJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	data, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxRequestBodyBytes {
		return fmt.Errorf("请求体超过 %d MB 上限", maxRequestBodyBytes>>20)
	}
	return json.Unmarshal(data, dst)
}

func pathID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id
}

func queryInt(r *http.Request, key string, def int) int {
	if v := r.URL.Query().Get(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// sensitiveDetailMarkers 为可能泄露上游接口、本地路径或凭据的错误文本特征。
// 命中时客户端只收到通用提示，原始错误仍完整写入系统日志供排查。
var sensitiveDetailMarkers = []string{
	"http://", "https://", "dial tcp", "read tcp", "cookie", "token",
	"secret", "illegal text", "inner error", "bad parameter",
	"/data/", "c:\\", "json:", "parse error",
}

func errResponse(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	raw := err.Error()
	code := 400
	if strings.Contains(raw, "不存在") {
		code = 404
	}
	msg := raw
	if safe, ok := err.(interface{ UserMessage() string }); ok {
		msg = safe.UserMessage()
	} else {
		lower := strings.ToLower(raw)
		for _, marker := range sensitiveDetailMarkers {
			if strings.Contains(lower, marker) {
				msg = "操作失败，请查看系统日志获取详情"
				break
			}
		}
	}
	core.LogWarn("API", raw)
	writeJSON(w, code, map[string]any{"error": msg})
}
