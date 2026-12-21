package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nzai/tingshu/internal/config"
	"github.com/nzai/tingshu/internal/publish"
	"github.com/nzai/tingshu/internal/store"
)

func withAuthCookie(s *Server, auth *Authenticator, req *http.Request) *http.Request {
	req.AddCookie(&http.Cookie{Name: cookieName, Value: auth.Issue(time.Now())})
	return req
}

func TestRemovedGenerationEndpoints(t *testing.T) {
	s, auth, _ := testServer(t)
	cases := []struct{ method, path string }{
		{http.MethodGet, "/api/engines"}, {http.MethodPost, "/api/build"},
		{http.MethodPost, "/api/buildall"}, {http.MethodPost, "/api/regen"},
		{http.MethodGet, "/api/jobs"}, {http.MethodGet, "/api/job?id=x"},
		{http.MethodPost, "/api/books"}, {http.MethodDelete, "/api/book?book=x"},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(c.method, c.path, nil)))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s status = %d, want 404", c.method, c.path, rec.Code)
		}
	}
}

func TestLibraryFiltersAndMarksStates(t *testing.T) {
	s, auth, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("AUDIO"))
	// 02 off_shelf（目录仍在）
	ch2 := filepath.Join(bookDir, "chapters", "02")
	writeTestFile(t, filepath.Join(ch2, "meta.json"), []byte(`{"num":2,"title":"下架章","duration_seconds":5}`))
	writeTestFile(t, filepath.Join(ch2, "audio.mp3"), []byte("OLD"))
	store.Save(s.statePath("作者", "书", 2), chapterState{Num: 2, State: publish.StateOffShelf, Hash: "h2"})
	// 03 uploading（有旧目录）
	ch3 := filepath.Join(bookDir, "chapters", "03")
	writeTestFile(t, filepath.Join(ch3, "meta.json"), []byte(`{"num":3,"title":"重传章","duration_seconds":7}`))
	store.Save(s.statePath("作者", "书", 3), chapterState{Num: 3, State: publish.StateUploading, Prev: publish.StateReady, UploadID: "u3"})
	// 04 uploading（无目录，仅状态 + 暂存 meta）
	writeTestFile(t, filepath.Join(s.stagingDir("u4"), "meta.json"), []byte(`{"num":4,"title":"新上架章","duration_seconds":9}`))
	store.Save(s.statePath("作者", "书", 4), chapterState{Num: 4, State: publish.StateUploading, Prev: publish.StateAbsent, UploadID: "u4"})
	// 新书仅 uploading 状态
	writeTestFile(t, filepath.Join(s.stagingDir("u5"), "meta.json"), []byte(`{"num":1,"title":"新书首章","duration_seconds":8}`))
	store.Save(s.statePath("新作者", "新书", 1), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateAbsent, UploadID: "u5"})

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/api/library", nil)))
	if rec.Code != 200 {
		t.Fatalf("library: %d %s", rec.Code, rec.Body.String())
	}
	var reply libraryReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	got := map[string]chapterBrief{}
	for _, a := range reply.Authors {
		for _, b := range a.Books {
			for _, c := range b.Chapters {
				got[b.ID+"/"+strconv.Itoa(c.Num)] = c
			}
		}
	}
	if c, ok := got["作者/书/1"]; !ok || c.State != publish.StateReady || !c.Ready {
		t.Fatalf("章 1 应 ready 可播: %+v", c)
	}
	if c, ok := got["作者/书/3"]; !ok || c.State != publish.StateUploading || c.Ready {
		t.Fatalf("章 3 应 uploading 且 disabled: %+v ok=%v", c, ok)
	}
	if c, ok := got["作者/书/4"]; !ok || c.State != publish.StateUploading || c.Ready || c.Title != "新上架章" {
		t.Fatalf("章 4 应 uploading + 标题来自暂存 meta: %+v ok=%v", c, ok)
	}
	if c, ok := got["作者/书/2"]; ok {
		t.Fatalf("off_shelf 章不应列出: %+v", c)
	}
	if c, ok := got["新作者/新书/1"]; !ok || c.State != publish.StateUploading || c.Title != "新书首章" {
		t.Fatalf("仅 uploading 的新书也应列出: %+v ok=%v", c, ok)
	}
}

