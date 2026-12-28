package drives

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"time"

	"panshelve/internal/core"
)

type baiduAdapter struct{}

var baiduAPI = "https://pan.baidu.com" // 允许测试重定向到本地桩服务
var baiduPassportAuth = "https://passport.baidu.com/v3/login/api/auth/"

const baiduAppID = "250528"

var reBaidu = regexp.MustCompile(`pan\.baidu\.com/s/([A-Za-z0-9_-]+)`)
var reBaiduPass = regexp.MustCompile(`[?&](?:pwd|password)=([A-Za-z0-9]+)`)
var reBaiduHashPass = regexp.MustCompile(`#([A-Za-z0-9]{4})$`)
var reShareID = regexp.MustCompile(`"shareid"\s*:\s*"?(\d+)"?`)
var reUK = regexp.MustCompile(`"uk"\s*:\s*"?(\d+)"?`)
var reBdstoken = regexp.MustCompile(`"bdstoken"\s*:\s*"([A-Za-z0-9_-]{8,64})"`)
var reBaiduIsLogin = regexp.MustCompile(`"isLogin"\s*:\s*(\d+)`)

func (a *baiduAdapter) Type() DriveType { return Baidu }

func (a *baiduAdapter) ParseShareUrl(raw string) *ShareParseResult {
	u, code, ok := parseShareURL(raw, reBaidu)
	if !ok {
		return nil
	}
	p := ""
	if pm := reBaiduPass.FindStringSubmatch(u); len(pm) >= 2 {
		p = pm[1]
	} else if pm := reBaiduHashPass.FindStringSubmatch(u); len(pm) >= 2 {
		p = pm[1]
	}
	return &ShareParseResult{Drive: Baidu, ShareCode: code, Passcode: p, URL: u}
}

func (a *baiduAdapter) headers(creds Credentials) map[string]string {
	return mergeHeaders(creds.CookieHeader(), map[string]string{
		"Referer": "https://pan.baidu.com/", "Origin": "https://pan.baidu.com",
	})
}

func (a *baiduAdapter) resolveShare(shareCode, passcode string, creds Credentials) (map[string]string, error) {
	target := baiduAPI + "/s/" + shareCode
	if passcode != "" {
		target += "?pwd=" + passcode
	}
	res, err := core.DoRequest("GET", target, a.headers(creds), nil, 15*time.Second)
	if err != nil {
		return nil, err
	}
	html := res.Text()
	sid := reShareID.FindStringSubmatch(html)
	uk := reUK.FindStringSubmatch(html)
	if len(sid) < 2 || len(uk) < 2 {
		return nil, &DriveError{Msg: "百度分享链接解析失败：可能已失效或需要提取码", Drive: Baidu}
	}
	data := map[string]string{"shareid": sid[1], "uk": uk[1]}
	if bd := reBdstoken.FindStringSubmatch(html); len(bd) >= 2 {
		data["bdstoken"] = bd[1]
	}
	return data, nil
}

// BaiduDiskLocals 从百度网盘 web 主页 window.locals 中解析登录态与 bdstoken。
// 百度新版网盘首页（/disk/main）未登录时 isLogin=0、userInfo.bdstoken 为空；
// 扫码登录后 isLogin=1 且带真实 bdstoken，因此可作为权威登录态与 bdstoken 来源。
func BaiduDiskLocals(raw []byte) (bool, string) {
	text := string(raw)
	login := reBaiduIsLogin.FindStringSubmatch(text)
	if len(login) < 2 || login[1] != "1" {
		return false, ""
	}
	bd := reBdstoken.FindStringSubmatch(text)
	if len(bd) < 2 {
		return false, ""
	}
	return true, bd[1]
}

