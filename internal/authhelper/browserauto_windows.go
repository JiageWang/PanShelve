//go:build windows

package authhelper

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func browserUserDataDirs() []string {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		return nil
	}
	return []string{
		filepath.Join(local, "Google", "Chrome", "User Data"),
		filepath.Join(local, "Google", "Chrome Beta", "User Data"),
		filepath.Join(local, "Google", "Chrome Dev", "User Data"),
		filepath.Join(local, "Microsoft", "Edge", "User Data"),
		filepath.Join(local, "BraveSoftware", "Brave-Browser", "User Data"),
		filepath.Join(local, "Tencent", "QQBrowser", "User Data"),
		filepath.Join(local, "360Browser", "Browser", "User Data"),
		filepath.Join(local, "Chromium", "User Data"),
	}
}

func cookieMasterKey(localState string) []byte {
	b, err := os.ReadFile(localState)
	if err != nil {
		return nil
	}
	var state struct {
		OSCrypt struct {
			EncryptedKey string `json:"encrypted_key"`
		} `json:"os_crypt"`
	}
	// Local State 可能很大，只解析需要的字段
	if err := json.Unmarshal(b, &state); err != nil {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(state.OSCrypt.EncryptedKey)
	if err != nil || len(raw) <= 5 {
		return nil
	}
	if strings.EqualFold(string(raw[:5]), "DPAPI") {
		if dec, err := dpapiUnprotect(raw[5:]); err == nil {
			return dec
		}
		return nil
	}
	dec, _ := dpapiUnprotect(raw)
	return dec
}

func dpapiUnprotect(enc []byte) ([]byte, error) {
	if len(enc) == 0 {
		return nil, os.ErrInvalid
	}
	in := windows.DataBlob{Size: uint32(len(enc)), Data: &enc[0]}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, 0, &out); err != nil {
		return nil, err
	}
	if out.Size == 0 || out.Data == nil {
		return nil, os.ErrInvalid
	}
	buf := make([]byte, out.Size)
	copy(buf, unsafe.Slice(out.Data, out.Size))
	_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return buf, nil
}

func decryptCookieValue(enc []byte, host string, key []byte) (string, error) {
	if len(enc) > 3 && (string(enc[:3]) == "v10" || string(enc[:3]) == "v11") {
		if len(key) == 0 || len(enc) < 31 {
			return "", os.ErrInvalid
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return "", err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return "", err
		}
		nonce := enc[3:15]
		payload := enc[15:]
		// v11 使用 host_key 作为 AAD；v10 无 AAD，兼容两种 try
		orders := [][]byte{[]byte(host), nil}
		if string(enc[:3]) == "v10" {
			orders = [][]byte{nil, []byte(host)}
		}
		for _, aad := range orders {
			if plain, err := gcm.Open(nil, nonce, payload, aad); err == nil {
				return string(plain), nil
			}
		}
		return "", os.ErrInvalid
	}
	// 旧版 Chrome 直接使用 DPAPI 加密
	if plain, err := dpapiUnprotect(enc); err == nil {
		return string(plain), nil
	}
	return "", os.ErrInvalid
}
