package authhelper

import (
	"encoding/json"
	"errors"
	"strings"

	"panshelve/internal/core"
	"panshelve/internal/drives"
)

// BrowserPayload 是浏览器授权助手（书签脚本 / CDP / 扫码页）回传的登录态载体；
// NormalizeCredentials 按网盘类型校验必需字段并归一化为 drives.Credentials。
type BrowserCookie struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Domain string `json:"domain,omitempty"`
}

type BrowserPayload struct {
	Cookie       string                       `json:"cookie"`
	Cookies      []BrowserCookie              `json:"cookies"`
	LocalStorage map[string]map[string]string `json:"localStorage"`
	AccessToken  string                       `json:"accessToken"`
	RefreshToken string                       `json:"refreshToken"`
	Bdstoken     string                       `json:"bdstoken"`
	DriveID      string                       `json:"driveId"`
}

func cookieMap(cookies []BrowserCookie) map[string]string {
	m := map[string]string{}
	for _, c := range cookies {
		if c.Name != "" {
			m[c.Name] = c.Value
		}
	}
	return m
}

func lookupLocalStorage(storage map[string]map[string]string, keys ...string) string {
	for _, origin := range storage {
		for _, k := range keys {
			if v, ok := origin[k]; ok && v != "" {
				var parsed map[string]any
				if json.Unmarshal([]byte(v), &parsed) == nil {
					if t := extractedToken(parsed, "access_token"); t != "" {
						return t
					}
					if t := asStr(parsed["token"]); t != "" {
						return t
					}
				}
				return v
			}
		}
	}
	return ""
}

func extractedToken(m map[string]any, field string) string {
	if v, ok := m[field]; ok && asStr(v) != "" {
		return asStr(v)
	}
	if inner, ok := m["token"].(map[string]any); ok && asStr(inner[field]) != "" {
		return asStr(inner[field])
	}
	return ""
}

func findTokenField(storage map[string]map[string]string, field string) string {
	for _, origin := range storage {
		for _, raw := range origin {
			var m map[string]any
			if json.Unmarshal([]byte(raw), &m) == nil {
				if v := extractedToken(m, field); v != "" {
					return v
				}
			}
		}
	}
	return ""
}

func asStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func NormalizeCredentials(t drives.DriveType, p BrowserPayload) (drives.Credentials, error) {
	cookies := cookieMap(p.Cookies)
	cookie := p.Cookie
	if cookie == "" && len(cookies) > 0 {
		cookie = core.StringifyCookies(cookies)
	}
	cookie = core.NormalizeCookieInput(cookie)
	parsed := core.ParseCookieHeader(cookie)
	for k, v := range cookies {
		if parsed[k] == "" {
			parsed[k] = v
		}
	}
	cookie = core.StringifyCookies(parsed)

	switch t {
	case drives.Baidu:
		if parsed["BDUSS"] == "" {
			return nil, errors.New("未检测到 BDUSS Cookie，请确认已登录 pan.baidu.com")
		}
		bd := firstNonEmpty(p.Bdstoken, parsed["bdstoken"], lookupLocalStorage(p.LocalStorage, "bdstoken"))
		return drives.Credentials{"cookie": cookie, "bdstoken": bd}, nil
	case drives.Pan115:
		if parsed["UID"] == "" && parsed["SEID"] == "" {
			return nil, errors.New("未检测到 115 登录 Cookie (UID/SEID)，请确认已登录 115.com")
		}
		return drives.Credentials{"cookie": cookie}, nil
	case drives.Quark:
		if parsed["__pus"] == "" && parsed["__puus"] == "" {
			return nil, errors.New("未检测到夸克登录 Cookie (__pus/__puus)，请确认已登录 pan.quark.cn")
		}
		return drives.Credentials{"cookie": cookie}, nil
	case drives.Aliyun:
		at := firstNonEmpty(p.AccessToken, findTokenField(p.LocalStorage, "access_token"))
		rt := firstNonEmpty(p.RefreshToken, findTokenField(p.LocalStorage, "refresh_token"))
		if at == "" && rt == "" && cookie == "" {
			return nil, errors.New("未检测到阿里云盘 access_token / refresh_token，请确认已登录 www.alipan.com")
		}
		return drives.Credentials{"accessToken": at, "refreshToken": rt, "cookie": cookie, "driveId": p.DriveID}, nil
	default:
		return nil, errors.New("不支持的网盘类型: " + string(t))
	}
}

func MaskCredentials(c drives.Credentials) drives.Credentials {
	out := drives.Credentials{}
	for k, v := range c {
		if v == "" {
			continue
		}
		if k == "cookie" {
			parts := strings.Split(v, "; ")
			for i, p := range parts {
				if idx := strings.IndexByte(p, '='); idx > 0 {
					parts[i] = p[:idx] + "=****"
				}
			}
			out[k] = strings.Join(parts, "; ")
		} else if strings.Contains(strings.ToLower(k), "token") {
			if len(v) > 10 {
				out[k] = v[:6] + "****" + v[len(v)-4:]
			} else {
				out[k] = "****"
			}
		} else {
			out[k] = v
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