// VerifyBaiduLogin 综合百度网盘主页与用户信息接口验证登录态。
// 登录态刚换发时百度各服务间可能有短暂不同步，主页拿不到 bdstoken 并不代表 BDUSS 无效：
// 只要 getinfo 返回有效 uk，即视为登录有效，bdstoken 可留空由后续检测/保活补齐。
func VerifyBaiduLogin(cookie string) (bool, string, string) {
	if cookie == "" {
		return false, "", "缺少百度 Cookie"
	}
	headers := map[string]string{
		"Cookie": cookie, "Referer": baiduAPI + "/disk/main",
		"Accept": "text/html,application/xhtml+xml",
	}
	bdstoken := ""
	for _, page := range []string{"/disk/main", "/disk/home"} {
		res, err := core.DoRequest("GET", baiduAPI+page, headers, nil, 12*time.Second)
		if err != nil {
			continue
		}
		if ok, bd := BaiduDiskLocals(res.RawBody); ok && bd != "" {
			return true, bd, "disk locals"
		}
	}
	if info, err := core.DoRequest("GET", baiduAPI+"/api/user/getinfo?need_selfinfo=1",
		mergeHeaders(headers, map[string]string{"X-Requested-With": "XMLHttpRequest"}), nil, 10*time.Second); err == nil {
		var tr struct {
			Errno int `json:"errno"`
			Data  struct {
				UK    int64  `json:"uk"`
				UkStr string `json:"uk_str"`
			} `json:"data"`
		}
		if json.Unmarshal(info.RawBody, &tr) == nil && tr.Errno == 0 && (tr.Data.UK > 0 || tr.Data.UkStr != "") {
			// 尝试从模板变量接口补 bdstoken。
			q := url.Values{}
			q.Set("clienttype", "0")
			q.Set("app_id", baiduAppID)
			q.Set("web", "1")
			q.Set("fields", `["bdstoken","uk"]`)
			if tpl, err := core.DoRequest("GET", baiduAPI+"/api/gettemplatevariable?"+q.Encode(),
				mergeHeaders(headers, map[string]string{"X-Requested-With": "XMLHttpRequest"}), nil, 10*time.Second); err == nil {
				var v struct {
					Errno int `json:"errno"`
					Data  struct {
						Bdstoken string `json:"bdstoken"`
					} `json:"data"`
				}
				if json.Unmarshal(tpl.RawBody, &v) == nil && v.Errno == 0 {
					bdstoken = v.Data.Bdstoken
				}
			}
			return true, bdstoken, "user getinfo"
		}
	}
	return false, "", "百度网盘未确认登录态"
}

// FetchBaiduBdstoken 用完整 Cookie 从百度网盘主页获取 bdstoken，并确认登录态有效。
func FetchBaiduBdstoken(cookie string) (string, error) {
	ok, bd, reason := VerifyBaiduLogin(cookie)
	if ok && bd != "" {
		return bd, nil
	}
	if ok {
		return "", &DriveError{Msg: "登录有效但暂未返回 bdstoken（" + reason + "）", Drive: Baidu}
	}
	return "", &DriveError{Msg: reason, Drive: Baidu}
}

// bdstoken 从网盘首页提取 bdstoken（创建目录等写接口需要）。
func (a *baiduAdapter) bdstoken(creds Credentials) (string, error) {
	if v := strings.TrimSpace(creds["bdstoken"]); v != "" {
		return v, nil
	}
	return FetchBaiduBdstoken(creds.Cookie())
}

func (a *baiduAdapter) GetShareInfo(share *ShareParseResult, creds Credentials) (*ShareInfo, error) {
	ids, err := a.resolveShare(share.ShareCode, share.Passcode, creds)
	if err != nil {
		return nil, err
	}
	bd := firstNonEmpty(creds["bdstoken"], ids["bdstoken"])
	target := baiduAPI + "/share/wxlist?uk=" + ids["uk"] + "&shareid=" + ids["shareid"] +
		"&dir=&clienttype=8&channel=chunlei&web=1&app_id=" + baiduAppID + "&bdstoken=" + bd
	res, err := core.DoRequest("GET", target, a.headers(creds), nil, 0)
	if err != nil {
		return nil, err
	}
	m, err := decodeResp(res)
	if err != nil {
		return nil, err
	}
	if err := errOf(m, Baidu); err != nil {
		return nil, err
	}
	files := []ShareFile{}
	for _, f := range asArr(m["list"]) {
		item := asMap(f)
		path := asStr(item["path"])
		name := path
		if idx := len(path) - 1; idx >= 0 && path[idx] == '/' {
			name = path[:idx]
		}
		if name == "" {
			name = asStr(item["server_filename"])
		}
		for i := len(name) - 1; i >= 0; i-- {
			if name[i] == '/' {
				name = name[i+1:]
				break
			}
		}
		files = append(files, ShareFile{
			ID: asStr(item["fs_id"]), Name: name, Size: asInt64(item["size"]),
			IsDir: asInt64(item["isdir"]) == 1, Path: path,
		})
	}
	return &ShareInfo{
		Drive: Baidu, ShareCode: share.ShareCode, Passcode: share.Passcode,
		Title: asStr(m["share_title"]), RootFileID: "0", Files: files,
		Extra: map[string]string{"uk": ids["uk"], "shareid": ids["shareid"], "bdstoken": bd},
	}, nil
}

