package server

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nzai/tingshu/internal/publish"
	"github.com/nzai/tingshu/internal/store"
)

func (s *Server) uploadsDir() string {
	return filepath.Join(s.cfg.DataDir, "uploads")
}

func (s *Server) stagingRoot() string {
	return filepath.Join(s.cfg.DataDir, "staging")
}

// expireUploads 按无活动 10 分钟、总时限 60 分钟清理超时会话并回退状态。
func (s *Server) expireUploads() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireUploadsLocked(s.now())
}

// expireUploadsLocked 惰性过期清理。调用方须持有 s.mu。
func (s *Server) expireUploadsLocked(now time.Time) {
	entries, err := os.ReadDir(s.uploadsDir())
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		var sess uploadSession
		if !store.Load(filepath.Join(s.uploadsDir(), e.Name()), &sess) {
			continue
		}
		if now.Sub(sess.LastActiveAt) > uploadIdleTimeout || now.Sub(sess.CreatedAt) > uploadTotalTimeout {
			s.rollbackSessionLocked(sess, now)
		}
	}
}

// checkActiveUploadLocked 校验会话仍有效、未超时且仍是该章当前活动会话。
// 调用方须持有 s.mu。
func (s *Server) checkActiveUploadLocked(uploadID string, now time.Time) (*uploadSession, error) {
	if !validSegment(uploadID) {
		return nil, &publish.APIError{StatusCode: 404, Code: "upload_not_found"}
	}
	var sess uploadSession
	if !store.Load(s.sessionPath(uploadID), &sess) {
		return nil, &publish.APIError{StatusCode: 404, Code: "upload_not_found"}
	}
	if now.Sub(sess.LastActiveAt) > uploadIdleTimeout || now.Sub(sess.CreatedAt) > uploadTotalTimeout {
		s.rollbackSessionLocked(sess, now)
		return nil, &publish.APIError{StatusCode: 409, Code: "upload_expired"}
	}
	st, ok := s.readStateLocked(sess.Author, sess.Title, sess.Num)
	if !ok || st.UploadID != sess.UploadID {
		return nil, &publish.APIError{StatusCode: 404, Code: "upload_not_found"}
	}
	return &sess, nil
}

// touchUpload 刷新会话最后活动时间（超时会回退并返回 409 upload_expired）。
func (s *Server) touchUpload(uploadID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	sess, err := s.checkActiveUploadLocked(uploadID, now)
	if err != nil {
		return err
	}
	sess.LastActiveAt = now
	return store.Save(s.sessionPath(uploadID), sess)
}

// rollbackSessionLocked 仅当状态仍是该会话的 uploading 时回退到上一个稳定状态，
// 然后删除 session 与暂存目录并重算书总时长。旧章节目录绝不触碰。调用方须持有 s.mu。
func (s *Server) rollbackSessionLocked(sess uploadSession, now time.Time) {
	if st, ok := s.readStateLocked(sess.Author, sess.Title, sess.Num); ok && st.UploadID == sess.UploadID {
		if sess.Prev == "" || sess.Prev == publish.StateAbsent {
			_ = s.clearStateLocked(sess.Author, sess.Title, sess.Num)
		} else {
			_ = s.saveStateLocked(sess.Author, sess.Title, sess.Num, chapterState{
				Num:       sess.Num,
				State:     sess.Prev,
				Hash:      sess.PrevHash,
				UpdatedAt: now,
			})
		}
	}
	if validSegment(sess.UploadID) {
		_ = os.Remove(s.sessionPath(sess.UploadID))
		_ = os.RemoveAll(s.stagingDir(sess.UploadID))
	}
	_ = s.recomputeBookTotalLocked(sess.Author, sess.Title)
}

// abortUpload 主动中止会话并回退。
func (s *Server) abortUpload(uploadID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if !validSegment(uploadID) {
		return &publish.APIError{StatusCode: 404, Code: "upload_not_found"}
	}
	var sess uploadSession
	if !store.Load(s.sessionPath(uploadID), &sess) {
		return &publish.APIError{StatusCode: 404, Code: "upload_not_found"}
	}
	if _, err := s.checkActiveUploadLocked(uploadID, now); err != nil {
		return err
	}
	s.rollbackSessionLocked(sess, now)
	return nil
}

// countUploadsLocked 统计当前活动会话文件数。调用方须持有 s.mu。
func (s *Server) countUploadsLocked() int {
	entries, err := os.ReadDir(s.uploadsDir())
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			n++
		}
	}
	return n
}

// dropUploadsForChapterLocked 删除同章旧会话与暂存目录（旧 uploadId 立即失效）。
// 调用方须持有 s.mu。
func (s *Server) dropUploadsForChapterLocked(author, title string, num int, oldUploadID string) {
	if validSegment(oldUploadID) {
		_ = os.Remove(s.sessionPath(oldUploadID))
		_ = os.RemoveAll(s.stagingDir(oldUploadID))
	}
	entries, err := os.ReadDir(s.uploadsDir())
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(s.uploadsDir(), e.Name())
		var sess uploadSession
		if !store.Load(path, &sess) {
			continue
		}
		if sess.Author != author || sess.Title != title || sess.Num != num {
			continue
		}
		_ = os.Remove(path)
		if validSegment(sess.UploadID) {
			_ = os.RemoveAll(s.stagingDir(sess.UploadID))
		}
	}
}

