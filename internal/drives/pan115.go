package drives

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"panshelve/internal/core"
)

type pan115Adapter struct{}

var re115 = regexp.MustCompile(`115\.(?:com|cn)/s/([A-Za-z0-9]+)`)
var re115Pass = regexp.MustCompile(`[?&](?:password|pwd)=([A-Za-z0-9]+)`)
var re115HashPass = regexp.MustCompile(`#([A-Za-z0-9]{4})$`)

func (a *pan115Adapter) Type() DriveType { return Pan115 }

func (a *pan115Adapter) ParseShareUrl(raw string) *ShareParseResult {
	u, code, ok := parseShareURL(raw, re115)
	if !ok {
		return nil
	}
	pass := re115Pass.FindStringSubmatch(u)
	if len(pass) < 2 {
		pass = re115HashPass.FindStringSubmatch(u)
	}
	p := ""
	if len(pass) >= 2 {
		p = pass[1]
	}
	return &ShareParseResult{Drive: Pan115, ShareCode: code, Passcode: p, URL: u}
}

func (a *pan115Adapter) headers(creds Credentials) map[string]string {
	return mergeHeaders(creds.CookieHeader(), map[string]string{
		"Referer": "https://115.com/", "X-Requested-With": "XMLHttpRequest",
	})
}

func (a *pan115Adapter) post(path string, values url.Values, creds Credentials) (map[string]any, error) {
	res, derr := PostForm("https://webapi.115.com"+path, values, a.headers(creds))
	if derr != nil {
		return nil, derr
	}
	m, err := decodeResp(res)
	if err != nil {
		return nil, err
	}
	if err := errOf(m, Pan115); err != nil {
		return nil, err
	}
	return asMap(m["data"]), nil
}

func (a *pan115Adapter) GetShareInfo(share *ShareParseResult, creds Credentials) (*ShareInfo, error) {
	data, err := a.post("/share/share_info", url.Values{
		"share_code": {share.ShareCode}, "receive_code": {share.Passcode},
	}, creds)
	if err != nil {
		return nil, err
	}
	rawFiles := asArr(data["file"])
	if len(rawFiles) == 0 {
		rawFiles = asArr(asMap(data["share_info"])["file"])
	}
	files := make([]ShareFile, 0, len(rawFiles))
	for _, f := range rawFiles {
		m := asMap(f)
		files = append(files, ShareFile{
			ID:   asStr(firstNonEmpty(asStr(m["file_id"]), asStr(m["cid"]))),
			Name: asStr(firstNonEmpty(asStr(m["file_name"]), asStr(m["name"]))),
			Size: asInt64(m["size"]), IsDir: asInt64(m["is_dir"]) == 1 || asBool(m["is_dir"]),
			Path: asStr(m["path"]),
		})
	}
	cid := asStr(data["cid"])
	return &ShareInfo{
		Drive: Pan115, ShareCode: share.ShareCode, Passcode: share.Passcode,
		Title: asStr(asMap(data["share_info"])["title"]), RootFileID: cid,
		Files: files, Extra: map[string]string{"cid": cid},
	}, nil
}

func (a *pan115Adapter) SaveToDrive(share *ShareInfo, fileIDs []string, targetDir string, creds Credentials) (*SaveResult, error) {
	v := url.Values{"share_code": {share.ShareCode}, "receive_code": {share.Passcode}, "cid": {targetDir}}
	if targetDir == "" {
		v.Set("cid", "0")
	}
	for _, id := range fileIDs {
		v.Add("file_id[]", id)
	}
	_, err := a.post("/share/receive", v, creds)
	if err != nil {
		return nil, err
	}
	return &SaveResult{SavedIDs: fileIDs, TargetDir: v.Get("cid")}, nil
}

func (a *pan115Adapter) ListFiles(dirID string, creds Credentials) ([]DriveFile, error) {
	if dirID == "" {
		dirID = "0"
	}
	q := url.Values{
		"cid": {dirID}, "offset": {"0"}, "limit": {"100"}, "order": {"file_name"}, "asc": {"asc"},
	}
	res, err := core.DoRequest("GET", "https://webapi.115.com/files?"+q.Encode(), a.headers(creds), nil, 15*time.Second)
	if err != nil {
		return nil, err
	}
	m, err := decodeResp(res)
	if err != nil {
		return nil, err
	}
	if err := errOf(m, Pan115); err != nil {
		return nil, err
	}
	return parsePan115Files(m), nil
}

