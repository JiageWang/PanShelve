package authhelper

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"panshelve/internal/core"
	"panshelve/internal/drives"
)

const serverQRTTL = 5 * time.Minute

type ServerQRSession struct {
	ID        string           `json:"id"`
	Type      drives.DriveType `json:"type"`
	Name      string           `json:"name"`
	Status    string           `json:"status"` // waiting | expired | failed | success
	Message   string           `json:"message"`
	QRData    string           `json:"qr"`
	AccountID int64            `json:"accountId,omitempty"`
	CreatedAt time.Time        `json:"createdAt"`

	mu      sync.Mutex
	token   string            // 夸克 CAS token
	qrMeta  map[string]string // 其它网盘轮询所需参数（不序列化给前端）
	creds   drives.Credentials
	saving  bool
	stopped bool
}

var serverQRSessions = map[string]*ServerQRSession{}
var serverQRMu sync.Mutex

// RandomToken 生成 128-bit 随机十六进制一次性令牌。
func RandomToken() string { return randomHex(16) }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// ServerQRSupported 返回是否支持纯服务端扫码登录（无需浏览器、书签或插件）。
func ServerQRSupported(t drives.DriveType) bool {
	switch t {
	case drives.Quark, drives.Baidu, drives.Pan115, drives.Aliyun:
		return true
	default:
		return false
	}
}

// ServerQRSaveFunc 由 API 层注入，用于在扫码成功后立即将凭据加密入库并返回账号 ID。
type ServerQRSaveFunc func(name string, t drives.DriveType, creds drives.Credentials) (int64, error)

// StartServerQR 通过网盘官方 CAS 接口获取登录二维码，由服务端本地生成二维码图片并轮询登录态。
// save 非空时，扫码成功后由服务端 goroutine 直接完成保存与状态更新，不依赖前端轮询。
func StartServerQR(t drives.DriveType, name string, save ServerQRSaveFunc) (*ServerQRSession, error) {
	if !ServerQRSupported(t) {
		return nil, errors.New(drives.Label(t) + "暂不支持纯服务端扫码，请使用「手动输入 Token / Cookie」")
	}
	qrData, message, token, meta, err := startQRForDrive(t)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" {
		name = drives.Label(t) + "扫码账号"
	}
	s := &ServerQRSession{
		ID:        randomHex(16),
		Type:      t,
		Name:      strings.TrimSpace(name),
		Status:    "waiting",
		Message:   message,
		QRData:    qrData,
		CreatedAt: time.Now(),
		token:     token,
		qrMeta:    meta,
	}
	serverQRMu.Lock()
	for id, old := range serverQRSessions {
		if time.Since(old.CreatedAt) > serverQRTTL {
			old.mu.Lock()
			old.stopped = true
			old.mu.Unlock()
			delete(serverQRSessions, id)
		}
	}
	serverQRSessions[s.ID] = s
	serverQRMu.Unlock()
	go pollServerQR(s, save)
	core.LogInfo("ServerQR", "创建扫码登录会话："+s.Name)
	return s.Public(), nil
}

// GetServerQRLive 返回会话原始指针（含凭据），仅供服务端内部保存使用，切勿直接序列化给前端。
func GetServerQRLive(id string) *ServerQRSession {
	serverQRMu.Lock()
	defer serverQRMu.Unlock()
	s := serverQRSessions[id]
	if s == nil {
		return nil
	}
	if time.Since(s.CreatedAt) > serverQRTTL {
		s.mu.Lock()
		if s.Status == "waiting" {
			s.Status = "expired"
			s.Message = "二维码已过期，请点击「刷新二维码」"
		}
		s.stopped = true
		s.mu.Unlock()
		delete(serverQRSessions, id)
		return s
	}
	return s
}

func GetServerQR(id string) *ServerQRSession {
	if s := GetServerQRLive(id); s != nil {
		return s.Public()
	}
	return nil
}

// Public 显式构造对外 DTO：只导出展示字段，避免复制 sync.Mutex 及泄露凭据。
func (s *ServerQRSession) Public() *ServerQRSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &ServerQRSession{
		ID:        s.ID,
		Type:      s.Type,
		Name:      s.Name,
		Status:    s.Status,
		Message:   s.Message,
		QRData:    s.QRData,
		AccountID: s.AccountID,
		CreatedAt: s.CreatedAt,
	}
}

func (s *ServerQRSession) CredentialsCopy() drives.Credentials {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.creds
}

func (s *ServerQRSession) MarkSaved(accountID int64) {
	s.mu.Lock()
	s.AccountID = accountID
	s.Status = "success"
	s.Message = "登录成功，凭据已加密保存"
	s.mu.Unlock()
}

