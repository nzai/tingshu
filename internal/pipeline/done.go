package pipeline

import (
	"path/filepath"

	"github.com/nzai/tingshu/internal/store"
)

// doneFile 记录每一步的输入哈希：输入没变就跳过，实现断点续跑。
type doneFile struct {
	Steps map[string]string `json:"steps"`
}

func loadDone(chDir string) *doneFile {
	d := &doneFile{Steps: map[string]string{}}
	if store.Load(filepath.Join(chDir, "done.json"), d) {
		if d.Steps == nil {
			d.Steps = map[string]string{}
		}
	}
	return d
}

func (d *doneFile) has(step, hash string) bool {
	if hash == "" {
		_, ok := d.Steps[step]
		return ok
	}
	v, ok := d.Steps[step]
	return ok && v == hash
}

func (d *doneFile) mark(chDir, step, hash string) error {
	d.Steps[step] = hash
	return store.Save(filepath.Join(chDir, "done.json"), d)
}
