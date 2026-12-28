package pipeline

import (
	"testing"

	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/metadata"
	"panshelve/internal/models"
)

type fakeOrganizer struct {
	renamed string
	movedTo string
	folders []string
}

func (f *fakeOrganizer) EnsureFolder(name, _ string, _ drives.Credentials) (string, error) {
	f.folders = append(f.folders, name)
	return "dir_" + name, nil
}
func (f *fakeOrganizer) RenameFile(_, newName string, _ drives.Credentials) error {
	f.renamed = newName
	return nil
}
func (f *fakeOrganizer) MoveFile(_, targetDirID string, _ drives.Credentials) error {
	f.movedTo = targetDirID
	return nil
}
func (f *fakeOrganizer) ListFiles(_ string, _ drives.Credentials) ([]drives.DriveFile, error) {
	return nil, nil
}

func TestOrganizeRemoteFileRespectsTemplateAndJellyfinDirs(t *testing.T) {
	setupQueueTest(t)
	orig := db.GetSettings()
	t.Cleanup(func() { _ = db.SaveSettings(orig) })

	s := orig
	s.Naming.Movie = "Custom.{title} [{resolution}]"
	s.Naming.TV = "{title}.{resolution}.S{season:02d}E{episode:02d}"
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}

	org := &fakeOrganizer{}
	acct := &drives.Account{Type: drives.Quark}
	folders := drives.HubFolders{Root: "root", Movie: "movie_dir", TV: "tv_dir", Temp: "temp_dir"}
	remote := &drives.DriveFile{ID: "fid1", Name: "original.mkv"}
	in := metadata.OrganizeInput{
		MediaType: models.Movie, Title: "摩登时代", Year: 1936, TmdbID: 10681, TmdbOK: true,
		Tags: models.MediaTags{Resolution: "1080p"}, Extension: ".mkv",
	}
	got := organizeRemoteFile(org, acct, folders, remote, in)
	if org.renamed != "Custom.摩登时代 [1080p].mkv" {
		t.Fatalf("未按模板重命名: %s", org.renamed)
	}
	if len(org.folders) != 1 || org.folders[0] != "摩登时代 (1936)" {
		t.Fatalf("未按 Jellyfin 规范创建电影目录: %+v", org.folders)
	}
	if org.movedTo != "dir_摩登时代 (1936)" {
		t.Fatalf("未移动到作品目录: %s", org.movedTo)
	}
	if got != "夸克网盘/PanShelve/movies/摩登时代 (1936)/Custom.摩登时代 [1080p].mkv" {
		t.Fatalf("最终路径不符合规范: %s", got)
	}

	// 剧集应创建「剧名 (年份)/Season XX」两层目录，文件名由模板控制
	org2 := &fakeOrganizer{}
	in2 := metadata.OrganizeInput{
		MediaType: models.TV, Title: "绝命毒师", Year: 2008, Season: 2, Episode: 1, TmdbOK: true,
		Tags: models.MediaTags{Resolution: "2160p"}, Extension: ".mkv",
	}
	got2 := organizeRemoteFile(org2, acct, folders, &drives.DriveFile{ID: "fid2", Name: "raw.mkv"}, in2)
	if org2.renamed != "绝命毒师.2160p.S02E01.mkv" {
		t.Fatalf("剧集未按模板重命名: %s", org2.renamed)
	}
	if len(org2.folders) != 2 || org2.folders[0] != "绝命毒师 (2008)" || org2.folders[1] != "Season 02" {
		t.Fatalf("未按 Jellyfin 规范创建剧集两层目录: %+v", org2.folders)
	}
	if org2.movedTo != "dir_Season 02" {
		t.Fatalf("剧集未移动到季目录: %s", org2.movedTo)
	}
	if got2 != "夸克网盘/PanShelve/tv/绝命毒师 (2008)/Season 02/绝命毒师.2160p.S02E01.mkv" {
		t.Fatalf("剧集最终路径不符合规范: %s", got2)
	}
}

func TestOrganizeTitleCandidates(t *testing.T) {
	raw := "名称：刺灯 描述：清冷孤傲的化学工程师楚慈，为报血海深仇…"
	got := organizeTitleCandidates(raw, "刺灯.2024.2160p.mkv", "刺灯", raw)
	if len(got) == 0 || got[0] != "刺灯" {
		t.Fatalf("未提取到干净标题: %+v", got)
	}
	raw2 := "【电影】《沙丘2》2160p 国英双语"
	got2 := organizeTitleCandidates(raw2, "Dune.2024.2160p.mkv", "沙丘2")
	if len(got2) == 0 || got2[0] != "沙丘2" || got2[1] != "电影" {
		t.Fatalf("书名号/方括号提取异常: %+v", got2)
	}
}
