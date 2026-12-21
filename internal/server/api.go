package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/publish"
	"github.com/nzai/tingshu/internal/store"
	"github.com/nzai/tingshu/internal/util"
)

type libraryReply struct {
	Authors []authorReply `json:"authors"`
}

type authorReply struct {
	Name  string      `json:"name"`
	Books []bookReply `json:"books"`
}

type bookReply struct {
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Author   string          `json:"author"`
	Broken   bool            `json:"broken,omitempty"`
	TTS      library.BookTTS `json:"tts"`
	Chapters []chapterBrief  `json:"chapters"`
}

type chapterBrief struct {
	Num     int     `json:"num"`
	Title   string  `json:"title"`
	Seconds float64 `json:"seconds"`
	Sync    string  `json:"sync"`
	Ready   bool    `json:"ready"`
	State   string  `json:"state"`
	// 章节级的配音覆盖（留空表示沿用书的默认）
	Engine string `json:"engine,omitempty"`
	Voice  string `json:"voice,omitempty"`
	Rate   string `json:"rate,omitempty"`
}

func (s *Server) libraryRoot() string { return filepath.Join(s.cfg.DataDir, "library") }

// resolveBook 把 URL 里的 book 参数变成书目录（复用 library 的校验）。
func (s *Server) resolveBook(id string) (string, bool) {
	return library.ResolveBook(s.cfg.DataDir, id)
}

func (s *Server) handleLibrary(w http.ResponseWriter, _ *http.Request) {
	if err := s.expireUploads(); err != nil {
		s.logf("expireUploads: %v\n", err)
	}
	lib, err := library.Scan(s.libraryRoot())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if lib == nil {
		lib = &library.Library{}
	}
	// 顶部的 expireUploads 已完成超时清理；循环内只按当前磁盘状态判断，
	// 不再对每章重复扫描 uploads 目录。
	effective := func(author, title string, num int) string {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.effectiveStateLocked(author, title, num)
	}
	readState := func(author, title string, num int) (chapterState, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.readStateLocked(author, title, num)
	}

	type authorAccum struct {
		name  string
		books map[string]*bookReply
	}
	authors := map[string]*authorAccum{}
	seen := map[string]bool{}
	authorAccumFor := func(name string) *authorAccum {
		acc := authors[name]
		if acc == nil {
			acc = &authorAccum{name: name, books: map[string]*bookReply{}}
			authors[name] = acc
		}
		return acc
	}
	stateKey := func(author, title string, num int) string {
		return author + "/" + title + "/" + strconv.Itoa(num)
	}

	for _, a := range lib.Authors {
		acc := authorAccumFor(a.Name)
		for _, b := range a.Books {
			dirAuthor, dirTitle, splitOK := splitBookID(b.ID)
			br := &bookReply{ID: b.ID, Title: b.Title, Author: b.Author, Broken: b.Broken, TTS: b.TTS}
			for _, ch := range b.Chapters {
				// 状态按章节目录名索引（meta.Num 是上传内容，不可信）。
				num := ch.Num
				if dirNum, err := strconv.Atoi(filepath.Base(ch.Dir)); err == nil && dirNum > 0 {
					num = dirNum
				}
				state := publish.StateReady
				if splitOK {
					state = effective(dirAuthor, dirTitle, num)
				}
				switch state {
				case publish.StateUploading:
					br.Chapters = append(br.Chapters, chapterBrief{
						Num: num, Title: ch.Title, Seconds: ch.DurationSeconds,
						Sync: ch.Sync, State: publish.StateUploading, Ready: false,
						Engine: ch.Engine, Voice: ch.Voice, Rate: ch.Rate,
					})
				case publish.StateReady:
					br.Chapters = append(br.Chapters, chapterBrief{
						Num: num, Title: ch.Title, Seconds: ch.DurationSeconds,
						Sync: ch.Sync, State: publish.StateReady, Ready: util.FileExists(ch.Audio),
						Engine: ch.Engine, Voice: ch.Voice, Rate: ch.Rate,
					})
				default:
					// absent / off_shelf：不在播放页书库列出
					continue
				}
				if splitOK {
					seen[stateKey(dirAuthor, dirTitle, num)] = true
				}
			}
			bookKey := dirTitle
			if !splitOK {
				bookKey = b.ID
			}
			acc.books[bookKey] = br
		}
	}

	// 补入仅存在于状态记录里的 uploading 章（章节目录尚不存在，或所属书/作者不在扫描结果里）。
	stateRoot := filepath.Join(s.cfg.DataDir, "state")
	authorDirs, err := os.ReadDir(stateRoot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.logf("读状态目录 %s: %v\n", stateRoot, err)
	}
	for _, ae := range authorDirs {
		if !ae.IsDir() || !validSegment(ae.Name()) {
			continue
		}
		authorName := ae.Name()
		bookDirs, err := os.ReadDir(filepath.Join(stateRoot, authorName))
		if err != nil {
			continue
		}
		for _, be := range bookDirs {
			if !be.IsDir() || !validSegment(be.Name()) {
				continue
			}
			titleName := be.Name()
			entries, err := os.ReadDir(filepath.Join(stateRoot, authorName, titleName))
			if err != nil {
				continue
			}
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
					continue
				}
				num, err := chapterNumFromStateFile(e.Name())
				if err != nil || e.Name() != fmt.Sprintf("%02d.json", num) {
					continue
				}
				key := stateKey(authorName, titleName, num)
				if seen[key] {
					continue
				}
				if effective(authorName, titleName, num) != publish.StateUploading {
					continue
				}
				title := fmt.Sprintf("第 %d 章", num)
				if st, ok := readState(authorName, titleName, num); ok && validSegment(st.UploadID) {
					var meta library.ChapterMeta
					if store.Load(filepath.Join(s.stagingDir(st.UploadID), "meta.json"), &meta) && meta.Title != "" {
						title = meta.Title
					}
				}
				acc := authorAccumFor(authorName)
				br := acc.books[titleName]
				if br == nil {
					br = &bookReply{ID: authorName + "/" + titleName, Title: titleName, Author: authorName}
					acc.books[titleName] = br
				}
				br.Chapters = append(br.Chapters, chapterBrief{
					Num: num, Title: title, State: publish.StateUploading,
				})
				seen[key] = true
			}
		}
	}

	reply := libraryReply{Authors: []authorReply{}}
	names := make([]string, 0, len(authors))
	for name := range authors {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		acc := authors[name]
		ar := authorReply{Name: acc.name}
		books := make([]bookReply, 0, len(acc.books))
		for _, br := range acc.books {
			if len(br.Chapters) == 0 {
				continue
			}
			sort.Slice(br.Chapters, func(i, j int) bool { return br.Chapters[i].Num < br.Chapters[j].Num })
			books = append(books, *br)
		}
		sort.Slice(books, func(i, j int) bool {
			if books[i].Title != books[j].Title {
				return books[i].Title < books[j].Title
			}
			return books[i].ID < books[j].ID
		})
		if len(books) == 0 {
			continue
		}
		ar.Books = books
		reply.Authors = append(reply.Authors, ar)
	}
	writeJSONReply(w, reply)
}

