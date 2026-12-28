package core

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"panshelve/internal/config"
)

var credKey []byte

// InitCrypto 由 JWTSecret 派生网盘凭据加密密钥。必须在读取 drive_accounts 前调用。
// 更换 JWTSecret 会导致既有加密凭据无法解密，因此 .jwt_secret 需持久化保存。
// 密钥派生域分隔符保持历史值不变，确保品牌改名后已加密的网盘凭据仍可解密。
func InitCrypto() {
	sum := sha256.Sum256([]byte("cmh-credentials-v1:" + config.C.JWTSecret))
	credKey = sum[:]
}

// EncryptCredential 使用 AES-256-GCM 加密网盘 Cookie/Token，输出 "enc:v1:<nonce>:<ciphertext>"。
// 每次加密生成随机 nonce，保证相同明文密文不同。
func EncryptCredential(plain string) (string, error) {
	block, err := aes.NewCipher(credKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nil, nonce, []byte(plain), nil)
	return "enc:v1:" + base64.RawURLEncoding.EncodeToString(nonce) + ":" + base64.RawURLEncoding.EncodeToString(ct), nil
}

// DecryptCredential 解密 enc:v1 凭据；非该前缀的历史明文原样返回以兼容旧库。
func DecryptCredential(payload string) (string, error) {
	if !strings.HasPrefix(payload, "enc:v1:") {
		return payload, nil
	}
	parts := strings.Split(payload, ":")
	if len(parts) != 4 {
		return "", errors.New("invalid credential payload")
	}
	nonce, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", err
	}
	ct, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(credKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, nonce, ct, nil)
	return string(plain), err
}

func HashPassword(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(b), err
}

func VerifyPassword(password, hash string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// JWTClaims 为无状态登录令牌声明。Ver 对应 users.token_version，
// 修改密码后版本自增，中间件据此立即使旧令牌失效。
type JWTClaims struct {
	UID        int64  `json:"uid"`
	Username   string `json:"username"`
	Role       string `json:"role"`
	Ver        int    `json:"ver"`
	MustChange bool   `json:"mustChange,omitempty"`
	Exp        int64  `json:"exp"`
}

// SignJWT 签发有效期 7 天的 HS256 令牌，仅写入 HttpOnly Cookie，不下发前端脚本。
func SignJWT(uid int64, username, role string, ver int) (string, error) {
	return SignJWTWithPolicy(uid, username, role, ver, false)
}

// SignJWTWithPolicy 支持标记「首次登录必须修改密码」，该令牌仅允许访问改密与登出接口。
func SignJWTWithPolicy(uid int64, username, role string, ver int, mustChange bool) (string, error) {
	claims := JWTClaims{UID: uid, Username: username, Role: role, Ver: ver, MustChange: mustChange, Exp: time.Now().Add(7 * 24 * time.Hour).Unix()}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	head := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	body := base64.RawURLEncoding.EncodeToString(payload)
	signingInput := head + "." + body
	mac := hmac.New(sha256.New, []byte(config.C.JWTSecret))
	mac.Write([]byte(signingInput))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sig, nil
}

// VerifyJWT 使用恒定时间比较校验签名并核对过期时间；token_version 由 auth 中间件二次校验。
func VerifyJWT(token string) (*JWTClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("invalid token")
	}
	mac := hmac.New(sha256.New, []byte(config.C.JWTSecret))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	expected := mac.Sum(nil)
	got, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(expected, got) {
		return nil, errors.New("invalid signature")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var claims JWTClaims
	if err = json.Unmarshal(payload, &claims); err != nil {
		return nil, err
	}
	if claims.Exp < time.Now().Unix() {
		return nil, errors.New("token expired")
	}
	return &claims, nil
}

func RandomHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
