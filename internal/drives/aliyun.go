package drives

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"panshelve/internal/core"
)

type aliyunAdapter struct{}

var aliyunAPI = "https://api.aliyundrive.com" // 允许测试重定向到本地桩服务
var aliyunTokenAPI = "https://api.aliyundrive.com"
var aliyunTokenAPIFallback = "https://api.alipan.com"

// 阿里云盘 refresh_token 属于轮换式凭据：并发用同一个旧 refresh_token 换票会互相失效，
// 因此按旧 refresh_token 做短时单飞去重，避免保活/手动检测/业务请求重复轮换。
const aliyunRefreshDedupeWindow = 45 * time.Second

var (
	aliyunRefreshMu     sync.Mutex // 保护 aliyunRefreshRecent 读写
	aliyunRefreshFlight sync.Mutex // 换票单飞：同一时刻只允许一个请求调用 /token/refresh
	aliyunRefreshRecent = map[string]struct {
		creds Credentials
		at    time.Time
	}{}
	// aliyunPersistHook 由 registry 注入：业务接口触发无感续签后安全回写数据库。
	aliyunPersistHook func(old, next Credentials)
)

// 允许测试重置单飞窗口。
func resetAliyunRefreshDedupe() {
	aliyunRefreshMu.Lock()
	defer aliyunRefreshMu.Unlock()
	aliyunRefreshRecent = map[string]struct {
		creds Credentials
		at    time.Time
	}{}
}

var reAliyun = regexp.MustCompile(`(?:aliyundrive|alipan)\.com/s/([A-Za-z0-9]+)`)
var reAliyunPass = regexp.MustCompile(`[?&](?:pwd|password)=([A-Za-z0-9]+)`)

func (a *aliyunAdapter) Type() DriveType { return Aliyun }

func (a *aliyunAdapter) ParseShareUrl(raw string) *ShareParseResult {
	u, code, ok := parseShareURL(raw, reAliyun)
	if !ok {
		return nil
	}
	p := ""
	if pm := reAliyunPass.FindStringSubmatch(u); len(pm) >= 2 {
		p = pm[1]
	}
	return &ShareParseResult{Drive: Aliyun, ShareCode: code, Passcode: p, URL: u}
}

func (a *aliyunAdapter) headers(creds Credentials, stoken string) map[string]string {
	h := mergeHeaders(creds.CookieHeader(), map[string]string{
		"Content-Type": "application/json", "Referer": "https://www.aliyundrive.com/", "Origin": "https://www.aliyundrive.com",
	})
	if creds["accessToken"] != "" {
		h["Authorization"] = "Bearer " + creds["accessToken"]
	}
	if stoken != "" {
		h["x-share-token"] = stoken
	}
	return h
}

func (a *aliyunAdapter) call(path string, payload any, creds Credentials, stoken string, timeout time.Duration) (map[string]any, error) {
	return a.callWithRetry(path, payload, creds, stoken, timeout, true)
}

func (a *aliyunAdapter) callWithRetry(path string, payload any, creds Credentials, stoken string, timeout time.Duration, allowRefresh bool) (map[string]any, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	res, err := core.DoRequest("POST", aliyunAPI+path, a.headers(creds, stoken), body, timeout)
	if err != nil {
		return nil, err
	}
	m, err := decodeResp(res)
	if err != nil {
		// HTTP 401 有时返回纯文本而非 JSON，仍属于 access_token 过期，允许无感续签。
		if allowRefresh && res.Status == 401 && creds["refreshToken"] != "" {
			if next, rerr := a.RefreshAuth(creds); rerr == nil && next["accessToken"] != "" {
				if retry, rerr2 := a.callWithRetry(path, payload, next, stoken, timeout, false); rerr2 == nil {
					persistAliyunRefresh(creds, next)
					return retry, nil
				}
			}
		}
		return nil, err
	}
	// 阿里云盘错误码既可能是数字 0，也可能是字符串（如 InvalidRefreshToken）。
	if code := asStr(m["code"]); code != "" && code != "0" {
		msg := firstNonEmpty(asStr(m["message"]), "阿里云盘接口返回错误("+code+")")
		derr := &DriveError{Msg: msg, Drive: Aliyun, Code: code, Status: res.Status}
		if allowRefresh && creds["refreshToken"] != "" && (res.Status == 401 || aliyunTokenExpired(code, msg)) {
			if next, rerr := a.RefreshAuth(creds); rerr == nil && next["accessToken"] != "" {
				if retry, rerr2 := a.callWithRetry(path, payload, next, stoken, timeout, false); rerr2 == nil {
					persistAliyunRefresh(creds, next)
					return retry, nil
				}
			}
		}
		return nil, derr
	}
	return m, nil
}

