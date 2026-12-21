package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nzai/tingshu/internal/asr"
	"github.com/nzai/tingshu/internal/audio"
	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/llm"
	"github.com/nzai/tingshu/internal/pdf"
	"github.com/nzai/tingshu/internal/store"
	"github.com/nzai/tingshu/internal/tts"

	"github.com/nzai/tingshu/internal/util"
)

// LLM 是流水线需要的模型能力。
type LLM interface {
	Chat(ctx context.Context, system, user string) (string, error)
	Describe(ctx context.Context, system, user string, imagePNG []byte) (string, error)
}

// Deps 是注入的外部能力。
type Deps struct {
	LLM LLM
	PDF pdf.Runner
	// TTS 是默认引擎；Engines 是全部已注册的引擎，按书的 book.json 里的 engine 字段挑选。
	TTS     tts.Engine
	Engines map[string]tts.Engine
	// ASR 可选：用台式机的 whisper 转写生成的音频，把字幕时间改成实测值。
	ASR     *asr.Runner
	Workers int
	FFmpeg  string
	FFprobe string
	Node    func(phase string, chapter, total, sub, subTotal int) // 进度回调，可为 nil
}

// Options 控制从哪一步开始、只跑哪一章。
type Options struct {
	// SkipChapter 非空时，每章开始前问一次：true 就跳过这一章（留给队列里更晚的任务）。
	SkipChapter func(num int) bool
	From        string
	OnlyChapter int
	PageRange   string
}

// EnsureChapters 只做"认章节"这一步：导入时用，不生成任何音频。
// 懒生成模式下，导入只是登记，点开哪章才跑哪章。
func EnsureChapters(ctx context.Context, deps Deps, bookDir, pageRange string) (int, error) {
	meta, err := readBookJSON(bookDir)
	if err != nil {
		return 0, err
	}
	chapters, err := ensureChapters(ctx, deps, bookDir, Options{PageRange: pageRange}, meta)
	if err != nil {
		return 0, err
	}
	return len(chapters), nil
}

