package drives

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"

	"panshelve/internal/core"
)

type quarkAdapter struct{}

var (
	quarkAPI        = "https://drive-pc.quark.cn/1/clouddrive"
	quarkPreviewAPI = "https://drive.quark.cn/1/clouddrive/share/sharepage/rich_text/preview"
)

// quarkDesktopUA 为夸克桌面客户端 UA；/file/download 对大文件（>100 MiB）会按 UA 判定身份，
// 使用网页 UA 会恒返回 23018 download file size limit，必须使用桌面客户端 UA。
const quarkDesktopUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) quark-cloud-drive/2.5.20 Chrome/100.0.4896.160 Electron/18.3.5.4-b478491100 Safari/537.36 Channel/pckk_other_ch"

func quarkDownloadEndpoint() string {
	if strings.HasPrefix(quarkAPI, "https://drive-pc.quark.cn") {
		// 大文件直链必须走 drive.quark.cn，且只带 pr/fr，不得附加 __t/__dt 等参数
		return "https://drive.quark.cn/1/clouddrive/file/download?pr=ucpro&fr=pc"
	}
	return quarkAPI + "/file/download?pr=ucpro&fr=pc"
}

var reQuark = regexp.MustCompile(`pan\.quark\.cn/s/([A-Za-z0-9]+)`)
var reQuarkPass = regexp.MustCompile(`[?&](?:pwd|passcode)=([A-Za-z0-9]+)`)

// 夸克分享页地址常带 #/list/share/<fid>，指向分享内的某个目录或文件。
var reQuarkSubDir = regexp.MustCompile(`#/list/share/([A-Za-z0-9_-]+)`)

func (a *quarkAdapter) Type() DriveType { return Quark }

func (a *quarkAdapter) ParseShareUrl(raw string) *ShareParseResult {
	u, code, ok := parseShareURL(raw, reQuark)
	if !ok {
		return nil
	}
	p := ""
	if pm := reQuarkPass.FindStringSubmatch(u); len(pm) >= 2 {
		p = pm[1]
	}
	res := &ShareParseResult{Drive: Quark, ShareCode: code, Passcode: p, URL: u}
	if pm := reQuarkSubDir.FindStringSubmatch(u); len(pm) >= 2 {
		res.Extra = map[string]string{"pdir_fid": pm[1]}
	}
	return res
}

// quarkQuery 构造夸克 Web 端通用查询参数（pr=ucpro&fr=pc 固定）。
func quarkQuery(pairs ...string) url.Values {
	q := url.Values{}
	q.Set("pr", "ucpro")
	q.Set("fr", "pc")
	for i := 0; i+1 < len(pairs); i += 2 {
		q.Set(pairs[i], pairs[i+1])
	}
	return q
}

func (a *quarkAdapter) headers(creds Credentials, stoken string) map[string]string {
	h := mergeHeaders(creds.CookieHeader(), map[string]string{
		"Referer": "https://pan.quark.cn/", "Origin": "https://pan.quark.cn",
	})
	if stoken != "" {
		h["stoken"] = stoken
	}
	return h
}

// callRaw 返回夸克完整响应（含 data 原始类型），并在登录态过期时自动续签重试一次。
func (a *quarkAdapter) callRaw(method, path string, params url.Values, payload any, creds Credentials, stoken string, timeout time.Duration) (map[string]any, error) {
	m, err := a.requestQuark(method, path, params, payload, creds, stoken, timeout)
	if err == nil {
		return m, nil
	}
	var de *DriveError
	if !errors.As(err, &de) || !quarkAuthExpired(de.Status, map[string]any{"code": de.Code, "message": de.Msg}) {
		return nil, err
	}
	// 短期 __puus 过期时先用长效 __pus 免扫码续签，再重试一次。
	refreshed, rerr := quarkRenewByPUS(creds)
	if rerr != nil {
		return nil, err
	}
	return a.requestQuark(method, path, params, payload, refreshed, stoken, timeout)
}