func persistAliyunRefresh(old, next Credentials) {
	if aliyunPersistHook != nil {
		aliyunPersistHook(old, next)
	}
}

func (a *aliyunAdapter) GetShareInfo(share *ShareParseResult, creds Credentials) (*ShareInfo, error) {
	tokenRes, err := a.call("/v2/share_link/get_share_token", map[string]any{
		"share_id": share.ShareCode, "share_pwd": share.Passcode,
	}, creds, "", 15*time.Second)
	if err != nil {
		return nil, err
	}
	stoken := asStr(tokenRes["share_token"])
	if stoken == "" {
		return nil, &DriveError{Msg: "阿里云盘未返回 share_token，提取码可能错误或链接失效", Drive: Aliyun}
	}
	listRes, err := a.call("/adrive/v3/file/list", map[string]any{
		"share_id": share.ShareCode, "parent_file_id": "root", "limit": 100, "all": true, "with_audit": false,
	}, creds, stoken, 0)
	if err != nil {
		return nil, err
	}
	files := []ShareFile{}
	for _, f := range asArr(listRes["items"]) {
		item := asMap(f)
		files = append(files, ShareFile{
			ID: asStr(item["file_id"]), Name: asStr(item["name"]), Size: asInt64(item["size"]),
			IsDir: asStr(item["type"]) == "folder", Path: asStr(item["path"]),
		})
	}
	return &ShareInfo{
		Drive: Aliyun, ShareCode: share.ShareCode, Passcode: share.Passcode,
		Stoken: stoken, RootFileID: "root", Files: files,
	}, nil
}

func (a *aliyunAdapter) SaveToDrive(share *ShareInfo, fileIDs []string, targetDir string, creds Credentials) (*SaveResult, error) {
	if targetDir == "" {
		targetDir = "root"
	}
	saved := []string{}
	for _, id := range fileIDs {
		res, err := a.call("/v2/file/copy", map[string]any{
			"share_id": share.ShareCode, "file_id": id, "to_parent_file_id": targetDir, "auto_rename": true,
		}, creds, share.Stoken, 0)
		if err != nil {
			return nil, err
		}
		saved = append(saved, firstNonEmpty(asStr(res["file_id"]), id))
	}
	return &SaveResult{SavedIDs: saved, TargetDir: targetDir}, nil
}

func (a *aliyunAdapter) ListFiles(dirID string, creds Credentials) ([]DriveFile, error) {
	if dirID == "" {
		dirID = "root"
	}
	res, err := a.call("/adrive/v3/file/list", map[string]any{
		"drive_id": creds["driveId"], "parent_file_id": dirID, "limit": 100, "all": true,
	}, creds, "", 0)
	if err != nil {
		return nil, err
	}
	out := []DriveFile{}
	for _, f := range asArr(res["items"]) {
		item := asMap(f)
		out = append(out, DriveFile{
			ID: asStr(item["file_id"]), Name: asStr(item["name"]), Size: asInt64(item["size"]),
			IsDir: asStr(item["type"]) == "folder", ParentID: asStr(item["parent_file_id"]),
		})
	}
	return out, nil
}

func (a *aliyunAdapter) GetDownloadUrl(fileID string, creds Credentials, _ map[string]string) (*DownloadLink, error) {
	res, err := a.call("/v2/file/get_download_url", map[string]any{
		"drive_id": creds["driveId"], "file_id": fileID,
	}, creds, "", 0)
	if err != nil {
		return nil, err
	}
	u := asStr(res["download_url"])
	if u == "" {
		return nil, &DriveError{Msg: "阿里云盘未返回下载地址", Drive: Aliyun}
	}
	return &DownloadLink{URL: u, Headers: map[string]string{"Referer": "https://www.alipan.com/"},
		Filename: asStr(res["file_name"]), Size: asInt64(res["size"])}, nil
}

