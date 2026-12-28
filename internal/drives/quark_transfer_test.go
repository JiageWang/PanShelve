package drives

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestQuarkSaveToDrivePassesFidTokensAndWaitsTask 验证转存提交 fid_token_list、
// 轮询 /task 直到 status=2，且递归分享列表能收集子目录文件及 share_fid_token。
func TestQuarkSaveToDrivePassesFidTokensAndWaitsTask(t *testing.T) {
	var savePayload map[string]any
	taskPolls := 0
	detailCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/share/sharepage/token":
			_, _ = w.Write([]byte(`{"code":0,"data":{"stoken":"st"}}`))
		case "/share/sharepage/detail":
			detailCalls++
			pdir := r.URL.Query().Get("pdir_fid")
			if pdir == "0" {
				// 根目录是一个子文件夹
				_, _ = w.Write([]byte(`{"code":0,"data":{"share":{"title":"合集"},"list":[
					{"fid":"dir1","file_name":"电影","dir":true,"size":0,"share_fid_token":"tok_dir"}
				]},"metadata":{"_total":1}}`))
			} else {
				_, _ = w.Write([]byte(`{"code":0,"data":{"list":[
					{"fid":"v1","file_name":"Movie.2024.2160p.WEB-DL.mkv","dir":false,"size":8000000000,"share_fid_token":"tok_v1"},
					{"fid":"v2","file_name":"Movie.2024.720p.mkv","dir":false,"size":1200000000,"share_fid_token":"tok_v2"}
				]},"metadata":{"_total":2}}`))
			}
		case "/share/sharepage/save":
			_ = json.NewDecoder(r.Body).Decode(&savePayload)
			_, _ = w.Write([]byte(`{"code":0,"data":{"task_id":"t123"}}`))
		case "/task":
			taskPolls++
			if taskPolls < 2 {
				_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"status":1}}`))
			} else {
				_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"status":2}}`))
			}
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
	info, err := a.GetShareInfo(&ShareParseResult{ShareCode: "abc"}, creds)
	if err != nil {
		t.Fatalf("GetShareInfo 失败: %v", err)
	}
	if info.Title != "合集" || len(info.Files) != 3 {
		t.Fatalf("递归分享列表不完整: title=%s files=%+v", info.Title, info.Files)
	}
	if info.FidTokens["v1"] != "tok_v1" {
		t.Fatalf("share_fid_token 未采集: %+v", info.FidTokens)
	}
	if _, err := a.SaveToDrive(info, []string{"v2"}, "destDir", creds); err != nil {
		t.Fatalf("SaveToDrive 失败: %v", err)
	}
	pairs := asArr(savePayload["fid_list"])
	tokens := asArr(savePayload["fid_token_list"])
	if len(pairs) != 1 || asStr(pairs[0]) != "v2" || len(tokens) != 1 || asStr(tokens[0]) != "tok_v2" {
		t.Fatalf("fid_token_list 未与 fid_list 对齐: %+v", savePayload)
	}
	if savePayload["scene"] != "link" || savePayload["to_pdir_fid"] != "destDir" {
		t.Fatalf("转存参数不正确: %+v", savePayload)
	}
	if savePayload["pdir_fid"] != "dir1" {
		t.Fatalf("分享子目录内文件必须使用其父目录作为 pdir_fid，实际: %v", savePayload["pdir_fid"])
	}
	if taskPolls < 2 {
		t.Fatalf("未轮询等待异步任务完成: polls=%d", taskPolls)
	}
	if detailCalls < 2 {
		t.Fatalf("未递归列举子文件夹: calls=%d", detailCalls)
	}
}

