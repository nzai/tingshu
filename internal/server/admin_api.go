package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/publish"
	"github.com/nzai/tingshu/internal/store"
)

const adminPathPrefix = "/api/library/admin/"

type adminChapter struct {
	Num     int     `json:"num"`
	Title   string  `json:"title"`
	State   string  `json:"state"`
	Seconds float64 `json:"seconds"`
	Hash    string  `json:"hash"`
}

type adminBook struct {
	ID           string         `json:"id"`
	Author       string         `json:"author"`
	Title        string         `json:"title"`
	TotalSeconds float64        `json:"total_seconds"`
	Chapters     []adminChapter `json:"chapters"`
}

type adminBooksReply struct {
	Books []adminBook `json:"books"`
}

// adminRouter 按原始转义路径分派书库维护接口。先校验每段合法与章号为正整数，
// 再匹配路由与方法；错误统一写成 {"error":"<code>"}。
func (s *Server) adminRouter(w http.ResponseWriter, r *http.Request) {
	escaped := r.URL.EscapedPath()
	if !strings.HasPrefix(escaped, adminPathPrefix) {
		writeErr(w, http.StatusNotFound, "not_found")
		return
	}
	rest := strings.TrimPrefix(escaped, adminPathPrefix)
	var segs []string
	if rest != "" {
		for _, raw := range strings.Split(rest, "/") {
			seg, err := url.PathUnescape(raw)
			if err != nil {
				writeErr(w, http.StatusUnprocessableEntity, "invalid_path")
				return
			}
			segs = append(segs, seg)
		}
	}
	for _, seg := range segs {
		if !validSegment(seg) {
			writeErr(w, http.StatusUnprocessableEntity, "invalid_path")
			return
		}
	}
	var num int
	if len(segs) >= 5 && segs[0] == "books" && segs[3] == "chapters" {
		n, err := strconv.Atoi(segs[4])
		if err != nil || n <= 0 {
			writeErr(w, http.StatusUnprocessableEntity, "invalid_path")
			return
		}
		num = n
	}

	switch {
	case len(segs) == 1 && segs[0] == "books":
		if r.Method != http.MethodGet {
			s.methodNotAllowed(w)
			return
		}
		s.handleAdminBooks(w)
	case len(segs) == 3 && segs[0] == "books":
		if r.Method != http.MethodDelete {
			s.methodNotAllowed(w)
			return
		}
		s.handleAdminDeleteBook(w, segs[1], segs[2])
	case len(segs) == 5 && segs[0] == "books" && segs[3] == "chapters":
		if r.Method != http.MethodDelete {
			s.methodNotAllowed(w)
			return
		}
		s.handleAdminDeleteChapter(w, segs[1], segs[2], num)
	case len(segs) == 6 && segs[0] == "books" && segs[3] == "chapters" && segs[5] == "off-shelf":
		if r.Method != http.MethodPost {
			s.methodNotAllowed(w)
			return
		}
		s.handleAdminOffShelf(w, segs[1], segs[2], num)
	case len(segs) == 6 && segs[0] == "books" && segs[3] == "chapters" && segs[5] == "restore":
		if r.Method != http.MethodPost {
			s.methodNotAllowed(w)
			return
		}
		s.handleAdminRestore(w, segs[1], segs[2], num)
	default:
		writeErr(w, http.StatusNotFound, "not_found")
	}
}

func (s *Server) handleAdminBooks(w http.ResponseWriter) {
	reply, err := s.adminBooks()
	if err != nil {
		s.writePublishError(w, err)
		return
	}
	writePublishJSON(w, http.StatusOK, reply)
}

// adminBooks 列出书库与状态目录里所有书与章（跳过 absent，含 uploading/ready/off_shelf）。
func (s *Server) adminBooks() (*adminBooksReply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.expireUploadsLocked(s.now()); err != nil {
		s.logf("admin 列表过期清理失败: %v\n", err)
	}

	type bookKey struct{ author, title string }
	set := map[bookKey]bool{}
	if lib, err := library.Scan(s.libraryRoot()); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, s.internalIOError("扫描书库", err)
		}
	} else if lib != nil {
		for _, a := range lib.Authors {
			for _, b := range a.Books {
				author, title, ok := splitBookID(b.ID)
				if !ok || !validSegment(author) || !validSegment(title) {
					continue
				}
				set[bookKey{author, title}] = true
			}
		}
	}

	stateRoot := filepath.Join(s.cfg.DataDir, "state")
	authorDirs, err := os.ReadDir(stateRoot)
	if err != nil && !os.IsNotExist(err) {
		return nil, s.internalIOError("读状态目录", err)
	}
	for _, ae := range authorDirs {
		if !ae.IsDir() || !validSegment(ae.Name()) || strings.HasPrefix(ae.Name(), ".") {
			continue
		}
		author := ae.Name()
		bookDirs, err := os.ReadDir(filepath.Join(stateRoot, author))
		if err != nil {
			s.logf("读状态目录 %s: %v\n", filepath.Join(stateRoot, author), err)
			continue
		}
		for _, be := range bookDirs {
			if !be.IsDir() || !validSegment(be.Name()) || strings.HasPrefix(be.Name(), ".") {
				continue
			}
			title := be.Name()
			if !s.hasStateRecordsLocked(author, title) {
				continue
			}
			set[bookKey{author, title}] = true
		}
	}

	keys := make([]bookKey, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].author+"/"+keys[i].title < keys[j].author+"/"+keys[j].title
	})

	reply := &adminBooksReply{Books: make([]adminBook, 0, len(keys))}
	for _, k := range keys {
		reply.Books = append(reply.Books, s.adminBookLocked(k.author, k.title))
	}
	return reply, nil
}

