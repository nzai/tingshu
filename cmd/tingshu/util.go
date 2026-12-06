package main

import (
	"encoding/json"
	"os"
	"time"

	"github.com/nzai/tingshu/internal/asr"
	"github.com/nzai/tingshu/internal/config"
	"github.com/nzai/tingshu/internal/llm"
	"github.com/nzai/tingshu/internal/pdf"
	"github.com/nzai/tingshu/internal/pipeline"
	"github.com/nzai/tingshu/internal/store"
	"github.com/nzai/tingshu/internal/tts"
)

var started = time.Now()

func elapsed() string {
	d := time.Since(started)
	return fmtDuration(d)
}

func fmtDuration(d time.Duration) string {
	s := int(d.Seconds())
	return twoDigits(s/60) + ":" + twoDigits(s%60)
}

func twoDigits(n int) string {
	if n < 10 {
		return "0" + string(rune('0'+n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

func loadConfig(path string) (string, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return "", err
	}
	return cfg.DataDir, nil
}

func writeJSONFile(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

// newDeps 装配流水线依赖。add / rebuild / serve 三个命令以前各写一遍，
// 现在只有这里一处（顺带保证三者的并发、ffmpeg 路径、默认引擎完全一致）。
func newDeps(cfg *config.Config, node func(phase string, ch, total, sub, subTotal int)) (pipeline.Deps, error) {
	engines, err := tts.Build(cfg.TTS)
	if err != nil {
		return pipeline.Deps{}, err
	}
	engine, err := tts.Pick(engines, cfg.TTS.DefaultEngine)
	if err != nil {
		return pipeline.Deps{}, err
	}
	var asrRunner *asr.Runner
	if cfg.ASR.Enabled {
		asrRunner = &asr.Runner{Cfg: cfg.ASR, FFmpeg: cfg.FFmpeg.FFmpeg}
	}
	return pipeline.Deps{
		ASR:     asrRunner,
		LLM:     llm.New(cfg.LLM),
		PDF:     pdf.NewRunner(cfg.Poppler),
		TTS:     engine,
		Engines: engines,
		Workers: cfg.TTS.Workers,
		FFmpeg:  cfg.FFmpeg.FFmpeg,
		FFprobe: cfg.FFmpeg.FFprobe,
		Node:    node,
	}, nil
}

// storeLoad 是 store.Load 的薄别名，供 cmd 层少写一个 import。
func storeLoad(path string, v any) bool { return store.Load(path, v) }

// storeSave 让 cmd 层不必再 import store。
func storeSave(path string, v any) error { return store.Save(path, v) }