func (a *quarkAdapter) call(method, path string, params url.Values, payload any, creds Credentials, stoken string, timeout time.Duration) (map[string]any, error) {
	m, err := a.callRaw(method, path, params, payload, creds, stoken, timeout)
	if err != nil {
		return nil, err
	}
	return asMap(m["data"]), nil
}

func (a *quarkAdapter) callOnce(method, path string, params url.Values, payload any, creds Credentials, stoken string, timeout time.Duration) (map[string]any, error) {
	m, err := a.requestQuark(method, path, params, payload, creds, stoken, timeout)
	if err != nil {
		return nil, err
	}
	return asMap(m["data"]), nil
}

func (a *quarkAdapter) requestQuark(method, path string, params url.Values, payload any, creds Credentials, stoken string, timeout time.Duration) (map[string]any, error) {
	target := quarkAPI + path
	if len(params) > 0 {
		target += "?" + params.Encode()
	}
	var body []byte
	h := a.headers(creds, stoken)
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = b
		h["Content-Type"] = "application/json"
	}
	res, err := core.DoRequest(method, target, h, body, timeout)
	if err != nil {
		return nil, err
	}
	m, err := decodeResp(res)
	if err != nil {
		return nil, &DriveError{Msg: err.Error(), Drive: Quark, Status: res.Status}
	}
	observeQuarkCookies(creds, res.Header.Values("Set-Cookie"))
	if quarkAuthExpired(res.Status, m) {
		return nil, &DriveError{
			Msg:   firstNonEmpty(html.UnescapeString(asStr(m["message"])), "夸克登录态已失效，请重新扫码"),
			Drive: Quark, Code: asStr(m["code"]), Status: res.Status,
		}
	}
	// HTTP 非 2xx 时 Spring 错误体不含 code 字段，不能靠 asInt64(nil)==0 误判为成功。
	if res.Status < 200 || res.Status >= 300 {
		msg := html.UnescapeString(firstNonEmpty(asStr(m["message"]), asStr(m["error"])))
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", res.Status)
		}
		return nil, &DriveError{Msg: fmt.Sprintf("夸克接口返回 HTTP %d：%s", res.Status, msg),
			Drive: Quark, Code: asStr(m["code"]), Status: res.Status}
	}
	if code := asInt64(m["code"]); code != 0 && code != 200 {
		return nil, &DriveError{Msg: html.UnescapeString(asStr(m["message"])),
			Drive: Quark, Code: asStr(m["code"]), Status: res.Status}
	}
	return m, nil
}

const (
	quarkShareMaxDepth = 4   // 分享目录树最大递归深度，防止异常深层目录拖垮解析
	quarkShareMaxFiles = 500 // 单次分享最多收集的文件条目
	quarkTaskMaxWait   = 45 * time.Second
)

func (a *quarkAdapter) GetShareInfo(share *ShareParseResult, creds Credentials) (*ShareInfo, error) {
	tokenData, err := a.call("POST", "/share/sharepage/token?pr=ucpro&fr=pc", nil, map[string]any{
		"purl": share.ShareCode, "pwd_id": share.ShareCode, "passcode": share.Passcode,
		"support_visit_limit_private_share": true,
	}, creds, "", 0)
	if err != nil {
		return nil, err
	}
	stoken := asStr(tokenData["stoken"])
	if stoken == "" {
		return nil, &DriveError{Msg: "夸克未返回 stoken，提取码可能错误或链接已失效", Drive: Quark}
	}
	rootFid := "0"
	if share.Extra != nil && strings.TrimSpace(share.Extra["pdir_fid"]) != "" {
		rootFid = strings.TrimSpace(share.Extra["pdir_fid"])
	}
	info := &ShareInfo{
		Drive: Quark, ShareCode: share.ShareCode, Passcode: share.Passcode, Stoken: stoken,
		RootFileID: rootFid, Files: []ShareFile{}, FidTokens: map[string]string{}, Extra: map[string]string{},
	}
	for k, v := range share.Extra {
		info.Extra[k] = v
	}
	budget := quarkShareMaxFiles
	title, err := a.walkShareDir(info, creds, rootFid, "", 0, &budget)
	if err != nil {
		return nil, err
	}
	// 片段里的 fid 可能是单个文件而非目录，此时回退到分享根目录，保证仍能列出候选文件。
	if len(info.Files) == 0 && rootFid != "0" {
		info.RootFileID = "0"
		info.Files = []ShareFile{}
		info.FidTokens = map[string]string{}
		budget = quarkShareMaxFiles
		title, err = a.walkShareDir(info, creds, "0", "", 0, &budget)
		if err != nil {
			return nil, err
		}
	}
	info.Title = title
	if rootFid != "0" && info.Title == "" {
		info.Title = share.ShareCode
	}
	return info, nil
}

