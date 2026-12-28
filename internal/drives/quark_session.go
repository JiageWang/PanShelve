package drives

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"panshelve/internal/core"
	"panshelve/internal/db"
)

// 夸克会在响应 Set-Cookie 中滚动下发新的短期签名 __puus；如果客户端不回写，
// 旧签名过期后所有接口都会报未登录，表现为「登录没多久就过期」。
var (
	quarkConfigEndpoint = "https://drive-pc.quark.cn/1/clouddrive/config?pr=ucpro&fr=pc"
	quarkFlushEndpoint  = "https://drive-pc.quark.cn/1/clouddrive/auth/pc/flush?pr=ucpro&fr=pc&uc_param_str="
)

// ParseSetCookies 从 Set-Cookie 响应头提取有效 Cookie 键值对，忽略属性与删除指令。
// 默认仅保留夸克域 Cookie（兼容夸克会话滚动续签）。
func ParseSetCookies(values []string) map[string]string {
	return ParseSetCookiesForDomain(values, "quark.cn")
}

// ParseSetCookiesForDomain 按指定域白名单提取 Set-Cookie。allowedDomain 为空时不限制域。
// 百度等网盘的登录 Cookie 属于 .baidu.com 域，必须使用对应域调用，否则会丢失 BDUSS/STOKEN/PTOKEN。
func ParseSetCookiesForDomain(values []string, allowedDomain string) map[string]string {
	out := map[string]string{}
	for _, raw := range values {
		parts := strings.Split(raw, ";")
		if len(parts) == 0 {
			continue
		}
		first := strings.TrimSpace(parts[0])
		idx := strings.IndexByte(first, '=')
		if idx <= 0 {
			continue
		}
		name, value := strings.TrimSpace(first[:idx]), strings.TrimSpace(first[idx+1:])
		if name == "" {
			continue
		}
		domain, expired, expires := "", false, ""
		for _, attr := range parts[1:] {
			a := strings.TrimSpace(attr)
			low := strings.ToLower(a)
			switch {
			case strings.HasPrefix(low, "domain="):
				domain = strings.ToLower(strings.TrimSpace(a[7:]))
			case strings.HasPrefix(low, "max-age="):
				var n int
				if _, err := fmt.Sscanf(strings.TrimSpace(a[8:]), "%d", &n); err == nil && n <= 0 {
					expired = true
				}
			case strings.HasPrefix(low, "expires="):
				expires = strings.TrimSpace(a[8:])
			}
		}
		if !expired && expires != "" {
			if t, ok := parseCookieExpires(expires); ok && !t.After(time.Now()) {
				expired = true
			}
		}
		if allowedDomain != "" && domain != "" && !strings.Contains(domain, strings.ToLower(allowedDomain)) {
			continue
		}
		if expired || value == "" {
			continue
		}
		out[name] = value
	}
	return out
}

