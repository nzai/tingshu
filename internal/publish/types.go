// Package publish 定义 serve 服务端与桌面客户端共享的发布契约：
// 冻结的 wire 类型与常量、文件白名单、内容哈希、清单校验与 HTTP 客户端。
// 契约事实来源是 docs/superpowers/specs/2026-12-21-publish-contract.md。
package publish

import "strings"

// 章节状态（冻结）。
const (
	StateAbsent    = "absent"
	StateUploading = "uploading"
	StateReady     = "ready"
	StateOffShelf  = "off_shelf"
)

// 冻结的错误码。
const (
	CodeChapterUploading     = "chapter_uploading"
	CodeChapterOffShelf      = "chapter_off_shelf"
	CodeMissingRequiredFiles = "missing_required_files"
)

// RequiredFiles 是每章提交为 ready 必须存在的文件集合（冻结）。
var RequiredFiles = []string{"meta.json", "audio.mp3", "cues.json", "script.txt"}

// FileEntry 是章清单中的一个文件。
type FileEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// ChapterManifest 是 begin 请求体，也是章内容的规范清单。
type ChapterManifest struct {
	Hash  string      `json:"hash"`
	Files []FileEntry `json:"files"`
}

// BeginResponse 是 begin 的响应体。
type BeginResponse struct {
	UploadID string `json:"uploadId"`
	State    string `json:"state"`
}

// ChapterStatus 是章节状态查询中的一项。
type ChapterStatus struct {
	Num   int    `json:"num"`
	State string `json:"state"`
	Hash  string `json:"hash"`
}

// BookStatus 是 GET /api/publish/books/{author}/{title} 的响应体。
type BookStatus struct {
	Author   string          `json:"author"`
	Title    string          `json:"title"`
	Chapters []ChapterStatus `json:"chapters"`
}

// CommitResponse 是 commit 的响应体。
type CommitResponse struct {
	State string `json:"state"`
	Hash  string `json:"hash"`
}

// ErrorResponse 是所有错误响应的统一 JSON 错误体。
type ErrorResponse struct {
	Error  string   `json:"error"`
	Detail []string `json:"detail,omitempty"`
}

// APIError 携带 HTTP 状态码与错误码；服务端直接把它写进 ErrorResponse。
type APIError struct {
	StatusCode int
	Code       string
	Detail     []string
}

func (e *APIError) Error() string {
	if len(e.Detail) > 0 {
		return e.Code + ": " + strings.Join(e.Detail, ", ")
	}
	return e.Code
}
