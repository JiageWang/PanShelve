package pipeline

import (
	"testing"

	"panshelve/internal/db"
	"panshelve/internal/drives"
)

func TestCheckpointResumeFlow(t *testing.T) {
	setupQueueTest(t)
	j, err := EnqueueJob("download", 9001, 0, map[string]any{"query": "魔幻时刻"})
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{"query": "魔幻时刻"}
	cp := JobCheckpoint{
		Stage:      StageRenaming,
		AccountID:  7,
		TempDir:    "temp_dir",
		Chosen:     drives.ShareFile{ID: "share_fid", Name: "movie.mkv", Size: 1024},
		RemoteFile: &drives.DriveFile{ID: "my_fid", Name: "movie.mkv", Size: 1024},
		OrgInput:   nil,
	}
	saveCheckpoint(j.ID, payload, cp)
	_, err = db.DB.Exec(`UPDATE jobs SET status = 'running', stage = ?, progress = ?, payload_json = ? WHERE id = ?`,
		StageRenaming, progressForStage(StageRenaming), db.ToJSON(payload), j.ID)
	if err != nil {
		t.Fatal(err)
	}

	// 服务重启后残留 running 任务应标记为已中断，并保留阶段/检查点
	if n := MarkStaleRunningInterrupted(); n != 1 {
		t.Fatalf("应标记 1 条中断任务，实际 %d", n)
	}
	got, err := GetJob(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "interrupted" || got.Stage != StageRenaming || !got.Resumable || got.StageLabel != "重命名" {
		t.Fatalf("中断状态异常: status=%s stage=%s resumable=%v label=%s", got.Status, got.Stage, got.Resumable, got.StageLabel)
	}

	// 恢复任务：沿用原记录与原阶段，不累计失败次数
	resumed, err := ResumeJob(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.ID != j.ID || resumed.Status != "queued" || resumed.Stage != StageRenaming || resumed.RetryCount != 0 {
		t.Fatalf("恢复状态异常: %+v", resumed)
	}
	if cp2 := loadCheckpoint(resumed.Payload); cp2.Stage != StageRenaming || cp2.RemoteFile == nil || cp2.RemoteFile.ID != "my_fid" {
		t.Fatalf("检查点未保留: %+v", cp2)
	}
	var count int
	_ = db.DB.QueryRow("SELECT COUNT(*) FROM jobs").Scan(&count)
	if count != 1 {
		t.Fatalf("恢复不应新建记录，实际 %d 条", count)
	}

	// 重试同样保留检查点，从中断阶段继续而非从头执行
	_, _ = db.DB.Exec("UPDATE jobs SET status = 'failed' WHERE id = ?", j.ID)
	retried, err := RetryJob(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if retried.Stage != StageRenaming || retried.RetryCount != 1 {
		t.Fatalf("重试应保留阶段并累计失败次数: stage=%s retry=%d", retried.Stage, retried.RetryCount)
	}
	if cp3 := loadCheckpoint(retried.Payload); cp3.Stage != StageRenaming || cp3.Chosen.ID != "share_fid" {
		t.Fatalf("重试丢失检查点: %+v", cp3)
	}
}

func TestStageDisplayName(t *testing.T) {
	cases := map[string]string{
		StageTransferring: "转存中",
		StageScraping:     "刮削中",
		StageRenaming:     "重命名",
		StageCompleted:    "已完成",
		"interrupted":     "已中断",
	}
	for stage, want := range cases {
		if got := stageDisplayName(stage); got != want {
			t.Fatalf("stageDisplayName(%s)=%s, want %s", stage, got, want)
		}
	}
	if !stageAtLeast(StageRenaming, StageScraping) || stageAtLeast(StageTransferring, StageScraping) {
		t.Fatal("阶段顺序判断错误")
	}
}
