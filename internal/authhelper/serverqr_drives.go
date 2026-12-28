package authhelper

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"
	"panshelve/internal/core"
	"panshelve/internal/drives"
)

// 二维码渲染尺寸（与夸克一致，固定 256px，无需用户调节）。
const qrImageSize = 256

func qrDataURL(content string) (string, error) {
	png, err := qrcode.Encode(content, qrcode.Medium, qrImageSize)
	if err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), nil
}

// startQRForDrive 调用各网盘官方 Web 端二维码接口，返回可直接展示的二维码图片、
// 提示文案、以及轮询所需参数（token/meta）。
func startQRForDrive(t drives.DriveType) (qrData, message, token string, meta map[string]string, err error) {
	switch t {
	case drives.Quark:
		return startQuarkQR()
	case drives.Baidu:
		return startBaiduQR()
	case drives.Pan115:
		return startPan115QR()
	case drives.Aliyun:
		return startAliyunQR()
	default:
		return "", "", "", nil, fmt.Errorf("不支持的网盘类型: %s", t)
	}
}

func pollQRForDrive(t drives.DriveType, token string, meta map[string]string) (drives.Credentials, string, string) {
	switch t {
	case drives.Quark:
		return pollQuarkQR(token)
	case drives.Baidu:
		return pollBaiduQR(meta)
	case drives.Pan115:
		return pollPan115QR(meta)
	case drives.Aliyun:
		return pollAliyunQR(meta)
	default:
		return nil, "failed", "不支持的网盘类型"
	}
}

// ---------------- 夸克 ----------------

