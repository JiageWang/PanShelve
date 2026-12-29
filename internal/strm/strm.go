// Package strm 为 Emby / Jellyfin 等播放器提供可长期使用的 .strm 播放地址。
//
// 网盘直链通常带临时签名与防盗链头（Referer / User-Agent），无法直接写进 .strm 文件长期使用。
// 本包改为签发一个带 HMAC 签名、无需登录态的稳定本机地址：播放器请求该地址时，
// 服务端按账号凭据实时换取网盘直链，并透传 Range 流式转发，从而同时满足长期有效与拖动进度条（seek）。
package strm

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
)

// 签名域分隔符保持历史值不变，避免品牌改名导致已生成的 .strm 播放地址失效。
const (
	signPrefix = "cmh-strm-v1:"
	linkTTL    = 10 * time.Minute
)

var (
	// 网盘 CDN 对单连接普遍限速；大区间播放按 Range 并发拉取并顺序写回播放器。
	parallelPlayMinBytes = int64(32 << 20)
	parallelPlayChunk    = int64(8 << 20)
	parallelPlayWorkers  = 3
)

var validHostRe = regexp.MustCompile(`^[A-Za-z0-9.\-\[\]:]+$`)

// Sign 生成账号 + 文件维度的不可伪造签名（长期有效，保证已写入的 .strm 文件不失效）。
func Sign(accountID int64, fileID string) string {
	mac := hmac.New(sha256.New, []byte(config.C.JWTSecret))
	_, _ = mac.Write([]byte(signPrefix + strconv.FormatInt(accountID, 10) + ":" + fileID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Verify 恒定时间校验签名，避免未授权用户构造任意 fileID 播放。
func Verify(accountID int64, fileID, sig string) bool {
	if accountID <= 0 || fileID == "" || sig == "" {
		return false
	}
	return hmac.Equal([]byte(Sign(accountID, fileID)), []byte(sig))
}

// Enabled 返回常驻 strm 播放服务是否开启（设置页开关即时生效）。
func Enabled() bool {
	return db.GetSettings().Strm.Enabled
}

var (
	baseMu         sync.Mutex
	observedHost   string
	observedScheme string
)

// BaseURL 自动推导播放器可访问的服务根地址，无需任何配置：有 HTTP 请求时取当前访问地址与端口；
// 定时/事件触发时复用最近一次访问地址，尚未访问过则探测本机局域网 IPv4 加运行端口，
// 最后回退 127.0.0.1:<port>。
// X-Forwarded-Host / X-Forwarded-Proto 仅在 TRUST_PROXY_HEADERS 显式开启时才采信，
// 防止外部直接伪造 Host 生成指向第三方域名的带签名播放链接。
func BaseURL(r *http.Request) string {
	scheme := "http"
	host := ""
	trusted := config.C.TrustProxyHeaders
	if r != nil {
		if r.TLS != nil || (trusted && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")) {
			scheme = "https"
		}
		if trusted {
			host = strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0])
		}
		if host == "" {
			host = strings.TrimSpace(r.Host)
		}
		if validHostRe.MatchString(host) {
			baseMu.Lock()
			observedHost, observedScheme = host, scheme
			baseMu.Unlock()
			return scheme + "://" + host
		}
	}
	baseMu.Lock()
	host, scheme = observedHost, observedScheme
	baseMu.Unlock()
	if host != "" && validHostRe.MatchString(host) {
		return scheme + "://" + host
	}
	if ip := localIPv4(); ip != "" {
		return "http://" + ip + ":" + strconv.Itoa(config.C.Port)
	}
	return "http://127.0.0.1:" + strconv.Itoa(config.C.Port)
}

// localIPv4 探测本机默认出口网卡的 IPv4，供无人访问服务时的定时同步生成局域网可达地址。
func localIPv4() string {
	if conn, err := net.DialTimeout("udp", "8.8.8.8:80", 200*time.Millisecond); err == nil {
		defer conn.Close()
		if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok && addr.IP != nil {
			if ip4 := addr.IP.To4(); ip4 != nil && !ip4.IsLoopback() {
				return ip4.String()
			}
		}
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip4 := ip.To4(); ip4 != nil && !ip4.IsLoopback() && !ip4.IsLinkLocalUnicast() {
				return ip4.String()
			}
		}
	}
	return ""
}

