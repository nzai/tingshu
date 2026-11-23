package tts

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHTTPEngineVoicesAndSynth(t *testing.T) {
	audio := make([]byte, 4096)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/voices":
			w.Write([]byte(`{"boundaries":false,"voices":[{"id":"a","label":"甲","lang":"zh-CN"}]}`))
		case "/synthesize":
			w.Write([]byte(`{"audio_b64":"` + base64.StdEncoding.EncodeToString(audio) +
				`","events":[{"offset_ms":0,"duration_ms":1000,"text":"hi"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	e := &HTTPEngine{IDValue: "remote", BaseURL: srv.URL, Client: srv.Client()}

	voices, caps, err := e.Voices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(voices) != 1 || voices[0].ID != "a" {
		t.Fatalf("voices = %+v", voices)
	}
	if caps.Boundaries {
		t.Fatal("caps.Boundaries 应为 false")
	}

	out := filepath.Join(t.TempDir(), "o.mp3")
	res, err := e.Synth(context.Background(), Request{Text: "x", Voice: "a", OutPath: out})
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(out); err != nil || fi.Size() != 4096 {
		t.Fatalf("落盘大小不对: %v %v", fi, err)
	}
	if !res.Boundaries || len(res.Events) != 1 {
		t.Fatalf("result = %+v", res)
	}
}

func TestHTTPEngineRejectsServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	e := &HTTPEngine{IDValue: "remote", BaseURL: srv.URL, Client: srv.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := e.Synth(ctx, Request{Text: "x", OutPath: filepath.Join(t.TempDir(), "o.mp3")}); err == nil {
		t.Fatal("500 时应报错")
	}
}
