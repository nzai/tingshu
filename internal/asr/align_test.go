package asr

import "testing"

func TestAlignMapsSentencesToSegments(t *testing.T) {
	// 两句一段，段长 10 秒，每段 20 个字（0.5 秒/字）
	sents := []string{
		"买股票之前第一件事不是看图形。",
		"也不是先算市盈率。",
		"分类不是为了给你贴标签玩。",
		"而是为了给你一个坐标。",
	}
	segs := []Segment{
		{Start: 0, End: 10, Text: "买股票之前第一件事不是看图形，也不是先算市盈率。"},
		{Start: 10, End: 20, Text: "分类不是为了给你贴标签玩，而是为了给你一个坐标。"}, // 故意错一个字
	}
	spans := Align(segs, sents)
	if len(spans) != 4 {
		t.Fatalf("want 4 spans, got %d", len(spans))
	}
	if spans[0].Start > 0.5 {
		t.Fatalf("第一句应从 0 开始，得到 %.2f", spans[0].Start)
	}
	// 第一句 15 字 / 整段 24 字 × 10 秒 ≈ 6.25 秒
	if spans[1].Start < 5.8 || spans[1].Start > 6.7 {
		t.Fatalf("第二句起点应在 6.25 秒附近，得到 %.2f", spans[1].Start)
	}
	if spans[2].Start < 9.5 || spans[2].Start > 11.5 {
		t.Fatalf("第三句起点应在 10 秒附近，得到 %.2f", spans[2].Start)
	}
	for i := 1; i < len(spans); i++ {
		if spans[i].Start+1e-9 < spans[i-1].Start {
			t.Fatalf("时间不单调: %d", i)
		}
	}
}
