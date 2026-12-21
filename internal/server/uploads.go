package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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

// writeStableStateLocked 把章写成稳定状态：absent 写显式 tombstone，其余写状态记录。
// 调用方须持有 s.mu。
func (s *Server) writeStableStateLocked(author, title string, num int, state, hash string, now time.Time) error {
	if state == publish.StateAbsent {
		return s.writeAbsentStateLocked(author, title, num, now)
	}
	return s.saveStateLocked(author, title, num, chapterState{
		Num: num, State: state, Hash: hash, UpdatedAt: now,
	})
}

// stableStateFromRecord 取一条状态记录的稳定状态与哈希：
// uploading 按 normalizePrev 回退；ready/off_shelf 取自身；其余按 absent。
func stableStateFromRecord(st chapterState) (string, string) {
	switch st.State {
	case publish.StateUploading:
		return normalizePrev(st.Prev, st.PrevHash)
	case publish.StateReady, publish.StateOffShelf:
		return st.State, st.Hash
	default:
		return publish.StateAbsent, ""
	}
}

// quarantineStateFileLocked 把非规范/无法解析的状态文件移到同目录 .invalid/<原文件名>。
func (s *Server) quarantineStateFileLocked(path string) error {
	invalidDir := filepath.Join(filepath.Dir(path), ".invalid")
	if err := os.MkdirAll(invalidDir, 0o755); err != nil {
		return err
	}
	return os.Rename(path, filepath.Join(invalidDir, filepath.Base(path)))
}

// migrateNoncanonicalStateLocked 按规范文件名优先规则迁移一条可解析的非规范状态文件：
// 规范 statePath 已存在则不动规范记录，只隔离原文件；不存在则按 num 写入稳定状态，
// 写成功后才隔离原文件，写失败保留原文件待下次启动重试。返回是否写入了规范状态。
// 调用方须持有 s.mu。
func (s *Server) migrateNoncanonicalStateLocked(author, title, path string, num int, st chapterState, now time.Time) (bool, []error) {
	var errs []error
	canonPath := s.statePath(author, title, num)
	if _, statErr := os.Stat(canonPath); statErr == nil || !os.IsNotExist(statErr) {
		if qErr := s.quarantineStateFileLocked(path); qErr != nil {
			errs = append(errs, fmt.Errorf("隔离非规范状态 %s 失败: %w", path, qErr))
		}
		return false, errs
	}
	state, hash := stableStateFromRecord(st)
	if wErr := s.writeStableStateLocked(author, title, num, state, hash, now); wErr != nil {
		errs = append(errs, fmt.Errorf("迁移非规范状态 %s -> %s 失败: %w", path, canonPath, wErr))
		return false, errs
	}
	if qErr := s.quarantineStateFileLocked(path); qErr != nil {
		errs = append(errs, fmt.Errorf("隔离非规范状态 %s 失败: %w", path, qErr))
	}
	return true, errs
}

// expireUploads 按无活动 10 分钟、总时限 60 分钟清理超时会话并回退状态。
func (s *Server) expireUploads() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.expireUploadsLocked(s.now())
}

