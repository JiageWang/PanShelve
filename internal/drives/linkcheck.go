package drives

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/url"
	"strings"
	"time"

	"panshelve/internal/core"
)

// LinkCheckResult 表示分享链接是否仍然有效。
// Valid=true 表示确认可用；Valid=false 且 Dead=true 表示确认失效（过期/删除/提取码错误/不存在）；
// Dead=false 表示网络/账号类不确定错误，调用方不应据此过滤掉链接。
type LinkCheckResult struct {
	Valid  bool
	Dead   bool
	Reason string
}

// deadLinkKeywords 命中这些关键词说明是分享链接本身失效，而非网络/代理/登录态问题。
var deadLinkKeywords = []string{
	"失效", "过期", "不存在", "已删除", "取消分享", "提取码", "密码错误",
	"未返回 stoken", "未返回 share_token", "分享不存在", "链接无效", "链接已",
	"分享已", "文件不存在", "not found", "share not exist", "expired",
	"invalid share", "share_code", "pwd_id", "403", "404", "410",
}

// transientLinkKeywords 命中这些词说明是网络/上游限流/登录态临时问题，不能判为失效。
var transientLinkKeywords = []string{
	"timeout", "eof", "connection", "proxyconnect", "no such host",
	"登录态", "请重新登录", "401", "429", "503", "too many", "rate limit",
	"无法连接外部站点", "i/o timeout", "tls handshake",
}

// IsDeadLinkError 判断错误是否明确指向分享链接失效。
func IsDeadLinkError(err error) bool {
	if err == nil {
		return false
	}
	var de *DriveError
	if errors.As(err, &de) && (de.Status == 404 || de.Status == 410 || de.Status == 403) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, kw := range transientLinkKeywords {
		if strings.Contains(msg, kw) {
			return false
		}
	}
	for _, kw := range deadLinkKeywords {
		if strings.Contains(msg, kw) {
			return true
		}
	}
	return false
}

// CheckShareLinkCtx 轻量校验一个分享链接是否仍有效，只请求 stoken/分享信息首屏，不递归列举整个分享目录。
// 仅当确定是链接失效时返回 Valid=false,Dead=true；网络/代理/账号类错误一律不做失效判定。
func CheckShareLinkCtx(ctx context.Context, share *ShareParseResult, creds Credentials) LinkCheckResult {
	if share == nil || share.ShareCode == "" {
		return LinkCheckResult{Dead: true, Reason: "分享码为空"}
	}
	var err error
	switch share.Drive {
	case Quark:
		err = checkQuarkLink(ctx, share, creds)
	case Baidu:
		err = checkBaiduLink(ctx, share, creds)
	case Aliyun:
		err = checkAliyunLink(ctx, share, creds)
	case Pan115:
		err = checkPan115Link(ctx, share, creds)
	default:
		return LinkCheckResult{}
	}
	if err == nil {
		return LinkCheckResult{Valid: true}
	}
	if IsDeadLinkError(err) {
		return LinkCheckResult{Dead: true, Reason: err.Error()}
	}
	return LinkCheckResult{Reason: err.Error()}
}

// CheckShareLink 是 CheckShareLinkCtx 的无 context 版本。
func CheckShareLink(share *ShareParseResult, creds Credentials) LinkCheckResult {
	return CheckShareLinkCtx(context.Background(), share, creds)
}

