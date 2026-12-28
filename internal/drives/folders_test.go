package drives

import (
	"strings"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
)

func TestHubFoldersFolderForMedia(t *testing.T) {
	h := HubFolders{Root: "root", Movie: "m", TV: "t"}
	cases := map[string]string{
		"movie": "m", "tv": "t", "": "root", "other": "root",
	}
	for media, want := range cases {
		if got := h.FolderForMedia(media); got != want {
			t.Fatalf("FolderForMedia(%q) = %q, want %q", media, got, want)
		}
	}
}

func TestRootID(t *testing.T) {
	cases := map[DriveType]string{
		Quark: "0", Pan115: "0", Baidu: "/", Aliyun: "root",
	}
	for typ, want := range cases {
		if got := RootID(typ); got != want {
			t.Fatalf("RootID(%q) = %q, want %q", typ, got, want)
		}
	}
}

func TestPan115FolderIDAndNumericAsString(t *testing.T) {
	// 115 /files/add 的真实响应把 cid 放在顶层，数值型 cid 末尾的 0 不能被裁掉。
	m := map[string]any{"state": true, "errno": float64(0), "cid": float64(1234567890), "cname": "PanShelve"}
	if got := pan115FolderID(m); got != "1234567890" {
		t.Fatalf("顶层数字 cid 解析错误: got %q", got)
	}
	legacy := map[string]any{"state": true, "data": map[string]any{"cid": "9876543210"}}
	if got := pan115FolderID(legacy); got != "9876543210" {
		t.Fatalf("data.cid 解析错误: got %q", got)
	}
	if got := asStr(float64(100)); got != "100" {
		t.Fatalf("数字 ID 末尾 0 被误裁: got %q", got)
	}
}

func TestParsePan115Files(t *testing.T) {
	// 115 /files 新版响应：data 为数组，目录用 cid + fc=0 表示。
	m := map[string]any{"state": true, "data": []any{
		map[string]any{"cid": "3592399857391765273", "pid": "0", "n": "PanShelve", "fc": float64(0), "pc": "fctpizej5zktakrblq"},
		map[string]any{"fid": "10001", "pid": "0", "n": "movie.mkv", "fc": float64(1), "s": "1234", "pc": "pc001"},
	}}
	files := parsePan115Files(m)
	if len(files) != 2 {
		t.Fatalf("文件数错误: %d", len(files))
	}
	if !files[0].IsDir || files[0].ID != "3592399857391765273" || files[0].Name != "PanShelve" {
		t.Fatalf("目录解析错误: %+v", files[0])
	}
	if files[1].IsDir || files[1].ID != "10001" || files[1].Size != 1234 {
		t.Fatalf("文件解析错误: %+v", files[1])
	}
}

