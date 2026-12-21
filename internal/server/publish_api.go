package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/nzai/tingshu/internal/publish"
)

const publishPathPrefix = "/api/publish/"

// publishRouter 按原始转义路径分派发布接口。不用 http.ServeMux：
// 它会在匹配前清理路径，破坏 %2F 检测；这里先按 "/" 切段再逐段解码并校验。
func (s *Server) publishRouter(w http.ResponseWriter, r *http.Request) {
	escaped := r.URL.EscapedPath()
	if !strings.HasPrefix(escaped, publishPathPrefix) {
		s.writePublishError(w, &publish.APIError{StatusCode: http.StatusNotFound, Code: "not_found"})
		return
	}
	rest := strings.TrimPrefix(escaped, publishPathPrefix)
	var segs []string
	if rest != "" {
		for _, raw := range strings.Split(rest, "/") {
			seg, err := url.PathUnescape(raw)
			if err != nil {
				s.writePublishError(w, &publish.APIError{StatusCode: http.StatusUnprocessableEntity, Code: "invalid_path"})
				return
			}
			segs = append(segs, seg)
		}
	}

	switch {
	case len(segs) == 3 && segs[0] == "books":
		if r.Method != http.MethodGet {
			s.methodNotAllowed(w)
			return
		}
		s.handlePublishBookStatus(w, segs[1], segs[2])
	case len(segs) == 6 && segs[0] == "books" && segs[3] == "chapters" && segs[5] == "begin":
		if r.Method != http.MethodPost {
			s.methodNotAllowed(w)
			return
		}
		num, err := strconv.Atoi(segs[4])
		if err != nil || num <= 0 || !validSegment(segs[1]) || !validSegment(segs[2]) {
			s.writePublishError(w, &publish.APIError{StatusCode: http.StatusUnprocessableEntity, Code: "invalid_path"})
			return
		}
		s.handlePublishBegin(w, r, segs[1], segs[2], num)
	case len(segs) == 4 && segs[0] == "uploads" && segs[2] == "files":
		if r.Method != http.MethodPut {
			s.methodNotAllowed(w)
			return
		}
		s.handlePublishUploadFile(w, r, segs[1], segs[3])
	case len(segs) == 3 && segs[0] == "uploads" && segs[2] == "commit":
		if r.Method != http.MethodPost {
			s.methodNotAllowed(w)
			return
		}
		s.handlePublishCommit(w, r, segs[1])
	case len(segs) == 3 && segs[0] == "uploads" && segs[2] == "abort":
		if r.Method != http.MethodPost {
			s.methodNotAllowed(w)
			return
		}
		s.handlePublishAbort(w, r, segs[1])
	default:
		s.writePublishError(w, &publish.APIError{StatusCode: http.StatusNotFound, Code: "not_found"})
	}
}

func (s *Server) methodNotAllowed(w http.ResponseWriter) {
	s.writePublishError(w, &publish.APIError{StatusCode: http.StatusMethodNotAllowed, Code: "method_not_allowed"})
}

// handlePublishBookStatus 返回整本书各章的已持久化状态与内容哈希。
func (s *Server) handlePublishBookStatus(w http.ResponseWriter, author, title string) {
	if !validSegment(author) || !validSegment(title) {
		s.writePublishError(w, &publish.APIError{StatusCode: http.StatusUnprocessableEntity, Code: "invalid_path"})
		return
	}
	status, err := s.publishBookStatus(author, title)
	if err != nil {
		s.writePublishError(w, err)
		return
	}
	writePublishJSON(w, http.StatusOK, status)
}

