package tts

import (
	"fmt"
	"strings"

	"github.com/nzai/tingshu/internal/config"
)

// Build 按配置装配所有引擎，key 是引擎 id。
func Build(cfg config.TTS) (map[string]Engine, error) {
	engines := make(map[string]Engine, len(cfg.Engines))
	for _, e := range cfg.Engines {
		if e.ID == "" {
			return nil, fmt.Errorf("tts 引擎缺少 id")
		}
		switch e.Type {
		case "exec":
			engines[e.ID] = &ExecEngine{IDValue: e.ID, Command: e.Command}
		case "http":
			engines[e.ID] = &HTTPEngine{IDValue: e.ID, BaseURL: strings.TrimRight(e.BaseURL, "/")}
		case "llama_tts":
			engines[e.ID] = &LlamaEngine{
				IDValue:    e.ID,
				BaseURL:    strings.TrimRight(e.BaseURL, "/"),
				SpeakerRef: e.SpeakerRef,
				Lang:       e.Lang,
				Label:      e.Label,
			}
		default:
			return nil, fmt.Errorf("tts 引擎 %q: 不认识的类型 %q", e.ID, e.Type)
		}
	}
	return engines, nil
}
