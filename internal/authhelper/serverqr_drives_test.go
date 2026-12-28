package authhelper

import (
	"encoding/base64"
	"strings"
	"testing"

	"panshelve/internal/drives"
)

func TestAllDrivesSupportServerQR(t *testing.T) {
	for _, typ := range []drives.DriveType{drives.Quark, drives.Baidu, drives.Pan115, drives.Aliyun} {
		if !ServerQRSupported(typ) {
			t.Fatalf("%s 应支持纯服务端扫码", typ)
		}
	}
}

func TestStripJSONP(t *testing.T) {
	got := stripJSONP([]byte(`cb({"errno":0,"channel_v":"{}"})`))
	if !strings.HasPrefix(string(got), `{`) || !strings.HasSuffix(string(got), `}`) {
		t.Fatalf("未正确提取 JSON: %s", got)
	}
}

func TestPollQuarkQRStates(t *testing.T) {
	if _, status, _ := pollQuarkQR(""); status != "waiting" {
		// 无网络时保持等待而非误判失败
		t.Fatalf("网络异常应保持等待: %s", status)
	}
}

func TestPollBaiduQRWaitingWithoutSign(t *testing.T) {
	_, status, _ := pollBaiduQR(map[string]string{})
	if status != "failed" {
		t.Fatalf("缺少 sign 应返回 failed: %s", status)
	}
}

func TestQRDataURLIsPNG(t *testing.T) {
	s, err := qrDataURL("https://example.com/login")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s, "data:image/png;base64,") || len(s) < 100 {
		t.Fatalf("二维码图片格式不正确: %q", s[:min(60, len(s))])
	}
}

func TestParsePan115Status(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int
	}{
		{"新版顶层state=1+空data=等待扫码", `{"state":1,"code":0,"message":"","data":{}}`, 0},
		{"新版已扫码", `{"state":1,"code":0,"message":"","data":{"status":1}}`, 1},
		{"新版已确认", `{"state":1,"code":0,"message":"","data":{"status":2,"version":"1.0"}}`, 2},
		{"新版过期", `{"state":1,"code":0,"data":{"status":-1}}`, -1},
		{"新版取消", `{"state":1,"code":0,"data":{"status":-2}}`, -2},
		{"旧版顶层state=2", `{"state":2,"data":{}}`, 2},
	}
	for _, c := range cases {
		if got := parsePan115Status([]byte(c.raw)); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

func TestParsePan115Login(t *testing.T) {
	creds, status, _ := parsePan115Login([]byte(`{"state":1,"code":0,"data":{"cookie":{"UID":"u1","CID":"c1","SEID":"s1","KID":"k1"},"user_id":123}}`))
	if status != "success" || creds.Cookie() == "" {
		t.Fatalf("新版 data.cookie 解析失败: status=%s creds=%v", status, creds)
	}
	for _, k := range []string{"UID=u1", "CID=c1", "SEID=s1", "KID=k1"} {
		if !strings.Contains(creds.Cookie(), k) {
			t.Errorf("Cookie 缺少 %s: %s", k, creds.Cookie())
		}
	}
	creds, status, _ = parsePan115Login([]byte(`{"state":1,"data":{"UID":"u2","CID":"c2","SEID":"s2"}}`))
	if status != "success" || creds["cookie"] == "" {
		t.Fatalf("旧版平铺字段解析失败: status=%s", status)
	}
	_, status, msg := parsePan115Login([]byte(`{"state":0,"code":40101017,"message":"老乡验证失败！"}`))
	if status != "expired" || !strings.Contains(msg, "刷新二维码") {
		t.Fatalf("失效凭证应提示刷新二维码: status=%s msg=%s", status, msg)
	}
}

func TestParseAliyunBizExt(t *testing.T) {
	plain := `{"pds_login_result":{"accessToken":"at","refreshToken":"rt","user_id":"u1","defaultDriveId":"d1","nickName":"tester"}}`
	creds, msg := parseAliyunBizExt(base64.StdEncoding.EncodeToString([]byte(plain)))
	if msg != "" || creds["refreshToken"] != "rt" || creds["accessToken"] != "at" || creds["driveId"] != "d1" || creds["userId"] != "u1" {
		t.Fatalf("驼峰字段解析失败: creds=%v msg=%s", creds, msg)
	}
	plain2 := `{"pds_login_result":{"refreshToken":"rt2","user_id":"u2","default_drive_id":"d2"}}`
	creds, msg = parseAliyunBizExt(base64.RawStdEncoding.EncodeToString([]byte(plain2)))
	if msg != "" || creds["refreshToken"] != "rt2" || creds["driveId"] != "d2" {
		t.Fatalf("下划线字段/无填充 Base64 解析失败: creds=%v msg=%s", creds, msg)
	}
}
