package pipeline

import "testing"

func TestParseTOCWithoutChapterKeyword(t *testing.T) {
	page := `      Contents

About the Author                                                            xxi

PREAMBLE                                                                         1

1   Financial Machine Learning as a Distinct Subject                             3
    1.1   Motivation, 3
    1.2   The Main Reason Financial Machine Learning Projects Usually Fail, 4

PART 1     DATA ANALYSIS                                                        21

2   Financial Data Structures                                                   23
    2.1   Motivation, 23

3   Labeling                                                                    43
    3.1 Motivation, 43`

	entries, ok := ParseTOC([]string{"cover", "cover", page})
	if !ok {
		t.Fatalf("应该能认出这种目录")
	}
	if len(entries) != 3 {
		t.Fatalf("想要 3 章，得到 %d: %+v", len(entries), entries)
	}
	if entries[0].TitleEN != "Financial Machine Learning as a Distinct Subject" {
		t.Fatalf("第 1 章标题错: %q", entries[0].TitleEN)
	}
	if entries[1].PrintedPage != 23 {
		t.Fatalf("第 2 章页码错: %d", entries[1].PrintedPage)
	}
}
