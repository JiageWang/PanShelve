package drives

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"panshelve/internal/core"
)

// DeleteFile 删除夸克网盘中的文件或文件夹（filelist 与移动接口一致，支持异步任务）。
// 夸克删除任务完成后会清理任务记录，随后轮询 /task 可能返回
// HTTP 400「文件已经删除,请稍后重试」，此时删除已生效，按幂等成功处理。
func (a *quarkAdapter) DeleteFile(fileID string, creds Credentials) error {
	if fileID == "" {
		return nil
	}
	data, err := a.call("POST", "/file/delete?pr=ucpro&fr=pc", nil, map[string]any{
		"filelist": []string{fileID},
	}, creds, "", 0)
	if err != nil {
		if isQuarkAlreadyDeleted(err) {
			return nil
		}
		return err
	}
	if taskID := asStr(data["task_id"]); taskID != "" {
		if werr := a.waitTask(taskID, creds); werr != nil && !isQuarkAlreadyDeleted(werr) {
			return werr
		}
	}
	return nil
}

func isQuarkAlreadyDeleted(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	for _, kw := range []string{"文件已经删除", "文件不存在", "file not found"} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

// DeleteFile 删除阿里云盘文件/目录（移入回收站）。
func (a *aliyunAdapter) DeleteFile(fileID string, creds Credentials) error {
	if fileID == "" {
		return nil
	}
	driveID := creds["driveId"]
	if driveID == "" {
		if u, err := a.call("/v2/user/get", map[string]any{}, creds, "", 12*time.Second); err == nil {
			driveID = firstNonEmpty(asStr(u["default_drive_id"]), asStr(u["defaultDriveId"]), asStr(u["drive_id"]))
		}
	}
	_, err := a.call("/adrive/v2/file/delete", map[string]any{
		"drive_id": driveID, "file_id": fileID,
	}, creds, "", 0)
	return err
}

// DeleteFile 删除百度网盘文件/目录。百度删除接口需要文件路径而非 fs_id，先通过 metainfo 查询。
func (a *baiduAdapter) DeleteFile(fileID string, creds Credentials) error {
	if fileID == "" {
		return nil
	}
	target := baiduAPI + "/rest/2.0/metainfo?method=getfilemeta&fs_id=" + url.QueryEscape(fileID) + "&app_id=" + baiduAppID
	res, err := core.DoRequest("GET", target, a.headers(creds), nil, 15*time.Second)
	if err != nil {
		return err
	}
	m, err := decodeResp(res)
	if err != nil {
		return err
	}
	if err := errOf(m, Baidu); err != nil {
		return err
	}
	list := asArr(m["list"])
	if len(list) == 0 {
		return &DriveError{Msg: "百度未返回文件路径", Drive: Baidu}
	}
	filePath := asStr(asMap(list[0])["path"])
	if filePath == "" {
		return &DriveError{Msg: "百度未返回文件路径", Drive: Baidu}
	}
	bd := creds["bdstoken"]
	if bd == "" {
		if tok, terr := a.bdstoken(creds); terr == nil {
			bd = tok
		}
	}
	filelist, err := json.Marshal([]string{filePath})
	if err != nil {
		return err
	}
	delURL := baiduAPI + "/rest/2.0/xpan/file?method=delete&app_id=" + baiduAppID + "&bdstoken=" + bd
	delRes, err := PostForm(delURL, url.Values{"filelist": {string(filelist)}}, a.headers(creds))
	if err != nil {
		return err
	}
	delMap, err := decodeResp(delRes)
	if err != nil {
		return err
	}
	return errOf(delMap, Baidu)
}

// DeleteFile 删除 115 网盘文件/目录（file_ids 为逗号分隔的 fid）。
func (a *pan115Adapter) DeleteFile(fileID string, creds Credentials) error {
	if fileID == "" {
		return nil
	}
	_, err := a.post("/files/delete", url.Values{"file_ids": {fileID}}, creds)
	return err
}
