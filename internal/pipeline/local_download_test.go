package pipeline

import (
	"strings"
	"testing"

	"panshelve/internal/db"
	"panshelve/internal/drives"
)

func TestLocalDownloadJobTypeIsolation(t *testing.T) {
	setupQueueTest(t)
	if JobTypeLocalDownload == "download" {
		t.Fatal("本地下载任务不能复用转存归位任务类型")
	}

	local, err := EnqueueJob(JobTypeLocalDownload, 0, 0, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ExecuteJob(local); err == nil || !strings.Contains(err.Error(), "任务缺少本地下载目录") {
		t.Fatalf("本地下载任务应进入 executeDownloadJob，实际错误: %v", err)
	}

	transfer, err := EnqueueJob("download", 9001, 0, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ExecuteJob(transfer); err != nil && strings.Contains(err.Error(), "任务缺少本地下载目录") {
		t.Fatalf("转存归位任务不应被当作本地下载任务执行: %v", err)
	}
}

func TestDeleteLocalDownloadJobNeverTouchesCloud(t *testing.T) {
	fake, accID, _ := setupStageTest(t)
	cp := JobCheckpoint{
		Stage:      StageCompleted,
		AccountID:  accID,
		RemoteFile: &drives.DriveFile{ID: "my_fid", Name: "Movie.2024.2160p.mkv", Size: 4096},
		CloudPath:  "夸克网盘/CloudMediaHub/movies/摩登时代 (1936)/摩登时代.1936.2160p.mkv",
	}
	res, err := db.DB.Exec(`INSERT INTO jobs (type, drive_account_id, status, stage, payload_json)
		VALUES ('local_download', ?, 'completed', 'completed', ?)`, accID, db.ToJSON(map[string]any{"checkpoint": cp}))
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if err := DeleteJob(id); err != nil {
		t.Fatal(err)
	}
	if len(fake.deleteCalls) != 0 {
		t.Fatalf("删除本地下载任务不应触碰网盘文件: %+v", fake.deleteCalls)
	}
	if _, err := GetJob(id); err == nil {
		t.Fatal("任务记录应已删除")
	}
}

func TestUpdateJobWithSpeed(t *testing.T) {
	setupQueueTest(t)
	j, err := EnqueueJob(JobTypeLocalDownload, 0, 0, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	UpdateJobWithSpeed(j.ID, "running", StageDownloading, 0.25, 1024, 4096, 512000, nil, nil)
	got, err := GetJob(j.ID)
	if err != nil || got.SpeedBPS != 512000 || got.BytesDone != 1024 {
		t.Fatalf("下载速度应持久化到任务记录，实际 speed=%d done=%d err=%v", got.SpeedBPS, got.BytesDone, err)
	}
	UpdateJob(j.ID, "completed", StageCompleted, 1, 4096, 4096, nil, nil)
	got, err = GetJob(j.ID)
	if err != nil || got.SpeedBPS != 0 {
		t.Fatalf("任务完成后下载速度应清零，实际 %d err=%v", got.SpeedBPS, err)
	}
}

func TestMigrateLegacyLocalDownloadJobs(t *testing.T) {
	setupQueueTest(t)
	localPayload := db.ToJSON(map[string]any{
		"key": "legacy-key", "season": 0, "localRoot": "/tmp/movies", "localPath": "/tmp/movies/demo",
		"files": []map[string]any{{"fileId": "f1", "name": "demo.mkv", "relPath": "demo/demo.mkv", "size": 1024}},
	})
	insert := func(typ, status, payload string) int64 {
		res, err := db.DB.Exec(`INSERT INTO jobs (type, status, stage, payload_json) VALUES (?, ?, 'downloading', ?)`, typ, status, payload)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	legacy := insert("download", "interrupted", localPayload)
	transfer := insert("download", "interrupted", db.ToJSON(map[string]any{"shareUrl": "https://pan.quark.cn/s/abc"}))
	done := insert("download", "completed", localPayload)

	if n := MigrateLegacyLocalDownloadJobs(); n != 1 {
		t.Fatalf("应仅迁移 1 条历史本地下载任务，实际 %d", n)
	}
	for _, tc := range []struct {
		id   int64
		want string
	}{
		{legacy, JobTypeLocalDownload},
		{transfer, "download"},
		{done, "download"},
	} {
		j, err := GetJob(tc.id)
		if err != nil || j.Type != tc.want {
			t.Fatalf("任务 %d 类型应为 %s，实际 %v err=%v", tc.id, tc.want, j.Type, err)
		}
	}
}
