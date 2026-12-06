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
	ID     string   `json:"id"`
	Label  string   `json:"label"`
	Voices []string `json:"voices"`
}

var (
	enginesOnce  sync.Once
	enginesCache []engineInfo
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
					info.Voices = append(info.Voices, v.ID)
				}
			}
			enginesCache = append(enginesCache, info)
		}
	})
	writeJSONReply(w, map[string]any{
		"engines": enginesCache,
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
