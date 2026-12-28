package pipeline

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/metadata"
	"panshelve/internal/models"
	"panshelve/internal/sources"
)

type stageFakeAdapter struct {
	files       map[string][]drives.DriveFile
	saveCalls   int
	infoCalls   int
	renameCalls int
	moveCalls   int
	deleteCalls []string
	shareFiles  []drives.ShareFile
}

func newStageFakeAdapter() *stageFakeAdapter {
	return &stageFakeAdapter{files: map[string][]drives.DriveFile{
		"root":     {{ID: "d_hub", Name: "PanShelve", IsDir: true}},
		"d_hub":    {{ID: "d_movies", Name: "movies", IsDir: true}, {ID: "d_temp", Name: "temp", IsDir: true}},
		"d_movies": {{ID: "d_movie_dir", Name: "摩登时代 (1936)", IsDir: true}},
	}}
}

func (f *stageFakeAdapter) Type() drives.DriveType { return drives.Quark }
func (f *stageFakeAdapter) ParseShareUrl(raw string) *drives.ShareParseResult {
	return &drives.ShareParseResult{Drive: drives.Quark, ShareCode: "abc12345", URL: raw}
}
func (f *stageFakeAdapter) GetShareInfo(_ *drives.ShareParseResult, _ drives.Credentials) (*drives.ShareInfo, error) {
	f.infoCalls++
	files := f.shareFiles
	if len(files) == 0 {
		files = []drives.ShareFile{{ID: "share_fid", Name: "Movie.2024.2160p.mkv", Size: 4096}}
	}
	return &drives.ShareInfo{
		Drive: drives.Quark, ShareCode: "abc12345", Files: files,
	}, nil
}
func (f *stageFakeAdapter) SaveToDrive(info *drives.ShareInfo, fileIDs []string, targetDir string, _ drives.Credentials) (*drives.SaveResult, error) {
	f.saveCalls++
	name, size := "Movie.2024.2160p.mkv", int64(4096)
	if len(fileIDs) > 0 {
		for _, sf := range info.Files {
			if sf.ID == fileIDs[0] {
				name, size = sf.Name, sf.Size
				break
			}
		}
	}
	f.files[targetDir] = append(f.files[targetDir], drives.DriveFile{ID: "my_fid", Name: name, Size: size})
	return &drives.SaveResult{SavedIDs: []string{"my_fid"}, TargetDir: targetDir}, nil
}
func (f *stageFakeAdapter) ListFiles(dirID string, _ drives.Credentials) ([]drives.DriveFile, error) {
	return append([]drives.DriveFile(nil), f.files[dirID]...), nil
}
func (f *stageFakeAdapter) GetDownloadUrl(_ string, _ drives.Credentials, _ map[string]string) (*drives.DownloadLink, error) {
	return &drives.DownloadLink{}, nil
}
func (f *stageFakeAdapter) CheckAuth(_ drives.Credentials) (drives.AuthCheckResult, error) {
	return drives.AuthCheckResult{Valid: true}, nil
}
func (f *stageFakeAdapter) RefreshAuth(c drives.Credentials) (drives.Credentials, error) {
	return c, nil
}
func (f *stageFakeAdapter) EnsureFolder(name, parentID string, _ drives.Credentials) (string, error) {
	for _, item := range f.files[parentID] {
		if item.IsDir && item.Name == name {
			return item.ID, nil
		}
	}
	id := "dir_" + name
	f.files[parentID] = append(f.files[parentID], drives.DriveFile{ID: id, Name: name, IsDir: true})
	if f.files[id] == nil {
		f.files[id] = []drives.DriveFile{}
	}
	return id, nil
}
func (f *stageFakeAdapter) RenameFile(fileID, newName string, _ drives.Credentials) error {
	f.renameCalls++
	for dir, list := range f.files {
		for i := range list {
			if list[i].ID == fileID {
				f.files[dir][i].Name = newName
			}
		}
	}
	return nil
}
func (f *stageFakeAdapter) MoveFile(fileID, targetDirID string, _ drives.Credentials) error {
	f.moveCalls++
	for dir, list := range f.files {
		for i := range list {
			if list[i].ID == fileID {
				item := list[i]
				f.files[dir] = append(list[:i], list[i+1:]...)
				f.files[targetDirID] = append(f.files[targetDirID], item)
				return nil
			}
		}
	}
	return nil
}

func (f *stageFakeAdapter) DeleteFile(fileID string, _ drives.Credentials) error {
	f.deleteCalls = append(f.deleteCalls, fileID)
	for dir, list := range f.files {
		for i, item := range list {
			if item.ID == fileID {
				f.files[dir] = append(list[:i], list[i+1:]...)
				return nil
			}
		}
	}
	return nil
}

