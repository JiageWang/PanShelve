package config

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	Port              int
	Host              string
	DataDir           string
	WebDistDir        string
	PublicBaseURL     string
	TrustProxyHeaders bool // 仅反向代理可信时开启，才读取 X-Forwarded-Host / X-Forwarded-Proto / X-Forwarded-For
	CORSOrigins       []string
	JWTSecret         string
	ProxyURL          string
	InitAdminUser     string
	InitAdminPass     string
	CDPURL            string
}

var C Config

func Load() {
	C.Port, _ = strconv.Atoi(env("PORT", "8099"))
	C.Host = env("HOST", "0.0.0.0")
	C.DataDir = abs(env("DATA_DIR", "./data"))
	C.WebDistDir = abs(env("WEB_DIST_DIR", "./web/dist"))
	C.PublicBaseURL = strings.TrimRight(env("PUBLIC_BASE_URL", ""), "/")
	C.TrustProxyHeaders = strings.EqualFold(env("TRUST_PROXY_HEADERS", ""), "1") ||
		strings.EqualFold(env("TRUST_PROXY_HEADERS", ""), "true")
	for _, o := range strings.Split(env("CORS_ORIGINS", ""), ",") {
		if o = strings.TrimSpace(o); o != "" {
			C.CORSOrigins = append(C.CORSOrigins, strings.TrimRight(o, "/"))
		}
	}
	C.ProxyURL = env("PROXY_URL", "")
	C.CDPURL = env("CDP_URL", "")
	C.InitAdminUser = env("INIT_ADMIN_USER", "admin")
	C.InitAdminPass = env("INIT_ADMIN_PASSWORD", "admin123")
	C.JWTSecret = loadSecret()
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

func loadSecret() string {
	if s := strings.TrimSpace(os.Getenv("JWT_SECRET")); len(s) >= 16 {
		return s
	}
	_ = os.MkdirAll(C.DataDir, 0o755)
	path := filepath.Join(C.DataDir, ".jwt_secret")
	if b, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(b))) >= 16 {
		return strings.TrimSpace(string(b))
	}
	buf := make([]byte, 48)
	_, _ = rand.Read(buf)
	secret := hex.EncodeToString(buf)
	_ = os.WriteFile(path, []byte(secret), 0o600)
	return secret
}
