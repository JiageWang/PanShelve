package medialib

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/matching"
	"panshelve/internal/metadata"
)

// TestTitleCandidatesLegacyJellyfinFolders 验证存量媒体目录 "{title} ({year})"
// 首候选为剥离年份与规格后的干净片名，能被 TMDB 搜索命中。
func TestTitleCandidatesLegacyJellyfinFolders(t *testing.T) {
	cases := []struct {
		folder, file, want string
	}{
		{"楼上的人们 (2025)", "楼上的人们.2025.1080p.mkv", "楼上的人们"},
		{"洋葱电影 (2008)", "洋葱电影.2008.mp4", "洋葱电影"},
		{"一切如你所见 (2026)", "一切如你所见.2026.2160p.mkv", "一切如你所见"},
		{"奥德赛 (2026)", "奥德赛.2026.1080p.mkv", "奥德赛"},
		{"魔幻时刻 [2008]", "魔幻时刻.2008.mp4", "魔幻时刻"},
	}
	for _, c := range cases {
		parsed := matching.ParseMediaTitle(c.folder + " " + c.file)
		cands := titleCandidates(c.folder, c.file, parsed.CleanTitle)
		if len(cands) == 0 || cands[0] != c.want {
			t.Errorf("%s: 首候选应为 %q，实际 %q", c.folder, c.want, cands)
		}
		if y := folderYear(c.folder); y == 0 {
			t.Errorf("%s: 未能从目录名提取年份", c.folder)
		}
	}
}

// TestBuildItemScrapesLegacyMediaWithoutSidecar 模拟真实 TMDB：带 "(年份)" 的 query 返回空，
// 只有干净片名能命中。验证无 sidecar 的存量媒体通过扫描/重新刮削可拿到完整元数据。
func TestBuildItemScrapesLegacyMediaWithoutSidecar(t *testing.T) {
	setupMediaLibTest(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("query")
		results := []map[string]any{}
		// 模拟 TMDB 行为：query 带年份括号时不返回结果，仅干净片名命中
		if query == "楼上的人们" {
			results = append(results, map[string]any{
				"id": 1400501, "title": "楼上的人们", "original_title": "윗집 사람들",
				"overview":     "讲述因为楼层噪音相遇的两对夫妻一起吃晚饭发生的故事。",
				"release_date": "2025-12-03", "poster_path": "/ifgINxdAi2zSVmrt9hdOJDiHYcg.jpg",
				"vote_average": 5.9,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
	}))
	defer srv.Close()
	metadata.SetTMDBBaseURL(srv.URL)
	defer metadata.SetTMDBBaseURL("")

	s := db.DefaultSettings()
	s.TMDB.APIKey = "test-key"
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	acc := drives.Account{ID: 3, Name: "夸克", Type: drives.Quark}
	g := workGroup{
		RelKey: "楼上的人们 (2025)", FolderName: "楼上的人们 (2025)", ParentID: "dir1",
		Files: []collectedFile{{
			ID: "f1", Name: "楼上的人们.2025.1080p.mkv", Size: 1000,
			ParentID: "dir1", RelDir: "楼上的人们 (2025)",
		}},
	}
	item, src, err := buildItem(acc, "movie", g, true)
	if err != nil || src != itemFromScrape {
		t.Fatalf("存量媒体应在线刮削成功: src=%s err=%v", src, err)
	}
	if !item.Scraped || item.Title != "楼上的人们" || item.Year != 2025 ||
		item.Overview == "" || item.PosterPath == "" || item.TmdbID != 1400501 {
		t.Fatalf("存量媒体元数据不正确: %+v", item)
	}
}

// TestTitleCandidatesDedupsRepeatedName 验证目录名与文件名拼接后的重复片名不会成为首选。
func TestTitleCandidatesDedupsRepeatedName(t *testing.T) {
	clean := matching.ParseMediaTitle("楼上的人们 (2025) 楼上的人们.2025.1080p.mkv").CleanTitle
	if got := dedupLeadingPhrase(clean); got != "楼上的人们" {
		t.Fatalf("重复片名去首选失败: %q", got)
	}
}
