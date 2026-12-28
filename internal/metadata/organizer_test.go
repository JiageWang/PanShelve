package metadata

import (
	"os"
	"strings"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/db"
	"panshelve/internal/models"
)

func TestMain(m *testing.M) {
	os.Setenv("DATA_DIR", os.TempDir()+"/panshelve_test_data")
	config.Load()
	if err := db.Init(); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func TestJellyfinDirsAndNamingTemplate(t *testing.T) {
	in := OrganizeInput{
		MediaType: models.Movie, Title: "沙丘2: 救世主", Year: 2024, TmdbID: 693134,
		Tags:      models.MediaTags{Resolution: "2160p", Source: "BluRay", Codec: "H.265", Audio: "DTS-HD MA"},
		Extension: ".mkv",
	}
	dirs, fileName := RenderNamingTemplate(in.MediaType, db.DefaultNaming().Movie, in)
	p := strings.Join(append(append([]string{}, dirs...), fileName), "/")
	// Jellyfin 目录 + 默认文件名模板
	if p != "沙丘2 救世主 (2024)/沙丘2 救世主.2024.2160p.mkv" {
		t.Fatalf("电影路径不符合 Jellyfin 目录与默认模板: %s", p)
	}
	if strings.ContainsAny(p, `:?"<>|`) {
		t.Fatalf("路径含非法字符: %s", p)
	}

	in.MediaType = models.TV
	in.Season, in.Episode = 1, 7
	dirs, fileName = RenderNamingTemplate(in.MediaType, db.DefaultNaming().TV, in)
	p = strings.Join(append(append([]string{}, dirs...), fileName), "/")
	if p != "沙丘2 救世主 (2024)/Season 01/沙丘2 救世主.2160p.S01E07.mkv" {
		t.Fatalf("剧集路径不符合 Jellyfin 目录与默认模板: %s", p)
	}
}

func TestRenderTemplate(t *testing.T) {
	got := RenderTemplate("{title} - S{season:02d}E{episode:02d}", map[string]string{
		"title": "测试", "season": "1", "episode": "2",
	})
	if got != "测试 - S01E02" {
		t.Fatalf("模板渲染错误: %s", got)
	}
}
