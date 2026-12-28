package pipeline

import (
	"strings"
	"testing"

	"panshelve/internal/db"
	"panshelve/internal/drives"
)

// 分享中只有音乐/图片等非影视文件时，应给出明确可理解的诊断，而不是泛化的「没有可转存的视频或媒体文件」。
func TestPreviewJobReportsAudioOnlyShare(t *testing.T) {
	fake, accID, resID := setupStageTest(t)
	fake.shareFiles = []drives.ShareFile{
		{ID: "a1", Name: "01. Main Title.m4a", Size: 20 << 20},
		{ID: "a2", Name: "02. Winterfell.m4a", Size: 17 << 20},
		{ID: "img", Name: "cover.jpg", Size: 4 << 20},
	}
	_, err := PreviewJob(resID, accID)
	if err == nil {
		t.Fatal("纯音频分享不应生成影视转存预览")
	}
	if !strings.Contains(err.Error(), "音频") || !strings.Contains(err.Error(), ".m4a") || !strings.Contains(err.Error(), "影视视频") {
		t.Fatalf("错误信息未说明实际文件类型: %v", err)
	}
}

func TestPreviewJobMovieMultipleFilesAndChosenFile(t *testing.T) {
	fake, accID, resID := setupStageTest(t)
	fake.shareFiles = []drives.ShareFile{
		{ID: "fid_480", Name: "摩登时代.1936.480p.WEB-DL.mkv", Size: 1 << 30},
		{ID: "fid_2160", Name: "摩登时代.1936.2160p.REMUX.mkv", Size: 30 << 30},
		{ID: "fid_sample", Name: "sample.mkv", Size: 100 << 20},
		{ID: "fid_nfo", Name: "摩登时代.nfo", Size: 1024},
	}
	pv, err := PreviewJob(resID, accID)
	if err != nil {
		t.Fatal(err)
	}
	if !pv.NeedChoice || pv.NeedConfirm {
		t.Fatalf("电影多视频文件应提示选择，不应要求确认目录: needChoice=%v needConfirm=%v", pv.NeedChoice, pv.NeedConfirm)
	}
	if len(pv.Files) != 3 || pv.RecommendedID != "fid_2160" {
		t.Fatalf("候选视频与推荐项异常: files=%+v recommended=%s", pv.Files, pv.RecommendedID)
	}
	if pv.Plan == nil || strings.Join(pv.Plan.Dirs, "/") != "摩登时代 (1936)" || pv.Plan.FileName != "摩登时代.1936.2160p.mkv" {
		t.Fatalf("电影归位目录/文件名异常: %+v", pv.Plan)
	}

	// 用户手动选择低码率文件时，ExecuteJob 必须只转存该文件，不再自动择优
	j, err := EnqueueJob("download", resID, accID, map[string]any{
		"chosenFile": map[string]any{"id": "fid_480", "name": "摩登时代.1936.480p.WEB-DL.mkv", "size": 1 << 30},
	})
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
	cp := loadCheckpoint(got.Payload)
	if cp.Chosen.ID != "fid_480" {
		t.Fatalf("未按用户选择转存: chosen=%+v", cp.Chosen)
	}
	if fake.saveCalls != 1 {
		t.Fatalf("应仅执行一次转存: saveCalls=%d", fake.saveCalls)
	}
}

func TestPreviewJobTVShowsTwoLevelDirs(t *testing.T) {
	fake, accID, resID := setupStageTest(t)
	// 将资源改为剧集并补充一集分享文件
	_, err := db.DB.Exec(`UPDATE resources SET media_type = 'tv', year = 1936, raw_title = ?, title = ? WHERE id = ?`,
		"摩登时代 S02E01 2160p", "摩登时代", resID)
	if err != nil {
		t.Fatal(err)
	}
	fake.shareFiles = []drives.ShareFile{
		{ID: "tv_1", Name: "Modern.Times.S02E01.2160p.mkv", Size: 8 << 30},
	}
	pv, err := PreviewJob(resID, accID)
	if err != nil {
		t.Fatal(err)
	}
	if !pv.NeedConfirm || pv.NeedChoice {
		t.Fatalf("剧集应要求确认目录结构与文件: needConfirm=%v needChoice=%v", pv.NeedConfirm, pv.NeedChoice)
	}
	if pv.Plan == nil || strings.Join(pv.Plan.Dirs, "/") != "摩登时代 (1936)/Season 02" {
		t.Fatalf("剧集两层目录预览异常: %+v", pv.Plan)
	}
	if !strings.Contains(pv.Plan.FullPath, "PanShelve/tv/摩登时代 (1936)/Season 02/") {
		t.Fatalf("剧集完整路径异常: %s", pv.Plan.FullPath)
	}
}
