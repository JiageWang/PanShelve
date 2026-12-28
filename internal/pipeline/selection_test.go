package pipeline

import (
	"fmt"
	"strings"
	"testing"

	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/metadata"
	"panshelve/internal/models"
	"panshelve/internal/sources"
)

func TestDetectSeasonEpisode(t *testing.T) {
	cases := []struct {
		name, path string
		season, ep int
	}{
		{"Show.S02E03.2160p.mkv", "", 2, 3},
		{"Show.S02E03.2160p.mkv", "/剧集/Show/Season 01/", 2, 3}, // 文件名优先
		{"E02.1080p.mkv", "/Show/Season 01/", 1, 2},
		{"第2季第5集.mkv", "", 2, 5},
		{"Show.S03.2160p.mkv", "", 3, 0},
		{"Movie.2024.2160p.mkv", "", 0, 0},
	}
	for _, c := range cases {
		s, e := detectSeasonEpisode(c.name, c.path)
		if s != c.season || e != c.ep {
			t.Fatalf("detectSeasonEpisode(%q, %q) = (%d,%d), want (%d,%d)", c.name, c.path, s, e, c.season, c.ep)
		}
	}
}

func tvShareFixture() *drives.ShareInfo {
	return &drives.ShareInfo{
		Drive: drives.Quark, Files: []drives.ShareFile{
			{ID: "s1e1_1080", Name: "Show.S01E01.1080p.WEB-DL.mkv", Size: 4 << 30, Path: "/Show/S01/"},
			{ID: "s1e1_2160", Name: "Show.S01E01.2160p.REMUX.mkv", Size: 22 << 30, Path: "/Show/S01/"},
			{ID: "s1e2", Name: "Show.S01E02.2160p.REMUX.mkv", Size: 20 << 30, Path: "/Show/S01/"},
			{ID: "s2e1", Name: "Show.S02E01.2160p.REMUX.mkv", Size: 21 << 30, Path: "/Show/S02/"},
			{ID: "s2e2", Name: "Show.S02E02.2160p.REMUX.mkv", Size: 19 << 30, Path: "/Show/S02/"},
			{ID: "sample", Name: "sample.mkv", Size: 100 << 20, Path: "/Show/"},
		},
	}
}

func TestGroupTVSeasonsAndSelection(t *testing.T) {
	setupQueueTest(t)
	res := &sources.Resource{Title: "测试剧集", MediaType: models.TV, Year: 2024}
	groups := groupTVSeasons(tvShareFixture().Files, res)
	if len(groups) != 2 {
		t.Fatalf("应识别 2 季，实际 %d: %+v", len(groups), groups)
	}
	if groups[0].Season != 1 || groups[0].SlotCount != 2 || groups[0].TotalSize <= 0 {
		t.Fatalf("第 1 季槽位异常: %+v", groups[0])
	}
	if groups[0].Slots[0].Best.ID != "s1e1_2160" || len(groups[0].Slots[0].Candidates) != 2 {
		t.Fatalf("同集多版本未择优: %+v", groups[0].Slots[0])
	}
	if groups[1].Season != 2 || groups[1].SlotCount != 2 {
		t.Fatalf("第 2 季槽位异常: %+v", groups[1])
	}
	if !strings.Contains(groups[0].FullPath, "Season 01") || !strings.Contains(groups[1].FullPath, "Season 02") {
		t.Fatalf("季目录预览异常: %s / %s", groups[0].FullPath, groups[1].FullPath)
	}

	info := tvShareFixture()
	if got := selectTransferFiles(info, res, TransferSelection{MediaType: "tv", AllSeasons: true}); len(got) != 4 {
		t.Fatalf("全季应转存 4 个择优文件，实际 %d: %+v", len(got), got)
	}
	if got := selectTransferFiles(info, res, TransferSelection{MediaType: "tv", Seasons: []int{2}}); len(got) != 2 ||
		got[0].ID != "s2e1" || got[1].ID != "s2e2" {
		t.Fatalf("按第 2 季选择异常: %+v", got)
	}
	if got := selectTransferFiles(info, res, TransferSelection{MediaType: "tv", SelectedFileIDs: []string{"s1e1_1080"}}); len(got) != 1 ||
		got[0].ID != "s1e1_1080" {
		t.Fatalf("季内指定版本异常: %+v", got)
	}
}

func TestPreviewJobTypeOverrideAndSeasons(t *testing.T) {
	fake, accID, resID := setupStageTest(t)
	fake.shareFiles = tvShareFixture().Files
	pv, err := PreviewJob(resID, accID, &TransferSelection{MediaType: "tv", AllSeasons: true})
	if err != nil {
		t.Fatal(err)
	}
	if pv.MediaType != "tv" || pv.SuggestedMediaType != "movie" || !pv.NeedConfirm {
		t.Fatalf("类型覆盖后预览异常: type=%s suggested=%s confirm=%v", pv.MediaType, pv.SuggestedMediaType, pv.NeedConfirm)
	}
	if len(pv.Seasons) != 2 || pv.Seasons[0].SlotCount != 2 || pv.Seasons[1].SlotCount != 2 {
		t.Fatalf("预览季分组异常: %+v", pv.Seasons)
	}
	if !strings.Contains(pv.Plan.FullPath, "PanShelve/tv/") {
		t.Fatalf("剧集目标目录异常: %s", pv.Plan.FullPath)
	}
}

