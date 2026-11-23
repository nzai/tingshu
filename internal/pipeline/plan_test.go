package pipeline

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func loadTOC(t *testing.T) []string {
	raw, err := os.ReadFile("testdata/wizard_toc.txt")
	if err != nil {
		t.Fatal(err)
	}
	pages := strings.Split(string(raw), "\f")
	return pages
}

func TestParseTOCFindsThirteenChapters(t *testing.T) {
	entries, ok := ParseTOC(loadTOC(t))
	if !ok {
		t.Fatal("没认出目录")
	}
	if len(entries) != 13 {
		t.Fatalf("chapters = %d, want 13", len(entries))
	}
	first := entries[0]
	if first.Num != 1 || first.PrintedPage != 1 {
		t.Fatalf("第一章 = %+v", first)
	}
	if !strings.Contains(strings.ToLower(first.TitleEN), "introduction") {
		t.Fatalf("第一章标题 = %q", first.TitleEN)
	}
	last := entries[12]
	if last.Num != 13 || last.PrintedPage != 291 {
		t.Fatalf("第十三章 = %+v", last)
	}
}

func TestParseTOCToleratesWrappedTitles(t *testing.T) {
	entries, ok := ParseTOC(loadTOC(t))
	if !ok {
		t.Fatal("没认出目录")
	}
	// CHAPTER 10 的标题在目录里折成两行
	if !strings.Contains(entries[9].TitleEN, "Million Dollars") {
		t.Fatalf("第 10 章标题 = %q", entries[9].TitleEN)
	}
}

// 造一个合成书：目录在第 8-9 页，运行页眉带印刷页码，末尾有致谢页。
func syntheticBook(t *testing.T) []string {
	pages := make([]string, 340)
	for i := range pages {
		pages[i] = ""
	}
	toc := loadTOC(t)
	pages[7] = toc[0]
	pages[8] = toc[1]
	for i := 15; i <= 329; i++ {
		pages[i] = "正文"
	}
	// 印刷页码 23 出现在 PDF 第 38 页：偏移 = 38 - 23 = 15
	pages[37] = "CHAPTER 2   W H AT Y O U N E E D T O K N O W F I R S T   23\n正文"
	pages[79] = "CHAPTER 5    TRADING WITH THE TREND    65\n正文"
	pages[285] = "CHAPTER 12   R I S K M A N A G E M E N T PA R T 1   271\n正文"
	pages[331] = "Acknowledgments\nSpecial thanks"
	pages[330] = "This page intentionally left blank"
	return pages
}

func TestDetectChaptersUsesPrintedPageOffset(t *testing.T) {
	chapters, ok := DetectChapters(syntheticBook(t))
	if !ok {
		t.Fatal("没认出章节")
	}
	if len(chapters) != 13 {
		t.Fatalf("chapters = %d", len(chapters))
	}
	if chapters[0].StartPage != 16 {
		t.Fatalf("第 1 章起始页 = %d, want 16", chapters[0].StartPage)
	}
	if chapters[1].StartPage != 26 {
		t.Fatalf("第 2 章起始页 = %d, want 26", chapters[1].StartPage)
	}
	if chapters[12].EndPage != 330 {
		t.Fatalf("第 13 章结束页 = %d, want 330", chapters[12].EndPage)
	}
	for i := 1; i < len(chapters); i++ {
		if chapters[i].StartPage != chapters[i-1].EndPage+1 {
			t.Fatalf("第 %d 章和上一章之间有空洞: %+v", i+1, chapters[i-1])
		}
	}
}

func TestDetectChaptersRefusesWithoutTOC(t *testing.T) {
	pages := make([]string, 50)
	for i := range pages {
		pages[i] = "随便一页正文"
	}
	if _, ok := DetectChapters(pages); ok {
		t.Fatal("没有目录时应返回 false，而不是猜")
	}
}

func TestDetectChaptersFallsBackToHeadings(t *testing.T) {
	pages := make([]string, 200)
	for i := range pages {
		pages[i] = "正文"
	}
	// 一本没有干净目录的书：只有章首页顶部的 SECTION n
	for num, page := range map[int]int{1: 10, 2: 30, 3: 55} {
		pages[page-1] = fmt.Sprintf("SECTION %d\n正文", num)
	}
	chapters, ok := DetectChapters(pages)
	if !ok {
		t.Fatal("没有目录但有章首页时也应该能切章")
	}
	if len(chapters) != 3 {
		t.Fatalf("chapters = %d", len(chapters))
	}
	if chapters[0].StartPage != 10 || chapters[1].StartPage != 30 || chapters[2].StartPage != 55 {
		t.Fatalf("区间不对: %+v", chapters)
	}
	if chapters[2].EndPage != 200 {
		t.Fatalf("最后一章应到书末: %d", chapters[2].EndPage)
	}
}