// PlayURL 返回一个稳定的、无需 Bearer 头的播放地址，可直接写入 .strm 文件。
func PlayURL(baseURL string, accountID int64, fileID, fileName string) string {
	q := url.Values{}
	q.Set("a", strconv.FormatInt(accountID, 10))
	q.Set("f", fileID)
	q.Set("s", Sign(accountID, fileID))
	if fileName != "" {
		q.Set("n", fileName)
	}
	return strings.TrimRight(baseURL, "/") + "/api/strm/play?" + q.Encode()
}

type cacheEntry struct {
	link *drives.DownloadLink
	exp  time.Time
}

type linkFlight struct {
	done chan struct{}
	link *drives.DownloadLink
	err  error
}

var (
	linkMu  sync.Mutex
	links   = map[string]cacheEntry{}
	flights = map[string]*linkFlight{}
)

// ClearLinkCache 清除直链缓存（账号凭据变更或删除时调用）。
func ClearLinkCache(accountID int64) {
	linkMu.Lock()
	defer linkMu.Unlock()
	prefix := strconv.FormatInt(accountID, 10) + ":"
	for k := range links {
		if strings.HasPrefix(k, prefix) {
			delete(links, k)
		}
	}
	for k := range flights {
		if strings.HasPrefix(k, prefix) {
			delete(flights, k)
		}
	}
}

// ResolveLink 换取网盘直链并短时缓存；并发刷新同一文件时通过 singleflight 合并请求，
// 避免多个 Range 请求在缓存过期瞬间同时打网盘 API。
func ResolveLink(accountID int64, fileID string, force bool) (*drives.DownloadLink, error) {
	ck := strconv.FormatInt(accountID, 10) + ":" + fileID
	if !force {
		linkMu.Lock()
		e, ok := links[ck]
		linkMu.Unlock()
		if ok && time.Now().Before(e.exp) {
			return e.link, nil
		}
	}
	linkMu.Lock()
	if f, ok := flights[ck]; ok {
		linkMu.Unlock()
		<-f.done
		return f.link, f.err
	}
	f := &linkFlight{done: make(chan struct{})}
	flights[ck] = f
	linkMu.Unlock()

	defer func() {
		linkMu.Lock()
		delete(flights, ck)
		linkMu.Unlock()
		close(f.done)
	}()

	link, err := fetchDownloadLink(accountID, fileID)
	if err != nil {
		f.err = err
		return nil, err
	}
	f.link = link
	linkMu.Lock()
	links[ck] = cacheEntry{link: link, exp: time.Now().Add(linkTTL)}
	linkMu.Unlock()
	return link, nil
}

func fetchDownloadLink(accountID int64, fileID string) (*drives.DownloadLink, error) {
	acc, err := drives.GetAccount(accountID, true)
	if err != nil {
		return nil, fmt.Errorf("网盘账号不存在或已解绑")
	}
	adapter, ok := drives.GetAdapter(acc.Type)
	if !ok {
		return nil, fmt.Errorf("不支持的网盘类型：%s", acc.Type)
	}
	link, err := adapter.GetDownloadUrl(fileID, acc.Credentials, nil)
	if err != nil {
		return nil, err
	}
	if link == nil || link.URL == "" {
		return nil, fmt.Errorf("网盘未返回可播放直链")
	}
	return link, nil
}

func upstreamHeaderMap(r *http.Request, link *drives.DownloadLink) map[string]string {
	h := map[string]string{"User-Agent": core.BrowserUA}
	for k, v := range link.Headers {
		h[k] = v
	}
	// 透传 Range，Emby/Jellyfin 拖动进度条时才能只请求片段
	if rng := r.Header.Get("Range"); rng != "" {
		h["Range"] = rng
	}
	return h
}

