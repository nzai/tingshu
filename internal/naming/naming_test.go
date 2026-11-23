package naming

import (
	"os"
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	cases := map[string]string{
		"Think: Trade?":          "Think： Trade？",
		"a/b\\c":                 "a／b＼c",
		"  spaced  ":             "spaced",
		"ends.with.dot.":         "ends.with.dot",
		"CON":                    "_CON",
		"":                       "未命名-",
		"行\n换行":                 "行换行",
		strings.Repeat("啊", 40): strings.Repeat("啊", 25) + "…",
	}
	for in, want := range cases {
		got := Clean(in)
		if strings.HasPrefix(want, "未命名-") {
			if !strings.HasPrefix(got, want) {
				t.Errorf("%q -> %q, want prefix %q", in, got, want)
			}
			continue
		}
		if got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestCleanKeepsChineseAndSpaces(t *testing.T) {
	if got := Clean("Mark Minervini"); got != "Mark Minervini" {
		t.Errorf("got %q", got)
	}
	if got := Clean("像冠军一样思考和交易"); got != "像冠军一样思考和交易" {
		t.Errorf("got %q", got)
	}
}

func TestCleanNormalizesNFC(t *testing.T) {
	// "é" 的分解形式（e + U+0301）应归一成合成形式
	decomposed := "Cafe\u0301"
	if got := Clean(decomposed); got != "Café" {
		t.Errorf("got %q, want Café", got)
	}
}

func TestBookDir(t *testing.T) {
	got := BookDir("Mark Minervini", "Think: Trade?")
	want := "Mark Minervini" + string(os.PathSeparator) + "Think： Trade？"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
