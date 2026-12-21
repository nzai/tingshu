package main

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/nzai/tingshu/internal/asr"
	"strconv"
	"strings"

	"github.com/nzai/tingshu/internal/config"
	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/pipeline"
	"github.com/nzai/tingshu/internal/store"
	"github.com/spf13/cobra"
)

// align-asr 只对已有音频做一次 ASR 强制对齐，重新写 cues.json 的时间。
// 用途：引擎换了、字幕时间不对，但不想重新合成时。
func newAlignASRCmd(cfgPath *string) *cobra.Command {
	var bookID, numStr string
	cmd := &cobra.Command{
		Use:   "align-asr",
		Short: "用 whisper 强制对齐已有音频，重写字幕时间",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(*cfgPath)
			if err != nil {
				return err
			}
			if !cfg.ASR.Enabled {
				return fmt.Errorf("配置里 asr.enabled 是 false")
			}
			num, err := strconv.Atoi(strings.TrimSpace(numStr))
			if err != nil {
				return fmt.Errorf("章号必须是数字：%q", numStr)
			}
			dir, ok := library.ResolveBook(cfg.DataDir, bookID)
			if !ok {
				return fmt.Errorf("找不到这本书：%s", bookID)
			}
			chDir := filepath.Join(dir, "chapters", fmt.Sprintf("%02d", num))
			var cues []pipeline.Cue
			if !store.Load(filepath.Join(chDir, "cues.json"), &cues) {
				return fmt.Errorf("读不到 cues.json：%s", chDir)
			}
			var meta library.ChapterMeta
			_ = store.Load(filepath.Join(chDir, "meta.json"), &meta)

			audioPath := filepath.Join(chDir, "audio.mp3")
			r := &asr.Runner{Cfg: cfg.ASR, FFmpeg: cfg.FFmpeg.FFmpeg}
			segs, err := r.Transcribe(context.Background(), audioPath)
			if err != nil {
				return err
			}
			sents := make([]string, len(cues))
			for i := range cues {
				sents[i] = cues[i].Text
			}
			spans := asr.Align(segs, sents)
			for i, sp := range spans {
				if sp.End > sp.Start {
					cues[i].Start, cues[i].End = sp.Start, sp.End
				}
			}
			cues[0].Start = 0
			cues[len(cues)-1].End = meta.DurationSeconds
			if err := pipeline.WriteCues(filepath.Join(chDir, "cues.json"), cues); err != nil {
				return err
			}
			meta.CueSource = "asr"
			if err := store.Save(filepath.Join(chDir, "meta.json"), meta); err != nil {
				return err
			}
			fmt.Printf("第 %d 章：%d 段转写，%d 句已重新对齐\n", num, len(segs), len(cues))
			return nil
		},
	}
	cmd.Flags().StringVar(&bookID, "book", "", "书 id（作者/书名）")
	cmd.Flags().StringVar(&numStr, "chapter", "", "章号（支持 6 / 06 两种写法）")
	_ = cmd.MarkFlagRequired("book")
	_ = cmd.MarkFlagRequired("chapter")
	return cmd
}
