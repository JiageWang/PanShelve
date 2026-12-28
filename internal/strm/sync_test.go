package strm

import (
	"strconv"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/db"
)

func TestStrmLocalConfigNormalization(t *testing.T) {
	setupDB(t)
	s := db.GetSettings()
	s.Strm.LocalMovieRoot = "D:\\Media\\strm\\movies\\"
	s.Strm.LocalTVRoot = "/media/strm/tv/"
	s.Strm.SyncCron = ""
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	got := db.GetSettings().Strm
	if got.LocalMovieRoot != "D:/Media/strm/movies" || got.LocalTVRoot != "/media/strm/tv" {
		t.Fatalf("本地 strm 目录清洗失败: %+v", got)
	}
	if got.SyncCron != "30 */2 * * *" {
		t.Fatalf("默认同步周期应为 30 */2 * * *，got %q", got.SyncCron)
	}

	s.Strm.LocalMovieRoot = "relative/dir"
	s.Strm.LocalTVRoot = "//server/share"
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	got = db.GetSettings().Strm
	if got.LocalMovieRoot != "" || got.LocalTVRoot != "" {
		t.Fatalf("相对路径与 UNC 路径应被拒绝: %+v", got)
	}

	oldPublic := config.C.PublicBaseURL
	t.Cleanup(func() { config.C.PublicBaseURL = oldPublic })
	config.C.PublicBaseURL = "http://10.0.0.5:9090"
	if u := BaseURL(nil); u != "http://10.0.0.5:9090" {
		t.Fatalf("BaseURL(nil) 应返回 PUBLIC_BASE_URL，got %s", u)
	}
	config.C.PublicBaseURL = ""
	if u := BaseURL(nil); u != "http://127.0.0.1:"+strconv.Itoa(config.C.Port) {
		t.Fatalf("BaseURL(nil) 应回退本机地址，got %s", u)
	}
}
