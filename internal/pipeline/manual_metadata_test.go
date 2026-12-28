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
	"panshelve/internal/models"
	"panshelve/internal/sources"
)

func TestManualTitleAndTmdbIdOverrideBuildOrganizeInput(t *testing.T) {
	setupQueueTest(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/movie/999":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 999, "title": "沙丘2", "original_title": "Dune: Part Two",
				"release_date": "2024-03-01", "overview": "manual confirmed", "vote_average": 8.2,
			})
		case strings.HasPrefix(r.URL.Path, "/search/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	defer srv.Close()
	metadata.SetTMDBBaseURL(srv.URL)
	defer metadata.SetTMDBBaseURL("")
	s := db.GetSettings()
	s.TMDB.APIKey = "test-key"
	defer func() { _ = db.SaveSettings(s) }()
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}

	res := &sources.Resource{Title: "无法识别的网盘标题XYZ", RawTitle: "无法识别的网盘标题XYZ", MediaType: models.Movie}
	auto := buildOrganizeInput(res, "unknown.title.2160p.mkv", ".mkv")
	if auto.TmdbOK {
		t.Fatalf("无匹配时不应自动命中 TMDB: %+v", auto)
	}
	manual := buildOrganizeInput(res, "unknown.title.2160p.mkv", ".mkv", &TransferSelection{
		ManualTitle: "沙丘2", TmdbID: 999,
	})
	if !manual.TmdbOK || manual.TmdbID != 999 || manual.Title != "沙丘2" || manual.Year != 2024 {
		t.Fatalf("手动确认的 TMDB 元数据未生效: %+v", manual)
	}
	dirs, _, err := metadata.BuildRemotePath(manual)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(dirs, "/") != "沙丘2 (2024)" {
		t.Fatalf("归位目录未使用手动确认元数据: %+v", dirs)
	}
}

func TestPreviewJobManualMetadataOverride(t *testing.T) {
	fake, accID, resID := setupStageTest(t)
	_, err := db.DB.Exec(`UPDATE resources SET media_type = 'movie', year = 0, raw_title = ?, title = ? WHERE id = ?`,
		"神秘文件名ABCD 2160p", "神秘文件名ABCD", resID)
	if err != nil {
		t.Fatal(err)
	}
	fake.shareFiles = []drives.ShareFile{
		{ID: "f1", Name: "神秘文件名ABCD.2160p.mkv", Size: 20 << 30},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/movie/777":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 777, "title": "Manual Movie", "original_title": "Manual Movie",
				"release_date": "2019-05-10", "vote_average": 7.9,
			})
		case strings.HasPrefix(r.URL.Path, "/search/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	defer srv.Close()
	metadata.SetTMDBBaseURL(srv.URL)

	pvAuto, err := PreviewJob(resID, accID)
	if err != nil {
		t.Fatal(err)
	}
	if pvAuto.Plan.TmdbOK || !pvAuto.NeedConfirm {
		t.Fatalf("未命中元数据时应拦截并要求确认: tmdbOK=%v needConfirm=%v", pvAuto.Plan.TmdbOK, pvAuto.NeedConfirm)
	}

	pvManual, err := PreviewJob(resID, accID, &TransferSelection{ManualTitle: "Manual Movie", TmdbID: 777})
	if err != nil {
		t.Fatal(err)
	}
	if !pvManual.Plan.TmdbOK || pvManual.Plan.Title != "Manual Movie" || pvManual.Plan.Year != 2019 ||
		!strings.Contains(pvManual.Plan.FullPath, "Manual Movie (2019)/") {
		t.Fatalf("手动确认后预览路径未刷新: %+v", pvManual.Plan)
	}
	if pvManual.TmdbID != 777 || pvManual.ManualTitle != "Manual Movie" {
		t.Fatalf("预览未回显手动元数据: id=%d title=%s", pvManual.TmdbID, pvManual.ManualTitle)
	}
}

func TestSelectionFromPayloadManualFields(t *testing.T) {
	sel := selectionFromPayload(map[string]any{
		"mediaType": "tv", "manualTitle": "手动标题", "tmdbId": float64(42),
	}, models.Movie)
	if sel.ManualTitle != "手动标题" || sel.TmdbID != 42 || sel.MediaType != "tv" {
		t.Fatalf("payload 手动元数据解析异常: %+v", sel)
	}
}
