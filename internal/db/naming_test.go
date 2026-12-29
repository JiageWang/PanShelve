package db

import (
	"strings"
	"testing"

	"panshelve/internal/config"
)

func TestMigrateLegacyNaming(t *testing.T) {
	def := DefaultNaming()
	legacy := NamingConfig{
		Movie: "{title} ({year})/{title} ({year})",
		TV:    "{title} ({year})/Season {season:02d}/{title} S{season:02d}E{episode:02d}",
	}
	if !migrateLegacyNaming(&legacy) {
		t.Fatal("旧 Jellyfin 默认模板应升级到当前默认")
	}
	if legacy.Movie != def.Movie || legacy.TV != def.TV {
		t.Fatalf("升级结果不符: %+v, want %+v", legacy, def)
	}
	// 更早一带的默认模板也应能升级
	older := NamingConfig{
		Movie: "{title} ({year}) [{tmdbId}]/{title} ({year}) [{resolution}][{source}][{codec}][{audio}]",
		TV:    "{title} ({year}) [{tmdbId}]/Season {season:02d}/{title} - S{season:02d}E{episode:02d} [{resolution}][{source}]",
	}
	if !migrateLegacyNaming(&older) || older.Movie != def.Movie || older.TV != def.TV {
		t.Fatalf("旧默认模板升级失败: %+v", older)
	}
	// 用户自定义模板不得被覆盖
	custom := NamingConfig{Movie: "自定义电影/{title}", TV: "自定义剧集/{title} S{season:02d}E{episode:02d}"}
	if migrateLegacyNaming(&custom) {
		t.Fatal("用户自定义模板不应被迁移覆盖")
	}
	if custom.Movie != "自定义电影/{title}" || custom.TV != "自定义剧集/{title} S{season:02d}E{episode:02d}" {
		t.Fatalf("自定义模板被改动: %+v", custom)
	}
}

func TestPresetsAreFileNameOnly(t *testing.T) {
	for name, cfg := range NamingPresets() {
		for _, tpl := range []string{cfg.Movie, cfg.TV} {
			if strings.Contains(tpl, "/") {
				t.Fatalf("预设 %s 含目录段，与目录层级解耦规则冲突: %q", name, tpl)
			}
		}
	}
}

func TestPathsConfigNormalizeAndTempRoot(t *testing.T) {
	if got := DefaultPaths(); got.MovieRoot != DefaultMovieRoot || got.TVRoot != DefaultTVRoot {
		t.Fatalf("默认媒体根目录异常: %+v", got)
	}
	if got := DefaultPaths(); got.MovieRoot != "/PanShelve/movies" || got.TVRoot != "/PanShelve/tv" {
		t.Fatalf("默认媒体根目录异常: %+v", got)
	}
	if got := DefaultPaths().TempRoot(); got != "/PanShelve/temp" {
		t.Fatalf("默认暂存目录异常: %s", got)
	}
	clean := PathsConfig{MovieRoot: " \\我的网盘/../媒体/电影// ", TVRoot: "我的网盘/剧集/"}.Normalize()
	if clean.MovieRoot != "/媒体/电影" || clean.TVRoot != "/我的网盘/剧集" {
		t.Fatalf("路径清洗异常: %+v", clean)
	}
	if got := (PathsConfig{MovieRoot: "/我的媒体/电影", TVRoot: "/我的媒体/剧集"}).TempRoot(); got != "/我的媒体/temp" {
		t.Fatalf("自定义共同父目录暂存路径异常: %s", got)
	}
	if got := (PathsConfig{MovieRoot: "/电影", TVRoot: "/剧集"}).TempRoot(); got != DefaultTempRoot {
		t.Fatalf("无共同父目录时应回退默认暂存目录，实际 %s", got)
	}
	if got := (PathsConfig{}).Normalize(); got != DefaultPaths() {
		t.Fatalf("空配置应回退默认值: %+v", got)
	}
}

func TestDefaultSettingsLocalPathsMatchCompose(t *testing.T) {
	s := DefaultSettings()
	if s.Paths.LocalMovieRoot != "/media/downloads/movies" || s.Paths.LocalTVRoot != "/media/downloads/tv" {
		t.Fatalf("本地下载默认路径与 compose volumes 不一致: %+v", s.Paths)
	}
	if s.Strm.LocalMovieRoot != "/media/strm/movies" || s.Strm.LocalTVRoot != "/media/strm/tv" {
		t.Fatalf("strm 默认路径与 compose volumes 不一致: %+v", s.Strm)
	}
}