// batchFakeAdapter 在 stageFakeAdapter 基础上支持批量 SaveToDrive，为每个分享文件生成独立落地文件。
type batchFakeAdapter struct {
	*stageFakeAdapter
	lastSavedIDs []string
}

func (f *batchFakeAdapter) EnsureFolder(name, parentID string, _ drives.Credentials) (string, error) {
	for _, item := range f.files[parentID] {
		if item.IsDir && strings.EqualFold(item.Name, name) {
			return item.ID, nil
		}
	}
	id := "d_" + parentID + "_" + name
	f.files[parentID] = append(f.files[parentID], drives.DriveFile{ID: id, Name: name, IsDir: true})
	f.files[id] = []drives.DriveFile{}
	return id, nil
}

func (f *batchFakeAdapter) SaveToDrive(_ *drives.ShareInfo, fileIDs []string, targetDir string, _ drives.Credentials) (*drives.SaveResult, error) {
	f.saveCalls++
	f.lastSavedIDs = append([]string{}, fileIDs...)
	saved := make([]string, 0, len(fileIDs))
	for i, id := range fileIDs {
		name := id + ".mkv"
		size := int64(4096)
		for _, sf := range f.shareFiles {
			if sf.ID == id {
				name, size = sf.Name, sf.Size
				break
			}
		}
		remoteID := fmt.Sprintf("my_%d_%s", i, id)
		f.files[targetDir] = append(f.files[targetDir], drives.DriveFile{ID: remoteID, Name: name, Size: size})
		saved = append(saved, remoteID)
	}
	return &drives.SaveResult{SavedIDs: saved, TargetDir: targetDir}, nil
}

func TestExecuteBatchJobAllSeasonsOrganizesBySeason(t *testing.T) {
	base, accID, resID := setupStageTest(t)
	fake := &batchFakeAdapter{stageFakeAdapter: base}
	registry := drives.AllAdapters()
	registry[drives.Quark] = fake
	t.Cleanup(func() { registry[drives.Quark] = base })
	fake.shareFiles = []drives.ShareFile{
		{ID: "s1e1", Name: "摩登时代.S01E01.2160p.mkv", Size: 8 << 30},
		{ID: "s1e2", Name: "摩登时代.S01E02.2160p.mkv", Size: 9 << 30},
		{ID: "s2e1", Name: "摩登时代.S02E01.2160p.mkv", Size: 10 << 30},
	}
	_, err := db.DB.Exec(`UPDATE resources SET media_type = 'tv', year = 1936 WHERE id = ?`, resID)
	if err != nil {
		t.Fatal(err)
	}

	j, err := EnqueueJob("download", resID, accID, map[string]any{
		"mediaType": "tv", "allSeasons": true,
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
	if got.Status != "completed" || cp.Stage != StageCompleted || len(cp.Items) != 3 {
		t.Fatalf("批量任务未完成: status=%s stage=%s items=%d", got.Status, cp.Stage, len(cp.Items))
	}
	if fake.saveCalls != 1 || len(fake.lastSavedIDs) != 3 {
		t.Fatalf("应一次批量转存全部 3 集: saveCalls=%d ids=%v", fake.saveCalls, fake.lastSavedIDs)
	}
	paths := map[string]bool{}
	for _, it := range cp.Items {
		if !it.Done || it.OrgInput == nil || !it.OrgInput.TmdbOK {
			t.Fatalf("单集检查点不完整: %+v", it)
		}
		paths[it.CloudPath] = true
	}
	if !paths["夸克网盘/PanShelve/tv/摩登时代 (1936)/Season 01/摩登时代.2160p.S01E01.mkv"] ||
		!paths["夸克网盘/PanShelve/tv/摩登时代 (1936)/Season 01/摩登时代.2160p.S01E02.mkv"] ||
		!paths["夸克网盘/PanShelve/tv/摩登时代 (1936)/Season 02/摩登时代.2160p.S02E01.mkv"] {
		t.Fatalf("按季归位路径异常: %v", paths)
	}
	// sidecar 应按季目录写入一次（同目录两集不重复覆盖）
	if metadata.SidecarName == "" || fake.moveCalls != 3 {
		t.Fatalf("归位移动次数异常: %d", fake.moveCalls)
	}
	// 删除批量任务时应同时清理两个季目录与全部落地文件
	before := len(fake.deleteCalls)
	if err := DeleteJob(j.ID); err != nil {
		t.Fatal(err)
	}
	if len(fake.deleteCalls)-before < 4 {
		t.Fatalf("批量任务删除未覆盖全部季目录与文件: 新增删除 %d 项", len(fake.deleteCalls)-before)
	}
}
