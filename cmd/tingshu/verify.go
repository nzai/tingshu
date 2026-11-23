package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/pipeline"
)

func newVerifyCmd(cfgPath *string) *cobra.Command {
	var bookID string
	cmd := &cobra.Command{
		Use:   "verify",
		Short: "按现有产物重算各章 sync 状态并打印验收表（不调模型、不合成）",
		RunE: func(_ *cobra.Command, _ []string) error {
			return runVerify(*cfgPath, bookID)
		},
	}
	cmd.Flags().StringVar(&bookID, "book", "", "书的 id：<作者>/<书名>")
	return cmd
}

func runVerify(cfgPath, bookID string) error {
	if bookID == "" {
		return fmt.Errorf("必须给 --book <作者>/<书名>")
	}
	dataDir, err := loadConfig(cfgPath)
	if err != nil {
		return err
	}
	dir, found := library.ResolveBook(dataDir, bookID)
	if !found {
		return fmt.Errorf("找不到这本书：%s", bookID)
	}
	chRoot := filepath.Join(dir, "chapters")
	entries, err := os.ReadDir(chRoot)
	if err != nil {
		return err
	}
	var ok int
	fmt.Printf("%-4s %-14s %6s %5s %5s\n", "章", "sync", "覆盖", "空档", "时长")
	for _, e := range entries {
		chDir := filepath.Join(chRoot, e.Name())
		var src []struct{ Text string }
		var spans []pipeline.AlignSpan
		var meta library.ChapterMeta
		readJSON(filepath.Join(chDir, "source.json"), &src)
		readJSON(filepath.Join(chDir, "align.json"), &spans)
		readJSON(filepath.Join(chDir, "meta.json"), &meta)
		var cues []pipeline.Cue
		readJSON(filepath.Join(chDir, "cues.json"), &cues)

		good, coverage, gap := pipeline.SyncQuality(spans, len(src), len(cues))
		sync := "ok"
		switch {
		case len(spans) == 0:
			sync = "proportional"
		case !good:
			sync = "partial"
		}
		meta.Sync = sync
		writeJSONFile(filepath.Join(chDir, "meta.json"), meta)
		if sync == "ok" {
			ok++
		}
		fmt.Printf("%-4d %-14s %5.0f%% %5d %6.1f\n", meta.Num, sync, coverage*100, gap, meta.DurationSeconds)
	}
	fmt.Printf("\nsync ok: %d/%d\n", ok, len(entries))
	return nil
}

func readJSON(path string, v any) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	_ = json.Unmarshal(raw, v)
}

func readDataDir(cfgPath string) string {
	cfg, err := loadConfig(cfgPath)
	if err != nil {
		return "./data"
	}
	return cfg
}
