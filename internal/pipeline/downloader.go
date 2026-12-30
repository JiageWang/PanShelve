package pipeline

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"panshelve/internal/core"
)

var (
	// 网盘 CDN 单连接普遍限速，大文件按 Range 并发拉取并顺序写盘。
	// 分片调小到 8MB，使首个分片更快落盘并让进度条及时更新。
	parallelDownloadMinBytes = int64(64 << 20)
	parallelDownloadChunk    = int64(8 << 20)
	parallelDownloadWorkers  = 4
)

type DownloadOptions struct {
	URL          string
	Dest         string
	Headers      map[string]string
	ExpectedSize int64
	OnProgress   func(done, total int64)
}

func Download(ctx context.Context, opts DownloadOptions) error {
	if err := os.MkdirAll(filepath.Dir(opts.Dest), 0o755); err != nil {
		return err
	}
	var existing int64
	if st, err := os.Stat(opts.Dest); err == nil {
		existing = st.Size()
		if existing > 0 {
			core.LogInfo("Downloader", "发现未完成文件，尝试断点续传", map[string]any{"file": opts.Dest, "size": existing})
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, opts.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", core.BrowserUA)
	for k, v := range opts.Headers {
		req.Header.Set(k, v)
	}
	if existing > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", existing))
	}
	client := core.StreamClient()
	if total, ok := probeDownloadRange(ctx, client, opts, existing); ok {
		if existing >= total {
			if opts.ExpectedSize > 0 && existing != opts.ExpectedSize {
				return fmt.Errorf("本地残留文件大小不匹配：期望 %d 字节，实际 %d 字节，请删除残留文件后重试", opts.ExpectedSize, existing)
			}
			if opts.OnProgress != nil {
				opts.OnProgress(existing, total)
			}
			return nil // 已完整下载
		}
		if total >= parallelDownloadMinBytes {
			return downloadParallel(ctx, client, opts, opts.Dest, existing, total)
		}
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode == http.StatusRequestedRangeNotSatisfiable && existing > 0 {
		if opts.ExpectedSize > 0 && existing != opts.ExpectedSize {
			return fmt.Errorf("本地残留文件大小不匹配：期望 %d 字节，实际 %d 字节，请删除残留文件后重试", opts.ExpectedSize, existing)
		}
		return nil // 已完整下载
	}
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("下载失败 HTTP %d", res.StatusCode)
	}
	// 写文件前预检磁盘空间，避免超大的 4K 原盘把磁盘写满导致系统异常。
	if free := freeDiskSpace(filepath.Dir(opts.Dest)); free > 0 && res.ContentLength > free {
		return fmt.Errorf("磁盘空间不足：本文件需 %.2f GiB，下载目录仅剩 %.2f GiB；请清理下载缓存或在「系统设置」中改用空间充足的媒体库路径",
			float64(res.ContentLength)/(1<<30), float64(free)/(1<<30))
	}
	appendMode := res.StatusCode == http.StatusPartialContent
	if appendMode {
		start, ok := parseContentRangeStart(res.Header.Get("Content-Range"))
		if !ok || start != existing {
			return fmt.Errorf("服务器返回的续传起点与本地文件不匹配（请求 %d，响应 %q），已中止以免文件损坏", existing, res.Header.Get("Content-Range"))
		}
	}
	flags := os.O_CREATE | os.O_WRONLY
	if appendMode {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
		existing = 0
	}
	f, err := os.OpenFile(opts.Dest, flags, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	total := existing + res.ContentLength
	if res.ContentLength <= 0 {
		total = existing
	}
	done := existing
	lastReport := time.Time{}
	buf := make([]byte, 256*1024)
	for {
		n, readErr := res.Body.Read(buf)
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				return err
			}
			done += int64(n)
			if opts.OnProgress != nil && time.Since(lastReport) > 400*time.Millisecond {
				opts.OnProgress(done, total)
				lastReport = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if opts.ExpectedSize > 0 && done != opts.ExpectedSize {
		return fmt.Errorf("下载不完整：期望 %d 字节，实际 %d 字节", opts.ExpectedSize, done)
	}
	if opts.OnProgress != nil {
		opts.OnProgress(done, total)
	}
	return nil
}

// probeDownloadRange 从断点位置探测总大小与 Range 支持情况，返回 (total, ok)。
// 直接从 existing 开始探测，避免端点续传时总从 0 探测导致已完整文件误入并发下载分支。
func probeDownloadRange(ctx context.Context, client *http.Client, opts DownloadOptions, existing int64) (int64, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, opts.URL, nil)
	if err != nil {
		return 0, false
	}
	req.Header.Set("User-Agent", core.BrowserUA)
	for k, v := range opts.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-", existing))
	res, err := client.Do(req)
	if err != nil {
		return 0, false
	}
	defer res.Body.Close()
	start, _, total, ok := core.ParseContentRange(res.Header.Get("Content-Range"))
	if res.StatusCode != http.StatusPartialContent || !ok || start != existing || total <= 0 {
		return 0, false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1))
	return total, true
}

// downloadParallel 有界预取并发分片并按序落盘：慢分片不阻塞其它分片下载，
// 而本地文件始终是连续前缀，进程中断后可直接从文件大小断点续传。
func downloadParallel(ctx context.Context, client *http.Client, opts DownloadOptions, dest string, existing, total int64) error {
	if free := freeDiskSpace(filepath.Dir(dest)); free > 0 && total > free {
		return fmt.Errorf("磁盘空间不足：本文件需 %.2f GiB，下载目录仅剩 %.2f GiB；请清理下载缓存或在「系统设置」中改用空间充足的媒体库路径",
			float64(total)/(1<<30), float64(free)/(1<<30))
	}
	flags := os.O_CREATE | os.O_WRONLY
	if existing > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(dest, flags, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	var done atomic.Int64
	done.Store(existing)
	var inFlight atomic.Int64
	var lastReport atomic.Int64
	lastReport.Store(time.Now().UnixNano())
	report := func() {
		if opts.OnProgress == nil {
			return
		}
		now := time.Now().UnixNano()
		last := lastReport.Load()
		if now-last <= int64(400*time.Millisecond) {
			return
		}
		if !lastReport.CompareAndSwap(last, now) {
			return
		}
		// 进度包含已落盘字节与已接收但等待按序落盘的分片字节，避免慢分片导致进度停在 0%。
		p := done.Load() + inFlight.Load()
		if p > total {
			p = total
		}
		opts.OnProgress(p, total)
	}
	err = core.StreamRangePartsWithProgress(ctx, client, opts.URL, opts.Headers, existing, total-1,
		parallelDownloadChunk, parallelDownloadWorkers, func(b []byte) error {
			if _, err := f.Write(b); err != nil {
				return err
			}
			done.Add(int64(len(b)))
			inFlight.Add(-int64(len(b)))
			report()
			return nil
		}, func(n int64) {
			inFlight.Add(n)
			report()
		})
	if err != nil {
		return err
	}
	written := done.Load()
	if opts.ExpectedSize > 0 && written != opts.ExpectedSize {
		return fmt.Errorf("下载不完整：期望 %d 字节，实际 %d 字节", opts.ExpectedSize, written)
	}
	if opts.OnProgress != nil {
		opts.OnProgress(written, total)
	}
	return nil
}

// parseContentRangeStart 解析 "bytes <start>-<end>/<total>" 的起始偏移。
func parseContentRangeStart(v string) (int64, bool) {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(strings.ToLower(v), "bytes ") {
		return 0, false
	}
	rest := strings.TrimSpace(v[6:])
	idx := strings.IndexByte(rest, '-')
	if idx <= 0 {
		return 0, false
	}
	n, err := strconv.ParseInt(rest[:idx], 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}
