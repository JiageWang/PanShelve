package pipeline

import (
	"os"
	"path/filepath"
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

func TestDeleteJobLocalDownloadRemovesFiles(t *testing.T) {
	setupStageTest(t)
	root := t.TempDir()
	target := filepath.Join(root, "Movie (2024)", "Season 01", "ep01.mkv")
	other := filepath.Join(root, "Other", "keep.mkv")
	for _, p := range []string{target, other} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	payload := map[string]any{
		"localRoot": root,
		"files": []LocalDownloadFile{
			{FileID: "f1", Name: "ep01.mkv", RelPath: "Movie (2024)/Season 01/ep01.mkv", Size: 4},
		},
	}
	res, err := db.DB.Exec(`INSERT INTO jobs (type, status, stage, payload_json) VALUES ('local_download', 'completed', 'completed', ?)`, db.ToJSON(payload))
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if err := DeleteJob(id); err != nil {
		t.Fatalf("删除本地下载任务失败: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("任务下载的文件应已删除: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Movie (2024)")); !os.IsNotExist(err) {
		t.Fatalf("变空的作品目录应已清理: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("非本任务的文件不应被删除: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("本地根目录本身不应被删除: %v", err)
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
