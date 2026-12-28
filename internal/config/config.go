package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	Port               int
	Host               string
	DataDir            string
	WebDistDir         string
	PublicBaseURL      string
	TrustProxyHeaders  bool // 仅反向代理可信时开启，才读取 X-Forwarded-Host / X-Forwarded-Proto / X-Forwarded-For
	CORSOrigins        []string
	JWTSecret          string
	InitAdminUser      string
	InitAdminPass      string
	GeneratedAdminPass bool   // 初始管理员密码由系统随机生成，需强制首次登录修改
	AdminPassHint      string // 随机初始密码的存放路径，仅用于日志提示，绝不输出密码本身
	ProxyURL           string
	CDPURL             string
}

var C Config

// placeholderSecrets 为历史示例/文档中曾出现的固定占位符，一律不得作为正式密钥使用。
var placeholderSecrets = map[string]bool{
	"please-change-this-secret-32chars": true,
	"change-this-secret":                true,
	"changeme":                          true,
	"your-secret-key":                   true,
	"jwt-secret":                        true,
	"admin123":                          true,
	"default-admin-password":            true,
}

func Load() {
	C.Port, _ = strconv.Atoi(env("PORT", "8099"))
	C.Host = env("HOST", "0.0.0.0")
	C.DataDir = abs(env("DATA_DIR", "./data"))
	C.WebDistDir = abs(env("WEB_DIST_DIR", "./web/dist"))
	C.PublicBaseURL = strings.TrimRight(env("PUBLIC_BASE_URL", ""), "/")
	C.TrustProxyHeaders = strings.EqualFold(env("TRUST_PROXY_HEADERS", ""), "1") ||
		strings.EqualFold(env("TRUST_PROXY_HEADERS", ""), "true")
	C.CORSOrigins = nil
	for _, o := range strings.Split(env("CORS_ORIGINS", ""), ",") {
		if o = strings.TrimSpace(o); o != "" {
			C.CORSOrigins = append(C.CORSOrigins, strings.TrimRight(o, "/"))
		}
	}
	C.ProxyURL = env("PROXY_URL", "")
	rawCDP := env("CDP_URL", "")
	C.CDPURL = allowedCDPURL(rawCDP)
	if rawCDP != "" && C.CDPURL == "" {
		fmt.Fprintln(os.Stderr, "CDP_URL 仅允许本机可信地址（127.0.0.1 / localhost / ::1），已忽略非本机配置")
	}
	C.InitAdminUser = env("INIT_ADMIN_USER", "admin")
	C.JWTSecret = loadSecret()
	C.InitAdminPass, C.GeneratedAdminPass, C.AdminPassHint = loadAdminPassword()
}

// Validate 在启动阶段拒绝显式配置的弱密钥/占位符，避免固定凭据导致整套部署被接管。
func Validate() error {
	if raw := strings.TrimSpace(os.Getenv("JWT_SECRET")); raw != "" {
		if len(raw) < 32 || isPlaceholder(raw) {
			return errors.New("JWT_SECRET 不能是占位符或少于 32 字符：请生成随机长密钥，或留空由系统自动生成并持久化到 DATA_DIR/.jwt_secret")
		}
	}
	if raw := strings.TrimSpace(os.Getenv("INIT_ADMIN_PASSWORD")); raw != "" {
		if len(raw) < 8 || isPlaceholder(raw) {
			return errors.New("INIT_ADMIN_PASSWORD 不能是示例密码或少于 8 字符：请设置强密码，或留空由系统生成随机初始密码")
		}
	}
	return nil
}

func isPlaceholder(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	if placeholderSecrets[lower] {
		return true
	}
	return strings.Contains(lower, "please-change") || strings.Contains(lower, "change-this") || strings.Contains(lower, "changeme")
}

func loadSecret() string {
	if s := strings.TrimSpace(os.Getenv("JWT_SECRET")); len(s) >= 32 && !isPlaceholder(s) {
		return s
	}
	_ = os.MkdirAll(C.DataDir, 0o755)
	path := filepath.Join(C.DataDir, ".jwt_secret")
	if b, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(b))) >= 32 {
		return strings.TrimSpace(string(b))
	}
	secret := randomHex(48)
	if err := os.WriteFile(path, []byte(secret), 0o600); err != nil {
		// 无法持久化密钥时绝不能退回固定密钥，直接阻止启动。
		panic(fmt.Sprintf("无法持久化 JWT 密钥到 %s: %v", path, err))
	}
	return secret
}

// loadAdminPassword 未显式配置 INIT_ADMIN_PASSWORD 时生成随机初始密码并落盘（0600），
// 重启后复用同一文件，避免每次重启密码变化。
func loadAdminPassword() (string, bool, string) {
	if s := strings.TrimSpace(os.Getenv("INIT_ADMIN_PASSWORD")); s != "" && len(s) >= 8 && !isPlaceholder(s) {
		return s, false, ""
	}
	_ = os.MkdirAll(C.DataDir, 0o755)
	path := filepath.Join(C.DataDir, ".init_admin_password")
	if b, err := os.ReadFile(path); err == nil {
		if s := strings.TrimSpace(string(b)); len(s) >= 12 {
			return s, true, path
		}
	}
	pass := randomReadablePassword(18)
	if err := os.WriteFile(path, []byte(pass+"\n"), 0o600); err != nil {
		panic(fmt.Sprintf("无法持久化初始管理员密码到 %s: %v", path, err))
	}
	return pass, true, path
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Sprintf("生成随机数失败: %v", err))
	}
	return hex.EncodeToString(buf)
}

// randomReadablePassword 生成无歧义字符的随机初始密码，仅用于首登后强制修改。
func randomReadablePassword(n int) string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789!@#$%^&*"
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Sprintf("生成随机数失败: %v", err))
	}
	out := make([]byte, n)
	for i, b := range buf {
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(out)
}

// allowedCDPURL 仅放行本机回环地址的浏览器调试端口，防止远程 CDP 读取浏览器 HttpOnly Cookie。
func allowedCDPURL(raw string) string {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	switch u.Scheme {
	case "http", "https", "ws", "wss":
	default:
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return ""
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return ""
		}
	}
	return raw
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func abs(p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	wd, _ := os.Getwd()
	return filepath.Clean(filepath.Join(wd, p))
}
