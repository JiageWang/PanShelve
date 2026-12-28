//go:build !windows

package authhelper

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/crypto/pbkdf2"
)

func browserUserDataDirs() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	if runtime.GOOS == "darwin" {
		app := filepath.Join(home, "Library", "Application Support")
		return []string{
			filepath.Join(app, "Google", "Chrome"),
			filepath.Join(app, "Microsoft Edge"),
			filepath.Join(app, "Chromium"),
			filepath.Join(app, "BraveSoftware", "Brave-Browser"),
		}
	}
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		cfg = filepath.Join(home, ".config")
	}
	return []string{
		filepath.Join(cfg, "google-chrome"),
		filepath.Join(cfg, "microsoft-edge"),
		filepath.Join(cfg, "chromium"),
		filepath.Join(cfg, "BraveSoftware", "Brave-Browser"),
	}
}

func cookieMasterKey(_ string) []byte {
	if runtime.GOOS == "linux" {
		return pbkdf2.Key([]byte("peanuts"), []byte("saltysalt"), 1, 16, sha1.New)
	}
	return nil
}

func decryptCookieValue(enc []byte, _ string, key []byte) (string, error) {
	if runtime.GOOS != "linux" || len(key) == 0 || len(enc) < 16 || !strings.HasPrefix(string(enc), "v10") {
		return "", os.ErrInvalid
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	plain := make([]byte, len(enc)-3)
	cipher.NewCBCDecrypter(block, []byte("                ")).CryptBlocks(plain, enc[3:])
	if n := len(plain); n > 0 {
		pad := int(plain[n-1])
		if pad > 0 && pad <= aes.BlockSize && pad <= n {
			plain = plain[:n-pad]
		}
	}
	return string(plain), nil
}
