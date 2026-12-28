package pipeline

import (
	"sync"
	"testing"
	"time"

	"panshelve/internal/config"
	"panshelve/internal/db"
)

func setupQueueTest(t *testing.T) {
	t.Helper()
	old := submitJob
	submitJob = func(int64) {}
	// 同一测试内多次调用 setup 时，先释放上一份 SQLite 句柄，避免 Windows 下临时目录无法清理
	if db.DB != nil {
		_ = db.DB.Close()
		db.DB = nil
	}
	oldDataDir := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.DB.Close()
		config.C.DataDir = oldDataDir
		submitJob = old
	})
}

func TestEnqueueJobReusesRecord(t *testing.T) {
	setupQueueTest(t)
	j1, err := EnqueueJob("download", 1001, 0, map[string]any{"query": "沙丘"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.Exec("UPDATE jobs SET status = 'failed', retry_count = 1 WHERE id = ?", j1.ID); err != nil {
		t.Fatal(err)
	}
	j2, err := EnqueueJob("download", 1001, 0, map[string]any{"query": "沙丘"})
	if err != nil {
		t.Fatal(err)
	}
	if j2.ID != j1.ID {
		t.Fatalf("同资源再次入队应复用原记录，期望 #%d，实际 #%d", j1.ID, j2.ID)
	}
	if j2.Status != "queued" || j2.RetryCount != 1 {
		t.Fatalf("复用记录应重置状态并保留失败次数，实际 status=%s retry=%d", j2.Status, j2.RetryCount)
	}
	var count int
	_ = db.DB.QueryRow("SELECT COUNT(*) FROM jobs").Scan(&count)
	if count != 1 {
		t.Fatalf("任务列表应始终只有 1 条记录，实际 %d", count)
	}
}

func TestRetryJobIncrementsAndStopsAtThree(t *testing.T) {
	setupQueueTest(t)
	j, err := EnqueueJob("download", 2002, 0, map[string]any{"query": "星际穿越"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= maxJobRetries; i++ {
		_, _ = db.DB.Exec("UPDATE jobs SET status = 'failed' WHERE id = ?", j.ID)
		got, err := RetryJob(j.ID)
		if err != nil {
			t.Fatalf("第 %d 次重试应成功: %v", i, err)
		}
		if got.ID != j.ID || got.RetryCount != i || got.Status != "queued" {
			t.Fatalf("第 %d 次重试状态错误: id=%d retry=%d status=%s", i, got.ID, got.RetryCount, got.Status)
		}
	}
	_, _ = db.DB.Exec("UPDATE jobs SET status = 'failed' WHERE id = ?", j.ID)
	if _, err := RetryJob(j.ID); err == nil {
		t.Fatal("超过 3 次失败后应终止重试")
	}
	var count int
	_ = db.DB.QueryRow("SELECT COUNT(*) FROM jobs").Scan(&count)
	if count != 1 {
		t.Fatalf("重试不应新建记录，实际记录数 %d", count)
	}
}

// TestJobQueueSetConcurrency 验证运行中动态调整并发上限对所有 goroutine 生效。
func TestJobQueueSetConcurrency(t *testing.T) {
	q := &JobQueue{limit: 1, running: map[int64]bool{}, cancelled: map[int64]bool{}}
	q.cond = sync.NewCond(&q.mu)
	q.acquire() // 占满 limit=1

	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		q.acquire()
		close(started)
		q.release()
		close(done)
	}()
	select {
	case <-started:
		t.Fatal("并发上限为 1 时不应放行第二个 acquire")
	case <-time.After(40 * time.Millisecond):
	}

	q.SetConcurrency(2)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("调高上限后等待中的 acquire 应被唤醒")
	}
	<-done

	// 调低上限后再占满，后续 acquire 必须等待直到有释放
	q.release() // 释放最初占用的槽位
	q.SetConcurrency(1)
	q.acquire()
	blocked := make(chan struct{})
	go func() {
		q.acquire()
		close(blocked)
		q.release()
	}()
	select {
	case <-blocked:
		t.Fatal("调低上限至 1 后新的 acquire 不应放行")
	case <-time.After(40 * time.Millisecond):
	}
	q.release()
	select {
	case <-blocked:
	case <-time.After(time.Second):
		t.Fatal("释放槽位后等待者应继续执行")
	}
}