// parseCookieExpires 解析 Set-Cookie 的 Expires 日期，兼容百度返回的连字符日期格式。
func parseCookieExpires(s string) (time.Time, bool) {
	if t, err := http.ParseTime(s); err == nil {
		return t, true
	}
	for _, layout := range []string{
		"Mon, 02-Jan-2006 15:04:05 GMT",
		"Mon, 02-Jan-2006 15:04:05 -0700",
		"Mon, 2-Jan-2006 15:04:05 GMT",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// MergeSetCookies 将响应 Set-Cookie 合并进 Cookie 请求头，返回新请求头及是否发生变化。
func MergeSetCookies(cookie string, values []string) (string, bool) {
	updates := ParseSetCookies(values)
	if len(updates) == 0 {
		return cookie, false
	}
	parsed := core.ParseCookieHeader(cookie)
	changed := false
	for k, v := range updates {
		if parsed[k] != v {
			parsed[k] = v
			changed = true
		}
	}
	if !changed {
		return cookie, false
	}
	keys := make([]string, 0, len(parsed))
	for k := range parsed {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+parsed[k])
	}
	return strings.Join(parts, "; "), true
}

func quarkAuthExpired(status int, m map[string]any) bool {
	if status == 401 {
		return true
	}
	switch asStr(m["code"]) {
	case "31001", "31002", "41001", "401":
		return true
	}
	msg := strings.ToLower(asStr(m["message"]))
	for _, kw := range []string{"未登录", "请先登录", "需要登录", "登录失效", "登录已过期", "登录态", "会话过期", "token expired", "unauthorized", "login required", "not logged in"} {
		if strings.Contains(msg, kw) {
			return true
		}
	}
	return false
}

// observeQuarkCookies 合并响应中的滚动 Cookie，并在变化时加密回写数据库。
func observeQuarkCookies(creds Credentials, setCookies []string) Credentials {
	prev := creds.Cookie()
	merged, changed := MergeSetCookies(prev, setCookies)
	if !changed {
		return creds
	}
	out := copyCreds(creds)
	out["cookie"] = merged
	persistQuarkCookieUpdate(out, prev)
	return out
}

var quarkPersistMu sync.Mutex

// persistQuarkCookieUpdate 将滚动/续签后的完整 Cookie 静默回写到对应夸克账号。
// 夸克可能在续签时轮换长效 __pus，因此同时用旧/新 __pus 与旧 __puus 匹配账号，
// 避免轮换后因匹配不到而丢弃新登录态。
func persistQuarkCookieUpdate(creds Credentials, prevCookie string) {
	parsed := core.ParseCookieHeader(creds.Cookie())
	if parsed["__pus"] == "" || parsed["__puus"] == "" || db.DB == nil {
		return
	}
	prev := core.ParseCookieHeader(prevCookie)
	newPUS, oldPUS, oldPUUS := parsed["__pus"], prev["__pus"], prev["__puus"]
	if oldPUS == "" {
		oldPUS = newPUS
	}
	quarkPersistMu.Lock()
	defer quarkPersistMu.Unlock()
	accounts, err := ListAccounts(true)
	if err != nil {
		return
	}
	quarkAccounts := []Account{}
	for _, a := range accounts {
		if a.Type == Quark {
			quarkAccounts = append(quarkAccounts, a)
		}
	}
	for _, a := range quarkAccounts {
		cur := core.ParseCookieHeader(a.Credentials.Cookie())
		matched := cur["__pus"] == newPUS || cur["__pus"] == oldPUS ||
			(oldPUUS != "" && cur["__puus"] == oldPUUS)
		if !matched {
			continue
		}
		if a.Credentials.Cookie() == creds.Cookie() {
			return
		}
		if err := updateCredentialsSilently(a.ID, creds); err == nil {
			core.Bus.Publish("drive", map[string]any{"action": "refreshed", "id": a.ID})
		}
		return
	}
	// 兜底：只有一个夸克账号且旧凭据残缺（如仅含 __puus）时仍可回写。
	if len(quarkAccounts) == 1 {
		a := quarkAccounts[0]
		if a.Credentials.Cookie() != creds.Cookie() {
			if err := updateCredentialsSilently(a.ID, creds); err == nil {
				core.Bus.Publish("drive", map[string]any{"action": "refreshed", "id": a.ID})
			}
		}
	}
}

func removeCookieKey(cookie, key string) string {
	parts := []string{}
	for _, p := range strings.Split(cookie, ";") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		k, _, ok := strings.Cut(p, "=")
		if ok && strings.TrimSpace(k) == key {
			continue
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "; ")
}

// quarkRenewByPUS 保留长效 __pus、去掉短期 __puus，请求官方配置/刷新接口换发新的 __puus。
// 这是夸克 Web 会话无需重新扫码的续签方式。
func quarkRenewByPUS(creds Credentials) (Credentials, error) {
	if core.ParseCookieHeader(creds.Cookie())["__pus"] == "" {
		return nil, &DriveError{Msg: "缺少夸克长效登录 Cookie (__pus)，需重新扫码或导入 Cookie", Drive: Quark}
	}
	renewalCookie := removeCookieKey(creds.Cookie(), "__puus")
	h := map[string]string{
		"Cookie":  renewalCookie,
		"Referer": "https://pan.quark.cn/",
		"Origin":  "https://pan.quark.cn",
		"Accept":  "application/json, text/plain, */*",
	}
	for _, endpoint := range []string{quarkConfigEndpoint, quarkFlushEndpoint} {
		res, err := core.DoRequest("GET", endpoint, h, nil, 15*time.Second)
		if err != nil {
			continue
		}
		m, err := decodeResp(res)
		if err != nil {
			continue
		}
		if code := asInt64(m["code"]); code != 0 && code != 200 {
			continue
		}
		merged, _ := MergeSetCookies(creds.Cookie(), res.Header.Values("Set-Cookie"))
		if core.ParseCookieHeader(merged)["__puus"] == "" {
			continue
		}
		out := copyCreds(creds)
		out["cookie"] = merged
		persistQuarkCookieUpdate(out, creds.Cookie())
		return out, nil
	}
	return nil, &DriveError{Msg: "夸克登录态续签失败（可能已被服务端撤销），请重新扫码登录", Drive: Quark}
}
