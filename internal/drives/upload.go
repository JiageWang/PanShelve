package drives

import (
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"panshelve/internal/core"
)

// ErrUploadUnsupported 表示当前网盘适配器暂不支持写入同目录元数据文件。
var ErrUploadUnsupported = errors.New("该网盘暂不支持写入同目录元数据文件")

// TextUploader 由支持上传小文本文件的适配器实现，用于在媒体同目录写入元数据 sidecar。
type TextUploader interface {
	WriteTextFile(dirID, name, content string, creds Credentials) error
}

// SupportsTextUpload 判断适配器是否支持同目录元数据写入。
func SupportsTextUpload(t DriveType) bool {
	_, ok := adapters[t].(TextUploader)
	return ok
}

// WriteTextFile 在指定网盘目录写入一个小文本文件（存在同名文件时跳过，避免覆盖用户数据）。
func WriteTextFile(t DriveType, dirID, name, content string, creds Credentials) error {
	u, ok := adapters[t].(TextUploader)
	if !ok {
		return ErrUploadUnsupported
	}
	return u.WriteTextFile(dirID, name, content, creds)
}

// WriteTextFileOverwrite 写入同目录元数据文件；若已存在同名文件则先删除再上传，
// 使重新刮削得到的新元数据可以覆盖旧的 sidecar，而不会误删用户其它文件。
func WriteTextFileOverwrite(t DriveType, dirID, name, content string, creds Credentials) error {
	adapter, ok := adapters[t]
	if !ok {
		return ErrUploadUnsupported
	}
	if _, ok := adapter.(TextUploader); !ok {
		return ErrUploadUnsupported
	}
	if deleter, ok := adapter.(RemoteDeleter); ok && dirID != "" {
		if files, err := adapter.ListFiles(dirID, creds); err == nil {
			for _, f := range files {
				if !f.IsDir && strings.EqualFold(f.Name, name) {
					_ = deleter.DeleteFile(f.ID, creds)
				}
			}
		}
	}
	return WriteTextFile(t, dirID, name, content, creds)
}

// ReadTextFile 读取网盘中的小文本文件（如元数据 sidecar），通过下载直链获取内容。
func ReadTextFile(t DriveType, fileID string, creds Credentials) (string, error) {
	adapter, ok := adapters[t]
	if !ok {
		return "", fmt.Errorf("不支持的网盘类型: %s", t)
	}
	link, err := adapter.GetDownloadUrl(fileID, creds, nil)
	if err != nil {
		return "", err
	}
	if link == nil || link.URL == "" {
		return "", fmt.Errorf("网盘未返回文件下载地址")
	}
	res, err := core.DoRequest("GET", link.URL, link.Headers, nil, 15*time.Second)
	if err != nil {
		return "", err
	}
	if res.Status < 200 || res.Status >= 300 {
		return "", fmt.Errorf("读取网盘文本失败 HTTP %d", res.Status)
	}
	if len(res.RawBody) > 512<<10 {
		return "", fmt.Errorf("网盘文本文件过大，跳过读取")
	}
	return string(res.RawBody), nil
}

const quarkOSSUserAgent = "aliyun-sdk-js/6.6.1 Chrome 98.0.4758.80 on Windows 10 64-bit"

func quarkOSSDate() string {
	return time.Now().UTC().Format("Mon, 02 Jan 2006 15:04:05 GMT")
}

