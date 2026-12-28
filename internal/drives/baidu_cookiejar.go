package drives

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"panshelve/internal/core"
)

// baiduJarCookie 记录 Cookie 值与下发域，用于区分 passport.baidu.com 与 pan.baidu.com 同名 Cookie。
type baiduJarCookie struct {
	Value  string
	Domain string
}

// BaiduCookieJar 持有多跳重定向过程中累积的百度 Cookie。
type BaiduCookieJar map[string]baiduJarCookie

// Absorb 解析 Set-Cookie 并合并进 jar；过期或空值会移除同名 Cookie。
func (j BaiduCookieJar) Absorb(values []string, host string) {
	for _, raw := range values {
		parts := strings.Split(raw, ";")
		first := strings.TrimSpace(parts[0])
		idx := strings.IndexByte(first, '=')
		if idx <= 0 {
			continue
		}
		name, value := strings.TrimSpace(first[:idx]), strings.TrimSpace(first[idx+1:])
		if name == "" {
			continue
		}
		domain, expired, expires := host, false, ""
		for _, attr := range parts[1:] {
			a := strings.TrimSpace(attr)
			low := strings.ToLower(a)
			switch {
			case strings.HasPrefix(low, "domain="):
				domain = strings.ToLower(strings.TrimLeft(strings.TrimSpace(a[7:]), "."))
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
			if t, err := http.ParseTime(expires); err == nil && !t.After(time.Now()) {
				expired = true
			}
		}
		if expired || value == "" {
			delete(j, name)
			continue
		}
		j[name] = baiduJarCookie{Value: value, Domain: domain}
	}
}

// Flat 返回 name=value 的扁平映射，用于构造 Cookie 请求头。
func (j BaiduCookieJar) Flat() map[string]string {
	out := make(map[string]string, len(j))
	for k, v := range j {
		out[k] = v.Value
	}
	return out
}

// Clean 规整登录态 Cookie：pan.baidu.com 域同名 Cookie 优先，清理 BAIDUID 尾缀。
func (j BaiduCookieJar) Clean() map[string]string {
	out := j.Flat()
	for k, c := range j {
		if strings.Contains(c.Domain, "pan.baidu.com") {
			out[k] = c.Value
		}
	}
	if uid := out["BAIDUID"]; strings.Contains(uid, ":") {
		out["BAIDUID"] = strings.SplitN(uid, ":", 2)[0]
	}
	return out
}

// BaiduFollowWithCookies 手动跟随重定向并逐跳携带、累积 Set-Cookie。
// 百度 passport auth hop 通过 302 向 pan.baidu.com 下发 STOKEN/PANPSC/csrfToken，
// 不带 CookieJar 的 http.Client 直接跟随会丢失这些 Cookie，导致网盘判「用户未登录」。
func BaiduFollowWithCookies(startURL string, jar BaiduCookieJar, referer string) core.Resp {
	cur, ref := startURL, referer
	for hop := 0; hop < 6; hop++ {
		u, err := url.Parse(cur)
		if err != nil {
			return core.Resp{}
		}
		headers := map[string]string{
			"Referer":         ref,
			"Accept":          "application/json, text/plain, */*",
			"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
		}
		if c := core.StringifyCookies(jar.Flat()); c != "" {
			headers["Cookie"] = c
		}
		res, err := core.DoRequestNoRedirect("GET", cur, headers, nil, 14*time.Second)
		if err != nil {
			return core.Resp{}
		}
		jar.Absorb(res.Header.Values("Set-Cookie"), strings.ToLower(u.Hostname()))
		if res.Status < 300 || res.Status >= 400 {
			return res
		}
		loc := res.Header.Get("Location")
		if loc == "" {
			return res
		}
		if next, perr := u.Parse(loc); perr == nil {
			cur = next.String()
		} else {
			cur = loc
		}
		ref = cur
	}
	return core.Resp{}
}

// BaiduAuthHop 用已有 BDUSS 走 passport auth hop（含 302 跳转链）换取 pan.baidu.com
// 域专属的 STOKEN/PANPSC/csrfToken；必要时再访问网盘主页触发补发。
func BaiduAuthHop(creds Credentials) map[string]string {
	jar := BaiduCookieJar{}
	for k, v := range core.ParseCookieHeader(creds.Cookie()) {
		jar[k] = baiduJarCookie{Value: v, Domain: "baidu.com"}
	}
	q := url.Values{}
	q.Set("return_type", "5")
	q.Set("tpl", "netdisk")
	q.Set("u", "https://pan.baidu.com/disk/home")
	BaiduFollowWithCookies(baiduPassportAuth+"?"+q.Encode(), jar, "https://pan.baidu.com/")

	hasPanCookies := func() bool {
		st, sok := jar["STOKEN"]
		pp, pok := jar["PANPSC"]
		return sok && strings.Contains(st.Domain, "pan.baidu.com") &&
			pok && strings.Contains(pp.Domain, "pan.baidu.com")
	}
	if !hasPanCookies() {
		BaiduFollowWithCookies("https://pan.baidu.com/", jar, "https://pan.baidu.com/")
	}
	return jar.Clean()
}
