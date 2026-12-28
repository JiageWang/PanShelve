package authhelper

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"panshelve/internal/core"
	"panshelve/internal/drives"
)

const autoSessionTTL = 15 * time.Minute

type AutoSession struct {
	ID           string           `json:"id"`
	Type         drives.DriveType `json:"type"`
	Name         string           `json:"name"`
	LoginURL     string           `json:"loginUrl"`
	Mode         string           `json:"mode"`   // bookmarklet
	Status       string           `json:"status"` // waiting | success | failed | expired
	Message      string           `json:"message"`
	AccountID    int64            `json:"accountId,omitempty"`
	QRData       string           `json:"qr,omitempty"`
	QRUpdatedAt  time.Time        `json:"qrUpdatedAt,omitempty"`
	CreatedAt    time.Time        `json:"createdAt"`
	mu           sync.Mutex
	cookies      map[string]string
	localStorage map[string]map[string]string
	creds        drives.Credentials
	Credentials  drives.Credentials `json:"-"`
}

var autoSessions = map[string]*AutoSession{}
var autoMu sync.Mutex

func AutoLoginURL(t drives.DriveType) string {
	switch t {
	case drives.Baidu:
		return "https://pan.baidu.com/"
	case drives.Pan115:
		return "https://115.com/"
	case drives.Quark:
		return "https://pan.quark.cn/"
	case drives.Aliyun:
		return "https://www.alipan.com/"
	default:
		return ""
	}
}

func StartAutoSession(t drives.DriveType, name string) (*AutoSession, error) {
	if AutoLoginURL(t) == "" {
		return nil, errors.New("不支持的网盘类型")
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" {
		name = drives.Label(t) + "账号"
	}
	s := &AutoSession{
		ID: hex.EncodeToString(buf), Type: t, Name: strings.TrimSpace(name),
		LoginURL: AutoLoginURL(t), Mode: "bookmarklet",
		Status: "waiting", Message: "等待在网盘页面运行授权书签采集登录态", CreatedAt: time.Now(),
		cookies: map[string]string{}, localStorage: map[string]map[string]string{},
	}
	autoMu.Lock()
	for id, old := range autoSessions {
		if time.Since(old.CreatedAt) > autoSessionTTL {
			delete(autoSessions, id)
		}
	}
	autoSessions[s.ID] = s
	autoMu.Unlock()
	core.LogInfo("AutoAuth", fmt.Sprintf("创建授权会话：%s (%s)", s.Name, t))
	return s, nil
}

func GetAutoSession(id string) *AutoSession {
	autoMu.Lock()
	defer autoMu.Unlock()
	s := autoSessions[id]
	if s == nil {
		return nil
	}
	if time.Since(s.CreatedAt) > autoSessionTTL {
		s.Status = "expired"
		s.Message = "授权会话已过期，请重新发起"
		delete(autoSessions, id)
		return s
	}
	return s
}

// Public 显式构造对外 DTO：只导出展示字段，避免复制 sync.Mutex 及泄露凭据。
func (s *AutoSession) Public() *AutoSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &AutoSession{
		ID:          s.ID,
		Type:        s.Type,
		Name:        s.Name,
		LoginURL:    s.LoginURL,
		Mode:        s.Mode,
		Status:      s.Status,
		Message:     s.Message,
		AccountID:   s.AccountID,
		QRData:      s.QRData,
		QRUpdatedAt: s.QRUpdatedAt,
		CreatedAt:   s.CreatedAt,
	}
}

func (s *AutoSession) addCookies(cookies map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range cookies {
		if k != "" && v != "" {
			s.cookies[k] = v
		}
	}
}

