package library

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/nzai/tingshu/internal/naming"
	"github.com/nzai/tingshu/internal/store"
)

// ErrBookExists 表示同作者同名的书已经在库里。
var ErrBookExists = errors.New("书已存在")

// ImportRequest 是导入一本 PDF 需要的全部信息。
type ImportRequest struct {
	PDFPath string
	Author  string
	Title   string
	TTS     BookTTS
}

// Import 把 PDF 收进书库并登记，不生成任何音频（懒生成）。
// 网页上传和命令行 add 走的是同一条路，避免两边行为分叉。
func Import(dataDir string, req ImportRequest) (Book, error) {
	author, title := naming.Clean(req.Author), naming.Clean(req.Title)
	if strings.TrimSpace(author) == "" || strings.TrimSpace(title) == "" {
		return Book{}, fmt.Errorf("作者和书名都不能为空")
	}
	dir := filepath.Join(dataDir, "library", author, title)
	if _, err := os.Stat(filepath.Join(dir, "book.json")); err == nil {
		return Book{}, fmt.Errorf("%w：%s/%s", ErrBookExists, author, title)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Book{}, err
	}
	if err := copyFile(req.PDFPath, filepath.Join(dir, "source.pdf")); err != nil {
		_ = os.RemoveAll(dir) // 半成品不留
		return Book{}, err
	}
	meta := BookJSON{Author: author, Title: title, TTS: req.TTS}
	if err := writeJSONFile(filepath.Join(dir, "book.json"), meta); err != nil {
		_ = os.RemoveAll(dir)
		return Book{}, err
	}
	return Book{ID: author + "/" + title, Author: author, Title: title, Dir: dir, TTS: req.TTS}, nil
}

// ResolveBook 把 "<作者>/<书名>" 解析成目录，并挡住越界路径。
// 三个入口（网页、rebuild、verify）以前各写了一份，只有一份做了校验。
func ResolveBook(dataDir, id string) (string, bool) {
	root := filepath.Join(dataDir, "library")
	full := filepath.Clean(filepath.Join(root, filepath.FromSlash(id)))
	if full == root || !strings.HasPrefix(full, root+string(os.PathSeparator)) {
		return "", false
	}
	if _, err := os.Stat(filepath.Join(full, "book.json")); err != nil {
		return "", false
	}
	return full, true
}

func writeJSONFile(path string, v any) error {
	return store.Save(path, v)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}