// TestQuarkGetDownloadUrlFallsBackToH5Preview 验证大文件触发 23018 时降级到 H5 预览直链。
func TestQuarkGetDownloadUrlFallsBackToH5Preview(t *testing.T) {
	var previewQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/file/download":
			_, _ = w.Write([]byte(`{"status":400,"code":23018,"message":"download file size limit"}`))
		case "/share/sharepage/rich_text/preview":
			previewQuery = r.URL.RawQuery
			_, _ = w.Write([]byte(`{"status":200,"code":0,"message":"ok","data":{"download_url":"https://dl-c.example/big.mkv","file_name":"big.mkv","size":16000000000}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer srv.Close()

	old, oldPreview := quarkAPI, quarkPreviewAPI
	quarkAPI = srv.URL
	quarkPreviewAPI = srv.URL + "/share/sharepage/rich_text/preview"
	defer func() { quarkAPI, quarkPreviewAPI = old, oldPreview }()

	a := &quarkAdapter{}
	creds := Credentials{"cookie": "__pus=p; __puus=u"}
	link, err := a.GetDownloadUrl("myFid", creds, map[string]string{
		"shareFid": "shareFid1", "shareFidToken": "tok1", "shareCode": "abc", "stoken": "st1",
	})
	if err != nil {
		t.Fatalf("应降级到 H5 预览获取直链: %v", err)
	}
	if link.URL != "https://dl-c.example/big.mkv" || link.Headers["Cookie"] != "" {
		t.Fatalf("H5 预览直链或干净会话头不正确: %+v", link)
	}
	if !strings.Contains(previewQuery, "fid=shareFid1") || !strings.Contains(previewQuery, "fid_token=tok1") {
		t.Fatalf("H5 预览参数不正确: %s", previewQuery)
	}
}

// TestQuarkRenameAndMove 验证云端重命名与移动接口。
func TestQuarkRenameAndMove(t *testing.T) {
	var renameBody, moveBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/file/rename":
			_ = json.NewDecoder(r.Body).Decode(&renameBody)
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		case "/file/move":
			_ = json.NewDecoder(r.Body).Decode(&moveBody)
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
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
	if err := a.RenameFile("fid1", "沙丘 (2021) [2160p].mkv", creds); err != nil {
		t.Fatalf("RenameFile 失败: %v", err)
	}
	if asStr(renameBody["fid"]) != "fid1" || !strings.Contains(asStr(renameBody["file_name"]), "沙丘") {
		t.Fatalf("重命名参数不正确: %+v", renameBody)
	}
	if err := a.MoveFile("fid1", "dirMovies", creds); err != nil {
		t.Fatalf("MoveFile 失败: %v", err)
	}
	if asStr(moveBody["to_pdir_fid"]) != "dirMovies" || asInt64(moveBody["action_type"]) != 1 {
		t.Fatalf("移动参数不正确: %+v", moveBody)
	}
	list := asArr(moveBody["filelist"])
	if len(list) != 1 || asStr(list[0]) != "fid1" {
		t.Fatalf("移动必须使用 filelist 字段: %+v", moveBody)
	}
	if _, exists := moveBody["fid_list"]; exists {
		t.Fatalf("不应再使用 fid_list 字段: %+v", moveBody)
	}
	if _, exists := moveBody["current_dir_fid"]; exists {
		t.Fatalf("current_dir_fid 与 filelist 不能同时传值: %+v", moveBody)
	}
}

// TestQuarkRenameAndMoveRetryTransientErrors 复现线上 404 illegal text / 500 inner error 瞬时失败。
func TestQuarkRenameAndMoveRetryTransientErrors(t *testing.T) {
	renameCalls, moveCalls := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/file/rename":
			renameCalls++
			if renameCalls == 1 {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"code":404,"message":"illegal text"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		case "/file/move":
			moveCalls++
			if moveCalls == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"code":500,"message":"inner error, requestId test"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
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
	if err := a.RenameFile("fid1", "权力的游戏.2160p.S08E04.mkv", creds); err != nil {
		t.Fatalf("瞬时 404 后重命名应重试成功: %v", err)
	}
	if renameCalls < 2 {
		t.Fatalf("重命名未重试: calls=%d", renameCalls)
	}
	if err := a.MoveFile("fid1", "dirSeason08", creds); err != nil {
		t.Fatalf("瞬时 500 后移动应重试成功: %v", err)
	}
	if moveCalls < 2 {
		t.Fatalf("移动未重试: calls=%d", moveCalls)
	}
}