func TestPlaybackRejectsUploadingAndOffShelf(t *testing.T) {
	s, auth, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("AUDIO-BYTES"))
	writeTestFile(t, filepath.Join(ch1, "fig-p1-1.png"), []byte("PNG"))
	q := "/api/chapter?book=" + url.QueryEscape("作者/书") + "&n=1"

	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateReady, UploadID: "u1"})
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, q, nil)))
	decodeErrBody := func(rec *httptest.ResponseRecorder, status int, code string) {
		t.Helper()
		if rec.Code != status {
			t.Fatalf("status = %d, want %d (%s)", rec.Code, status, rec.Body.String())
		}
		var m map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		if m["error"] != code {
			t.Fatalf("error = %q, want %q", m["error"], code)
		}
	}
	for _, bad := range []string{
		"/api/chapter?book=" + url.QueryEscape("../etc/x") + "&n=1",
		"/api/chapter?book=" + url.QueryEscape("作者/书") + "&n=0",
	} {
		badRec := httptest.NewRecorder()
		s.Handler().ServeHTTP(badRec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, bad, nil)))
		decodeErrBody(badRec, 422, "invalid_path")
	}
	decodeErrBody(rec, 409, publish.CodeChapterUploading)
	for _, p := range []string{"/api/audio?book=" + url.QueryEscape("作者/书") + "&n=1", "/api/fig?book=" + url.QueryEscape("作者/书") + "&n=1&f=fig-p1-1.png"} {
		rec = httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, p, nil)))
		decodeErrBody(rec, 409, publish.CodeChapterUploading)
	}

	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateOffShelf, Hash: "h1"})
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, q, nil)))
	decodeErrBody(rec, 409, publish.CodeChapterOffShelf)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/api/audio?book="+url.QueryEscape("作者/书")+"&n=1", nil)))
	decodeErrBody(rec, 409, publish.CodeChapterOffShelf)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/api/fig?book="+url.QueryEscape("作者/书")+"&n=1&f=fig-p1-1.png", nil)))
	decodeErrBody(rec, 409, publish.CodeChapterOffShelf)

	// 不存在的目录但状态 uploading：仍应 409 而非 404
	store.Save(s.statePath("作者", "新书", 1), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateAbsent, UploadID: "un"})
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/api/chapter?book="+url.QueryEscape("作者/新书")+"&n=1", nil)))
	decodeErrBody(rec, 409, publish.CodeChapterUploading)

	// 恢复 ready 后可播
	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateReady, Hash: "h1"})
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, q, nil)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "第一句") {
		t.Fatalf("恢复 ready 后 chapter = %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	req := withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/api/audio?book="+url.QueryEscape("作者/书")+"&n=1", nil))
	req.Header.Set("Range", "bytes=0-3")
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("恢复 ready 后 audio Range = %d", rec.Code)
	}
}

func TestPlaybackRejectsAbsentWithLeftoverDir(t *testing.T) {
	s, auth, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("OLD-AUDIO"))
	writeTestFile(t, filepath.Join(ch1, "fig-p1-1.png"), []byte("PNG"))
	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateAbsent})

	for _, p := range []string{
		"/api/chapter?book=" + url.QueryEscape("作者/书") + "&n=1",
		"/api/audio?book=" + url.QueryEscape("作者/书") + "&n=1",
		"/api/fig?book=" + url.QueryEscape("作者/书") + "&n=1&f=fig-p1-1.png",
	} {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, p, nil)))
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "没有这一章") {
			t.Fatalf("%s = %d %s, want 404 没有这一章", p, rec.Code, rec.Body.String())
		}
	}
}

func TestLibraryOmitsBooksWithoutVisibleChapters(t *testing.T) {
	s, auth, _ := testServer(t)
	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateOffShelf, Hash: "h1"})

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/api/library", nil)))
	if rec.Code != 200 {
		t.Fatalf("library = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"authors":null`) {
		t.Fatalf("空书库 authors 不应为 null: %s", rec.Body.String())
	}
	var reply libraryReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Authors) != 0 {
		t.Fatalf("所有章都被过滤的书不应出现在书库列表: %+v", reply.Authors)
	}
}

func TestPlaybackLazyExpiresUploading(t *testing.T) {
	s, auth, _ := testServer(t)
	m := manifestFixture(t)
	cur := time.Now()
	s.now = func() time.Time { return cur }
	sess, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	cur = cur.Add(10*time.Minute + time.Second)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/api/library", nil)))
	if rec.Code != 200 {
		t.Fatalf("library = %d", rec.Code)
	}
	var reply libraryReply
	json.Unmarshal(rec.Body.Bytes(), &reply)
	state := ""
	for _, a := range reply.Authors {
		for _, b := range a.Books {
			for _, c := range b.Chapters {
				if b.ID == "作者/书" && c.Num == 1 {
					state = c.State
				}
			}
		}
	}
	if state != publish.StateReady {
		t.Fatalf("GET /api/library 应惰性过期并回退 ready，state=%q (upload=%s)", state, sess.UploadID)
	}
}

func TestLibraryMaintenancePageRoute(t *testing.T) {
	s, auth, _ := testServer(t)
	webFS := fstest.MapFS{
		"index.html":   &fstest.MapFile{Data: []byte("<html>player</html>")},
		"library.html": &fstest.MapFile{Data: []byte(`<html><body><h1>书库维护</h1><div id="books"></div></body></html>`)},
		"library.js":   &fstest.MapFile{Data: []byte(`fetch("/api/library/admin/books")`)},
	}
	s.web = webFS // 或重建 Server；确保测试不依赖真实 web 资源
	// 未登录 401
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未登录 /library = %d, want 401", rec.Code)
	}
	// cookie 可达且 no-store
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/library", nil)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "书库维护") || rec.Header().Get("Cache-Control") != "no-store, must-revalidate" {
		t.Fatalf("/library = %d cc=%q body=%s", rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
	}
	// 静态 js 可达
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/library.js", nil)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "/api/library/admin/books") {
		t.Fatalf("/library.js = %d %s", rec.Code, rec.Body.String())
	}
}

func TestServeMinimalConfigBoots(t *testing.T) {
	dataDir := t.TempDir()
	cfg := &config.Config{DataDir: dataDir} // 无 llm/tts/asr/poppler/ffmpeg
	auth, err := NewAuthenticator("tok", dataDir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s := New(cfg, auth, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html>ok</html>")}})
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/api/library", nil)))
	if rec.Code != 200 {
		t.Fatalf("minimal serve /api/library = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"authors":[]`) {
		t.Fatalf("空书库应返回 {\"authors\":[]}: %s", rec.Body.String())
	}
}