// walkShareDir 分页递归列举分享目录树，收集每个文件的 fid、share_fid_token 与相对路径。
// 夸克仅返回当前层的列表，视频常位于子文件夹内，必须递归才能得到全部候选文件。
func (a *quarkAdapter) walkShareDir(info *ShareInfo, creds Credentials, pdirFid, relPath string, depth int, budget *int) (string, error) {
	title := ""
	for page := 1; ; page++ {
		detailURL := quarkAPI + "/share/sharepage/detail?" + quarkQuery(
			"pwd_id", info.ShareCode, "stoken", info.Stoken, "pdir_fid", pdirFid, "force", "0",
			"_page", fmt.Sprint(page), "_size", "100", "_fetch_banner", "0", "_fetch_share", "0",
			"_fetch_total", "1", "_sort", "file_type:asc,file_name:asc",
		).Encode()
		res, err := core.DoRequest("GET", detailURL, a.headers(creds, info.Stoken), nil, 0)
		if err != nil {
			return "", err
		}
		m, err := decodeResp(res)
		if err != nil {
			return "", err
		}
		observeQuarkCookies(creds, res.Header.Values("Set-Cookie"))
		if quarkAuthExpired(res.Status, m) {
			return "", &DriveError{Msg: firstNonEmpty(html.UnescapeString(asStr(m["message"])), "夸克登录态已失效，请重新扫码"), Drive: Quark, Code: asStr(m["code"]), Status: res.Status}
		}
		if res.Status < 200 || res.Status >= 300 {
			return "", &DriveError{Msg: fmt.Sprintf("夸克接口返回 HTTP %d：%s", res.Status, html.UnescapeString(asStr(m["message"]))), Drive: Quark, Status: res.Status}
		}
		if code := asInt64(m["code"]); code != 0 && code != 200 {
			return "", &DriveError{Msg: html.UnescapeString(asStr(m["message"])), Drive: Quark, Status: res.Status}
		}
		data := asMap(m["data"])
		if title == "" {
			title = asStr(asMap(data["share"])["title"])
		}
		list := asArr(data["list"])
		if len(list) == 0 {
			break
		}
		for _, f := range list {
			if *budget <= 0 {
				return title, nil
			}
			*budget--
			item := asMap(f)
			fid := asStr(item["fid"])
			name := asStr(firstNonEmpty(asStr(item["file_name"]), asStr(item["name"])))
			token := asStr(item["share_fid_token"])
			if fid != "" && token != "" {
				info.FidTokens[fid] = token
			}
			sf := ShareFile{
				ID: fid, Name: name, Size: asInt64(item["size"]), IsDir: asBool(item["dir"]),
				Path: strings.Trim(relPath+"/"+name, "/"), ParentID: pdirFid, ShareFidToken: token,
			}
			info.Files = append(info.Files, sf)
			// 只递归目录，且同时限制深度与总条目数
			if sf.IsDir && depth < quarkShareMaxDepth && *budget > 0 {
				if _, err := a.walkShareDir(info, creds, fid, sf.Path, depth+1, budget); err != nil {
					return "", err
				}
			}
		}
		meta := asMap(m["metadata"])
		total := asInt64(meta["_total"])
		if len(list) < 100 || (total > 0 && int64(page*100) >= total) {
			break
		}
	}
	return title, nil
}

