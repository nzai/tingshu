package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/publish"
	"github.com/nzai/tingshu/internal/store"
)

func (s *Server) bookDir(author, title string) string {
	return filepath.Join(s.cfg.DataDir, "library", author, title)
}

func (s *Server) chapterDir(author, title string, num int) string {
	return filepath.Join(s.bookDir(author, title), "chapters", fmt.Sprintf("%02d", num))
}

func (s *Server) bookJSONPath(author, title string) string {
	return filepath.Join(s.bookDir(author, title), "book.json")
}

// renamePath 执行 rename；测试可注入 renameFn 模拟替换失败。
func (s *Server) renamePath(old, new string) error {
	if s.renameFn != nil {
		return s.renameFn(old, new)
	}
	return os.Rename(old, new)
}

// internalIOError 把服务端本地 IO 失败（建文件/写文件/重命名/存会话等）映射成
// 500 internal_error，与客户端请求体读取失败（400 read_failed）区分开。
func (s *Server) internalIOError(what string, err error) error {
	s.logf("%s: %v\n", what, err)
	return &publish.APIError{StatusCode: 500, Code: "internal_error"}
}

// stageUploadFile 把一个清单文件流式写入 data/staging/<uploadId>/<name>：
// 同时计数与计算 sha256，大小/哈希/manifest 校验全部通过后才原子替换到目标名。
func (s *Server) stageUploadFile(uploadID, name, sha256Hex string, r io.Reader) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	sess, err := s.checkActiveUploadLocked(uploadID, now)
	if err != nil {
		return 0, err
	}
	if !publish.IsAllowedFile(name) {
		return 0, &publish.APIError{StatusCode: 422, Code: "invalid_path"}
	}
	var entry *publish.FileEntry
	for i := range sess.Files {
		if sess.Files[i].Path == name {
			entry = &sess.Files[i]
			break
		}
	}
	if entry == nil {
		return 0, &publish.APIError{StatusCode: 422, Code: "file_not_in_manifest"}
	}
	if !isLowerHex64(sha256Hex) {
		return 0, &publish.APIError{StatusCode: 422, Code: "invalid_sha256"}
	}
	if sha256Hex != entry.SHA256 {
		return 0, &publish.APIError{StatusCode: 422, Code: "manifest_mismatch"}
	}

	staging := s.stagingDir(uploadID)
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return 0, s.internalIOError("创建暂存目录", err)
	}
	partPath := filepath.Join(staging, name+".part")
	f, err := os.Create(partPath)
	if err != nil {
		return 0, s.internalIOError("创建暂存文件", err)
	}
	h := sha256.New()
	buf := make([]byte, 32*1024)
	var n int64
	var readFailed, tooLarge bool
	var localErr error
	for {
		nr, rerr := r.Read(buf)
		if nr > 0 {
			if n+int64(nr) > s.maxUploadFileBytes {
				tooLarge = true
				break
			}
			if _, werr := f.Write(buf[:nr]); werr != nil {
				localErr = werr
				break
			}
			_, _ = h.Write(buf[:nr])
			n += int64(nr)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			readFailed = true
			break
		}
	}
	if localErr == nil && !tooLarge && !readFailed {
		if cerr := f.Close(); cerr != nil {
			localErr = cerr
		}
	} else {
		_ = f.Close()
	}
	if localErr != nil {
		_ = os.Remove(partPath)
		return 0, s.internalIOError("写入暂存文件", localErr)
	}
	if readFailed {
		_ = os.Remove(partPath)
		return 0, &publish.APIError{StatusCode: 400, Code: "read_failed"}
	}
	// 流式读取可能跨过总时限：流结束后按既有超时回退，不能刷新活跃时间当成功。
	if finish := s.now(); finish.Sub(sess.CreatedAt) > uploadTotalTimeout {
		_ = os.Remove(partPath)
		if err := s.rollbackSessionLocked(*sess, finish); err != nil {
			return 0, err
		}
		return 0, &publish.APIError{StatusCode: 404, Code: "upload_not_found"}
	}
	if tooLarge {
		_ = os.Remove(partPath)
		return 0, &publish.APIError{StatusCode: 413, Code: "file_too_large"}
	}
	if n != entry.Size {
		_ = os.Remove(partPath)
		return 0, &publish.APIError{StatusCode: 422, Code: "size_mismatch", Detail: []string{name}}
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != entry.SHA256 {
		_ = os.Remove(partPath)
		return 0, &publish.APIError{StatusCode: 422, Code: "hash_mismatch", Detail: []string{name}}
	}
	if err := os.Rename(partPath, filepath.Join(staging, name)); err != nil {
		_ = os.Remove(partPath)
		return 0, s.internalIOError("替换暂存文件", err)
	}
	// 空闲超时以请求完成时间为准：长 PUT 结束不能立刻被判过期。
	sess.LastActiveAt = s.now()
	if err := store.Save(s.sessionPath(uploadID), sess); err != nil {
		return n, s.internalIOError("保存上传会话", err)
	}
	return n, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *Server) rollbackCommitFailureLocked(sess uploadSession, now time.Time) {
	if err := s.rollbackSessionLocked(sess, now); err != nil {
		s.logf("commit 失败回退 %s/%s/%d 清理失败: %v\n", sess.Author, sess.Title, sess.Num, err)
	}
}

