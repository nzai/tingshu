package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/nzai/tingshu/internal/config"
	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/pdf"
	"github.com/nzai/tingshu/internal/pipeline"
	"github.com/nzai/tingshu/internal/store"
	"github.com/spf13/cobra"
)

// toc 只解析目录并打印识别结果，不生成任何内容。用来核对"章号/标题/页码"。
func newTOCCmd(cfgPath *string) *cobra.Command {
	var bookID string
	var apply, force bool
	cmd := &cobra.Command{
		Use:   "toc",
		Short: "打印从 PDF 目录里识别出的章节（--apply 把标题写回章节 meta）",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(*cfgPath)
			if err != nil {
				return err
			}
			dir, ok := library.ResolveBook(cfg.DataDir, bookID)
			if !ok {
				return fmt.Errorf("找不到这本书：%s", bookID)
			}
			runner := pdf.NewRunner(cfg.Poppler)
			pdfPath := filepath.Join(dir, "source.pdf")
			total, err := runner.PageCount(context.Background(), pdfPath)
			if err != nil {
				return err
			}
			pages, err := runner.Pages(context.Background(), pdfPath, 1, total)
			if err != nil {
				return err
			}
			ranges, ok := pipeline.DetectChapters(pages)
			if !ok {
				return fmt.Errorf("认不出目录")
			}
			for _, r := range ranges {
				fmt.Printf("%2d  %-55s p.%d–%d\n", r.Num, r.TitleEN, r.StartPage, r.EndPage)
			}
			if !apply {
				return nil
			}
			for _, r := range ranges {
				metaPath := filepath.Join(dir, "chapters", library.ChapterDirName(r.Num), "meta.json")
				var m library.ChapterMeta
				if !store.Load(metaPath, &m) {
					continue
				}
				if strings.TrimSpace(m.Title) != "" && !force {
					continue // 已经由朗读稿生成过中文标题，不覆盖
				}
				m.Title = r.TitleEN
				if m.DurationSeconds == 0 {
					// 还没生成音频的章节，页码也一并按新目录修正
					m.Pages = [2]int{r.StartPage, r.EndPage}
				}
				if err := store.Save(metaPath, m); err != nil {
					return err
				}
			}
			fmt.Printf("\n已写回 %d 章标题\n", len(ranges))
			return nil
		},
	}
	cmd.Flags().StringVar(&bookID, "book", "", "书 id（作者/书名）")
	cmd.Flags().BoolVar(&apply, "apply", false, "把标题写回章节 meta.json（只补空标题）")
	cmd.Flags().BoolVar(&force, "force", false, "连已有标题一起覆盖")
	_ = cmd.MarkFlagRequired("book")
	return cmd
}
