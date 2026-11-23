package pipeline

import (
	"context"
	"github.com/nzai/tingshu/internal/pdf"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// ChapterInput 是写稿需要的全部输入。
type ChapterInput struct {
	Num       int
	TitleEN   string
	BookTitle string
	Author    string
	PageFrom  int
	PageTo    int
	Text      string
	Paras     []pdf.SourcePara // 有页码的段落，用来把图注插到对的位置
	Figures   []Figure
}

// Chatter 是对话能力（llm.Client 满足它）。
type Chatter interface {
	Chat(ctx context.Context, system, user string) (string, error)
}

// Narrate 写一章的口播稿。被截断时返回空稿与错误，调用方不得落盘。
func Narrate(ctx context.Context, c Chatter, in ChapterInput) (string, string, error) {
	var b strings.Builder
	book := in.BookTitle
	if book == "" {
		book = "这本书"
	}
	if in.PageFrom > 0 {
		fmt.Fprintf(&b, "这一段出自《%s》（作者 %s），第 %d 章《%s》，原书第 %d–%d 页。目标字数：%d 字左右。\n\n",
			book, orUnknown(in.Author), in.Num, in.TitleEN, in.PageFrom, in.PageTo, targetChars(in))
	} else {
		fmt.Fprintf(&b, "这一段出自《%s》（作者 %s），第 %d 章《%s》。目标字数：%d 字左右。\n\n",
			book, orUnknown(in.Author), in.Num, in.TitleEN, targetChars(in))
	}

	text := in.Text
	if len(in.Paras) > 0 {
		text = textWithFigures(in.Paras, in.Figures)
	} else {
		for _, f := range in.Figures {
			if f.Caption == "" {
				continue
			}
			text += fmt.Sprintf("\n\n[图｜第%d页] 图注：%s", f.Page, f.Caption)
		}
	}
	b.WriteString("原文如下：\n<<<\n")
	b.WriteString(text)
	b.WriteString("\n>>>")

	out, err := c.Chat(ctx, narrationSystem, b.String())
	if err != nil {
		return "", "", err
	}
	title, body := ParseScript(out)
	if !looksLikeComplete(body) {
		return "", "", fmt.Errorf("稿子结尾是半句话（%q），按截断处理，整章重来", lastChars(body, 12))
	}
	return title, body, nil
}

// looksLikeComplete 判断正文是不是以完整句子的标点收尾。
// 模型有时会以 finish_reason=stop 却吐到一半停下，这种稿子绝不能进合成。
func looksLikeComplete(body string) bool {
	r := []rune(strings.TrimSpace(body))
	if len(r) == 0 {
		return false
	}
	return strings.ContainsRune("。！？…”）】」』\"'", r[len(r)-1])
}

func lastChars(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

func orUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return "未署名"
	}
	return s
}

func targetChars(in ChapterInput) int {
	n := len([]rune(in.Text)) / 3
	if n < 1200 {
		n = 1200
	}
	if n > 7000 {
		n = 7000
	}
	return n
}

// textWithFigures 把每张图的图注插在"它所在页的最后一段"之后，
// 这样模型读到那一页时就知道手边有哪张图，而不是在文末看到一堆积压的图注。
func textWithFigures(paras []pdf.SourcePara, figs []Figure) string {
	byPage := map[int][]Figure{}
	for _, f := range figs {
		if f.Caption != "" {
			byPage[f.Page] = append(byPage[f.Page], f)
		}
	}
	var b strings.Builder
	lastPage := 0
	flushPage := func(page int) {
		for _, f := range byPage[page] {
			fmt.Fprintf(&b, "\n\n[图｜第%d页] 图注：%s", f.Page, f.Caption)
		}
		delete(byPage, page)
	}
	for _, p := range paras {
		if p.Page != lastPage {
			if lastPage > 0 {
				flushPage(lastPage)
			}
			lastPage = p.Page
		}
		b.WriteString(p.Text)
		b.WriteString("\n\n")
	}
	if lastPage > 0 {
		flushPage(lastPage)
	}
	// 页码对不上的图（极少见）兜底放末尾
	for _, pending := range byPage {
		for _, f := range pending {
			fmt.Fprintf(&b, "\n\n[图｜第%d页] 图注：%s", f.Page, f.Caption)
		}
	}
	return strings.TrimSpace(b.String())
}

