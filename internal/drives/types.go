package drives

import (
	"net/url"
	"strings"

	"panshelve/internal/core"
)

type DriveType string

const (
	Baidu  DriveType = "baidu"
	Pan115 DriveType = "pan115"
	Quark  DriveType = "quark"
	Aliyun DriveType = "aliyun"
)

var labels = map[DriveType]string{
	Baidu: "百度网盘", Pan115: "115 网盘", Quark: "夸克网盘", Aliyun: "阿里云盘",
}

func Label(t DriveType) string {
	if s, ok := labels[t]; ok {
		return s
	}
	return string(t)
}

type Credentials map[string]string

func (c Credentials) Cookie() string { return c["cookie"] }

func (c Credentials) CookieHeader() map[string]string {
	if v := c["cookie"]; v != "" {
		return map[string]string{"Cookie": v}
	}
	return nil
}

func mergeHeaders(base map[string]string, extra ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range append([]map[string]string{base}, extra...) {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

type ShareParseResult struct {
	Drive     DriveType
	ShareCode string
	Passcode  string
	URL       string
	Extra     map[string]string
}

type ShareFile struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Size          int64  `json:"size"`
	IsDir         bool   `json:"isDir"`
	Path          string `json:"path,omitempty"`
	ParentID      string `json:"parentId,omitempty"` // 分享树中所在目录的 fid（夸克转存必须作为 pdir_fid）
	ShareFidToken string `json:"shareFidToken,omitempty"`
}

type ShareInfo struct {
	Drive      DriveType
	ShareCode  string
	Passcode   string
	Stoken     string
	Title      string
	RootFileID string
	Files      []ShareFile
	// FidTokens 映射分享文件 fid -> share_fid_token，夸克转存需 fid_token_list 才能落地文件。
	FidTokens map[string]string
	Extra     map[string]string
}

type DriveFile struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	IsDir    bool   `json:"isDir"`
	ParentID string `json:"parentId,omitempty"`
	Pickcode string `json:"pickcode,omitempty"`
}

type SaveResult struct {
	SavedIDs  []string `json:"savedIds"`
	TargetDir string   `json:"targetDir"`
	Message   string   `json:"message,omitempty"`
	// RenameCapable / MoveCapable 由适配器实现，用于转存后按元数据重命名并归位。
}

// RemoteOrganizer 由支持云端重命名与移动的适配器实现（当前为夸克）。
type RemoteOrganizer interface {
	RenameFile(fileID, newName string, creds Credentials) error
	MoveFile(fileID, targetDirID string, creds Credentials) error
}

// RemoteDeleter 由支持云端删除文件/文件夹的适配器实现，供媒体库删除同步清理网盘资源。
type RemoteDeleter interface {
	DeleteFile(fileID string, creds Credentials) error
}

type DownloadLink struct {
	URL      string
	Headers  map[string]string
	Filename string
	Size     int64
}

type AuthCheckResult struct {
	Valid        bool        `json:"valid"`
	Message      string      `json:"message"`
	Refreshed    Credentials `json:"-"` // 仅服务端内部使用，绝不序列化给前端
	NetworkError bool        `json:"-"` // 网络抖动/超时，不应把账号误判为已过期
}

type Adapter interface {
	Type() DriveType
	ParseShareUrl(raw string) *ShareParseResult
	GetShareInfo(share *ShareParseResult, creds Credentials) (*ShareInfo, error)
	SaveToDrive(share *ShareInfo, fileIDs []string, targetDir string, creds Credentials) (*SaveResult, error)
	ListFiles(dirID string, creds Credentials) ([]DriveFile, error)
	GetDownloadUrl(fileID string, creds Credentials, extra map[string]string) (*DownloadLink, error)
	CheckAuth(creds Credentials) (AuthCheckResult, error)
	RefreshAuth(creds Credentials) (Credentials, error)
}

type DriveError struct {
	Msg    string
	Drive  DriveType
	Code   string
	Status int
}

func (e *DriveError) Error() string { return e.Msg }

func PostForm(target string, values url.Values, headers map[string]string) (core.Resp, *DriveError) {
	h := map[string]string{"Content-Type": "application/x-www-form-urlencoded; charset=UTF-8"}
	for k, v := range headers {
		h[k] = v
	}
	res, err := core.DoRequest("POST", target, h, []byte(values.Encode()), 0)
	if err != nil {
		return res, &DriveError{Msg: err.Error()}
	}
	return res, nil
}

func jsonString(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}
