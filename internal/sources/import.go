package sources

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"panshelve/internal/core"
)

// ChannelImportItem 对应导入的 JSON 频道条目，例如 {"name": "115网盘资源分享频道", "id": "Lsp115"}
type ChannelImportItem struct {
	Name    string `json:"name"`
	ID      string `json:"id"`
	URL     string `json:"url"`
	Title   string `json:"title"`
	Channel string `json:"channel"`
	Enabled *bool  `json:"enabled"`
}

type ImportResult struct {
	Total    int       `json:"total"`
	Imported int       `json:"imported"`
	Skipped  int       `json:"skipped"`
	Errors   []string  `json:"errors"`
	Channels []Channel `json:"channels"`
}

// ParseChannelImportJSON 解析频道 JSON 文本，支持数组或 {"channels": [...]} 包装格式。
func ParseChannelImportJSON(content string) ([]ChannelImportItem, error) {
	clean := strings.TrimSpace(strings.TrimPrefix(content, "\ufeff"))
	if clean == "" {
		return nil, errors.New("JSON 内容为空")
	}
	clean = stripJSONComments(clean)
	if strings.HasPrefix(clean, "{") {
		var wrapper struct {
			Channels json.RawMessage `json:"channels"`
			Items    json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal([]byte(clean), &wrapper); err != nil {
			return nil, fmt.Errorf("JSON 格式错误：%w", err)
		}
		if len(wrapper.Channels) > 0 {
			clean = string(wrapper.Channels)
		} else if len(wrapper.Items) > 0 {
			clean = string(wrapper.Items)
		} else {
			return nil, errors.New("JSON 对象中未找到 channels 数组")
		}
	}
	if !strings.HasPrefix(clean, "[") {
		return nil, errors.New("频道 JSON 需为数组，例如 [{\"name\":\"115网盘资源分享频道\",\"id\":\"Lsp115\"}]")
	}
	var items []ChannelImportItem
	if err := json.Unmarshal([]byte(clean), &items); err != nil {
		return nil, fmt.Errorf("JSON 格式错误：%w", err)
	}
	if len(items) == 0 {
		return nil, errors.New("频道列表为空")
	}
	return items, nil
}

// ImportChannels 批量导入 Telegram 频道，按规范化 URL 自动去重，单条错误不影响其他条目。
func ImportChannels(content string) (ImportResult, error) {
	items, err := ParseChannelImportJSON(content)
	if err != nil {
		return ImportResult{}, err
	}
	existing, err := ListChannels()
	if err != nil {
		return ImportResult{}, err
	}
	seen := map[string]bool{}
	for _, c := range existing {
		seen[strings.ToLower(strings.TrimSpace(c.URL))] = true
	}

	res := ImportResult{Total: len(items), Errors: []string{}, Channels: []Channel{}}
	for i, item := range items {
		no := i + 1
		name := firstNonEmpty(item.Name, item.Title, item.Channel)
		raw := firstNonEmpty(item.ID, item.URL)
		if raw == "" {
			res.Errors = append(res.Errors, fmt.Sprintf("第 %d 条缺少 id 或 url", no))
			continue
		}
		if name == "" {
			name = raw
		}
		u := NormalizeTelegramURL(raw)
		if u == "" {
			res.Errors = append(res.Errors, fmt.Sprintf("第 %d 条地址不是有效的 t.me 频道链接", no))
			continue
		}
		key := strings.ToLower(u)
		if seen[key] {
			res.Skipped++
			continue
		}
		ch, err := CreateChannel(strings.TrimSpace(name), u)
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("第 %d 条导入失败：%s", no, err.Error()))
			continue
		}
		if item.Enabled != nil && !*item.Enabled {
			if _, err := UpdateChannel(ch.ID, map[string]any{"enabled": false}); err == nil {
				ch, _ = GetChannel(ch.ID)
			}
		}
		seen[key] = true
		res.Imported++
		res.Channels = append(res.Channels, ch)
	}
	core.LogInfo("Sources", fmt.Sprintf("JSON 频道导入完成：共 %d 条，新增 %d 条，跳过 %d 条", res.Total, res.Imported, res.Skipped))
	core.Bus.Publish("resource", map[string]any{"action": "channels_imported", "imported": res.Imported, "skipped": res.Skipped})
	return res, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// stripJSONComments 容忍用户粘贴的 // 与 /* */ 注释以及末尾多余的逗号。
func stripJSONComments(s string) string {
	var out bytes.Buffer
	inStr := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			out.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(s) {
			if s[i+1] == '/' {
				for i < len(s) && s[i] != '\n' {
					i++
				}
				if i < len(s) {
					out.WriteByte(s[i])
				}
				continue
			}
			if s[i+1] == '*' {
				i += 2
				for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
					i++
				}
				i++
				continue
			}
		}
		out.WriteByte(c)
	}
	cleaned := out.String()
	// 仅移除数组/对象结尾处的尾逗号，避免破坏字符串内容
	var trimmed bytes.Buffer
	inStr = false
	escaped = false
	for i := 0; i < len(cleaned); i++ {
		c := cleaned[i]
		if inStr {
			trimmed.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			trimmed.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(cleaned) && (cleaned[j] == ' ' || cleaned[j] == '\t' || cleaned[j] == '\r' || cleaned[j] == '\n') {
				j++
			}
			if j < len(cleaned) && (cleaned[j] == ']' || cleaned[j] == '}') {
				continue
			}
		}
		trimmed.WriteByte(c)
	}
	return trimmed.String()
}
