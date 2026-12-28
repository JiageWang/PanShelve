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

func TestOrganizeRemoteFileWithSidecarReturnsFolder(t *testing.T) {
	setupQueueTest(t)
	org := &fakeOrganizer{}
	acct := &drives.Account{Type: drives.Quark}
	folders := drives.HubFolders{Root: "root", Movie: "movie_dir", TV: "tv_dir", Temp: "temp_dir"}
	remote := &drives.DriveFile{ID: "fid1", Name: "raw.mkv"}
	in := metadata.OrganizeInput{
		MediaType: models.Movie, Title: "沙丘", Year: 2021, TmdbID: 438631, TmdbOK: true,
		Overview: "保罗·厄崔迪", PosterPath: "/dune.jpg", Rating: 8.1,
		Tags: models.MediaTags{Resolution: "2160p"}, Extension: ".mkv",
	}
	cloudPath, folderID := organizeRemoteFileWithSidecar(org, acct, folders, remote, in)
	if folderID != "dir_沙丘 (2021)" || org.movedTo != folderID {
		t.Fatalf("未返回归位目录 ID: folderID=%q movedTo=%q", folderID, org.movedTo)
	}
	if !strings.Contains(cloudPath, "/movies/沙丘 (2021)/") {
		t.Fatalf("归位路径不正确: %s", cloudPath)
	}
	s := metadata.SidecarFromOrganizeInput(in, "movie")
	b, err := metadata.EncodeSidecar(s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := metadata.DecodeSidecar(b)
	if err != nil || !got.Valid() || got.Overview != "保罗·厄崔迪" || got.PosterPath != "/dune.jpg" || got.Rating != 8.1 {
		t.Fatalf("归位元数据 sidecar 内容不完整: %+v %v", got, err)
	}
}

func TestBuildOrganizeInputCarriesTMDBDetails(t *testing.T) {
	setupQueueTest(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{
			{"id": 438631, "title": "沙丘 2021", "original_title": "Dune", "overview": "沙漠星球",
				"poster_path": "/dune.jpg", "vote_average": 8.1, "release_date": "2021-10-22"},
		}})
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

	in := buildOrganizeInput(&sources.Resource{
		Title: "沙丘", RawTitle: "沙丘 2021 2160p", MediaType: models.Movie,
	}, "Dune.2021.2160p.mkv", ".mkv")
	if !in.TmdbOK || in.Overview != "沙漠星球" || in.PosterPath != "/dune.jpg" || in.Rating != 8.1 {
		t.Fatalf("TMDB 详情未带入归位输入: %+v", in)
	}
}