func (a *quarkAdapter) SaveToDrive(share *ShareInfo, fileIDs []string, targetDir string, creds Credentials) (*SaveResult, error) {
	if targetDir == "" {
		targetDir = "0"
	}
	// 夸克 /share/sharepage/save 的 pdir_fid 是「文件在分享树中的父目录」，不是固定根目录 "0"。
	// 当所选文件位于分享子目录（如 "年2/年2.mp4"）时，若仍传 "0"，转存任务会返回成功却不会落地预期文件。
	parentOf := map[string]string{}
	for _, f := range share.Files {
		if f.ParentID != "" {
			parentOf[f.ID] = f.ParentID
		}
	}
	groups := map[string][]string{}
	order := []string{}
	for _, fid := range fileIDs {
		parent := parentOf[fid]
		if parent == "" {
			parent = "0"
		}
		if _, ok := groups[parent]; !ok {
			order = append(order, parent)
		}
		groups[parent] = append(groups[parent], fid)
	}
	var lastTaskID string
	for _, parent := range order {
		ids := groups[parent]
		tokens := make([]string, len(ids))
		for i, fid := range ids {
			tokens[i] = share.FidTokens[fid]
		}
		payload := map[string]any{
			"fid_list": ids, "fid_token_list": tokens,
			"pwd_id": share.ShareCode, "stoken": share.Stoken,
			"to_pdir_fid": targetDir, "pdir_fid": parent, "scene": "link",
		}
		data, err := a.call("POST", "/share/sharepage/save?pr=ucpro&fr=pc", nil, payload, creds, share.Stoken, 0)
		if err != nil {
			return nil, err
		}
		taskID := asStr(data["task_id"])
		if taskID != "" {
			if err := a.waitTask(taskID, creds); err != nil {
				return nil, err
			}
			lastTaskID = taskID
		}
	}
	return &SaveResult{SavedIDs: fileIDs, TargetDir: targetDir, Message: lastTaskID}, nil
}

// waitTask 轮询夸克异步任务，status=2 为成功、3 为失败；转存落盘与移动均依赖此确认，
// 否则紧接着列举目录会看不到新文件，进而误用分享 fid 下载导致 HTTP 404 file not found。
func (a *quarkAdapter) waitTask(taskID string, creds Credentials) error {
	deadline := time.Now().Add(quarkTaskMaxWait)
	for i := 0; ; i++ {
		q := quarkQuery("task_id", taskID, "retry_index", fmt.Sprint(i))
		q.Set("__t", fmt.Sprint(time.Now().UnixMilli()))
		m, err := a.call("GET", "/task", q, nil, creds, "", 12*time.Second)
		if err != nil {
			return err
		}
		status := asInt64(m["status"])
		switch status {
		case 2:
			return nil
		case 3:
			return &DriveError{Msg: firstNonEmpty(html.UnescapeString(asStr(m["message"])), "夸克转存任务失败"), Drive: Quark}
		}
		if time.Now().After(deadline) {
			return &DriveError{Msg: "夸克转存任务超时未完成，请稍后重试", Drive: Quark}
		}
		time.Sleep(700 * time.Millisecond)
	}
}

func (a *quarkAdapter) ListFiles(dirID string, creds Credentials) ([]DriveFile, error) {
	if dirID == "" {
		dirID = "0"
	}
	// 官方 Web 端「获取文件列表」使用 GET /1/clouddrive/file/sort，参数全部在查询串中。
	out := []DriveFile{}
	for page := 1; ; page++ {
		q := quarkQuery("pdir_fid", dirID, "_page", fmt.Sprint(page), "_size", "100",
			"_fetch_total", "1", "_sort", "file_type:asc,file_name:asc")
		data, err := a.call("GET", "/file/sort", q, nil, creds, "", 0)
		if err != nil {
			return nil, err
		}
		list := asArr(data["list"])
		if len(list) == 0 {
			break
		}
		for _, f := range list {
			item := asMap(f)
			out = append(out, DriveFile{
				ID: asStr(item["fid"]), Name: asStr(firstNonEmpty(asStr(item["file_name"]), asStr(item["name"]))),
				Size: asInt64(item["size"]), IsDir: asBool(item["dir"]), ParentID: asStr(item["pdir_fid"]),
				Pickcode: asStr(item["pickcode"]),
			})
		}
		meta := asMap(data["metadata"])
		total := asInt64(meta["_total"])
		if len(list) < 100 || (total > 0 && int64(page*100) >= total) {
			break
		}
	}
	return out, nil
}

