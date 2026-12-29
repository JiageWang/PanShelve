package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// ParseContentRange 解析 "bytes <start>-<end>/<total>"；total 未知（*）时返回 -1。
func ParseContentRange(v string) (start, end, total int64, ok bool) {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(strings.ToLower(v), "bytes ") {
		return 0, 0, 0, false
	}
	rest := strings.TrimSpace(v[6:])
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return 0, 0, 0, false
	}
	rangePart := strings.TrimSpace(rest[:slash])
	totalPart := strings.TrimSpace(rest[slash+1:])
	idx := strings.IndexByte(rangePart, '-')
	if idx <= 0 {
		return 0, 0, 0, false
	}
	start, err1 := strconv.ParseInt(rangePart[:idx], 10, 64)
	end, err2 := strconv.ParseInt(strings.TrimSpace(rangePart[idx+1:]), 10, 64)
	if err1 != nil || err2 != nil || start < 0 || end < start {
		return 0, 0, 0, false
	}
	total = -1
	if totalPart != "*" {
		n, err := strconv.ParseInt(totalPart, 10, 64)
		if err != nil || n < 0 {
			return 0, 0, 0, false
		}
		total = n
	}
	return start, end, total, true
}

// StreamRangeParts 并发拉取 [start, end] 区间并按序交给 write。
// 网盘 CDN 普遍对单连接限速，多 Range 并发可显著提高播放起速与本地下载吞吐；
// 在途分片数受 concurrency 限制，内存上限约为 concurrency * chunkSize。
func StreamRangeParts(ctx context.Context, client *http.Client, target string, headers map[string]string,
	start, end, chunkSize int64, concurrency int, write func([]byte) error) error {
	if end < start || concurrency < 1 || chunkSize < 1 {
		return fmt.Errorf("invalid range parameters")
	}
	span := end - start + 1
	chunks := (span + chunkSize - 1) / chunkSize
	if int64(concurrency) > chunks {
		concurrency = int(chunks)
	}
	type result struct {
		data []byte
		err  error
	}
	results := make([]result, chunks)
	done := make([]chan struct{}, chunks)
	for i := range done {
		done[i] = make(chan struct{})
	}
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i := 0; i < int(chunks); i++ {
		if ctx.Err() != nil {
			break
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break
		}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			defer func() { <-sem }()
			from := start + int64(idx)*chunkSize
			to := from + chunkSize - 1
			if to > end {
				to = end
			}
			data, err := readRange(ctx, client, target, headers, from, to)
			results[idx] = result{data: data, err: err}
			close(done[idx])
		}(i)
	}
	defer wg.Wait()
	for i := 0; i < int(chunks); i++ {
		select {
		case <-done[i]:
		case <-ctx.Done():
			return ctx.Err()
		}
		if results[i].err != nil {
			return results[i].err
		}
		if err := write(results[i].data); err != nil {
			return err
		}
		results[i].data = nil
	}
	return nil
}

func readRange(ctx context.Context, client *http.Client, target string, headers map[string]string, from, to int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", BrowserUA)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to))
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	// 必须严格返回 206 且 Content-Range 与请求区间完全一致：
	// 若上游忽略 Range 返回 200 整文件，按 want 截断会得到错误的文件头部字节而静默损坏文件。
	if res.StatusCode != http.StatusPartialContent {
		return nil, fmt.Errorf("Range 请求未返回 206 Partial Content（HTTP %d），上游可能不支持分片", res.StatusCode)
	}
	crStart, crEnd, _, ok := ParseContentRange(res.Header.Get("Content-Range"))
	if !ok || crStart != from || crEnd != to {
		return nil, fmt.Errorf("Range 响应区间不匹配：期望 %d-%d，实际 %q", from, to, res.Header.Get("Content-Range"))
	}
	want := to - from + 1
	data, err := io.ReadAll(io.LimitReader(res.Body, want+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != want {
		return nil, fmt.Errorf("Range 响应长度不足：期望 %d，实际 %d", want, len(data))
	}
	return data, nil
}
