package pipeline

import (
	"fmt"
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/nzai/tingshu/internal/audio"
	"github.com/nzai/tingshu/internal/store"
	"github.com/nzai/tingshu/internal/tts"
)

// Cue 是一句解说的起止时间（秒，绝对）。
type Cue struct {
	Start float64 `json:"s"`
	End   float64 `json:"e"`
	Text  string  `json:"t"`
}

// SynthInput 是合成一地的全部输入。
type SynthInput struct {
	Text       string
	Voice      string
	Rate       string
	WorkDir    string
	OutMP3     string
	Workers    int
	ChunkLimit int
	Pronounce  map[string]string
	FFmpeg     string
	FFprobe    string
}

// SynthOutput 是合成结果。
type SynthOutput struct {
	Cues         []Cue
	TotalSeconds float64
	CueSource    string
}

// SplitChunks 按句号把稿子切成 <= limit 字的块，绝不切断句子。
func SplitChunks(text string, limit int) []string {
	if limit <= 0 {
		limit = 450
	}
	paras := strings.Split(text, "\n")
	var chunks []string
	var cur strings.Builder
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			chunks = append(chunks, s)
		}
		cur.Reset()
	}
	for _, para := range paras {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}
		for len([]rune(para)) > limit {
			cut := cutAtSentence(para, limit)
			if cur.Len() > 0 {
				flush()
			}
			chunks = append(chunks, strings.TrimSpace(para[:cut]))
			para = strings.TrimSpace(para[cut:])
		}
		if para == "" {
			continue
		}
		if len([]rune(cur.String()))+len([]rune(para)) > limit {
			flush()
		}
		cur.WriteString(para)
	}
	flush()
	return chunks
}

// cutAtSentence 在 limit 字节附近往前找最近的句号。
func cutAtSentence(s string, limit int) int {
	runes := []rune(s)
	if len(runes) <= limit {
		return len(s)
	}
	// 以 rune 计数在 limit 附近回退到句号
	byteIdx := 0
	count := 0
	for i, r := range s {
		if count == limit {
			byteIdx = i
			break
		}
		count++
		byteIdx = i + len(string(r))
	}
	head := s[:byteIdx]
	if idx := strings.LastIndexAny(head, "。！？"); idx > 0 {
		return idx + len("。")
	}
	return byteIdx
}

