package drives

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"panshelve/internal/core"
)

// 分享链接只由 RFC 3986 ASCII 字符组成；遇到中文/emoji/全角标点或下一条 http(s) 链接即截断。
var (
	reURLTail    = regexp.MustCompile(`^[A-Za-z0-9\-._~:/?#\[\]@!$&'()*+,;=%]+`)
	reNextScheme = regexp.MustCompile(`https?://`)
)

// IsolateLinks 将可能粘连了多条链接或中文标签的原始文本拆成单条纯净 URL。
func IsolateLinks(raw string) []string {
	locs := reNextScheme.FindAllStringIndex(raw, -1)
	out := make([]string, 0, len(locs))
	for i, loc := range locs {
		end := len(raw)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		seg := raw[loc[0]:end]
		prefixLen := len("https://")
		if strings.HasPrefix(seg, "http://") {
			prefixLen = len("http://")
		}
		tail := reURLTail.FindString(seg[prefixLen:])
		out = append(out, seg[:prefixLen+len(tail)])
	}
	return out
}

// parseShareURL 在每条独立链接上匹配网盘正则，避免跨链接把下一条的 scheme 吃进分享码。
func parseShareURL(raw string, re *regexp.Regexp) (string, string, bool) {
	for _, seg := range IsolateLinks(raw) {
		if loc := re.FindStringSubmatchIndex(seg); loc != nil && loc[2] >= 0 {
			return seg, seg[loc[2]:loc[3]], true
		}
	}
	return "", "", false
}

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func asArr(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return nil
}

func asStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return fmt.Sprintf("%.0f", x)
	case json.Number:
		return x.String()
	default:
		return ""
	}
}

func asInt64(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case string:
		var n int64
		_, _ = fmt.Sscanf(x, "%d", &n)
		return n
	default:
		return 0
	}
}

func asBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x == "1" || strings.EqualFold(x, "true")
	default:
		return false
	}
}

func decodeResp(res core.Resp) (map[string]any, error) {
	var m map[string]any
	if err := json.Unmarshal(res.RawBody, &m); err != nil {
		return nil, fmt.Errorf("接口返回非 JSON: %s", res.Text()[:min(200, len(res.Text()))])
	}
	return m, nil
}

func errOf(m map[string]any, d DriveType) error {
	if m["state"] == false || asInt64(m["errno"]) != 0 || asInt64(m["status"]) == 403 {
		msg := asStr(m["message"])
		if msg == "" {
			msg = asStr(m["errmsg"])
		}
		if msg == "" {
			msg = asStr(m["msg"])
		}
		if msg == "" {
			msg = "网盘接口返回错误"
		}
		return &DriveError{Msg: msg, Drive: d}
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func parseNum(s string, dst *int64) (int, error) {
	return fmt.Sscanf(s, "%d", dst)
}

func dbJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func lastPathSeg(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[i+1:]
		}
	}
	return p
}

func stringsReplace(s, old, new string) string {
	return strings.ReplaceAll(s, old, new)
}
