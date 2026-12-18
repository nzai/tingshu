package server

import (
	"net/http"
	"os"
	"path/filepath"

	"github.com/nzai/tingshu/internal/util"
)

// handleDeleteBook 删除导入的一本书（PDF、音频、章节目录）。
// 如果作者目录下已经没有别的书了，连作者目录一起删掉。
func (s *Server) handleDeleteBook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete && r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "用 DELETE 或 POST")
		return
	}
	book := util.FirstNonEmpty(r.URL.Query().Get("book"), r.FormValue("book"))
	dir, ok := s.resolveBook(book)
	if !ok {
		writeErr(w, http.StatusNotFound, "没有这本书")
		return
	}
	if s.jobs.HasUnfinishedFor(book) {
		writeErr(w, http.StatusConflict, "这本书还有生成任务在排队或跑着，等它结束再删")
		return
	}
	authorDir := filepath.Dir(dir)
	if err := os.RemoveAll(dir); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.jobs.Forget(book)

	authorRemoved := false
	if entries, err := os.ReadDir(authorDir); err == nil && len(entries) == 0 {
		if err := os.Remove(authorDir); err == nil {
			authorRemoved = true
		}
	}
	writeJSONReply(w, map[string]any{
		"deleted": book, "authorRemoved": authorRemoved,
	})
}
