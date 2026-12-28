package authhelper

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"panshelve/internal/core"
)

// quarkCookieSession 在夸克扫码换票的多步跳转之间维持完整 Cookie 罐（含 HttpOnly）。
// 标准 http.Client 默认不会把中间重定向响应的 Set-Cookie 暴露给调用方，而夸克正是
// 在这些跳转中逐步下发 __pus / __puus 的，因此这里手动跟随重定向并逐跳合并 Cookie。
type quarkCookieSession struct {
	cookies map[string]string
	client  *http.Client
}

func newQuarkCookieSession() *quarkCookieSession {
	c := *core.HTTPClient()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c.Timeout = 15 * time.Second
	return &quarkCookieSession{cookies: map[string]string{}, client: &c}
}

func (s *quarkCookieSession) header() string {
	keys := make([]string, 0, len(s.cookies))
	for k := range s.cookies {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+s.cookies[k])
	}
	return strings.Join(parts, "; ")
}

func (s *quarkCookieSession) merge(setCookies []string) {
	for _, raw := range setCookies {
		parts := strings.Split(raw, ";")
		if len(parts) == 0 {
			continue
		}
		first := strings.TrimSpace(parts[0])
		idx := strings.IndexByte(first, '=')
		if idx <= 0 {
			continue
		}
		name := strings.TrimSpace(first[:idx])
		value := strings.TrimSpace(first[idx+1:])
		if name == "" {
			continue
		}
		domain, expired := "", false
		for _, attr := range parts[1:] {
			a := strings.TrimSpace(attr)
			low := strings.ToLower(a)
			switch {
			case strings.HasPrefix(low, "domain="):
				domain = strings.TrimSpace(a[7:])
			case strings.HasPrefix(low, "max-age="):
				var n int
				if _, err := fmt.Sscanf(strings.TrimSpace(a[8:]), "%d", &n); err == nil && n <= 0 {
					expired = true
				}
			}
		}
		if domain != "" && !strings.Contains(domain, "quark.cn") {
			continue
		}
		if expired || value == "" {
			delete(s.cookies, name)
			continue
		}
		s.cookies[name] = value
	}
}

func (s *quarkCookieSession) get(target, referer string) (core.Resp, error) {
	cur := target
	for hop := 0; hop < 8; hop++ {
		req, err := http.NewRequest(http.MethodGet, cur, nil)
		if err != nil {
			return core.Resp{}, err
		}
		req.Header.Set("User-Agent", core.BrowserUA)
		if referer != "" {
			req.Header.Set("Referer", referer)
		}
		if c := s.header(); c != "" {
			req.Header.Set("Cookie", c)
		}
		res, err := s.client.Do(req)
		if err != nil {
			return core.Resp{}, err
		}
		data, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil {
			return core.Resp{}, err
		}
		s.merge(res.Header.Values("Set-Cookie"))
		if res.StatusCode >= 300 && res.StatusCode < 400 {
			if loc := res.Header.Get("Location"); loc != "" {
				next, err := url.Parse(loc)
				if err == nil {
					base, berr := url.Parse(cur)
					if berr == nil {
						cur = base.ResolveReference(next).String()
						continue
					}
				}
			}
		}
		return core.Resp{Status: res.StatusCode, Header: res.Header, RawBody: data}, nil
	}
	return core.Resp{}, errors.New("夸克登录跳转次数过多")
}
