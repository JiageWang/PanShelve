package pipeline

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDownloadParallelAndResume(t *testing.T) {
	oldMin, oldChunk, oldWorkers := parallelDownloadMinBytes, parallelDownloadChunk, parallelDownloadWorkers
	parallelDownloadMinBytes, parallelDownloadChunk, parallelDownloadWorkers = 1024, 128, 3
	defer func() {
		parallelDownloadMinBytes, parallelDownloadChunk, parallelDownloadWorkers = oldMin, oldChunk, oldWorkers
	}()

	payload := []byte(strings.Repeat("panshelve-download-", 300))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		if rng == "" {
			http.Error(w, "range required", http.StatusBadRequest)
			return
		}
		parts := strings.SplitN(strings.TrimPrefix(rng, "bytes="), "-", 2)
		from, err := strconv.Atoi(parts[0])
		if err != nil || from < 0 || from >= len(payload) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		to := len(payload) - 1
		if parts[1] != "" {
			n, err := strconv.Atoi(parts[1])
			if err != nil || n < from {
				http.Error(w, "bad range", http.StatusBadRequest)
				return
			}
			if n < to {
				to = n
			}
		}
		w.Header().Set("Content-Range", "bytes "+strconv.Itoa(from)+"-"+strconv.Itoa(to)+"/"+strconv.Itoa(len(payload)))
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[from : to+1])
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "movie.mkv")
	if err := Download(context.Background(), DownloadOptions{
		URL: srv.URL, Dest: dest, ExpectedSize: int64(len(payload)),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("并发分片下载结果不一致: err=%v len=%d", err, len(got))
	}

	// 断点续传：保留前 300 字节，余下部分继续并发拉取
	if err := os.WriteFile(dest, payload[:300], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Download(context.Background(), DownloadOptions{
		URL: srv.URL, Dest: dest, ExpectedSize: int64(len(payload)),
	}); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(dest)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("断点续传结果不一致: err=%v len=%d", err, len(got))
	}
}

func TestDownloadFallbackWithoutRange(t *testing.T) {
	oldMin := parallelDownloadMinBytes
	parallelDownloadMinBytes = 1024
	defer func() { parallelDownloadMinBytes = oldMin }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.WriteHeader(http.StatusOK)
		}
		_, _ = w.Write([]byte("small-file-content"))
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "small.bin")
	if err := Download(context.Background(), DownloadOptions{
		URL: srv.URL, Dest: dest, ExpectedSize: int64(len("small-file-content")),
	}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dest)
	if string(got) != "small-file-content" {
		t.Fatalf("不支持 Range 时应回退单流下载: %q", string(got))
	}
}

func TestDownloadResumeAlreadyComplete(t *testing.T) {
	oldMin := parallelDownloadMinBytes
	parallelDownloadMinBytes = 1024
	defer func() { parallelDownloadMinBytes = oldMin }()

	payload := []byte(strings.Repeat("panshelve-download-", 300))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		from, _ := strconv.Atoi(strings.SplitN(rng, "-", 2)[0])
		if from >= len(payload) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, len(payload)-1, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[from:])
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "movie.mkv")
	if err := os.WriteFile(dest, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Download(context.Background(), DownloadOptions{
		URL: srv.URL, Dest: dest, ExpectedSize: int64(len(payload)),
	}); err != nil {
		t.Fatalf("已完整下载的文件应识别为完成，实际报错: %v", err)
	}
	got, _ := os.ReadFile(dest)
	if string(got) != string(payload) {
		t.Fatal("已完整的文件不应被改写")
	}
}
