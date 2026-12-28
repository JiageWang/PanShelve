package api

import (
	"errors"
	"net/http"
	"time"

	"panshelve/internal/authhelper"
	"panshelve/internal/core"
	"panshelve/internal/drives"
)

// saveServerQRCredentials 将扫码获得的凭据加密入库并做一次有效性检测。
func saveServerQRCredentials(name string, t drives.DriveType, creds drives.Credentials) (int64, error) {
	if len(creds) == 0 || (creds.Cookie() == "" && creds["accessToken"] == "" && creds["refreshToken"] == "") {
		return 0, errors.New("扫码未返回有效登录凭据，请重新扫码")
	}
	if err := drives.ValidateCredentials(t, creds); err != nil {
		return 0, err
	}
	acc, err := upsertCredentials(name, t, creds)
	if err != nil {
		return 0, err
	}
	check, err := drives.CheckAccount(acc.ID)
	// 刚扫码完成时登录态在 passport 与网盘服务间存在短暂同步窗口，
	// 首次检测偶发失败时短退避复检一次，避免把新登录账号误标为已失效。
	if err != nil || !check.Valid {
		time.Sleep(900 * time.Millisecond)
		if retry, rerr := drives.CheckAccount(acc.ID); rerr == nil && retry.Valid {
			check = retry
		} else if rerr == nil {
			core.LogWarn("ServerQR", name+" 扫码后凭据校验未通过: "+retry.Message)
		}
	}
	return acc.ID, nil
}

func handleServerQRStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Type drives.DriveType `json:"type"`
		Name string           `json:"name"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	s, err := authhelper.StartServerQR(req.Type, req.Name, saveServerQRCredentials)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{
		"id":      s.ID,
		"url":     "/auth/qr/" + s.ID,
		"qr":      s.QRData,
		"status":  s.Status,
		"message": s.Message,
	})
}

func handleServerQRStatus(w http.ResponseWriter, r *http.Request) {
	s := authhelper.GetServerQRLive(r.PathValue("id"))
	if s == nil {
		writeJSON(w, 404, map[string]any{"error": "扫码会话不存在或已过期"})
		return
	}
	// 兜底：若服务端回调未执行，仍可完成保存；EnsureSaved 保证只保存一次。
	s.EnsureSaved(saveServerQRCredentials)
	writeJSON(w, 200, s.Public())
}
