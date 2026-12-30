package core

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// rangeChunkTimeout 限制单个 Range 分片的读取时长，防止 CDN 挂起导致任务永久停在 0%。
const rangeChunkTimeout = 90 * time.Second

// rangeChunkRetries 为单个分片提供有限重试，覆盖偶发连接中断或超时。
const rangeChunkRetries = 3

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
	return StreamRangePartsWithProgress(ctx, client, target, headers, start, end, chunkSize, concurrency, write, nil)
}

// StreamRangePartsWithProgress 在 StreamRangeParts 基础上，于每个分片流式接收字节时调用 onBytes，
// 使下载任务无需等待首个分片按序落盘即可实时更新进度与速度。
// onBytes 可能被多个 goroutine 并发调用，调用方需保证线程安全。
// 采用「有界预取 + 按序落盘」：下载并发不受慢分片阻塞（最多预取 concurrency 个分片），
// 而写入始终按分片顺序进行，保证本地文件永远是连续前缀，进程被强杀也不会产生空洞。
func StreamRangePartsWithProgress(ctx context.Context, client *http.Client, target string, headers map[string]string,
	start, end, chunkSize int64, concurrency int, write func([]byte) error, onBytes func(int64)) error {
	if end < start || concurrency < 1 || chunkSize < 1 {
		return fmt.Errorf("invalid range parameters")
	}
	ctx, cancel := context.WithCancel(ctx)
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
	completed := make(chan int, chunks)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()

	maxAhead := int64(concurrency)
	var started, nextWrite int64
	active := 0
	for nextWrite < chunks {
		for started < chunks && started-nextWrite < maxAhead && active < concurrency && ctx.Err() == nil {
			idx := started
			started++
			active++
			wg.Add(1)
			go func(idx int64) {
				defer wg.Done()
				from := start + idx*chunkSize
				to := from + chunkSize - 1
				if to > end {
					to = end
				}
				data, err := readRangeWithProgress(ctx, client, target, headers, from, to, onBytes)
				results[idx] = result{data: data, err: err}
				completed <- int(idx)
			}(idx)
		}
		if active == 0 {
			return ctx.Err()
		}
		select {
		case idx := <-completed:
			active--
			if results[idx].err != nil {
				return results[idx].err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
		for nextWrite < chunks && results[nextWrite].data != nil {
			if err := write(results[nextWrite].data); err != nil {
				return err
			}
			results[nextWrite].data = nil
			nextWrite++
		}
	}
	return nil
}

// readRangeWithProgress 流式读取单个 Range 分片，每收到一块数据即回调 onBytes，
// 并对超时/连接中断做有限重试；HTTP 状态或区间不匹配等协议错误直接失败，避免放大错误。
func readRangeWithProgress(ctx context.Context, client *http.Client, target string, headers map[string]string,
	from, to int64, onBytes func(int64)) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < rangeChunkRetries; attempt++ {
		if attempt > 0 {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * 400 * time.Millisecond):
			}
		}
		data, err := readRangeOnce(ctx, client, target, headers, from, to, onBytes)
		if err == nil {
			return data, nil
		}
		if ctx.Err() != nil || strings.Contains(err.Error(), "Range 响应") {
			return nil, err
		}
		lastErr = err
	}
	return nil, lastErr
}

func readRangeOnce(ctx context.Context, client *http.Client, target string, headers map[string]string,
	from, to int64, onBytes func(int64)) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, rangeChunkTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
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
	buf := bytes.NewBuffer(make([]byte, 0, min(want, 1<<20)))
	tmp := make([]byte, 256*1024)
	var got int64
	for {
		n, readErr := res.Body.Read(tmp)
		if n > 0 {
			if int64(n) > want-got {
				return nil, fmt.Errorf("Range 响应长度超出：期望 %d", want)
			}
			buf.Write(tmp[:n])
			got += int64(n)
			if onBytes != nil {
				onBytes(int64(n))
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
	}
	if got != want {
		return nil, fmt.Errorf("Range 响应长度不足：期望 %d，实际 %d", want, got)
	}
	return buf.Bytes(), nil
}