func TestEnsureHubFoldersPersistsAndIsIdempotent(t *testing.T) {
	config.C.DataDir = t.TempDir()
	core.InitCrypto()
	if err := db.Init(); err != nil {
		t.Fatalf("初始化数据库失败: %v", err)
	}
	defer db.DB.Close()

	// 预置已缓存的目录映射，EnsureHubFolders 应直接返回而不发起网络请求
	acc, err := CreateAccount("测试夸克", Quark, Credentials{"cookie": "__pus=valid; __puus=valid"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := HubFolders{Root: "root_id", Movie: "movie_id", TV: "tv_id", Temp: "temp_id"}
	if _, err := db.DB.Exec("UPDATE drive_accounts SET extra_json = ? WHERE id = ?",
		db.ToJSON(map[string]any{"hubFolders": want}), acc.ID); err != nil {
		t.Fatal(err)
	}
	got, err := EnsureHubFolders(acc.ID)
	if err != nil {
		t.Fatalf("EnsureHubFolders 失败: %v", err)
	}
	if got != want {
		t.Fatalf("缓存目录未正确返回: %+v", got)
	}
	if cached := GetHubFolders(acc.ID); cached != want {
		t.Fatalf("GetHubFolders 不匹配: %+v", cached)
	}
}

func TestLegacyAndCustomRootCompatibility(t *testing.T) {
	if HubRootName != "PanShelve" || LegacyHubRootName != "CloudMediaHub" {
		t.Fatalf("根目录常量异常: %s / %s", HubRootName, LegacyHubRootName)
	}
	if !IsHubRoot("PanShelve") || !IsHubRoot("cloudmediahub") || IsHubRoot("Other") {
		t.Fatal("IsHubRoot 未同时兼容默认与历史目录名")
	}
	// 旧版本已持久化的目录映射没有路径字段，应按当前默认 /{movies,tv,temp} 解释
	if db.DefaultPaths() != (db.PathsConfig{MovieRoot: "/PanShelve/movies", TVRoot: "/PanShelve/tv"}) || db.DefaultTempRoot != "/PanShelve/temp" {
		t.Fatalf("默认媒体根目录异常: %+v / %s", db.DefaultPaths(), db.DefaultTempRoot)
	}
	legacy := HubFolders{Root: "old_root", Movie: "m", TV: "t", Temp: "p"}
	if got := legacy.ConfiguredPaths(); got != db.DefaultPaths() {
		t.Fatalf("历史映射默认路径异常: %+v", got)
	}
	if got := legacy.ConfiguredTempRoot(); got != db.DefaultTempRoot {
		t.Fatalf("历史暂存路径异常: %s", got)
	}
	if got := RootNameFor(legacy); got != LegacyHubRootName {
		t.Fatalf("历史映射根目录名应保留 %s，实际 %s", LegacyHubRootName, got)
	}
	custom := HubFolders{Root: "r", RootName: "媒体", MovieRoot: "/媒体/电影", TVRoot: "/媒体/剧集", TempRoot: "/媒体/temp"}
	if got := RootNameFor(custom); got != "媒体" {
		t.Fatalf("自定义根目录名异常: %s", got)
	}
	if got := custom.CategoryRoot("movie"); got != "媒体/电影" {
		t.Fatalf("自定义电影根目录异常: %s", got)
	}
	if got := custom.CategoryRoot("tv"); got != "媒体/剧集" {
		t.Fatalf("自定义剧集根目录异常: %s", got)
	}
	if got := TempPathFor(custom); got != "媒体/temp" {
		t.Fatalf("自定义暂存目录异常: %s", got)
	}
	if !IsKnownRootSegment("媒体", custom) || !IsHubRoot("CloudMediaHub") || IsKnownRootSegment("Other", custom) {
		t.Fatal("IsKnownRootSegment 判定异常")
	}
}

func TestStripCategoryRoot(t *testing.T) {
	cases := []struct {
		path      string
		wantCat   string
		wantRest  string
		wantMatch bool
	}{
		{"PanShelve/movies/沙丘 (2021)/沙丘.2021.2160p.mkv", "movie", "沙丘 (2021)/沙丘.2021.2160p.mkv", true},
		{"PanShelve/tv/绝命毒师 (2008)/Season 01/绝命毒师.S01E01.mkv", "tv", "绝命毒师 (2008)/Season 01/绝命毒师.S01E01.mkv", true},
		{"movies/沙丘 (2021)/沙丘.2021.2160p.mkv", "movie", "沙丘 (2021)/沙丘.2021.2160p.mkv", true},
		{"tv/绝命毒师 (2008)", "tv", "绝命毒师 (2008)", true},
		{"PanShelve/movies/沙丘 (2021)", "movie", "沙丘 (2021)", true},
		{"CloudMediaHub/movies/摩登时代 (1936)/摩登时代.1936.2160p.mkv", "movie", "摩登时代 (1936)/摩登时代.1936.2160p.mkv", true},
		{"CloudMediaHub/tv/绝命毒师 (2008)", "tv", "绝命毒师 (2008)", true},
		{"PanShelve/movies/沙丘 (2021)", "movie", "沙丘 (2021)", true},
		{"temp/沙丘.2021.2160p.mkv", "", "", false},
		{"其他目录/沙丘 (2021)", "", "", false},
	}
	for _, c := range cases {
		cat, rest, ok := StripCategoryRoot(c.path, HubFolders{})
		if ok != c.wantMatch || cat != c.wantCat || strings.Join(rest, "/") != c.wantRest {
			t.Fatalf("StripCategoryRoot(%q) = (%q, %q, %v), want (%q, %q, %v)", c.path, cat, strings.Join(rest, "/"), ok, c.wantCat, c.wantRest, c.wantMatch)
		}
	}
	custom := HubFolders{MovieRoot: "/媒体/电影", TVRoot: "/媒体/剧集"}
	if cat, rest, ok := StripCategoryRoot("媒体/电影/沙丘 (2021)/沙丘.mkv", custom); !ok || cat != "movie" || strings.Join(rest, "/") != "沙丘 (2021)/沙丘.mkv" {
		t.Fatalf("自定义电影根目录剥离失败: %q %v %v", cat, rest, ok)
	}
}
