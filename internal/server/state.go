package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/publish"
	"github.com/nzai/tingshu/internal/store"
)

const (
	uploadIdleTimeout                  = 10 * time.Minute
	uploadTotalTimeout                 = 60 * time.Minute
	defaultMaxUploadFileBytes    int64 = 512 << 20
	defaultMaxUploadSessionBytes int64 = 1 << 30
	defaultMaxActiveUploads            = 8
)

// chapterState 是每章的持久化状态，写在 data/state/<作者>/<书名>/<NN>.json。
type chapterState struct {
	Num       int       `json:"num"`
	State     string    `json:"state"` // uploading | ready | off_shelf | absent（absent tombstone 用于遮蔽旧章节目录）
	Hash      string    `json:"hash,omitempty"`
	Prev      string    `json:"prev,omitempty"`
	PrevHash  string    `json:"prev_hash,omitempty"`
	UploadID  string    `json:"upload_id,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// uploadSession 是一次上传会话，写在 data/uploads/<uploadId>.json。
type uploadSession struct {
	UploadID     string              `json:"upload_id"`
	Author       string              `json:"author"`
	Title        string              `json:"title"`
	Num          int                 `json:"num"`
	Hash         string              `json:"hash"`
	Files        []publish.FileEntry `json:"files"`
	Prev         string              `json:"prev"`
	PrevHash     string              `json:"prev_hash,omitempty"`
	CreatedAt    time.Time           `json:"created_at"`
	LastActiveAt time.Time           `json:"last_active_at"`
}

// validSegment 报告 s 是否可作为书标识的单个路径段。
func isSafeNameSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	if strings.ContainsAny(s, "/\\\x00") {
		return false
	}
	return filepath.Base(s) == s
}

// validSegment 报告 s 是否可作为书标识或路径段：除单个安全文件名外，
// 还拒绝控制字符与 Windows 盘符前缀。
func validSegment(s string) bool {
	if !isSafeNameSegment(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	// Windows 盘符路径（如 C:foo）
	if len(s) >= 2 && s[1] == ':' && (s[0] >= 'a' && s[0] <= 'z' || s[0] >= 'A' && s[0] <= 'Z') {
		return false
	}
	return true
}

// splitBookID 把 "<作者>/<书名>" 拆成两段并校验。
func splitBookID(id string) (author, title string, ok bool) {
	author, title, found := strings.Cut(id, "/")
	if !found || !validSegment(author) || !validSegment(title) || strings.Contains(title, "/") {
		return "", "", false
	}
	return author, title, true
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// libraryChapterDir 返回某章在书库中的目录；调用方须已校验 author/title/num。
func (s *Server) libraryChapterDir(author, title string, num int) string {
	return filepath.Join(s.cfg.DataDir, "library", author, title, "chapters", fmt.Sprintf("%02d", num))
}

func (s *Server) statePath(author, title string, num int) string {
	return filepath.Join(s.cfg.DataDir, "state", author, title, fmt.Sprintf("%02d.json", num))
}

func (s *Server) sessionPath(uploadID string) string {
	return filepath.Join(s.cfg.DataDir, "uploads", uploadID+".json")
}

func (s *Server) stagingDir(uploadID string) string {
	return filepath.Join(s.cfg.DataDir, "staging", uploadID)
}

// readStateLocked 读章节状态；不存在返回 false。调用方须持有 s.mu。
func (s *Server) readStateLocked(author, title string, num int) (chapterState, bool) {
	var st chapterState
	if !store.Load(s.statePath(author, title, num), &st) {
		return chapterState{}, false
	}
	return st, true
}

// saveStateLocked 保存章节状态。调用方须持有 s.mu。
func (s *Server) saveStateLocked(author, title string, num int, st chapterState) error {
	path := s.statePath(author, title, num)
	if s.saveStateFn != nil {
		return s.saveStateFn(path, st)
	}
	return store.Save(path, st)
}

// clearStateLocked 物理删除章节状态文件（不存在不算错）。只用于整本清理/测试清场，
// 不得用于回退到 absent（回退 absent 一律用 writeAbsentStateLocked 写 tombstone）。
// 调用方须持有 s.mu。
func (s *Server) clearStateLocked(author, title string, num int) error {
	if err := os.Remove(s.statePath(author, title, num)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// writeAbsentStateLocked 把章回退到 absent：写显式 {"state":"absent"} tombstone
// 遮蔽 legacy ready 回落，不得只删除状态文件。调用方须持有 s.mu。
func (s *Server) writeAbsentStateLocked(author, title string, num int, now time.Time) error {
	return s.saveStateLocked(author, title, num, chapterState{
		Num: num, State: publish.StateAbsent, UpdatedAt: now,
	})
}

// effectiveStateLocked 返回章的有效状态：状态文件（含显式 absent tombstone）优先；
// 状态文件缺失且旧章节目录存在→ready；都没按 absent。State 空/未知、状态文件损坏
// 或 Stat 出错一律按 absent，不回落 legacy ready。调用方须持有 s.mu。
func (s *Server) effectiveStateLocked(author, title string, num int) string {
	path := s.statePath(author, title, num)
	if st, ok := s.readStateLocked(author, title, num); ok {
		switch st.State {
		case publish.StateUploading, publish.StateReady, publish.StateOffShelf, publish.StateAbsent:
			return st.State
		default:
			// 空/未知状态：按未上架处理，绝不能回落到旧数据 ready 而把不可播章节放出来。
			return publish.StateAbsent
		}
	}
	if _, err := os.Stat(path); err == nil || !os.IsNotExist(err) {
		// 状态文件存在但读不出/解析失败，或 Stat 本身出错：按未上架处理，不回落到旧数据 ready。
		return publish.StateAbsent
	}
	if fi, err := os.Stat(s.libraryChapterDir(author, title, num)); err == nil && fi.IsDir() {
		return publish.StateReady
	}
	return publish.StateAbsent
}

// effectiveState 先惰性清理超时会话，再返回章的有效状态。
func (s *Server) effectiveState(author, title string, num int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.expireUploadsLocked(s.now()); err != nil {
		s.logf("expireUploads: %v\n", err)
	}
	return s.effectiveStateLocked(author, title, num)
}

// hasStateRecordsLocked 报告该书是否存在任何非 absent 状态记录（只剩 absent
// tombstone 的书不算，不为它创建 book.json）。调用方须持有 s.mu。
func (s *Server) hasStateRecordsLocked(author, title string) bool {
	entries, err := os.ReadDir(filepath.Join(s.cfg.DataDir, "state", author, title))
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		var st chapterState
		if !store.Load(filepath.Join(s.cfg.DataDir, "state", author, title, e.Name()), &st) {
			continue
		}
		if st.State != publish.StateAbsent {
			return true
		}
	}
	return false
}

// recomputeBookTotalLocked 按 ready 章节重算 book.json 的 total_seconds，保留原有
// Author/Title/TTS；书不存在（无 book.json、无章节目录、无状态记录）时不创建。
// 调用方须持有 s.mu。
func (s *Server) recomputeBookTotalLocked(author, title string) error {
	if !validSegment(author) || !validSegment(title) {
		return fmt.Errorf("非法书标识: %q/%q", author, title)
	}
	bookDir := filepath.Join(s.cfg.DataDir, "library", author, title)
	chaptersDir := filepath.Join(bookDir, "chapters")
	bookJSONPath := filepath.Join(bookDir, "book.json")

	var total float64
	hasChapterDir := false
	if entries, err := os.ReadDir(chaptersDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			hasChapterDir = true
			// 章号以目录名为准；meta.Num 是客户端上传内容，不可信也不能用于查状态。
			num, err := strconv.Atoi(e.Name())
			if err != nil || num <= 0 {
				continue
			}
			var meta library.ChapterMeta
			if !store.Load(filepath.Join(chaptersDir, e.Name(), "meta.json"), &meta) {
				continue
			}
			if s.effectiveStateLocked(author, title, num) != publish.StateReady {
				continue
			}
			total += meta.DurationSeconds
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("读章节目录 %s: %w", chaptersDir, err)
	}

	var b library.BookJSON
	loadErr := store.LoadErr(bookJSONPath, &b)
	if loadErr == nil {
		b.TotalSeconds = total
		return store.Save(bookJSONPath, b)
	}
	if !os.IsNotExist(loadErr) {
		// book.json 存在但解析失败：不覆盖，避免丢失作者/书名/TTS 设置。
		return fmt.Errorf("读 %s: %w", bookJSONPath, loadErr)
	}
	if !hasChapterDir && !s.hasStateRecordsLocked(author, title) {
		return nil
	}
	b = library.BookJSON{Author: author, Title: title, TotalSeconds: total}
	return store.Save(bookJSONPath, b)
}