func aliyunTokenExpired(code, msg string) bool {
	low := strings.ToLower(code + " " + msg)
	return strings.Contains(low, "accesstokenexpired") || strings.Contains(low, "invalidaccesstoken") ||
		strings.Contains(low, "tokenexpired") || code == "401" || code == "AccessTokenExpired"
}

func (a *aliyunAdapter) CheckAuth(creds Credentials) (AuthCheckResult, error) {
	if creds["accessToken"] == "" && creds.Cookie() == "" {
		return AuthCheckResult{Valid: false, Message: "缺少阿里云盘 access_token / refresh_token"}, nil
	}
	// 阿里云盘 Web 端用户信息接口是 /v2/user/get；/adrive/v3/user/get 并不存在（404 NotFound）。
	res, err := core.DoRequest("POST", aliyunAPI+"/v2/user/get",
		a.headers(creds, ""), []byte("{}"), 12*time.Second)
	if err != nil {
		return AuthCheckResult{Valid: false, Message: core.FriendlyNetError(err), NetworkError: true}, nil
	}
	m, derr := decodeResp(res)
	if derr != nil {
		// 401 返回的可能是纯文本 "AccessToken is invalid. AccessTokenExpired"，按鉴权过期处理而非网络异常。
		if res.Status == 401 {
			return a.checkAuthAfterRefresh(creds, "AccessToken is invalid. AccessTokenExpired")
		}
		if res.Status >= 500 {
			return AuthCheckResult{Valid: false, Message: derr.Error(), NetworkError: true}, nil
		}
		return AuthCheckResult{Valid: false, Message: derr.Error()}, nil
	}
	code := asStr(m["code"])
	msg := asStr(m["message"])
	valid := res.Status == 200 && (code == "" || code == "0") && asStr(m["user_id"]) != ""
	// access_token 过期但仍有 refresh_token 时，直接无感续期并用新 token 复核，避免账号瞬间显示「已过期」
	if !valid && creds["refreshToken"] != "" && (res.Status == 401 || aliyunTokenExpired(code, msg)) {
		return a.checkAuthAfterRefresh(creds, msg)
	}
	if valid {
		msg = fmt.Sprintf("登录有效 (%s)", firstNonEmpty(asStr(m["nick_name"]), asStr(m["user_name"])))
	} else if msg == "" {
		msg = "Token 已失效，请重新扫码或更新 refresh_token"
	} else if strings.Contains(strings.ToLower(msg), "accesstokenexpired") && creds["refreshToken"] == "" {
		msg = "阿里云盘 access_token 已过期且缺少 refresh_token，请重新扫码"
	}
	return AuthCheckResult{Valid: valid, Message: msg}, nil
}

// checkAuthAfterRefresh 用 refresh_token 续签后复核新 access_token，
// 只有复核通过才返回 Refreshed，避免把无效新凭据误写回数据库。
func (a *aliyunAdapter) checkAuthAfterRefresh(creds Credentials, oldMsg string) (AuthCheckResult, error) {
	next, rerr := a.RefreshAuth(creds)
	if rerr != nil || next["accessToken"] == "" {
		msg := oldMsg
		if rerr != nil {
			low := strings.ToLower(rerr.Error())
			if strings.Contains(low, "invalidrefreshtoken") || strings.Contains(low, "refresh_token") {
				msg = "阿里云盘 refresh_token 已失效，请重新扫码或手动更新凭据"
			} else {
				msg = rerr.Error()
			}
		}
		return AuthCheckResult{Valid: false, Message: msg}, nil
	}
	reRes, reErr := core.DoRequest("POST", aliyunAPI+"/v2/user/get",
		a.headers(next, ""), []byte("{}"), 12*time.Second)
	if reErr != nil {
		return AuthCheckResult{Valid: false, Message: core.FriendlyNetError(reErr), NetworkError: true}, nil
	}
	if reM, jerr := decodeResp(reRes); jerr == nil {
		reCode := asStr(reM["code"])
		if reRes.Status == 200 && (reCode == "" || reCode == "0") && asStr(reM["user_id"]) != "" {
			return AuthCheckResult{
				Valid:     true,
				Message:   fmt.Sprintf("登录有效 (%s)", firstNonEmpty(asStr(reM["nick_name"]), asStr(reM["user_name"]))),
				Refreshed: next,
			}, nil
		}
		if msg := asStr(reM["message"]); msg != "" {
			oldMsg = msg
		}
	}
	return AuthCheckResult{Valid: false, Message: oldMsg}, nil
}

