package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nzai/tingshu/internal/library"
)

type libraryReply struct {
	Authors []authorReply `json:"authors"`
}

type authorReply struct {
	Name  string      `json:"name"`
	Books []bookReply `json:"books"`
}

type bookReply struct {
	ID       string         `json:"id"`
	Title    string         `json:"title"`
	Author   string         `json:"author"`
	Broken   bool           `json:"broken,omitempty"`
	Chapters []chapterBrief `json:"chapters"`
}

type chapterBrief struct {
	Num     int     `json:"num"`
	Title   string  `json:"title"`
	Seconds float64 `json:"seconds"`
	Sync    string  `json:"sync"`
	Ready   bool    `json:"ready"`
}

func (s *Server) libraryRoot() string { return filepath.Join(s.cfg.DataDir, "library") }

// resolveBook 把 URL 里的 book 参数变成书目录，拒绝任何越界路径。
func (s *Server) resolveBook(id string) (string, bool) {
	root := s.libraryRoot()
	full := filepath.Clean(filepath.Join(root, filepath.FromSlash(id)))
	if !strings.HasPrefix(full, root+string(os.PathSeparator)) {
		return "", false
	}
	if _, err := os.Stat(filepath.Join(full, "book.json")); err != nil {
		return "", false
	}
	return full, true
}

func (s *Server) handleLibrary(w http.ResponseWriter, _ *http.Request) {
	lib, err := library.Scan(s.libraryRoot())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	reply := libraryReply{}
	for _, a := range lib.Authors {
		ar := authorReply{Name: a.Name}
		for _, b := range a.Books {
			br := bookReply{ID: b.ID, Title: b.Title, Author: b.Author, Broken: b.Broken}
			for _, ch := range b.Chapters {
				br.Chapters = append(br.Chapters, chapterBrief{
					Num: ch.Num, Title: ch.Title, Seconds: ch.DurationSeconds,
					Sync: ch.Sync, Ready: fileExists(ch.Audio),
				})
			}
			ar.Books = append(ar.Books, br)
		}
		reply.Authors = append(reply.Authors, ar)
	}
	writeJSONReply(w, reply)
}

func (s *Server) chapterDir(r *http.Request) (string, bool) {
	bookDir, ok := s.resolveBook(r.URL.Query().Get("book"))
	if !ok {
		return "", false
	}
	n, err := strconv.Atoi(r.URL.Query().Get("n"))
	if err != nil || n <= 0 {
		return "", false
	}
	dir := filepath.Join(bookDir, "chapters", library.ChapterDirName(n))
	if _, err := os.Stat(dir); err != nil {
		return "", false
	}
	return dir, true
}

func (s *Server) handleChapter(w http.ResponseWriter, r *http.Request) {
	dir, ok := s.chapterDir(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "没有这一章")
		return
	}
	reply := map[string]any{}
	for key, file := range map[string]string{
		"meta": "meta.json", "cues": "cues.json",
		"source": "source.json", "align": "align.json",
	} {
		raw, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			continue
		}
		var v any
		if json.Unmarshal(raw, &v) == nil {
			reply[key] = v
		}
	}
	writeJSONReply(w, reply)
}

func (s *Server) handleAudio(w http.ResponseWriter, r *http.Request) {
	dir, ok := s.chapterDir(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "没有这一章")
		return
	}
	path := filepath.Join(dir, "audio.mp3")
	if !fileExists(path) {
		// 懒生成：这一章还没生成
		writeErr(w, http.StatusAccepted, "这一章还没生成")
		return
	}
	// ServeFile 自带 Range 支持，拖动进度条靠它
	http.ServeFile(w, r, path)
}

func (s *Server) handleFigure(w http.ResponseWriter, r *http.Request) {
	dir, ok := s.chapterDir(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "没有这一章")
		return
	}
	name := filepath.Base(r.URL.Query().Get("f"))
	if name == "." || name == string(os.PathSeparator) || name == "" {
		writeErr(w, http.StatusBadRequest, "图名不对")
		return
	}
	path := filepath.Join(dir, name)
	if !fileExists(path) {
		writeErr(w, http.StatusNotFound, "没有这张图")
		return
	}
	http.ServeFile(w, r, path)
}

func writeJSONReply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Size() > 0
}
