package library

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()

	write(t, filepath.Join(root, "Mark Minervini", "Wizard", "book.json"),
		`{"author":"Mark Minervini","title":"Wizard","total_seconds":3600,"tts":{"engine":"edge","voice":"v1","rate":"+8%"}}`)
	write(t, filepath.Join(root, "Mark Minervini", "Wizard", "chapters", "02", "meta.json"),
		`{"num":2,"title":"第二章","duration_seconds":120.5,"sync":"ok","cue_source":"boundary"}`)
	write(t, filepath.Join(root, "Mark Minervini", "Wizard", "chapters", "01", "meta.json"),
		`{"num":1,"title":"第一章","duration_seconds":100,"sync":"partial","cue_source":"boundary"}`)

	write(t, filepath.Join(root, "Mark Minervini", "Champion", "book.json"),
		`{"author":"Mark Minervini","title":"Champion","total_seconds":10}`)

	write(t, filepath.Join(root, "另一位作者", "坏书", "book.json"), `{`)

	return root
}

func TestScanFindsTree(t *testing.T) {
	lib, err := Scan(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(lib.Authors) != 2 {
		t.Fatalf("authors = %d, want 2", len(lib.Authors))
	}
	var wizard *Book
	for i := range lib.Authors {
		for j := range lib.Authors[i].Books {
			if lib.Authors[i].Books[j].Title == "Wizard" {
				wizard = &lib.Authors[i].Books[j]
			}
		}
	}
	if wizard == nil {
		t.Fatal("wizard 没扫到")
	}
	if wizard.ID != "Mark Minervini/Wizard" {
		t.Fatalf("id = %q", wizard.ID)
	}
	if len(wizard.Chapters) != 2 {
		t.Fatalf("chapters = %d", len(wizard.Chapters))
	}
	if wizard.Chapters[0].Num != 1 || wizard.Chapters[1].Num != 2 {
		t.Fatalf("章节没按 num 排序: %+v", wizard.Chapters)
	}
	if wizard.Chapters[0].Title != "第一章" {
		t.Fatalf("title = %q", wizard.Chapters[0].Title)
	}
}

func TestScanMarksBrokenBookWithoutFailing(t *testing.T) {
	lib, err := Scan(fixture(t))
	if err != nil {
		t.Fatalf("坏书不该让扫描失败: %v", err)
	}
	var broken *Book
	for i := range lib.Authors {
		for j := range lib.Authors[i].Books {
			if lib.Authors[i].Books[j].Broken {
				broken = &lib.Authors[i].Books[j]
			}
		}
	}
	if broken == nil {
		t.Fatal("没有标记坏书")
	}
	if broken.Title != "坏书" {
		t.Fatalf("坏书书名应回退到目录名，得到 %q", broken.Title)
	}
}

func TestChapterAudioPath(t *testing.T) {
	lib, err := Scan(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	for i := range lib.Authors {
		for j := range lib.Authors[i].Books {
			b := &lib.Authors[i].Books[j]
			for _, ch := range b.Chapters {
				want := filepath.Join(lib.Root, filepath.FromSlash(b.ID), "chapters",
					zeroPad(ch.Num), "audio.mp3")
				if ch.Audio != want {
					t.Fatalf("audio = %q, want %q", ch.Audio, want)
				}
			}
		}
	}
}

func zeroPad(n int) string {
	if n < 10 {
		return "0" + string(rune('0'+n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

func TestImportAndResolve(t *testing.T) {
	dataDir := t.TempDir()
	pdf := filepath.Join(t.TempDir(), "b.pdf")
	os.WriteFile(pdf, []byte("%PDF-fake"), 0o644)

	book, err := Import(dataDir, ImportRequest{PDFPath: pdf, Author: "Mark", Title: "Wizard",
		TTS: BookTTS{Engine: "edge", Voice: "v1", Rate: "+8%"}})
	if err != nil {
		t.Fatal(err)
	}
	if book.ID != "Mark/Wizard" {
		t.Fatalf("id = %q", book.ID)
	}
	if _, err := os.Stat(filepath.Join(book.Dir, "source.pdf")); err != nil {
		t.Fatal("PDF 没拷进来")
	}
	if _, err := Import(dataDir, ImportRequest{PDFPath: pdf, Author: "Mark", Title: "Wizard"}); !errors.Is(err, ErrBookExists) {
		t.Fatalf("重复导入应返回 ErrBookExists，得到 %v", err)
	}
	if _, ok := ResolveBook(dataDir, "Mark/Wizard"); !ok {
		t.Fatal("解析不到刚导入的书")
	}
	if _, ok := ResolveBook(dataDir, "../../etc"); ok {
		t.Fatal("越界路径必须被挡住")
	}
}
