// Package core 提供 HTTP 客户端、加密、事件总线等基础能力。
package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
	"panshelve/internal/config"
	"panshelve/internal/db"
)

const BrowserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"

const (
	dialTimeout    = 8 * time.Second
	tlsHandshakeTO = 8 * time.Second
	defaultHTTPTO  = 45 * time.Second
	// maxResponseBytes 限制单次外部响应体上限，避免异常站点返回超大内容导致内存耗尽。
	maxResponseBytes = 32 << 20
)

var httpClient = &http.Client{
	Timeout:   defaultHTTPTO,
	Transport: newTransport(""),
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 8 {
			return fmt.Errorf("too many redirects")
		}
		return nil
	},
}

// newTransport 构造带快速连接/握手超时的传输层，避免大量频道同时卡在 TCP/TLS 握手。
// 未配置代理时显式禁用环境变量代理，统一由 proxyURL() 决定代理来源，行为可控。
func newTransport(proxyStr string) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = tlsHandshakeTO
	// 播放与下载会并发拉取同一 CDN 的多个 Range，默认 MaxIdleConnsPerHost=2 会导致频繁重建 TLS 连接。
	t.MaxIdleConns = 200
	t.MaxIdleConnsPerHost = 16
	t.Proxy = nil
	if proxyStr == "" {
		return t
	}
	parsed, err := url.Parse(proxyStr)
	if err != nil {
		return t
	}
	if parsed.Scheme == "socks5" || parsed.Scheme == "socks5h" {
		if parsed.Scheme == "socks5h" {
			parsed.Scheme = "socks5"
		}
		dialer, err := proxy.FromURL(parsed, proxy.Direct)
		if err == nil {
			t.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
				return dialer.Dial(network, addr)
			}
		}
	} else {
		// 本地回环地址始终直连，避免环境变量代理把本机/测试服务也代理出去。
		t.Proxy = func(req *http.Request) (*url.URL, error) {
			host := req.URL.Hostname()
			if host == "127.0.0.1" || host == "localhost" || host == "::1" {
				return nil, nil
			}
			return parsed, nil
		}
	}
	return t
}

// normalizeProxy 补全缺少协议的代理地址（如 127.0.0.1:7890 -> http://127.0.0.1:7890）。
func normalizeProxy(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		return "http://" + raw
	}
	return raw
}

func proxyURL() string {
	if db.DB == nil {
		return normalizeProxy(config.C.ProxyURL)
	}
	s := db.GetSettings()
	if s.Proxy.Enabled && strings.TrimSpace(s.Proxy.URL) != "" {
		return normalizeProxy(s.Proxy.URL)
	}
	if u := normalizeProxy(config.C.ProxyURL); u != "" {
		return u
	}
	// 未启用设置页代理时，兼容系统环境变量代理（HTTP_PROXY/HTTPS_PROXY/ALL_PROXY）
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if v := normalizeProxy(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

// ValidateProxyURL 校验代理地址格式与协议，拒绝 file/gopher 等危险 scheme 与非法端口。
// 局域网代理（如 192.168.1.10:7890）是 NAS 常见部署，予以允许。
func ValidateProxyURL(raw string) error {
	u := normalizeProxy(raw)
	if u == "" {
		return nil
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return errors.New("代理地址格式不正确")
	}
	switch parsed.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return errors.New("仅支持 http / https / socks5 代理")
	}
	host := parsed.Hostname()
	if host == "" || strings.ContainsAny(host, " \t\r\n") {
		return errors.New("代理地址缺少有效主机")
	}
	if p := parsed.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return errors.New("代理端口无效")
		}
	}
	return nil
}

// 按代理地址缓存 Transport，复用 TCP/TLS 长连接。
// 扫码登录等多步请求必须走同一出口 IP 与连接，否则代理按连接切换节点会被百度判为「验证信息已过期」。
// 缓存容量有上限，避免用户反复试连不同地址导致 Transport 无限增长。
const maxCachedTransports = 16