// beginUpload 开始或重开某章上传：持久化 uploading 状态并创建暂存会话。
func (s *Server) beginUpload(author, title string, num int, m publish.ChapterManifest) (*uploadSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.expireUploadsLocked(now)

	if !validSegment(author) || !validSegment(title) || num <= 0 {
		return nil, &publish.APIError{StatusCode: 422, Code: "invalid_path"}
	}
	if !isLowerHex64(m.Hash) {
		return nil, &publish.APIError{StatusCode: 422, Code: "invalid_manifest", Detail: []string{"hash"}}
	}
	if err := publish.ValidateManifest(m.Files); err != nil {
		return nil, err
	}
	hash, err := publish.ContentHash(m.Files)
	if err != nil || hash != m.Hash {
		return nil, &publish.APIError{StatusCode: 422, Code: "invalid_manifest", Detail: []string{"hash"}}
	}
	var totalSize int64
	for _, f := range m.Files {
		if f.Size < 0 || f.Size > s.maxUploadSessionBytes-totalSize {
			return nil, &publish.APIError{StatusCode: 413, Code: "chapter_too_large"}
		}
		totalSize += f.Size
	}
	if s.countUploadsLocked() >= s.maxActiveUploads {
		return nil, &publish.APIError{StatusCode: 429, Code: "too_many_uploads"}
	}

	// 计算上一个稳定状态与哈希。
	var prev, prevHash string
	if st, ok := s.readStateLocked(author, title, num); ok {
		if st.State == publish.StateUploading {
			prev, prevHash = st.Prev, st.PrevHash
		} else {
			prev, prevHash = st.State, st.Hash
		}
	} else if fi, err := os.Stat(s.libraryChapterDir(author, title, num)); err == nil && fi.IsDir() {
		prev = publish.StateReady
		if built, err := publish.BuildManifest(s.libraryChapterDir(author, title, num)); err == nil {
			prevHash = built.Hash
		}
	} else {
		prev = publish.StateAbsent
	}

	existing := ""
	if st, ok := s.readStateLocked(author, title, num); ok {
		existing = st.UploadID
	}
	s.dropUploadsForChapterLocked(author, title, num, existing)

	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, fmt.Errorf("生成 uploadId: %w", err)
	}
	uploadID := hex.EncodeToString(raw[:])

	sess := uploadSession{
		UploadID:     uploadID,
		Author:       author,
		Title:        title,
		Num:          num,
		Hash:         m.Hash,
		Files:        append([]publish.FileEntry(nil), m.Files...),
		Prev:         prev,
		PrevHash:     prevHash,
		CreatedAt:    now,
		LastActiveAt: now,
	}
	staging := s.stagingDir(uploadID)
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return nil, err
	}
	if err := store.Save(s.sessionPath(uploadID), sess); err != nil {
		_ = os.RemoveAll(staging)
		return nil, err
	}
	if err := s.saveStateLocked(author, title, num, chapterState{
		Num:       num,
		State:     publish.StateUploading,
		Hash:      prevHash,
		Prev:      prev,
		PrevHash:  prevHash,
		UploadID:  uploadID,
		UpdatedAt: now,
	}); err != nil {
		_ = os.Remove(s.sessionPath(uploadID))
		_ = os.RemoveAll(staging)
		return nil, err
	}
	return &sess, nil
}

// recoverUploading 在 serve 启动时清理残留上传会话与暂存文件，并把残留的
// uploading 状态回退到上一个稳定状态后重算书总时长。
func (s *Server) recoverUploading() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()

	if entries, err := os.ReadDir(s.uploadsDir()); err == nil {
		for _, e := range entries {
			_ = os.RemoveAll(filepath.Join(s.uploadsDir(), e.Name()))
		}
	}
	if entries, err := os.ReadDir(s.stagingRoot()); err == nil {
		for _, e := range entries {
			_ = os.RemoveAll(filepath.Join(s.stagingRoot(), e.Name()))
		}
	}

	type bookKey struct{ author, title string }
	affected := map[bookKey]bool{}
	stateRoot := filepath.Join(s.cfg.DataDir, "state")
	authors, _ := os.ReadDir(stateRoot)
	for _, a := range authors {
		if !a.IsDir() {
			continue
		}
		titles, _ := os.ReadDir(filepath.Join(stateRoot, a.Name()))
		for _, t := range titles {
			if !t.IsDir() {
				continue
			}
			author, title := a.Name(), t.Name()
			files, _ := os.ReadDir(filepath.Join(stateRoot, author, title))
			for _, f := range files {
				if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
					continue
				}
				path := filepath.Join(stateRoot, author, title, f.Name())
				var st chapterState
				if !store.Load(path, &st) || st.State != publish.StateUploading {
					continue
				}
				affected[bookKey{author, title}] = true
				if st.Prev == "" || st.Prev == publish.StateAbsent {
					_ = s.clearStateLocked(author, title, st.Num)
					continue
				}
				_ = s.saveStateLocked(author, title, st.Num, chapterState{
					Num:       st.Num,
					State:     st.Prev,
					Hash:      st.PrevHash,
					UpdatedAt: now,
				})
			}
		}
	}
	for k := range affected {
		_ = s.recomputeBookTotalLocked(k.author, k.title)
	}
}
