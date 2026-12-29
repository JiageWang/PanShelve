package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/metadata"
	"panshelve/internal/models"
	"panshelve/internal/pipeline"
	"panshelve/internal/sources"
)

func handleListChannels(w http.ResponseWriter, r *http.Request) {
	list, err := sources.ListChannels()
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	ch, err := sources.CreateChannel(req.Name, req.URL)
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 201, ch)
}

func handleImportChannels(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, 5<<20))
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		writeJSON(w, 400, map[string]any{"error": "请求内容为空"})
		return
	}
	trimmed := bytes.TrimLeft(bytes.TrimSpace(raw), "\xef\xbb\xbf")
	content := ""
	if len(trimmed) > 0 && trimmed[0] == '[' {
		content = string(trimmed)
	} else {
		var req struct {
			Content  string          `json:"content"`
			Channels json.RawMessage `json:"channels"`
		}
		if err := json.Unmarshal(trimmed, &req); err != nil {
			writeJSON(w, 400, map[string]any{"error": "JSON 格式错误：" + err.Error()})
			return
		}
		if strings.TrimSpace(req.Content) != "" {
			content = req.Content
		} else if len(req.Channels) > 0 {
			content = string(req.Channels)
		} else {
			writeJSON(w, 400, map[string]any{"error": "缺少频道 JSON 内容"})
			return
		}
	}
	res, err := sources.ImportChannels(content)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, res)
}

func handleUpdateChannel(w http.ResponseWriter, r *http.Request) {
	var patch map[string]any
	if err := readJSON(r, &patch); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	ch, err := sources.UpdateChannel(pathID(r), patch)
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, ch)
}

func handleDeleteChannel(w http.ResponseWriter, r *http.Request) {
	if err := sources.DeleteChannel(pathID(r)); err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func handleScanChannels(w http.ResponseWriter, r *http.Request) {
	found, inserted, errs := sources.ScanAllChannels()
	writeJSON(w, 200, map[string]any{"found": found, "inserted": inserted, "errors": errs})
}

func handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	online := q.Get("online") != "false"
	items, meta, err := sources.SearchResourcesWithMeta(r.Context(), sources.SearchParams{
		Keyword:     strings.TrimSpace(q.Get("keyword")),
		MediaType:   models.MediaType(q.Get("mediaType")),
		ChannelID:   int64(queryInt(r, "channelId", 0)),
		Limit:       queryInt(r, "limit", 200),
		Online:      online,
		Drives:      queryList(q, "driveType"),
		Resolutions: queryList(q, "resolution"),
		Sources:     queryList(q, "source"),
		Languages:   queryList(q, "language"),
		HDR:         queryList(q, "hdr"),
		MinScore:    queryInt(r, "minScore", 0),
		MinSizeMB:   queryInt(r, "minSizeMB", 0),
		MaxSizeGB:   queryInt(r, "maxSizeGB", 0),
		Sort:        q.Get("sort"),
	})
	if err != nil {
		errResponse(w, err)
		return
	}
	if meta.TimedOut || (meta.ChannelsTotal > 0 && meta.ChannelsFailed == meta.ChannelsTotal) {
		w.Header().Set("X-Search-Timed-Out", "1")
		var msg string
		if meta.ChannelsTotal > 0 && meta.ChannelsFailed == meta.ChannelsTotal {
			msg = fmt.Sprintf("全部 %d 个订阅频道均无法访问（通常是网络无法直连 Telegram 或未配置代理）。请在「设置」中启用并填写可用代理（如 http://127.0.0.1:7890），或关闭「在线抓取订阅频道」仅查本地索引。",
				meta.ChannelsTotal)
		} else {
			msg = fmt.Sprintf("搜索超时（超过 %d 秒），已返回已获取的结果：%d/%d 个频道成功。请检查网络或代理配置，或关闭「在线抓取订阅频道」仅查本地索引。",
				int(sources.OnlineSearchTimeout.Seconds()), meta.ChannelsSucceeded, meta.ChannelsTotal)
		}
		w.Header().Set("X-Search-Message", url.QueryEscape(msg))
	}
	writeJSON(w, 200, items)
}

