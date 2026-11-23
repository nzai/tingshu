// Package pdf 调 poppler 抽正文与插图，并把版面折断的行拼回去。
//
// 为什么不做纯 Go：pdftotext 对手册/排版复杂的书的还原质量远好于任何纯 Go
// 解析器，而抽错一行就毁一章的稿子。
package pdf

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/nzai/tingshu/internal/config"
)

// RawFigure 是从 PDF 抽出来的一张图。
type RawFigure struct {
	File   string
	Page   int
	Width  int
	Height int
}

// SourcePara 是带页码的一段原文。页码让图注能插到对的位置。
type SourcePara struct {
	Page int
	Text string
}

// Runner 是流水线需要的那几个能力。
type Runner interface {
	PageCount(ctx context.Context, path string) (int, error)
	Pages(ctx context.Context, path string, start, end int) ([]string, error)
	Text(ctx context.Context, path string, start, end int) (string, error)
	Paragraphs(ctx context.Context, path string, start, end int) ([]SourcePara, error)
	ExtractFigures(ctx context.Context, path string, start, end int, outDir string) ([]RawFigure, error)
}

// Extractor 是 Runner 的实现。
type Extractor struct {
	cfg config.Poppler
}

// NewRunner 建一个抽取器。
func NewRunner(cfg config.Poppler) *Extractor {
	if cfg.Pdftotext == "" {
		cfg.Pdftotext = "pdftotext"
	}
	if cfg.Pdfimages == "" {
		cfg.Pdfimages = "pdfimages"
	}
	if cfg.Pdfinfo == "" {
		cfg.Pdfinfo = "pdfinfo"
	}
	return &Extractor{cfg: cfg}
}

var (
	pageNumberLine = regexp.MustCompile(`^[-—–\s]*\d{1,3}[-—–\s]*$`)
	cjk            = regexp.MustCompile(`[\p{Han}]`)
	innerSpaces    = regexp.MustCompile(`[ \t]{2,}`)
	cjkSpaces      = regexp.MustCompile(`([\p{Han}])\s+([\p{Han}])`)
)

// CleanPage 把 pdftotext 的一页整理成连续正文（不含页眉判定）。
func CleanPage(raw string) string {
	return CleanPageWithHeaders(raw, nil)
}

// CleanPageWithHeaders 额外丢掉与 headers 完全相同的行（运行页眉）。
func CleanPageWithHeaders(raw string, headers []string) string {
	drop := make(map[string]bool, len(headers))
	for _, h := range headers {
		drop[strings.TrimSpace(h)] = true
	}

	var lines []string
	for _, line := range strings.Split(raw, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			if len(lines) > 0 && lines[len(lines)-1] != "" {
				lines = append(lines, "")
			}
			continue
		}
		if pageNumberLine.MatchString(s) || drop[s] {
			continue
		}
		lines = append(lines, s)
	}

	merged := make([]string, 0, len(lines))
	for _, s := range lines {
		if len(merged) == 0 {
			merged = append(merged, s)
			continue
		}
		prev := merged[len(merged)-1]
		if prev == "" || s == "" {
			merged = append(merged, s)
			continue
		}
		if strings.HasSuffix(prev, "。") || strings.HasSuffix(prev, "！") ||
			strings.HasSuffix(prev, "？") || strings.HasSuffix(prev, "：") ||
			strings.HasSuffix(prev, "”") || strings.HasSuffix(prev, "…") {
			merged = append(merged, s)
			continue
		}
		if strings.HasSuffix(prev, "-") && len(prev) > 2 {
			merged[len(merged)-1] = prev[:len(prev)-1] + s
			continue
		}
		if cjk.MatchString(lastRune(prev)) || cjk.MatchString(firstRune(s)) {
			merged[len(merged)-1] = prev + s
		} else {
			merged[len(merged)-1] = prev + " " + s
		}
	}

	text := strings.Join(merged, "\n")
	for strings.Contains(text, "\n\n\n") {
		text = strings.ReplaceAll(text, "\n\n\n", "\n\n")
	}
	text = cjkSpaces.ReplaceAllString(text, "$1$2")
	text = innerSpaces.ReplaceAllString(text, " ")
	return strings.TrimSpace(text)
}

func lastRune(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return ""
	}
	return string(r[len(r)-1])
}

func firstRune(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return ""
	}
	return string(r[0])
}

// Metadata 读 pdfinfo 里的元数据（Title / Author）。
func (e *Extractor) Metadata(ctx context.Context, path string) (map[string]string, error) {
	out, err := run(ctx, e.cfg.Pdfinfo, path)
	if err != nil {
		return nil, err
	}
	meta := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		meta[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return meta, nil
}

// PageCount 读 pdfinfo 的 Pages。
func (e *Extractor) PageCount(ctx context.Context, path string) (int, error) {
	out, err := run(ctx, e.cfg.Pdfinfo, path)
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "Pages:") {
			n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Pages:")))
			if err != nil {
				return 0, fmt.Errorf("pdfinfo 的 Pages 不是数字: %q", line)
			}
			return n, nil
		}
	}
	return 0, fmt.Errorf("pdfinfo 输出里没有 Pages")
}

