package drives

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQuarkParseShareUrlWithSubDirFragment(t *testing.T) {
	a := &quarkAdapter{}
	raw := "https://pan.quark.cn/s/01a9cde25802#/list/share/d7ee2e0cbe154afa880f18010ade57ba?pwd=x9k2"
	p := a.ParseShareUrl(raw)
	if p == nil {
		t.Fatal("夸克带目录片段的分享地址解析失败")
	}
	if p.ShareCode != "01a9cde25802" || p.Passcode != "x9k2" {
		t.Fatalf("分享码/提取码解析错误: %+v", p)
	}
	if p.Extra["pdir_fid"] != "d7ee2e0cbe154afa880f18010ade57ba" {
		t.Fatalf("未提取目录片段 pdir_fid: %+v", p.Extra)
	}
}

func TestQuarkGetShareInfoStartsFromSubDirAndFallsBackToRoot(t *testing.T) {
	subDirFid := "d7ee2e0cbe154afa880f18010ade57ba"
	var seenPdir []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/share/sharepage/token":
			_, _ = w.Write([]byte(`{"code":0,"data":{"stoken":"st"}}`))
		case "/share/sharepage/detail":
			pdir := r.URL.Query().Get("pdir_fid")
			seenPdir = append(seenPdir, pdir)
			if pdir == subDirFid {
				_, _ = w.Write([]byte(`{"code":0,"data":{"share":{"title":"沙丘2"},"list":[
					{"fid":"f1","file_name":"Dune.Part.Two.2024.2160p.mkv","dir":false,"size":9000000000,"share_fid_token":"tok_f1"}
				]},"metadata":{"_total":1}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"share":{"title":"沙丘2"},"list":[
				{"fid":"dir1","file_name":"电影","dir":true,"size":0,"share_fid_token":"tok_dir"}
			]},"metadata":{"_total":1}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer srv.Close()
	old := quarkAPI
	quarkAPI = srv.URL
	defer func() { quarkAPI = old }()

	a := &quarkAdapter{}
	creds := Credentials{"cookie": "__pus=p; __puus=u"}
	share := a.ParseShareUrl("https://pan.quark.cn/s/01a9cde25802#/list/share/" + subDirFid)
	info, err := a.GetShareInfo(share, creds)
	if err != nil {
		t.Fatalf("直读目录片段失败: %v", err)
	}
	if len(seenPdir) != 1 || seenPdir[0] != subDirFid {
		t.Fatalf("未按目录片段读取: %v", seenPdir)
	}
	if info.Title != "沙丘2" || len(info.Files) != 1 || info.Files[0].ID != "f1" || info.Files[0].ParentID != subDirFid {
		t.Fatalf("目录片段文件列表错误: %+v", info)
	}
	if got := ParseShareFromURL(Quark, "https://pan.quark.cn/s/01a9cde25802#/list/share/"+subDirFid, "01a9cde25802", "x9k2"); got.Extra["pdir_fid"] != subDirFid || got.Passcode != "x9k2" {
		t.Fatalf("ParseShareFromURL 未保留目录片段: %+v", got)
	}

	// 片段指向单个文件而非目录时，回退到分享根目录继续列出候选文件
	seenPdir = nil
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/share/sharepage/token":
			_, _ = w.Write([]byte(`{"code":0,"data":{"stoken":"st"}}`))
		case "/share/sharepage/detail":
			pdir := r.URL.Query().Get("pdir_fid")
			seenPdir = append(seenPdir, pdir)
			if pdir == subDirFid {
				_, _ = w.Write([]byte(`{"code":0,"data":{"list":[]},"metadata":{"_total":0}}`))
			} else {
				_, _ = w.Write([]byte(`{"code":0,"data":{"share":{"title":"合集"},"list":[
					{"fid":"v0","file_name":"Movie.2024.1080p.mkv","dir":false,"size":2000000000,"share_fid_token":"tok_v0"}
				]},"metadata":{"_total":1}}`))
			}
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer srv2.Close()
	quarkAPI = srv2.URL
	fallback, err := a.GetShareInfo(share, creds)
	if err != nil {
		t.Fatalf("片段回退根目录失败: %v", err)
	}
	if len(fallback.Files) != 1 || fallback.Files[0].ID != "v0" || !strings.Contains(strings.Join(seenPdir, ","), "0") {
		t.Fatalf("回退根目录未生效: files=%+v pdir=%v", fallback.Files, seenPdir)
	}
}
