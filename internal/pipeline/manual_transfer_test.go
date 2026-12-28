package pipeline

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/metadata"
)

func TestLooksLikeTransferredRejectsStaleFile(t *testing.T) {
	chosen := drives.ShareFile{ID: "fid_1", Name: "年2.mp4", Size: 1844740292}
	stale := drives.DriveFile{ID: "old", Name: "绝命毒师电影续命之徒.El.Camino.A.Breaking.Bad.Movie.mp4", Size: 3230608148}
	if looksLikeTransferred(chosen, stale) {
		t.Fatal("旧文件不应被误认为本次转存结果")
	}
	if !looksLikeTransferred(chosen, drives.DriveFile{Name: "年2.mp4", Size: 1844740292}) {
		t.Fatal("同名同体积文件应匹配")
	}
	if !looksLikeTransferred(chosen, drives.DriveFile{Name: "年2 (1).mp4", Size: 1844740292}) {
		t.Fatal("网盘自动去重后缀文件应匹配")
	}
	if looksLikeTransferred(chosen, drives.DriveFile{Name: "年2.mp4", Size: 999}) {
		t.Fatal("同名但体积明显不同不应匹配")
	}
}

// TestExecuteJobManualMetadataSingleMovie 复现「手动输入标题转存电影」的完整执行链路：
// 手动确认的 TMDB ID 必须贯通检查点、刮削与归位，且 temp 中的旧文件不能被误用。
func TestExecuteJobManualMetadataSingleMovie(t *testing.T) {
	fake, accID, resID := setupStageTest(t)
	_, err := db.DB.Exec(`UPDATE resources SET media_type = 'movie', year = 0, raw_title = ?, title = ? WHERE id = ?`,
		"年会不能停2 TC1080P 高清版 百度网盘", "年会不能停2 TC1080P 高清版 百度网盘", resID)
	if err != nil {
		t.Fatal(err)
	}
	fake.shareFiles = []drives.ShareFile{
		{ID: "dd175d5aed5c47ae974a298abacd75a6", Name: "年2.mp4", Size: 1844740292, Path: "年2/年2.mp4", ParentID: "dir_nian2"},
	}
	// temp 中预先存在上一次任务遗留的无关文件
	fake.files["d_temp"] = []drives.DriveFile{
		{ID: "f3fa2425f8ae426d86e950469e05303d", Name: "绝命毒师电影续命之徒.El.Camino.A.Breaking.Bad.Movie.mp4", Size: 3230608148},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/movie/1541125":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 1541125, "title": "年会不能停！2", "original_title": "年会不能停！2",
				"release_date": "2026-02-01", "vote_average": 8.0,
			})
		case strings.HasPrefix(r.URL.Path, "/search/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	defer srv.Close()
	metadata.SetTMDBBaseURL(srv.URL)

	j, err := EnqueueJob("download", resID, accID, map[string]any{
		"mediaType":   "movie",
		"manualTitle": "年会不能停！2",
		"tmdbId":      1541125,
		"chosenFile": map[string]any{
			"id": "dd175d5aed5c47ae974a298abacd75a6", "name": "年2.mp4", "size": 1844740292,
		},
		"confirmed": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ExecuteJob(j); err != nil {
		t.Fatalf("手动元数据转存执行失败: %v", err)
	}
	got, err := GetJob(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.TargetPath == nil || !strings.Contains(*got.TargetPath, "PanShelve/movies/年会不能停！2 (2026)/") {
		t.Fatalf("未按手动确认的 TMDB 元数据归位: %v", got.TargetPath)
	}
	cp := loadCheckpoint(got.Payload)
	if cp.Selection == nil || cp.Selection.TmdbID != 1541125 || cp.Selection.ManualTitle != "年会不能停！2" {
		t.Fatalf("手动元数据未写入检查点: %+v", cp.Selection)
	}
	if cp.OrgInput == nil || !cp.OrgInput.TmdbOK || cp.OrgInput.TmdbID != 1541125 {
		t.Fatalf("刮削阶段未使用手动确认 TMDB ID: %+v", cp.OrgInput)
	}
	// 旧遗留文件不能出现在 d_movies 目录中
	for _, f := range fake.files["d_movies"] {
		if strings.Contains(f.Name, "绝命毒师") {
			t.Fatalf("误把 temp 中的旧文件归位: %+v", f)
		}
	}
}
