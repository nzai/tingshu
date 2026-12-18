package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"

	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/pipeline"

	"github.com/nzai/tingshu/internal/util"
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
	author := util.FirstNonEmpty(r.FormValue("author"), meta["Author"])
	title := util.FirstNonEmpty(r.FormValue("title"), meta["Title"])
	if author == "" || title == "" {
		writeErr(w, http.StatusBadRequest,
			"这本书的 PDF 元数据里没有作者或书名，请在表单里填一下")
		return
	}
	// 导入时就定好配音：引擎/音色/语速都可由前端指定，缺省回落到配置默认。
	engineID := util.FirstNonEmpty(r.FormValue("engine"), s.cfg.TTS.DefaultEngine)
	if _, ok := s.deps.Engines[engineID]; !ok {
		engineID = s.cfg.TTS.DefaultEngine
	}
	voice := util.FirstNonEmpty(r.FormValue("voice"), s.cfg.TTS.DefaultVoice)
	rate := util.FirstNonEmpty(r.FormValue("rate"), s.cfg.TTS.DefaultRate)
	book, err := library.Import(s.cfg.DataDir, library.ImportRequest{
		PDFPath: tmp.Name(), Author: author, Title: title,
		TTS: library.BookTTS{Engine: engineID, Voice: voice, Rate: rate},
	})
	if errors.Is(err, library.ErrBookExists) {
		writeErr(w, http.StatusConflict, "已经有一本同名的书："+author+"/"+title)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	n, err := pipeline.EnsureChapters(r.Context(), s.deps, book.Dir, "")
	if err != nil {
		// 认不出章节就整本回滚，别留一个半成品目录挡着下次导入
		_ = os.RemoveAll(book.Dir)
		writeErr(w, http.StatusUnprocessableEntity,
			"认不出章节："+err.Error()+"（可以在命令行用 --pages 指定页码后重试）")
		return
	}
	writeJSONReply(w, map[string]any{
		"book": book.ID, "author": author, "title": title,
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
	book := util.FirstNonEmpty(body.Book, r.FormValue("book"), r.URL.Query().Get("book"))
	if _, ok := s.resolveBook(book); !ok {
		writeErr(w, http.StatusNotFound, "没有这本书")
		return
	}
	nStr := util.FirstNonEmpty(strconv.Itoa(body.N), r.FormValue("n"), r.URL.Query().Get("n"))
	n, err := strconv.Atoi(nStr)
	if err != nil || n <= 0 {
		writeErr(w, http.StatusBadRequest, "章号不对")
		return
	}
	if existing := s.jobs.UnfinishedFor(book, n); existing != nil {
		writeJSONReply(w, existing) // 已经在排队/生成：不重复建任务
		return
	}
	job := s.jobs.Start(book, n, "")
	writeJSONReply(w, job)
}

// handleBuildAll 把整本书排进队列（Chapter=0 表示这本书的所有章）。
// 已经生成过的章节会命中缓存直接跳过，所以重复点只是补缺。
func (s *Server) handleBuildAll(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Book string `json:"book"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	book := util.FirstNonEmpty(body.Book, r.FormValue("book"), r.URL.Query().Get("book"))
	if _, ok := s.resolveBook(book); !ok {
		writeErr(w, http.StatusNotFound, "没有这本书")
		return
	}
	if existing := s.jobs.UnfinishedFor(book, 0); existing != nil {
		writeJSONReply(w, existing) // 全书任务已经在跑：不重复建任务
		return
	}
	job := s.jobs.Start(book, 0, "")
	writeJSONReply(w, job)
}

// handleJobs 列出正在跑的任务（前端显示进度与剩余时间）。
func (s *Server) handleJobs(w http.ResponseWriter, r *http.Request) {
	writeJSONReply(w, map[string]any{"jobs": s.jobs.Active()})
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

var _ = fmt.Sprintf
var _ = context.Background