func startQuarkQR() (string, string, string, map[string]string, error) {
	q := url.Values{}
	q.Set("client_id", "532")
	q.Set("v", "1.2")
	q.Set("request_id", randomUUID())
	res, err := core.DoRequest("GET", "https://uop.quark.cn/cas/ajax/getTokenForQrcodeLogin?"+q.Encode(),
		map[string]string{"Referer": "https://pan.quark.cn/", "Accept": "application/json"}, nil, 12*time.Second)
	if err != nil {
		return "", "", "", nil, fmt.Errorf("获取夸克登录二维码失败：%w", err)
	}
	var tokenResp struct {
		Status  int    `json:"status"`
		Message string `json:"message"`
		Data    struct {
			Members struct {
				Token string `json:"token"`
			} `json:"members"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.RawBody, &tokenResp); err != nil || tokenResp.Status != 2000000 || tokenResp.Data.Members.Token == "" {
		return "", "", "", nil, fmt.Errorf("获取夸克登录二维码失败：%s", tokenResp.Message)
	}
	token := tokenResp.Data.Members.Token
	qrURL := url.Values{}
	qrURL.Set("token", token)
	qrURL.Set("client_id", "532")
	qrURL.Set("ssb", "weblogin")
	qrURL.Set("uc_param_str", "")
	qrURL.Set("uc_biz_str", "S:custom|OPT:SAREA@0|OPT:IMMERSIVE@1|OPT:BACK_BTN_STYLE@0")
	qrData, err := qrDataURL("https://su.quark.cn/4_eMHBJ?" + qrURL.Encode())
	if err != nil {
		return "", "", "", nil, err
	}
	return qrData, "请使用夸克 App 扫描二维码并在手机上确认登录", token, nil, nil
}

// ---------------- 百度网盘 ----------------

// 百度 qrbdusslogin 返回的是 loosened JSON（单双引号混用、JSONP 包裹、数值/字符串混用），
// 字段提取统一兼容两种引号与数值形式。
var reBaiduSession = regexp.MustCompile(`['"]session['"]\s*:\s*\{`)

func baiduField(body, name string) string {
	re := regexp.MustCompile(`(?:^|[{,\[\s])['"]?` + regexp.QuoteMeta(name) + `['"]?\s*:\s*(?:['"]([^'"]*)['"]|([^,}\s]+))`)
	for _, m := range re.FindAllStringSubmatch(body, -1) {
		v := strings.TrimSpace(m[1] + m[2])
		if v != "" && v != "null" && v != "undefined" {
			return baiduUnescape(v)
		}
	}
	return ""
}

func baiduUnescape(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	if out, err := strconv.Unquote(`"` + strings.ReplaceAll(s, `"`, `\"`) + `"`); err == nil {
		return out
	}
	return strings.ReplaceAll(s, `\/`, "/")
}

func absorbBaiduCookies(dst map[string]string, values []string) {
	for k, v := range drives.ParseSetCookiesForDomain(values, "baidu.com") {
		if v != "" {
			dst[k] = v
		}
	}
}

func baiduTokenValue(raw string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.Trim(raw, `"`), `\/`, "/"))
}

func baiduSessionCookies(raw string) map[string]string {
	out := map[string]string{}
	if raw == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func startBaiduQR() (string, string, string, map[string]string, error) {
	ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
	gid := baiduGID()
	q := url.Values{}
	q.Set("lp", "pc")
	q.Set("qrloginfrom", "pc")
	q.Set("gid", gid)
	q.Set("oauthLog", "")
	q.Set("apiver", "v3")
	q.Set("tpl", "netdisk")
	q.Set("logPage", "traceId:pc_loginv4,logPage:loginv4")
	q.Set("tt", ts)
	q.Set("_", ts)
	res, err := core.DoRequest("GET", "https://passport.baidu.com/v2/api/getqrcode?"+q.Encode(),
		map[string]string{"Referer": "https://passport.baidu.com/", "Accept": "application/json"}, nil, 12*time.Second)
	if err != nil {
		return "", "", "", nil, fmt.Errorf("获取百度登录二维码失败：%w", err)
	}
	var tr struct {
		Errno  int    `json:"errno"`
		Sign   string `json:"sign"`
		ImgURL string `json:"imgurl"`
		Prompt string `json:"prompt"`
	}
	if err := json.Unmarshal(res.RawBody, &tr); err != nil || tr.Errno != 0 || tr.Sign == "" || tr.ImgURL == "" {
		return "", "", "", nil, fmt.Errorf("获取百度登录二维码失败：%s", firstNonEmpty(tr.Prompt, "上游未返回二维码"))
	}
	imgURL := tr.ImgURL
	if strings.HasPrefix(imgURL, "//") {
		imgURL = "https:" + imgURL
	} else if !strings.HasPrefix(imgURL, "http") {
		imgURL = "https://" + imgURL
	}
	// 保留 getqrcode 下发的 BAIDUID 等会话 Cookie，unicast 与 qrbdusslogin 必须同会话。
	session := drives.ParseSetCookiesForDomain(res.Header.Values("Set-Cookie"), "baidu.com")
	img, err := core.DoRequest("GET", imgURL,
		mergeBaiduHeaders(session, "https://passport.baidu.com/"), nil, 12*time.Second)
	if err != nil || img.Status < 200 || img.Status >= 300 || len(img.RawBody) == 0 {
		return "", "", "", nil, fmt.Errorf("下载百度二维码图片失败")
	}
	absorbBaiduCookies(session, img.Header.Values("Set-Cookie"))
	sessionJSON, _ := json.Marshal(session)
	qrData := "data:image/png;base64," + base64.StdEncoding.EncodeToString(img.RawBody)
	return qrData, "请使用百度 App 或百度网盘 App 扫描二维码并在手机上确认登录", "",
		map[string]string{"sign": tr.Sign, "gid": gid, "cookies": string(sessionJSON)}, nil
}

// baiduGID 生成百度登录会话的 32 位设备/会话标识，整次扫码流程保持一致。
func baiduGID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return strings.ToUpper(hex.EncodeToString(b))
}

// stripJSONP 从 JSONP 回调体中提取 JSON 对象字符串。
func stripJSONP(raw []byte) []byte {
	s := strings.TrimSpace(string(raw))
	if start := strings.IndexByte(s, '{'); start >= 0 {
		if end := strings.LastIndexByte(s, '}'); end > start {
			return []byte(s[start : end+1])
		}
	}
	return raw
}

func pollBaiduQR(meta map[string]string) (drives.Credentials, string, string) {
	sign := meta["sign"]
	if sign == "" {
		return nil, "failed", "百度二维码参数缺失，请刷新"
	}
	sessionCookies := baiduSessionCookies(meta["cookies"])
	ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
	q := url.Values{}
	q.Set("channel_id", sign)
	if gid := meta["gid"]; gid != "" {
		q.Set("gid", gid)
	}
	q.Set("tpl", "netdisk")
	q.Set("_sdkFrom", "1")
	q.Set("apiver", "v3")
	q.Set("tt", ts)
	q.Set("_", ts)
	// 百度 unicast 为长轮询，未扫码时服务端会保持连接约 30 秒才返回 errno=1；
	// 客户端超时必须大于 30 秒，否则每次都在服务端推送登录态前提前断开，扫码后无任何反应。
	res, err := core.DoRequest("GET", "https://passport.baidu.com/channel/unicast?"+q.Encode(),
		mergeBaiduHeaders(sessionCookies, "https://passport.baidu.com/"), nil, 36*time.Second)
	if err != nil {
		return nil, "waiting", "" // 长轮询未扫码会超时，属正常等待
	}
	absorbBaiduCookies(sessionCookies, res.Header.Values("Set-Cookie"))
	defer func() {
		if raw, merr := json.Marshal(sessionCookies); merr == nil {
			meta["cookies"] = string(raw)
		}
	}()
	var u struct {
		Errno    int    `json:"errno"`
		Prompt   string `json:"prompt"`
		ChannelV string `json:"channel_v"`
	}
	if err := json.Unmarshal(stripJSONP(res.RawBody), &u); err != nil {
		return nil, "waiting", ""
	}
	if u.Errno != 0 {
		if u.Errno == 2 || strings.Contains(strings.ToLower(u.Prompt), "过期") ||
			strings.Contains(strings.ToLower(u.Prompt), "失效") {
			return nil, "expired", "百度二维码已过期，请点击「刷新二维码」"
		}
		return nil, "waiting", ""
	}
	if u.ChannelV == "" {
		return nil, "waiting", ""
	}
	var cv struct {
		Status int    `json:"status"`
		V      string `json:"v"` // 临时 BDUSS
	}
	if err := json.Unmarshal([]byte(u.ChannelV), &cv); err != nil {
		return nil, "waiting", ""
	}
	if cv.Status == 1 {
		return nil, "scanned", "已扫码，请在手机上确认登录"
	}
	if cv.Status != 0 || cv.V == "" {
		return nil, "waiting", ""
	}
	// 用临时 BDUSS 走百度 qrbdusslogin 换取完整的 BDUSS/STOKEN/PTOKEN Cookie。
	// 不跟随 3xx：正式登录态由该响应的 Set-Cookie 下发，跟随跳转会丢失 Cookie。
	var creds drives.Credentials
	var status, message, lastNetErr string
	tempBDUSS := baiduTokenValue(cv.V)
	for i := 0; i < 3; i++ {
		if i > 0 {
			time.Sleep(800 * time.Millisecond)
		}
		lt := strconv.FormatInt(time.Now().UnixMilli(), 10)
		lq := url.Values{}
		lq.Set("v", lt)
		lq.Set("bduss", tempBDUSS)
		// u 必须与二维码来源一致指向百度网盘；留空会导致换发出无法被 pan.baidu.com 认可的登录态。
		lq.Set("u", "https://pan.baidu.com/disk/home")
		lq.Set("loginVersion", "v4")
		lq.Set("qrcode", "1")
		lq.Set("tpl", "netdisk")
		lq.Set("apiver", "v3")
		lq.Set("tt", lt)
		lq.Set("traceid", "")
		lq.Set("time", strconv.FormatInt(time.Now().Unix(), 10))
		lq.Set("alg", "v3")
		lq.Set("sig", "")
		lq.Set("elapsed", "7")
		lq.Set("shaOne", "")
		lq.Set("rinfo", `{"fuid":""}`)
		lq.Set("callback", "tangram_"+lt)
		login, lerr := core.DoRequestNoRedirect("GET", "https://passport.baidu.com/v3/login/main/qrbdusslogin?"+lq.Encode(),
			mergeBaiduHeaders(sessionCookies, "https://passport.baidu.com/"), nil, 16*time.Second)
		if lerr != nil {
			lastNetErr = core.FriendlyNetError(lerr)
			status, message = "waiting", ""
			continue
		}
		absorbBaiduCookies(sessionCookies, login.Header.Values("Set-Cookie"))
		creds, status, message = baiduLoginCredentialsWithStatus(tempBDUSS, sessionCookies,
			login.Header.Values("Set-Cookie"), login.Text(), login.Status)
		if status == "success" || status == "expired" || status == "failed" {
			break // 临时凭证已过期或明确失败时，重试同一个 v 不会成功
		}
	}
	if status == "waiting" && lastNetErr != "" {
		return nil, "failed", "百度登录换票失败：" + lastNetErr
	}
	if status != "success" {
		core.LogWarn("ServerQR", "百度换票失败: "+message)
		return nil, status, message
	}
	// 换票只返回临时 BDUSS（与 unicast 的 v 相同）说明并未换发正式登录态，不能入库。
	gotJar := core.ParseCookieHeader(creds.Cookie())
	if gotJar["BDUSS"] == "" || gotJar["BDUSS"] == tempBDUSS {
		return nil, "failed", "百度扫码换票未获得正式登录态，请刷新二维码重新扫码"
	}
	// 无论换票是否已带 STOKEN，都必须走 passport auth hop（含 302 跳转链）换取
	// pan.baidu.com 域专属的 STOKEN / PANPSC / csrfToken，并清理 BAIDUID 尾缀。
	if hop := drives.BaiduAuthHop(creds); len(hop) > 0 {
		for k, v := range hop {
			if v != "" {
				gotJar[k] = v
			}
		}
		creds["cookie"] = core.StringifyCookies(gotJar)
	}
	// 登录态刚换发时百度各服务间可能短暂不同步，短重试确认并补 bdstoken；
	// 已换得正式 BDUSS 时仍允许保存，后台保活/检测会继续复检与自动续签，避免反复要求用户扫码。
	reason := ""
	for i := 0; i < 4; i++ {
		if i > 0 {
			time.Sleep(700 * time.Millisecond)
		}
		if ok, bt, why := drives.VerifyBaiduLogin(creds.Cookie()); ok {
			if bt != "" {
				creds["bdstoken"] = bt
			}
			core.LogInfo("ServerQR", "百度扫码换票成功，网盘登录态已确认")
			return creds, "success", ""
		} else {
			reason = why
		}
	}
	names := make([]string, 0, len(gotJar))
	for k := range gotJar {
		names = append(names, k)
	}
	core.LogWarn("ServerQR", "百度换票已获正式 BDUSS，网盘登录态暂未同步（"+reason+"），保存凭据等待后台续签；Cookie 字段："+strings.Join(names, ","))
	return creds, "success", ""
}

func mergeBaiduHeaders(sessionCookies map[string]string, referer string) map[string]string {
	h := map[string]string{
		"Referer":         referer,
		"Accept":          "application/json, text/plain, */*",
		"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
	}
	if c := core.StringifyCookies(sessionCookies); c != "" {
		h["Cookie"] = c
	}
	return h
}

// baiduLoginCredentials 从 qrbdusslogin 响应还原完整百度登录 Cookie。
// unicast 的 channel_v.v 只是临时 BDUSS，必须经 qrbdusslogin 换票并检查错误码；
// 百度响应体单双引号混用，且可能同时在 data.session 与 Set-Cookie 中返回登录态，需合并提取。
func baiduLoginCredentials(tempBDUSS string, sessionCookies map[string]string, setCookies []string, body string) (drives.Credentials, string, string) {
	return baiduLoginCredentialsWithStatus(tempBDUSS, sessionCookies, setCookies, body, 200)
}

func baiduLoginCredentialsWithStatus(tempBDUSS string, sessionCookies map[string]string, setCookies []string, body string, httpStatus int) (drives.Credentials, string, string) {
	// 错误码优先取 errInfo.no，其次 code / errno（兼容 JSONP、数值与字符串形式）。
	errInfo := ""
	if idx := strings.Index(body, "errInfo"); idx >= 0 {
		errInfo = body[idx:]
		if end := strings.IndexByte(errInfo, '}'); end >= 0 {
			errInfo = errInfo[:end+1]
		}
	}
	if errInfo == "" {
		errInfo = body
	}
	code := firstNonEmpty(baiduField(errInfo, "no"), baiduField(body, "code"), baiduField(body, "errno"), baiduField(body, "errcode"))
	errNo := baiduField(body, "errno")
	if (code != "" && code != "0") || (errNo != "" && errNo != "0") || httpStatus >= 400 {
		msg := firstNonEmpty(
			baiduField(errInfo, "msg"), baiduField(body, "msg"),
			baiduField(body, "message"), baiduField(body, "error_msg"), baiduField(body, "show_msg"),
		)
		// 310005「验证信息已过期」表示临时 BDUSS 与扫码会话不匹配或已失效，
		// 必须重新生成二维码，不能再复用同一个 v 反复换票。
		if code == "310005" || errNo == "310005" || strings.Contains(msg, "过期") ||
			strings.Contains(msg, "失效") || strings.Contains(msg, "重新验证") {
			return nil, "expired", "百度登录凭证已过期，请点击「刷新二维码」重新扫码"
		}
		if msg == "" {
			msg = "百度登录换取登录态失败（HTTP " + strconv.Itoa(httpStatus) +
				"，错误码 " + firstNonEmpty(code, "-") + "，响应：" + baiduRedactedSnippet(body) + "）"
		}
		return nil, "failed", "百度登录失败：" + msg
	}
	cookies := drives.ParseSetCookiesForDomain(setCookies, "baidu.com")
	session := ""
	if idx := reBaiduSession.FindStringIndex(body); len(idx) == 2 {
		session = body[idx[1]:]
	}
	sessionBDUSS := baiduField(session, "bduss")
	bduss := firstNonEmpty(cookies["BDUSS"], sessionBDUSS)
	if bduss == "" {
		if httpStatus >= 300 && httpStatus < 400 {
			return nil, "failed", "百度登录跳转未下发正式 BDUSS Cookie，请重新扫码"
		}
		bduss = tempBDUSS // 兼容仅返回 code=0、靠临时 BDUSS 继续的老响应
	}
	if bduss == "" {
		return nil, "failed", "百度未返回 BDUSS，请重新扫码"
	}
	jar := map[string]string{"BDUSS": bduss}
	for k, v := range sessionCookies {
		if v != "" {
			jar[k] = v
		}
	}
	for k, v := range cookies {
		if v != "" {
			jar[k] = v
		}
	}
	if v := baiduField(session, "stoken"); v != "" {
		jar["STOKEN"] = v
	}
	if v := baiduField(session, "ptoken"); v != "" {
		jar["PTOKEN"] = v
	}
	return drives.Credentials{"cookie": core.StringifyCookies(jar)}, "success", ""
}

// baiduRedactedSnippet 为排障保留少量上游响应文本，同时避免把凭据写入日志或提示。
func baiduRedactedSnippet(body string) string {
	re := regexp.MustCompile(`(?i)(bduss|stoken|ptoken|session|access_token)['"]?\s*:\s*['"]?[^,'"}\s]+`)
	s := re.ReplaceAllString(body, "$1=***")
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "\r", " ")
	s = strings.TrimSpace(s)
	if len(s) > 180 {
		s = s[:180] + "..."
	}
	return s
}

// ---------------- 115 网盘 ----------------

func startPan115QR() (string, string, string, map[string]string, error) {
	res, err := core.DoRequest("GET", "https://qrcodeapi.115.com/api/1.0/web/1.0/token/",
		map[string]string{"Referer": "https://115.com/", "Accept": "application/json"}, nil, 12*time.Second)
	if err != nil {
		return "", "", "", nil, fmt.Errorf("获取 115 登录二维码失败：%w", err)
	}
	var tr struct {
		State int `json:"state"`
		Data  struct {
			UID    string `json:"uid"`
			Time   int64  `json:"time"`
			Sign   string `json:"sign"`
			QRCode string `json:"qrcode"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.RawBody, &tr); err != nil || tr.State != 1 || tr.Data.UID == "" || tr.Data.QRCode == "" {
		return "", "", "", nil, fmt.Errorf("获取 115 登录二维码失败：上游未返回有效二维码")
	}
	qrData, err := qrDataURL(tr.Data.QRCode)
	if err != nil {
		return "", "", "", nil, err
	}
	return qrData, "请使用 115 网盘 App 扫描二维码并在手机上确认登录", "",
		map[string]string{
			"uid":  tr.Data.UID,
			"time": strconv.FormatInt(tr.Data.Time, 10),
			"sign": tr.Data.Sign,
		}, nil
}

// 115 状态接口是长轮询（未扫码时服务端会保持约 30 秒），必须带 _ 时间戳参数，
// 且客户端超时大于服务端保持时间，否则扫码确认后响应容易被提前断开。
// 注意：顶层 state=1 仅表示「接口请求成功」，真正的扫码状态在 data.status
// （0 等待 / 1 已扫码 / 2 已确认 / -1 过期 / -2 取消）；旧版接口会把状态直接放在顶层 state。
func pollPan115QR(meta map[string]string) (drives.Credentials, string, string) {
	q := url.Values{}
	q.Set("uid", meta["uid"])
	q.Set("time", meta["time"])
	q.Set("sign", meta["sign"])
	q.Set("_", strconv.FormatInt(time.Now().Unix(), 10))
	res, err := core.DoRequest("GET", "https://qrcodeapi.115.com/get/status/?"+q.Encode(),
		map[string]string{"Referer": "https://115.com/", "Accept": "application/json"}, nil, 38*time.Second)
	if err != nil {
		return nil, "waiting", "" // 长轮询未扫码会超时，属正常等待
	}
	switch parsePan115Status(res.RawBody) {
	case 0:
		return nil, "waiting", ""
	case 1:
		return nil, "scanned", "已扫码，请在手机上确认登录"
	case -1:
		return nil, "expired", "二维码已过期，请点击「刷新二维码」"
	case -2:
		return nil, "failed", "扫码登录已取消，请重新获取二维码"
	case 2:
		return exchangePan115QRCredentials(meta["uid"])
	default:
		return nil, "waiting", ""
	}
}

// parsePan115Status 从 115 状态响应中提取扫码状态，兼容 data.status 与旧版顶层 state。
func parsePan115Status(raw []byte) int {
	var st struct {
		State int `json:"state"`
		Data  struct {
			Status *int `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return 0
	}
	if st.Data.Status != nil {
		return *st.Data.Status
	}
	if st.State == 1 {
		return 0 // 顶层 state=1 且 data.status 缺省 = 接口成功、等待扫码
	}
	return st.State
}

// exchangePan115QRCredentials 绑定 tv 设备换取登录 Cookie，避免把用户常用 Web/移动端挤下线。
// 新版接口把 UID/CID/SEID/KID 放在 data.cookie 对象中，旧版平铺在 data 下，两者均兼容。
func exchangePan115QRCredentials(uid string) (drives.Credentials, string, string) {
	form := url.Values{}
	form.Set("app", "tv")
	form.Set("account", uid)
	var lastMsg string
	for i := 0; i < 3; i++ {
		if i > 0 {
			time.Sleep(700 * time.Millisecond)
		}
		login, err := core.PostForm("https://passportapi.115.com/app/1.0/tv/1.0/login/qrcode/", form,
			map[string]string{"Referer": "https://115.com/", "User-Agent": core.BrowserUA})
		if err != nil {
			lastMsg = core.FriendlyNetError(err)
			continue
		}
		creds, status, message := parsePan115Login(login.RawBody)
		if status == "success" || status == "expired" {
			return creds, status, message
		}
		lastMsg = message
	}
	return nil, "failed", "换取 115 登录态失败：" + lastMsg
}

func parsePan115Login(raw []byte) (drives.Credentials, string, string) {
	var lr struct {
		State   int    `json:"state"`
		Code    int    `json:"code"`
		Errno   int    `json:"errno"`
		Message string `json:"message"`
		Error   string `json:"error"`
		Data    struct {
			Cookie map[string]string `json:"cookie"`
			UID    string            `json:"UID"`
			CID    string            `json:"CID"`
			SEID   string            `json:"SEID"`
			KID    string            `json:"KID"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &lr); err != nil {
		return nil, "failed", "115 返回非 JSON 登录结果"
	}
	cookie := map[string]string{}
	for k, v := range lr.Data.Cookie {
		if v != "" {
			cookie[k] = v
		}
	}
	for k, v := range map[string]string{
		"UID": lr.Data.UID, "CID": lr.Data.CID, "SEID": lr.Data.SEID, "KID": lr.Data.KID,
	} {
		if v != "" && cookie[k] == "" {
			cookie[k] = v
		}
	}
	if cookie["UID"] != "" && cookie["SEID"] != "" {
		return drives.Credentials{"cookie": core.StringifyCookies(cookie)}, "success", ""
	}
	if lr.Code == 40101017 || lr.Errno == 40101017 {
		return nil, "expired", "115 扫码凭证已失效，请点击「刷新二维码」重新扫码"
	}
	return nil, "failed", firstNonEmpty(lr.Message, lr.Error, "115 未返回有效登录 Cookie")
}

// ---------------- 阿里云盘 ----------------

func startAliyunQR() (string, string, string, map[string]string, error) {
	q := url.Values{}
	q.Set("appName", "aliyun_drive")
	q.Set("fromSite", "52")
	q.Set("appEntrance", "web")
	q.Set("isMobile", "false")
	q.Set("lang", "zh_CN")
	q.Set("returnUrl", "")
	q.Set("bizParams", "")
	q.Set("_bx-v", "2.0.31")
	res, err := core.DoRequest("GET", "https://passport.aliyundrive.com/newlogin/qrcode/generate.do?"+q.Encode(),
		map[string]string{"Referer": "https://www.aliyundrive.com/", "Accept": "application/json"}, nil, 12*time.Second)
	if err != nil {
		return "", "", "", nil, fmt.Errorf("获取阿里云盘登录二维码失败：%w", err)
	}
	var tr struct {
		Content struct {
			Data struct {
				CK          string `json:"ck"`
				T           int64  `json:"t"`
				CodeContent string `json:"codeContent"`
			} `json:"data"`
			Success bool `json:"success"`
		} `json:"content"`
	}
	if err := json.Unmarshal(res.RawBody, &tr); err != nil || !tr.Content.Success || tr.Content.Data.CodeContent == "" || tr.Content.Data.CK == "" {
		return "", "", "", nil, fmt.Errorf("获取阿里云盘登录二维码失败：上游未返回有效二维码")
	}
	qrData, err := qrDataURL(tr.Content.Data.CodeContent)
	if err != nil {
		return "", "", "", nil, err
	}
	return qrData, "请使用阿里云盘 App 扫描二维码并在手机上确认登录", "",
		map[string]string{"ck": tr.Content.Data.CK, "t": strconv.FormatInt(tr.Content.Data.T, 10)}, nil
}

func pollAliyunQR(meta map[string]string) (drives.Credentials, string, string) {
	endpoint := "https://passport.aliyundrive.com/newlogin/qrcode/query.do?" + url.Values{
		"appName": {"aliyun_drive"}, "fromSite": {"52"}, "_bx-v": {"2.0.31"},
	}.Encode()
	form := url.Values{}
	form.Set("t", meta["t"])
	form.Set("ck", meta["ck"])
	form.Set("appName", "aliyun_drive")
	form.Set("appEntrance", "web")
	form.Set("isMobile", "false")
	form.Set("lang", "zh_CN")
	form.Set("returnUrl", "")
	form.Set("fromSite", "52")
	form.Set("bizParams", "")
	form.Set("navlanguage", "zh-CN")
	form.Set("navPlatform", "MacIntel")
	res, err := core.PostForm(endpoint, form, map[string]string{
		"Referer": "https://www.aliyundrive.com/", "Accept": "application/json",
	})
	if err != nil {
		return nil, "waiting", ""
	}
	var qr struct {
		Content struct {
			Data struct {
				QRCodeStatus string `json:"qrCodeStatus"`
				BizExt       string `json:"bizExt"`
			} `json:"data"`
			Success bool `json:"success"`
		} `json:"content"`
	}
	if err := json.Unmarshal(res.RawBody, &qr); err != nil || !qr.Content.Success {
		return nil, "waiting", ""
	}
	switch qr.Content.Data.QRCodeStatus {
	case "NEW":
		return nil, "waiting", ""
	case "SCANED":
		return nil, "scanned", "已扫码，请在手机上确认登录"
	case "EXPIRED":
		return nil, "expired", "二维码已过期，请点击「刷新二维码」"
	case "CANCELED":
		return nil, "failed", "扫码登录已取消，请重新获取二维码"
	case "CONFIRMED":
		creds, message := parseAliyunBizExt(qr.Content.Data.BizExt)
		if creds == nil {
			return nil, "failed", message
		}
		// 始终用 refresh_token 向 api.aliyundrive.com 换取规范的 access_token / drive_id，
		// bizExt 里的 accessToken 可能属于 passport 会话，直接用于接口会立刻被判失效。
		if adapter, ok := drives.GetAdapter(drives.Aliyun); ok {
			if refreshed, rerr := adapter.RefreshAuth(creds); rerr == nil && refreshed["accessToken"] != "" {
				creds = refreshed
			} else if creds["accessToken"] == "" {
				return nil, "failed", "阿里云盘换取访问令牌失败，请重新扫码"
			}
		}
		return creds, "success", ""
	default:
		return nil, "waiting", ""
	}
}

// parseAliyunBizExt 解码阿里云盘 CONFIRMED 状态返回的 bizExt，兼容标准/无填充 Base64
// 以及 pds_login_result 的驼峰与下划线字段命名。
func parseAliyunBizExt(bizExt string) (drives.Credentials, string) {
	plain, err := base64.StdEncoding.DecodeString(bizExt)
	if err != nil {
		plain, err = base64.RawStdEncoding.DecodeString(bizExt)
	}
	if err != nil {
		return nil, "解析阿里云盘登录态失败，请重新扫码"
	}
	var biz struct {
		PDSLoginResult struct {
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
			UserID       string `json:"user_id"`
			UserIDCamel  string `json:"userId"`
			DefaultDrive string `json:"default_drive_id"`
			DriveIDCamel string `json:"defaultDriveId"`
		} `json:"pds_login_result"`
	}
	if err := json.Unmarshal(plain, &biz); err != nil || biz.PDSLoginResult.RefreshToken == "" {
		return nil, "阿里云盘未返回 refresh_token，请重新扫码"
	}
	return drives.Credentials{
		"accessToken":  biz.PDSLoginResult.AccessToken,
		"refreshToken": biz.PDSLoginResult.RefreshToken,
		"driveId":      firstNonEmpty(biz.PDSLoginResult.DefaultDrive, biz.PDSLoginResult.DriveIDCamel),
		"userId":       firstNonEmpty(biz.PDSLoginResult.UserID, biz.PDSLoginResult.UserIDCamel),
	}, ""
}