var (
	transportMu    sync.Mutex
	transportCache = map[string]*http.Transport{}
	transportOrder []string
)

func cachedTransport(proxyStr string) *http.Transport {
	if proxyStr == "" {
		return httpClient.Transport.(*http.Transport)
	}
	transportMu.Lock()
	defer transportMu.Unlock()
	if t := transportCache[proxyStr]; t != nil {
		return t
	}
	t := newTransport(proxyStr)
	if len(transportCache) >= maxCachedTransports && len(transportOrder) > 0 {
		oldest := transportOrder[0]
		transportOrder = transportOrder[1:]
		if old := transportCache[oldest]; old != nil {
			old.CloseIdleConnections()
			delete(transportCache, oldest)
		}
	}
	transportCache[proxyStr] = t
	transportOrder = append(transportOrder, proxyStr)
	return t
}

// HTTPClient 返回直连客户端：网盘 API、登录授权、文件下载与播放均直连，不经代理。
func HTTPClient() *http.Client {
	return httpClient
}

// ProxiedClient 返回代理客户端，仅供搜索资源（Telegram 频道）与元数据刮削（TMDB / 豆瓣）使用。
// 未启用代理时与直连客户端一致。
func ProxiedClient() *http.Client {
	u := proxyURL()
	if u == "" {
		return httpClient
	}
	return &http.Client{Transport: cachedTransport(u), Timeout: defaultHTTPTO, CheckRedirect: httpClient.CheckRedirect}
}

// StreamClient 返回无整体超时的直连流式客户端，供 strm 播放与本地下载使用。
// 连接与 TLS 握手超时仍由 Transport 控制，避免大文件播放中途被默认 45s 上限截断。
func StreamClient() *http.Client {
	return &http.Client{Transport: httpClient.Transport, CheckRedirect: httpClient.CheckRedirect}
}

// FriendlyNetError 将网络超时/连接失败转换为可读的中文提示，指导用户检查网络或配置代理。
func FriendlyNetError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if errors.Is(err, context.DeadlineExceeded) || strings.Contains(msg, "Timeout exceeded") ||
		strings.Contains(msg, "i/o timeout") || strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "no such host") || strings.Contains(msg, "connect:") ||
		strings.Contains(msg, "proxyconnect") {
		return "无法连接外部站点（网络超时或被阻断），请检查网络或在「设置」中启用并配置可用代理"
	}
	return msg
}

type HTTPStatusError struct{ Status int }

func (e *HTTPStatusError) Error() string { return fmt.Sprintf("HTTP %d", e.Status) }

type Resp struct {
	Status  int
	Header  http.Header
	RawBody []byte
}

func (r Resp) Text() string { return string(r.RawBody) }

func (r Resp) JSON(dst any) error {
	return json.Unmarshal(r.RawBody, dst)
}

func DoRequest(method, target string, headers map[string]string, body []byte, timeout time.Duration) (Resp, error) {
	return DoRequestCtx(context.Background(), method, target, headers, body, timeout)
}

// DoRequestProxied 与 DoRequest 相同，但仅用于搜索资源与刮削元数据，允许走设置页代理。
func DoRequestProxied(method, target string, headers map[string]string, body []byte, timeout time.Duration) (Resp, error) {
	return DoRequestCtxProxied(context.Background(), method, target, headers, body, timeout)
}

// DoRequestNoRedirect 不跟随 3xx，用于需要读取原始 Set-Cookie/JSON 的登录换票接口。
func DoRequestNoRedirect(method, target string, headers map[string]string, body []byte, timeout time.Duration) (Resp, error) {
	return doRequest(context.Background(), method, target, headers, body, timeout, func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}, "", false)
}

// DoRequestCtx 支持通过 ctx 取消请求（例如搜索整体超时时中断慢频道），
// timeout 为单次请求超时；两者任一先到即终止。默认直连。
func DoRequestCtx(ctx context.Context, method, target string, headers map[string]string, body []byte, timeout time.Duration) (Resp, error) {
	return doRequest(ctx, method, target, headers, body, timeout, nil, "", false)
}