// expireUploadsLocked 惰性过期清理。调用方须持有 s.mu。
func (s *Server) expireUploadsLocked(now time.Time) error {
	entries, err := os.ReadDir(s.uploadsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var errs []error
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(s.uploadsDir(), e.Name())
		var sess uploadSession
		if err := store.LoadErr(path, &sess); err != nil {
			// 损坏的会话文件不能阻断所有 begin/过期清理：记录后清理掉。
			s.logf("忽略损坏的会话 %s: %v\n", path, err)
			if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
				s.logf("清理损坏会话 %s 失败: %v\n", path, rmErr)
			}
			// 该会话对应的 uploading 状态没有会话可回退了，按 uploadId(stem) 一并回退。
			s.rollbackOrphanUploadLocked(strings.TrimSuffix(e.Name(), ".json"), now)
			continue
		}
		if now.Sub(sess.LastActiveAt) > uploadIdleTimeout || now.Sub(sess.CreatedAt) > uploadTotalTimeout {
			if err := s.rollbackSessionLocked(sess, now); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// checkActiveUploadLocked 校验会话仍有效、未超时且仍是该章当前活动会话。
// 会话不存在、已失效或已超时一律按不存在处理（404 upload_not_found）。
// 调用方须持有 s.mu。
func (s *Server) checkActiveUploadLocked(uploadID string, now time.Time) (*uploadSession, error) {
	if !validSegment(uploadID) {
		return nil, &publish.APIError{StatusCode: 404, Code: "upload_not_found"}
	}
	var sess uploadSession
	if err := store.LoadErr(s.sessionPath(uploadID), &sess); err != nil {
		return nil, &publish.APIError{StatusCode: 404, Code: "upload_not_found"}
	}
	if sess.UploadID != uploadID {
		return nil, &publish.APIError{StatusCode: 404, Code: "upload_not_found"}
	}
	if now.Sub(sess.LastActiveAt) > uploadIdleTimeout || now.Sub(sess.CreatedAt) > uploadTotalTimeout {
		if err := s.rollbackSessionLocked(sess, now); err != nil {
			return nil, err
		}
		return nil, &publish.APIError{StatusCode: 404, Code: "upload_not_found"}
	}
	st, ok := s.readStateLocked(sess.Author, sess.Title, sess.Num)
	if !ok || st.State != publish.StateUploading || st.UploadID != sess.UploadID {
		return nil, &publish.APIError{StatusCode: 404, Code: "upload_not_found"}
	}
	return &sess, nil
}

// touchUpload 刷新会话最后活动时间（超时会回退并按不存在返回 404）。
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

// deleteSessionFileLocked 删除会话文件；即使记录中的 uploadId 不合法，
// 也会在 uploads 目录内按内容匹配删除，绝不拼出越界路径。调用方须持有 s.mu。
func (s *Server) deleteSessionFileLocked(sess uploadSession) error {
	if validSegment(sess.UploadID) {
		if err := os.Remove(s.sessionPath(sess.UploadID)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	entries, err := os.ReadDir(s.uploadsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var errs []error
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(s.uploadsDir(), e.Name())
		var got uploadSession
		if err := store.LoadErr(path, &got); err != nil {
			continue
		}
		if got.UploadID != sess.UploadID || got.Author != sess.Author ||
			got.Title != sess.Title || got.Num != sess.Num {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// removeSessionByIDLocked 按 uploadId 删除会话文件与暂存目录（旧 uploadId 失效用）。
// 调用方须持有 s.mu。
func (s *Server) removeSessionByIDLocked(uploadID string) error {
	if uploadID == "" {
		return nil
	}
	var errs []error
	if validSegment(uploadID) {
		if err := os.Remove(s.sessionPath(uploadID)); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
		if err := os.RemoveAll(s.stagingDir(uploadID)); err != nil {
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	}
	entries, err := os.ReadDir(s.uploadsDir())
	if err != nil {
		if !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	} else {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			path := filepath.Join(s.uploadsDir(), e.Name())
			var sess uploadSession
			if err := store.LoadErr(path, &sess); err != nil {
				continue
			}
			if sess.UploadID != uploadID {
				continue
			}
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				errs = append(errs, err)
			}
		}
	}
	if isSafeNameSegment(uploadID) {
		if err := os.RemoveAll(s.stagingDir(uploadID)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// rollbackSessionLocked 仅当状态仍是该会话的 uploading（且 UploadID 匹配）时回退到
// 归一化后的上一个稳定状态；absent 在章节目录存在时写显式 tombstone。随后删除
// session 与暂存目录并 best-effort 重算书总时长。旧章节目录绝不触碰。
// 各步骤全部尝试执行，返回合并后的状态/会话/暂存清理错误。调用方须持有 s.mu。
func (s *Server) rollbackSessionLocked(sess uploadSession, now time.Time) error {
	var errs []error
	prev, prevHash := normalizePrev(sess.Prev, sess.PrevHash)
	if st, ok := s.readStateLocked(sess.Author, sess.Title, sess.Num); ok &&
		st.State == publish.StateUploading && st.UploadID == sess.UploadID {
		if prev == publish.StateAbsent {
			if err := s.writeAbsentStateLocked(sess.Author, sess.Title, sess.Num, now); err != nil {
				errs = append(errs, err)
			}
		} else {
			if err := s.saveStateLocked(sess.Author, sess.Title, sess.Num, chapterState{
				Num:       sess.Num,
				State:     prev,
				Hash:      prevHash,
				UpdatedAt: now,
			}); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if err := s.deleteSessionFileLocked(sess); err != nil {
		errs = append(errs, err)
	}
	if isSafeNameSegment(sess.UploadID) {
		if err := os.RemoveAll(s.stagingDir(sess.UploadID)); err != nil {
			errs = append(errs, err)
		}
	}
	// 重算总时长是 best-effort：book.json 损坏等只记录，不能把回退的 404/200 变成 500。
	if err := s.recomputeBookTotalLocked(sess.Author, sess.Title); err != nil {
		s.logf("重算 %s/%s 总时长失败: %v\n", sess.Author, sess.Title, err)
	}
	return errors.Join(errs...)
}

// rollbackOrphanUploadLocked 在会话文件损坏被清理后，按 uploadId 扫描状态记录，
// 把仍指向该 uploadId 的 uploading 章回退到上一个稳定状态并重算总时长。
// 全部 best-effort，失败只记录日志。调用方须持有 s.mu。
func (s *Server) rollbackOrphanUploadLocked(uploadID string, now time.Time) {
	if isSafeNameSegment(uploadID) {
		if err := os.RemoveAll(s.stagingDir(uploadID)); err != nil {
			s.logf("清理损坏会话暂存 %s 失败: %v\n", uploadID, err)
		}
	}
	stateRoot := filepath.Join(s.cfg.DataDir, "state")
	authors, err := os.ReadDir(stateRoot)
	if err != nil {
		if !os.IsNotExist(err) {
			s.logf("扫描状态目录 %s 失败: %v\n", stateRoot, err)
		}
		return
	}
	type bookKey struct{ author, title string }
	affected := map[bookKey]bool{}
	for _, a := range authors {
		if !a.IsDir() {
			continue
		}
		author := a.Name()
		titles, err := os.ReadDir(filepath.Join(stateRoot, author))
		if err != nil {
			s.logf("扫描状态目录 %s 失败: %v\n", filepath.Join(stateRoot, author), err)
			continue
		}
		for _, t := range titles {
			if !t.IsDir() {
				continue
			}
			title := t.Name()
			files, err := os.ReadDir(filepath.Join(stateRoot, author, title))
			if err != nil {
				s.logf("扫描状态目录 %s 失败: %v\n", filepath.Join(stateRoot, author, title), err)
				continue
			}
			for _, f := range files {
				if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
					continue
				}
				path := filepath.Join(stateRoot, author, title, f.Name())
				var st chapterState
				if err := store.LoadErr(path, &st); err != nil {
					s.logf("读状态 %s 失败: %v\n", path, err)
					continue
				}
				if st.State != publish.StateUploading || st.UploadID != uploadID {
					continue
				}
				num, nameErr := chapterNumFromStateFile(f.Name())
				if nameErr != nil {
					s.logf("损坏会话 %s 对应的状态文件名 %s 无法解析章号，隔离: %v\n", uploadID, path, nameErr)
					if qErr := s.quarantineStateFileLocked(path); qErr != nil {
						s.logf("隔离非规范状态 %s 失败: %v\n", path, qErr)
					}
					continue
				}
				if f.Name() == fmt.Sprintf("%02d.json", num) {
					prev, prevHash := normalizePrev(st.Prev, st.PrevHash)
					if rbErr := s.writeStableStateLocked(author, title, num, prev, prevHash, now); rbErr != nil {
						s.logf("回退损坏会话对应状态 %s 失败: %v\n", path, rbErr)
						continue
					}
					affected[bookKey{author, title}] = true
					continue
				}
				// 非规范状态文件：按规范优先规则迁移/隔离，不覆盖已有规范记录。
				changed, mErrs := s.migrateNoncanonicalStateLocked(author, title, path, num, st, now)
				for _, e := range mErrs {
					s.logf("迁移损坏会话 %s 的非规范状态失败: %v\n", uploadID, e)
				}
				if changed {
					affected[bookKey{author, title}] = true
				}
			}
		}
	}
	for k := range affected {
		if err := s.recomputeBookTotalLocked(k.author, k.title); err != nil {
			s.logf("重算 %s/%s 总时长失败: %v\n", k.author, k.title, err)
		}
	}
}

// abortUpload 主动中止会话并回退，成功返回回退后的稳定状态。
func (s *Server) abortUpload(uploadID string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	sess, err := s.checkActiveUploadLocked(uploadID, now)
	if err != nil {
		return "", err
	}
	if err := s.rollbackSessionLocked(*sess, now); err != nil {
		return "", err
	}
	prev, _ := normalizePrev(sess.Prev, sess.PrevHash)
	return prev, nil
}

// countOtherUploadsLocked 统计除本章之外的活动会话数（同章重开不占名额）。
// 调用方须持有 s.mu。
func (s *Server) countOtherUploadsLocked(author, title string, num int) int {
	entries, err := os.ReadDir(s.uploadsDir())
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		var sess uploadSession
		if err := store.LoadErr(filepath.Join(s.uploadsDir(), e.Name()), &sess); err != nil {
			// 损坏会话不计入活动会话上限
			continue
		}
		if sess.Author == author && sess.Title == title && sess.Num == num {
			continue
		}
		n++
	}
	return n
}

// dropOldUploadsLocked 删除同章旧会话与暂存目录（新会话 keepID 保留）。
// 调用方须持有 s.mu 且新状态已持久化。
func (s *Server) dropOldUploadsLocked(author, title string, num int, keepID, oldStateID string) error {
	var errs []error
	if oldStateID != "" && oldStateID != keepID {
		if err := s.removeSessionByIDLocked(oldStateID); err != nil {
			errs = append(errs, err)
		}
	}
	entries, err := os.ReadDir(s.uploadsDir())
	if err != nil {
		if !os.IsNotExist(err) {
			errs = append(errs, err)
		}
		return errors.Join(errs...)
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
		if sess.Author != author || sess.Title != title || sess.Num != num {
			continue
		}
		if sess.UploadID == keepID || strings.TrimSuffix(e.Name(), ".json") == keepID {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
		if isSafeNameSegment(sess.UploadID) {
			if err := os.RemoveAll(s.stagingDir(sess.UploadID)); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// normalizePrev 把上一个稳定状态规范化：只接受 ready/off_shelf，其余按 absent。
func normalizePrev(prev, hash string) (string, string) {
	switch prev {
	case publish.StateReady, publish.StateOffShelf:
		return prev, hash
	default:
		return publish.StateAbsent, ""
	}
}

// beginUpload 开始或重开某章上传：持久化 uploading 状态并创建暂存会话。
// 中途失败时保留原状态与原会话不变；新状态持久化成功后才清理同章旧会话。
func (s *Server) beginUpload(author, title string, num int, m publish.ChapterManifest) (*uploadSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if err := s.expireUploadsLocked(now); err != nil {
		return nil, err
	}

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
	if s.countOtherUploadsLocked(author, title, num) >= s.maxActiveUploads {
		return nil, &publish.APIError{StatusCode: 429, Code: "too_many_uploads"}
	}

	// 计算上一个稳定状态与哈希。
	st, stOK := s.readStateLocked(author, title, num)
	stateFileExists := false
	if _, err := os.Stat(s.statePath(author, title, num)); err == nil || !os.IsNotExist(err) {
		stateFileExists = true
	}
	var prev, prevHash string
	switch {
	case stOK && st.State == publish.StateUploading:
		prev, prevHash = normalizePrev(st.Prev, st.PrevHash)
	case stOK && (st.State == publish.StateReady || st.State == publish.StateOffShelf):
		prev, prevHash = st.State, st.Hash
	case stOK, stateFileExists:
		// 空/未知/损坏状态按未上架处理，不回落到旧数据 ready。
		prev, prevHash = publish.StateAbsent, ""
	default:
		if fi, err := os.Stat(s.libraryChapterDir(author, title, num)); err == nil && fi.IsDir() {
			prev = publish.StateReady
			if built, err := publish.BuildManifest(s.libraryChapterDir(author, title, num)); err == nil {
				prevHash = built.Hash
			}
		} else {
			prev = publish.StateAbsent
		}
	}
	oldStateUploadID := ""
	if stOK {
		oldStateUploadID = st.UploadID
	}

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
	if err := s.dropOldUploadsLocked(author, title, num, uploadID, oldStateUploadID); err != nil {
		// 新状态/新会话已持久化：旧会话清理是 best-effort，只记录。
		// 旧会话因新状态的 UploadID 不再匹配而失效，后续 expire 也会清理。
		s.logf("beginUpload 清理旧会话 %s/%s/%d 失败: %v\n", author, title, num, err)
	}
	return &sess, nil
}

// chapterNumFromStateFile 从状态文件名（<数字>.json）解析章号。
func chapterNumFromStateFile(name string) (int, error) {
	if !strings.HasSuffix(name, ".json") {
		return 0, fmt.Errorf("不是 .json 状态文件名")
	}
	base := strings.TrimSuffix(name, ".json")
	if base == "" {
		return 0, fmt.Errorf("缺少章号")
	}
	for i := 0; i < len(base); i++ {
		if base[i] < '0' || base[i] > '9' {
			return 0, fmt.Errorf("章号非法: %q", base)
		}
	}
	num, err := strconv.Atoi(base)
	if err != nil || num <= 0 {
		return 0, fmt.Errorf("章号非法: %q", base)
	}
	return num, nil
}

// recoverUploading 在 serve 启动时清理残留上传会话与暂存文件，并把残留的
// uploading 状态回退到上一个稳定状态后重算书总时长。
// 位置以状态文件名解析出的章号为准，只认规范 %02d.json：非规范但可解析的记录在
// 规范文件不存在时先写回稳定状态（absent 写 tombstone），写成功后再隔离到 .invalid/；
// 规范文件已存在则不动规范记录、只隔离原文件；写规范失败保留原文件待下次重试。
// 无法解析章号的只隔离到 .invalid/。
// 上一稳定状态只接受 ready/off_shelf/absent；非法值按 absent 处理并记录错误。
func (s *Server) recoverUploading() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var errs []error

	if entries, err := os.ReadDir(s.uploadsDir()); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			if err := os.Remove(filepath.Join(s.uploadsDir(), e.Name())); err != nil && !os.IsNotExist(err) {
				errs = append(errs, err)
			}
		}
	} else if !os.IsNotExist(err) {
		errs = append(errs, err)
	}
	if entries, err := os.ReadDir(s.stagingRoot()); err == nil {
		for _, e := range entries {
			if err := os.RemoveAll(filepath.Join(s.stagingRoot(), e.Name())); err != nil {
				errs = append(errs, err)
			}
		}
	} else if !os.IsNotExist(err) {
		errs = append(errs, err)
	}

	type bookKey struct{ author, title string }
	affected := map[bookKey]bool{}
	stateRoot := filepath.Join(s.cfg.DataDir, "state")
	authors, err := os.ReadDir(stateRoot)
	if err != nil && !os.IsNotExist(err) {
		errs = append(errs, err)
	}
	for _, a := range authors {
		if !a.IsDir() {
			continue
		}
		author := a.Name()
		titles, err := os.ReadDir(filepath.Join(stateRoot, author))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, t := range titles {
			if !t.IsDir() {
				continue
			}
			title := t.Name()
			files, err := os.ReadDir(filepath.Join(stateRoot, author, title))
			if err != nil {
				errs = append(errs, err)
				continue
			}
			for _, f := range files {
				if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
					continue
				}
				path := filepath.Join(stateRoot, author, title, f.Name())
				num, nameErr := chapterNumFromStateFile(f.Name())
				nameOK := nameErr == nil
				canonical := nameOK && f.Name() == fmt.Sprintf("%02d.json", num)

				var st chapterState
				if loadErr := store.LoadErr(path, &st); loadErr != nil {
					if nameOK && !canonical {
						errs = append(errs, fmt.Errorf("读非规范状态 %s 失败: %w，已隔离", path, loadErr))
						if qErr := s.quarantineStateFileLocked(path); qErr != nil {
							errs = append(errs, fmt.Errorf("隔离非规范状态 %s 失败: %w", path, qErr))
						}
					} else {
						errs = append(errs, fmt.Errorf("读状态 %s: %w", path, loadErr))
					}
					continue
				}

				if !nameOK {
					// 文件名无法解析章号：不触碰章节状态，只隔离并记录
					errs = append(errs, fmt.Errorf("状态文件名 %s 无法解析章号: %v，已隔离", path, nameErr))
					if qErr := s.quarantineStateFileLocked(path); qErr != nil {
						errs = append(errs, fmt.Errorf("隔离非规范状态 %s 失败: %w", path, qErr))
					}
					continue
				}

				if !canonical {
					errs = append(errs, fmt.Errorf("状态 %s 文件名非规范，应为 %q", path, fmt.Sprintf("%02d.json", num)))
					if st.State == publish.StateUploading && st.Prev != "" && st.Prev != publish.StateReady &&
						st.Prev != publish.StateOffShelf && st.Prev != publish.StateAbsent {
						errs = append(errs, fmt.Errorf("状态 %s 的 prev %q 非法，按 absent 处理", path, st.Prev))
					}
					changed, mErrs := s.migrateNoncanonicalStateLocked(author, title, path, num, st, now)
					errs = append(errs, mErrs...)
					if changed {
						affected[bookKey{author, title}] = true
					}
					continue
				}

				// 规范状态文件：只处理残留 uploading
				if st.State != publish.StateUploading {
					continue
				}
				if st.Prev != "" && st.Prev != publish.StateReady &&
					st.Prev != publish.StateOffShelf && st.Prev != publish.StateAbsent {
					errs = append(errs, fmt.Errorf("状态 %s 的 prev %q 非法，按 absent 处理", path, st.Prev))
				}
				prev, prevHash := normalizePrev(st.Prev, st.PrevHash)
				if err := s.writeStableStateLocked(author, title, num, prev, prevHash, now); err != nil {
					errs = append(errs, err)
					continue
				}
				affected[bookKey{author, title}] = true
			}
		}
	}
	for k := range affected {
		if err := s.recomputeBookTotalLocked(k.author, k.title); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
