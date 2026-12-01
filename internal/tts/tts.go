// Package tts 定义可拔插的语音合成部件。
//
// 一个引擎只需要做两件事：报出音色、把一段文字合成成音频（附带句子边界）。
// 内置实现是 exec 子进程协议与 http 远程协议，第三方引擎按同一契约接入。
package tts

import (
	"context"
	"fmt"
)

// Voice 是引擎提供的一个音色。
type Voice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Lang  string `json:"lang"`
}

// Caps 是引擎能力。Boundaries 表示能否给出逐句时间。
type Caps struct {
	Boundaries bool `json:"boundaries"`
	Rates      bool `json:"rates"`
}

// Event 是一句的起止时间，相对本块音频开头。
type Event struct {
	OffsetMS   int    `json:"offset_ms"`
	DurationMS int    `json:"duration_ms"`
	Text       string `json:"text"`
}

// Request 是一次合成请求。
type Request struct {
	Text    string
	Voice   string
	Rate    string
	Pitch   string
	OutPath string
}

// Result 是一次合成的产物。
type Result struct {
	AudioPath  string
	Events     []Event
	Boundaries bool
}

// Engine 是可拔插的合成器。
type Engine interface {
	ID() string
	Voices(ctx context.Context) ([]Voice, Caps, error)
	Synth(ctx context.Context, req Request) (Result, error)
}

// Pick 按 id 取引擎。
func Pick(engines map[string]Engine, id string) (Engine, error) {
	e, ok := engines[id]
	if !ok {
		return nil, fmt.Errorf("没有注册 TTS 引擎 %q", id)
	}
	return e, nil
}
