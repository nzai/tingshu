// Package store 是这个项目里唯一的 JSON 落盘点。
//
// 之前每个包各写了一份：有的原子写、有的直接写，有的编码失败返回 nil，
// 结果出现过 cues.json 被写成 null 却没人报错的情况。这里只有两个函数。
package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Save 把 v 原子写进 path（tmp + rename），并保证编码失败能报出来。
func Save(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("编码 %s: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Load 读 JSON。文件不存在或解析失败都返回 false，调用方按"没有"处理。
func Load(path string, v any) bool {
	return LoadErr(path, v) == nil
}

// LoadErr 读 JSON 并把错误交给调用方。
func LoadErr(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}
