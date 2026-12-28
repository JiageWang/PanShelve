package authhelper

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"database/sql"
	_ "modernc.org/sqlite"
	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/drives"
)

type profileInfo struct {
	Browser    string
	UserData   string
	Profile    string
	CookiesDB  string
	LocalState string
	Locked     bool
}

// AutoAcquireFromBrowser 无需书签、插件或用户操作，自动从本机已登录浏览器读取目标网盘凭据。
// 依次尝试：已开启调试端口的浏览器 CDP → 本机浏览器 Profile Cookie 数据库直读。
func AutoAcquireFromBrowser(t drives.DriveType) (drives.Credentials, string, error) {
	var diag []string

	// 1. 自动发现已开启远程调试端口的浏览器（含 CDP_URL 配置）
	for _, base := range discoverCDPURLs() {
		creds, err := ExtractBrowserCookiesViaCDP(t, base)
		if err == nil {
			return creds, "浏览器 CDP（" + base + "）", nil
		}
		diag = append(diag, "CDP "+base+"："+err.Error())
	}

	// 2. 直读本机浏览器 Profile 的 Cookie 数据库
	profiles := findBrowserProfiles()
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].Browser < profiles[j].Browser })
	for _, p := range profiles {
		if p.Locked {
			diag = append(diag, fmt.Sprintf("%s(%s) Cookie 库被浏览器独占锁定", p.Browser, p.Profile))
			continue
		}
		cookies, err := readProfileCookies(p, domainSuffix[t])
		if err != nil {
			diag = append(diag, fmt.Sprintf("%s(%s)：%v", p.Browser, p.Profile, err))
			continue
		}
		if len(cookies) == 0 {
			continue
		}
		creds, err := NormalizeCredentials(t, BrowserPayload{Cookies: cookies})
		if err == nil {
			return creds, fmt.Sprintf("%s(%s) 已登录 Cookie", p.Browser, p.Profile), nil
		}
		diag = append(diag, fmt.Sprintf("%s(%s) 找到 %d 条 Cookie，但未含有效登录态", p.Browser, p.Profile, len(cookies)))
	}
	if len(profiles) == 0 {
		diag = append(diag, "未发现 Chrome / Edge / Brave / QQ 浏览器 Profile")
	}
	msg := "未能从当前浏览器自动获取登录态；" + strings.Join(diag, "；")
	if strings.Contains(msg, "独占锁定") {
		msg += "。关闭对应浏览器后再次点击「自动获取」即可直接读取已登录凭据，或点击下方「打开自动登录窗口」"
	}
	return nil, "", errors.New(msg)
}

func discoverCDPURLs() []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(u string) {
		u = strings.TrimRight(strings.TrimSpace(u), "/")
		if u != "" && isTrustedCDPURL(u) && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	add(config.C.CDPURL)
	// 读取浏览器 Profile 中的 DevToolsActivePort，发现任意端口的调试实例
	for _, root := range browserUserDataDirs() {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			b, err := os.ReadFile(filepath.Join(root, e.Name(), "DevToolsActivePort"))
			if err != nil {
				continue
			}
			lines := strings.Split(strings.TrimSpace(string(b)), "\n")
			if len(lines) > 0 && strings.TrimSpace(lines[0]) != "" {
				add("http://127.0.0.1:" + strings.TrimSpace(lines[0]))
			}
		}
	}
	for port := 9222; port <= 9230; port++ {
		base := fmt.Sprintf("http://127.0.0.1:%d", port)
		res, err := core.DoRequest("GET", base+"/json/version", nil, nil, 600*time.Millisecond)
		if err == nil && res.Status == 200 && strings.Contains(res.Text(), "webSocketDebuggerUrl") {
			add(base)
		}
	}
	return out
}

func findBrowserProfiles() []profileInfo {
	out := []profileInfo{}
	for _, root := range browserUserDataDirs() {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		browser := filepath.Base(filepath.Dir(root))
		if strings.EqualFold(browser, "User Data") {
			browser = filepath.Base(filepath.Dir(filepath.Dir(root)))
		}
		localState := filepath.Join(root, "Local State")
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			name := e.Name()
			if name == "Default" || strings.HasPrefix(name, "Profile ") {
				db := filepath.Join(root, name, "Network", "Cookies")
				if _, err := os.Stat(db); err != nil {
					db = filepath.Join(root, name, "Cookies")
				}
				if _, err := os.Stat(db); err != nil {
					continue
				}
				p := profileInfo{Browser: browser, UserData: root, Profile: name, CookiesDB: db, LocalState: localState}
				p.Locked = isFileLocked(db)
				out = append(out, p)
			}
		}
	}
	return out
}

