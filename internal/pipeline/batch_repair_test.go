package pipeline

import (
	"testing"

	"panshelve/internal/drives"
	"panshelve/internal/metadata"
	"panshelve/internal/models"
	"panshelve/internal/sources"
)

// 断点恢复时，若检查点已标记完成但网盘内仍是原始文件名（历史重命名失败残留），应就地补重命名。
func TestExecuteBatchJobRepairsDoneItemWithUnrenamedCloudFile(t *testing.T) {
	fake, accID, _ := setupStageTest(t)
	account, err := drives.GetAccount(accID, true)
	if err != nil {
		t.Fatal(err)
	}
	folders := drives.HubFolders{Root: "d_hub", Movie: "d_movies", TV: "d_tv", Temp: "d_temp"}
	origName := "S08E04.2011.2160p.UHD.BluRay.HDR.AAC7.1.AV1.2Audio-Bxar.mkv"
	expected := "权力的游戏.2160p.S08E04.mkv"
	fake.files["dir_Season 08"] = []drives.DriveFile{
		{ID: "fid-e04", Name: origName, Size: 1917226994},
	}
	orgInput := metadata.OrganizeInput{
		MediaType: models.TV, Title: "权力的游戏", Year: 2011, Season: 8, Episode: 4, TmdbOK: true,
		Tags: models.MediaTags{Resolution: "2160p"}, Extension: ".mkv",
	}
	chosen := drives.ShareFile{ID: "share-e04", Name: origName, Size: 1917226994}
	cp := &JobCheckpoint{
		Stage: StageRenaming,
		Items: []CheckpointItem{{
			Chosen:     chosen,
			RemoteFile: &drives.DriveFile{ID: "fid-e04", Name: origName, Size: 1917226994},
			OrgInput:   &orgInput,
			CloudPath:  "夸克网盘/PanShelve/tv/权力的游戏 (2011)/Season 08/" + expected,
			Done:       true,
		}},
	}
	payload := map[string]any{}
	res := &sources.Resource{Title: "权力的游戏", MediaType: models.TV, DriveType: string(drives.Quark)}
	if err := executeBatchJob(Job{ID: 99999, Type: "download"}, payload, cp, res, fake, &account, folders, "d_temp", nil); err != nil {
		t.Fatalf("恢复应成功修复命名: %v", err)
	}
	if fake.renameCalls != 1 || fake.moveCalls != 0 {
		t.Fatalf("应仅就地重命名，不重复移动: rename=%d move=%d", fake.renameCalls, fake.moveCalls)
	}
	if got := fake.files["dir_Season 08"][0].Name; got != expected {
		t.Fatalf("网盘文件名未修复: %s", got)
	}
}
