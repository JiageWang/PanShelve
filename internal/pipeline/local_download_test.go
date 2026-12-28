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