// CollectAutoSession 合并用户浏览器书签采集到的 Cookie / localStorage，并规范化出有效凭据。
func CollectAutoSession(id string, p BrowserPayload) (drives.Credentials, error) {
	s := GetAutoSession(id)
	if s == nil {
		return nil, errors.New("授权会话不存在或已过期")
	}
	if s.Status == "success" {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.creds, nil
	}
	cookies := map[string]string{}
	for k, v := range core.ParseCookieHeader(p.Cookie) {
		cookies[k] = v
	}
	for _, c := range p.Cookies {
		if c.Name != "" && c.Value != "" {
			cookies[c.Name] = c.Value
		}
	}
	s.addCookies(cookies)
	s.mu.Lock()
	if p.LocalStorage != nil {
		if s.localStorage == nil {
			s.localStorage = map[string]map[string]string{}
		}
		for origin, kv := range p.LocalStorage {
			if s.localStorage[origin] == nil {
				s.localStorage[origin] = map[string]string{}
			}
			for k, v := range kv {
				s.localStorage[origin][k] = v
			}
		}
	}
	payload := BrowserPayload{
		Cookie:       core.StringifyCookies(s.cookies),
		LocalStorage: s.localStorage,
		AccessToken:  p.AccessToken,
		RefreshToken: p.RefreshToken,
		Bdstoken:     p.Bdstoken,
		DriveID:      p.DriveID,
	}
	s.mu.Unlock()

	creds, err := NormalizeCredentials(s.Type, payload)
	if err != nil {
		s.mu.Lock()
		s.Message = err.Error()
		s.mu.Unlock()
		return nil, err
	}
	s.mu.Lock()
	s.creds = creds
	s.Credentials = creds
	s.Status = "success"
	s.Message = "登录态获取成功，正在保存账号..."
	s.mu.Unlock()
	return creds, nil
}

func MarkAutoSuccess(id string, accountID int64) {
	s := GetAutoSession(id)
	if s == nil {
		return
	}
	s.mu.Lock()
	s.AccountID = accountID
	s.Status = "success"
	s.Message = "登录成功，凭据已加密保存"
	s.mu.Unlock()
	core.LogInfo("AutoAuth", id+" 授权成功，账号 ID "+fmt.Sprint(accountID))
}

func MarkAutoFailed(id, msg string) {
	s := GetAutoSession(id)
	if s == nil {
		return
	}
	s.mu.Lock()
	s.Status = "failed"
	s.Message = msg
	s.mu.Unlock()
}

// SetAutoQR 保存用户浏览器从官方登录页提取的二维码图片（仅允许较小的位图 dataURL）。
func SetAutoQR(id, dataURL string) error {
	s := GetAutoSession(id)
	if s == nil {
		return errors.New("授权会话不存在或已过期")
	}
	prefix := ""
	for _, p := range []string{"data:image/png;base64,", "data:image/jpeg;base64,", "data:image/webp;base64,"} {
		if strings.HasPrefix(dataURL, p) {
			prefix = p
			break
		}
	}
	if prefix == "" {
		return errors.New("仅支持 PNG / JPEG / WEBP 格式的二维码图片")
	}
	if len(dataURL)-len(prefix) > 3*1024*1024 {
		return errors.New("二维码图片过大")
	}
	s.mu.Lock()
	s.QRData = dataURL
	s.QRUpdatedAt = time.Now()
	if s.Status == "waiting" {
		s.Message = "二维码已就绪，请用手机 App 扫码；登录成功后再次点击书签采集登录态"
	}
	s.mu.Unlock()
	return nil
}

