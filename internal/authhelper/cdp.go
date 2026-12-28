package authhelper

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/drives"
)

var domainSuffix = map[drives.DriveType][]string{
	drives.Baidu:  {"pan.baidu.com", "baidu.com"},
	drives.Pan115: {"115.com"},
	drives.Quark:  {"quark.cn"},
	drives.Aliyun: {"alipan.com", "aliyundrive.com"},
}

type cdpTarget struct {
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

type cdpConn struct {
	conn   net.Conn
	reader *bufio.Reader
	nextID int
}

func controlURL(cdpURL string) (string, error) {
	if strings.HasPrefix(cdpURL, "ws://") || strings.HasPrefix(cdpURL, "wss://") {
		return cdpURL, nil
	}
	base := strings.TrimRight(cdpURL, "/")
	res, err := core.DoRequest("GET", base+"/json/version", nil, nil, 8*time.Second)
	if err != nil {
		return "", err
	}
	var info struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.Unmarshal(res.RawBody, &info); err != nil || info.WebSocketDebuggerURL == "" {
		return "", errors.New("无法从浏览器调试端口获取 WebSocket 地址")
	}
	return info.WebSocketDebuggerURL, nil
}

func dialCDP(wsURL string) (*cdpConn, error) {
	u, err := url.Parse(wsURL)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") {
		return nil, errors.New("无效的 CDP WebSocket 地址")
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		if u.Scheme == "wss" {
			host += ":443"
		} else {
			host += ":80"
		}
	}
	var conn net.Conn
	if u.Scheme == "wss" {
		conn, err = tlsDial(host)
	} else {
		conn, err = net.DialTimeout("tcp", host, 8*time.Second)
	}
	if err != nil {
		return nil, err
	}
	keyBuf := make([]byte, 16)
	if _, err := rand.Read(keyBuf); err != nil {
		_ = conn.Close()
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyBuf)
	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	req := "GET " + path + " HTTP/1.1\r\n" +
		"Host: " + u.Host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		_ = conn.Close()
		return nil, err
	}
	reader := bufio.NewReader(conn)
	statusLine, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, " 101") {
		_ = conn.Close()
		return nil, errors.New("CDP WebSocket 握手失败: " + strings.TrimSpace(statusLine))
	}
	accept := ""
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if strings.HasPrefix(strings.ToLower(line), "sec-websocket-accept:") {
			accept = strings.TrimSpace(line[len("sec-websocket-accept:"):])
		}
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if accept != base64.StdEncoding.EncodeToString(sum[:]) {
		_ = conn.Close()
		return nil, errors.New("CDP WebSocket 校验失败")
	}
	return &cdpConn{conn: conn, reader: reader}, nil
}

func (c *cdpConn) close() { _ = c.conn.Close() }

func (c *cdpConn) send(opcode byte, payload []byte) error {
	mask := make([]byte, 4)
	if _, err := rand.Read(mask); err != nil {
		return err
	}
	header := []byte{0x80 | opcode}
	switch {
	case len(payload) < 126:
		header = append(header, 0x80|byte(len(payload)))
	case len(payload) < 65536:
		header = append(header, 0x80|126, byte(len(payload)>>8), byte(len(payload)))
	default:
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(len(payload)))
		header = append(header, 0x80|127)
		header = append(header, b[:]...)
	}
	header = append(header, mask...)
	masked := make([]byte, len(payload))
	for i := range payload {
		masked[i] = payload[i] ^ mask[i%4]
	}
	_, err := c.conn.Write(append(header, masked...))
	return err
}