// Paragraphs 返回带页码的段落，供写稿与图注定位用。
func (e *Extractor) Paragraphs(ctx context.Context, path string, start, end int) ([]SourcePara, error) {
	raws, err := e.Pages(ctx, path, start, end)
	if err != nil {
		return nil, err
	}
	headers := frequentHeaders(raws)
	var out []SourcePara
	for i, raw := range raws {
		page := start + i
		cleaned := CleanPageWithHeaders(raw, headers)
		for _, block := range strings.Split(cleaned, "\n\n") {
			if t := strings.TrimSpace(block); t != "" {
				out = append(out, SourcePara{Page: page, Text: t})
			}
		}
	}
	return out, nil
}

// Pages 返回每页的原始文本（未清洗），供章节识别用。
func (e *Extractor) Pages(ctx context.Context, path string, start, end int) ([]string, error) {
	var out []string
	for p := start; p <= end; p++ {
		raw, err := run(ctx, e.cfg.Pdftotext, "-f", strconv.Itoa(p), "-l", strconv.Itoa(p), "-layout", path, "-")
		if err != nil {
			return nil, fmt.Errorf("抽第 %d 页: %w", p, err)
		}
		out = append(out, raw)
	}
	return out, nil
}

// Text 抽 [start, end] 闭区间页的正文。
//
// 先粗抽一遍，把在多数页首行重复出现的短行认作运行页眉，再正式清洗；
// 否则"像冠军一样思考和交易"这种页眉会插进每一页开头。
func (e *Extractor) Text(ctx context.Context, path string, start, end int) (string, error) {
	raws := make([]string, 0, end-start+1)
	for p := start; p <= end; p++ {
		raw, err := run(ctx, e.cfg.Pdftotext, "-f", strconv.Itoa(p), "-l", strconv.Itoa(p), "-layout", path, "-")
		if err != nil {
			return "", fmt.Errorf("抽第 %d 页: %w", p, err)
		}
		raws = append(raws, raw)
	}
	headers := frequentHeaders(raws)
	var pages []string
	for _, raw := range raws {
		pages = append(pages, CleanPageWithHeaders(raw, headers))
	}
	return strings.Join(pages, "\n\n"), nil
}

// frequentHeaders 找出在超过 30% 页面的首行里出现的短行。
func frequentHeaders(raws []string) []string {
	if len(raws) < 3 {
		return nil
	}
	count := map[string]int{}
	for _, raw := range raws {
		for _, line := range strings.Split(raw, "\n") {
			s := strings.TrimSpace(line)
			if s == "" {
				continue
			}
			if len([]rune(s)) <= 30 && !pageNumberLine.MatchString(s) {
				count[s]++
			}
			break // 只看每页第一条非空行
		}
	}
	threshold := len(raws) * 3 / 10
	var headers []string
	for s, n := range count {
		if n >= threshold && n > 1 {
			headers = append(headers, s)
		}
	}
	return headers
}

// ExtractFigures 抽 [start, end] 区间里够大的图。宽度 < 300 或面积占比 < 5% 的丢掉。
func (e *Extractor) ExtractFigures(ctx context.Context, path string, start, end int, outDir string) ([]RawFigure, error) {
	listing, err := run(ctx, e.cfg.Pdfimages, "-list", path)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		page, num, width, height int
	}
	var keep []candidate
	for _, line := range strings.Split(listing, "\n")[2:] {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		page, err1 := strconv.Atoi(fields[0])
		num, err2 := strconv.Atoi(fields[1])
		width, err3 := strconv.Atoi(fields[3])
		height, err4 := strconv.Atoi(fields[4])
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			continue
		}
		if page < start || page > end {
			continue
		}
		if width < 300 || width*height < 612*792*5/100 {
			continue
		}
		keep = append(keep, candidate{page: page, num: num, width: width, height: height})
	}
	if len(keep) == 0 {
		return nil, nil
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}

	// 整页抽一次。注意：pdfimages -list 的序号是全书全局的，
	// 而 -f/-l 单页抽取时文件从 000 重新编号——所以要按"该页第几张"去对，
	// 不能拿全局序号当文件名（早期版本就是这么漏了全书一半的图）。
	byPage := map[int][]candidate{}
	for _, c := range keep {
		byPage[c.page] = append(byPage[c.page], c)
	}
	var figs []RawFigure
	for page, list := range byPage {
		sort.Slice(list, func(i, j int) bool { return list[i].num < list[j].num })
		prefix := filepath.Join(outDir, fmt.Sprintf("fig-p%d", page))
		if _, err := run(ctx, e.cfg.Pdfimages, "-png", "-f", strconv.Itoa(page),
			"-l", strconv.Itoa(page), path, prefix); err != nil {
			continue
		}
		matches, _ := filepath.Glob(prefix + "-*.png")
		sort.Strings(matches)
		for i, c := range list {
			if i >= len(matches) {
				break
			}
			figs = append(figs, RawFigure{
				File: filepath.Base(matches[i]), Page: page, Width: c.width, Height: c.height,
			})
		}
	}
	sort.Slice(figs, func(i, j int) bool {
		if figs[i].Page != figs[j].Page {
			return figs[i].Page < figs[j].Page
		}
		return figs[i].File < figs[j].File
	})
	return figs, nil
}

func run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s %v: %w（stderr: %s）", name, args, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
