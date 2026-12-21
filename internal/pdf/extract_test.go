package pdf

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nzai/tingshu/internal/config"
)

func TestCleanPageJoinsChineseLines(t *testing.T) {
	raw := "这一行没写完，\n接着在下一行继续。\n\n另起一段。\n"
	got := CleanPageWithHeaders(raw, nil)
	want := "这一行没写完，接着在下一行继续。\n\n另起一段。"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCleanPageDropsPageNumbersAndHeaders(t *testing.T) {
	raw := "像冠军一样思考和交易\n正文第一句。\n— 65 —\n\n12\n下一段。\n"
	got := CleanPageWithHeaders(raw, []string{"像冠军一样思考和交易"})
	if strings.Contains(got, "— 65 —") || strings.Contains(got, "\n12\n") {
		t.Fatalf("页码没删干净: %q", got)
	}
	if strings.Contains(got, "像冠军一样思考和交易") {
		t.Fatalf("运行页眉没删: %q", got)
	}
	if !strings.Contains(got, "正文第一句。") {
		t.Fatalf("正文被误删: %q", got)
	}
}

func TestCleanPageKeepsEnglishWordsSeparated(t *testing.T) {
	raw := "price\nearnings ratio\nof 12\n"
	got := CleanPageWithHeaders(raw, nil)
	if !strings.Contains(got, "price earnings ratio of 12") {
		t.Fatalf("英文行合并要补空格: %q", got)
	}
}

func TestRunnerPageCount(t *testing.T) {
	r := NewRunner(config.Poppler{})
	n, err := r.PageCount(context.Background(), "testdata/mini.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("pages = %d, want 3", n)
	}
}

func TestRunnerText(t *testing.T) {
	r := NewRunner(config.Poppler{})
	got, err := r.Text(context.Background(), "testdata/mini.pdf", 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "PAGE TWO marker beta") {
		t.Fatalf("got %q", got)
	}
	if strings.Contains(got, "PAGE ONE") {
		t.Fatalf("页码范围没生效: %q", got)
	}
}

func TestRunnerExtractFiguresOnTextOnlyPDF(t *testing.T) {
	r := NewRunner(config.Poppler{})
	figs, err := r.ExtractFigures(context.Background(), "testdata/mini.pdf", 1, 3, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(figs) != 0 {
		t.Fatalf("纯文字 PDF 不该抽到图，得到 %+v", figs)
	}
}

func TestParagraphsCarryPageNumbers(t *testing.T) {
	r := NewRunner(config.Poppler{})
	paras, err := r.Paragraphs(context.Background(), "testdata/mini.pdf", 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(paras) < 2 {
		t.Fatalf("paras = %d", len(paras))
	}
	if paras[0].Page != 1 || paras[1].Page != 2 {
		t.Fatalf("页码不对: %+v", paras)
	}
	if !strings.Contains(paras[1].Text, "PAGE TWO") {
		t.Fatalf("第二页正文: %q", paras[1].Text)
	}
}

func TestExtractFiguresKeepsBothImagesOnSamePage(t *testing.T) {
	r := NewRunner(config.Poppler{})
	dir := t.TempDir()
	figs, err := r.ExtractFigures(context.Background(), "testdata/two-figs.pdf", 1, 1, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(figs) != 2 {
		t.Fatalf("同一页两张图都应抽出来，得到 %d 张: %+v", len(figs), figs)
	}
	if figs[0].File == figs[1].File {
		t.Fatalf("两张图指向同一个文件: %s", figs[0].File)
	}
	sums := map[string]string{}
	for _, f := range figs {
		raw, err := os.ReadFile(filepath.Join(dir, f.File))
		if err != nil {
			t.Fatal(err)
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(raw))
		if prev, ok := sums[sum]; ok {
			t.Fatalf("%s 与 %s 内容相同（第二张图被第一张覆盖）", f.File, prev)
		}
		sums[sum] = f.File
	}
}

func TestExtractFiguresMapsPageLocalOrder(t *testing.T) {
	// pdfimages -list 的序号是全书全局的（第 2 页是 1、2），
	// 但 -f/-l 单页抽取时文件编号从 000 重新开始。按全局号取文件会漏图。
	r := NewRunner(config.Poppler{})
	dir := t.TempDir()
	figs, err := r.ExtractFigures(context.Background(), "testdata/multi-figs.pdf", 2, 2, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(figs) != 2 {
		t.Fatalf("第 2 页有两张图，抽到 %d 张: %+v", len(figs), figs)
	}
	if figs[0].File == figs[1].File {
		t.Fatalf("两张图指向同一文件: %s", figs[0].File)
	}
}
