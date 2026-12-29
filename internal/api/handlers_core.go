package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"panshelve/internal/auth"
	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/medialib"
	"panshelve/internal/metadata"
	"panshelve/internal/models"
	"panshelve/internal/strm"
)

func handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if ok, wait := loginAllowed(ip); !ok {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error": fmt.Sprintf("登录尝试过于频繁，请 %d 秒后再试", wait),
		})
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	token, user, err := auth.Login(req.Username, req.Password)
	if err != nil {
		if err.Error() == "用户名或密码错误" {
			recordLoginFailure(ip)
		}
		writeJSON(w, 401, map[string]any{"error": err.Error()})
		return
	}
	recordLoginSuccess(ip)
	setAuthCookie(w, r, token)
	clearLegacyAuthCookie(w, r)
	// 令牌仅写入 HttpOnly Cookie，不返回给前端脚本，降低 XSS 窃取风险。
	writeJSON(w, 200, map[string]any{"user": user})
}

func isSecureRequest(r *http.Request) bool {
	return r.TLS != nil || (config.C.TrustProxyHeaders && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"))
}

func setAuthCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: "panshelve_token", Value: token, Path: "/", HttpOnly: true, Secure: isSecureRequest(r),
		SameSite: http.SameSiteLaxMode, MaxAge: 7 * 24 * 3600,
	})
}

func handleLogout(w http.ResponseWriter, r *http.Request) {
	auth.RevokeFromRequest(r)
	http.SetCookie(w, &http.Cookie{
		Name: "panshelve_token", Value: "", Path: "/", HttpOnly: true, Secure: isSecureRequest(r),
		SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
	clearLegacyAuthCookie(w, r)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// clearLegacyAuthCookie 清除改名前的 cmh_token，避免旧 Cookie 滞留浏览器。
func clearLegacyAuthCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: "cmh_token", Value: "", Path: "/", HttpOnly: true, Secure: isSecureRequest(r),
		SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
}

func handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OldPassword string `json:"oldPassword"`
		NewPassword string `json:"newPassword"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	claims := auth.Claims(r)
	if err := auth.ChangePassword(claims.UID, req.OldPassword, req.NewPassword); err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	// token_version 已自增，旧令牌立即失效；同步签发新令牌避免用户被强制登出。
	token, err := core.SignJWTWithPolicy(claims.UID, claims.Username, claims.Role, claims.Ver+1, false)
	if err == nil {
		setAuthCookie(w, r, token)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, db.GetSettings())
}

// handleNamingPresets 返回标准化命名模板预设与变量说明，供设置页一键套用。
func handleNamingPresets(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"default": db.DefaultNaming(),
		"presets": db.NamingPresets(),
		"variables": []string{
			"{title}", "{originalTitle}", "{year}", "{tmdbId}",
			"{resolution}", "{source}", "{codec}", "{audio}", "{hdr}",
			"{season:02d}", "{episode:02d}", "{episodeTitle}",
		},
	})
}

// handleNamingPreview 按给定模板与示例元数据渲染实际目录结构与文件名，便于保存前确认效果。
func handleNamingPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MediaType string                 `json:"mediaType"`
		Template  string                 `json:"template"`
		Input     metadata.OrganizeInput `json:"input"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	mt := models.MediaType(req.MediaType)
	if mt == "" {
		mt = models.Movie
	}
	in := req.Input
	in.MediaType = mt
	if in.Title == "" {
		switch mt {
		case models.Movie:
			in.Title, in.Year, in.TmdbID = "沙丘2", 2024, 693134
			in.Tags = models.MediaTags{Resolution: "2160p", Source: "BluRay", Codec: "H.265", Audio: "DTS-HD MA"}
		case models.TV:
			in.Title, in.Year, in.TmdbID, in.Season, in.Episode = "怪奇物语", 2016, 66732, 1, 3
			in.Tags = models.MediaTags{Resolution: "2160p", Source: "WEB-DL"}
		}
	}
	if in.Extension == "" {
		in.Extension = ".mkv"
	}
	dirs, fileName := metadata.RenderNamingTemplate(mt, req.Template, in)
	rel := strings.Join(append(dirs, fileName), "/")
	paths := db.GetSettings().Paths.Normalize()
	root := strings.Trim(paths.MovieRoot, "/")
	if mt == models.TV {
		root = strings.Trim(paths.TVRoot, "/")
	}
	writeJSON(w, 200, map[string]any{
		"dirs":     dirs,
		"fileName": fileName,
		"path":     rel,
		"fullPath": root + "/" + rel,
	})
}

func handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	// 以当前配置为基线做合并更新：缺少字段时保留原值，避免部分 PUT 把其余配置清零。
	s := db.GetSettings()
	if err := readJSON(r, &s); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	if err := db.SaveSettings(s); err != nil {
		errResponse(w, err)
		return
	}
	core.LogInfo("Settings", "系统配置已更新")
	core.Bus.Publish("settings", s)
	writeJSON(w, 200, db.GetSettings())
}