func (s *ServerQRSession) MarkFailed(msg string) {
	s.mu.Lock()
	s.Status = "failed"
	s.Message = msg
	s.mu.Unlock()
}

// EnsureSaved 保证扫码凭据只落库一次，供服务端回调与状态接口兜底共用。
func (s *ServerQRSession) EnsureSaved(save ServerQRSaveFunc) {
	if save == nil {
		return
	}
	s.mu.Lock()
	if s.Status != "success" || s.AccountID != 0 || s.saving || s.creds == nil {
		s.mu.Unlock()
		return
	}
	creds := s.creds
	name, typ := s.Name, s.Type
	s.saving = true
	s.mu.Unlock()

	id, err := save(name, typ, creds)
	s.mu.Lock()
	s.saving = false
	if err != nil {
		s.Status, s.Message = "failed", "保存账号失败："+err.Error()
		core.LogWarn("ServerQR", s.Name+" 保存扫码账号失败: "+err.Error())
	} else {
		s.AccountID, s.Status, s.Message = id, "success", "登录成功，凭据已加密保存"
	}
	s.mu.Unlock()
}

// completeServerQR 在扫码换票成功后立即落库，避免把凭据保存依赖在前端轮询上。
func completeServerQR(s *ServerQRSession, creds drives.Credentials, save ServerQRSaveFunc) {
	s.mu.Lock()
	s.creds = creds
	s.Status = "success"
	s.Message = "扫码成功，正在保存账号..."
	s.mu.Unlock()
	core.LogInfo("ServerQR", s.Name+" 扫码成功")
	s.EnsureSaved(save)
}

func pollServerQR(s *ServerQRSession, save ServerQRSaveFunc) {
	deadline := s.CreatedAt.Add(serverQRTTL)
	for {
		s.mu.Lock()
		stopped := s.stopped || s.Status != "waiting"
		token := s.token
		meta := s.qrMeta
		s.mu.Unlock()
		if stopped || time.Now().After(deadline) {
			s.mu.Lock()
			if s.Status == "waiting" {
				s.Status = "expired"
				s.Message = "二维码已过期，请点击「刷新二维码」"
			}
			s.mu.Unlock()
			return
		}
		time.Sleep(2 * time.Second)

		creds, status, message := pollQRForDrive(s.Type, token, meta)
		switch status {
		case "waiting":
			continue
		case "scanned":
			s.mu.Lock()
			s.Message = firstNonEmpty(message, "已扫码，请在手机上确认登录")
			s.mu.Unlock()
			continue
		case "expired":
			s.mu.Lock()
			s.Status, s.Message = "expired", firstNonEmpty(message, "二维码已过期，请点击「刷新二维码」")
			s.mu.Unlock()
			return
		case "failed":
			s.mu.Lock()
			s.Status, s.Message = "failed", firstNonEmpty(message, "扫码登录已取消或失败，请重新获取二维码")
			s.mu.Unlock()
			return
		case "success":
			if len(creds) == 0 {
				s.mu.Lock()
				s.Status, s.Message = "failed", "扫码未返回登录态，请重新扫码"
				s.mu.Unlock()
				return
			}
			completeServerQR(s, creds, save)
			return
		}
	}
}