func (a *aliyunAdapter) RefreshAuth(creds Credentials) (Credentials, error) {
	oldRT := creds["refreshToken"]
	if oldRT == "" {
		return nil, &DriveError{Msg: "缺少 refresh_token", Drive: Aliyun}
	}
	// 并发单飞：45 秒内已有同一 refresh_token 成功续签时直接复用结果，避免重复轮换导致旧票失效。
	aliyunRefreshFlight.Lock()
	defer aliyunRefreshFlight.Unlock()
	aliyunRefreshMu.Lock()
	if e, ok := aliyunRefreshRecent[oldRT]; ok && time.Since(e.at) < aliyunRefreshDedupeWindow {
		aliyunRefreshMu.Unlock()
		return copyCreds(e.creds), nil
	}
	aliyunRefreshMu.Unlock()

	tokenBase := aliyunTokenAPI
	// 测试中会把 aliyunAPI 指向本地桩服务，换票接口跟随同一底座，避免误打真实域名。
	if tokenBase == "https://api.aliyundrive.com" && aliyunAPI != "https://api.aliyundrive.com" {
		tokenBase = aliyunAPI
	}
	res, err := a.refreshTokenRequest(tokenBase, oldRT)
	if err != nil && aliyunTokenAPIFallback != "" && tokenBase != aliyunTokenAPIFallback {
		// 老域名偶发不可用时回退到新版 alipan 域名，避免保活因单点故障中断。
		if alt, err2 := a.refreshTokenRequest(aliyunTokenAPIFallback, oldRT); err2 == nil {
			res, err = alt, nil
		}
	}
	if err != nil {
		return nil, err
	}
	tok := firstNonEmpty(asStr(res["access_token"]), asStr(res["accessToken"]))
	if tok == "" {
		return nil, &DriveError{Msg: "refresh_token 续期失败", Drive: Aliyun}
	}
	out := copyCreds(creds)
	out["accessToken"] = tok
	if rt := firstNonEmpty(asStr(res["refresh_token"]), asStr(res["refreshToken"])); rt != "" {
		out["refreshToken"] = rt
	}
	if did := firstNonEmpty(asStr(res["drive_id"]), asStr(res["default_drive_id"]), asStr(res["driveId"])); did != "" {
		out["driveId"] = did
	}
	if uid := firstNonEmpty(asStr(res["user_id"]), asStr(res["userId"])); uid != "" {
		out["userId"] = uid
	}
	aliyunRefreshMu.Lock()
	aliyunRefreshRecent[oldRT] = struct {
		creds Credentials
		at    time.Time
	}{creds: copyCreds(out), at: time.Now()}
	// 控制内存增长，清理超过窗口的旧条目。
	for k, v := range aliyunRefreshRecent {
		if time.Since(v.at) >= aliyunRefreshDedupeWindow {
			delete(aliyunRefreshRecent, k)
		}
	}
	aliyunRefreshMu.Unlock()
	return out, nil
}

func (a *aliyunAdapter) refreshTokenRequest(base, refreshToken string) (map[string]any, error) {
	body, _ := json.Marshal(map[string]any{
		"refresh_token": refreshToken, "grant_type": "refresh_token",
	})
	res, err := core.DoRequest("POST", base+"/token/refresh", map[string]string{
		"Content-Type": "application/json", "Referer": "https://www.aliyundrive.com/",
		"Origin": "https://www.aliyundrive.com",
	}, body, 15*time.Second)
	if err != nil {
		return nil, err
	}
	m, err := decodeResp(res)
	if err != nil {
		return nil, &DriveError{Msg: err.Error(), Drive: Aliyun, Status: res.Status}
	}
	if code := asStr(m["code"]); code != "" && code != "0" {
		return nil, &DriveError{Msg: firstNonEmpty(asStr(m["message"]), "refresh_token 续期失败("+code+")"), Drive: Aliyun, Code: code, Status: res.Status}
	}
	return m, nil
}

func copyCreds(c Credentials) Credentials {
	out := Credentials{}
	for k, v := range c {
		out[k] = v
	}
	return out
}
