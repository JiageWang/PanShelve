package metadata

import (
	"strings"
	"testing"

	"panshelve/internal/models"
)

func TestSidecarEncodeDecodeAndValid(t *testing.T) {
	in := OrganizeInput{
		MediaType: models.Movie, Title: "沙丘", OriginalName: "Dune", Year: 2021,
		TmdbID: 438631, TmdbOK: true, Overview: "保罗·厄崔迪...", PosterPath: "/dune.jpg",
		Rating: 8.1, Tags: models.MediaTags{Resolution: "2160p", Source: "REMUX"},
	}
	s := SidecarFromOrganizeInput(in, "movie")
	b, err := EncodeSidecar(s)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"scraped": true`) || !strings.Contains(string(b), `"tmdbId": 438631`) {
		t.Fatalf("sidecar 内容不完整: %s", string(b))
	}
	got, err := DecodeSidecar(b)
	if err != nil || !got.Valid() {
		t.Fatalf("sidecar 解码或校验失败: %+v %v", got, err)
	}
	if got.Title != "沙丘" || got.Overview != "保罗·厄崔迪..." || got.PosterPath != "/dune.jpg" ||
		got.Rating != 8.1 || got.Resolution != "2160p" || got.Year != 2021 {
		t.Fatalf("sidecar 元数据丢失: %+v", got)
	}

	// 未刮削或空标题的 sidecar 不得作为权威元数据
	in.TmdbOK = false
	unscraped := SidecarFromOrganizeInput(in, "movie")
	if unscraped.Valid() {
		t.Fatal("未刮削的 sidecar 不应标记为有效")
	}
	empty, _ := DecodeSidecar([]byte(`{"scraped":true,"title":""}`))
	if empty.Valid() {
		t.Fatal("缺标题的 sidecar 不应标记为有效")
	}
}

func TestSidecarFromMediaItem(t *testing.T) {
	s := SidecarFromMediaItem(MediaItemSnapshot{
		Category: "tv", Title: "绝命毒师", OriginalName: "Breaking Bad", Year: 2008,
		Overview: "化学老师", PosterPath: "/bb.jpg", Rating: 9.5, TmdbID: 1396, Scraped: true,
	})
	if !s.Valid() || s.ScrapedAt == "" || s.Title != "绝命毒师" || s.Category != "tv" {
		t.Fatalf("从媒体条目构造 sidecar 异常: %+v", s)
	}
}

func TestSidecarNameCompatibility(t *testing.T) {
	if SidecarName != ".panshelve-metadata.json" || LegacySidecarName != ".cmh-metadata.json" {
		t.Fatalf("sidecar 文件名常量异常: %s / %s", SidecarName, LegacySidecarName)
	}
	if !IsSidecarName(SidecarName) || !IsSidecarName(LegacySidecarName) || IsSidecarName(".other.json") {
		t.Fatal("IsSidecarName 未同时兼容新旧 sidecar")
	}
	// 历史模板前缀仍可自动剥离
	dirs, name := RenderNamingTemplate(models.Movie, "CloudMediaHub/movies/{title}.{year}.{resolution}", OrganizeInput{
		MediaType: models.Movie, Title: "沙丘", Year: 2024, Tags: models.MediaTags{Resolution: "2160p"}, Extension: ".mkv",
	})
	if len(dirs) != 1 || dirs[0] != "沙丘 (2024)" || name != "沙丘.2024.2160p.mkv" {
		t.Fatalf("历史模板前缀未正确剥离: dirs=%v name=%s", dirs, name)
	}
}
