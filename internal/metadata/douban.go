package metadata

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"panshelve/internal/core"
)

// DoubanMedia 是通过豆瓣公开联想接口获取的免密钥元数据（标题、年份、海报、原名）。
type DoubanMedia struct {
	Title        string
	OriginalName string
	Year         int
	PosterURL    string
	Rating       float64
	SubjectURL   string
}

// SearchDouban 在 TMDB 未配置 API Key 时作为免密钥降级搜刮源。
// 仅返回标题/年份/海报等公开联想字段，不抓取详情页，避免触发反爬。
func SearchDouban(title string, year int) *DoubanMedia {
	q := strings.TrimSpace(title)
	if q == "" {
		return nil
	}
	target := "https://movie.douban.com/j/subject_suggest?q=" + url.QueryEscape(q)
	res, err := core.DoRequestProxied("GET", target, map[string]string{
		"Referer": "https://movie.douban.com/",
		"Accept":  "application/json, text/plain, */*",
	}, nil, 12*time.Second)
	if err != nil || res.Status != 200 {
		return nil
	}
	var arr []struct {
		Title    string          `json:"title"`
		SubTitle string          `json:"sub_title"`
		Year     string          `json:"year"`
		Img      string          `json:"img"`
		Episode  string          `json:"episode"`
		URL      string          `json:"url"`
		Rating   json.RawMessage `json:"rating"`
	}
	if json.Unmarshal(res.RawBody, &arr) != nil || len(arr) == 0 {
		return nil
	}
	var best *DoubanMedia
	for i := range arr {
		a := arr[i]
		if a.Title == "" {
			continue
		}
		y, _ := strconv.Atoi(strings.TrimSpace(a.Year))
		m := &DoubanMedia{
			Title: a.Title, OriginalName: a.SubTitle, Year: y,
			PosterURL: strings.ReplaceAll(a.Img, `\/`, "/"), SubjectURL: a.URL,
		}
		if year > 0 && y == year {
			return m
		}
		if best == nil {
			best = m
		}
	}
	return best
}