func (a *baiduAdapter) SaveToDrive(share *ShareInfo, fileIDs []string, targetDir string, creds Credentials) (*SaveResult, error) {
	uk, sid := share.Extra["uk"], share.Extra["shareid"]
	if uk == "" || sid == "" {
		ids, err := a.resolveShare(share.ShareCode, share.Passcode, creds)
		if err != nil {
			return nil, err
		}
		uk, sid = ids["uk"], ids["shareid"]
	}
	if targetDir == "" {
		targetDir = "/"
	}
	bd := firstNonEmpty(creds["bdstoken"], share.Extra["bdstoken"])
	target := baiduAPI + "/share/transfer?shareid=" + sid + "&uk=" + uk +
		"&to=" + url.QueryEscape(targetDir) + "&channel=chunlei&web=1&app_id=" + baiduAppID + "&bdstoken=" + bd + "&clienttype=0"
	list := make([]map[string]any, 0, len(fileIDs))
	for _, id := range fileIDs {
		var n int64
		_, _ = parseNum(id, &n)
		list = append(list, map[string]any{"fs_id": n})
	}
	v := url.Values{"filelist": {dbJSON(list)}}
	res, derr := PostForm(target, v, a.headers(creds))
	if derr != nil {
		return nil, derr
	}
	m, err := decodeResp(res)
	if err != nil {
		return nil, err
	}
	if err := errOf(m, Baidu); err != nil {
		return nil, err
	}
	return &SaveResult{SavedIDs: fileIDs, TargetDir: targetDir}, nil
}

func (a *baiduAdapter) ListFiles(dirID string, creds Credentials) ([]DriveFile, error) {
	if dirID == "" {
		dirID = "/"
	}
	target := baiduAPI + "/api/list?dir=" + url.QueryEscape(dirID) + "&app_id=" + baiduAppID +
		"&bdstoken=" + creds["bdstoken"] + "&num=100&order=name&desc=0"
	res, err := core.DoRequest("GET", target, a.headers(creds), nil, 0)
	if err != nil {
		return nil, err
	}
	m, err := decodeResp(res)
	if err != nil {
		return nil, err
	}
	if err := errOf(m, Baidu); err != nil {
		return nil, err
	}
	out := []DriveFile{}
	for _, f := range asArr(m["list"]) {
		item := asMap(f)
		name := asStr(item["server_filename"])
		if name == "" {
			name = lastPathSeg(asStr(item["path"]))
		}
		out = append(out, DriveFile{
			ID: asStr(item["fs_id"]), Name: name, Size: asInt64(item["size"]),
			IsDir: asInt64(item["isdir"]) == 1, ParentID: dirID,
		})
	}
	return out, nil
}

func (a *baiduAdapter) GetDownloadUrl(fileID string, creds Credentials, _ map[string]string) (*DownloadLink, error) {
	target := baiduAPI + "/rest/2.0/metainfo?method=getfilemeta&dlink=1&fs_id=" + fileID + "&app_id=" + baiduAppID
	res, err := core.DoRequest("GET", target, a.headers(creds), nil, 0)
	if err != nil {
		return nil, err
	}
	m, err := decodeResp(res)
	if err != nil {
		return nil, err
	}
	list := asArr(m["list"])
	if len(list) == 0 {
		return nil, &DriveError{Msg: "百度未返回下载地址", Drive: Baidu}
	}
	item := asMap(list[0])
	u := stringsReplace(asStr(item["dlink"]), "&amp;", "&")
	if u == "" {
		return nil, &DriveError{Msg: "百度未返回下载地址，请确认 BDUSS 有效", Drive: Baidu}
	}
	return &DownloadLink{
		URL: u, Headers: map[string]string{"User-Agent": "pan.baidu.com", "Referer": "https://pan.baidu.com/"},
		Filename: asStr(item["server_filename"]), Size: asInt64(item["size"]),
	}, nil
}