// DoRequestCtxProxied 是 DoRequestCtx 的代理版本，仅供搜索资源与元数据刮削调用。
func DoRequestCtxProxied(ctx context.Context, method, target string, headers map[string]string, body []byte, timeout time.Duration) (Resp, error) {
	return doRequest(ctx, method, target, headers, body, timeout, nil, "", true)
}

// DoRequestViaProxy 使用临时代理发起单次请求，不修改全局代理配置，
// 供设置页「测试 Telegram 连接」在未保存表单时试连使用。
func DoRequestViaProxy(ctx context.Context, proxyStr, method, target string, headers map[string]string, body []byte, timeout time.Duration) (Resp, error) {
	return doRequest(ctx, method, target, headers, body, timeout, nil, normalizeProxy(proxyStr), true)
}

func doRequest(ctx context.Context, method, target string, headers map[string]string, body []byte, timeout time.Duration, checkRedirect func(*http.Request, []*http.Request) error, proxyOverride string, useProxy bool) (Resp, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return Resp{}, err
	}
	req.Header.Set("User-Agent", BrowserUA)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	// 始终复制客户端再修改字段：DoRequestNoRedirect 会改变 CheckRedirect，
	// 直接修改共享的全局 httpClient 会污染其它请求并引发并发数据竞争。
	base := HTTPClient()
	if useProxy {
		base = ProxiedClient()
	}
	c := *base
	if checkRedirect != nil {
		c.CheckRedirect = checkRedirect
	}
	if timeout > 0 {
		c.Timeout = timeout
	}
	if proxyOverride != "" {
		c.Transport = cachedTransport(proxyOverride)
	}
	res, err := (&c).Do(req)
	if err != nil {
		return Resp{}, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil {
		return Resp{}, err
	}
	if len(data) > maxResponseBytes {
		return Resp{}, fmt.Errorf("响应体超过 %d MB 上限", maxResponseBytes>>20)
	}
	return Resp{Status: res.StatusCode, Header: res.Header, RawBody: data}, nil
}

func GetText(target string, headers map[string]string) (Resp, error) {
	return DoRequest(http.MethodGet, target, headers, nil, 0)
}

func PostJSON(target string, payload any, headers map[string]string) (Resp, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return Resp{}, err
	}
	h := map[string]string{"Content-Type": "application/json"}
	for k, v := range headers {
		h[k] = v
	}
	return DoRequest(http.MethodPost, target, h, b, 0)
}

func PostForm(target string, values url.Values, headers map[string]string) (Resp, error) {
	h := map[string]string{"Content-Type": "application/x-www-form-urlencoded; charset=UTF-8"}
	for k, v := range headers {
		h[k] = v
	}
	return DoRequest(http.MethodPost, target, h, []byte(values.Encode()), 0)
}

func ParseCookieHeader(raw string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		idx := strings.IndexByte(part, '=')
		if idx <= 0 {
			continue
		}
		out[strings.TrimSpace(part[:idx])] = strings.TrimSpace(part[idx+1:])
	}
	return out
}

func StringifyCookies(cookies map[string]string) string {
	parts := make([]string, 0, len(cookies))
	for k, v := range cookies {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, "; ")
}

func NormalizeCookieInput(input string) string {
	input = strings.TrimSpace(input)
	if input == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(input), "cookie:") {
		input = strings.TrimSpace(input[7:])
	}
	if strings.Contains(input, "=") && !strings.HasPrefix(input, "{") && !strings.HasPrefix(input, "[") {
		return input
	}
	var list []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if json.Unmarshal([]byte(input), &list) == nil && len(list) > 0 {
		m := map[string]string{}
		for _, c := range list {
			m[c.Name] = c.Value
		}
		return StringifyCookies(m)
	}
	var m map[string]string
	if json.Unmarshal([]byte(input), &m) == nil && len(m) > 0 {
		return StringifyCookies(m)
	}
	return input
}