// handleProxyTest 测试代理能否访问 Telegram 公开频道页，便于排查频道抓取失败。
// 可传入未保存的表单代理地址做临时试连，绝不修改已保存配置。
func handleProxyTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL     string `json:"url"`
		Enabled *bool  `json:"enabled"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	proxyOverride := ""
	if req.Enabled == nil || *req.Enabled {
		if u := strings.TrimSpace(req.URL); u != "" {
			if err := core.ValidateProxyURL(u); err != nil {
				writeJSON(w, 400, map[string]any{"error": err.Error()})
				return
			}
			proxyOverride = u
		}
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	var res core.Resp
	var err error
	if proxyOverride != "" {
		res, err = core.DoRequestViaProxy(ctx, proxyOverride, "GET", "https://t.me/s/telegram", map[string]string{
			"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
		}, nil, 8*time.Second)
	} else {
		res, err = core.DoRequestCtxProxied(ctx, "GET", "https://t.me/s/telegram", map[string]string{
			"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
		}, nil, 8*time.Second)
	}
	elapsed := time.Since(start)
	if err != nil {
		writeJSON(w, 200, map[string]any{
			"ok":      false,
			"message": core.FriendlyNetError(err),
			"elapsed": elapsed.Milliseconds(),
		})
		return
	}
	if res.Status >= 400 {
		writeJSON(w, 200, map[string]any{
			"ok":      false,
			"message": fmt.Sprintf("Telegram 返回 HTTP %d，请检查代理或网络", res.Status),
			"elapsed": elapsed.Milliseconds(),
		})
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":      true,
		"message": fmt.Sprintf("连接正常（HTTP %d，耗时 %d ms），可访问 Telegram 频道", res.Status, elapsed.Milliseconds()),
		"elapsed": elapsed.Milliseconds(),
	})
}

func handleListDrives(w http.ResponseWriter, r *http.Request) {
	accounts, err := drives.ListAccounts(false)
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, accounts)
}

func handleCreateDrive(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name         string             `json:"name"`
		Type         drives.DriveType   `json:"type"`
		Cookie       string             `json:"cookie"`
		AccessToken  string             `json:"accessToken"`
		RefreshToken string             `json:"refreshToken"`
		Bdstoken     string             `json:"bdstoken"`
		DriveID      string             `json:"driveId"`
		Credentials  drives.Credentials `json:"credentials"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	creds := req.Credentials
	if creds == nil {
		creds = drives.Credentials{}
	}
	for k, v := range map[string]string{
		"cookie": req.Cookie, "accessToken": req.AccessToken, "refreshToken": req.RefreshToken,
		"bdstoken": req.Bdstoken, "driveId": req.DriveID,
	} {
		if v != "" && creds[k] == "" {
			creds[k] = v
		}
	}
	if creds["cookie"] != "" {
		creds["cookie"] = core.NormalizeCookieInput(creds["cookie"])
	}
	if creds["cookie"] == "" && creds["accessToken"] == "" && creds["refreshToken"] == "" {
		writeJSON(w, 400, map[string]any{"error": "请提供 Cookie 或 Token"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = drives.Label(req.Type) + "账号"
	}
	acc, err := drives.CreateAccount(name, req.Type, creds, nil)
	if err != nil {
		errResponse(w, err)
		return
	}
	check, _ := drives.CheckAccount(acc.ID)
	acc, _ = drives.GetAccount(acc.ID, false)
	writeJSON(w, 201, map[string]any{"account": acc, "check": check})
}

func handleCheckDrive(w http.ResponseWriter, r *http.Request) {
	result, err := drives.CheckAccount(pathID(r))
	if err != nil {
		errResponse(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func handleUpdateDriveCredentials(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Cookie       string             `json:"cookie"`
		AccessToken  string             `json:"accessToken"`
		RefreshToken string             `json:"refreshToken"`
		Bdstoken     string             `json:"bdstoken"`
		Credentials  drives.Credentials `json:"credentials"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "请求格式错误"})
		return
	}
	creds := req.Credentials
	if creds == nil {
		creds = drives.Credentials{}
	}
	for k, v := range map[string]string{
		"cookie": req.Cookie, "accessToken": req.AccessToken,
		"refreshToken": req.RefreshToken, "bdstoken": req.Bdstoken,
	} {
		if v != "" && creds[k] == "" {
			creds[k] = v
		}
	}
	if creds["cookie"] != "" {
		creds["cookie"] = core.NormalizeCookieInput(creds["cookie"])
	}
	current, err := drives.GetAccount(pathID(r), false)
	if err != nil {
		errResponse(w, err)
		return
	}
	if err := drives.ValidateCredentials(current.Type, creds); err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	acc, err := drives.UpdateCredentials(current.ID, creds, nil)
	if err != nil {
		errResponse(w, err)
		return
	}
	strm.ClearLinkCache(acc.ID)
	check, _ := drives.CheckAccount(acc.ID)
	acc, _ = drives.GetAccount(acc.ID, false)
	writeJSON(w, 200, map[string]any{"account": acc, "check": check})
}

func handleDeleteDrive(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	strm.ClearLinkCache(id)
	if err := drives.DeleteAccount(id); err != nil {
		errResponse(w, err)
		return
	}
	_ = medialib.DeleteAccount(id)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// upsertCredentials 供扫码/浏览器授权回调复用：存在同名或同类型账号时更新凭据，否则新建。
func upsertCredentials(name string, t drives.DriveType, creds drives.Credentials) (drives.Account, error) {
	if err := drives.ValidateCredentials(t, creds); err != nil {
		return drives.Account{}, err
	}
	accounts, err := drives.ListAccounts(true)
	if err != nil {
		return drives.Account{}, err
	}
	for _, a := range accounts {
		if a.Name == name || a.Type == t {
			return drives.UpdateCredentials(a.ID, creds, nil)
		}
	}
	return drives.CreateAccount(name, t, creds, nil)
}
