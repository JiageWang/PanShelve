package drives

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestQuarkWriteTextFileSendsDigestAndSize 验证夸克上传预请求携带 md5/sha1/size，
// 否则夸克返回 "Bad Parameter: [md5 is null!]" / "[size is null!]"。
func TestQuarkWriteTextFileSendsDigestAndSize(t *testing.T) {
	content := `{"title":"测试影片","year":2024}`
	var pre map[string]any
	finishOK := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/file/upload/pre":
			_ = json.NewDecoder(r.Body).Decode(&pre)
			_, _ = w.Write([]byte(`{"code":0,"data":{"task_id":"t1","finish":true,"obj_key":"obj1"}}`))
		case r.URL.Path == "/file/upload/finish":
			finishOK = true
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		case r.URL.Path == "/task":
			_, _ = w.Write([]byte(`{"code":0,"data":{"status":2}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer srv.Close()
	old := quarkAPI
	quarkAPI = srv.URL
	defer func() { quarkAPI = old }()

	a := &quarkAdapter{}
	if err := a.WriteTextFile("dir1", ".panshelve-metadata.json", content, Credentials{"cookie": "__pus=p"}); err != nil {
		t.Fatalf("WriteTextFile 失败: %v", err)
	}
	if !finishOK {
		t.Fatal("秒传后未完成 upload/finish")
	}
	if asStr(pre["md5"]) == "" || asStr(pre["sha1"]) == "" {
		t.Fatalf("缺少 md5/sha1: %+v", pre)
	}
	if asInt64(pre["size"]) != int64(len(content)) {
		t.Fatalf("size 不正确: %+v", pre)
	}
}