// ParseScript 拆出 TITLE 行与正文。
func ParseScript(s string) (string, string) {
	s = strings.TrimSpace(s)
	first, rest, _ := strings.Cut(s, "\n")
	head := strings.TrimSpace(first)
	upper := strings.ToUpper(head)
	if strings.HasPrefix(upper, "TITLE") {
		trimmed := strings.TrimSpace(head[len("TITLE"):])
		trimmed = strings.TrimLeft(trimmed, ":：")
		title := strings.TrimSpace(strings.Trim(trimmed, "《》\""))
		return title, strings.TrimSpace(rest)
	}
	return "", s
}

// AlignSpan 是一段解说对应的原文段落。
type AlignSpan struct {
	CueStart int `json:"cue_start"`
	CueEnd   int `json:"cue_end"`
	Para     int `json:"para"`
}

// Align 让模型把解说句映射回原文段落。
//
// 第一次结果如果"空档太大"，会带上漏掉的段号再问一次：对齐是纯文本活，
// 再问一次比让整章降级便宜得多（实测能把 16 段的空档补到 3 以内）。
func Align(ctx context.Context, c Chatter, paras, cues []string) ([]AlignSpan, error) {
	spans, err := alignOnce(ctx, c, paras, cues, "")
	if err != nil {
		return nil, err
	}
	normalized := normalizeSpans(spans, len(cues), len(paras))
	if ok, _, _ := SyncQuality(normalized, len(paras), len(cues)); ok {
		return normalized, nil
	}
	missing := missingParas(normalized, len(paras))
	if len(missing) == 0 {
		return normalized, nil
	}
	retry, err := alignOnce(ctx, c, paras, cues, gapHint(missing))
	if err != nil {
		return normalized, nil // 第二次失败就交第一次的结果，别把整章搞挂
	}
	second := normalizeSpans(retry, len(cues), len(paras))
	if betterAlignment(second, normalized, len(paras), len(cues)) {
		return second, nil
	}
	return normalized, nil
}

func alignOnce(ctx context.Context, c Chatter, paras, cues []string, hint string) ([]AlignSpan, error) {
	var b strings.Builder
	b.WriteString("原书段落：\n")
	for i, p := range paras {
		fmt.Fprintf(&b, "P%d: %s\n", i, truncateRunes(p, 300))
	}
	b.WriteString("\n解说句：\n")
	for i, s := range cues {
		fmt.Fprintf(&b, "C%d: %s\n", i, s)
	}
	if hint != "" {
		b.WriteString("\n" + hint + "\n")
	}
	out, err := c.Chat(ctx, alignSystem, b.String())
	if err != nil {
		return nil, err
	}
	raw := stripFence(out)
	var spans []AlignSpan
	if err := json.Unmarshal([]byte(raw), &spans); err != nil {
		return nil, fmt.Errorf("对齐结果不是 JSON: %w", err)
	}
	if len(spans) == 0 {
		return nil, fmt.Errorf("对齐结果为空")
	}
	return spans, nil
}

// missingParas 列出没被任何 span 覆盖的段号（相邻的合并成区间写出来）。
func missingParas(spans []AlignSpan, paraCount int) []int {
	hit := make([]bool, paraCount)
	for _, s := range spans {
		if s.Para >= 0 && s.Para < paraCount {
			hit[s.Para] = true
		}
	}
	var out []int
	for i, h := range hit {
		if !h {
			out = append(out, i)
		}
	}
	return out
}