// RestorePronounce 把改写过的词还原，只用于展示层（字幕/正文）。
func RestorePronounce(text string, m map[string]string) string {
	if len(m) == 0 {
		return text
	}
	inv := make(map[string]string, len(m))
	for k, v := range m {
		inv[v] = k
	}
	keys := make([]string, 0, len(inv))
	for k := range inv {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, k := range keys {
		text = strings.ReplaceAll(text, k, inv[k])
	}
	return text
}

// ApplyPronounce 在送进 TTS 之前做词级替换。不改标点，句子数不变。
func ApplyPronounce(text string, m map[string]string) string {
	if len(m) == 0 {
		return text
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, k := range keys {
		text = strings.ReplaceAll(text, k, m[k])
	}
	return text
}

type chunkResult struct {
	index  int
	offset float64
	dur    float64
	events []tts.Event
	text   string
	wav    string
}

// Synthesize 分块合成、无损拼接、把句子时间换算成绝对时间。
func Synthesize(ctx context.Context, eng tts.Engine, in SynthInput) (SynthOutput, error) {
	if in.Workers <= 0 {
		in.Workers = 2
	}
	if in.FFmpeg == "" {
		in.FFmpeg = "ffmpeg"
	}
	if in.FFprobe == "" {
		in.FFprobe = "ffprobe"
	}
	chunks := SplitChunks(in.Text, in.ChunkLimit)
	if len(chunks) == 0 {
		return SynthOutput{}, fmt.Errorf("没有可合成的内容")
	}

	results := make([]chunkResult, len(chunks))
	sem := make(chan struct{}, in.Workers)
	var wg sync.WaitGroup
	var firstErr error
	var mu sync.Mutex

	for i, chunk := range chunks {
		wg.Add(1)
		go func(i int, chunk string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			base := filepath.Join(in.WorkDir, fmt.Sprintf("chunk-%03d", i))
			mp3 := base + ".mp3"
			res, err := eng.Synth(ctx, tts.Request{
				Text: ApplyPronounce(chunk, in.Pronounce), Voice: in.Voice, Rate: in.Rate, OutPath: mp3,
			})
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("第 %d 块合成失败: %w", i+1, err)
				}
				mu.Unlock()
				return
			}
			dur, err := audio.Duration(ctx, in.FFprobe, res.AudioPath)
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			wav := base + ".wav"
			if err := audio.ToWAV(ctx, in.FFmpeg, res.AudioPath, wav); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			results[i] = chunkResult{index: i, dur: dur, events: res.Events, text: chunk, wav: wav}
		}(i, chunk)
	}
	wg.Wait()
	if firstErr != nil {
		return SynthOutput{}, firstErr
	}

	var offset float64
	var wavs []string
	source := "boundary"
	for i := range results {
		results[i].offset = offset
		offset += results[i].dur
		if len(results[i].events) == 0 {
			source = "estimated"
		}
		wavs = append(wavs, results[i].wav)
	}

	allWAV := filepath.Join(in.WorkDir, "all.wav")
	if err := audio.Concat(ctx, in.FFmpeg, wavs, allWAV); err != nil {
		return SynthOutput{}, err
	}
	if err := audio.EncodeMP3(ctx, in.FFmpeg, allWAV, in.OutMP3); err != nil {
		return SynthOutput{}, err
	}
	total, err := audio.Duration(ctx, in.FFprobe, in.OutMP3)
	if err != nil {
		return SynthOutput{}, err
	}

	// 中间产物必须清掉：一本 400 分钟的书要堆出 2.6GB 的 wav/mp3 碎片。
	for _, w := range wavs {
		_ = os.Remove(w)
		_ = os.Remove(strings.TrimSuffix(w, ".wav") + ".mp3")
	}
	_ = os.Remove(allWAV)

	var cues []Cue
	for _, r := range results {
		if len(r.events) == 0 {
			cues = append(cues, estimateCues(r)...)
			continue
		}
		for _, e := range r.events {
			start := r.offset + float64(e.OffsetMS)/1000
			end := start + float64(e.DurationMS)/1000
			cues = append(cues, Cue{Start: start, End: end, Text: e.Text})
		}
	}
	if len(cues) == 0 {
		return SynthOutput{}, fmt.Errorf("没有产生任何 cues")
	}
	// 合成用的是同音/同义改写后的文本；字幕要显示原词，否则读者会看到"重度监管"这种替身
	for i := range cues {
		cues[i].Text = RestorePronounce(cues[i].Text, in.Pronounce)
	}
	for i := range cues {
		if cues[i].End > total {
			cues[i].End = total
		}
	}
	return SynthOutput{Cues: cues, TotalSeconds: total, CueSource: source}, nil
}

// estimateCues 在没有句边界时，按字数把这块时长分给各句。
func estimateCues(r chunkResult) []Cue {
	sentences := splitSentences(r.text)
	totalRunes := 0
	for _, s := range sentences {
		totalRunes += len([]rune(s))
	}
	if totalRunes == 0 {
		return nil
	}
	var out []Cue
	t := r.offset
	for _, s := range sentences {
		share := r.dur * float64(len([]rune(s))) / float64(totalRunes)
		out = append(out, Cue{Start: t, End: t + share, Text: s})
		t += share
	}
	return out
}

func splitSentences(text string) []string {
	var out []string
	var cur strings.Builder
	for _, r := range text {
		cur.WriteRune(r)
		if r == '。' || r == '！' || r == '？' {
			if s := strings.TrimSpace(cur.String()); s != "" {
				out = append(out, s)
			}
			cur.Reset()
		}
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, s)
	}
	return out
}

// WriteCues 落盘 cues.json。
func WriteCues(path string, cues []Cue) error {
	return store.Save(path, cues)
}

// WriteAlign 落盘 align.json。
func WriteAlign(path string, spans []AlignSpan) error {
	return store.Save(path, spans)
}

