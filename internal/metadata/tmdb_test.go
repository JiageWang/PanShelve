package metadata

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"panshelve/internal/db"
	"panshelve/internal/models"
)

func TestDefaultNaming(t *testing.T) {
	def := db.DefaultNaming()
	dirs, file := RenderNamingTemplate(models.Movie, def.Movie, OrganizeInput{
		MediaType: models.Movie, Title: "阿凡达", Year: 2009,
		Tags: models.MediaTags{Resolution: "1080p"}, Extension: ".mkv",
	})
	if strings.Join(dirs, "/") != "阿凡达 (2009)" || file != "阿凡达.2009.1080p.mkv" {
		t.Fatalf("电影默认模板不符: dirs=%+v file=%s", dirs, file)
	}
	dirs, file = RenderNamingTemplate(models.TV, def.TV, OrganizeInput{
		MediaType: models.TV, Title: "绝命毒师", Year: 2008, Season: 2, Episode: 1,
		Tags: models.MediaTags{Resolution: "2160p"}, Extension: ".mkv",
	})
	if strings.Join(dirs, "/") != "绝命毒师 (2008)/Season 02" || file != "绝命毒师.2160p.S02E01.mkv" {
		t.Fatalf("剧集默认模板不符: dirs=%+v file=%s", dirs, file)
	}
	// 分辨率缺失时不应残留空标签或连续点号
	_, file = RenderNamingTemplate(models.Movie, def.Movie, OrganizeInput{
		MediaType: models.Movie, Title: "阿凡达", Year: 2009, Extension: ".mkv",
	})
	if file != "阿凡达.2009.mkv" {
		t.Fatalf("缺失分辨率的电影文件名存在噪声: %s", file)
	}
	_, file = RenderNamingTemplate(models.TV, def.TV, OrganizeInput{
		MediaType: models.TV, Title: "绝命毒师", Season: 1, Episode: 3, Extension: ".mp4",
	})
	if file != "绝命毒师.S01E03.mp4" {
		t.Fatalf("缺失分辨率的剧集文件名存在噪声: %s", file)
	}
}

func TestSearchTmdbRequiresTitleMatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{
			{"id": 1, "title": "这个杀手不太冷", "original_title": "Léon", "vote_average": 8.5, "release_date": "1994-09-14"},
			{"id": 2, "title": "魔幻时刻", "original_title": "The Magic Hour", "vote_average": 8.0, "release_date": "2008-06-07"},
		}})
	}))
	defer srv.Close()
	SetTMDBBaseURL(srv.URL)
	defer SetTMDBBaseURL("")
	s := db.DefaultSettings()
	s.TMDB.APIKey = "test-key"
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.SaveSettings(db.DefaultSettings()) }()

	got := SearchTmdb("魔幻时刻", "movie", 0)
	if got == nil || got.ID != 2 || got.Title != "魔幻时刻" {
		t.Fatalf("TMDB 命中错误: %+v", got)
	}
	if bad := SearchTmdb("不存在的片名XYZ", "movie", 0); bad != nil {
		t.Fatalf("不相关结果不应命中: %+v", bad)
	}
}

func TestSearchTmdbCandidatesReturnsConfirmableList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{
			{"id": 10, "title": "完全无关", "release_date": "2001-01-01", "vote_average": 5.0},
			{"id": 11, "title": "沙丘2", "original_title": "Dune: Part Two", "release_date": "2024-03-01", "vote_average": 8.2},
		}})
	}))
	defer srv.Close()
	SetTMDBBaseURL(srv.URL)
	defer SetTMDBBaseURL("")
	s := db.DefaultSettings()
	s.TMDB.APIKey = "test-key"
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.SaveSettings(db.DefaultSettings()) }()

	items := SearchTmdbCandidates("沙丘2", "movie", 2024)
	if len(items) != 2 || items[0].ID != 11 {
		t.Fatalf("手动候选应宽松返回并按相关性排序: %+v", items)
	}
}

func TestGetTmdbSeasonReturnsEpisodeNames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"season_number": 1, "name": "第一季",
			"episodes": []map[string]any{
				{"episode_number": 2, "name": "第二集", "air_date": "2008-01-25"},
				{"episode_number": 1, "name": "第一集", "air_date": "2008-01-20"},
			},
		})
	}))
	defer srv.Close()
	SetTMDBBaseURL(srv.URL)
	defer SetTMDBBaseURL("")
	s := db.DefaultSettings()
	s.TMDB.APIKey = "test-key"
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.SaveSettings(db.DefaultSettings()) }()

	got := GetTmdbSeason(1396, 1)
	if got == nil || got.EpisodeCount != 2 {
		t.Fatalf("季元信息错误: %+v", got)
	}
	if len(got.Episodes) != 2 || got.Episodes[0].EpisodeNumber != 2 || got.Episodes[0].Name != "第二集" || got.Episodes[0].AirDate != "2008-01-25" {
		t.Fatalf("应返回集名与首播日期: %+v", got.Episodes)
	}
}
