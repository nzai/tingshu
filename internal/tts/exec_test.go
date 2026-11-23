package tts

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nzai/tingshu/internal/config"
)

func fakeEngine(t *testing.T) *ExecEngine {
	t.Helper()
	script, err := filepath.Abs("testdata/fake-engine.sh")
	if err != nil {
		t.Fatal(err)
	}
	return &ExecEngine{IDValue: "fake", Command: []string{"bash", script}}
}

func TestVoices(t *testing.T) {
	e := fakeEngine(t)
	voices, caps, err := e.Voices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(voices) != 2 {
		t.Fatalf("voices = %d, want 2", len(voices))
	}
	if voices[0].ID != "v1" || voices[1].Label != "丙丁" {
		t.Fatalf("voices = %+v", voices)
	}
	if !caps.Boundaries {
		t.Fatal("caps.Boundaries 应为 true")
	}
}

func TestSynthSucceeds(t *testing.T) {
	e := fakeEngine(t)
	out := filepath.Join(t.TempDir(), "chunk.mp3")
	res, err := e.Synth(context.Background(), Request{
		Text: "第一句。第二句。", Voice: "v1", Rate: "+8%", OutPath: out,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Boundaries {
		t.Fatal("result.Boundaries 应为 true")
	}
	if len(res.Events) != 2 || res.Events[1].OffsetMS != 500 {
		t.Fatalf("events = %+v", res.Events)
	}
	if fi, err := os.Stat(out); err != nil || fi.Size() < 1000 {
		t.Fatalf("音频没落盘且够大: %v %v", fi, err)
	}
}

func TestSynthFailsOnExitCode(t *testing.T) {
	e := fakeEngine(t)
	_, err := e.Synth(context.Background(), Request{
		Text: "x", Voice: "boom", OutPath: filepath.Join(t.TempDir(), "o.mp3"),
	})
	if err == nil {
		t.Fatal("引擎退出码非 0 时应报错")
	}
}

func TestSynthFailsOnEmptyAudio(t *testing.T) {
	e := fakeEngine(t)
	_, err := e.Synth(context.Background(), Request{
		Text: "x", Voice: "silent", OutPath: filepath.Join(t.TempDir(), "o.mp3"),
	})
	if err == nil {
		t.Fatal("0 字节音频应被视为失败（edge-tts 限流的典型表现）")
	}
}

func TestBuildRegistry(t *testing.T) {
	engines, err := Build(config.TTS{
		DefaultEngine: "fake",
		Engines: []config.Engine{
			{ID: "fake", Type: "exec", Command: []string{"bash", "x.sh"}},
			{ID: "remote", Type: "http", BaseURL: "http://127.0.0.1:1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(engines) != 2 {
		t.Fatalf("engines = %d", len(engines))
	}
	if _, err := Pick(engines, "nope"); err == nil {
		t.Fatal("Pick 未知引擎应报错")
	}
}

func TestSynthRetriesTransientFailures(t *testing.T) {
	script, err := filepath.Abs("testdata/flaky-engine.sh")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLAKY_COUNTER", filepath.Join(t.TempDir(), "count"))
	e := &ExecEngine{IDValue: "flaky", Command: []string{"bash", script}}
	out := filepath.Join(t.TempDir(), "o.mp3")
	res, err := e.Synth(context.Background(), Request{Text: "x", Voice: "v1", OutPath: out})
	if err != nil {
		t.Fatalf("引擎层应该重试掉瞬时失败: %v", err)
	}
	if len(res.Events) != 1 {
		t.Fatalf("events = %+v", res.Events)
	}
}

func TestSynthTimesOutOnHungEngine(t *testing.T) {
	script, err := filepath.Abs("testdata/hang-engine.sh")
	if err != nil {
		t.Fatal(err)
	}
	e := &ExecEngine{
		IDValue: "hang", Command: []string{"bash", script},
		Attempts: 2, Backoff: 10 * time.Millisecond, Timeout: 150 * time.Millisecond,
	}
	start := time.Now()
	_, err = e.Synth(context.Background(), Request{Text: "x", Voice: "v1",
		OutPath: filepath.Join(t.TempDir(), "o.mp3")})
	if err == nil {
		t.Fatal("卡死的引擎必须超时报错，不能无限等待")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("超时没生效，耗时 %v", elapsed)
	}
}

func TestSynthConcurrentChunksReadTheirOwnRequest(t *testing.T) {
	script, err := filepath.Abs("testdata/echo-engine.sh")
	if err != nil {
		t.Fatal(err)
	}
	e := &ExecEngine{IDValue: "echo", Command: []string{"bash", script}}
	dir := t.TempDir()

	var wg sync.WaitGroup
	var mu sync.Mutex
	got := map[string]string{}
	for _, text := range []string{"block-A", "block-B"} {
		wg.Add(1)
		go func(text string) {
			defer wg.Done()
			res, err := e.Synth(context.Background(), Request{
				Text: text, Voice: "v1", OutPath: filepath.Join(dir, text+".mp3"),
			})
			if err != nil {
				t.Errorf("%s: %v", text, err)
				return
			}
			mu.Lock()
			got[text] = res.Events[0].Text
			mu.Unlock()
		}(text)
	}
	wg.Wait()

	for req, echoed := range got {
		if echoed != req {
			t.Fatalf("块 %s 读到了别人的请求：回显 %q", req, echoed)
		}
	}
}