// chapterForPlay 解析播放请求并校验章节状态，返回章节目录。
// 非法书标识/章号 422；uploading/off_shelf 409；书或章不存在 404。
func (s *Server) chapterForPlay(w http.ResponseWriter, r *http.Request) (string, bool) {
	book := r.URL.Query().Get("book")
	author, title, ok := splitBookID(book)
	if !ok {
		writeErr(w, http.StatusUnprocessableEntity, "invalid_path")
		return "", false
	}
	n, err := strconv.Atoi(r.URL.Query().Get("n"))
	if err != nil || n <= 0 {
		writeErr(w, http.StatusUnprocessableEntity, "invalid_path")
		return "", false
	}
	switch s.effectiveState(author, title, n) {
	case publish.StateUploading:
		writeErr(w, http.StatusConflict, publish.CodeChapterUploading)
		return "", false
	case publish.StateOffShelf:
		writeErr(w, http.StatusConflict, publish.CodeChapterOffShelf)
		return "", false
	case publish.StateReady:
	default:
		// absent（含 tombstone）或未知状态：不提供旧版本内容
		writeErr(w, http.StatusNotFound, "没有这一章")
		return "", false
	}
	bookDir, ok := s.resolveBook(book)
	if !ok {
		writeErr(w, http.StatusNotFound, "没有这一章")
		return "", false
	}
	dir := filepath.Join(bookDir, "chapters", library.ChapterDirName(n))
	if _, err := os.Stat(dir); err != nil {
		writeErr(w, http.StatusNotFound, "没有这一章")
		return "", false
	}
	return dir, true
}

func (s *Server) handleChapter(w http.ResponseWriter, r *http.Request) {
	dir, ok := s.chapterForPlay(w, r)
	if !ok {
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
	dir, ok := s.chapterForPlay(w, r)
	if !ok {
		return
	}
	path := filepath.Join(dir, "audio.mp3")
	if !util.FileNonEmpty(path) {
		// 这一章还没生成
		writeErr(w, http.StatusAccepted, "这一章还没生成")
		return
	}
	// ServeFile 自带 Range 支持，拖动进度条靠它
	http.ServeFile(w, r, path)
}

func (s *Server) handleFigure(w http.ResponseWriter, r *http.Request) {
	dir, ok := s.chapterForPlay(w, r)
	if !ok {
		return
	}
	name := filepath.Base(r.URL.Query().Get("f"))
	if name == "." || name == string(os.PathSeparator) || name == "" {
		writeErr(w, http.StatusBadRequest, "图名不对")
		return
	}
	path := filepath.Join(dir, name)
	if !util.FileExists(path) {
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
