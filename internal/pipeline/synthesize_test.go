package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nzai/tingshu/internal/audio"
	"github.com/nzai/tingshu/internal/tts"
)

type fakeSynth struct {
	events bool
}

func (f *fakeSynth) ID() string { return "fake" }
func (f *fakeSynth) Voices(context.Context) ([]tts.Voice, tts.Caps, error) {
	return []tts.Voice{{ID: "v1"}}, tts.Caps{Boundaries: true}, nil
}
func (f *fakeSynth) Synth(_ context.Context, req tts.Request) (tts.Result, error) {
	raw, err := os.ReadFile("testdata/chunk.mp3")
	if err != nil {
		return tts.Result{}, err
	}
	if err := os.WriteFile(req.OutPath, raw, 0o644); err != nil {
		return tts.Result{}, err
	}
	if !f.events {
		return tts.Result{AudioPath: req.OutPath, Boundaries: false}, nil
	}
	return tts.Result{
		AudioPath: req.OutPath, Boundaries: true,
		Events: []tts.Event{{OffsetMS: 0, DurationMS: 500, Text: "甲。"}, {OffsetMS: 500, DurationMS: 500, Text: "乙。"}},
	}, nil
}

func TestSplitChunks(t *testing.T) {
	text := strings.Repeat("这一句用来测试切块行为。", 100) // 1200 字
	chunks := SplitChunks(text, 450)
	if len(chunks) < 3 {
		t.Fatalf("chunks = %d", len(chunks))
	}
	for _, c := range chunks {
		if n := len([]rune(c)); n > 450 {
			t.Fatalf("块超长 %d", n)
		}
		if !strings.HasSuffix(c, "。") {
			t.Fatalf("块没在句号处断开: %q", c[:10])
		}
	}
	if strings.Join(chunks, "") != text {
		t.Fatal("拼回去不等于原文")
	}
}

func TestSynthesizeUsesBoundaries(t *testing.T) {
	dir := t.TempDir()
	eng := &fakeSynth{events: true}
	out := filepath.Join(dir, "ch.mp3")
	res, err := Synthesize(context.Background(), eng, SynthInput{
		Text: strings.Repeat("甲。乙。", 40), Voice: "v1", Rate: "+8%",
		WorkDir: dir, OutMP3: out, Workers: 1, ChunkLimit: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.CueSource != "boundary" {
		t.Fatalf("cue source = %q", res.CueSource)
	}
	if len(res.Cues) == 0 {
		t.Fatal("没有 cues")
	}
	if res.Cues[0].Start != 0 {
		t.Fatalf("首句起点 = %f", res.Cues[0].Start)
	}
	for i := 1; i < len(res.Cues); i++ {
		if res.Cues[i].Start <= res.Cues[i-1].Start {
			t.Fatalf("cue 时间不是递增的: %f -> %f", res.Cues[i-1].Start, res.Cues[i].Start)
		}
	}
	d, err := audio.Duration(context.Background(), "ffprobe", out)
	if err != nil {
		t.Fatal(err)
	}
	if d < 1.0 {
		t.Fatalf("音频太短: %f", d)
	}
	if last := res.Cues[len(res.Cues)-1]; last.End > d+0.2 {
		t.Fatalf("最后一句结束时间 %f 超过音频时长 %f", last.End, d)
	}
}

func TestSynthesizeFallsBackToEstimated(t *testing.T) {
	dir := t.TempDir()
	eng := &fakeSynth{events: false}
	res, err := Synthesize(context.Background(), eng, SynthInput{
		Text: "甲。乙。丙。", Voice: "v1", WorkDir: dir,
		OutMP3: filepath.Join(dir, "e.mp3"), Workers: 1, ChunkLimit: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.CueSource != "estimated" {
		t.Fatalf("cue source = %q", res.CueSource)
	}
	if len(res.Cues) != 3 {
		t.Fatalf("cues = %d, want 3（按句数估算）", len(res.Cues))
	}
}

func TestApplyPronounce(t *testing.T) {
	// 替换值原样插入，空格由调用方自己决定
	got := ApplyPronounce("重启之后行号会变。", map[string]string{"重启": "chong qi ", "行号": "hang hao "})
	if got != "chong qi 之后hang hao 会变。" {
		t.Fatalf("got %q", got)
	}
	if strings.Count(got, "。") != 1 {
		t.Fatal("标点被改了")
	}
}

func TestSynthesizeCleansIntermediates(t *testing.T) {
	dir := t.TempDir()
	eng := &fakeSynth{events: true}
	if _, err := Synthesize(context.Background(), eng, SynthInput{
		Text: "甲。乙。", Voice: "v1", WorkDir: dir,
		OutMP3: filepath.Join(dir, "final.mp3"), Workers: 1, ChunkLimit: 60,
	}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if name == "final.mp3" {
			continue
		}
		t.Fatalf("中间文件没清理: %s", name)
	}
}