// quarkOpAttempts / quarkOpInterval 用于抑制夸克批量重命名与移动时的偶发 404 illegal text / 500 inner error。
// 实测 70+ 文件连续归位时接口会偶发瞬时失败，线性退避重试 + 轻微节流可显著提高成功率。
const (
	quarkOpAttempts = 3
	quarkOpInterval = 120 * time.Millisecond
)

func retryQuarkOp(label string, fn func() error) error {
	var err error
	for i := 0; i < quarkOpAttempts; i++ {
		if i > 0 {
			time.Sleep(time.Duration(i) * 700 * time.Millisecond)
		}
		err = fn()
		if err == nil {
			time.Sleep(quarkOpInterval)
			return nil
		}
		var de *DriveError
		if errors.As(err, &de) && quarkAuthExpired(de.Status, map[string]any{"code": de.Code, "message": de.Msg}) {
			return err // 登录态失效已在 callRaw 中尝试续签，无需再试
		}
	}
	return fmt.Errorf("%s（已尝试 %d 次）: %w", label, quarkOpAttempts, err)
}

// RenameFile 按元数据重命名夸克云端文件（POST /1/clouddrive/file/rename）。
func (a *quarkAdapter) RenameFile(fileID, newName string, creds Credentials) error {
	if fileID == "" || newName == "" {
		return nil
	}
	return retryQuarkOp("夸克云端重命名", func() error {
		_, err := a.call("POST", "/file/rename?pr=ucpro&fr=pc", nil, map[string]any{
			"fid": fileID, "file_name": newName,
		}, creds, "", 0)
		return err
	})
}

// MoveFile 将云端文件移动到目标目录，并轮询同步任务确保移动生效（action_type=1 同步移动模式）。
// 夸克 Web 端 /file/move 使用 filelist 字段（不是 fid_list），且不可与 current_dir_fid 同时传值，
// 否则返回 "Bad Parameter: [current_dir_fid,filelist 不能同时为空/同时存在值]"。
func (a *quarkAdapter) MoveFile(fileID, targetDirID string, creds Credentials) error {
	if fileID == "" || targetDirID == "" {
		return nil
	}
	return retryQuarkOp("夸克云端移动归位", func() error {
		data, err := a.call("POST", "/file/move?pr=ucpro&fr=pc", nil, map[string]any{
			"filelist": []string{fileID}, "to_pdir_fid": targetDirID,
			"action_type": 1, "exclude_fids": []string{},
		}, creds, "", 0)
		if err != nil {
			return err
		}
		if taskID := asStr(data["task_id"]); taskID != "" {
			return a.waitTask(taskID, creds)
		}
		return nil
	})
}

