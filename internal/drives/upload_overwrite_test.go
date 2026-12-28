package drives

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

type fakeTextAdapter struct {
	files    []DriveFile
	deleted  []string
	written  string
	download string
}

func (f *fakeTextAdapter) Type() DriveType                        { return Quark }
func (f *fakeTextAdapter) ParseShareUrl(string) *ShareParseResult { return nil }
func (f *fakeTextAdapter) GetShareInfo(*ShareParseResult, Credentials) (*ShareInfo, error) {
	return nil, nil
}
func (f *fakeTextAdapter) SaveToDrive(*ShareInfo, []string, string, Credentials) (*SaveResult, error) {
	return nil, nil
}
func (f *fakeTextAdapter) ListFiles(string, Credentials) ([]DriveFile, error) {
	return f.files, nil
}
func (f *fakeTextAdapter) GetDownloadUrl(string, Credentials, map[string]string) (*DownloadLink, error) {
	return &DownloadLink{URL: f.download}, nil
}
func (f *fakeTextAdapter) CheckAuth(Credentials) (AuthCheckResult, error) {
	return AuthCheckResult{}, nil
}
func (f *fakeTextAdapter) RefreshAuth(Credentials) (Credentials, error) { return nil, nil }
func (f *fakeTextAdapter) DeleteFile(id string, _ Credentials) error {
	f.deleted = append(f.deleted, id)
	return nil
}
func (f *fakeTextAdapter) WriteTextFile(_, name, content string, _ Credentials) error {
	f.written = name + ":" + content
	return nil
}

func TestWriteTextFileOverwriteDeletesOldSidecar(t *testing.T) {
	fake := &fakeTextAdapter{
		files: []DriveFile{
			{ID: "f-media", Name: "dune.2021.2160p.mkv"},
			{ID: "f-old-sidecar", Name: ".panshelve-metadata.json"},
		},
	}
	old := adapters[Quark]
	adapters[Quark] = fake
	defer func() { adapters[Quark] = old }()

	if err := WriteTextFileOverwrite(Quark, "dir1", ".panshelve-metadata.json", `{"title":"沙丘"}`, Credentials{}); err != nil {
		t.Fatal(err)
	}
	if len(fake.deleted) != 1 || fake.deleted[0] != "f-old-sidecar" {
		t.Fatalf("应先删除旧 sidecar，实际删除: %+v", fake.deleted)
	}
	if fake.written != `.panshelve-metadata.json:{"title":"沙丘"}` {
		t.Fatalf("新 sidecar 未写入: %q", fake.written)
	}
}

func TestReadTextFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"title":"沙丘","scraped":true}`))
	}))
	defer srv.Close()
	fake := &fakeTextAdapter{download: srv.URL}
	old := adapters[Quark]
	adapters[Quark] = fake
	defer func() { adapters[Quark] = old }()

	raw, err := ReadTextFile(Quark, "f-sidecar", Credentials{})
	if err != nil || raw != `{"title":"沙丘","scraped":true}` {
		t.Fatalf("读取文本失败: %q %v", raw, err)
	}
}
