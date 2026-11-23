package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const cookieName = "ts"

// Authenticator 走"首次带 token → 换签名 cookie"的模式。
type Authenticator struct {
	Token  string
	Secret []byte
	TTL    time.Duration
}

// NewAuthenticator 读或生成 cookie 签名密钥。
//
// 密钥必须持久化：每次重启换密钥会让所有 90 天 cookie 失效，
// 手机上每次都要重新带 token 登录。
func NewAuthenticator(token string, dataDir string, ttl time.Duration) (*Authenticator, error) {
	if ttl <= 0 {
		ttl = 2160 * time.Hour
	}
	if token == "" {
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			return nil, err
		}
		token = hex.EncodeToString(raw)
	}
	secret, err := loadSecret(filepath.Join(dataDir, ".secret"))
	if err != nil {
		return nil, err
	}
	return &Authenticator{Token: token, Secret: secret, TTL: ttl}, nil
}

func loadSecret(path string) ([]byte, error) {
	if raw, err := os.ReadFile(path); err == nil {
		if b, err := hex.DecodeString(strings.TrimSpace(string(raw))); err == nil && len(b) >= 16 {
			return b, nil
		}
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, []byte(hex.EncodeToString(secret)), 0o600); err != nil {
		return nil, err
	}
	return secret, nil
}

func (a *Authenticator) sign(exp int64) string {
	mac := hmac.New(sha256.New, a.Secret)
	fmt.Fprintf(mac, "%d", exp)
	return hex.EncodeToString(mac.Sum(nil))
}

// Issue 生成 cookie 值。
func (a *Authenticator) Issue(now time.Time) string {
	exp := now.Add(a.TTL).Unix()
	return strconv.FormatInt(exp, 10) + "." + a.sign(exp)
}

// Valid 校验 cookie 值。
func (a *Authenticator) Valid(v string, now time.Time) bool {
	expStr, sig, ok := strings.Cut(v, ".")
	if !ok {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || exp < now.Unix() {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(sig), []byte(a.sign(exp))) == 1
}

// CheckToken 常数时间比较 URL 里的 token。
func (a *Authenticator) CheckToken(v string) bool {
	return subtle.ConstantTimeCompare([]byte(v), []byte(a.Token)) == 1
}