// handleSearchStream 以 SSE 实时推送搜索结果：本地索引先出，在线频道逐个追加，
// 客户端关闭连接（点「停止搜索」）即通过 request context 中断在途抓取。
func handleSearchStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]any{"error": "streaming unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)

	q := r.URL.Query()
	params := sources.SearchParams{
		Keyword:     strings.TrimSpace(q.Get("keyword")),
		MediaType:   models.MediaType(q.Get("mediaType")),
		ChannelID:   int64(queryInt(r, "channelId", 0)),
		Limit:       queryInt(r, "limit", 200),
		Online:      q.Get("online") != "false",
		Drives:      queryList(q, "driveType"),
		Resolutions: queryList(q, "resolution"),
		Sources:     queryList(q, "source"),
		Languages:   queryList(q, "language"),
		HDR:         queryList(q, "hdr"),
		MinScore:    queryInt(r, "minScore", 0),
		MinSizeMB:   queryInt(r, "minSizeMB", 0),
		MaxSizeGB:   queryInt(r, "maxSizeGB", 0),
		Sort:        q.Get("sort"),
	}
	emit := func(chunk sources.StreamChunk) {
		if r.Context().Err() != nil {
			return
		}
		b, err := json.Marshal(chunk)
		if err != nil {
			return
		}
		if _, err := w.Write(append([]byte("event: chunk\ndata: "), append(b, '\n', '\n')...)); err != nil {
			return
		}
		flusher.Flush()
	}
	if err := sources.StreamSearch(r.Context(), params, emit); err != nil {
		b, _ := json.Marshal(sources.StreamChunk{Type: "done", Message: err.Error()})
		_, _ = w.Write(append([]byte("event: chunk\ndata: "), append(b, '\n', '\n')...))
		flusher.Flush()
	}
}

func queryList(q url.Values, key string) []string {
	out := []string{}
	for _, raw := range q[key] {
		for _, item := range strings.Split(raw, ",") {
			if v := strings.TrimSpace(item); v != "" {
				out = append(out, v)
			}
		}
	}
	return out
}

func handleParseLinks(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	items, err := sources.ParseManualLinks(req.Text)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, items)
}

// handleParseShare 接收单条网盘分享地址，直读分享内容并返回入库后的资源，
// 前端据此立即进入常规转存预览流程。
func handleParseShare(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	res, err := sources.ResolveShareURL(req.URL)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, res)
}

func handleListResources(w http.ResponseWriter, r *http.Request) {
	items, err := sources.SearchResources(sources.SearchParams{
		Keyword:   strings.TrimSpace(r.URL.Query().Get("keyword")),
		MediaType: models.MediaType(r.URL.Query().Get("mediaType")),
		Limit:     queryInt(r, "limit", 200),
		Online:    false,
	})
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, items)
}

func handleTmdbSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	media := q.Get("type")
	if media != "tv" {
		media = "movie"
	}
	items := metadata.SearchTmdb(q.Get("title"), media, queryInt(r, "year", 0))
	writeJSON(w, 200, items)
}

// handleTmdbCandidates 供转存弹窗手动指定标题时拉取可确认的元数据候选。
func handleTmdbCandidates(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	title := strings.TrimSpace(q.Get("title"))
	if title == "" {
		writeJSON(w, 400, map[string]any{"error": "请输入要查询的标题"})
		return
	}
	typ := q.Get("type")
	if typ != "tv" && typ != "movie" {
		typ = "movie"
	}
	year := queryInt(r, "year", 0)
	if db.GetSettings().TMDB.APIKey == "" {
		writeJSON(w, 400, map[string]any{"error": "未配置 TMDB API Key，请先在「设置」中填写"})
		return
	}
	writeJSON(w, 200, map[string]any{"items": metadata.SearchTmdbCandidates(title, typ, year)})
}

var tmdbPosterPath = regexp.MustCompile(`^/[A-Za-z0-9_-]+\.(?:jpg|png|webp)$`)

// handleTmdbPoster 代理 TMDB 海报，只允许官方相对路径，避免任意 URL 代理。
func handleTmdbPoster(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if !tmdbPosterPath.MatchString(path) {
		http.NotFound(w, r)
		return
	}
	res, err := core.DoRequestProxied("GET", "https://image.tmdb.org/t/p/w185"+path, nil, nil, 10*time.Second)
	if err != nil || res.Status >= 400 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(res.RawBody)
}

func handleListJobs(w http.ResponseWriter, r *http.Request) {
	jobs, err := pipeline.ListJobs(r.URL.Query().Get("status"), queryInt(r, "limit", 100))
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, jobs)
}

func handleJobPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceID      int64    `json:"resourceId"`
		AccountID       int64    `json:"accountId"`
		MediaType       string   `json:"mediaType"`
		AllSeasons      bool     `json:"allSeasons"`
		Seasons         []int    `json:"seasons"`
		SelectedFileIDs []string `json:"selectedFileIDs"`
		ChosenFileID    string   `json:"chosenFileID"`
		ManualTitle     string   `json:"manualTitle"`
		TmdbID          int      `json:"tmdbId"`
	}
	if err := readJSON(r, &req); err != nil || req.ResourceID <= 0 {
		writeJSON(w, 400, map[string]any{"error": "缺少资源 ID"})
		return
	}
	sel := &pipeline.TransferSelection{
		MediaType:       req.MediaType,
		AllSeasons:      req.AllSeasons,
		Seasons:         req.Seasons,
		SelectedFileIDs: req.SelectedFileIDs,
		ChosenFileID:    req.ChosenFileID,
		ManualTitle:     strings.TrimSpace(req.ManualTitle),
		TmdbID:          req.TmdbID,
	}
	preview, err := pipeline.PreviewJob(req.ResourceID, req.AccountID, sel)
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, preview)
}

func handleCreateJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceID      int64          `json:"resourceId"`
		AccountID       int64          `json:"accountId"`
		TargetDir       string         `json:"targetDir"`
		ShareURL        string         `json:"shareUrl"`
		Title           string         `json:"title"`
		MediaType       string         `json:"mediaType"`
		Passcode        string         `json:"passcode"`
		Query           string         `json:"query"`
		ChosenFile      map[string]any `json:"chosenFile"`
		ChosenFileID    string         `json:"chosenFileID"`
		AllSeasons      bool           `json:"allSeasons"`
		Seasons         []int          `json:"seasons"`
		SelectedFileIDs []string       `json:"selectedFileIDs"`
		Confirmed       bool           `json:"confirmed"`
		ManualTitle     string         `json:"manualTitle"`
		TmdbID          int            `json:"tmdbId"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	payload := map[string]any{
		"targetDir": req.TargetDir, "shareUrl": req.ShareURL,
		"title": req.Title, "mediaType": req.MediaType, "passcode": req.Passcode, "query": req.Query,
	}
	if req.ManualTitle != "" {
		payload["manualTitle"] = strings.TrimSpace(req.ManualTitle)
	}
	if req.TmdbID > 0 {
		payload["tmdbId"] = req.TmdbID
	}
	if len(req.ChosenFile) > 0 {
		payload["chosenFile"] = req.ChosenFile
	}
	if req.ChosenFileID != "" {
		payload["chosenFileID"] = req.ChosenFileID
	}
	if req.AllSeasons {
		payload["allSeasons"] = true
	}
	if len(req.Seasons) > 0 {
		payload["seasons"] = req.Seasons
	}
	if len(req.SelectedFileIDs) > 0 {
		payload["selectedFileIDs"] = req.SelectedFileIDs
	}
	if req.Confirmed {
		payload["confirmed"] = true
	}
	job, err := pipeline.EnqueueJob("download", req.ResourceID, req.AccountID, payload)
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 201, job)
}

func handleRetryJob(w http.ResponseWriter, r *http.Request) {
	// 重试只更改原任务状态，不新建记录；超过最大失败次数则拒绝。
	job, err := pipeline.RetryJob(pathID(r))
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, job)
}

func handleResumeJob(w http.ResponseWriter, r *http.Request) {
	// 从任务中断的阶段继续执行，保留检查点与原始任务记录。
	job, err := pipeline.ResumeJob(pathID(r))
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, job)
}

func handlePauseJob(w http.ResponseWriter, r *http.Request) {
	// 暂停运行中的任务，保留已下载的文件与进度，供后续断点续传。
	job, err := pipeline.PauseJob(pathID(r))
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, job)
}

func handleDeleteJob(w http.ResponseWriter, r *http.Request) {
	// 删除任务并同步删除网盘对应文件与目录。
	if err := pipeline.DeleteJob(pathID(r)); err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func handleListLogs(w http.ResponseWriter, r *http.Request) {
	limit := queryInt(r, "limit", 100)
	if limit > 500 {
		limit = 500
	}
	core.FlushLogs()
	rows, err := db.DB.Query("SELECT id, level, module, message, detail_json, created_at FROM logs ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		errResponse(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var level, module, msg, created string
		var detail *string
		if err := rows.Scan(&id, &level, &module, &msg, &detail, &created); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"id": id, "level": level, "module": module, "message": msg, "detail": detail, "createdAt": created,
		})
	}
	writeJSON(w, 200, out)
}
