package api

import (
	"net/http"
	"sync"
	"time"

	"panshelve/internal/authhelper"
	"panshelve/internal/core"
	"panshelve/internal/drives"
)

// 本文件实现「浏览器自动获取登录态」会话：由浏览器插件/CDP 收集已登录网盘的 Cookie
// 与 localStorage，经一次性会话 ID 回传后写入账号凭据。所有接口均需登录态。
type browserAutoSession struct {
	ID        string           `json:"id"`
	Type      drives.DriveType `json:"type"`
	Name      string           `json:"name"`
	Status    string           `json:"status"` // launching | waiting | success | failed
	Message   string           `json:"message"`
	Source    string           `json:"source,omitempty"`
	AccountID int64            `json:"accountId,omitempty"`
	CreatedAt time.Time        `json:"createdAt"`

	mu      sync.Mutex
	creds   drives.Credentials
	stopped bool
	claimed bool // 防止并发轮询同一会话时重复写入凭据
}

var browserAutoSessions = map[string]*browserAutoSession{}
var browserAutoMu sync.Mutex

// cleanupBrowserAutoSessions 回收过期会话；终态会话保留 1 分钟供前端读取结果。
func cleanupBrowserAutoSessions() {
	browserAutoMu.Lock()
	defer browserAutoMu.Unlock()
	for id, s := range browserAutoSessions {
		age := time.Since(s.CreatedAt)
		terminal := s.Status == "success" || s.Status == "failed"
		if age > 5*time.Minute || (terminal && age > time.Minute) {
			delete(browserAutoSessions, id)
		}
	}
}

func handleBrowserAuto(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Type drives.DriveType `json:"type"`
		Name string           `json:"name"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	creds, source, err := authhelper.AutoAcquireFromBrowser(req.Type)
	if err != nil {
		writeJSON(w, 200, map[string]any{
			"ok": false, "canLaunch": true, "error": err.Error(),
		})
		return
	}
	acc, err := upsertCredentials(req.Name, req.Type, creds)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error(), "canLaunch": true})
		return
	}
	check, _ := drives.CheckAccount(acc.ID)
	writeJSON(w, 200, map[string]any{
		"ok": true, "accountId": acc.ID, "source": source,
		"message": "已从" + source + "自动获取并保存登录态" + func() string {
			if check.Message != "" {
				return "（" + check.Message + "）"
			}
			return ""
		}(),
	})
}

func handleBrowserWindowStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Type drives.DriveType `json:"type"`
		Name string           `json:"name"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	s := &browserAutoSession{
		ID:        authhelper.RandomToken(),
		Type:      req.Type,
		Name:      req.Name,
		Status:    "launching",
		Message:   "正在打开浏览器自动登录窗口...",
		CreatedAt: time.Now(),
	}
	cleanupBrowserAutoSessions()
	browserAutoMu.Lock()
	browserAutoSessions[s.ID] = s
	browserAutoMu.Unlock()
	go func() {
		creds, source, err := authhelper.ManagedBrowserLogin(req.Type, req.Name, 3*time.Minute)
		s.mu.Lock()
		defer s.mu.Unlock()
		if err != nil {
			s.Status, s.Message = "failed", err.Error()
			core.LogWarn("BrowserAuto", err.Error())
			return
		}
		s.creds = creds
		s.Source = source
		s.Status, s.Message = "success", "自动登录成功，正在保存账号..."
	}()
	writeJSON(w, 200, map[string]any{"id": s.ID, "status": s.Status, "message": s.Message})
}

func handleBrowserWindowStatus(w http.ResponseWriter, r *http.Request) {
	cleanupBrowserAutoSessions()
	browserAutoMu.Lock()
	s := browserAutoSessions[r.PathValue("id")]
	browserAutoMu.Unlock()
	if s == nil {
		writeJSON(w, 404, map[string]any{"error": "自动登录会话不存在"})
		return
	}
	s.mu.Lock()
	if s.Status == "launching" {
		s.Status, s.Message = "waiting", "请在弹出的浏览器窗口中登录目标网盘，登录完成后将自动获取并保存"
	}
	creds := s.creds
	st, msg, source, name, typ, accID := s.Status, s.Message, s.Source, s.Name, s.Type, s.AccountID
	if st == "success" && accID == 0 && creds != nil {
		if s.claimed {
			s.mu.Unlock()
			writeJSON(w, 200, map[string]any{
				"id": s.ID, "status": "waiting", "message": "凭据正在加密保存，请稍候刷新",
				"source": source, "accountId": 0,
			})
			return
		}
		s.claimed = true
	}
	s.mu.Unlock()
	if st == "success" && accID == 0 && creds != nil {
		acc, err := upsertCredentials(name, typ, creds)
		if err != nil {
			s.mu.Lock()
			s.Status, s.Message, s.claimed = "failed", err.Error(), false
			s.mu.Unlock()
			st, msg = "failed", err.Error()
		} else {
			_, _ = drives.CheckAccount(acc.ID)
			s.mu.Lock()
			s.AccountID = acc.ID
			s.Message = "登录成功，凭据已加密保存"
			s.creds = nil
			s.mu.Unlock()
			st, msg, accID = "success", "登录成功，凭据已加密保存", acc.ID
		}
	}
	writeJSON(w, 200, map[string]any{
		"id": s.ID, "status": st, "message": msg, "source": source, "accountId": accID,
	})
}
