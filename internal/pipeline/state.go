package pipeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// State 是这本书当前的构建进度，落盘到 bookDir/state.json。
type State struct {
	Phase         string    `json:"phase"`
	Chapter       int       `json:"chapter"`
	ChaptersTotal int       `json:"chapters_total"`
	Sub           int       `json:"sub"`
	SubTotal      int       `json:"sub_total"`
	UpdatedAt     time.Time `json:"updated_at"`
	Err           string    `json:"err,omitempty"`
}

const stateFile = "state.json"

// LoadState 读进度，没有就返回零值。
func LoadState(bookDir string) (*State, error) {
	raw, err := os.ReadFile(filepath.Join(bookDir, stateFile))
	if err != nil {
		if os.IsNotExist(err) {
			return &State{}, nil
		}
		return nil, err
	}
	var s State
	if err := json.Unmarshal(raw, &s); err != nil {
		return &State{}, nil
	}
	return &s, nil
}

// SaveState 原子写进度。
func SaveState(bookDir string, s *State) error {
	s.UpdatedAt = time.Now()
	return writeJSON(filepath.Join(bookDir, stateFile), s)
}

// doneFile 记录某一章已完成的步骤。
type doneFile struct {
	Steps map[string]string `json:"steps"` // step -> 输入哈希
}

func loadDone(chDir string) *doneFile {
	d := &doneFile{Steps: map[string]string{}}
	if raw, err := os.ReadFile(filepath.Join(chDir, "done.json")); err == nil {
		_ = json.Unmarshal(raw, d)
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
	return writeJSON(filepath.Join(chDir, "done.json"), d)
}