func (c *cdpConn) read() (byte, []byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(c.reader, h[:]); err != nil {
		return 0, nil, err
	}
	opcode := h[0] & 0x0f
	length := uint64(h[1] & 0x7f)
	if length == 126 {
		var b [2]byte
		if _, err := io.ReadFull(c.reader, b[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(b[:]))
	} else if length == 127 {
		var b [8]byte
		if _, err := io.ReadFull(c.reader, b[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(b[:])
	}
	if length > 16<<20 {
		return 0, nil, errors.New("CDP 响应过大")
	}
	masked := h[1]&0x80 != 0
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(c.reader, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(c.reader, data); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range data {
			data[i] ^= mask[i%4]
		}
	}
	return opcode, data, nil
}

func (c *cdpConn) call(method string, params any) (json.RawMessage, error) {
	c.nextID++
	id := c.nextID
	req, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	if err := c.send(0x1, req); err != nil {
		return nil, err
	}
	_ = c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	defer func() { _ = c.conn.SetReadDeadline(time.Time{}) }()
	for {
		op, data, err := c.read()
		if err != nil {
			return nil, err
		}
		if op == 0x9 { // ping
			_ = c.send(0xA, data)
			continue
		}
		if op == 0x8 {
			return nil, errors.New("CDP 连接已关闭")
		}
		if op != 0x1 {
			continue
		}
		var resp struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &resp) != nil || resp.ID != id {
			continue
		}
		if resp.Error != nil {
			return nil, errors.New(resp.Error.Message)
		}
		return resp.Result, nil
	}
}

// isTrustedCDPURL 仅允许本机回环调试端口：远程 CDP 可读取浏览器全部 HttpOnly Cookie，
// 必须默认拒绝非本机地址。
func isTrustedCDPURL(raw string) bool {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "http", "https", "ws", "wss":
	default:
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return true
}

// ExtractViaCDP 连接用户已开启远程调试的浏览器，读取已登录页面的 Cookie 与 localStorage（含 HttpOnly Cookie）。
func ExtractViaCDP(t drives.DriveType, cdpURL string) (drives.Credentials, error) {
	if cdpURL == "" {
		cdpURL = config.C.CDPURL
	}
	if cdpURL == "" {
		return nil, errors.New("未配置浏览器调试地址")
	}
	if !isTrustedCDPURL(cdpURL) {
		return nil, errors.New("浏览器调试地址仅允许本机回环地址（127.0.0.1 / localhost / ::1）")
	}
	base := strings.TrimRight(cdpURL, "/")
	if strings.HasPrefix(base, "ws://") || strings.HasPrefix(base, "wss://") {
		if idx := strings.Index(base, "/devtools/"); idx > 0 {
			base = base[:idx]
		}
	}
	res, err := core.DoRequest("GET", base+"/json/list", nil, nil, 8*time.Second)
	if err != nil {
		return nil, err
	}
	var targets []cdpTarget
	if err := json.Unmarshal(res.RawBody, &targets); err != nil {
		return nil, errors.New("解析浏览器目标列表失败")
	}
	suffixes := domainSuffix[t]
	var payload BrowserPayload
	matched := 0
	for _, target := range targets {
		if target.Type != "page" || !strings.HasPrefix(target.URL, "http") {
			continue
		}
		hit := false
		for _, s := range suffixes {
			if strings.Contains(target.URL, s) {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		c, err := dialCDP(target.WebSocketDebuggerURL)
		if err != nil {
			continue
		}
		matched++
		if raw, err := c.call("Network.getAllCookies", map[string]any{}); err == nil {
			var ck struct {
				Cookies []BrowserCookie `json:"cookies"`
			}
			if json.Unmarshal(raw, &ck) == nil {
				for _, ckItem := range ck.Cookies {
					payload.Cookies = append(payload.Cookies, ckItem)
				}
			}
		}
		if raw, err := c.call("Runtime.evaluate", map[string]any{
			"expression":    "JSON.stringify(Object.fromEntries(Object.entries(localStorage)))",
			"returnByValue": true,
		}); err == nil {
			var ev struct {
				Result struct {
					Value string `json:"value"`
				} `json:"result"`
			}
			if json.Unmarshal(raw, &ev) == nil && ev.Result.Value != "" {
				var m map[string]string
				if json.Unmarshal([]byte(ev.Result.Value), &m) == nil {
					if payload.LocalStorage == nil {
						payload.LocalStorage = map[string]map[string]string{}
					}
					payload.LocalStorage[target.URL] = m
				}
			}
		}
		c.close()
	}
	if matched == 0 {
		return nil, errors.New("浏览器中未找到对应网盘的已登录页面，请先打开并登录该网盘")
	}
	return NormalizeCredentials(t, payload)
}

// ExtractBrowserCookiesViaCDP 连接浏览器中的页面级 CDP 目标，读取全部 Cookie（无需打开特定网盘标签页）。
// 注意：Network.getAllCookies 仅在 page 目标可用，浏览器级目标会返回 -32601。
func ExtractBrowserCookiesViaCDP(t drives.DriveType, cdpURL string) (drives.Credentials, error) {
	if !isTrustedCDPURL(cdpURL) {
		return nil, errors.New("浏览器调试地址仅允许本机回环地址（127.0.0.1 / localhost / ::1）")
	}
	base := strings.TrimRight(cdpURL, "/")
	if strings.HasPrefix(base, "ws://") || strings.HasPrefix(base, "wss://") {
		if idx := strings.Index(base, "/devtools/"); idx > 0 {
			base = base[:idx]
		}
	}
	res, err := core.DoRequest("GET", base+"/json/list", nil, nil, 8*time.Second)
	if err != nil {
		return nil, err
	}
	var targets []cdpTarget
	if err := json.Unmarshal(res.RawBody, &targets); err != nil {
		return nil, errors.New("解析浏览器目标列表失败")
	}
	wsURL := ""
	for _, target := range targets {
		if target.Type == "page" && target.WebSocketDebuggerURL != "" && strings.HasPrefix(target.URL, "http") {
			wsURL = target.WebSocketDebuggerURL
			break
		}
	}
	if wsURL == "" {
		return nil, errors.New("浏览器中没有可读取的页面目标")
	}
	c, err := dialCDP(wsURL)
	if err != nil {
		return nil, err
	}
	defer c.close()
	raw, err := c.call("Network.getAllCookies", map[string]any{})
	if err != nil {
		return nil, err
	}
	var ck struct {
		Cookies []BrowserCookie `json:"cookies"`
	}
	if err := json.Unmarshal(raw, &ck); err != nil {
		return nil, errors.New("解析浏览器 Cookie 失败")
	}
	payload := BrowserPayload{Cookies: ck.Cookies}
	return NormalizeCredentials(t, payload)
}

func tlsDial(host string) (net.Conn, error) {
	return tls.DialWithDialer(&net.Dialer{Timeout: 8 * time.Second}, "tcp", host, nil)
}
