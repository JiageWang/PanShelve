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

func TestBuildOrganizeInputUsesTMDBOnly(t *testing.T) {
	setupQueueTest(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/search/tv"):
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{
				{"id": 1396, "name": "绝命毒师", "original_name": "Breaking Bad", "vote_average": 9.5, "first_air_date": "2008-01-20"},
			}})
		case strings.Contains(r.URL.Path, "/tv/1396/season/2"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"season_number": 2, "name": "第二季", "episodes": []map[string]any{{"episode_number": 1, "name": "Seven Thirty-Seven"}},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{}})
		}
	}))
	defer srv.Close()
	metadata.SetTMDBBaseURL(srv.URL)
	defer metadata.SetTMDBBaseURL("")

	s := db.DefaultSettings()
	s.TMDB.APIKey = "test-key"
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.SaveSettings(db.DefaultSettings()) }()

	res := &sources.Resource{
		Title: "绝命毒师", RawTitle: "绝命毒师 Breaking Bad S02E01 1080p", MediaType: models.TV,
	}
	in := buildOrganizeInput(res, "Breaking.Bad.S02E01.1080p.BluRay.mkv", ".mkv")
	if !in.TmdbOK || in.Title != "绝命毒师" || in.OriginalName != "Breaking Bad" || in.Year != 2008 || in.TmdbID != 1396 {
		t.Fatalf("TMDB 元数据未生效: %+v", in)
	}
	if in.Season != 2 || in.Episode != 1 || in.SeasonName != "第二季" || in.EpisodeTitle != "Seven Thirty-Seven" {
		t.Fatalf("季集元数据未生效: %+v", in)
	}
	dirs, file := mustRemotePath(t, in)
	if strings.Join(dirs, "/") != "绝命毒师 (2008)/Season 02" || file != "绝命毒师.1080p.S02E01.mkv" {
		t.Fatalf("默认归位路径不符: dirs=%+v file=%s", dirs, file)
	}
}

func TestBuildOrganizeInputSkipsWhenTMDBUnavailable(t *testing.T) {
	setupQueueTest(t)
	s := db.DefaultSettings()
	s.TMDB.APIKey = ""
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.SaveSettings(db.DefaultSettings()) }()

	in := buildOrganizeInput(&sources.Resource{
		Title: "阿凡达", RawTitle: "阿凡达 2009 2160p REMUX", MediaType: models.Movie,
	}, "Avatar.2009.2160p.mkv", ".mkv")
	if in.TmdbOK {
		t.Fatal("未配置 TMDB Key 时不应标记为已获取权威元数据")
	}
	org := &fakeOrganizer{}
	acct := &drives.Account{Type: drives.Quark}
	folders := drives.HubFolders{Root: "root", Movie: "movie_dir", TV: "tv_dir", Temp: "temp_dir"}
	remote := &drives.DriveFile{ID: "fid1", Name: "Avatar.2009.2160p.mkv"}
	got := organizeRemoteFile(org, acct, folders, remote, in)
	if org.renamed != "" || org.movedTo != "" || got != "夸克网盘/PanShelve/temp/Avatar.2009.2160p.mkv" {
		t.Fatalf("无 TMDB 元数据时不应归位/重命名: renamed=%s movedTo=%s path=%s", org.renamed, org.movedTo, got)
	}
}

func mustRemotePath(t *testing.T, in metadata.OrganizeInput) ([]string, string) {
	t.Helper()
	dirs, file, err := metadata.BuildRemotePath(in)
	if err != nil {
		t.Fatal(err)
	}
	return dirs, file
}
