package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nzai/tingshu/internal/llm"
	"github.com/nzai/tingshu/internal/pdf"
)

type fakeChatter struct {
	reply string
	err   error
}

func (f *fakeChatter) Chat(_ context.Context, _, _ string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	return f.reply, nil
}

func TestParseScript(t *testing.T) {
	title, body := ParseScript("TITLE: 冠军不是天生的\n\n正文第一段。\n第二段。")
	if title != "冠军不是天生的" {
		t.Fatalf("title = %q", title)
	}
	if body != "正文第一段。\n第二段。" {
		t.Fatalf("body = %q", body)
	}

	title, body = ParseScript("没有标题行，直接开始正文。")
	if title != "" {
		t.Fatalf("title = %q, want empty", title)
	}
	if body != "没有标题行，直接开始正文。" {
		t.Fatalf("body = %q", body)
	}
}

func TestNarratePropagatesTruncation(t *testing.T) {
	c := &fakeChatter{err: llm.ErrTruncated}
	title, body, err := Narrate(context.Background(), c, ChapterInput{Num: 3, TitleEN: "x", Text: "src"})
	if !errors.Is(err, llm.ErrTruncated) {
		t.Fatalf("err = %v", err)
	}
	if body != "" || title != "" {
		t.Fatal("截断时不能返回任何稿子")
	}
}

