package sources

import (
	"crypto/sha1"
	"encoding/hex"
	"regexp"
	"strings"

	"panshelve/internal/drives"
)

var passcodeRegex = regexp.MustCompile(`(?:提取码|密码|pwd|passcode|code)\s*[:：]?\s*([A-Za-z0-9]{4,8})`)

type ExtractedLink struct {
	URL       string
	Drive     drives.DriveType
	ShareCode string
	Passcode  string
}

func ExtractCloudLinks(text string) []ExtractedLink {
	seen := map[string]bool{}
	out := []ExtractedLink{}
	for _, url := range drives.IsolateLinks(text) {
		url = strings.TrimRight(url, ".,;!?")
		if seen[url] {
			continue
		}
		for _, adapter := range drives.AllAdapters() {
			if p := adapter.ParseShareUrl(url); p != nil {
				seen[url] = true
				passcode := p.Passcode
				if passcode == "" {
					pos := strings.Index(text, url)
					if pos >= 0 {
						start := pos + len(url)
						if start < len(text) {
							end := min(start+40, len(text))
							ctx := text[start:end]
							if nl := strings.IndexAny(ctx, "\r\n"); nl >= 0 {
								ctx = ctx[:nl]
							}
							if idx := strings.Index(ctx, "http://"); idx >= 0 {
								ctx = ctx[:idx]
							}
							if idx := strings.Index(ctx, "https://"); idx >= 0 {
								ctx = ctx[:idx]
							}
							passcode = ExtractPasscode(ctx)
						}
					}
				}
				out = append(out, ExtractedLink{
					URL: p.URL, Drive: p.Drive, ShareCode: p.ShareCode, Passcode: passcode,
				})
				break
			}
		}
	}
	return out
}

func ExtractPasscode(text string) string {
	if m := passcodeRegex.FindStringSubmatch(text); len(m) >= 2 {
		return m[1]
	}
	return ""
}

func FingerprintOf(drive drives.DriveType, shareCode, title string) string {
	sum := sha1.Sum([]byte(string(drive) + ":" + shareCode + ":" + strings.ToLower(strings.TrimSpace(title))))
	return hex.EncodeToString(sum[:])
}
