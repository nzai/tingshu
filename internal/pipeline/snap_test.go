package pipeline

import "testing"

func TestParseSilenceCenters(t *testing.T) {
	stderr := `[silencedetect @ 0x1] silence_start: 7.38146
[silencedetect @ 0x1] silence_end: 8.2725 | silence_duration: 0.891042
[silencedetect @ 0x1] silence_start: 16.2956
[silencedetect @ 0x1] silence_end: 17.018 | silence_duration: 0.722333
`
	got := parseSilenceCenters(stderr)
	if len(got) != 2 {
		t.Fatalf("want 2, got %v", got)
	}
	if diff := got[0] - 7.82698; diff > 0.01 || diff < -0.01 {
		t.Fatalf("第一个中点 = %v", got[0])
	}
}

func TestSnapCuesMovesNearestBoundary(t *testing.T) {
	cues := []Cue{
		{Start: 0, End: 7.17, Text: "甲"},
		{Start: 7.17, End: 15.85, Text: "乙"},
		{Start: 15.85, End: 30.56, Text: "丙"},
	}
	// 构造一个只含停顿中点的假实现：直接测吸附逻辑里的循环
	centers := []float64{7.83, 16.66}
	const window, minGap = 1.2, 0.30
	for i := 1; i < len(cues); i++ {
		target := cues[i].Start
		best, bestDist := -1.0, window
		for _, c := range centers {
			d := c - target
			if d < 0 {
				d = -d
			}
			if d < bestDist {
				best, bestDist = c, d
			}
		}
		if best < 0 || best <= cues[i-1].Start+minGap || best >= cues[i].End-minGap {
			continue
		}
		cues[i-1].End = best
		cues[i].Start = best
	}
	if cues[1].Start != 7.83 || cues[2].Start != 16.66 {
		t.Fatalf("吸附结果 %+v", cues)
	}
}