func checkJSONResp(res core.Resp, t DriveType) (map[string]any, error) {
	m, err := decodeResp(res)
	if err != nil {
		return nil, err
	}
	if res.Status < 200 || res.Status >= 300 {
		return nil, &DriveError{Msg: html.UnescapeString(asStr(m["message"])) + " HTTP " + itoa(res.Status),
			Drive: t, Status: res.Status}
	}
	if code := asInt64(m["code"]); code != 0 && code != 200 {
		return nil, &DriveError{Msg: html.UnescapeString(asStr(m["message"])), Drive: t, Code: asStr(m["code"]), Status: res.Status}
	}
	return asMap(m["data"]), nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	buf := [20]byte{}
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func checkQuarkLink(ctx context.Context, share *ShareParseResult, creds Credentials) error {
	qa := &quarkAdapter{}
	target := quarkAPI + "/share/sharepage/token?pr=ucpro&fr=pc"
	payload := map[string]any{
		"purl": share.ShareCode, "pwd_id": share.ShareCode, "passcode": share.Passcode,
		"support_visit_limit_private_share": true,
	}
	b, _ := json.Marshal(payload)
	h := qa.headers(creds, "")
	h["Content-Type"] = "application/json"
	res, err := core.DoRequestCtx(ctx, "POST", target, h, b, 12*time.Second)
	if err != nil {
		return err
	}
	data, err := checkJSONResp(res, Quark)
	if err != nil {
		return err
	}
	if asStr(data["stoken"]) == "" {
		return &DriveError{Msg: "夸克未返回 stoken，提取码可能错误或链接已失效", Drive: Quark}
	}
	return nil
}

func checkBaiduLink(ctx context.Context, share *ShareParseResult, creds Credentials) error {
	ba := &baiduAdapter{}
	target := baiduAPI + "/s/" + share.ShareCode
	if share.Passcode != "" {
		target += "?pwd=" + share.Passcode
	}
	res, err := core.DoRequestCtx(ctx, "GET", target, ba.headers(creds), nil, 12*time.Second)
	if err != nil {
		return err
	}
	if res.Status == 404 || res.Status == 410 {
		return &DriveError{Msg: "百度分享链接已失效或不存在", Drive: Baidu, Status: res.Status}
	}
	if len(reShareID.FindStringSubmatch(res.Text())) < 2 || len(reUK.FindStringSubmatch(res.Text())) < 2 {
		return &DriveError{Msg: "百度分享链接解析失败：可能已失效或需要提取码", Drive: Baidu}
	}
	return nil
}

func checkAliyunLink(ctx context.Context, share *ShareParseResult, creds Credentials) error {
	aa := &aliyunAdapter{}
	target := aliyunAPI + "/v2/share_link/get_share_token"
	b, _ := json.Marshal(map[string]any{"share_id": share.ShareCode, "share_pwd": share.Passcode})
	h := aa.headers(creds, "")
	h["Content-Type"] = "application/json"
	res, err := core.DoRequestCtx(ctx, "POST", target, h, b, 12*time.Second)
	if err != nil {
		return err
	}
	data, err := checkJSONResp(res, Aliyun)
	if err != nil {
		return err
	}
	if asStr(data["share_token"]) == "" {
		return &DriveError{Msg: "阿里云盘未返回 share_token，提取码可能错误或链接已失效", Drive: Aliyun}
	}
	return nil
}

func checkPan115Link(ctx context.Context, share *ShareParseResult, creds Credentials) error {
	pa := &pan115Adapter{}
	form := url.Values{"share_code": {share.ShareCode}, "receive_code": {share.Passcode}}
	h := pa.headers(creds)
	h["Content-Type"] = "application/x-www-form-urlencoded; charset=UTF-8"
	res, err := core.DoRequestCtx(ctx, "POST", "https://webapi.115.com/share/share_info", h, []byte(form.Encode()), 12*time.Second)
	if err != nil {
		return err
	}
	m, err := decodeResp(res)
	if err != nil {
		return err
	}
	if res.Status < 200 || res.Status >= 300 {
		return &DriveError{Msg: html.UnescapeString(asStr(m["message"])) + " HTTP " + itoa(res.Status), Drive: Pan115, Status: res.Status}
	}
	if asInt64(m["state"]) != 0 || asBool(m["err"]) {
		return &DriveError{Msg: html.UnescapeString(asStr(m["message"])) + " 115 分享链接已失效或提取码错误", Drive: Pan115}
	}
	data := asMap(m["data"])
	if len(asArr(data["file"])) == 0 && len(asArr(asMap(data["share_info"])["file"])) == 0 && asStr(data["cid"]) == "" {
		return &DriveError{Msg: "115 分享链接已失效或提取码错误", Drive: Pan115}
	}
	return nil
}

// DeadLinkReasonFromError 供 pipeline 在转存失败时把确认失效的链接写入缓存。
func DeadLinkReasonFromError(err error) string {
	if err != nil && IsDeadLinkError(err) {
		return core.FriendlyNetError(err)
	}
	return ""
}