func setupStageTest(t *testing.T) (*stageFakeAdapter, int64, int64) {
	t.Helper()
	setupQueueTest(t)
	fake := newStageFakeAdapter()
	adapters := drives.AllAdapters()
	old := adapters[drives.Quark]
	adapters[drives.Quark] = fake
	t.Cleanup(func() { adapters[drives.Quark] = old })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/search/movie") {
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{
				{"id": 123, "title": "摩登时代", "original_title": "Modern Times", "release_date": "1936-02-25"},
			}})
			return
		}
		if strings.Contains(r.URL.Path, "/search/tv") {
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{
				{"id": 456, "name": "摩登时代", "original_name": "Modern Times", "first_air_date": "1936-02-25"},
			}})
			return
		}
		if strings.Contains(r.URL.Path, "/season/") {
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "Season"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{}})
	}))
	t.Cleanup(srv.Close)
	metadata.SetTMDBBaseURL(srv.URL)
	t.Cleanup(func() { metadata.SetTMDBBaseURL("") })

	s := db.GetSettings()
	s.TMDB.APIKey = "test-key"
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}

	config.C.JWTSecret = "0123456789abcdef0123456789abcdef"
	core.InitCrypto()
	acc, err := drives.CreateAccount("测试夸克", drives.Quark, drives.Credentials{"cookie": "__pus=1; __puus=2; ctoken=3"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	extra := map[string]any{"hubFolders": drives.HubFolders{
		Root: "d_hub", Movie: "d_movies", TV: "d_tv", Temp: "d_temp",
	}}
	if _, err := db.DB.Exec("UPDATE drive_accounts SET extra_json = ? WHERE id = ?", db.ToJSON(extra), acc.ID); err != nil {
		t.Fatal(err)
	}

	res := sources.Resource{
		Title: "摩登时代", RawTitle: "摩登时代 (1936) 2160p REMUX", MediaType: models.Movie,
		DriveType: string(drives.Quark), ShareURL: "https://pan.quark.cn/s/abc12345", ShareCode: "abc12345",
	}
	sources.SaveResources([]*sources.Resource{&res})
	saved, err := sources.GetResourceByFingerprint(res.Fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	return fake, acc.ID, saved.ID
}

func TestExecuteJobFourStagesAndResume(t *testing.T) {
	fake, accID, resID := setupStageTest(t)

	j, err := EnqueueJob("download", resID, accID, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ExecuteJob(j); err != nil {
		t.Fatal(err)
	}
	got, err := GetJob(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "completed" || got.Stage != StageCompleted || got.StageLabel != "已完成" {
		t.Fatalf("任务未完成四阶段: status=%s stage=%s label=%s", got.Status, got.Stage, got.StageLabel)
	}
	if fake.saveCalls != 1 || fake.infoCalls != 1 || fake.renameCalls != 1 || fake.moveCalls != 1 {
		t.Fatalf("完整执行调用次数异常: info=%d save=%d rename=%d move=%d", fake.infoCalls, fake.saveCalls, fake.renameCalls, fake.moveCalls)
	}
	if got.TargetPath == nil || !strings.Contains(*got.TargetPath, "movies/摩登时代 (1936)/摩登时代.1936.2160p.mkv") {
		t.Fatalf("归位路径异常: %v", got.TargetPath)
	}
	cp := loadCheckpoint(got.Payload)
	if cp.Stage != StageCompleted || cp.RemoteFile == nil || cp.OrgInput == nil || !cp.OrgInput.TmdbOK {
		t.Fatalf("完成检查点不完整: %+v", cp)
	}

	// 模拟在「刮削中」阶段中断：文件已转存到 temp，元数据尚未搜刮
	fake2, accID2, resID2 := setupStageTest(t)
	j2, err := EnqueueJob("download", resID2, accID2, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = db.DB.Exec(`UPDATE jobs SET status = 'interrupted', stage = ?, progress = ?, error = '模拟中断' WHERE id = ?`,
		StageScraping, progressForStage(StageScraping), j2.ID)
	payload := map[string]any{checkpointKey: JobCheckpoint{
		Stage:      StageScraping,
		AccountID:  accID2,
		TempDir:    "d_temp",
		Chosen:     drives.ShareFile{ID: "share_fid", Name: "Movie.2024.2160p.mkv", Size: 4096},
		RemoteFile: &drives.DriveFile{ID: "my_fid", Name: "Movie.2024.2160p.mkv", Size: 4096},
	}}
	_, _ = db.DB.Exec("UPDATE jobs SET payload_json = ? WHERE id = ?", db.ToJSON(payload), j2.ID)
	fake2.files["d_temp"] = append(fake2.files["d_temp"], *payload[checkpointKey].(JobCheckpoint).RemoteFile)

	resumed, err := ResumeJob(j2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.ID != j2.ID || resumed.Stage != StageScraping || !resumed.Resumable {
		t.Fatalf("恢复状态异常: %+v", resumed)
	}
	if err := ExecuteJob(resumed); err != nil {
		t.Fatal(err)
	}
	done, err := GetJob(j2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done.Status != "completed" || done.Stage != StageCompleted {
		t.Fatalf("恢复后未完成: status=%s stage=%s", done.Status, done.Stage)
	}
	// 断点恢复必须跳过已完成的转存阶段，直接刮削+重命名
	if fake2.infoCalls != 0 || fake2.saveCalls != 0 {
		t.Fatalf("恢复时重复执行转存: info=%d save=%d", fake2.infoCalls, fake2.saveCalls)
	}
	if fake2.renameCalls != 1 || fake2.moveCalls != 1 {
		t.Fatalf("恢复未完成重命名归位: rename=%d move=%d", fake2.renameCalls, fake2.moveCalls)
	}
	if done.TargetPath == nil || !strings.Contains(*done.TargetPath, "movies/摩登时代 (1936)/摩登时代.1936.2160p.mkv") {
		t.Fatalf("恢复后归位路径异常: %v", done.TargetPath)
	}
}
