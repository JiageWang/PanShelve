package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
)

type User struct {
	ID                 int64  `json:"id"`
	Username           string `json:"username"`
	Role               string `json:"role"`
	MustChangePassword bool   `json:"mustChangePassword,omitempty"`
}

type ctxKey struct{}

// token_version 缓存：修改密码后版本自增并失效缓存，旧 JWT 立即吊销，
// 常驻请求无需每回查库校验。
var (
	versionMu sync.RWMutex
	versions  = map[int64]int{}
)

func getTokenVersion(userID int64) (int, error) {
	versionMu.RLock()
	v, ok := versions[userID]
	versionMu.RUnlock()
	if ok {
		return v, nil
	}
	var dbVer int
	if err := db.DB.QueryRow("SELECT token_version FROM users WHERE id = ?", userID).Scan(&dbVer); err != nil {
		return 0, err
	}
	versionMu.Lock()
	versions[userID] = dbVer
	versionMu.Unlock()
	return dbVer, nil
}

func setTokenVersion(userID int64, v int) {
	versionMu.Lock()
	versions[userID] = v
	versionMu.Unlock()
}

func invalidateTokenVersion(userID int64) {
	versionMu.Lock()
	delete(versions, userID)
	versionMu.Unlock()
}

func InitAdmin() error {
	var n int
	if err := db.DB.QueryRow("SELECT COUNT(*) FROM users").Scan(&n); err != nil || n > 0 {
		return err
	}
	hash, err := core.HashPassword(config.C.InitAdminPass)
	if err != nil {
		return err
	}
	mustChange := 0
	if config.C.GeneratedAdminPass {
		mustChange = 1
	}
	_, err = db.DB.Exec("INSERT INTO users (username, password_hash, role, must_change_password) VALUES (?, ?, 'admin', ?)",
		config.C.InitAdminUser, hash, mustChange)
	if err != nil {
		return err
	}
	if config.C.GeneratedAdminPass {
		// 只提示密码文件路径，绝不把初始密码写入日志。
		slog.Warn("已生成随机初始管理员密码，请登录后立即修改", "username", config.C.InitAdminUser, "passwordFile", config.C.AdminPassHint)
	}
	return nil
}

func Login(username, password string) (string, User, error) {
	var u User
	var hash string
	var ver int
	var mustChange int
	err := db.DB.QueryRow("SELECT id, username, role, password_hash, token_version, must_change_password FROM users WHERE username = ?", username).
		Scan(&u.ID, &u.Username, &u.Role, &hash, &ver, &mustChange)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", u, errors.New("用户名或密码错误")
		}
		return "", u, err
	}
	if !core.VerifyPassword(password, hash) {
		return "", u, errors.New("用户名或密码错误")
	}
	setTokenVersion(u.ID, ver)
	u.MustChangePassword = mustChange != 0
	token, err := core.SignJWTWithPolicy(u.ID, u.Username, u.Role, ver, u.MustChangePassword)
	return token, u, err
}

func ChangePassword(userID int64, oldPass, newPass string) error {
	if len(newPass) < 6 {
		return errors.New("新密码至少 6 位")
	}
	var hash string
	if err := db.DB.QueryRow("SELECT password_hash FROM users WHERE id = ?", userID).Scan(&hash); err != nil {
		return err
	}
	if !core.VerifyPassword(oldPass, hash) {
		return errors.New("原密码不正确")
	}
	newHash, err := core.HashPassword(newPass)
	if err != nil {
		return err
	}
	var ver int
	err = db.DB.QueryRow("UPDATE users SET password_hash = ?, must_change_password = 0, token_version = token_version + 1 WHERE id = ? RETURNING token_version", newHash, userID).
		Scan(&ver)
	if err != nil {
		// 旧版 SQLite 不支持 RETURNING 时退化为查询
		if _, e := db.DB.Exec("UPDATE users SET password_hash = ?, must_change_password = 0, token_version = token_version + 1 WHERE id = ?", newHash, userID); e != nil {
			return e
		}
		if e := db.DB.QueryRow("SELECT token_version FROM users WHERE id = ?", userID).Scan(&ver); e != nil {
			return e
		}
	}
	invalidateTokenVersion(userID)
	setTokenVersion(userID, ver)
	return nil
}

// RevokeFromRequest 登出时自增 token_version，使已签发的 JWT 立即失效，
// 而不只是清除浏览器 Cookie（避免令牌被复制后继续使用）。
func RevokeFromRequest(r *http.Request) {
	token := tokenFromRequest(r)
	if token == "" {
		return
	}
	claims, err := core.VerifyJWT(token)
	if err != nil {
		return
	}
	if _, err := db.DB.Exec("UPDATE users SET token_version = token_version + 1 WHERE id = ?", claims.UID); err != nil {
		return
	}
	invalidateTokenVersion(claims.UID)
}

func tokenFromRequest(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	for _, c := range r.Cookies() {
		// 兼容改名前的旧登录 Cookie，平滑过渡；登录/登出时会将其清除。
		if c.Name == "panshelve_token" || c.Name == "cmh_token" {
			return c.Value
		}
	}
	return ""
}

// Authenticate 校验请求中的登录态（Bearer 或 HttpOnly Cookie），返回当前用户声明。
func Authenticate(r *http.Request) (*core.JWTClaims, bool) {
	token := tokenFromRequest(r)
	if token == "" {
		return nil, false
	}
	claims, err := core.VerifyJWT(token)
	if err != nil {
		return nil, false
	}
	if ver, verr := getTokenVersion(claims.UID); verr != nil || claims.Ver != ver {
		return nil, false
	}
	return claims, true
}

func Middleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims, ok := Authenticate(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "未登录或登录已过期"})
			return
		}
		if claims.MustChange && r.URL.Path != "/api/auth/password" {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "首次登录必须修改管理员密码", "mustChangePassword": true})
			return
		}
		ctx := context.WithValue(r.Context(), ctxKey{}, claims)
		next(w, r.WithContext(ctx))
	}
}

func Claims(r *http.Request) *core.JWTClaims {
	c, _ := r.Context().Value(ctxKey{}).(*core.JWTClaims)
	return c
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
