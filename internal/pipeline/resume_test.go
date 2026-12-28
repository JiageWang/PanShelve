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
	"sync/atomic"
	"testing"
	"time"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/drives"
)

type rangeFakeAdapter struct {
	stageFakeAdapter
	url string
}

func (f *rangeFakeAdapter) GetDownloadUrl(_ string, _ drives.Credentials, _ map[string]string) (*drives.DownloadLink, error) {
	return &drives.DownloadLink{URL: f.url}, nil
}

func TestDownloadRangeResumeAndSizeValidation(t *testing.T) {
	full := "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := int64(0)
		if h := r.Header.Get("Range"); strings.HasPrefix(h, "bytes=") {
			fmt.Sscanf(strings.TrimPrefix(h, "bytes="), "%d-", &start)
		}
		if start >= int64(len(full)) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		body := full[start:]
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		if start > 0 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(full)-1, len(full)))
			w.WriteHeader(http.StatusPartialContent)
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "part.mkv")
	if err := os.WriteFile(dest, []byte(full[:10]), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Download(context.Background(), DownloadOptions{
		URL: srv.URL, Dest: dest, ExpectedSize: int64(len(full)),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != full {
		t.Fatalf("断点续传结果错误: got=%q err=%v", string(got), err)
	}

	// 本地残留比预期大时拒绝误判为「已完整下载」
	big := filepath.Join(dir, "big.mkv")
	_ = os.WriteFile(big, []byte(full+"EXTRA"), 0o644)
	if err := Download(context.Background(), DownloadOptions{
		URL: srv.URL, Dest: big, ExpectedSize: int64(len(full)),
	}); err == nil {
		t.Fatal("残留文件大小超过预期时应报错，不能静默视为完成")
	}
}

func TestLocalDownloadPauseAndResume(t *testing.T) {
	setupQueueTest(t)

	full := "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	var served atomic.Int64
	var sawRange atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := int64(0)
		if h := r.Header.Get("Range"); strings.HasPrefix(h, "bytes=") {
			fmt.Sscanf(strings.TrimPrefix(h, "bytes="), "%d-", &start)
			sawRange.Store(true)
		}
		if start >= int64(len(full)) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		body := full[start:]
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		if start > 0 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(full)-1, len(full)))
			w.WriteHeader(http.StatusPartialContent)
		}
		flusher, _ := w.(http.Flusher)
		for i := 0; i < len(body); i++ {
			_, _ = w.Write([]byte{body[i]})
			if flusher != nil {
				flusher.Flush()
			}
			served.Add(1)
			time.Sleep(15 * time.Millisecond)
		}
	}))
	defer srv.Close()

	config.C.JWTSecret = "0123456789abcdef0123456789abcdef"
	core.InitCrypto()
	adapters := drives.AllAdapters()
	old := adapters[drives.Quark]
	adapters[drives.Quark] = &rangeFakeAdapter{url: srv.URL}
	t.Cleanup(func() { adapters[drives.Quark] = old })
	acc, err := drives.CreateAccount("断点续传测试", drives.Quark, drives.Credentials{"cookie": "__pus=1; __puus=2; ctoken=3"}, nil)
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	first := "movieA.mkv"
	second := "movieB.mkv"
	if err := os.WriteFile(filepath.Join(root, first), []byte("already-done"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, second), []byte(full[:10]), 0o644); err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{
		"title":     "测试下载",
		"localRoot": root,
		"localPath": root,
		"accountId": acc.ID,
		"totalSize": int64(len("already-done") + len(full)),
		"files": []LocalDownloadFile{
			{FileID: "f1", Name: first, RelPath: first, Size: int64(len("already-done"))},
			{FileID: "f2", Name: second, RelPath: second, Size: int64(len(full))},
		},
	}
	j, err := EnqueueJob(JobTypeLocalDownload, 0, acc.ID, payload)
	if err != nil {
		t.Fatal(err)
	}
	Q.Submit(j.ID)

	// 等待第二个文件开始流式下载后主动暂停
	deadline := time.Now().Add(5 * time.Second)
	for served.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	paused, err := PauseJob(j.ID)
	if err != nil {
		t.Fatalf("暂停任务失败: %v", err)
	}
	if paused.Status != "interrupted" || paused.Stage != StageDownloading || !paused.Resumable {
		t.Fatalf("暂停后状态错误: status=%s stage=%s resumable=%v", paused.Status, paused.Stage, paused.Resumable)
	}
	part, err := os.ReadFile(filepath.Join(root, second))
	if err != nil || len(part) <= 10 || len(part) >= len(full) {
		t.Fatalf("应保留部分下载文件: len=%d err=%v", len(part), err)
	}

	// 恢复：从已下载字节续传，不重新整文件下载
	resumed, err := ResumeJob(j.ID)
	if err != nil {
		t.Fatalf("恢复任务失败: %v", err)
	}
	if resumed.Status != "queued" || resumed.Stage != StageDownloading || !resumed.Resumable {
		t.Fatalf("恢复后状态错误: status=%s stage=%s resumable=%v", resumed.Status, resumed.Stage, resumed.Resumable)
	}
	if resumed.Progress != paused.Progress {
		t.Fatalf("恢复不应把进度归零: before=%v after=%v", paused.Progress, resumed.Progress)
	}
	Q.Submit(resumed.ID)

	deadline = time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := GetJob(j.ID)
		if err != nil {
			t.Fatal(err)
		}
		if cur.Status == "completed" {
			break
		}
		if cur.Status == "failed" {
			t.Fatalf("恢复后任务失败: %v", deref(cur.Error))
		}
		time.Sleep(50 * time.Millisecond)
	}
	done, err := GetJob(j.ID)
	if err != nil || done.Status != "completed" {
		t.Fatalf("续传后应完成: status=%v err=%v", done.Status, err)
	}
	got, err := os.ReadFile(filepath.Join(root, second))
	if err != nil || string(got) != full {
		t.Fatalf("续传内容不一致: len=%d err=%v", len(got), err)
	}
	if !sawRange.Load() {
		t.Fatal("恢复下载应携带 Range 请求头")
	}
}