func TestCleanLocalPathRoot(t *testing.T) {
	cases := map[string]string{
		"/Volumes/Media/Movies": "/Volumes/Media/Movies",
		"  /媒体/../本地电影//  ":     "/本地电影",
		`D:\Media\TV\`:          "D:/Media/TV",
		"c:/media/./movies":     "C:/media/movies",
		"":                      "",
		"Media/Movies":          "",
		`\\my\shared\movies`:    "",
		"/":                     "",
		"D:/":                   "",
		"/media\x00bad":         "",
	}
	for raw, want := range cases {
		if got := CleanLocalPathRoot(raw); got != want {
			t.Errorf("CleanLocalPathRoot(%q) = %q, want %q", raw, got, want)
		}
	}
	p := PathsConfig{MovieRoot: "/PanShelve/movies", TVRoot: "/PanShelve/tv", LocalMovieRoot: "Movies", LocalTVRoot: "D:\\TV\\"}.Normalize()
	if p.LocalMovieRoot != "" || p.LocalTVRoot != "D:/TV" {
		t.Fatalf("本地映射清洗异常: %+v", p)
	}
	if p.CloudRoot("tv") != "/PanShelve/tv" || p.LocalRoot("tv") != "D:/TV" || p.LocalRoot("movie") != "" {
		t.Fatalf("分类根目录读取异常: %+v", p)
	}
}

func TestUpgradeLegacyPaths(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = DB.Close(); config.C.DataDir = old }()

	// 历史默认路径应一次性升级到当前默认
	for _, oldPaths := range []PathsConfig{
		{MovieRoot: LegacyDefaultMovieRoot, TVRoot: LegacyDefaultTVRoot},
		{MovieRoot: PrevDefaultMovieRoot, TVRoot: PrevDefaultTVRoot},
	} {
		legacy := DefaultSettings()
		legacy.Paths = oldPaths
		if err := SaveSettings(legacy); err != nil {
			t.Fatal(err)
		}
		UpgradeLegacyPaths()
		got := GetSettings().Paths
		if got.MovieRoot != DefaultMovieRoot || got.TVRoot != DefaultTVRoot {
			t.Fatalf("旧默认路径 %+v 未升级: %+v", oldPaths, got)
		}
	}

	// 用户自定义路径不应被覆盖
	custom := DefaultSettings()
	custom.Paths = PathsConfig{MovieRoot: "/CloudMediaHub/movies", TVRoot: "/我的剧集"}
	if err := SaveSettings(custom); err != nil {
		t.Fatal(err)
	}
	UpgradeLegacyPaths()
	got := GetSettings().Paths
	if got.MovieRoot != "/CloudMediaHub/movies" || got.TVRoot != "/我的剧集" {
		t.Fatalf("自定义路径被误改: %+v", got)
	}
}

func TestMigrateDefaultLocalPaths(t *testing.T) {
	old := config.C.DataDir
	config.C.DataDir = t.TempDir()
	if err := Init(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = DB.Close(); config.C.DataDir = old }()

	// 存量库空路径应补齐 compose 默认目录，已自定义的路径保持原样
	legacy := DefaultSettings()
	legacy.Paths.LocalMovieRoot, legacy.Paths.LocalTVRoot = "", ""
	legacy.Strm.LocalMovieRoot, legacy.Strm.LocalTVRoot = "", ""
	legacy.Paths.MovieRoot = "/我的网盘/电影"
	if err := SaveSettings(legacy); err != nil {
		t.Fatal(err)
	}
	migrateDefaultLocalPaths()
	s := GetSettings()
	if s.Paths.LocalMovieRoot != DefaultLocalMovieRoot || s.Paths.LocalTVRoot != DefaultLocalTVRoot {
		t.Fatalf("本地下载默认路径未补齐: %+v", s.Paths)
	}
	if s.Strm.LocalMovieRoot != DefaultStrmMovieRoot || s.Strm.LocalTVRoot != DefaultStrmTVRoot {
		t.Fatalf("strm 默认路径未补齐: %+v", s.Strm)
	}
	if s.Paths.MovieRoot != "/我的网盘/电影" {
		t.Fatalf("自定义网盘根目录被误改: %+v", s.Paths)
	}
}