// commitUpload 全量校验暂存会话，原子替换章节目录并持久化 ready 状态。
func (s *Server) commitUpload(uploadID string) (*publish.CommitResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	sess, err := s.checkActiveUploadLocked(uploadID, now)
	if err != nil {
		return nil, err
	}

	// 1. 清单结构与内容哈希（不信任 begin/PUT 时的校验）。
	if err := publish.ValidateManifest(sess.Files); err != nil {
		s.rollbackCommitFailureLocked(*sess, now)
		return nil, err
	}
	hash, hashErr := publish.ContentHash(sess.Files)
	if hashErr != nil || hash != sess.Hash {
		apiErr := &publish.APIError{StatusCode: 422, Code: "invalid_manifest", Detail: []string{"hash"}}
		s.rollbackCommitFailureLocked(*sess, now)
		return nil, apiErr
	}

	staging := s.stagingDir(uploadID)
	manifest := make(map[string]publish.FileEntry, len(sess.Files))
	for _, f := range sess.Files {
		manifest[f.Path] = f
	}

	// 2. 必需文件必须既在清单中又已暂存为普通文件。
	var missing []string
	for _, name := range publish.RequiredFiles {
		if _, ok := manifest[name]; !ok {
			missing = append(missing, name)
			continue
		}
		fi, statErr := os.Stat(filepath.Join(staging, name))
		if statErr != nil || !fi.Mode().IsRegular() {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		apiErr := &publish.APIError{StatusCode: 422, Code: publish.CodeMissingRequiredFiles, Detail: missing}
		s.rollbackCommitFailureLocked(*sess, now)
		return nil, apiErr
	}

	// 3. 所有清单文件按 Path 升序校验存在、大小与 SHA-256。
	files := append([]publish.FileEntry(nil), sess.Files...)
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	for _, e := range files {
		p := filepath.Join(staging, e.Path)
		fi, statErr := os.Stat(p)
		if statErr != nil || !fi.Mode().IsRegular() {
			apiErr := &publish.APIError{StatusCode: 422, Code: "missing_file", Detail: []string{e.Path}}
			s.rollbackCommitFailureLocked(*sess, now)
			return nil, apiErr
		}
		if fi.Size() != e.Size {
			apiErr := &publish.APIError{StatusCode: 422, Code: "size_mismatch", Detail: []string{e.Path}}
			s.rollbackCommitFailureLocked(*sess, now)
			return nil, apiErr
		}
		sum, sumErr := fileSHA256(p)
		if sumErr != nil {
			s.rollbackCommitFailureLocked(*sess, now)
			return nil, s.internalIOError("读取暂存文件 "+e.Path, sumErr)
		}
		if sum != e.SHA256 {
			apiErr := &publish.APIError{StatusCode: 422, Code: "hash_mismatch", Detail: []string{e.Path}}
			s.rollbackCommitFailureLocked(*sess, now)
			return nil, apiErr
		}
	}

	// 4. book.json 必须可解析（不存在可创建；损坏不得覆盖）。
	if _, loadErr := loadBookJSON(s.bookJSONPath(sess.Author, sess.Title)); loadErr != nil {
		apiErr := &publish.APIError{StatusCode: 500, Code: "book_meta"}
		s.rollbackCommitFailureLocked(*sess, now)
		return nil, apiErr
	}

	target := s.chapterDir(sess.Author, sess.Title, sess.Num)
	backup := staging + ".old"
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		s.rollbackCommitFailureLocked(*sess, now)
		return nil, s.internalIOError("创建章节目录", err)
	}
	targetExisted := false
	if _, statErr := os.Stat(target); statErr == nil {
		targetExisted = true
	} else if !os.IsNotExist(statErr) {
		s.rollbackCommitFailureLocked(*sess, now)
		return nil, &publish.APIError{StatusCode: 500, Code: "replace_failed"}
	}

	// 替换协议：target -> backup，staging -> target，写 ready。
	if targetExisted {
		if err := s.renamePath(target, backup); err != nil {
			s.rollbackCommitFailureLocked(*sess, now)
			return nil, &publish.APIError{StatusCode: 500, Code: "replace_failed"}
		}
	}
	if err := s.renamePath(staging, target); err != nil {
		if targetExisted {
			if rbErr := s.renamePath(backup, target); rbErr != nil {
				// 恢复失败：保留 backup 与 uploading 状态，由下次启动按 .old 恢复。
				s.logf("commit 恢复旧目录 %s -> %s 失败: %v\n", backup, target, rbErr)
				return nil, &publish.APIError{StatusCode: 500, Code: "replace_failed"}
			}
		}
		s.rollbackCommitFailureLocked(*sess, now)
		return nil, &publish.APIError{StatusCode: 500, Code: "replace_failed"}
	}

	readyState := chapterState{Num: sess.Num, State: publish.StateReady, Hash: sess.Hash, UpdatedAt: now}
	if err := s.saveStateLocked(sess.Author, sess.Title, sess.Num, readyState); err != nil {
		// 先把新目标移回暂存（或删掉），再把旧备份恢复回 target。
		if mvErr := s.renamePath(target, staging); mvErr != nil {
			_ = os.RemoveAll(target)
		}
		restored := true
		if targetExisted {
			if rbErr := s.renamePath(backup, target); rbErr != nil {
				restored = false
				s.logf("commit 写 ready 失败后恢复旧目录 %s -> %s 失败: %v\n", backup, target, rbErr)
			}
		}
		if !restored {
			// 保留 uploading 状态与 backup，由下次启动按 .old 恢复。
			return nil, &publish.APIError{StatusCode: 500, Code: "replace_failed"}
		}
		s.rollbackCommitFailureLocked(*sess, now)
		return nil, &publish.APIError{StatusCode: 500, Code: "replace_failed"}
	}

	// ready 已持久化：清理失败只记录，不推翻已提交状态。
	if _, statErr := os.Stat(backup); statErr == nil {
		if err := os.RemoveAll(backup); err != nil {
			s.logf("commit 清理备份 %s 失败: %v\n", backup, err)
		}
	} else if !os.IsNotExist(statErr) {
		s.logf("commit 检查备份 %s 失败: %v\n", backup, statErr)
	}
	if err := os.Remove(s.sessionPath(uploadID)); err != nil && !os.IsNotExist(err) {
		s.logf("commit 清理 session %s 失败: %v\n", uploadID, err)
	}
	if err := os.RemoveAll(staging); err != nil {
		s.logf("commit 清理暂存目录 %s 失败: %v\n", staging, err)
	}
	if err := os.RemoveAll(staging + ".discard"); err != nil {
		s.logf("commit 清理废弃目录 %s 失败: %v\n", staging+".discard", err)
	}
	if err := s.recomputeBookTotalLocked(sess.Author, sess.Title); err != nil {
		s.logf("commit 重算 %s/%s 总时长失败: %v\n", sess.Author, sess.Title, err)
	}
	return &publish.CommitResponse{State: publish.StateReady, Hash: sess.Hash}, nil
}

// loadBookJSON 读取 book.json；不存在返回 (zero, nil)，损坏/读失败返回错误。
func loadBookJSON(path string) (library.BookJSON, error) {
	var b library.BookJSON
	if err := store.LoadErr(path, &b); err != nil {
		if os.IsNotExist(err) {
			return library.BookJSON{}, nil
		}
		return library.BookJSON{}, err
	}
	return b, nil
}
