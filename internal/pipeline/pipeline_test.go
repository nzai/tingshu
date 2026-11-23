package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nzai/tingshu/internal/pdf"
	"github.com/nzai/tingshu/internal/store"
	"github.com/nzai/tingshu/internal/tts"
)

type fakePDF struct{}

func (fakePDF) PageCount(context.Context, string) (int, error) { return 4, nil }

func (fakePDF) Pages(context.Context, string, int, int) ([]string, error) {
	return []string{"p1", "p2", "p3", "p4"}, nil
}

func (fakePDF) Text(_ context.Context, _ string, start, end int) (string, error) {
	if start >= 3 {
		return "第二章段落一。\n\n第二章段落二。", nil
	}
	return "第一章段落一。\n\n第一章段落二。", nil
}

func (fakePDF) Paragraphs(_ context.Context, _ string, start, end int) ([]pdf.SourcePara, error) {
	if start >= 3 {
		return []pdf.SourcePara{{Page: start, Text: "第二章段落一。"}, {Page: end, Text: "第二章段落二。"}}, nil
	}
	return []pdf.SourcePara{{Page: start, Text: "第一章段落一。"}, {Page: end, Text: "第一章段落二。"}}, nil
}

func (fakePDF) ExtractFigures(context.Context, string, int, int, string) ([]pdf.RawFigure, error) {
	return nil, nil
}

type fakeLLM struct{}

func (fakeLLM) Chat(_ context.Context, _, user string) (string, error) {
	if containsAny(user, "第二章") {
		return "TITLE: 第二章标题\n\n第二甲。第二乙。", nil
	}
	return "TITLE: 第一章标题\n\n第一甲。第一乙。", nil
}

func (fakeLLM) Describe(context.Context, string, string, []byte) (string, error) {
	return "图注", nil
}

type failingSynth struct{ failOn string }

func (f *failingSynth) ID() string { return "fake" }
func (f *failingSynth) Voices(context.Context) ([]tts.Voice, tts.Caps, error) {
	return []tts.Voice{{ID: "v1"}}, tts.Caps{}, nil
}
func (f *failingSynth) Synth(_ context.Context, req tts.Request) (tts.Result, error) {
	if f.failOn != "" && containsAny(req.Text, f.failOn) {
		return tts.Result{}, errors.New("模拟合成失败")
	}
	raw, err := os.ReadFile("testdata/chunk.mp3")
	if err != nil {
		return tts.Result{}, err
	}
	if err := os.WriteFile(req.OutPath, raw, 0o644); err != nil {
		return tts.Result{}, err
	}
	return tts.Result{AudioPath: req.OutPath, Boundaries: true,
		Events: []tts.Event{{OffsetMS: 0, DurationMS: 500, Text: "甲。"}}}, nil
}

func containsAny(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (stringIndex(haystack, needle) >= 0)
}

func stringIndex(h, n string) int {
	for i := 0; i+len(n) <= len(h); i++ {
		if h[i:i+len(n)] == n {
			return i
		}
	}
	return -1
}

func newBook(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	store.Save(filepath.Join(dir, "book.json"), map[string]any{
		"author": "Mark", "title": "Wizard",
		"tts": map[string]string{"engine": "fake", "voice": "v1", "rate": "+8%"},
	})
	for _, n := range []int{1, 2} {
		chDir := filepath.Join(dir, "chapters", map[int]string{1: "01", 2: "02"}[n])
		os.MkdirAll(chDir, 0o755)
		store.Save(filepath.Join(chDir, "meta.json"), map[string]any{
			"num": n, "title": "章节", "pages": []int{n*2 - 1, n * 2},
		})
	}
	return dir
}

