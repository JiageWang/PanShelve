package core

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"panshelve/internal/config"
)

func TestParseContentRange(t *testing.T) {
	cases := []struct {
		raw          string
		start, end   int64
		total        int64
		ok           bool
	}{
		{"bytes 0-99/100", 0, 99, 100, true},
		{"bytes 1024-2047/4096", 1024, 2047, 4096, true},
		{"bytes 0-0/*", 0, 0, -1, true},
		{"bytes 0-99/100", 0, 99, 100, true},
		{"item 0-99/100", 0, 0, 0, false},
		{"bytes 100-50/200", 0, 0, 0, false},
		{"bytes 0-99/abc", 0, 0, 0, false},
		{"", 0, 0, 0, false},
	}
	for _, c := range cases {
		s, e, total, ok := ParseContentRange(c.raw)
		if ok != c.ok || (ok && (s != c.start || e != c.end || total != c.total)) {
			t.Errorf("ParseContentRange(%q) = (%d,%d,%d,%v), want (%d,%d,%d,%v)", c.raw, s, e, total, ok, c.start, c.end, c.total, c.ok)
		}
	}
}

func TestProxyOnlyForSearchAndMetadata(t *testing.T) {
	oldProxy := config.C.ProxyURL
	config.C.ProxyURL = "http://127.0.0.1:7890"
	defer func() { config.C.ProxyURL = oldProxy }()
	if HTTPClient().Transport != httpClient.Transport {
		t.Fatal("HTTPClient 必须直连，不得被环境变量代理接管")
	}
	if StreamClient().Transport != httpClient.Transport {
		t.Fatal("播放与下载客户端必须直连")
	}
	pt, ok := ProxiedClient().Transport.(*http.Transport)
	if !ok || pt == httpClient.Transport {
		t.Fatal("ProxiedClient 应使用独立代理传输")
	}
	u, err := pt.Proxy(httptest.NewRequest(http.MethodGet, "https://api.themoviedb.org/3/movie/1", nil))
	if err != nil || u == nil || u.String() != "http://127.0.0.1:7890" {
		t.Fatalf("代理客户端未使用配置的代理: %v %v", u, err)
	}
}

func TestStreamRangePartsOrderedAndConcurrent(t *testing.T) {
	data := []byte(strings.Repeat("panshelve-range-test-", 5000))
	var inFlight, maxInFlight int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := atomic.AddInt32(&inFlight, 1)
		for {
			old := atomic.LoadInt32(&maxInFlight)
			if cur <= old || atomic.CompareAndSwapInt32(&maxInFlight, old, cur) {
				break
			}
		}
		defer atomic.AddInt32(&inFlight, -1)
		rng := r.Header.Get("Range")
		if !strings.HasPrefix(rng, "bytes=") {
			t.Errorf("缺少 Range 请求头: %q", rng)
			http.Error(w, "bad range", 400)
			return
		}
		parts := strings.SplitN(strings.TrimPrefix(rng, "bytes="), "-", 2)
		from, _ := strconv.Atoi(parts[0])
		to, _ := strconv.Atoi(parts[1])
		if to >= len(data) {
			to = len(data) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to, len(data)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(data[from : to+1])
	}))
	defer srv.Close()

	var out bytes.Buffer
	err := StreamRangeParts(context.Background(), srv.Client(), srv.URL, nil, 0, int64(len(data)-1), 64, 4,
		func(b []byte) error {
			_, err := out.Write(b)
			return err
		})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("按序输出与源数据不一致: got %d bytes, want %d", out.Len(), len(data))
	}
	if maxInFlight < 2 {
		t.Fatalf("期望并发拉取，实际最大并发 %d", maxInFlight)
	}
}

func TestStreamRangePartsRejectsMismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-9/100")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("0123456789"))
	}))
	defer srv.Close()
	err := StreamRangeParts(context.Background(), srv.Client(), srv.URL, nil, 20, 99, 32, 3, func([]byte) error { return nil })
	if err == nil {
		t.Fatal("上游返回错误区间时应报错")
	}
}

func TestStreamRangePartsWithProgressReportsBeforeOrderedWrite(t *testing.T) {
	data := bytes.Repeat([]byte("a"), 512)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.SplitN(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-", 2)
		from, _ := strconv.Atoi(parts[0])
		to, _ := strconv.Atoi(parts[1])
		// 让首个分片明显慢于后续分片，验证进度不依赖按序落盘
		if from == 0 {
			time.Sleep(400 * time.Millisecond)
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to, len(data)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(data[from : to+1])
	}))
	defer srv.Close()

	var received atomic.Int64
	var beforeFirstWrite int64
	first := true
	var out bytes.Buffer
	err := StreamRangePartsWithProgress(context.Background(), srv.Client(), srv.URL, nil, 0, int64(len(data)-1), 128, 4,
		func(b []byte) error {
			if first {
				beforeFirstWrite = received.Load()
				first = false
			}
			_, err := out.Write(b)
			return err
		}, func(n int64) { received.Add(n) })
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), data) {
		t.Fatal("按序输出应与源数据一致")
	}
	if beforeFirstWrite <= 0 {
		t.Fatalf("首分片落盘前就应上报已接收字节，实际 %d", beforeFirstWrite)
	}
	if received.Load() != int64(len(data)) {
		t.Fatalf("累计上报字节应为 %d，实际 %d", len(data), received.Load())
	}
}

func TestReadRangeWithProgressRetriesTransientError(t *testing.T) {
	data := []byte("0123456789abcdef")
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			http.Error(w, "temporary", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Range", "bytes 0-15/16")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	var received atomic.Int64
	got, err := readRangeWithProgress(context.Background(), srv.Client(), srv.URL, nil, 0, 15,
		func(n int64) { received.Add(n) })
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) || received.Load() != int64(len(data)) || attempts.Load() != 2 {
		t.Fatalf("重试后应成功读取：got=%q received=%d attempts=%d", got, received.Load(), attempts.Load())
	}
}

func TestStreamRangePartsRejectsFull200(t *testing.T) {
	// 上游忽略 Range 返回 200 整文件时，必须报错而不是把文件头部当作分片静默写入
	data := []byte("0123456789")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(data)
	}))
	defer srv.Close()
	var out bytes.Buffer
	err := StreamRangeParts(context.Background(), srv.Client(), srv.URL, nil, 5, 9, 4, 2,
		func(b []byte) error { _, err := out.Write(b); return err })
	if err == nil {
		t.Fatal("上游返回 200 而非 206 时应报错，避免静默损坏文件")
	}
	if out.Len() != 0 {
		t.Fatalf("出错前不应写出错误数据，实际写出 %d 字节", out.Len())
	}
}
