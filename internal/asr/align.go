package asr

import (
	"sort"
	"strings"
)

// Segment 是 ASR 输出的一段：起止时间（秒）+ 文本。
type Segment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

// normalized 去掉标点与空白，只留下可比的字符。
func normalized(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		case r >= 0x4e00 && r <= 0x9fff:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// timeline 把各段文本摊成"每个字一个时间点"的序列：段内按字数均分。
type timeline struct {
	chars []rune
	times []float64
}

func buildTimeline(segs []Segment) timeline {
	sort.Slice(segs, func(i, j int) bool { return segs[i].Start < segs[j].Start })
	var tl timeline
	for _, s := range segs {
		runes := []rune(normalized(s.Text))
		if len(runes) == 0 {
			continue
		}
		step := (s.End - s.Start) / float64(len(runes))
		for i, r := range runes {
			tl.chars = append(tl.chars, r)
			tl.times = append(tl.times, s.Start+float64(i)*step)
		}
	}
	return tl
}

// Align 把原稿的句子映射到 ASR 的时间轴上。
//
// 做法：对每个句子，在"当前指针附近的一个窗口"里做局部匹配（Smith-Waterman 打分），
// 找出这句话在 ASR 序列里最可能的起止位置，再取那两个字的时间。
// ASR 文本和原稿的相似度大约 0.94（同音字、漏字），所以需要容错而不是精确匹配。
func Align(segs []Segment, sentences []string) []Span {
	tl := buildTimeline(segs)
	if len(tl.chars) == 0 {
		return nil
	}
	out := make([]Span, 0, len(sentences))
	ptr := 0
	for _, sent := range sentences {
		want := []rune(normalized(sent))
		if len(want) == 0 {
			out = append(out, Span{})
			continue
		}
		lo := ptr - 40
		if lo < 0 {
			lo = 0
		}
		hi := ptr + len(want)*3 + 120
		if hi > len(tl.chars) {
			hi = len(tl.chars)
		}
		start, end := bestMatch(tl.chars[lo:hi], want)
		if start < 0 {
			// 找不到就按平均语速外推，保持单调
			t := tl.times[min(ptr, len(tl.times)-1)]
			out = append(out, Span{Start: t, End: t + float64(len(want))*0.18})
			continue
		}
		sIdx, eIdx := lo+start, lo+end
		out = append(out, Span{Start: tl.times[sIdx], End: tl.times[eIdx] + 0.15})
		ptr = eIdx + 1
	}
	// 保证单调
	for i := 1; i < len(out); i++ {
		if out[i].Start < out[i-1].End {
			mid := (out[i].Start + out[i-1].End) / 2
			out[i-1].End = mid
			out[i].Start = mid
		}
	}
	return out
}

// Span 是一句话在音频里的起止。
type Span struct {
	Start, End float64
}

// bestMatch 用 Smith-Waterman 局部对齐在 hay 里找出 needle 的最佳落点，
// 返回匹配区间 [start, end]（含端点）。ASR 与原稿有同音字/漏字，必须容错。
func bestMatch(hay, needle []rune) (int, int) {
	const (
		matchScore    = 1.0
		mismatchScore = -0.6
		gapScore      = -0.7
	)
	n, m := len(needle), len(hay)
	if n == 0 || m == 0 {
		return -1, -1
	}
	H := make([][]float64, n+1)
	T := make([][]int8, n+1)
	for i := range H {
		H[i] = make([]float64, m+1)
		T[i] = make([]int8, m+1)
	}
	best, bi, bj := 0.0, 0, 0
	for i := 1; i <= n; i++ {
		for j := 1; j <= m; j++ {
			diag := H[i-1][j-1] + mismatchScore
			if needle[i-1] == hay[j-1] {
				diag = H[i-1][j-1] + matchScore
			}
			up := H[i-1][j] + gapScore
			left := H[i][j-1] + gapScore
			bestLocal, dir := 0.0, int8(0)
			if diag > bestLocal {
				bestLocal, dir = diag, 1
			}
			if up > bestLocal {
				bestLocal, dir = up, 2
			}
			if left > bestLocal {
				bestLocal, dir = left, 3
			}
			H[i][j] = bestLocal
			T[i][j] = dir
			if bestLocal >= best {
				best, bi, bj = bestLocal, i, j
			}
		}
	}
	if bi == 0 || bj == 0 {
		return -1, -1
	}
	// 回溯到得分为 0 的格子，确定起止列
	i, j := bi, bj
	endCol := bj - 1
	startCol := j - 1
	for i > 0 && j > 0 && T[i][j] != 0 {
		switch T[i][j] {
		case 1:
			i--
			j--
		case 2:
			i--
		case 3:
			j--
		}
		startCol = j
	}
	return startCol, endCol
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