func pollQuarkQR(token string) (drives.Credentials, string, string) {
	q := url.Values{}
	q.Set("client_id", "532")
	q.Set("v", "1.2")
	q.Set("token", token)
	q.Set("request_id", randomUUID())
	res, err := core.DoRequest("GET", "https://uop.quark.cn/cas/ajax/getServiceTicketByQrcodeToken?"+q.Encode(),
		map[string]string{"Referer": "https://pan.quark.cn/", "Accept": "application/json"}, nil, 10*time.Second)
	if err != nil {
		return nil, "waiting", ""
	}
	var st struct {
		Status  int    `json:"status"`
		Message string `json:"message"`
		Data    struct {
			Members struct {
				ServiceTicket string `json:"service_ticket"`
			} `json:"members"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.RawBody, &st); err != nil {
		return nil, "waiting", ""
	}
	switch st.Status {
	case 2000000:
		if st.Data.Members.ServiceTicket == "" {
			return nil, "waiting", ""
		}
		creds, err := exchangeQuarkTicket(st.Data.Members.ServiceTicket)
		if err != nil {
			return nil, "failed", "换取登录态失败：" + err.Error()
		}
		return creds, "success", ""
	case 50004001:
		return nil, "waiting", ""
	case 50004002:
		return nil, "expired", "二维码已过期，请点击「刷新二维码」"
	case 50004003, 50004004:
		return nil, "failed", "扫码登录已取消或失败，请重新获取二维码"
	default:
		if strings.Contains(strings.ToLower(st.Message), "expired") {
			return nil, "expired", "二维码已过期，请点击「刷新二维码」"
		}
		return nil, "waiting", ""
	}
}

// quarkLoginSteps 定义夸克扫码换票的完整官方链路；最后一跳 auth/pc/flush 负责下发短期签名 __puus。
var quarkLoginSteps = []string{
	"https://uop.quark.cn/",
	"https://pan.quark.cn/",
	"https://pan.quark.cn/account/info?st={TICKET}&lw=scan",
	"https://pan.quark.cn/account/user_login_method_info?fr=pc&platform=pc",
	"https://drive-pc.quark.cn/1/clouddrive/auth/pc/flush?pr=ucpro&fr=pc&uc_param_str=",
}

// exchangeQuarkTicket 用 service_ticket 走夸克官网完整登录链，逐步收集所有 quark.cn Cookie。
// 只请求 account/info 会拿到残缺登录态（缺少 __puus），导致账号很快过期。
func exchangeQuarkTicket(ticket string) (drives.Credentials, error) {
	s := newQuarkCookieSession()
	for _, step := range quarkLoginSteps {
		target := strings.ReplaceAll(step, "{TICKET}", url.QueryEscape(ticket))
		if _, err := s.get(target, "https://pan.quark.cn/"); err != nil {
			return nil, fmt.Errorf("换取夸克登录态失败：%w", err)
		}
	}
	creds, err := NormalizeCredentials(drives.Quark, BrowserPayload{Cookie: s.header()})
	if err != nil {
		return nil, err
	}
	parsed := core.ParseCookieHeader(creds.Cookie())
	if parsed["__pus"] == "" || parsed["__puus"] == "" {
		return nil, errors.New("扫码未返回完整夸克登录态（缺少 __pus/__puus），请重新扫码")
	}
	return creds, nil
}

// HandleServerQRPage 提供纯二维码页面（固定合适尺寸展示，不加载官网内容，也无需尺寸调节）。
func HandleServerQRPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'")

	sid := strings.TrimPrefix(r.URL.Path, "/auth/qr/")
	s := GetServerQR(sid)
	if s == nil {
		_, _ = io.WriteString(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>二维码已失效</title><style>`+qrPageCSS+`</style></head><body><div class="card">
<h1>二维码已失效</h1><p>请返回主页面重新获取二维码。</p><button class="action" onclick="location.replace('/')">返回主界面</button></div></body></html>`)
		return
	}
	page := fmt.Sprintf(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>%s · 扫码登录</title>
<style>%s</style></head><body><div class="card">
<div class="head"><span class="dot"></span><span>%s · 扫码登录</span></div>
<div class="qrbox" id="qrbox"><img id="qr" alt="登录二维码" src="%s"></div>
<p id="msg" class="msg">%s</p>
<div class="foot"><button type="button" id="refresh">刷新二维码</button><button type="button" id="back">返回主界面</button></div>
</div><script>
(function(){var sid=%q,label=%q,name=%q,msg=document.getElementById('msg'),done=false;
document.getElementById('back').onclick=function(){location.replace('/')};
document.getElementById('refresh').onclick=function(){fetch('/api/auth/qr/start',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({type:label,name:name})}).then(function(r){return r.json()}).then(function(d){if(d&&d.id){history.replaceState(null,'','/auth/qr/'+d.id);location.reload()}else{msg.textContent=(d&&d.error)||'刷新失败'}}).catch(function(){msg.textContent='无法连接 NAS'})};
function poll(){fetch('/api/auth/qr/'+encodeURIComponent(sid)).then(function(r){return r.json()}).then(function(d){if(!d)return;
 if(d.message)msg.textContent=d.message;
 if(d.status==='success'&&!done){done=true;msg.textContent='✓ 登录成功，凭据已保存';
  try{if(window.opener)window.opener.postMessage({type:'panshelve:qr-auth',sid:sid,status:'success'},location.origin)}catch(e){}
  setTimeout(function(){if(window.opener)window.close();else location.replace('/')},1500)}
 else if(d.status==='expired'||d.status==='failed'){msg.textContent='! '+d.message}
}).catch(function(){})}
poll();setInterval(poll,1500);
})();
</script></body></html>`,
		drives.Label(s.Type), qrPageCSS, drives.Label(s.Type), s.QRData, s.Message, s.ID, string(s.Type), s.Name)
	_, _ = io.WriteString(w, page)
}
