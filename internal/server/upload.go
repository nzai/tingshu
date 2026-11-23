package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/naming"
	"github.com/nzai/tingshu/internal/pipeline"
)

// handleUpload 收一本 PDF：存盘、读元数据、认章节，不生成音频（懒生成）。
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	limit := int64(s.cfg.Limits.UploadMB) << 20
	if limit <= 0 {
		limit = 300 << 20
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit+1<<20)
	if err := r.ParseMultipartForm(limit); err != nil {
		writeErr(w, http.StatusBadRequest, "上传失败（可能超过大小上限）: "+err.Error())
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "没有收到 PDF 文件")
		return
	}
	defer file.Close()

	tmp, err := os.CreateTemp("", "upload-*.pdf")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer os.Remove(tmp.Name())
	size, err := io.Copy(tmp, file)
	tmp.Close()
	if err != nil || size == 0 {
		writeErr(w, http.StatusBadRequest, "文件是空的")
		return
	}

	meta, _ := s.ext.Metadata(r.Context(), tmp.Name())
	author := firstNonEmpty(r.FormValue("author"), meta["Author"])
	title := firstNonEmpty(r.FormValue("title"), meta["Title"])
	if author == "" || title == "" {
		writeErr(w, http.StatusBadRequest,
			"这本书的 PDF 元数据里没有作者或书名，请在表单里填一下")
		return
	}
	author, title = naming.Clean(author), naming.Clean(title)
	bookDir := filepath.Join(s.libraryRoot(), author, title)
	if _, statErr := os.Stat(bookDir); statErr == nil {
		writeErr(w, http.StatusConflict, "已经有一本同名的书："+author+"/"+title)
		return
	}
	if err := os.MkdirAll(bookDir, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := os.Rename(tmp.Name(), filepath.Join(bookDir, "source.pdf")); err != nil {
		// 跨设备时 rename 会失败，退回复制
		if err := copyFile(tmp.Name(), filepath.Join(bookDir, "source.pdf")); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	book := library.BookJSON{Author: author, Title: title,
		TTS: library.BookTTS{
			Engine: s.cfg.TTS.DefaultEngine,
			Voice:  s.cfg.TTS.DefaultVoice,
			Rate:   s.cfg.TTS.DefaultRate,
		}}
	if err := writeJSONFile(filepath.Join(bookDir, "book.json"), book); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	n, err := pipeline.EnsureChapters(r.Context(), s.deps, bookDir, "")
	if err != nil {
		// 认不出章节就整本回滚，别留一个半成品目录挡着下次导入
		_ = os.RemoveAll(bookDir)
		writeErr(w, http.StatusUnprocessableEntity,
			"认不出章节："+err.Error()+"（可以在命令行用 --pages 指定页码后重试）")
		return
	}
	writeJSONReply(w, map[string]any{
		"book": author + "/" + title, "author": author, "title": title,
		"chapters": n, "bytes": size, "filename": header.Filename,
	})
}

// handleBuild 排队生成一章。
func (s *Server) handleBuild(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Book string `json:"book"`
		N    int    `json:"n"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body) // 前端发的是 JSON；表单/查询参数仍然兜底
	book := firstNonEmpty(body.Book, r.FormValue("book"), r.URL.Query().Get("book"))
	if _, ok := s.resolveBook(book); !ok {
		writeErr(w, http.StatusNotFound, "没有这本书")
		return
	}
	nStr := firstNonEmpty(strconv.Itoa(body.N), r.FormValue("n"), r.URL.Query().Get("n"))
	n, err := strconv.Atoi(nStr)
	if err != nil || n <= 0 {
		writeErr(w, http.StatusBadRequest, "章号不对")
		return
	}
	job := s.jobs.Start(book, n)
	writeJSONReply(w, job)
}

// handleJob 查任务状态，前端 2 秒轮一次。
func (s *Server) handleJob(w http.ResponseWriter, r *http.Request) {
	job, ok := s.jobs.Get(r.URL.Query().Get("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "没有这个任务")
		return
	}
	writeJSONReply(w, job)
}

func writeJSONFile(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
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

var _ = fmt.Sprintf
var _ = context.Background
