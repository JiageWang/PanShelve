package sources

import (
	"errors"
	"fmt"
	"strings"

	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/matching"
)

// ResolveShareURL 直接读取单条网盘分享地址（含夸克 #/list/share/<fid> 目录片段），
// 用分享真实标题与文件大小构建/刷新资源记录，供前端立即进入常规转存预览流程。
func ResolveShareURL(raw string) (Resource, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		return Resource{}, errors.New("请输入完整的网盘分享地址（以 http:// 或 https:// 开头）")
	}
	links := ExtractCloudLinks(raw)
	if len(links) == 0 {
		return Resource{}, errors.New("未识别到支持的网盘分享地址（百度 / 115 / 夸克 / 阿里云盘）")
	}
	if len(links) > 1 {
		return Resource{}, errors.New("一次只能输入一条网盘分享地址")
	}
	link := links[0]
	passcode := link.Passcode
	if passcode == "" {
		passcode = ExtractPasscode(raw)
	}
	account, err := drives.FindAccountByType(link.Drive)
	if err != nil || account == nil {
		return Resource{}, fmt.Errorf("未配置 %s 账号，请先在「网盘授权」中添加并登录", drives.Label(link.Drive))
	}
	adapter, ok := drives.GetAdapter(link.Drive)
	if !ok {
		return Resource{}, fmt.Errorf("不支持的网盘类型: %s", link.Drive)
	}
	share := drives.ParseShareFromURL(link.Drive, link.URL, link.ShareCode, passcode)
	info, err := adapter.GetShareInfo(share, account.Credentials)
	if err != nil {
		return Resource{}, fmt.Errorf("读取分享地址失败：%w", err)
	}
	if len(info.Files) == 0 {
		return Resource{}, errors.New("该分享地址中没有可转存的文件")
	}
	var totalSize int64
	largestVideo := drives.ShareFile{}
	for _, f := range info.Files {
		if f.IsDir {
			continue
		}
		totalSize += f.Size
		if f.Size > largestVideo.Size && isVideoFile(f.Name) {
			largestVideo = f
		}
	}
	title := resolveShareTitle(info.Title, link.ShareCode, largestVideo.Name)
	res := BuildResource(BuildParams{
		RawTitle:  title,
		SizeBytes: totalSize,
		DriveType: link.Drive,
		ShareURL:  link.URL,
		ShareCode: link.ShareCode,
		Passcode:  passcode,
	})
	if res == nil {
		return Resource{}, errors.New("分享标题无法解析，请稍后重试")
	}
	res.Stoken = info.Stoken
	return upsertResolvedResource(res)
}

func isVideoFile(name string) bool {
	lower := strings.ToLower(name)
	for _, ext := range []string{".mkv", ".mp4", ".avi", ".mov", ".ts", ".webm", ".m2ts", ".flv", ".rmvb", ".wmv"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// resolveShareTitle 优先使用分享标题；若分享标题缺失或是分享码，则从最大视频文件名兜底。
func resolveShareTitle(shareTitle, shareCode, videoName string) string {
	title := strings.TrimSpace(shareTitle)
	if title == "" || strings.EqualFold(title, shareCode) {
		if videoName != "" {
			if parsed := matching.ParseMediaTitle(videoName); parsed.CleanTitle != "" {
				return parsed.CleanTitle
			}
			idx := strings.LastIndexByte(videoName, '.')
			if idx > 0 {
				return videoName[:idx]
			}
			return videoName
		}
		return shareCode
	}
	if len(title) > 220 {
		title = title[:220]
	}
	return title
}

// upsertResolvedResource 按 link_key 覆盖更新标题/体积/stoken，避免重复粘贴时保留旧分享码标题。
func upsertResolvedResource(res *Resource) (Resource, error) {
	key := LinkKey(*res)
	MarkLinkAlive(key)
	MarkLinkAlive(res.Fingerprint)
	if existing, err := GetResourceByLinkKey(key); err == nil {
		res.ID = existing.ID
		_, err = db.DB.Exec(`UPDATE resources SET title = ?, raw_title = ?, media_type = ?, year = ?,
			share_url = ?, share_code = ?, passcode = ?, stoken = ?, size_bytes = ?, fingerprint = ?,
			score = ?, extra_json = ? WHERE id = ?`,
			res.Title, res.RawTitle, res.MediaType, nullInt(res.Year), res.ShareURL,
			res.ShareCode, nullStr(res.Passcode), nullStr(res.Stoken), res.SizeBytes,
			res.Fingerprint, res.Score, db.ToJSON(res.Tags), res.ID)
		if err != nil {
			return Resource{}, err
		}
		return GetResource(res.ID)
	}
	SaveResources([]*Resource{res})
	got, err := GetResourceByLinkKey(key)
	if err != nil {
		return Resource{}, errors.New("分享地址入库失败，请重试")
	}
	return got, nil
}