func (a *quarkAdapter) GetDownloadUrl(fileID string, creds Credentials, extra map[string]string) (*DownloadLink, error) {
	payload, _ := json.Marshal(map[string]any{"fids": []string{fileID}})
	requestLink := func(c Credentials) (core.Resp, map[string]any, error) {
		res, err := core.DoRequest("POST", quarkDownloadEndpoint(), map[string]string{
			"User-Agent":   quarkDesktopUA,
			"Content-Type": "application/json",
			"Referer":      "https://pan.quark.cn/",
			"Origin":       "https://pan.quark.cn",
			"Cookie":       c.Cookie(),
		}, payload, 0)
		if err != nil {
			return res, nil, err
		}
		m, err := decodeResp(res)
		return res, m, err
	}
	res, m, err := requestLink(creds)
	if err != nil {
		return nil, err
	}
	observeQuarkCookies(creds, res.Header.Values("Set-Cookie"))
	code := asStr(m["code"])
	msg := html.UnescapeString(asStr(m["message"]))
	// /file/download 对大文件据 UA 判定身份，网页 UA 会恒回 23018；
	// 使用桌面客户端 UA 后仍受限（如分享游客额度）时降级到 H5 预览直链。
	if code == "23018" || strings.Contains(strings.ToLower(msg), "download file size limit") {
		if extra != nil && extra["shareFid"] != "" && extra["shareFidToken"] != "" {
			if preview, perr := a.getH5PreviewLink(extra); perr == nil {
				return preview, nil
			}
		}
		return nil, &DriveError{Msg: firstNonEmpty(msg, "夸克大文件下载受限"), Drive: Quark, Code: code, Status: res.Status}
	}
	if quarkAuthExpired(res.Status, m) {
		if refreshed, rerr := quarkRenewByPUS(creds); rerr == nil {
			if res2, m2, err2 := requestLink(refreshed); err2 == nil {
				res, m, creds = res2, m2, refreshed
				observeQuarkCookies(creds, res.Header.Values("Set-Cookie"))
			}
		}
	}
	if res.Status < 200 || res.Status >= 300 || (asInt64(m["code"]) != 0 && asInt64(m["code"]) != 200) {
		return nil, &DriveError{Msg: firstNonEmpty(html.UnescapeString(asStr(m["message"])), fmt.Sprintf("夸克接口返回 HTTP %d", res.Status)),
			Drive: Quark, Code: asStr(m["code"]), Status: res.Status}
	}
	// 夸克 /file/download 的 data 是数组：[{"download_url":"..."}]，
	// 同时兼容少数返回对象 {list:[...]} 或 {download_url:...} 的网关形态。
	item := map[string]any{}
	switch v := m["data"].(type) {
	case []any:
		if len(v) > 0 {
			item = asMap(v[0])
		}
	case map[string]any:
		item = v
		if list := asArr(v["list"]); len(list) > 0 {
			item = asMap(list[0])
		}
	}
	u := firstNonEmpty(asStr(item["download_url"]), asStr(item["url"]))
	if u == "" {
		return nil, &DriveError{Msg: "夸克未返回下载地址", Drive: Quark}
	}
	// 取直链响应会刷新 __puus，CDN Range 请求只带这个新会话 Cookie，避免携带旧完整 Cookie 触发 412。
	cdnCookie := creds.Cookie()
	if puus := ParseSetCookiesForDomain(res.Header.Values("Set-Cookie"), "quark.cn")["__puus"]; puus != "" {
		cdnCookie = "__puus=" + puus
	}
	return &DownloadLink{
		URL: u,
		Headers: map[string]string{
			"Referer":    "https://pan.quark.cn/",
			"Origin":     "https://pan.quark.cn",
			"Cookie":     cdnCookie,
			"User-Agent": quarkDesktopUA,
		},
		Filename: asStr(item["file_name"]),
	}, nil
}

func quarkSizeLimit(err error) bool {
	var de *DriveError
	if !errors.As(err, &de) {
		return false
	}
	return de.Code == "23018" || strings.Contains(strings.ToLower(de.Msg), "download file size limit")
}

// getH5PreviewLink 通过分享 H5 预览接口获取支持任意大小与 Range 的公开 CDN 直链。
func (a *quarkAdapter) getH5PreviewLink(extra map[string]string) (*DownloadLink, error) {
	q := url.Values{
		"fid": {extra["shareFid"]}, "fid_token": {extra["shareFidToken"]},
		"fr": {"h5"}, "pr": {"ucpro"},
		"pwd_id": {extra["shareCode"]}, "stoken": {extra["stoken"]},
	}
	target := quarkPreviewAPI + "?" + q.Encode()
	res, err := core.DoRequest("GET", target, map[string]string{
		"Referer": "https://vt.quark.cn/", "Origin": "https://vt.quark.cn",
		"x-clouddrive-st": "null", "User-Agent": core.BrowserUA,
	}, nil, 0)
	if err != nil {
		return nil, err
	}
	m, err := decodeResp(res)
	if err != nil {
		return nil, err
	}
	if res.Status < 200 || res.Status >= 300 || (asInt64(m["code"]) != 0 && asInt64(m["code"]) != 200) {
		return nil, &DriveError{Msg: html.UnescapeString(asStr(m["message"])), Drive: Quark, Status: res.Status}
	}
	data := asMap(m["data"])
	u := firstNonEmpty(asStr(data["download_url"]), asStr(data["url"]))
	if u == "" {
		return nil, &DriveError{Msg: "夸克 H5 预览未返回下载地址", Drive: Quark}
	}
	// 公开 CDN 直链使用干净会话，只带 UA，避免防盗链 412
	return &DownloadLink{
		URL: u, Headers: map[string]string{"User-Agent": core.BrowserUA},
		Filename: asStr(data["file_name"]), Size: asInt64(data["size"]),
	}, nil
}

