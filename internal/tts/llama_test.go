package tts

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLlamaEnginePostsSpeakerRef(t *testing.T) {
	ref := filepath.Join(t.TempDir(), "coco.wav")
	if err := os.WriteFile(ref, []byte("RIFF-fake-audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	var gotInput, gotLang, gotPredict string
	var gotRef []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tts" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		gotInput = r.FormValue("input")
		gotLang = r.FormValue("lang")
		gotPredict = r.FormValue("n_predict")
		f, _, err := r.FormFile("speaker_ref")
		if err == nil {
			gotRef, _ = io.ReadAll(f)
			f.Close()
		}
		w.Write([]byte(strings.Repeat("x", 2048)))
	}))
	defer srv.Close()

	eng := &LlamaEngine{IDValue: "coco", BaseURL: srv.URL, SpeakerRef: ref, Lang: "zh", Label: "coco 童声"}
	out := filepath.Join(t.TempDir(), "out.wav")
	res, err := eng.Synth(context.Background(), Request{Text: strings.Repeat("字", 300), OutPath: out})
	if err != nil {
		t.Fatalf("Synth: %v", err)
	}
	if res.Boundaries {
		t.Fatalf("克隆引擎不该声称有句边界")
	}
	if gotInput == "" || gotLang != "zh" {
		t.Fatalf("input/lang = %q/%q", gotInput, gotLang)
	}
	if string(gotRef) != "RIFF-fake-audio" {
		t.Fatalf("参考音频没带上: %q", gotRef)
	}
	if gotPredict == "" || gotPredict == "512" {
		t.Fatalf("300 字的块应给足 n_predict，实际 %q", gotPredict)
	}
	if st, _ := os.Stat(out); st == nil || st.Size() < 1024 {
		t.Fatalf("输出音频没写入")
	}
}
