package main

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/nzai/tingshu/internal/config"
	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/pipeline"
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
	cmd.Flags().StringVar(&from, "from", "", "从哪一步重跑：figures/narrate/align/tts")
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
	bookDir, ok := library.ResolveBook(cfg.DataDir, bookID)
	if !ok {
		return fmt.Errorf("找不到这本书：%s", bookID)
	}

	deps, err := newDeps(cfg, func(phase string, ch, total, sub, subTotal int) {
		fmt.Fprintf(os.Stderr, "\r%s  %d/%d 章  %s", phase, ch, total, elapsed())
	})
	if err != nil {
		return err
	}
	return pipeline.Build(context.Background(), deps, bookDir,
		pipeline.Options{OnlyChapter: chapter, From: from})
}