func (a *quarkAdapter) CheckAuth(creds Credentials) (AuthCheckResult, error) {
	if creds.Cookie() == "" {
		return AuthCheckResult{Valid: false, Message: "缺少夸克 Cookie"}, nil
	}
	result, err := a.checkAuthOnce(creds)
	if err != nil {
		return AuthCheckResult{Valid: false, Message: err.Error()}, nil
	}
	if result.Valid {
		return result, nil
	}
	// 短期签名过期时尝试免扫码续签并复检一次。
	refreshed, rerr := quarkRenewByPUS(creds)
	if rerr != nil {
		return result, nil
	}
	recheck, err := a.checkAuthOnce(refreshed)
	if err == nil && recheck.Valid {
		if recheck.Refreshed != nil {
			refreshed = recheck.Refreshed
		}
		return AuthCheckResult{Valid: true, Message: recheck.Message, Refreshed: refreshed}, nil
	}
	return result, nil
}

// checkAuthOnce 真实读取一次夸克「我的文件」根目录列表，只有确实拿到了
// data.list 才判定身份有效，保证记录 Cookie 能真实访问网盘资源而非仅凭 HTTP 状态。
func (a *quarkAdapter) checkAuthOnce(creds Credentials) (AuthCheckResult, error) {
	target := quarkAPI + "/file/sort?" + quarkQuery(
		"pdir_fid", "0", "_page", "1", "_size", "1", "_fetch_total", "0",
	).Encode()
	res, err := core.DoRequest("GET", target, a.headers(creds, ""), nil, 12*time.Second)
	if err != nil {
		return AuthCheckResult{Valid: false, Message: "夸克接口访问失败：" + err.Error()}, nil
	}
	m, err := decodeResp(res)
	if err != nil {
		return AuthCheckResult{Valid: false, Message: err.Error()}, nil
	}
	updated := observeQuarkCookies(creds, res.Header.Values("Set-Cookie"))
	var refreshed Credentials
	if updated.Cookie() != creds.Cookie() {
		refreshed = updated
	}
	// 必须同时满足：HTTP 2xx、响应显式返回成功 code、含真实文件列表、未命中失效特征，
	// 避免缺少 code/list 字段或 4xx/5xx 响应被 asInt64(nil)==0 误判为「登录有效」。
	code, hasCode := m["code"]
	data := asMap(m["data"])
	list, hasList := data["list"]
	valid := res.Status >= 200 && res.Status < 300 && hasCode &&
		!quarkAuthExpired(res.Status, m) && (asInt64(code) == 0 || asInt64(code) == 200) && hasList
	msg := html.UnescapeString(asStr(m["message"]))
	if valid {
		msg = "登录有效（可访问云盘，根目录 " + fmt.Sprint(len(asArr(list))) + " 项/页）"
		if refreshed != nil {
			msg = "登录有效（Cookie 已更新）"
		}
	} else {
		if msg == "" {
			switch {
			case hasCode && (asInt64(code) == 0 || asInt64(code) == 200) && !hasList:
				msg = "夸克未返回文件列表，登录态不可用"
			case res.Status >= 400:
				msg = html.UnescapeString(asStr(m["error"]))
			}
		}
		if msg == "" {
			msg = "Cookie 已失效或无法访问云盘资源"
		}
		if res.Status >= 400 {
			msg = fmt.Sprintf("校验失败（HTTP %d）：%s", res.Status, msg)
		}
	}
	return AuthCheckResult{Valid: valid, Message: msg, Refreshed: refreshed}, nil
}

func (a *quarkAdapter) RefreshAuth(creds Credentials) (Credentials, error) {
	return quarkRenewByPUS(creds)
}
