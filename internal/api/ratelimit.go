package api

import (
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"panshelve/internal/config"
)

const (
	loginMaxFailures   = 5
	loginLockBase      = 60 * time.Second
	loginMaxLock       = 5 * time.Minute
	loginFailureWindow = 10 * time.Minute
	loginMaxEntries    = 5000
)

type loginAttempt struct {
	failures  int
	lastFail  time.Time
	lockUntil time.Time
}

var (
	loginMu       sync.Mutex
	loginAttempts = map[string]*loginAttempt{}
)

// clientIP 返回客户端 IP；仅 TRUST_PROXY_HEADERS 开启时才采信 X-Forwarded-For。
func clientIP(r *http.Request) string {
	if config.C.TrustProxyHeaders {
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			return strings.TrimSpace(strings.Split(xff, ",")[0])
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func pruneLoginAttempts(now time.Time) {
	if len(loginAttempts) < loginMaxEntries {
		return
	}
	for ip, a := range loginAttempts {
		if now.Sub(a.lastFail) > loginFailureWindow && now.After(a.lockUntil) {
			delete(loginAttempts, ip)
		}
	}
}

// loginAllowed 检查该 IP 是否处于登录失败锁定中，并返回剩余等待秒数。
func loginAllowed(ip string) (bool, int) {
	now := time.Now()
	loginMu.Lock()
	defer loginMu.Unlock()
	pruneLoginAttempts(now)
	a, ok := loginAttempts[ip]
	if !ok {
		return true, 0
	}
	if now.Before(a.lockUntil) {
		return false, int(math.Ceil(a.lockUntil.Sub(now).Seconds()))
	}
	if now.Sub(a.lastFail) > loginFailureWindow {
		delete(loginAttempts, ip)
	}
	return true, 0
}

func recordLoginFailure(ip string) {
	now := time.Now()
	loginMu.Lock()
	defer loginMu.Unlock()
	a := loginAttempts[ip]
	if a == nil {
		a = &loginAttempt{}
		loginAttempts[ip] = a
	}
	if now.Sub(a.lastFail) > loginFailureWindow {
		a.failures = 0
	}
	a.failures++
	a.lastFail = now
	if a.failures >= loginMaxFailures {
		d := loginLockBase << min(a.failures-loginMaxFailures, 3)
		if d > loginMaxLock {
			d = loginMaxLock
		}
		a.lockUntil = now.Add(d)
	}
}

func recordLoginSuccess(ip string) {
	loginMu.Lock()
	delete(loginAttempts, ip)
	loginMu.Unlock()
}