// WriteTextFile 为夸克实现小文件上传（pre → 分片授权 → OSS PUT → commit → finish）。
// 注意：pre 响应中 fid 是预分配的文件 ID，并非「文件已存在」；只有 finish=true 才是秒传。
func (a *quarkAdapter) WriteTextFile(dirID, name, content string, creds Credentials) error {
	if dirID == "" || name == "" {
		return errors.New("夸克上传缺少目标目录或文件名")
	}
	now := time.Now().UnixMilli()
	md5Sum := md5.Sum([]byte(content))
	sha1Sum := sha1.Sum([]byte(content))
	data, err := a.call("POST", "/file/upload/pre?pr=ucpro&fr=pc", nil, map[string]any{
		"pdir_fid": dirID, "file_name": name, "size": len(content), "file_size": len(content),
		"format_type": "application/octet-stream", "dir_path": "", "dir_init_lock": false,
		"ccp_hash_update": true,
		"md5":             hex.EncodeToString(md5Sum[:]), "sha1": hex.EncodeToString(sha1Sum[:]),
		"l_created_at": now, "l_updated_at": now,
	}, creds, "", 0)
	if err != nil {
		return err
	}
	taskID := asStr(data["task_id"])
	if asBool(data["finish"]) {
		if taskID != "" {
			return a.finishQuarkUpload(taskID, asStr(data["obj_key"]), creds)
		}
		return nil // 秒传成功
	}
	// 兼容旧式响应：upload.url 直接 PUT
	up := asMap(data["upload"])
	if upURL := firstNonEmpty(asStr(up["url"]), asStr(up["oss_url"])); upURL != "" {
		headers := map[string]string{}
		for k, v := range asMap(up["headers"]) {
			headers[k] = fmt.Sprint(v)
		}
		res, err := core.DoRequest("PUT", upURL, headers, []byte(content), 20*time.Second)
		if err != nil {
			return err
		}
		if res.Status >= 300 {
			return fmt.Errorf("夸克元数据上传失败 HTTP %d", res.Status)
		}
		if taskID != "" {
			return a.finishQuarkUpload(taskID, asStr(data["obj_key"]), creds)
		}
		return nil
	}
	// 新式 PDS 分片上传：/file/upload/auth 换取 OSS 授权，PUT 分片，再 commit + finish
	bucket, objKey, uploadID, authInfo := asStr(data["bucket"]), asStr(data["obj_key"]), asStr(data["upload_id"]), asStr(data["auth_info"])
	uploadHost := strings.TrimPrefix(strings.TrimPrefix(asStr(data["upload_url"]), "https://"), "http://")
	if bucket == "" || objKey == "" || uploadID == "" || authInfo == "" || uploadHost == "" || taskID == "" {
		return errors.New("夸克上传预请求未返回 OSS 上传参数")
	}
	ossURL := "https://" + bucket + "." + uploadHost + "/" + objKey
	mime := "application/octet-stream"
	ts := quarkOSSDate()
	partMeta := fmt.Sprintf("PUT\n\n%s\n%s\nx-oss-date:%s\nx-oss-user-agent:%s\n/%s/%s?partNumber=1&uploadId=%s",
		mime, ts, ts, quarkOSSUserAgent, bucket, objKey, uploadID)
	partAuth, err := a.call("POST", "/file/upload/auth?pr=ucpro&fr=pc", nil, map[string]any{
		"auth_info": authInfo, "auth_meta": partMeta, "task_id": taskID,
	}, creds, "", 0)
	if err != nil {
		return err
	}
	partKey := firstNonEmpty(asStr(partAuth["auth_key"]), asStr(partAuth["authorization"]))
	if partKey == "" {
		return errors.New("夸克未返回 OSS 分片上传授权")
	}
	res, err := core.DoRequest("PUT", ossURL+"?partNumber=1&uploadId="+url.QueryEscape(uploadID),
		map[string]string{
			"Authorization": partKey, "Content-Type": mime, "Referer": "https://pan.quark.cn/",
			"x-oss-date": ts, "x-oss-user-agent": quarkOSSUserAgent,
		}, []byte(content), 30*time.Second)
	if err != nil {
		return err
	}
	if res.Status >= 300 {
		return fmt.Errorf("夸克 OSS 分片上传失败 HTTP %d", res.Status)
	}
	etag := res.Header.Get("ETag")
	if etag == "" {
		return errors.New("夸克 OSS 未返回 ETag")
	}
	if etag == "finish" {
		return a.finishQuarkUpload(taskID, objKey, creds)
	}
	xmlBody := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>%s</ETag></Part></CompleteMultipartUpload>`, etag)
	xmlMD5 := md5.Sum([]byte(xmlBody))
	contentMD5 := base64.StdEncoding.EncodeToString(xmlMD5[:])
	cbJSON, _ := json.Marshal(asMap(data["callback"]))
	cbB64 := base64.StdEncoding.EncodeToString(cbJSON)
	ts = quarkOSSDate()
	commitMeta := fmt.Sprintf("POST\n%s\napplication/xml\n%s\nx-oss-callback:%s\nx-oss-date:%s\nx-oss-user-agent:%s\n/%s/%s?uploadId=%s",
		contentMD5, ts, cbB64, ts, quarkOSSUserAgent, bucket, objKey, uploadID)
	commitAuth, err := a.call("POST", "/file/upload/auth?pr=ucpro&fr=pc", nil, map[string]any{
		"auth_info": authInfo, "auth_meta": commitMeta, "task_id": taskID,
	}, creds, "", 0)
	if err != nil {
		return err
	}
	commitKey := firstNonEmpty(asStr(commitAuth["auth_key"]), asStr(commitAuth["authorization"]))
	if commitKey == "" {
		return errors.New("夸克未返回 OSS 提交授权")
	}
	cres, err := core.DoRequest("POST", ossURL+"?uploadId="+url.QueryEscape(uploadID),
		map[string]string{
			"Authorization": commitKey, "Content-MD5": contentMD5, "Content-Type": "application/xml",
			"x-oss-callback": cbB64, "x-oss-date": ts, "x-oss-user-agent": quarkOSSUserAgent,
			"Referer": "https://pan.quark.cn/",
		}, []byte(xmlBody), 30*time.Second)
	if err != nil {
		return err
	}
	if cres.Status >= 300 {
		return fmt.Errorf("夸克 OSS 提交上传失败 HTTP %d: %s", cres.Status, cres.Text()[:min(160, len(cres.Text()))])
	}
	return a.finishQuarkUpload(taskID, objKey, creds)
}

func (a *quarkAdapter) finishQuarkUpload(taskID, objKey string, creds Credentials) error {
	if taskID == "" {
		return nil
	}
	if _, err := a.call("POST", "/file/upload/finish?pr=ucpro&fr=pc", nil, map[string]any{
		"obj_key": objKey, "task_id": taskID,
	}, creds, "", 0); err != nil {
		return err
	}
	return a.waitTask(taskID, creds)
}
