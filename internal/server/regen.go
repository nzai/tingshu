package server

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/store"
	"github.com/nzai/tingshu/internal/util"
)

// handleRegen 用指定配音重新生成某一章：改章节的配音覆盖，再从 tts 步骤重跑。
// 配音没变、但用户就是想重生时，from=tts 也会强制重合成。
func (s *Server) handleRegen(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Book   string `json:"book"`
		N      int    `json:"n"`
		Engine string `json:"engine"`
		Voice  string `json:"voice"`
		Rate   string `json:"rate"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	book := util.FirstNonEmpty(body.Book, r.FormValue("book"))
	dir, ok := s.resolveBook(book)
	if !ok {
		writeErr(w, http.StatusNotFound, "没有这本书")
		return
	}
	nStr := util.FirstNonEmpty(strconv.Itoa(body.N), r.FormValue("n"))
	n, err := strconv.Atoi(nStr)
	if err != nil || n <= 0 {
		writeErr(w, http.StatusBadRequest, "章号不对")
		return
	}
	engine := util.FirstNonEmpty(body.Engine, r.FormValue("engine"))
	if engine != "" {
		if _, ok := s.deps.Engines[engine]; !ok {
			writeErr(w, http.StatusBadRequest, "没有这个配音引擎："+engine)
			return
		}
	}
	metaPath := filepath.Join(dir, "chapters", library.ChapterDirName(n), "meta.json")
	var meta library.ChapterMeta
	if !store.Load(metaPath, &meta) {
		writeErr(w, http.StatusNotFound, "没有这一章")
		return
	}
	// 只记录本次选择：留空表示沿用这本书的默认配音
	meta.Engine = engine
	meta.Voice = strings.TrimSpace(util.FirstNonEmpty(body.Voice, r.FormValue("voice")))
	meta.Rate = strings.TrimSpace(util.FirstNonEmpty(body.Rate, r.FormValue("rate")))
	if err := store.Save(metaPath, meta); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if existing := s.jobs.UnfinishedFor(book, n); existing != nil {
		// 这一章已经在排队或正在生成：不重复建任务；若是排队中的，升级为强制重合成
		s.jobs.ForceTTSStep(existing.ID)
		writeJSONReply(w, existing)
		return
	}
	job := s.jobs.Start(book, n, "tts")
	writeJSONReply(w, job)
}
