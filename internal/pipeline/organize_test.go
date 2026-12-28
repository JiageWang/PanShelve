package pipeline

import (
	"errors"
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

type faultOrganizer struct {
	renameErr  error
	moveErr    error
	listFiles  []drives.DriveFile
	listByDir  map[string][]drives.DriveFile
	renameIDs  []string
	renamedTo  []string
	moveIDs    []string
	moveCalls  int
	folderName string
}

func (f *faultOrganizer) EnsureFolder(name, _ string, _ drives.Credentials) (string, error) {
	f.folderName = name
	return "dir_" + name, nil
}
func (f *faultOrganizer) RenameFile(id, newName string, _ drives.Credentials) error {
	f.renameIDs = append(f.renameIDs, id)
	f.renamedTo = append(f.renamedTo, newName)
	return f.renameErr
}
func (f *faultOrganizer) MoveFile(id, _ string, _ drives.Credentials) error {
	f.moveIDs = append(f.moveIDs, id)
	f.moveCalls++
	return f.moveErr
}
func (f *faultOrganizer) ListFiles(dir string, _ drives.Credentials) ([]drives.DriveFile, error) {
	if f.listByDir != nil {
		if files, ok := f.listByDir[dir]; ok {
			return files, nil
		}
		return nil, nil
	}
	return f.listFiles, nil
}

// 重命名失败时不得继续移动原名文件到季目录，且必须返回错误供断点恢复重试。
func TestOrganizeRemoteFileDoesNotMoveWhenRenameFails(t *testing.T) {
	setupQueueTest(t)
	org := &faultOrganizer{renameErr: errors.New("夸克接口返回 HTTP 404：illegal text")}
	acct := &drives.Account{Type: drives.Quark}
	folders := drives.HubFolders{Root: "root", Movie: "movie_dir", TV: "tv_dir", Temp: "temp_dir"}
	remote := &drives.DriveFile{ID: "fid-e04", Name: "S08E04.2011.2160p.UHD.BluRay.HDR.mkv", Size: 12345}
	in := metadata.OrganizeInput{
		MediaType: models.TV, Title: "权力的游戏", Year: 2011, Season: 8, Episode: 4, TmdbOK: true,
		Tags: models.MediaTags{Resolution: "2160p"}, Extension: ".mkv",
	}
	cloudPath, folderID, err := organizeRemoteFileWithResult(org, acct, folders, remote, in)
	if err == nil {
		t.Fatal("重命名失败必须返回错误")
	}
	if org.moveCalls != 0 {
		t.Fatalf("重命名失败后不应移动原名文件: moveCalls=%d", org.moveCalls)
	}
	if folderID != "" || cloudPath == "" || cloudPath == "夸克网盘/PanShelve/tv/权力的游戏 (2011)/Season 08/权力的游戏.2160p.S08E04.mkv" {
		t.Fatalf("失败时应留在 temp 且不返回已归位路径: path=%s folderID=%s", cloudPath, folderID)
	}
}

// 历史重命名失败残留：季目录里已有同体积原名文件时，断点恢复应就地补重命名自愈。
func TestOrganizeRemoteFileSelfHealsUnrenamedFileInTargetDir(t *testing.T) {
	setupQueueTest(t)
	org := &faultOrganizer{listFiles: []drives.DriveFile{
		{ID: "fid-e04", Name: "S08E04.2011.2160p.UHD.BluRay.HDR.AAC7.1.AV1.2Audio-Bxar.mkv", Size: 12345},
	}}
	acct := &drives.Account{Type: drives.Quark}
	folders := drives.HubFolders{Root: "root", Movie: "movie_dir", TV: "tv_dir", Temp: "temp_dir"}
	remote := &drives.DriveFile{ID: "fid-e04", Name: "S08E04.2011.2160p.UHD.BluRay.HDR.AAC7.1.AV1.2Audio-Bxar.mkv", Size: 12345}
	in := metadata.OrganizeInput{
		MediaType: models.TV, Title: "权力的游戏", Year: 2011, Season: 8, Episode: 4, TmdbOK: true,
		Tags: models.MediaTags{Resolution: "2160p"}, Extension: ".mkv",
	}
	cloudPath, folderID, err := organizeRemoteFileWithResult(org, acct, folders, remote, in)
	if err != nil {
		t.Fatalf("应自愈成功: %v", err)
	}
	if len(org.renamedTo) != 1 || org.renamedTo[0] != "权力的游戏.2160p.S08E04.mkv" || org.renameIDs[0] != "fid-e04" {
		t.Fatalf("未对已归位文件就地补重命名: ids=%v names=%v", org.renameIDs, org.renamedTo)
	}
	if org.moveCalls != 0 {
		t.Fatalf("文件已在目标目录，不应重复移动: %d", org.moveCalls)
	}
	if cloudPath != "夸克网盘/PanShelve/tv/权力的游戏 (2011)/Season 08/权力的游戏.2160p.S08E04.mkv" || folderID == "" {
		t.Fatalf("返回路径异常: %s / %s", cloudPath, folderID)
	}
}

// 重复转存导致 temp 内已有同名同体积的规范命名文件时，应直接归位那份，
// 而不是对重复副本重命名（夸克会因「存在同名文件」持续返回 HTTP 400）。
func TestOrganizeRemoteFileAdoptsExistingTempDuplicate(t *testing.T) {
	setupQueueTest(t)
	const want = "权力的游戏.2160p.S05E04.mkv"
	const size = int64(2338083679)
	org := &faultOrganizer{
		renameErr: errors.New("夸克接口返回 HTTP 400：file is doloading[存在同名文件]"),
		listByDir: map[string][]drives.DriveFile{
			"temp_dir": {{ID: "fid-done", Name: want, Size: size}},
		},
	}
	acct := &drives.Account{Type: drives.Quark}
	folders := drives.HubFolders{Root: "root", Movie: "movie_dir", TV: "tv_dir", Temp: "temp_dir"}
	remote := &drives.DriveFile{ID: "fid-dup", Name: "S05E04.2011.2160p.UHD.BluRay.HDR.AAC7.1.AV1.2Audio-Bxar.mkv", Size: size}
	in := metadata.OrganizeInput{
		MediaType: models.TV, Title: "权力的游戏", Year: 2011, Season: 5, Episode: 4, TmdbOK: true,
		Tags: models.MediaTags{Resolution: "2160p"}, Extension: ".mkv",
	}
	cloudPath, folderID, err := organizeRemoteFileWithResult(org, acct, folders, remote, in)
	if err != nil {
		t.Fatalf("应直接归位 temp 中已规范命名的文件: %v", err)
	}
	if len(org.renameIDs) != 0 {
		t.Fatalf("不应重命名重复副本: %v", org.renameIDs)
	}
	if len(org.moveIDs) != 1 || org.moveIDs[0] != "fid-done" || org.moveCalls != 1 {
		t.Fatalf("应移动已规范命名的文件: ids=%v calls=%d", org.moveIDs, org.moveCalls)
	}
	if cloudPath != "夸克网盘/PanShelve/tv/权力的游戏 (2011)/Season 05/"+want || folderID == "" {
		t.Fatalf("归位路径错误: %s / %s", cloudPath, folderID)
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