// adminBookLocked 组装单本书的维护列表项；调用方须持有 s.mu。
func (s *Server) adminBookLocked(author, title string) adminBook {
	b := adminBook{ID: author + "/" + title, Author: author, Title: title}
	if meta, err := loadBookJSON(s.bookJSONPath(author, title)); err == nil {
		if meta.Author != "" {
			b.Author = meta.Author
		}
		if meta.Title != "" {
			b.Title = meta.Title
		}
		b.TotalSeconds = meta.TotalSeconds
	}

	nums := map[int]bool{}
	if entries, err := os.ReadDir(filepath.Join(s.bookDir(author, title), "chapters")); err == nil {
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
			if err != nil || e.Name() != fmt.Sprintf("%02d.json", n) {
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

	b.Chapters = make([]adminChapter, 0, len(sorted))
	for _, num := range sorted {
		state := s.effectiveStateLocked(author, title, num)
		if state == publish.StateAbsent {
			continue
		}
		chTitle, seconds := s.adminChapterMetaLocked(author, title, num, state)
		var hash string
		if st, ok := s.readStateLocked(author, title, num); ok {
			hash = st.Hash
		}
		if hash == "" && state == publish.StateReady {
			// 旧数据没有状态记录：从章节目录只读计算内容哈希，不改磁盘。
			if built, err := publish.BuildManifest(s.chapterDir(author, title, num)); err == nil {
				hash = built.Hash
			}
		}
		b.Chapters = append(b.Chapters, adminChapter{
			Num:     num,
			Title:   chTitle,
			State:   state,
			Seconds: seconds,
			Hash:    hash,
		})
	}
	return b
}

// adminChapterMetaLocked 读章节标题与时长：优先章节目录 meta.json，缺失时
// uploading 章退回暂存目录的 meta.json；读不到标题用「第 N 章」。
func (s *Server) adminChapterMetaLocked(author, title string, num int, state string) (string, float64) {
	defaultTitle := fmt.Sprintf("第 %d 章", num)
	var meta library.ChapterMeta
	ok := store.Load(filepath.Join(s.chapterDir(author, title, num), "meta.json"), &meta)
	if !ok && state == publish.StateUploading {
		if st, stOK := s.readStateLocked(author, title, num); stOK && validSegment(st.UploadID) {
			ok = store.Load(filepath.Join(s.stagingDir(st.UploadID), "meta.json"), &meta)
		}
	}
	if !ok {
		return defaultTitle, 0
	}
	chTitle := meta.Title
	if chTitle == "" {
		chTitle = defaultTitle
	}
	return chTitle, meta.DurationSeconds
}

func (s *Server) handleAdminOffShelf(w http.ResponseWriter, author, title string, num int) {
	if err := s.adminOffShelf(author, title, num); err != nil {
		s.writePublishError(w, err)
		return
	}
	writePublishJSON(w, http.StatusOK, map[string]string{"state": publish.StateOffShelf})
}

func (s *Server) adminOffShelf(author, title string, num int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if err := s.expireUploadsLocked(now); err != nil {
		s.logf("下架 %s/%s/%d 前过期清理失败: %v\n", author, title, num, err)
	}
	switch s.effectiveStateLocked(author, title, num) {
	case publish.StateUploading:
		return &publish.APIError{StatusCode: http.StatusConflict, Code: publish.CodeChapterUploading}
	case publish.StateAbsent:
		return &publish.APIError{StatusCode: http.StatusNotFound, Code: "not_found"}
	case publish.StateReady:
	default:
		return &publish.APIError{StatusCode: http.StatusConflict, Code: "invalid_state"}
	}
	var hash string
	if st, ok := s.readStateLocked(author, title, num); ok {
		hash = st.Hash
	}
	if hash == "" {
		if built, err := publish.BuildManifest(s.chapterDir(author, title, num)); err == nil {
			hash = built.Hash
		}
	}
	if err := s.saveStateLocked(author, title, num, chapterState{
		Num: num, State: publish.StateOffShelf, Hash: hash, UpdatedAt: now,
	}); err != nil {
		return s.internalIOError("保存下架状态", err)
	}
	if err := s.recomputeBookTotalLocked(author, title); err != nil {
		s.logf("下架 %s/%s/%d 后重算总时长失败: %v\n", author, title, num, err)
	}
	return nil
}

func (s *Server) handleAdminRestore(w http.ResponseWriter, author, title string, num int) {
	if err := s.adminRestore(author, title, num); err != nil {
		s.writePublishError(w, err)
		return
	}
	writePublishJSON(w, http.StatusOK, map[string]string{"state": publish.StateReady})
}

func (s *Server) adminRestore(author, title string, num int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if err := s.expireUploadsLocked(now); err != nil {
		s.logf("恢复 %s/%s/%d 前过期清理失败: %v\n", author, title, num, err)
	}
	switch s.effectiveStateLocked(author, title, num) {
	case publish.StateUploading:
		return &publish.APIError{StatusCode: http.StatusConflict, Code: publish.CodeChapterUploading}
	case publish.StateAbsent:
		return &publish.APIError{StatusCode: http.StatusNotFound, Code: "not_found"}
	case publish.StateOffShelf:
	default:
		return &publish.APIError{StatusCode: http.StatusConflict, Code: "invalid_state"}
	}
	var hash string
	if st, ok := s.readStateLocked(author, title, num); ok {
		hash = st.Hash
	}
	if err := s.saveStateLocked(author, title, num, chapterState{
		Num: num, State: publish.StateReady, Hash: hash, UpdatedAt: now,
	}); err != nil {
		return s.internalIOError("保存恢复状态", err)
	}
	if err := s.recomputeBookTotalLocked(author, title); err != nil {
		s.logf("恢复 %s/%s/%d 后重算总时长失败: %v\n", author, title, num, err)
	}
	return nil
}

func (s *Server) handleAdminDeleteBook(w http.ResponseWriter, author, title string) {
	if err := s.adminDeleteBook(author, title); err != nil {
		s.writePublishError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) adminDeleteBook(author, title string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if err := s.expireUploadsLocked(now); err != nil {
		s.logf("删除整本 %s/%s 前过期清理失败: %v\n", author, title, err)
	}
	bookDir := s.bookDir(author, title)
	stateDir := filepath.Join(s.cfg.DataDir, "state", author, title)
	bookExists, err := pathExists(bookDir)
	if err != nil {
		return s.internalIOError("检查书目录", err)
	}
	stateExists, err := pathExists(stateDir)
	if err != nil {
		return s.internalIOError("检查状态目录", err)
	}
	if !bookExists && !stateExists {
		return &publish.APIError{StatusCode: http.StatusNotFound, Code: "not_found"}
	}
	if err := s.abortBookUploadsLocked(author, title); err != nil {
		return s.internalIOError("清理该书上传会话", err)
	}
	if bookExists {
		if err := os.RemoveAll(bookDir); err != nil {
			return s.internalIOError("删除书目录", err)
		}
	}
	if stateExists {
		if err := os.RemoveAll(stateDir); err != nil {
			return s.internalIOError("删除状态目录", err)
		}
	}
	removeEmptyDir(filepath.Join(s.cfg.DataDir, "library", author))
	removeEmptyDir(filepath.Join(s.cfg.DataDir, "state", author))
	return nil
}

func (s *Server) handleAdminDeleteChapter(w http.ResponseWriter, author, title string, num int) {
	if err := s.adminDeleteChapter(author, title, num); err != nil {
		s.writePublishError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) adminDeleteChapter(author, title string, num int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if err := s.expireUploadsLocked(now); err != nil {
		s.logf("删除 %s/%s/%d 前过期清理失败: %v\n", author, title, num, err)
	}
	state := s.effectiveStateLocked(author, title, num)
	if state == publish.StateUploading {
		return &publish.APIError{StatusCode: http.StatusConflict, Code: publish.CodeChapterUploading}
	}
	chDir := s.chapterDir(author, title, num)
	dirExists := false
	if _, err := os.Stat(chDir); err == nil {
		dirExists = true
	} else if !os.IsNotExist(err) {
		return s.internalIOError("检查章节目录", err)
	}
	if state == publish.StateAbsent && !dirExists {
		return &publish.APIError{StatusCode: http.StatusNotFound, Code: "not_found"}
	}
	oldUploadID := ""
	if st, ok := s.readStateLocked(author, title, num); ok {
		oldUploadID = st.UploadID
	}
	// 先写 absent tombstone 遮蔽旧版本，再删文件：状态写失败时目录原样保留。
	if err := s.writeAbsentStateLocked(author, title, num, now); err != nil {
		return s.internalIOError("写入 absent 状态", err)
	}
	if dirExists {
		if err := os.RemoveAll(chDir); err != nil {
			return s.internalIOError("删除章节目录", err)
		}
	}
	if err := s.cleanupChapterUploadsLocked(author, title, num, oldUploadID); err != nil {
		return s.internalIOError("清理章节上传残留", err)
	}
	if err := s.recomputeBookTotalLocked(author, title); err != nil {
		s.logf("删除 %s/%s/%d 后重算总时长失败: %v\n", author, title, num, err)
	}
	if err := s.cleanupEmptyBookLocked(author, title); err != nil {
		return s.internalIOError("清理空书目录", err)
	}
	return nil
}

// abortBookUploadsLocked 清理某本书的全部上传会话与暂存残留（整本删除前调用，
// 不写回章节状态）。调用方须持有 s.mu。
func (s *Server) abortBookUploadsLocked(author, title string) error {
	var errs []error
	err := s.eachUploadSessionLocked(func(path, stem string, sess uploadSession) {
		if sess.Author != author || sess.Title != title {
			return
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
		seen := map[string]bool{}
		for _, id := range []string{sess.UploadID, stem} {
			if !isSafeNameSegment(id) || seen[id] {
				continue
			}
			seen[id] = true
			for _, p := range s.uploadStagingPaths(id) {
				if err := os.RemoveAll(p); err != nil {
					errs = append(errs, err)
				}
			}
		}
	})
	if err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// cleanupChapterUploadsLocked 清理某章残留的上传会话与 .old/.discard 暂存（防御性）。
// 调用方须持有 s.mu。
func (s *Server) cleanupChapterUploadsLocked(author, title string, num int, extraUploadID string) error {
	var errs []error
	seen := map[string]bool{}
	clean := func(id string) {
		if !isSafeNameSegment(id) || seen[id] {
			return
		}
		seen[id] = true
		for _, p := range s.uploadStagingPaths(id) {
			if err := os.RemoveAll(p); err != nil {
				errs = append(errs, err)
			}
		}
	}
	clean(extraUploadID)
	err := s.eachUploadSessionLocked(func(path, stem string, sess uploadSession) {
		if sess.Author != author || sess.Title != title || sess.Num != num {
			return
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
		clean(sess.UploadID)
		clean(stem)
	})
	if err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// cleanupEmptyBookLocked 在该书已无任何章节目录、状态目录里除 absent tombstone
// 外也没有任何状态记录时，删除书库目录与状态目录（连同 tombstone），并在作者
// 目录变空时删除作者目录。调用方须持有 s.mu。
func (s *Server) cleanupEmptyBookLocked(author, title string) error {
	chaptersDir := filepath.Join(s.bookDir(author, title), "chapters")
	if entries, err := os.ReadDir(chaptersDir); err == nil {
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				return nil
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	stateDir := filepath.Join(s.cfg.DataDir, "state", author, title)
	if entries, err := os.ReadDir(stateDir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			var st chapterState
			if err := store.LoadErr(filepath.Join(stateDir, e.Name()), &st); err != nil {
				// 读不出的状态文件按仍有记录处理，保留现场。
				return nil
			}
			if st.State != publish.StateAbsent {
				return nil
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.RemoveAll(s.bookDir(author, title)); err != nil {
		return err
	}
	if err := os.RemoveAll(stateDir); err != nil {
		return err
	}
	removeEmptyDir(filepath.Join(s.cfg.DataDir, "library", author))
	removeEmptyDir(filepath.Join(s.cfg.DataDir, "state", author))
	return nil
}

// eachUploadSessionLocked 遍历 data/uploads/*.json 的可解析会话；损坏会话跳过。
func (s *Server) eachUploadSessionLocked(fn func(path, stem string, sess uploadSession)) error {
	entries, err := os.ReadDir(s.uploadsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(s.uploadsDir(), e.Name())
		var sess uploadSession
		if err := store.LoadErr(path, &sess); err != nil {
			continue
		}
		fn(path, strings.TrimSuffix(e.Name(), ".json"), sess)
	}
	return nil
}

// uploadStagingPaths 返回某个 uploadId 对应的暂存、旧备份与废弃目录。
func (s *Server) uploadStagingPaths(uploadID string) []string {
	base := s.stagingDir(uploadID)
	return []string{base, base + ".old", base + ".discard"}
}

func pathExists(path string) (bool, error) {
	if _, err := os.Stat(path); err == nil {
		return true, nil
	} else if os.IsNotExist(err) {
		return false, nil
	} else {
		return false, err
	}
}

// removeEmptyDir 只在目录为空时删除；不存在或非空时静默忽略。
func removeEmptyDir(path string) {
	_ = os.Remove(path)
}
