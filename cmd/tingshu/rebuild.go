package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/nzai/tingshu/internal/config"
	"github.com/nzai/tingshu/internal/llm"
	"github.com/nzai/tingshu/internal/pdf"
	"github.com/nzai/tingshu/internal/pipeline"
	"github.com/nzai/tingshu/internal/tts"
)

func newRebuildCmd(cfgPath *string) *cobra.Command {
	var bookID, from string
	var chapter int
	cmd := &cobra.Command{
		Use:   "rebuild",
		Short: "重跑某本书（可按章、按步骤）",
		RunE: func(_ *cobra.Command, _ []string) error {
			return runRebuild(*cfgPath, bookID, chapter, from)
		},
	}
	cmd.Flags().StringVar(&bookID, "book", "", "书的 id：<作者>/<书名>")
	cmd.Flags().IntVar(&chapter, "chapter", 0, "只跑这一章")
	cmd.Flags().StringVar(&from, "from", "", "从哪一步重跑：extract/narrate/align/tts")
	return cmd
}

func runRebuild(cfgPath, bookID string, chapter int, from string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	if bookID == "" {
		return fmt.Errorf("必须给 --book <作者>/<书名>")
	}
	bookDir := filepath.Join(cfg.DataDir, "library", filepath.FromSlash(bookID))
	if _, err := os.Stat(filepath.Join(bookDir, "book.json")); err != nil {
		return fmt.Errorf("找不到这本书：%s", bookDir)
	}

	engines, err := tts.Build(cfg.TTS)
	if err != nil {
		return err
	}
	engine, err := tts.Pick(engines, cfg.TTS.DefaultEngine)
	if err != nil {
		return err
	}
	deps := pipeline.Deps{
		LLM:     llm.New(cfg.LLM),
		PDF:     pdf.NewRunner(cfg.Poppler),
		TTS:     engine,
		Workers: cfg.TTS.Workers,
		FFmpeg:  cfg.FFmpeg.FFmpeg,
		FFprobe: cfg.FFmpeg.FFprobe,
		Node: func(phase string, ch, total, sub, subTotal int) {
			fmt.Fprintf(os.Stderr, "\r%s  %d/%d 章  %s", phase, ch, total, elapsed())
		},
	}
	return pipeline.Build(context.Background(), deps, bookDir,
		pipeline.Options{OnlyChapter: chapter, From: from})
}
