package server

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/nzai/tingshu/internal/tts"
	"github.com/nzai/tingshu/internal/util"
)

// engineInfo 是给前端"选配音角色"用的精简结构。
type engineInfo struct {
	ID     string      `json:"id"`
	Label  string      `json:"label"`
	Voices []voiceInfo `json:"voices"`
}

type voiceInfo struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// flatVoice 是把"引擎 + 音色"摊平成的一个可选配音角色。
// 克隆引擎一个引擎就是一个角色，所以直接用引擎的 label 当名字。
type flatVoice struct {
	Engine string `json:"engine"`
	Voice  string `json:"voice"`
	Label  string `json:"label"`
	Lang   string `json:"lang,omitempty"`
}

var (
	enginesOnce  sync.Once
	enginesCache []engineInfo
	voicesCache  []flatVoice
)

// handleEngines 列出可用引擎与音色。列举音色要起子进程（edge 要跑 python），
// 所以结果在进程内缓存，只算一次。
func (s *Server) handleEngines(w http.ResponseWriter, r *http.Request) {
	enginesOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		ids := make([]string, 0, len(s.deps.Engines))
		for id := range s.deps.Engines {
			ids = append(ids, id)
		}
		sortStrings(ids)
		for _, id := range ids {
			eng := s.deps.Engines[id]
			info := engineInfo{ID: id, Label: id}
			if lp, ok := eng.(*tts.LlamaEngine); ok {
				info.Label = util.FirstNonEmpty(lp.Label, "克隆音色")
			}
			if vs, _, err := eng.Voices(ctx); err == nil {
				for _, v := range vs {
					label := util.FirstNonEmpty(v.Label, v.ID)
					// 克隆引擎的 voice id 固定是 clone，名字用引擎的 label 更有意义
					if _, isClone := eng.(*tts.LlamaEngine); isClone {
						label = info.Label
					}
					info.Voices = append(info.Voices, voiceInfo{ID: v.ID, Label: label})
					voicesCache = append(voicesCache, flatVoice{
						Engine: id, Voice: v.ID, Label: label, Lang: v.Lang,
					})
				}
			}
			enginesCache = append(enginesCache, info)
		}
	})
	writeJSONReply(w, map[string]any{
		"engines": enginesCache,
		"voices":  voicesCache,
		"default": map[string]string{
			"engine": s.cfg.TTS.DefaultEngine,
			"voice":  s.cfg.TTS.DefaultVoice,
			"rate":   s.cfg.TTS.DefaultRate,
		},
	})
}

func sortStrings(a []string) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}
