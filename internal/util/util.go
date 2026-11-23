// Package util 放那些"每个包都想要、但只该有一份"的小工具。
//
// 之前 firstNonEmpty 有三份（一份 trim、两份不 trim），fileExists 有两份
// （一份只看存在、一份还要求非空），行为不一致很容易埋雷。
package util

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
)

// FirstNonEmpty 返回第一个去掉空白后非空的字符串。返回值保留原样（不 trim），
// 判断时 trim——这样 " a " 能被识别为有内容，但不会被静默改掉。
func FirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// FileExists 只判断存在且是常规文件。
func FileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// FileNonEmpty 额外要求大小 > 0（音频这类"0 字节即失败"的场景用）。
func FileNonEmpty(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}

// Truncate 按字节截断并加省略号，用于日志和错误信息。
func Truncate(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// ShortHash 取内容哈希前 8 字节，用作缓存键。
func ShortHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}