func fetchUpstream(r *http.Request, link *drives.DownloadLink) (*http.Response, error) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, link.URL, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range upstreamHeaderMap(r, link) {
		req.Header.Set(k, v)
	}
	return core.StreamClient().Do(req)
}

var passHeaders = []string{
	"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "ETag",
}

func contentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".mkv":
		return "video/x-matroska"
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".avi":
		return "video/x-msvideo"
	case ".ts":
		return "video/mp2t"
	default:
		return "application/octet-stream"
	}
}

// Stream 将网盘直链流式转发给播放器。直链过期（401/403/410）时自动刷新一次。
func Stream(w http.ResponseWriter, r *http.Request, accountID int64, fileID, fileName string) {
	if !Verify(accountID, fileID, r.URL.Query().Get("s")) {
		http.Error(w, "invalid strm signature", http.StatusForbidden)
		return
	}
	link, err := ResolveLink(accountID, fileID, false)
	if err != nil {
		core.LogWarn("Strm", fmt.Sprintf("获取播放直链失败: %v", err))
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	res, err := fetchUpstream(r, link)
	if err != nil {
		core.LogWarn("Strm", fmt.Sprintf("请求网盘直链失败: %v", err))
		http.Error(w, core.FriendlyNetError(err), http.StatusBadGateway)
		return
	}
	// 直链已过期时刷新凭据/签名再试一次（此时尚未向客户端写任何响应头）。
	// 刷新或重试失败必须显式返回 502，不能把旧的 401/403 透传给播放器误判为鉴权失败。
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusGone {
		_ = res.Body.Close()
		fresh, ferr := ResolveLink(accountID, fileID, true)
		if ferr != nil {
			core.LogWarn("Strm", fmt.Sprintf("刷新播放直链失败: %v", ferr))
			http.Error(w, core.FriendlyNetError(ferr), http.StatusBadGateway)
			return
		}
		res2, err2 := fetchUpstream(r, fresh)
		if err2 != nil {
			core.LogWarn("Strm", fmt.Sprintf("重试网盘直链失败: %v", err2))
			http.Error(w, core.FriendlyNetError(err2), http.StatusBadGateway)
			return
		}
		if res2.StatusCode == http.StatusUnauthorized || res2.StatusCode == http.StatusForbidden || res2.StatusCode == http.StatusGone {
			_ = res2.Body.Close()
			http.Error(w, "播放直链仍不可用，请检查网盘授权状态", http.StatusBadGateway)
			return
		}
		// 并发播放会按 link.URL 重新发起分片请求，必须同步换成刷新后的直链
		link = fresh
		res = res2
	}
	// 大区间连续播放启用多 Range 并发拉取，按序写回客户端，响应头与单流完全一致。
	parallel := false
	var crStart, crEnd int64
	rng := strings.TrimSpace(r.Header.Get("Range"))
	if r.Method == http.MethodGet && res.StatusCode == http.StatusPartialContent &&
		!strings.Contains(rng, ",") && !strings.HasPrefix(rng, "bytes=-") {
		if s, e, _, ok := core.ParseContentRange(res.Header.Get("Content-Range")); ok && e-s+1 >= parallelPlayMinBytes {
			parallel, crStart, crEnd = true, s, e
		}
	}
	if parallel {
		_ = res.Body.Close()
	} else {
		defer res.Body.Close()
	}
	for _, h := range passHeaders {
		if v := res.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", contentType(fileName))
	}
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(res.StatusCode)
	if r.Method == http.MethodHead || parallel {
		if parallel {
			h := upstreamHeaderMap(r, link)
			delete(h, "Range")
			if err := core.StreamRangeParts(r.Context(), core.StreamClient(), link.URL, h,
				crStart, crEnd, parallelPlayChunk, parallelPlayWorkers, func(b []byte) error {
					_, err := w.Write(b)
					return err
				}); err != nil {
				core.LogWarn("Strm", fmt.Sprintf("并发播放分片失败 file=%s range=%d-%d err=%v", fileName, crStart, crEnd, err))
			}
		}
		return
	}
	_, _ = io.CopyBuffer(w, res.Body, make([]byte, 512*1024))
}