// BaseURL 从当前请求推导 NAS 访问地址，确保书签回传地址与用户浏览器访问的主机一致。
func BaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// Bookmarklet 生成一次性授权书签脚本（无需安装浏览器插件）。
// 在官方登录页运行时，先静默提取页面二维码供纯二维码视图展示，再采集登录态。
func Bookmarklet(sid, baseURL string) string {
	p := strings.TrimRight(baseURL, "/")
	js := fmt.Sprintf(`(function(){var B=%q,S=%q,o={};try{Object.keys(localStorage).forEach(function(k){o[k]=localStorage.getItem(k)||''})}catch(e){}var s={};s[location.origin]=o;
function getQR(){var a=[];
document.querySelectorAll('canvas').forEach(function(c){if(!c.width||!c.height)return;var t=(c.id||'')+' '+(c.className||'');if(/qr|code|二维码/i.test(t)||(c.width>=120&&c.height>=120&&c.width<=600&&c.height<=600)){try{a.push(c.toDataURL('image/png'))}catch(e){}}});
document.querySelectorAll('img').forEach(function(i){var src=i.src||'',t=src+' '+(i.alt||'')+' '+(i.className||'');if(/qr|code|二维码/i.test(t)||/^data:image\/(png|jpeg|webp);base64,/i.test(src)){if(/^data:image\//i.test(src)){a.push(src);return}try{var cv=document.createElement('canvas');cv.width=i.naturalWidth;cv.height=i.naturalHeight;cv.getContext('2d').drawImage(i,0,0);a.push(cv.toDataURL('image/png'))}catch(e){}}});
document.querySelectorAll('div,span,section').forEach(function(el){var bg=getComputedStyle(el).backgroundImage||'',m=bg.match(/url\(["']?([^"')]+)["']?\)/);if(m&&/qr|code/i.test(m[1]))a.push(m[1])});
for(var j=0;j<a.length;j++){var q=a[j];if(q&&q.length<3000000&&/^data:image\/(png|jpeg|webp);base64,/i.test(q))return q}return ''}
var Q=getQR();if(Q){fetch(B+'/api/auth/auto/'+S+'/qr',{method:'POST',mode:'cors',credentials:'omit',headers:{'Content-Type':'application/json'},body:JSON.stringify({qr:Q})}).catch(function(){})}
fetch(B+'/api/auth/auto/'+S+'/collect',{method:'POST',mode:'cors',credentials:'omit',headers:{'Content-Type':'application/json'},body:JSON.stringify({cookie:document.cookie||'',cookies:[],localStorage:s})}).then(function(r){return r.json()}).then(function(d){if(d&&d.done){alert('登录态采集成功，即将返回 PanShelve');location.replace(B+'/auth/auto/done?sid='+S);}else{alert('采集未完成：'+((d&&d.error)||'未识别有效登录态，请尝试 CDP 或手动粘贴'));}}).catch(function(e){alert('无法连接 NAS：'+e.message)});})();`, p, sid)
	return "javascript:" + escapeBookmarkletJS(js)
}