func (a *baiduAdapter) CheckAuth(creds Credentials) (AuthCheckResult, error) {
	if creds.Cookie() == "" {
		return AuthCheckResult{Valid: false, Message: "缺少百度 BDUSS Cookie"}, nil
	}
	withBdstoken := func(token string) AuthCheckResult {
		updated := Credentials{}
		for k, v := range creds {
			updated[k] = v
		}
		updated["bdstoken"] = token
		return AuthCheckResult{Valid: true, Message: "登录有效", Refreshed: updated}
	}
	bd := strings.TrimSpace(creds["bdstoken"])
	localsTried := false
	// 扫码刚完成时可能还没有 bdstoken；先从网盘主页 window.locals 确认登录态并补齐，
	// 避免紧接着点「检测」时 /api/quota 因缺 bdstoken 或同步延迟返回「用户未登录」。
	if bd == "" {
		localsTried = true
		if fetched, err := FetchBaiduBdstoken(creds.Cookie()); err == nil && fetched != "" {
			return withBdstoken(fetched), nil
		}
	}
	target := baiduAPI + "/api/quota?app_id=" + baiduAppID + "&web=1&clienttype=0&check_free=1"
	if bd != "" {
		target += "&bdstoken=" + url.QueryEscape(bd)
	}
	res, err := core.DoRequest("GET", target, mergeHeaders(a.headers(creds),
		map[string]string{"X-Requested-With": "XMLHttpRequest"}), nil, 12*time.Second)
	if err != nil {
		return AuthCheckResult{Valid: false, Message: core.FriendlyNetError(err), NetworkError: true}, nil
	}
	m, err := decodeResp(res)
	if err != nil {
		return AuthCheckResult{Valid: false, Message: err.Error(), NetworkError: true}, nil
	}
	valid := asInt64(m["errno"]) == 0
	msg := asStr(m["errmsg"])
	if !valid && !localsTried {
		// /api/quota 报「用户未登录」时再用网盘主页二次确认，容忍百度登录态同步延迟。
		if fetched, ferr := FetchBaiduBdstoken(creds.Cookie()); ferr == nil && fetched != "" {
			return withBdstoken(fetched), nil
		}
	}
	if valid {
		msg = "登录有效"
	} else if msg == "" {
		msg = "BDUSS 已失效"
	}
	return AuthCheckResult{Valid: valid, Message: msg}, nil
}

// RefreshAuth 免扫码续期百度登录态：用长效 BDUSS 重新换发 STOKEN/PTOKEN 与 bdstoken。
// BDUSS 的有效期远长于 STOKEN（后者通常在数小时至数天后失效），定期滚动更新可让账号长期保持在线。
func (a *baiduAdapter) RefreshAuth(creds Credentials) (Credentials, error) {
	jar := core.ParseCookieHeader(creds.Cookie())
	if jar["BDUSS"] == "" {
		return nil, &DriveError{Msg: "百度 Cookie 缺少 BDUSS，需重新扫码", Drive: Baidu}
	}
	out := copyCreds(creds)
	// /disk/main 既校验 BDUSS 又返回最新 bdstoken；同步延迟时先不阻断 STOKEN 换发
	if bd, err := FetchBaiduBdstoken(creds.Cookie()); err == nil && bd != "" {
		out["bdstoken"] = bd
	}
	// 用 BDUSS 走 passport auth hop（含 302 跳转链）换发 pan 域 STOKEN/PANPSC/PTOKEN 等会话 Cookie
	if refreshed := BaiduAuthHop(creds); len(refreshed) > 0 {
		for k, v := range refreshed {
			if v != "" {
				jar[k] = v
			}
		}
	}
	// 无论 passport 是否短暂失败，都保留原 BDUSS 与最新 bdstoken
	if jar["BDUSS"] == "" {
		jar["BDUSS"] = core.ParseCookieHeader(creds.Cookie())["BDUSS"]
	}
	out["cookie"] = core.StringifyCookies(jar)
	return out, nil
}
