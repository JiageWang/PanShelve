package pipeline

import (
	"strings"
	"testing"

	"panshelve/internal/db"
	"panshelve/internal/drives"
)

func TestDeleteJobRemovesRecordAndCloudFolder(t *testing.T) {
	fake, accID, resID := setupStageTest(t)
	// 模拟已归位后的作品目录及文件
	fake.files["d_movie_dir"] = []drives.DriveFile{{ID: "my_fid", Name: "摩登时代.1936.2160p.mkv", Size: 4096}}
	cloudPath := "夸克网盘/CloudMediaHub/movies/摩登时代 (1936)/摩登时代.1936.2160p.mkv"
	cp := JobCheckpoint{
		Stage:      StageCompleted,
		Chosen:     drives.ShareFile{ID: "share_fid", Name: "Movie.2024.2160p.mkv", Size: 4096},
		TempDir:    "d_temp",
		AccountID:  accID,
		RemoteFile: &drives.DriveFile{ID: "my_fid", Name: "摩登时代.1936.2160p.mkv", Size: 4096},
		CloudPath:  cloudPath,
	}
	res, err := db.DB.Exec(`INSERT INTO jobs (type, resource_id, drive_account_id, status, stage, target_path, payload_json)
		VALUES ('download', ?, ?, 'completed', 'completed', ?, ?)`,
		resID, accID, cloudPath, db.ToJSON(map[string]any{"checkpoint": cp}))
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if err := DeleteJob(id); err != nil {
		t.Fatalf("删除任务失败: %v", err)
	}
	if _, err := GetJob(id); err == nil {
		t.Fatal("任务记录应已删除")
	}
	joined := strings.Join(fake.deleteCalls, ",")
	if !strings.Contains(joined, "d_movie_dir") || !strings.Contains(joined, "my_fid") {
		t.Fatalf("应同步删除网盘作品目录与落地文件: deleteCalls=%+v", fake.deleteCalls)
	}
	if len(fake.files["d_movie_dir"]) != 0 {
		t.Fatalf("作品目录内文件应已被删除: %+v", fake.files["d_movie_dir"])
	}
}

func TestDeleteJobFailedWithoutCloudObjects(t *testing.T) {
	setupStageTest(t)
	res, err := db.DB.Exec(`INSERT INTO jobs (type, status, stage, error, payload_json)
		VALUES ('download', 'failed', 'failed', '解析失败', '{}')`)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if err := DeleteJob(id); err != nil {
		t.Fatalf("删除无网盘对象的失败任务不应报错: %v", err)
	}
	if _, err := GetJob(id); err == nil {
		t.Fatal("任务记录应已删除")
	}
}

func TestLocateJobCloudFolderWithDefaultAndLegacyRoots(t *testing.T) {
	fake, accID, _ := setupStageTest(t)
	acc, err := drives.GetAccount(accID, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"夸克网盘/PanShelve/movies/摩登时代 (1936)/摩登时代.1936.2160p.mkv",
		"夸克网盘/CloudMediaHub/movies/摩登时代 (1936)/摩登时代.1936.2160p.mkv",
		"夸克网盘/movies/摩登时代 (1936)/摩登时代.1936.2160p.mkv",
		"夸克网盘/PanShelve/temp/摩登时代.1936.2160p.mkv",
	} {
		got := locateJobCloudFolder(fake, acc, p)
		if strings.Contains(p, "/temp/") {
			if got != "" {
				t.Fatalf("暂存路径不应定位为作品目录: %s -> %s", p, got)
			}
			continue
		}
		if got != "d_movie_dir" {
			t.Fatalf("路径 %s 应定位到 d_movie_dir，实际 %q", p, got)
		}
	}
}