func escapeBookmarkletJS(js string) string {
	var b strings.Builder
	for _, r := range js {
		switch {
		case r <= ' ' || r == '"' || r == '<' || r == '>' || r == '&' || r == '#':
			fmt.Fprintf(&b, "%%%02X", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// HandleAutoEntry 提供用户浏览器授权页与完成回跳页。
func HandleAutoEntry(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/auth/auto/")
	if p == "done" {
		renderDonePage(w, r)
		return
	}
	s := GetAutoSession(p)
	if s == nil {
		writeAutoHTML(w, http.StatusGone, "授权会话不存在或已过期", "请返回主页面重新点击「自动获取」。", false, "")
		return
	}
	if s.Status == "success" {
		http.Redirect(w, r, "/auth/auto/done?sid="+s.ID, http.StatusFound)
		return
	}
	s.mu.Lock()
	loginURL, status, message := s.LoginURL, s.Status, s.Message
	s.mu.Unlock()

	base := BaseURL(r)
	bm := Bookmarklet(s.ID, base)
	label := drives.Label(s.Type)
	page := fmt.Sprintf(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>%s 授权</title>
<style>%s
.steps{text-align:left;margin:16px 0;padding:14px 18px;border:1px solid #2a3955;border-radius:12px;background:#0d1422;color:#a9b8d4;font-size:12px;line-height:1.9}
.steps b{color:#f7c86a}.bookmark{display:inline-block;margin:12px 0 4px;padding:11px 20px;border-radius:10px;
background:linear-gradient(135deg,#f2b544,#f59e0b);color:#14100a;font-weight:700;font-size:13px;text-decoration:none;cursor:grab}
.meta{font-size:11px;color:#6d7e9c;word-break:break-all;margin:8px 0}
#msg{margin-top:12px;color:#f7d692}</style></head><body><div class="card" style="width:min(560px,94vw)">
<div class="spin" id="spin"></div><h1>%s · 浏览器授权</h1>
<p>无需内置浏览器和插件。使用你当前访问页面的浏览器登录官方网盘，再用下方「授权书签」一键回传登录态。</p>
<div class="steps">
1. 把下方金色按钮<b>拖到浏览器书签栏</b>（仅需一次）<br>
2. 点击「打开官方登录页」，在<b>真实网盘域名</b>完成登录<br>
3. 保持在该页面，点击书签栏的<b>「采集登录态」</b>，自动回传并跳回本页
</div>
<a class="bookmark" href="%s" onclick="event.preventDefault();alert('请按住此按钮拖到浏览器书签栏')">采集登录态</a>
<div class="meta">书签拖拽一次即可反复使用；每次授权会自动绑定当前会话。</div>
<div style="display:flex;gap:10px;justify-content:center;flex-wrap:wrap;margin-top:14px">
<a class="primary" href="%s" target="_blank" rel="noopener">打开 %s 官方登录页 ↗</a>
<button onclick="location.reload()">刷新状态</button></div>
<p id="msg">%s</p>
</div><script>
(function(){var sid=%q,status=%q;
setInterval(function(){
 fetch('/api/auth/auto/'+encodeURIComponent(sid)).then(function(r){return r.json()}).then(function(d){
  if(!d)return;
  var msg=document.getElementById('msg');if(msg&&d.message)msg.textContent=d.message;
  if(d.status==='success'){location.replace('/auth/auto/done?sid='+encodeURIComponent(sid));}
  else if(d.status==='failed'||d.status==='expired'){
   var t=document.getElementById('title');if(t)t.textContent='授权未完成';
   var s=document.getElementById('spin');if(s)s.style.display='none';
  }
 }).catch(function(){});
},1500);
})();
</script></body></html>`,
		label, autoPageCSS, label,
		html.EscapeString(bm), html.EscapeString(loginURL), label, message,
		p, status)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, page)
}

func renderDonePage(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("sid")
	s := GetAutoSession(sid)
	status := "failed"
	title := "授权未完成"
	detail := "请返回主页面重试，或使用 CDP / 手动粘贴方式。"
	if s != nil && s.Status == "success" {
		status = "success"
		title = "登录成功"
		detail = s.Message + "，即将自动返回主界面。"
	} else if s != nil {
		detail = s.Message
	}
	html := fmt.Sprintf(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title>
<style>%s</style></head><body><div class="card">
<div class="badge %s">%s</div><h1>%s</h1><p>%s</p>
<button onclick="location.replace('/')">返回主界面</button>
</div><script>
(function(){var sid=%q,ok=%v;try{if(window.opener){window.opener.postMessage({type:'panshelve:auto-auth',sid:sid,status:%q,message:%q},location.origin);}}catch(e){}
setTimeout(function(){if(ok&&window.opener){window.close();}else{location.replace('/');}},1800);})();
</script></body></html>`, title, autoPageCSS, status, "✓", title, detail, sid, status == "success", status, detail)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, html)
}

func writeAutoHTML(w http.ResponseWriter, code int, title, detail string, ok bool, sid string) {
	status := "failed"
	if ok {
		status = "success"
	}
	html := fmt.Sprintf(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>%s</title>
<style>%s</style></head><body><div class="card"><div class="badge %s">!</div><h1>%s</h1><p>%s</p></div>
<script>try{if(window.opener)window.opener.postMessage({type:'panshelve:auto-auth',sid:%q,status:%q,message:%q},location.origin);}catch(e){}</script>
</body></html>`, title, autoPageCSS, status, title, detail, sid, status, detail)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, html)
}

const autoPageCSS = `
*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;background:#0a0e16;color:#e8edf7;
font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif}
.card{width:min(440px,90vw);padding:36px 32px;border-radius:20px;border:1px solid #22304a;background:#111827;
box-shadow:0 12px 40px rgba(0,0,0,.4);text-align:center}
h1{margin:18px 0 10px;font-size:20px}p{margin:8px 0;color:#8a98b3;font-size:13px;line-height:1.7}
.hint{color:#6d7e9c;font-size:11px}a,button{display:inline-block;margin-top:12px;padding:10px 18px;border-radius:10px;
border:1px solid rgba(242,181,68,.4);background:#f2b544;color:#14100a;text-decoration:none;font-size:13px;font-weight:600;cursor:pointer}
button{background:#172033;color:#d6dfef;border-color:#2a3955}
.spin{width:38px;height:38px;margin:auto;border:3px solid #2a3955;border-top-color:#f2b544;border-radius:50%;animation:spin .8s linear infinite}
@keyframes spin{to{transform:rotate(360deg)}}
.badge{width:46px;height:46px;margin:auto;display:grid;place-items:center;border-radius:50%;font-size:22px;font-weight:700}
.badge.success{background:rgba(52,211,153,.15);color:#34d399;border:1px solid rgba(52,211,153,.4)}
.badge.failed{background:rgba(244,154,168,.15);color:#f49aa8;border:1px solid rgba(244,154,168,.4)}
`

// HandleQRPage 提供只展示二维码的纯净页面：不加载官网导航、广告或其他内容，二维码尺寸可自由调整。
func HandleQRPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'")

	s := GetAutoSession(strings.TrimPrefix(r.URL.Path, "/auth/qr/"))
	if s == nil || s.Status == "expired" {
		_, _ = io.WriteString(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>二维码已过期</title><style>`+qrPageCSS+`</style></head><body><div class="card">
<h1>二维码已过期</h1><p>请返回主页面重新点击「扫码登录」。</p><button onclick="location.replace('/')">返回主界面</button></div></body></html>`)
		return
	}
	bm := Bookmarklet(s.ID, BaseURL(r))
	label := drives.Label(s.Type)
	page := fmt.Sprintf(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>%s · 扫码登录</title>
<style>%s</style></head><body><div class="card">
<div class="head"><span class="dot"></span><span>%s · 扫码登录</span></div>
<div class="qrbox" id="qrbox"><img id="qr" alt="登录二维码" hidden><div id="placeholder" class="placeholder">等待二维码…</div></div>
<div class="sizebar">
<button type="button" class="step" id="minus" title="缩小">−</button>
<input id="size" type="range" min="160" max="420" step="10" value="240" aria-label="二维码大小">
<button type="button" class="step" id="plus" title="放大">+</button>
<span class="px" id="px">240px</span>
</div>
<div class="presets"><button type="button" data-s="180">小</button><button type="button" data-s="240">标准</button><button type="button" data-s="320">大</button><button type="button" data-s="400">特大</button></div>
<p id="msg" class="msg">%s</p>
<div class="setup" id="setup">
<div class="setup-tip">首次使用：把下方按钮拖到书签栏，在官方登录页点一次即可抓取二维码并采集登录态</div>
<a class="bookmark" href="%s" draggable onclick="event.preventDefault();alert('请把此按钮拖到浏览器书签栏')">采集二维码 / 登录态</a>
</div>
<div class="foot"><a href="%s" target="_blank" rel="noopener">打开官方登录页 ↗</a><button type="button" id="refresh">刷新状态</button><button type="button" id="back">返回主界面</button></div>
</div><script>
(function(){var sid=%q,img=document.getElementById('qr'),box=document.getElementById('qrbox'),ph=document.getElementById('placeholder'),
range=document.getElementById('size'),px=document.getElementById('px'),msg=document.getElementById('msg'),setup=document.getElementById('setup'),
last='',done=false;
function applySize(v){v=Math.max(160,Math.min(420,parseInt(v,10)||240));range.value=v;px.textContent=v+'px';box.style.setProperty('--qr-size',v+'px');try{localStorage.setItem('panshelve_qr_size',String(v))}catch(e){}}
try{applySize(localStorage.getItem('panshelve_qr_size')||240)}catch(e){applySize(240)}
range.addEventListener('input',function(){applySize(range.value)});
document.getElementById('minus').onclick=function(){applySize(parseInt(range.value,10)-20)};
document.getElementById('plus').onclick=function(){applySize(parseInt(range.value,10)+20)};
document.querySelectorAll('.presets button').forEach(function(b){b.onclick=function(){applySize(b.getAttribute('data-s'))}});
document.getElementById('refresh').onclick=function(){poll()};
document.getElementById('back').onclick=function(){location.replace('/')};
function setQR(q){if(!q||q===last)return;last=q;img.src=q;img.hidden=false;ph.hidden=true;setup.hidden=true}
function poll(){fetch('/api/auth/auto/'+encodeURIComponent(sid)).then(function(r){return r.json()}).then(function(d){if(!d)return;
 setQR(d.qr);if(d.message)msg.textContent=d.message;
 if(d.status==='success'&&!done){done=true;msg.textContent='✓ 登录成功，凭据已保存';
  try{if(window.opener)window.opener.postMessage({type:'panshelve:auto-auth',sid:sid,status:'success'},location.origin)}catch(e){}
  setTimeout(function(){if(window.opener)window.close();else location.replace('/')},1500)}
 else if(d.status==='failed'||d.status==='expired'){msg.textContent='! '+d.message;if(d.status==='expired')setTimeout(function(){location.reload()},1200)}
}).catch(function(){})}
poll();setInterval(poll,1500);
})();
</script></body></html>`,
		label, qrPageCSS, label, html.EscapeString(s.Message), html.EscapeString(bm), html.EscapeString(s.LoginURL), s.ID)
	_, _ = io.WriteString(w, page)
}

const qrPageCSS = `
*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;background:#0a0e16;color:#e8edf7;
font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif}
.card{width:min(480px,94vw);padding:22px 24px;border-radius:18px;border:1px solid #22304a;background:#111827;
box-shadow:0 12px 40px rgba(0,0,0,.4);text-align:center}
.head{display:flex;align-items:center;justify-content:center;gap:8px;font-size:14px;font-weight:600;color:#d6dfef}
.dot{width:7px;height:7px;border-radius:50%;background:#f2b544}
.qrbox{--qr-size:240px;width:var(--qr-size);height:var(--qr-size);margin:18px auto 14px;padding:10px;border-radius:14px;
background:#fff;display:grid;place-items:center;transition:width .15s ease,height .15s ease}
.qrbox img{width:100%;height:100%;object-fit:contain;display:block;image-rendering:pixelated}
.placeholder{color:#64748b;font-size:12px}
.sizebar{display:flex;align-items:center;gap:8px;justify-content:center}
.sizebar input[type=range]{width:min(200px,46vw);accent-color:#f2b544}
.step{width:26px;height:26px;border-radius:8px;border:1px solid #2a3955;background:#172033;color:#d6dfef;cursor:pointer;font-size:15px;line-height:1}
.px{font-size:11px;color:#8a98b3;min-width:38px;text-align:left}
.presets{display:flex;gap:6px;justify-content:center;margin-top:8px}
.presets button{padding:4px 10px;border-radius:8px;border:1px solid #2a3955;background:#172033;color:#8a98b3;font-size:11px;cursor:pointer}
.presets button:hover{color:#f7c86a;border-color:rgba(242,181,68,.6)}
.msg{margin:12px 0 4px;font-size:12px;color:#f7d692;line-height:1.6;min-height:18px}
.setup{margin:12px 0 4px;padding:12px;border-radius:12px;border:1px solid #2a3955;background:#0d1422}
.setup-tip{font-size:11px;color:#8a98b3;line-height:1.6}
.bookmark{display:inline-block;margin-top:10px;padding:9px 16px;border-radius:9px;background:linear-gradient(135deg,#f2b544,#f59e0b);
color:#14100a;font-weight:700;font-size:12px;text-decoration:none;cursor:grab}
.foot{display:flex;gap:14px;justify-content:center;flex-wrap:wrap;margin-top:14px;padding-top:12px;border-top:1px solid #22304a}
.foot a,.foot button{background:none;border:none;padding:0;color:#8a98b3;font-size:11px;text-decoration:none;cursor:pointer}
.foot a:hover,.foot button:hover{color:#f7c86a}
h1{font-size:18px}p{color:#8a98b3;font-size:13px;line-height:1.7}
button.action{padding:10px 18px;border-radius:10px;border:1px solid #2a3955;background:#172033;color:#d6dfef;cursor:pointer}
`

// HandleCollectorJS 提供书签脚本的可读版本，便于用户查看其采集范围。
func HandleCollectorJS(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSpace(r.URL.Query().Get("sid"))
	base := BaseURL(r)
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, Bookmarklet(sid, base))
}
