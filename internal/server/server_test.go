package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nzai/tingshu/internal/config"
	"github.com/nzai/tingshu/internal/pipeline"
)

func testServer(t *testing.T) (*Server, *Authenticator, string) {
	t.Helper()
	dataDir := t.TempDir()
	bookDir := filepath.Join(dataDir, "library", "作者", "书")
	chDir := filepath.Join(bookDir, "chapters", "01")
	for _, d := range []string{chDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(bookDir, "book.json"), []byte(`{"author":"作者","title":"书"}`), 0o644)
	os.WriteFile(filepath.Join(chDir, "meta.json"), []byte(`{"num":1,"title":"第一章","duration_seconds":12}`), 0o644)
	os.WriteFile(filepath.Join(chDir, "cues.json"), []byte(`[{"s":0,"e":1,"t":"第一句。"}]`), 0o644)
	os.WriteFile(filepath.Join(chDir, "source.json"), []byte(`[{"page":1,"text":"正文","figs":[]}]`), 0o644)
	os.WriteFile(filepath.Join(chDir, "align.json"), []byte(`[{"cue_start":0,"cue_end":0,"para":0}]`), 0o644)

	cfg := &config.Config{DataDir: dataDir}
	auth, err := NewAuthenticator("secret-token", dataDir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	webFS := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html>ok</html>")}}
	return New(cfg, auth, webFS, pipeline.Deps{}), auth, bookDir
}

func TestTokenExchangeSetsCookie(t *testing.T) {
	s, _, _ := testServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/?token=secret-token", nil)
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	if len(rec.Result().Cookies()) == 0 {
		t.Fatal("没有下发 cookie")
	}
}

func TestBadTokenRejected(t *testing.T) {
	s, _, _ := testServer(t)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?token=wrong", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestCookieGrantsAccess(t *testing.T) {
	s, auth, _ := testServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/library", nil)
	req.AddCookie(&http.Cookie{Name: cookieName, Value: auth.Issue(time.Now())})
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var reply libraryReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Authors) != 1 || len(reply.Authors[0].Books) != 1 {
		t.Fatalf("树不对: %+v", reply)
	}
	if got := reply.Authors[0].Books[0].ID; got != "作者/书" {
		t.Fatalf("book id = %q", got)
	}
}

func TestExpiredCookieRejected(t *testing.T) {
	s, auth, _ := testServer(t)
	expired := auth.Issue(time.Now().Add(-2 * time.Hour))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/library", nil)
	req.AddCookie(&http.Cookie{Name: cookieName, Value: expired})
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestChapterAndAudioEndpoints(t *testing.T) {
	s, auth, bookDir := testServer(t)
	os.WriteFile(filepath.Join(bookDir, "chapters", "01", "audio.mp3"), []byte("ID3fake-audio-bytes"), 0o644)

	cookie := &http.Cookie{Name: cookieName, Value: auth.Issue(time.Now())}
	q := "?book=" + "作者%2F书" + "&n=1"

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/chapter"+q, nil)
	req.AddCookie(cookie)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "第一句") {
		t.Fatalf("chapter: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/audio"+q, nil)
	req.Header.Set("Range", "bytes=0-3")
	req.AddCookie(cookie)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("Range 支持失效: status=%d", rec.Code)
	}
}

func TestAudioMissingReturnsAccepted(t *testing.T) {
	s, auth, _ := testServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/audio?book=%E4%BD%9C%E8%80%85%2F%E4%B9%A6&n=1", nil)
	req.AddCookie(&http.Cookie{Name: cookieName, Value: auth.Issue(time.Now())})
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202（懒生成提示）", rec.Code)
	}
}

func TestPathTraversalRejected(t *testing.T) {
	s, auth, _ := testServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/chapter?book=../../etc&n=1", nil)
	req.AddCookie(&http.Cookie{Name: cookieName, Value: auth.Issue(time.Now())})
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("越界路径应 404，得到 %d", rec.Code)
	}
}

var _ = context.Background
