// Package library 把 <data_dir>/library/<作者>/<书名>/ 扫成一棵三级树。
//
// 目录就是数据库：书是否存在 = 目录是否存在；章是否存在 = chapters/NN 是否存在。
// 扫描不读音频，只读 JSON，几十本书应在毫秒级完成。
package library

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// BookTTS 记录这本书是用哪个引擎合成的。
type BookTTS struct {
	Engine string `json:"engine"`
	Voice  string `json:"voice"`
	Rate   string `json:"rate"`
}

// BookJSON 是 book.json 的内容。
type BookJSON struct {
	Author       string  `json:"author"`
	Title        string  `json:"title"`
	TotalSeconds float64 `json:"total_seconds"`
	TTS          BookTTS `json:"tts"`
}

// ChapterMeta 是 chapters/NN/meta.json 的内容。
type ChapterMeta struct {
	Num             int     `json:"num"`
	Title           string  `json:"title"`
	Pages           [2]int  `json:"pages"`
	DurationSeconds float64 `json:"duration_seconds"`
	Sync            string  `json:"sync"`
	CueSource       string  `json:"cue_source"`
	// 章节级的配音覆盖：留空则沿用这本书的默认配音
	Engine string `json:"engine,omitempty"`
	Voice  string `json:"voice,omitempty"`
	Rate   string `json:"rate,omitempty"`
}

// Chapter 是树里的一片叶子。
type Chapter struct {
	Num             int
	Title           string
	Dir             string
	Audio           string
	Cues            string
	Source          string
	Align           string
	DurationSeconds float64
	Sync            string
	CueSource       string
	Engine          string
	Voice           string
	Rate            string
}

// Book 是第二层。
type Book struct {
	ID           string
	Author       string
	Title        string
	Dir          string
	TotalSeconds float64
	TTS          BookTTS
	Chapters     []Chapter
	Broken       bool
	BrokenReason string
}

// Author 是第一层。
type Author struct {
	Name  string
	Books []Book
}

// Library 是扫盘结果。
type Library struct {
	Root    string
	Authors []Author
}

// Scan 读 root 下的两层目录。
func Scan(root string) (*Library, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("扫 library %s: %w", root, err)
	}
	lib := &Library{Root: root}
	for _, ae := range entries {
		if !ae.IsDir() || skipName(ae.Name()) {
			continue
		}
		author := Author{Name: ae.Name()}
		books, err := scanAuthor(root, author.Name)
		if err != nil {
			return nil, err
		}
		author.Books = books
		if len(books) > 0 {
			lib.Authors = append(lib.Authors, author)
		}
	}
	sort.Slice(lib.Authors, func(i, j int) bool { return lib.Authors[i].Name < lib.Authors[j].Name })
	return lib, nil
}

func scanAuthor(root, authorName string) ([]Book, error) {
	dir := filepath.Join(root, authorName)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("扫作者目录 %s: %w", dir, err)
	}
	var books []Book
	for _, be := range entries {
		if !be.IsDir() || skipName(be.Name()) {
			continue
		}
		books = append(books, scanBook(root, authorName, be.Name()))
	}
	sort.Slice(books, func(i, j int) bool { return books[i].Title < books[j].Title })
	return books, nil
}

func scanBook(root, authorName, bookDirName string) Book {
	dir := filepath.Join(root, authorName, bookDirName)
	b := Book{
		ID:     authorName + "/" + bookDirName,
		Author: authorName,
		Title:  bookDirName,
		Dir:    dir,
	}
	raw, err := os.ReadFile(filepath.Join(dir, "book.json"))
	if err != nil {
		b.Broken, b.BrokenReason = true, fmt.Sprintf("读不到 book.json: %v", err)
	} else {
		var meta BookJSON
		if err := json.Unmarshal(raw, &meta); err != nil {
			b.Broken, b.BrokenReason = true, fmt.Sprintf("book.json 解析失败: %v", err)
		} else {
			if meta.Author != "" {
				b.Author = meta.Author
			}
			if meta.Title != "" {
				b.Title = meta.Title
			}
			b.TotalSeconds = meta.TotalSeconds
			b.TTS = meta.TTS
		}
	}
	b.Chapters = scanChapters(dir)
	return b
}

func scanChapters(bookDir string) []Chapter {
	dir := filepath.Join(bookDir, "chapters")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var chapters []Chapter
	for _, ce := range entries {
		if !ce.IsDir() || skipName(ce.Name()) {
			continue
		}
		chDir := filepath.Join(dir, ce.Name())
		ch := Chapter{Dir: chDir}
		raw, err := os.ReadFile(filepath.Join(chDir, "meta.json"))
		if err != nil {
			continue
		}
		var m ChapterMeta
		if err := json.Unmarshal(raw, &m); err != nil {
			continue
		}
		ch.Num = m.Num
		ch.Title = m.Title
		ch.DurationSeconds = m.DurationSeconds
		ch.Sync = m.Sync
		ch.CueSource = m.CueSource
		ch.Engine, ch.Voice, ch.Rate = m.Engine, m.Voice, m.Rate
		ch.Audio = filepath.Join(chDir, "audio.mp3")
		ch.Cues = filepath.Join(chDir, "cues.json")
		ch.Source = filepath.Join(chDir, "source.json")
		ch.Align = filepath.Join(chDir, "align.json")
		chapters = append(chapters, ch)
	}
	sort.Slice(chapters, func(i, j int) bool { return chapters[i].Num < chapters[j].Num })
	return chapters
}

func skipName(name string) bool {
	return len(name) > 0 && (name[0] == '.' || name == "chapters")
}

// ChapterDirName 返回章目录名（两位数字）。
func ChapterDirName(n int) string {
	return fmt.Sprintf("%02d", n)
}