func isFileLocked(path string) bool {
	f, err := os.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return true
	}
	_ = f.Close()
	return false
}

func readProfileCookies(p profileInfo, suffixes []string) ([]BrowserCookie, error) {
	tmp, err := os.CreateTemp("", "panshelve-cookies-*.db")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpName)
	src, err := os.Open(p.CookiesDB)
	if err != nil {
		return nil, err
	}
	dst, err := os.Create(tmpName)
	if err != nil {
		_ = src.Close()
		return nil, err
	}
	_, err = dst.ReadFrom(src)
	_ = src.Close()
	_ = dst.Close()
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(tmpName)+"?mode=ro")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query("SELECT host_key, name, value, encrypted_value FROM cookies")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	key := cookieMasterKey(p.LocalState)
	out := []BrowserCookie{}
	for rows.Next() {
		var host, name, value string
		var enc []byte
		if err := rows.Scan(&host, &name, &value, &enc); err != nil {
			continue
		}
		hit := false
		for _, s := range suffixes {
			if strings.Contains(host, s) {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		plain := value
		if len(enc) > 0 {
			if d, err := decryptCookieValue(enc, host, key); err == nil {
				plain = d
			}
		}
		if plain != "" {
			out = append(out, BrowserCookie{Name: name, Value: plain, Domain: host})
		}
	}
	return out, nil
}

// ManagedBrowserLogin 使用用户本机安装的浏览器（非内置 Chromium）打开官方登录页，
// 通过独立配置目录 + 调试端口自动轮询登录态，全程无需书签或插件。
func ManagedBrowserLogin(t drives.DriveType, name string, wait time.Duration) (drives.Credentials, string, error) {
	loginURL := AutoLoginURL(t)
	if loginURL == "" {
		return nil, "", errors.New("不支持的网盘类型")
	}
	bin := findInstalledBrowser()
	if bin == "" {
		return nil, "", errors.New("未找到本机 Chrome / Edge 浏览器，无法启动自动登录窗口")
	}
	tmpDir, err := os.MkdirTemp("", "panshelve-browser-*")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(tmpDir)
	copyProfileSeeds(tmpDir)

	port, err := freeLocalPort()
	if err != nil {
		return nil, "", err
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	cmd := exec.Command(bin,
		"--user-data-dir="+tmpDir,
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--no-first-run", "--no-default-browser-check", "--disable-features=Translate",
		loginURL)
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		return nil, "", err
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}()
	core.LogInfo("BrowserAuto", "已启动自动登录窗口："+bin+" ("+loginURL+")")

	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		time.Sleep(2 * time.Second)
		creds, err := ExtractBrowserCookiesViaCDP(t, base)
		if err == nil {
			return creds, "浏览器自动登录窗口", nil
		}
	}
	return nil, "", errors.New("自动登录窗口已关闭，未在规定时间内获取到有效登录态")
}

func findInstalledBrowser() string {
	candidates := []string{}
	if runtime.GOOS == "windows" {
		candidates = append(candidates,
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		)
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			candidates = append(candidates, filepath.Join(local, "Google", "Chrome", "Application", "chrome.exe"))
		}
	} else {
		candidates = append(candidates, "/usr/bin/google-chrome", "/usr/bin/chromium", "/usr/bin/microsoft-edge")
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	for _, n := range []string{"chrome", "google-chrome", "chromium", "msedge"} {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	return ""
}

// copyProfileSeeds 尽量把本机已登录的浏览器配置复制到临时配置目录，使自动登录窗口可能直接沿用登录态。
func copyProfileSeeds(dstUserData string) {
	for _, root := range browserUserDataDirs() {
		_ = copyFileIfReadable(filepath.Join(root, "Local State"), filepath.Join(dstUserData, "Local State"))
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || (e.Name() != "Default" && !strings.HasPrefix(e.Name(), "Profile ")) {
				continue
			}
			srcDB := filepath.Join(root, e.Name(), "Network", "Cookies")
			if _, err := os.Stat(srcDB); err != nil {
				srcDB = filepath.Join(root, e.Name(), "Cookies")
			}
			dstDB := filepath.Join(dstUserData, e.Name(), "Network", "Cookies")
			if err := os.MkdirAll(filepath.Dir(dstDB), 0o755); err != nil {
				continue
			}
			if copyFileIfReadable(srcDB, dstDB) {
				return // 成功复制一份 Cookie 库即可
			}
		}
	}
}

func copyFileIfReadable(src, dst string) bool {
	in, err := os.Open(src)
	if err != nil {
		return false
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return false
	}
	defer out.Close()
	_, err = out.ReadFrom(in)
	return err == nil
}

func freeLocalPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}
