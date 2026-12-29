package sources

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"panshelve/internal/core"
)

var (
	reTelegramName  = regexp.MustCompile(`t\.me/(?:s/)?([A-Za-z0-9_]+)`)
	reTelegramAlias = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
)

// NormalizeSearchKeyword 将频道帖子里的长标题/描述压缩为适合 Telegram 搜索的短关键词
func NormalizeSearchKeyword(input string) string {
	s := strings.TrimSpace(input)
	if s == "" {
		return ""
	}
	s = urlCleanRegex.ReplaceAllString(s, " ")
	for _, sep := range []string{"\n", "描述：", "描述:", "简介：", "简介:", "剧情：", "剧情:", "◎", "【"} {
		if idx := strings.Index(s, sep); idx > 0 {
			s = s[:idx]
		}
	}
	s = strings.TrimPrefix(s, "名称：")
	s = strings.TrimPrefix(s, "名称:")
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) > 48 {
		runes = runes[:48]
	}
	return strings.TrimSpace(string(runes))
}

type ScrapedMessage struct {
	MessageID   string
	Text        string
	PublishedAt string
}

// NormalizeTelegramURL 将频道名/链接统一为 https://t.me/s/<name>。
// 仅接受 Telegram 官方域名与纯频道名，其它 http(s) 地址一律返回空串，
// 避免用户输入的任意 URL 被服务端带代理抓取（SSRF）。
func NormalizeTelegramURL(input string) string {
	input = strings.TrimSpace(input)
	if input == "" {
		return ""
	}
	if u, err := url.Parse(input); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		host := strings.ToLower(u.Hostname())
		if host != "t.me" && host != "www.t.me" && host != "telegram.me" {
			return ""
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) > 2 {
			return ""
		}
		name := parts[len(parts)-1]
		if !reTelegramAlias.MatchString(name) {
			return ""
		}
		return "https://t.me/s/" + name
	}
	if strings.ContainsAny(input, ":/ \t") {
		return ""
	}
	s := strings.TrimPrefix(input, "@")
	if m := reTelegramName.FindStringSubmatch(s); len(m) >= 2 {
		return "https://t.me/s/" + m[1]
	}
	if !reTelegramAlias.MatchString(s) {
		return ""
	}
	return "https://t.me/s/" + s
}

// scrapeTelegramFn 为包内可替换的抓取入口，便于单元测试模拟慢频道/异常响应。
var scrapeTelegramFn = ScrapeTelegramCtx

func ScrapeTelegram(rawURL, keyword, before string) ([]ScrapedMessage, string, error) {
	return ScrapeTelegramCtx(context.Background(), rawURL, keyword, before, ChannelFetchTimeout)
}

func ScrapeTelegramCtx(ctx context.Context, rawURL, keyword, before string, timeout time.Duration) ([]ScrapedMessage, string, error) {
	normalized := NormalizeTelegramURL(rawURL)
	if normalized == "" {
		return nil, "", fmt.Errorf("仅支持 Telegram 公开频道链接（t.me/频道名）")
	}
	u, err := url.Parse(normalized)
	if err != nil || !strings.EqualFold(u.Hostname(), "t.me") {
		return nil, "", fmt.Errorf("仅支持 Telegram 公开频道链接（t.me/频道名）")
	}
	q := u.Query()
	if kw := NormalizeSearchKeyword(keyword); kw != "" {
		q.Set("q", kw)
	}
	if before != "" {
		q.Set("before", before)
	}
	u.RawQuery = q.Encode()

	headers := map[string]string{"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8"}
	res, err := core.DoRequestCtxProxied(ctx, "GET", u.String(), headers, nil, timeout)
	// Telegram 对突发请求会返回 429/503，退避重试一次（可被整体超时打断）
	if err == nil && (res.Status == 429 || res.Status == 503) {
		timer := time.NewTimer(900 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, "", ctx.Err()
		case <-timer.C:
		}
		res, err = core.DoRequestCtxProxied(ctx, "GET", u.String(), headers, nil, timeout)
	}
	if err != nil {
		return nil, "", err
	}
	if res.Status >= 400 {
		return nil, "", &core.HTTPStatusError{Status: res.Status}
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(res.Text()))
	if err != nil {
		return nil, "", err
	}
	msgs := []ScrapedMessage{}
	doc.Find("[data-post]").Each(func(_ int, s *goquery.Selection) {
		post, ok := s.Attr("data-post")
		if !ok {
			return
		}
		parts := strings.Split(post, "/")
		id := parts[len(parts)-1]
		text := s.Find(".tgme_widget_message_text").Text()
		if strings.TrimSpace(text) == "" {
			return
		}
		date, _ := s.Find("time[datetime]").Attr("datetime")
		msgs = append(msgs, ScrapedMessage{MessageID: id, Text: strings.TrimSpace(text), PublishedAt: date})
	})
	cursor := before
	if len(msgs) > 0 {
		cursor = msgs[len(msgs)-1].MessageID
	}
	return msgs, cursor, nil
}