func TestNarrateIncludesFigureCaptions(t *testing.T) {
	c := &fakeChatter{reply: "TITLE: 标题\n\n正文。"}
	_, _, err := Narrate(context.Background(), c, ChapterInput{
		Num: 10, TitleEN: "A Picture", Text: "source text",
		Figures: []Figure{{Page: 212, Name: "fig-p212-1.png", Caption: "三条均线向上发散。"}},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAlignParsesJSON(t *testing.T) {
	c := &fakeChatter{reply: "```json\n[{\"cue_start\":0,\"cue_end\":4,\"para\":0},{\"cue_start\":5,\"cue_end\":9,\"para\":1}]\n```"}
	cues := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}
	spans, err := Align(context.Background(), c, []string{"p0", "p1"}, cues)
	if err != nil {
		t.Fatal(err)
	}
	if len(spans) != 2 || spans[1].Para != 1 {
		t.Fatalf("spans = %+v", spans)
	}
}

func TestAlignRejectsGarbage(t *testing.T) {
	c := &fakeChatter{reply: "我觉得大概是这样吧"}
	if _, err := Align(context.Background(), c, []string{"p"}, []string{"a"}); err == nil {
		t.Fatal("非法 JSON 应报错")
	}
}

func TestSyncQuality(t *testing.T) {
	// 10 段，覆盖 8 段，最大空档 2 → ok
	spans := []AlignSpan{{0, 0, 0}, {1, 1, 1}, {2, 2, 2}, {3, 3, 3}, {4, 4, 4}, {5, 5, 5}, {6, 6, 6}, {7, 7, 9}}
	ok, coverage, maxGap := SyncQuality(spans, 10, 20)
	if !ok || coverage < 0.7 || maxGap != 2 {
		t.Fatalf("ok=%v coverage=%.2f gap=%d", ok, coverage, maxGap)
	}

	// 最大空档 4 → 不合格
	spans2 := []AlignSpan{{0, 0, 0}, {1, 1, 1}, {2, 2, 2}, {3, 3, 3}, {4, 4, 4}, {5, 5, 5}, {6, 6, 6}, {7, 7, 7}, {8, 8, 8}}
	ok2, _, gap2 := SyncQuality(spans2, 13, 20)
	if ok2 || gap2 <= 3 {
		t.Fatalf("ok=%v gap=%d", ok2, gap2)
	}
}

func TestNormalizeSpansFillsCueGaps(t *testing.T) {
	// 模型只给了 0-3 和 8-9，中间断了，尾巴也少了
	spans := []AlignSpan{{0, 3, 0}, {8, 9, 2}}
	out := normalizeSpans(spans, 12, 5)
	if out[0].CueStart != 0 {
		t.Fatalf("首句应从 0 开始: %+v", out)
	}
	covered := map[int]bool{}
	for _, s := range out {
		for c := s.CueStart; c <= s.CueEnd; c++ {
			covered[c] = true
		}
	}
	for c := 0; c < 12; c++ {
		if !covered[c] {
			t.Fatalf("cue %d 没被覆盖: %+v", c, out)
		}
	}
}

func TestNormalizeSpansClampsOutOfRange(t *testing.T) {
	spans := []AlignSpan{{0, 2, -1}, {3, 4, 99}}
	out := normalizeSpans(spans, 5, 3)
	for _, s := range out {
		if s.Para < 0 || s.Para > 2 {
			t.Fatalf("para 越界: %+v", s)
		}
	}
}

func TestTextWithFiguresPlacesCaptionAtItsPage(t *testing.T) {
	paras := []pdf.SourcePara{
		{Page: 1, Text: "第一页正文。"},
		{Page: 2, Text: "第二页正文。"},
		{Page: 3, Text: "第三页正文。"},
	}
	figs := []Figure{{Page: 2, Caption: "图上是一条 200 日均线。"}}
	out := textWithFigures(paras, figs)
	first := strings.Index(out, "第二页正文。")
	marker := strings.Index(out, "图注：图上是一条")
	third := strings.Index(out, "第三页正文。")
	if !(first < marker && marker < third) {
		t.Fatalf("图注位置不对: %q", out)
	}
}

func TestNarrateRejectsHalfSentence(t *testing.T) {
	c := &fakeChatter{reply: "TITLE: 标题\n\n讲到这里就断在半句"}
	_, body, err := Narrate(context.Background(), c, ChapterInput{Num: 1, TitleEN: "x", Text: "src"})
	if err == nil {
		t.Fatalf("结尾是半句必须报错，不能落盘（body=%q）", body)
	}
}

type recordingChatter struct{ lastUser string }

func (r *recordingChatter) Chat(_ context.Context, _, user string) (string, error) {
	r.lastUser = user
	return "TITLE: 标题\n\n正文。" , nil
}

func TestNarrateUsesRealBookTitleAndPages(t *testing.T) {
	c := &recordingChatter{}
	_, _, err := Narrate(context.Background(), c, ChapterInput{
		Num: 3, TitleEN: "x", Text: "src", BookTitle: "某本别的书", Author: "某人",
		PageFrom: 65, PageTo: 81,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.lastUser, "某本别的书") {
		t.Fatalf("提示里没有真实书名: %q", c.lastUser[:80])
	}
	if strings.Contains(c.lastUser, "Trade Like a Stock Market Wizard") {
		t.Fatal("书名不该写死成上一本书")
	}
	if !strings.Contains(c.lastUser, "65") || !strings.Contains(c.lastUser, "81") {
		t.Fatalf("提示里没有真实页码: %q", c.lastUser[:120])
	}
}

func TestNarratePlacesFigureCaptionsInPlace(t *testing.T) {
	c := &recordingChatter{}
	_, _, err := Narrate(context.Background(), c, ChapterInput{
		Num: 1, TitleEN: "x", BookTitle: "B", Author: "A",
		Paras:   []pdf.SourcePara{{Page: 1, Text: "第一页。"}, {Page: 2, Text: "第二页。"}},
		Figures: []Figure{{Page: 2, Caption: "图上是一条均线。"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.lastUser, "图注：图上是一条均线。") {
		t.Fatal("图注没进提示")
	}
	if strings.Index(c.lastUser, "第二页。") > strings.Index(c.lastUser, "图注：") {
		t.Fatal("图注应该插在对应页之后")
	}
}

func TestSyncQualityThresholdsFromRealData(t *testing.T) {
	// 真书里"覆盖 62%、空档 2"的章节读起来是正常的，不该降级
	var spans []AlignSpan
	covered := []int{0, 1, 2, 6, 7, 8, 12, 13, 14, 15}
	for _, p := range covered {
		spans = append(spans, AlignSpan{CueStart: p, CueEnd: p, Para: p})
	}
	ok, cov, gap := SyncQuality(spans, 16, 20)
	if !ok {
		t.Fatalf("覆盖 %.0f%% 空档 %d 应算 ok", cov*100, gap)
	}
}

type retryChatter struct {
	calls int
	first string
	then  string
}

func (r *retryChatter) Chat(_ context.Context, _, _ string) (string, error) {
	r.calls++
	if r.calls == 1 {
		return r.first, nil
	}
	return r.then, nil
}

func TestAlignRepairsGapsWithASecondPass(t *testing.T) {
	// 第一次只覆盖前 3 段，漏了 3~9 段；第二次补齐
	c := &retryChatter{
		first: `[{"cue_start":0,"cue_end":10,"para":0},{"cue_start":11,"cue_end":20,"para":1},{"cue_start":21,"cue_end":30,"para":2}]`,
		then:  `[{"cue_start":0,"cue_end":3,"para":0},{"cue_start":4,"cue_end":6,"para":1},{"cue_start":7,"cue_end":9,"para":2},{"cue_start":10,"cue_end":12,"para":3},{"cue_start":13,"cue_end":15,"para":4},{"cue_start":16,"cue_end":18,"para":5},{"cue_start":19,"cue_end":21,"para":6},{"cue_start":22,"cue_end":24,"para":7},{"cue_start":25,"cue_end":27,"para":8},{"cue_start":28,"cue_end":30,"para":9}]`,
	}
	paras := make([]string, 10)
	cues := make([]string, 31)
	for i := range paras {
		paras[i] = "段"
	}
	for i := range cues {
		cues[i] = "句"
	}
	spans, err := Align(context.Background(), c, paras, cues)
	if err != nil {
		t.Fatal(err)
	}
	if c.calls < 2 {
		t.Fatal("对齐留了大洞时应该再试一次")
	}
	ok, cov, gap := SyncQuality(normalizeSpans(spans, len(cues), len(paras)), len(paras), len(cues))
	if !ok {
		t.Fatalf("第二次应该更好: ok=%v cov=%.2f gap=%d", ok, cov, gap)
	}
}
