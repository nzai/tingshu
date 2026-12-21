package publish

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// IsAllowedFile 报告 name 是否是契约第 5 节白名单中的单个 ASCII 文件名。
func IsAllowedFile(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return false
	}
	if strings.HasPrefix(name, ".") || strings.Contains(name, "..") {
		return false
	}
	if filepath.Base(name) != name {
		return false
	}
	switch name {
	case "meta.json", "script.txt", "cues.json", "source.json", "align.json", "audio.mp3":
		return true
	}
	if !strings.HasPrefix(name, "fig-") || !strings.HasSuffix(name, ".png") || len(name) <= len("fig-.png") {
		return false
	}
	mid := name[len("fig-") : len(name)-len(".png")]
	if mid == "" || strings.Contains(mid, "..") {
		return false
	}
	for _, r := range mid {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-':
		default:
			return false
		}
	}
	return true
}

// ContentHash 按契约第 8 节计算章内容哈希：按 path 升序的紧凑 JSON 数组的 sha256 hex。
// 不修改调用方传入的切片。
func ContentHash(files []FileEntry) (string, error) {
	cp := append([]FileEntry{}, files...)
	sort.Slice(cp, func(i, j int) bool { return cp[i].Path < cp[j].Path })
	raw, err := json.Marshal(cp)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func isHexSHA256(s string) bool {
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

// ValidateManifest 校验清单项（白名单、sha256、大小、重复路径）与必需文件集合。
// 项级非法返回 422 invalid_manifest；缺必需文件返回 422 missing_required_files。
func ValidateManifest(files []FileEntry) error {
	var problems []string
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		if !IsAllowedFile(f.Path) {
			problems = append(problems, "invalid path: "+f.Path)
		}
		if !isHexSHA256(f.SHA256) {
			problems = append(problems, "invalid sha256: "+f.Path)
		}
		if f.Size < 0 {
			problems = append(problems, "invalid size: "+f.Path)
		}
		if seen[f.Path] {
			problems = append(problems, "duplicate path: "+f.Path)
		}
		seen[f.Path] = true
	}
	if len(problems) > 0 {
		return &APIError{StatusCode: 422, Code: "invalid_manifest", Detail: problems}
	}
	var missing []string
	for _, name := range RequiredFiles {
		if !seen[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return &APIError{StatusCode: 422, Code: CodeMissingRequiredFiles, Detail: missing}
	}
	return nil
}

// BuildManifest 扫描章节目录中白名单内的常规文件，计算大小与 sha256，返回规范清单。
// 缺必需文件时返回 422 missing_required_files。
func BuildManifest(chapterDir string) (ChapterManifest, error) {
	entries, err := os.ReadDir(chapterDir)
	if err != nil {
		return ChapterManifest{}, err
	}
	files := make([]FileEntry, 0, len(entries))
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		if !IsAllowedFile(name) {
			continue
		}
		f, err := os.Open(filepath.Join(chapterDir, name))
		if err != nil {
			return ChapterManifest{}, err
		}
		h := sha256.New()
		n, copyErr := io.Copy(h, f)
		closeErr := f.Close()
		if copyErr != nil {
			return ChapterManifest{}, copyErr
		}
		if closeErr != nil {
			return ChapterManifest{}, closeErr
		}
		files = append(files, FileEntry{Path: name, SHA256: hex.EncodeToString(h.Sum(nil)), Size: n})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	if err := ValidateManifest(files); err != nil {
		return ChapterManifest{}, err
	}
	hash, err := ContentHash(files)
	if err != nil {
		return ChapterManifest{}, err
	}
	return ChapterManifest{Hash: hash, Files: files}, nil
}
