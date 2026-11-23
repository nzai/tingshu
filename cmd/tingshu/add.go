package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/nzai/tingshu/internal/config"
	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/pdf"
	"github.com/nzai/tingshu/internal/pipeline"
	"github.com/nzai/tingshu/internal/tts"
)

type addFlags struct {
	author string
	title  string
	engine string
	voice  string
	rate   string
	pages  string
}

func newAddCmd(cfgPath *string) *cobra.Command {
	f := &addFlags{}
	cmd := &cobra.Command{
		Use:   "add <book.pdf>",
		Short: "把一本 PDF 做成内容包",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return runAdd(*cfgPath, args[0], f)
		},
	}
	cmd.Flags().StringVar(&f.author, "author", "", "作者（缺省读 PDF 元数据）")
	cmd.Flags().StringVar(&f.title, "title", "", "书名（缺省读 PDF 元数据）")
	cmd.Flags().StringVar(&f.engine, "engine", "", "TTS 引擎 id")
	cmd.Flags().StringVar(&f.voice, "voice", "", "音色 id（默认取 config 的 tts.default_voice）")
	cmd.Flags().StringVar(&f.rate, "rate", "", "语速（默认取 config 的 tts.default_rate）")
	cmd.Flags().StringVar(&f.pages, "pages", "", "手动页码（如 1-20,21-40）")
	return cmd
}

func runAdd(cfgPath, pdfPath string, f *addFlags) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	runner := pdf.NewRunner(cfg.Poppler)
	meta, err := runner.Metadata(context.Background(), pdfPath)
	if err != nil {
		return fmt.Errorf("读 PDF 元数据: %w", err)
	}
	author := firstNonEmpty(f.author, meta["Author"])
	title := firstNonEmpty(f.title, meta["Title"])
	if author == "" || title == "" {
		return &exitError{code: 2, err: fmt.Errorf("这本书的元数据里没有%s，请用 --author 和 --title 指定",
			missing(author, title))}
	}

	engineID := f.engine
	if engineID == "" {
		engineID = cfg.TTS.DefaultEngine
	}
	book, err := library.Import(cfg.DataDir, library.ImportRequest{
		PDFPath: pdfPath, Author: author, Title: title,
		TTS: library.BookTTS{
			Engine: engineID,
			Voice:  firstNonEmpty(f.voice, cfg.TTS.DefaultVoice),
			Rate:   firstNonEmpty(f.rate, cfg.TTS.DefaultRate),
		},
	})
	if errors.Is(err, library.ErrBookExists) {
		return &exitError{code: 3, err: fmt.Errorf("已存在同名书：%s（要覆盖先删目录，或改 --title）", author+"/"+title)}
	}
	if err != nil {
		return err
	}

	engines, err := tts.Build(cfg.TTS)
	if err != nil {
		return err
	}
	engine, err := tts.Pick(engines, engineID)
	if err != nil {
		return err
	}
	deps := pipeline.Deps{
		PDF:     runner,
		TTS:     engine,
		Workers: cfg.TTS.Workers,
		FFmpeg:  cfg.FFmpeg.FFmpeg,
		FFprobe: cfg.FFmpeg.FFprobe,
		Node: func(phase string, ch, total, sub, subTotal int) {
			if subTotal > 0 {
				fmt.Fprintf(os.Stderr, "\r%s  %d/%d 章  %d/%d  %s", phase, ch, total, sub, subTotal, elapsed())
			} else {
				fmt.Fprintf(os.Stderr, "\r%s  %d/%d 章  %s", phase, ch, total, elapsed())
			}
		},
	}
	fmt.Fprintf(os.Stderr, "导入：%s / %s\n", author, title)
	n, err := pipeline.EnsureChapters(context.Background(), deps, book.Dir, f.pages)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "认出 %d 章，已登记；点开哪章才生成哪章（懒生成）：%s\n", n, book.Dir)
	return nil
}

func missing(author, title string) string {
	switch {
	case author == "" && title == "":
		return "作者和书名"
	case author == "":
		return "作者"
	default:
		return "书名"
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = out.ReadFrom(in)
	return err
}
