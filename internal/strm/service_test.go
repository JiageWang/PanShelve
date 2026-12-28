package strm

import (
	"net/http/httptest"
	"strings"
	"testing"

	"panshelve/internal/db"
	"panshelve/internal/drives"
)

func TestServiceInfoPlaylistAndSwitch(t *testing.T) {
	setupDB(t)
	t.Cleanup(func() { _ = db.SaveSettings(db.DefaultSettings()) })
	adapter := &fakeAdapter{files: []drives.DriveFile{
		{ID: "f1", Name: "沙丘.2024.2160p.mkv", Size: 1024},
		{ID: "f2", Name: "poster.jpg", Size: 10},
	}}
	insertAccountAndItem(t, adapter, "movie", "CloudMediaHub/movies/沙丘 (2024)", "dir-1", "[]")

	r := httptest.NewRequest("GET", "/api/strm/service", nil)
	r.Host = "192.168.1.10:8099"
	info := ServiceInfo(r)
	wantPlaylist := "http://192.168.1.10:8099/api/strm/playlist.m3u?t=" + PlaylistToken()
	if !info["enabled"].(bool) || info["playlistUrl"] != wantPlaylist {
		t.Fatalf("默认服务信息不正确: %+v", info)
	}
	if !VerifyPlaylistToken(PlaylistToken()) || VerifyPlaylistToken("wrong-token") {
		t.Fatal("播放列表令牌校验异常")
	}

	// 缓存键不含 baseURL：不同 Host 请求只列举一次网盘目录，但返回各自正确的播放地址
	plA, err := Playlist("all", true, "http://a.local")
	if err != nil {
		t.Fatal(err)
	}
	plB, err := Playlist("all", true, "http://b.local")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(plA, "#EXTM3U\n") || !strings.Contains(plA, "沙丘.2024.2160p.mkv") ||
		!strings.Contains(plA, "http://a.local/api/strm/play?") || !strings.Contains(plB, "http://b.local/api/strm/play?") {
		t.Fatalf("播放列表内容不正确: %s | %s", plA, plB)
	}
	tree, err := Tree("all", true, BaseURL(r))
	if err != nil || tree["count"].(int) != 1 {
		t.Fatalf("目录清单不正确: %+v err=%v", tree, err)
	}

	// 设置页关闭开关后应立即停用常驻服务，并支持自定义对外地址
	s := db.GetSettings()
	s.Strm.Enabled = false
	s.Strm.BaseURL = "https://media.example.com"
	if err := db.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	if Enabled() || BaseURL(r) != "https://media.example.com" {
		t.Fatal("strm 开关或自定义服务地址未生效")
	}
}