// parsePan115Files 兼容新版 /files 的 data 数组与旧版 data.files 对象。
func parsePan115Files(m map[string]any) []DriveFile {
	var entries []any
	if arr := asArr(m["data"]); len(arr) > 0 {
		entries = arr
	} else {
		entries = asArr(asMap(m["data"])["files"])
	}
	out := []DriveFile{}
	for _, f := range entries {
		x := asMap(f)
		isDir := asInt64(x["fd"]) == 1 || asInt64(x["is_dir"]) == 1
		if _, hasFC := x["fc"]; hasFC && asInt64(x["fd"]) == 0 && asInt64(x["is_dir"]) == 0 {
			isDir = asInt64(x["fc"]) == 0 // fc=0 表示目录，>0 表示文件分类
		}
		out = append(out, DriveFile{
			ID:       asStr(firstNonEmpty(asStr(x["fid"]), asStr(x["cid"]))),
			Name:     asStr(firstNonEmpty(asStr(x["n"]), asStr(x["fn"]), asStr(x["name"]))),
			Size:     asInt64(firstNonEmpty(asStr(x["s"]), asStr(x["fs"]), asStr(x["size"]))),
			IsDir:    isDir,
			ParentID: asStr(x["pid"]), Pickcode: asStr(x["pc"]),
		})
	}
	return out
}

func (a *pan115Adapter) GetDownloadUrl(fileID string, creds Credentials, extra map[string]string) (*DownloadLink, error) {
	pickcode := fileID
	if extra != nil && extra["pickcode"] != "" {
		pickcode = extra["pickcode"]
	}
	data, err := a.post("/files/download", url.Values{"pickcode": {pickcode}}, creds)
	if err != nil {
		return nil, err
	}
	u := firstNonEmpty(asStr(data["file_url"]), asStr(data["download_url"]))
	if u == "" {
		return nil, &DriveError{Msg: "115 未返回下载地址，请检查文件是否仍存在", Drive: Pan115}
	}
	return &DownloadLink{URL: u, Headers: map[string]string{"Referer": "https://115.com/", "User-Agent": core.BrowserUA}}, nil
}

func (a *pan115Adapter) CheckAuth(creds Credentials) (AuthCheckResult, error) {
	if creds.Cookie() == "" {
		return AuthCheckResult{Valid: false, Message: "缺少 115 Cookie"}, nil
	}
	ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
	// 优先使用 115 官方 SSO 校验接口：/webapi.115.com/files 在部分网络/代理下会被 WAF 405 拦截，
	// 误把刚扫码成功的账号标成「已过期」。check/sso 返回 state=0 且 code=0 表示登录有效。
	res, err := core.DoRequest("GET", "https://passportapi.115.com/app/1.0/web/1.0/check/sso?_="+ts,
		mergeHeaders(a.headers(creds), map[string]string{"Referer": "https://115.com/"}), nil, 12*time.Second)
	if err == nil {
		var sso struct {
			State   int    `json:"state"`
			Code    int    `json:"code"`
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		if json.Unmarshal(res.RawBody, &sso) == nil {
			if sso.State == 0 && sso.Code == 0 {
				return AuthCheckResult{Valid: true, Message: "登录有效"}, nil
			}
			msg := firstNonEmpty(sso.Message, sso.Error, "Cookie 已失效")
			return AuthCheckResult{Valid: false, Message: msg}, nil
		}
	}
	// 兜底：老版文件列表检测
	res, err = core.DoRequest("GET", "https://webapi.115.com/files?cid=0&offset=0&limit=1",
		mergeHeaders(a.headers(creds), map[string]string{"Referer": "https://115.com/"}), nil, 12*time.Second)
	if err != nil {
		return AuthCheckResult{Valid: false, Message: core.FriendlyNetError(err)}, nil
	}
	m, err := decodeResp(res)
	if err != nil || m["state"] == false || asInt64(m["errcode"]) == 911 {
		msg := "Cookie 已失效"
		if err == nil && asStr(m["message"]) != "" {
			msg = asStr(m["message"])
		}
		return AuthCheckResult{Valid: false, Message: msg}, nil
	}
	return AuthCheckResult{Valid: true, Message: "登录有效"}, nil
}

func (a *pan115Adapter) RefreshAuth(creds Credentials) (Credentials, error) {
	return nil, &DriveError{Msg: "115 需重新扫码或导入 Cookie", Drive: Pan115}
}
