package pipeline

import (
	"testing"

	"panshelve/internal/db"
)

func TestParseContentRangeStart(t *testing.T) {
	cases := []struct {
		header string
		want   int64
		ok     bool
	}{
		{"bytes 1024-2047/4096", 1024, true},
		{"bytes 0-99/*", 0, true},
		{"BYTES 500-599/1000", 500, true},
		{"bytes 100-200/300", 100, true},
		{"none", 0, false},
		{"bytes -1-10/100", 0, false},
	}
	for _, c := range cases {
		got, ok := parseContentRangeStart(c.header)
		if got != c.want || ok != c.ok {
			t.Errorf("parseContentRangeStart(%q) = (%d,%v), want (%d,%v)", c.header, got, ok, c.want, c.ok)
		}
	}
}

func TestEnqueueLocalDownloadDedupesByKeyAndSeason(t *testing.T) {
	setupQueueTest(t)
	payload := map[string]any{
		"key": "show-1", "season": 1, "localPath": "/media/show-1/S01",
		"title": "测试剧集 第1季", "accountId": 1,
	}
	j1, err := EnqueueJob(JobTypeLocalDownload, 0, 1, payload)
	if err != nil {
		t.Fatal(err)
	}
	j2, err := EnqueueJob(JobTypeLocalDownload, 0, 1, payload)
	if err != nil {
		t.Fatal(err)
	}
	if j1.ID != j2.ID {
		t.Fatalf("同一作品同一季重复点击保存到本地应复用任务: %d vs %d", j1.ID, j2.ID)
	}
	payload2 := map[string]any{"key": "show-1", "season": 2, "localPath": "/media/show-1/S02", "accountId": 1}
	j3, err := EnqueueJob(JobTypeLocalDownload, 0, 1, payload2)
	if err != nil {
		t.Fatal(err)
	}
	if j3.ID == j1.ID {
		t.Fatal("不同季应创建独立下载任务")
	}
}

func TestPauseJobDoesNotOverwriteCompleted(t *testing.T) {
	setupQueueTest(t)
	j, err := EnqueueJob("transfer", 2001, 0, map[string]any{"query": "沙丘"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.Exec("UPDATE jobs SET status = 'completed' WHERE id = ?", j.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = PauseJob(j.ID)
	got, err := GetJob(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "completed" {
		t.Fatalf("暂停不应覆写已完成状态，实际: %s", got.Status)
	}
}