func TestBuildProducesContentPack(t *testing.T) {
	dir := newBook(t)
	deps := Deps{LLM: fakeLLM{}, PDF: fakePDF{}, TTS: &failingSynth{}, Workers: 1}
	if err := Build(context.Background(), deps, dir, Options{}); err != nil {
		t.Fatal(err)
	}
	for _, ch := range []string{"01", "02"} {
		for _, f := range []string{"audio.mp3", "cues.json", "align.json", "source.json", "script.txt", "meta.json"} {
			if _, err := os.Stat(filepath.Join(dir, "chapters", ch, f)); err != nil {
				t.Fatalf("%s/%s 没生成: %v", ch, f, err)
			}
		}
	}
	state, _ := LoadState(dir)
	if state.Phase != "done" {
		t.Fatalf("phase = %q", state.Phase)
	}
}

func TestBuildStopsAtFailureAndResumes(t *testing.T) {
	dir := newBook(t)
	deps := Deps{LLM: fakeLLM{}, PDF: fakePDF{}, TTS: &failingSynth{failOn: "第二"}, Workers: 1}
	err := Build(context.Background(), deps, dir, Options{})
	if err == nil {
		t.Fatal("第二章合成失败应中止")
	}

	state, _ := LoadState(dir)
	if state.Phase != "failed" {
		t.Fatalf("phase = %q, want failed", state.Phase)
	}
	done1 := filepath.Join(dir, "chapters", "01", "done.json")
	if _, err := os.Stat(done1); err != nil {
		t.Fatalf("第一章应已完成: %v", err)
	}
	before, _ := os.Stat(done1)

	// 修复后重跑：第一章不该被重做
	time.Sleep(10 * time.Millisecond)
	deps2 := Deps{LLM: fakeLLM{}, PDF: fakePDF{}, TTS: &failingSynth{}, Workers: 1}
	if err := Build(context.Background(), deps2, dir, Options{}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(done1)
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("第一章被重跑了（done.json 的 mtime 变了）")
	}
}

type countingSynth struct{ calls int }

func (c *countingSynth) ID() string { return "counting" }
func (c *countingSynth) Voices(context.Context) ([]tts.Voice, tts.Caps, error) {
	return []tts.Voice{{ID: "v1"}}, tts.Caps{}, nil
}
func (c *countingSynth) Synth(_ context.Context, req tts.Request) (tts.Result, error) {
	c.calls++
	raw, err := os.ReadFile("testdata/chunk.mp3")
	if err != nil {
		return tts.Result{}, err
	}
	if err := os.WriteFile(req.OutPath, raw, 0o644); err != nil {
		return tts.Result{}, err
	}
	return tts.Result{AudioPath: req.OutPath, Boundaries: true,
		Events: []tts.Event{{OffsetMS: 0, DurationMS: 500, Text: "甲。"}}}, nil
}

func TestBuildWritesTotalSeconds(t *testing.T) {
	dir := newBook(t)
	deps := Deps{LLM: fakeLLM{}, PDF: fakePDF{}, TTS: &countingSynth{}, Workers: 1}
	if err := Build(context.Background(), deps, dir, Options{}); err != nil {
		t.Fatal(err)
	}
	var meta struct {
		TotalSeconds float64 `json:"total_seconds"`
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "book.json"))
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.TotalSeconds <= 0 {
		t.Fatalf("total_seconds = %v，应该在构建结束时回写", meta.TotalSeconds)
	}
}

func TestRebuildFromTTSForcesResynthesis(t *testing.T) {
	dir := newBook(t)
	eng := &countingSynth{}
	deps := Deps{LLM: fakeLLM{}, PDF: fakePDF{}, TTS: eng, Workers: 1}
	if err := Build(context.Background(), deps, dir, Options{}); err != nil {
		t.Fatal(err)
	}
	first := eng.calls
	if first == 0 {
		t.Fatal("第一次应该合成过")
	}
	if err := Build(context.Background(), deps, dir, Options{From: "tts"}); err != nil {
		t.Fatal(err)
	}
	if eng.calls == first {
		t.Fatal("--from tts 必须强制重新合成，不能复用旧音频")
	}
}