func gapHint(missing []int) string {
	var parts []string
	for i := 0; i < len(missing); {
		j := i
		for j+1 < len(missing) && missing[j+1] == missing[j]+1 {
			j++
		}
		if i == j {
			parts = append(parts, fmt.Sprintf("P%d", missing[i]))
		} else {
			parts = append(parts, fmt.Sprintf("P%d–P%d", missing[i], missing[j]))
		}
		i = j + 1
	}
	return "上一轮你漏掉了这些原书段落：" + strings.Join(parts, "、") +
		"。它们必须被覆盖，请给出完整的对齐 JSON，不要省略。"
}

// betterAlignment 判断第二次是否更好：先看空档，再看覆盖率。
func betterAlignment(a, b []AlignSpan, paraCount, cueCount int) bool {
	_, covA, gapA := SyncQuality(a, paraCount, cueCount)
	_, covB, gapB := SyncQuality(b, paraCount, cueCount)
	if gapA != gapB {
		return gapA < gapB
	}
	return covA > covB
}

func stripFence(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

const (
	coverageFloor = 0.60
	maxParaGap    = 3
)

// SyncQuality 判定段落高亮够不够可信。
//
// 阈值按真书 13 章的数据校准：覆盖率 58%~100% 都算正常（说书本来就会略过一些段），
// 真正让人难受的是"文字长时间不动"，所以最大连续空档 ≤ 3 段是一票否决项，
// 覆盖率只挡掉那种大段大段没被讲到的章节（< 60%）。
func SyncQuality(spans []AlignSpan, paraCount, cueCount int) (ok bool, coverage float64, maxGap int) {
	if paraCount <= 0 {
		return false, 0, paraCount
	}
	covered := make([]bool, paraCount)
	for _, s := range spans {
		for p := s.Para; p <= s.Para; p++ {
			if p >= 0 && p < paraCount {
				covered[p] = true
			}
		}
	}
	hit := 0
	for _, c := range covered {
		if c {
			hit++
		}
	}
	coverage = float64(hit) / float64(paraCount)
	for i := 0; i < len(covered); {
		if covered[i] {
			i++
			continue
		}
		j := i
		for j < len(covered) && !covered[j] {
			j++
		}
		if j-i > maxGap {
			maxGap = j - i
		}
		i = j
	}
	return coverage >= coverageFloor && maxGap <= maxParaGap, coverage, maxGap
}

// normalizeSpans 把模型给的对齐结果收拾成"每句解说都有归属"：
// 排序、夹紧到合法范围、把空洞填给前一段（开头的空洞填给后一段）。
func normalizeSpans(spans []AlignSpan, cueCount, paraCount int) []AlignSpan {
	if cueCount <= 0 || paraCount <= 0 {
		return nil
	}
	cleaned := make([]AlignSpan, 0, len(spans))
	for _, s := range spans {
		if s.CueStart < 0 {
			s.CueStart = 0
		}
		if s.CueEnd >= cueCount {
			s.CueEnd = cueCount - 1
		}
		if s.CueStart > s.CueEnd {
			continue
		}
		if s.Para < 0 {
			s.Para = 0
		}
		if s.Para >= paraCount {
			s.Para = paraCount - 1
		}
		cleaned = append(cleaned, s)
	}
	sort.Slice(cleaned, func(i, j int) bool { return cleaned[i].CueStart < cleaned[j].CueStart })
	if len(cleaned) == 0 {
		return proportionalSpans(cueCount, paraCount)
	}

	var out []AlignSpan
	cursor := 0
	for _, s := range cleaned {
		if s.CueStart > cursor {
			out = append(out, AlignSpan{CueStart: cursor, CueEnd: s.CueStart - 1, Para: s.Para})
		}
		start := s.CueStart
		if start < cursor {
			start = cursor
		}
		if start > s.CueEnd {
			continue
		}
		out = append(out, AlignSpan{CueStart: start, CueEnd: s.CueEnd, Para: s.Para})
		cursor = s.CueEnd + 1
	}
	if cursor < cueCount {
		last := out[len(out)-1].Para
		out = append(out, AlignSpan{CueStart: cursor, CueEnd: cueCount - 1, Para: last})
	}
	return out
}