func (s *Server) publishBookStatus(author, title string) (*publish.BookStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.expireUploadsLocked(s.now()); err != nil {
		// 过期清理失败不阻断状态查询：存量的可列状态仍应可读。
		s.logf("publish status 过期清理 %s/%s 失败: %v\n", author, title, err)
	}

	bookDir := s.bookDir(author, title)
	bookExists := false
	if fi, err := os.Stat(bookDir); err == nil && fi.IsDir() {
		bookExists = true
	}
	// 只有 absent tombstone 的记录不算书存在。
	if !bookExists && !s.hasStateRecordsLocked(author, title) {
		return nil, &publish.APIError{StatusCode: http.StatusNotFound, Code: "not_found"}
	}

	nums := map[int]bool{}
	if entries, err := os.ReadDir(filepath.Join(bookDir, "chapters")); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			n, err := strconv.Atoi(e.Name())
			if err != nil || n <= 0 {
				continue
			}
			nums[n] = true
		}
	}
	if entries, err := os.ReadDir(filepath.Join(s.cfg.DataDir, "state", author, title)); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			n, err := chapterNumFromStateFile(e.Name())
			if err != nil {
				continue
			}
			// 只认规范文件名 <NN>.json（与 effectiveStateLocked 读取的路径一致）。
			if e.Name() != fmt.Sprintf("%02d.json", n) {
				continue
			}
			nums[n] = true
		}
	}
	sorted := make([]int, 0, len(nums))
	for n := range nums {
		sorted = append(sorted, n)
	}
	sort.Ints(sorted)

	status := &publish.BookStatus{
		Author:   author,
		Title:    title,
		Chapters: make([]publish.ChapterStatus, 0, len(sorted)),
	}
	if b, err := loadBookJSON(s.bookJSONPath(author, title)); err == nil {
		if b.Author != "" {
			status.Author = b.Author
		}
		if b.Title != "" {
			status.Title = b.Title
		}
	}
	for _, num := range sorted {
		state := s.effectiveStateLocked(author, title, num)
		if state == publish.StateAbsent {
			continue
		}
		var hash string
		if st, ok := s.readStateLocked(author, title, num); ok {
			hash = st.Hash
		}
		if hash == "" && state == publish.StateReady {
			// 旧数据没有状态记录：从章节目录只读计算内容哈希，不改磁盘。
			if built, err := publish.BuildManifest(s.libraryChapterDir(author, title, num)); err == nil {
				hash = built.Hash
			}
		}
		status.Chapters = append(status.Chapters, publish.ChapterStatus{
			Num: num, State: state, Hash: hash,
		})
	}
	return status, nil
}

func (s *Server) handlePublishBegin(w http.ResponseWriter, r *http.Request, author, title string, num int) {
	if !validSegment(author) || !validSegment(title) || num <= 0 {
		s.writePublishError(w, &publish.APIError{StatusCode: http.StatusUnprocessableEntity, Code: "invalid_path"})
		return
	}
	var m publish.ChapterManifest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&m); err != nil {
		s.writePublishError(w, &publish.APIError{StatusCode: http.StatusUnprocessableEntity, Code: "bad_request"})
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		s.writePublishError(w, &publish.APIError{StatusCode: http.StatusUnprocessableEntity, Code: "bad_request"})
		return
	}
	sess, err := s.beginUpload(author, title, num, m)
	if err != nil {
		s.writePublishError(w, err)
		return
	}
	writePublishJSON(w, http.StatusOK, publish.BeginResponse{
		UploadID: sess.UploadID, State: publish.StateUploading,
	})
}

func (s *Server) handlePublishUploadFile(w http.ResponseWriter, r *http.Request, uploadID, path string) {
	if !validSegment(uploadID) || !validSegment(path) || !publish.IsAllowedFile(path) {
		s.writePublishError(w, &publish.APIError{StatusCode: http.StatusUnprocessableEntity, Code: "invalid_path"})
		return
	}
	sha := r.URL.Query().Get("sha256")
	n, err := s.stageUploadFile(uploadID, path, sha, r.Body)
	if err != nil {
		s.writePublishError(w, err)
		return
	}
	writePublishJSON(w, http.StatusOK, struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	}{Path: path, SHA256: sha, Size: n})
}

func (s *Server) handlePublishCommit(w http.ResponseWriter, r *http.Request, uploadID string) {
	if !validSegment(uploadID) {
		s.writePublishError(w, &publish.APIError{StatusCode: http.StatusUnprocessableEntity, Code: "invalid_path"})
		return
	}
	resp, err := s.commitUpload(uploadID)
	if err != nil {
		s.writePublishError(w, err)
		return
	}
	writePublishJSON(w, http.StatusOK, resp)
}

func (s *Server) handlePublishAbort(w http.ResponseWriter, r *http.Request, uploadID string) {
	if !validSegment(uploadID) {
		s.writePublishError(w, &publish.APIError{StatusCode: http.StatusUnprocessableEntity, Code: "invalid_path"})
		return
	}
	state, err := s.abortUpload(uploadID)
	if err != nil {
		s.writePublishError(w, err)
		return
	}
	writePublishJSON(w, http.StatusOK, map[string]string{"state": state})
}

// writePublishJSON 写发布接口的 JSON 响应。
func writePublishJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writePublishError 把错误映射成契约错误体；非 APIError 一律 500 internal_error，
// 细节只写访问日志，不返回给客户端。
func (s *Server) writePublishError(w http.ResponseWriter, err error) {
	var apiErr *publish.APIError
	if errors.As(err, &apiErr) {
		writePublishJSON(w, apiErr.StatusCode, publish.ErrorResponse{
			Error: apiErr.Code, Detail: apiErr.Detail,
		})
		return
	}
	s.logf("publish 内部错误: %v\n", err)
	writePublishJSON(w, http.StatusInternalServerError, publish.ErrorResponse{Error: "internal_error"})
}