func TestBuildAppliesPronounceFile(t *testing.T) {
	dir := newBook(t)
	os.WriteFile(filepath.Join(dir, "pronounce.json"),
		[]byte(`{"第一甲":"di yi jia"}`), 0o644)
	eng := &capturingSynth{}
	deps := Deps{LLM: fakeLLM{}, PDF: fakePDF{}, TTS: eng, Workers: 1}
	if err := Build(context.Background(), deps, dir, Options{}); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, txt := range eng.texts {
		if strings.Contains(txt, "di yi jia") {
			found = true
		}
	}
	if !found {
		t.Fatalf("pronounce.json 没生效，合成收到的文本: %v", eng.texts[:1])
	}
}

type capturingSynth struct{ texts []string }

func (c *capturingSynth) ID() string { return "cap" }
func (c *capturingSynth) Voices(context.Context) ([]tts.Voice, tts.Caps, error) {
	return []tts.Voice{{ID: "v1"}}, tts.Caps{}, nil
}
func (c *capturingSynth) Synth(_ context.Context, req tts.Request) (tts.Result, error) {
	c.texts = append(c.texts, req.Text)
	raw, err := os.ReadFile("testdata/chunk.mp3")
	if err != nil {
		return tts.Result{}, err
	}
	if err := os.WriteFile(req.OutPath, raw, 0o644); err != nil {
		return tts.Result{}, err
	}
	return tts.Result{AudioPath: req.OutPath, Boundaries: true,
		Events: []tts.Event{{OffsetMS: 0, DurationMS: 500, Text: "甲。"}}}, nil
}

type countingLLM struct{ chats int }

func (c *countingLLM) Chat(_ context.Context, _, user string) (string, error) {
	c.chats++
	if strings.Contains(user, "解说句") {
		return `[{"cue_start":0,"cue_end":0,"para":0}]`, nil
	}
	return "TITLE: 标题\n\n甲。乙。", nil
}
func (c *countingLLM) Describe(context.Context, string, string, []byte) (string, error) {
	return "图注", nil
}

func TestRebuildFromTTSReusesScriptAndAlignment(t *testing.T) {
	dir := newBook(t)
	c := &countingLLM{}
	deps := Deps{LLM: c, PDF: fakePDF{}, TTS: &countingSynth{}, Workers: 1}
	if err := Build(context.Background(), deps, dir, Options{}); err != nil {
		t.Fatal(err)
	}
	first := c.chats
	if first == 0 {
		t.Fatal("第一次应该调过模型")
	}
	if err := Build(context.Background(), deps, dir, Options{From: "tts"}); err != nil {
		t.Fatal(err)
	}
	if c.chats != first {
		t.Fatalf("只重合成时不该再调模型：%d -> %d", first, c.chats)
	}
}

type promptRecorder struct{ all []string }

func (p *promptRecorder) Chat(_ context.Context, _, user string) (string, error) {
	p.all = append(p.all, user)
	return "TITLE: 标题\n\n甲。乙。", nil
}
func (p *promptRecorder) joined() string { return strings.Join(p.all, "\n@@\n") }
func (p *promptRecorder) Describe(context.Context, string, string, []byte) (string, error) {
	return "图注", nil
}

func TestBuildPassesBookInfoToNarrator(t *testing.T) {
	dir := newBook(t)
	rec := &promptRecorder{}
	deps := Deps{LLM: rec, PDF: fakePDF{}, TTS: &countingSynth{}, Workers: 1}
	if err := Build(context.Background(), deps, dir, Options{OnlyChapter: 1}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.joined(), "Wizard") {
		t.Fatalf("写稿提示里没有真实书名: %.160s", rec.joined())
	}
	if strings.Contains(rec.joined(), "这本书") || strings.Contains(rec.joined(), "未署名") {
		t.Fatalf("还在用占位书名/作者: %.160s", rec.joined())
	}
}
