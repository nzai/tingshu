// Package naming 负责把作者/书名变成合法、稳定、可读的文件系统名字。
//
// 规则见 spec：全角替代非法字符、删控制字符、去首尾空格与点、
// 保留名前加下划线、超 80 字节截断加省略号、NFC 归一化。
package naming

import (
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

const maxBytes = 80

var (
	replacer = strings.NewReplacer(
		"/", "／",
		"\\", "＼",
		":", "：",
		"*", "＊",
		"?", "？",
		"\"", "＂",
		"<", "＜",
		">", "＞",
		"|", "｜",
	)
	reserved = map[string]bool{
		"CON": true, "PRN": true, "AUX": true, "NUL": true,
		"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
		"COM6": true, "COM7": true, "COM8": true, "COM9": true,
		"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
		"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	}
)

// Clean 返回可以安全落盘的名字。空输入返回 未命名-<unix>。
func Clean(s string) string {
	s = norm.NFC.String(s)
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = replacer.Replace(s)
	s = strings.Trim(s, " .")
	if s == "" {
		return fmt.Sprintf("未命名-%d", time.Now().Unix())
	}
	base := s
	if i := strings.Index(s, "."); i > 0 {
		base = s[:i]
	}
	if reserved[strings.ToUpper(base)] {
		s = "_" + s
	}
	if len(s) > maxBytes {
		s = cutUTF8(s, maxBytes-3) + "…"
	}
	return s
}

// BookDir 返回 <作者>/<书名>，两段都先 Clean。用系统分隔符。
func BookDir(author, title string) string {
	return Clean(author) + string(os.PathSeparator) + Clean(title)
}

func cutUTF8(s string, n int) string {
	if n <= 0 {
		return ""
	}
	b := []byte(s)
	if len(b) <= n {
		return s
	}
	for n > 0 && b[n]&0xC0 == 0x80 {
		n--
	}
	return string(b[:n])
}