// Build 跑完一本书。
func Build(ctx context.Context, deps Deps, bookDir string, opts Options) error {
	meta, err := readBookJSON(bookDir)
	if err != nil {
		return err
	}
	chapters, err := ensureChapters(ctx, deps, bookDir, opts, meta)
	if err != nil {
		return err
	}

	// 进度只走 deps.Node：命令行打一行、网页写进 jobs.json。
	// 之前还额外维护一份 state.json，但没有任何地方读它，等于每次进度都多写一次盘。
	report := func(phase string, n, sub, subTotal int) {
		if deps.Node != nil {
			deps.Node(phase, n, len(chapters), sub, subTotal)
		}
	}

	// 一章失败不拖累其他章：记下来继续跑，最后统一报错。
	// 一本书要跑一两个小时，为一个坏章节丢掉其余成果不划算。
	var failures []string
	for _, ch := range chapters {
		if opts.OnlyChapter > 0 && ch.Num != opts.OnlyChapter {
			continue
		}
		if opts.SkipChapter != nil && opts.SkipChapter(ch.Num) {
			report("skipped", ch.Num, 0, 0)
			continue
		}
		if err := runChapter(ctx, deps, bookDir, meta, ch, opts, report); err != nil {
			failures = append(failures, fmt.Sprintf("第 %d 章: %v", ch.Num, err))
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("有 %d 章失败：\n%s", len(failures), strings.Join(failures, "\n"))
	}
	report("done", len(chapters), 0, 0)
	return writeTotal(bookDir, meta)
}

func readBookJSON(bookDir string) (*library.BookJSON, error) {
	var meta library.BookJSON
	if err := store.LoadErr(filepath.Join(bookDir, "book.json"), &meta); err != nil {
		return nil, fmt.Errorf("读 book.json: %w", err)
	}
	return &meta, nil
}

// ensureChapters 读已有章节目录；没有（或指定的章缺了）就现识别一次并补齐。
// 只创建缺的目录，不覆盖已有的产物。
func ensureChapters(ctx context.Context, deps Deps, bookDir string, opts Options, meta *library.BookJSON) ([]library.ChapterMeta, error) {
	list, err := loadChapters(bookDir)
	if err != nil {
		return nil, err
	}
	if len(list) > 0 && !missingChapter(list, opts.OnlyChapter) {
		// 目录解析修好之前登记的书，章节标题是空的：补一次就够，之后走快路径。
		if needTitles(list) {
			if filled, err := backfillTitles(ctx, deps, bookDir, list); err == nil {
				list = filled
			}
		}
		return list, nil
	}

	pdfPath := filepath.Join(bookDir, "source.pdf")
	total, err := deps.PDF.PageCount(ctx, pdfPath)
	if err != nil {
		return nil, err
	}
	pages, err := deps.PDF.Pages(ctx, pdfPath, 1, total)
	if err != nil {
		return nil, err
	}
	ranges, ok := DetectChapters(pages)
	if !ok {
		if opts.PageRange == "" {
			return nil, fmt.Errorf("认不出章节，且没有给页码范围（--pages 1-20,21-40）")
		}
		ranges, err = parsePageRanges(opts.PageRange)
		if err != nil {
			return nil, err
		}
	}
	for _, r := range ranges {
		dir := filepath.Join(bookDir, "chapters", library.ChapterDirName(r.Num))
		if _, statErr := os.Stat(dir); statErr == nil {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		m := library.ChapterMeta{
			Num: r.Num, Title: r.TitleEN, Pages: [2]int{r.StartPage, r.EndPage},
		}
		if err := store.Save(filepath.Join(dir, "meta.json"), m); err != nil {
			return nil, err
		}
	}
	out, err := loadChapters(bookDir)
	if err != nil {
		return nil, err
	}
	if missingChapter(out, opts.OnlyChapter) {
		return nil, fmt.Errorf("第 %d 章不存在（这本书只有 %d 章）", opts.OnlyChapter, len(out))
	}
	return out, nil
}

// missingChapter 判断指定的章是否不在列表里（want <= 0 表示不指定）。
func missingChapter(list []library.ChapterMeta, want int) bool {
	if want <= 0 {
		return false
	}
	for _, ch := range list {
		if ch.Num == want {
			return false
		}
	}
	return true
}

func loadChapters(bookDir string) ([]library.ChapterMeta, error) {
	entries, err := os.ReadDir(filepath.Join(bookDir, "chapters"))
	if err != nil {
		return nil, nil
	}
	var out []library.ChapterMeta
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		var m library.ChapterMeta
		if err := store.LoadErr(filepath.Join(bookDir, "chapters", e.Name(), "meta.json"), &m); err != nil {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

func parsePageRanges(s string) ([]ChapterRange, error) {
	var out []ChapterRange
	for i, part := range strings.Split(s, ",") {
		var a, b int
		if _, err := fmt.Sscanf(strings.TrimSpace(part), "%d-%d", &a, &b); err != nil {
			return nil, fmt.Errorf("页码范围 %q 看不懂（应为 1-20,21-40）", part)
		}
		out = append(out, ChapterRange{Num: i + 1, StartPage: a, EndPage: b})
	}
	return out, nil
}

func runChapter(ctx context.Context, deps Deps, bookDir string, meta *library.BookJSON,
	ch library.ChapterMeta, opts Options, report func(string, int, int, int)) error {

	chDir := filepath.Join(bookDir, "chapters", library.ChapterDirName(ch.Num))
	done := loadDone(chDir)
	start := ch.Pages[0]
	end := ch.Pages[1]

	// 1) 抽文 + 抽图 + 图注
	report("extracting", ch.Num, 0, 0)
	pdfPath := filepath.Join(bookDir, "source.pdf")
	sourceParas, err := deps.PDF.Paragraphs(ctx, pdfPath, start, end)
	if err != nil {
		return err
	}
	text := pdf.JoinParagraphs(sourceParas)

	// 排队的这段时间里章节 meta 可能被改过（用户点了"重生"换了配音）：
	// 以盘上的配音覆盖为准，否则旧快照会在收尾时把新配音冲掉。
	if fresh, ok := loadChapterMeta(chDir); ok {
		ch.Engine, ch.Voice, ch.Rate = fresh.Engine, fresh.Voice, fresh.Rate
	}

	// 章节级短路：同样的原文 + 同样的声音已经成功跑过，就不重做。
	ttsCfg := effectiveTTS(meta, ch)
	// 缓存键沿用旧格式（只含 voice|rate），否则已生成的书会全部失效重做。
	// 引擎由书/章节的配置决定，voice 已经能区分（edge 是 zh-CN-…，克隆是 clone）。
	chapterKey := hashString(text + "|" + ttsCfg.Voice + "|" + ttsCfg.Rate)
	if opts.From == "" && done.has("chapter", chapterKey) {
		return nil
	}
	rawFigs, err := deps.PDF.ExtractFigures(ctx, filepath.Join(bookDir, "source.pdf"), start, end, chDir)
	if err != nil {
		return err
	}
	figs := make([]Figure, 0, len(rawFigs))
	for _, f := range rawFigs {
		figs = append(figs, Figure{File: f.File, Name: f.File, Page: f.Page})
	}
	cache := NewCaptionCache()
	_ = cache.Load(bookDir)
	report("describing", ch.Num, 0, len(figs))
	figs, err = DescribeFigures(ctx, deps.LLM, figs, cache, chDir, func(done, total int) {
		report("describing", ch.Num, done, total)
	})
	if err != nil {
		return err
	}
	_ = cache.Save(bookDir)
	paras := splitParagraphs(text)
	_ = store.Save(filepath.Join(chDir, "source.json"), buildSource(sourceParas, figs))
	if opts.From == "figures" {
		// 只重抽图表：供"图没出来"这类问题单独修复，不动稿子和音频
		report("done", ch.Num, 0, 0)
		return nil
	}

	// 2) 写稿（已有稿子且不是从 narrate 重跑，就直接复用，别白花一次模型调用）
	report("narrating", ch.Num, 0, 0)
	var title, body string
	scriptPath := filepath.Join(chDir, "script.txt")
	if opts.From != "narrate" && opts.From != "extract" {
		if raw, err := os.ReadFile(scriptPath); err == nil {
			title, body = ParseScript(string(raw))
		}
	}
	if body == "" {
		title, body, err = Narrate(ctx, deps.LLM, ChapterInput{
			Num: ch.Num, TitleEN: ch.Title, BookTitle: meta.Title, Author: meta.Author,
			PageFrom: start, PageTo: end, Text: text, Paras: sourceParas, Figures: figs,
		})
		if err != nil {
			return err
		}
		_ = os.WriteFile(scriptPath, []byte("TITLE: "+title+"\n\n"+body+"\n"), 0o644)
	}

	// 3) 对齐（稿子没变就复用，别为了一次重合成再花一次对齐的钱）
	report("aligning", ch.Num, 0, 0)
	sentences := splitSentences(body)
	alignPath := filepath.Join(chDir, "align.json")
	alignKey := hashString(alignKeyFor(body, text))
	spans := readSpans(alignPath)
	sync := ch.Sync
	if sync == "" {
		sync = "ok"
	}
	if opts.From == "align" || !done.has("align", alignKey) || len(spans) == 0 {
		var alignErr error
		spans, alignErr = Align(ctx, deps.LLM, paras, sentences)
		sync = "ok"
		if alignErr != nil {
			spans = proportionalSpans(len(sentences), len(paras))
			sync = "proportional"
		}
		spans = normalizeSpans(spans, len(sentences), len(paras))
		if ok, _, _ := SyncQuality(spans, len(paras), len(sentences)); !ok && sync == "ok" {
			sync = "partial"
		}
		_ = WriteAlign(alignPath, spans)
		if err := done.mark(chDir, "align", alignKey); err != nil {
			return err
		}
	}

	// 4) 合成
	report("synthesizing", ch.Num, 0, 0)
	ttsKey := hashString(body + "|" + ttsCfg.Voice + "|" + ttsCfg.Rate)
	audioPath := filepath.Join(chDir, "audio.mp3")
	cuesPath := filepath.Join(chDir, "cues.json")
	var out SynthOutput
	if opts.From != "tts" && done.has("tts", ttsKey) && util.FileExists(audioPath) && util.FileExists(cuesPath) {
		// 稿子和声音都没变：只重算对齐时不必再花四分钟合成
		out.Cues = readCues(cuesPath)
		out.TotalSeconds, _ = audio.Duration(ctx, deps.FFprobe, audioPath)
		out.CueSource = ch.CueSource
		if out.CueSource == "" {
			out.CueSource = "boundary"
		}
	} else {
		eng := deps.TTS
		if e, ok := deps.Engines[ttsCfg.Engine]; ok && ttsCfg.Engine != "" {
			eng = e
		}
		out, err = Synthesize(ctx, eng, SynthInput{
			Text: body, Voice: ttsCfg.Voice, Rate: ttsCfg.Rate, WorkDir: chDir,
			Speed: ParseRate(ttsCfg.Rate),
			OnChunk: func(done, total int) {
				report("synthesizing", ch.Num, done, total)
			},
			Pronounce:  loadPronounce(bookDir),
			OutMP3:     audioPath,
			Workers:    deps.Workers,
			ChunkLimit: 450,
			FFmpeg:     deps.FFmpeg, FFprobe: deps.FFprobe,
		})
		if err != nil {
			return err
		}
		if out.CueSource == "estimated" {
			// 引擎没给句边界（例如本地克隆引擎）：让 ASR 把每句的起止时间测出来
			aligned := false
			if deps.ASR != nil {
				segs, err := deps.ASR.Transcribe(ctx, audioPath)
				switch {
				case err != nil:
					fmt.Fprintf(os.Stderr, "警告: ASR 对齐失败，回退到静音吸附: %v\n", err)
				case len(segs) > 0:
					sents := make([]string, len(out.Cues))
					for i := range out.Cues {
						sents[i] = out.Cues[i].Text
					}
					for i, sp := range asr.Align(segs, sents) {
						if sp.End > sp.Start {
							out.Cues[i].Start, out.Cues[i].End = sp.Start, sp.End
						}
					}
					// 首句从 0 起，末句收到音频末尾，避免留白
					out.Cues[0].Start = 0
					out.Cues[len(out.Cues)-1].End = out.TotalSeconds
					out.CueSource = "asr"
					aligned = true
				}
			}
			if !aligned {
				// ASR 没配或失败：退回按停顿粗调（比纯按字数准一点）
				out.Cues = SnapCues(ctx, deps.FFmpeg, audioPath, out.Cues)
			}
		}
		report("synthesizing", ch.Num, len(out.Cues), len(out.Cues))
		_ = WriteCues(cuesPath, out.Cues)
		if err := done.mark(chDir, "tts", ttsKey); err != nil {
			return err
		}
	}

	// 5) 打包
	ch.Title = util.FirstNonEmpty(title, ch.Title)
	ch.DurationSeconds = out.TotalSeconds
	ch.Sync = sync
	ch.CueSource = out.CueSource
	if err := store.Save(filepath.Join(chDir, "meta.json"), ch); err != nil {
		return err
	}
	if err := done.mark(chDir, "chapter", chapterKey); err != nil {
		return err
	}
	return nil
}

func buildSource(paras []pdf.SourcePara, figs []Figure) []map[string]any {
	out := make([]map[string]any, 0, len(paras))
	for _, p := range paras {
		out = append(out, map[string]any{"page": p.Page, "text": p.Text, "figs": []any{}})
	}
	// 图挂到"它所在页的最后一段"上，前端渲染时就在正文对应位置出现
	for _, f := range figs {
		target := -1
		for i, p := range paras {
			if p.Page <= f.Page {
				target = i
			}
		}
		if target < 0 {
			if len(out) == 0 {
				out = append(out, map[string]any{"page": f.Page, "text": "", "figs": []any{}})
			}
			target = 0
		}
		out[target]["figs"] = append(out[target]["figs"].([]any), map[string]string{
			"file": f.Name, "caption": f.Caption, "page": strconv.Itoa(f.Page),
		})
	}
	return out
}

func splitParagraphs(text string) []string {
	var out []string
	for _, p := range strings.Split(text, "\n\n") {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func proportionalSpans(cues, paras int) []AlignSpan {
	var out []AlignSpan
	for i := 0; i < cues; i++ {
		para := 0
		if cues > 0 && paras > 0 {
			para = i * paras / cues
			if para >= paras {
				para = paras - 1
			}
		}
		out = append(out, AlignSpan{CueStart: i, CueEnd: i, Para: para})
	}
	return out
}

// writeTotal 把全书时长回写进 book.json（侧栏要用）。
func writeTotal(bookDir string, meta *library.BookJSON) error {
	chapters, err := loadChapters(bookDir)
	if err != nil {
		return nil
	}
	total := 0.0
	for _, ch := range chapters {
		total += ch.DurationSeconds
	}
	meta.TotalSeconds = total
	return store.Save(filepath.Join(bookDir, "book.json"), meta)
}

// loadPronounce 读发音覆盖表（多音字补救）。没有文件就是空表。
func loadPronounce(bookDir string) map[string]string {
	var m map[string]string
	if !store.Load(filepath.Join(bookDir, "pronounce.json"), &m) {
		return nil
	}
	return m
}

func alignKeyFor(body, text string) string { return body + "|" + text }

func readSpans(p string) []AlignSpan {
	var spans []AlignSpan
	store.Load(p, &spans)
	return spans
}

func readCues(p string) []Cue {
	var cues []Cue
	store.Load(p, &cues)
	return cues
}

func hashString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// 让 llm.Client 明确满足依赖（编译期断言）。
var _ LLM = (*llm.Client)(nil)

// needTitles 判断是否还有章节缺标题。
func needTitles(list []library.ChapterMeta) bool {
	for _, c := range list {
		if strings.TrimSpace(c.Title) == "" {
			return true
		}
	}
	return false
}

// backfillTitles 重新解析目录，把标题写回已有章节（不动页码、不动音频）。
func backfillTitles(ctx context.Context, deps Deps, bookDir string, list []library.ChapterMeta) ([]library.ChapterMeta, error) {
	pdfPath := filepath.Join(bookDir, "source.pdf")
	total, err := deps.PDF.PageCount(ctx, pdfPath)
	if err != nil {
		return list, err
	}
	pages, err := deps.PDF.Pages(ctx, pdfPath, 1, total)
	if err != nil {
		return list, err
	}
	ranges, ok := DetectChapters(pages)
	if !ok {
		return list, fmt.Errorf("仍然认不出目录")
	}
	byNum := make(map[int]string, len(ranges))
	for _, r := range ranges {
		if strings.TrimSpace(r.TitleEN) != "" {
			byNum[r.Num] = r.TitleEN
		}
	}
	for i := range list {
		if strings.TrimSpace(list[i].Title) != "" {
			continue
		}
		if t, ok := byNum[list[i].Num]; ok {
			list[i].Title = t
			metaPath := filepath.Join(bookDir, "chapters", library.ChapterDirName(list[i].Num), "meta.json")
			_ = store.Save(metaPath, list[i])
		}
	}
	return list, nil
}

// effectiveTTS 取这一章实际使用的配音：章节覆盖 > 书的默认。
func effectiveTTS(meta *library.BookJSON, ch library.ChapterMeta) library.BookTTS {
	out := meta.TTS
	if ch.Engine != "" {
		out.Engine = ch.Engine
	}
	if ch.Voice != "" {
		out.Voice = ch.Voice
	}
	if ch.Rate != "" {
		out.Rate = ch.Rate
	}
	return out
}

// loadChapterMeta 重新读一次章节的 meta.json（只看配音覆盖字段的调用方用）。
func loadChapterMeta(chDir string) (library.ChapterMeta, bool) {
	var m library.ChapterMeta
	if !store.Load(filepath.Join(chDir, "meta.json"), &m) {
		return m, false
	}
	return m, true
}
