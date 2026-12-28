package pipeline

import (
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/models"
)

func initSelectTestDB(t *testing.T) {
	t.Helper()
	config.C.DataDir = t.TempDir()
	core.InitCrypto()
	if err := db.Init(); err != nil {
		t.Fatalf("初始化数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = db.DB.Close() })
}

func TestPickBestMediaFileScoresAndPicksOne(t *testing.T) {
	initSelectTestDB(t)
	files := []drives.ShareFile{
		{ID: "d1", Name: "电影合集", IsDir: true, Size: 0},
		{ID: "s1", Name: "sample.mkv", Size: 100 * 1024 * 1024},
		{ID: "v1", Name: "Dune.2021.720p.HDTV.mkv", Size: 2 * 1024 * 1024 * 1024},
		{ID: "v2", Name: "Dune.2021.2160p.WEB-DL.HDR.国语中字.mkv", Size: 24 * 1024 * 1024 * 1024},
		{ID: "v3", Name: "Dune.2021.1080p.BluRay.x264.mkv", Size: 12 * 1024 * 1024 * 1024},
		{ID: "v4", Name: "Dune.2021.2160p.枪版.mkv", Size: 30 * 1024 * 1024 * 1024},
	}
	chosen := pickBestMediaFile(files, models.Movie, 2021)
	if chosen.ID != "v2" {
		t.Fatalf("应按画质与体积选出 2160p 版本，实际选中 %s (%s)", chosen.ID, chosen.Name)
	}
}

func TestPickBestMediaFileIgnoresSamples(t *testing.T) {
	initSelectTestDB(t)
	files := []drives.ShareFile{
		{ID: "s1", Name: "预告片.mkv", Size: 300 * 1024 * 1024},
		{ID: "v1", Name: "Interstellar.2014.1080p.BluRay.mkv", Size: 10 * 1024 * 1024 * 1024},
	}
	chosen := pickBestMediaFile(files, models.Movie, 2014)
	if chosen.ID != "v1" {
		t.Fatalf("应排除预告片，实际选中 %s", chosen.ID)
	}
}
