package metadata

import (
	"strings"
	"testing"

	"panshelve/internal/db"
	"panshelve/internal/models"
)

func TestBuildRemoteFileNameAndFolders(t *testing.T) {
	in := OrganizeInput{
		MediaType: models.Movie, Title: "沙丘2", Year: 2024, TmdbID: 693134,
		Tags:      models.MediaTags{Resolution: "2160p", Source: "BluRay", Codec: "H.265", Audio: "DTS-HD MA"},
		Extension: ".mkv",
	}
	name := BuildRemoteFileName(in)
	if !strings.Contains(name, "沙丘2") || !strings.Contains(name, "2024") || !strings.Contains(name, "2160p") ||
		!strings.Contains(name, "BluRay") || !strings.HasSuffix(name, ".mkv") {
		t.Fatalf("电影标准文件名不符合预期: %s", name)
	}
	dirs := BuildRemoteFolderNames(in)
	if strings.Join(dirs, "/") != "沙丘2 (2024)" {
		t.Fatalf("电影目录不符合 Jellyfin 规范: %+v", dirs)
	}

	in.MediaType = models.TV
	in.Title = "怪奇物语"
	in.Season, in.Episode = 1, 3
	name = BuildRemoteFileName(in)
	if !strings.Contains(name, "怪奇物语") || !strings.Contains(name, "S01E03") || !strings.Contains(name, "2160p") ||
		!strings.Contains(name, "2024") {
		t.Fatalf("剧集标准文件名不符合预期: %s", name)
	}
	dirs = BuildRemoteFolderNames(in)
	if strings.Join(dirs, "/") != "怪奇物语 (2024)/Season 01" {
		t.Fatalf("剧集季目录不符合 Jellyfin 规范: %+v", dirs)
	}
}

func TestBuildRemotePathUsesConfiguredTemplate(t *testing.T) {
	orig := db.GetSettings()
	t.Cleanup(func() { _ = db.SaveSettings(orig) })

	s := orig
	s.Naming.Movie = "我的电影/{title} ({year})/{title} - {resolution} [{source}]"
	s.Naming.TV = "剧集/{title}/S{season:02d}/{title} - S{season:02d}E{episode:02d} [{resolution}]"
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}

	dirs, name, err := BuildRemotePath(OrganizeInput{
		MediaType: models.Movie, Title: "沙丘2", Year: 2024, TmdbID: 693134,
		Tags: models.MediaTags{Resolution: "2160p", Source: "BluRay"}, Extension: ".mkv",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(dirs, "/") != "沙丘2 (2024)" || name != "沙丘2 - 2160p [BluRay].mkv" {
		t.Fatalf("电影文件名模板未生效或目录偏离 Jellyfin 规范: dirs=%+v name=%s", dirs, name)
	}

	dirs, name, err = BuildRemotePath(OrganizeInput{
		MediaType: models.TV, Title: "怪奇物语", Year: 2016, Season: 2, Episode: 3,
		Tags: models.MediaTags{Resolution: "1080p"}, Extension: ".mp4",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(dirs, "/") != "怪奇物语 (2016)/Season 02" || name != "怪奇物语 - S02E03 [1080p].mp4" {
		t.Fatalf("剧集文件名模板未生效或目录偏离 Jellyfin 规范: dirs=%+v name=%s", dirs, name)
	}
}

func TestRenderNamingTemplateCleansEmptyTagsAndPrefix(t *testing.T) {
	dirs, name := RenderNamingTemplate(models.Movie,
		"CloudMediaHub/movies/{title} ({year}) [{tmdbId}]/{title} ({year}) [{resolution}]",
		OrganizeInput{MediaType: models.Movie, Title: "摩登时代", Tags: models.MediaTags{}, Extension: ".mkv"})
	if strings.Join(dirs, "/") != "摩登时代" || name != "摩登时代.mkv" {
		t.Fatalf("空标签/前缀清理异常: dirs=%+v name=%s", dirs, name)
	}
}

func TestJellyfinFolderDirsDecoupledFromTemplate(t *testing.T) {
	dirs, name := RenderNamingTemplate(models.TV, "{title}.{resolution}.S{season:02d}E{episode:02d}",
		OrganizeInput{MediaType: models.TV, Title: "绝命毒师", Year: 2008, Season: 2, Episode: 1,
			Tags: models.MediaTags{Resolution: "2160p"}, Extension: ".mkv"})
	if strings.Join(dirs, "/") != "绝命毒师 (2008)/Season 02" || name != "绝命毒师.2160p.S02E01.mkv" {
		t.Fatalf("剧集目录/文件名解耦异常: dirs=%+v name=%s", dirs, name)
	}
	dirs, name = RenderNamingTemplate(models.Movie, "{title}.{year}.{resolution}",
		OrganizeInput{MediaType: models.Movie, Title: "阿凡达", Year: 2009,
			Tags: models.MediaTags{Resolution: "1080p"}, Extension: ".mkv"})
	if strings.Join(dirs, "/") != "阿凡达 (2009)" || name != "阿凡达.2009.1080p.mkv" {
		t.Fatalf("电影目录/文件名解耦异常: dirs=%+v name=%s", dirs, name)
	}
}
