package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/publish"
	"github.com/nzai/tingshu/internal/store"
)

func adminReq(t *testing.T, s *Server, auth *Authenticator, method, path, kind string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, nil)
	switch kind {
	case "cookie":
		req.AddCookie(&http.Cookie{Name: cookieName, Value: auth.Issue(time.Now())})
	case "query":
		req.URL.RawQuery = "token=" + url.QueryEscape(auth.Token)
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+auth.Token)
	case "wrong-bearer":
		req.Header.Set("Authorization", "Bearer wrong")
		req.AddCookie(&http.Cookie{Name: cookieName, Value: auth.Issue(time.Now())})
	}
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestAdminAuthAndListBooks(t *testing.T) {
	s, auth, bookDir := testServer(t)
	// 02 off_shelf, 03 uploading
	store.Save(s.statePath("作者", "书", 2), chapterState{Num: 2, State: publish.StateOffShelf, Hash: "h2"})
	store.Save(s.statePath("作者", "书", 3), chapterState{Num: 3, State: publish.StateUploading, Prev: publish.StateReady, UploadID: "u3"})
	writeTestFile(t, filepath.Join(s.stagingDir("u3"), "meta.json"), []byte(`{"num":3,"title":"重传章","duration_seconds":7}`))
	store.Save(s.statePath("新作者", "新书", 1), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateAbsent, UploadID: "u5"})
	writeTestFile(t, filepath.Join(s.stagingDir("u5"), "meta.json"), []byte(`{"num":1,"title":"新书首章","duration_seconds":8}`))
	_ = bookDir

	for _, tc := range []struct {
		kind string
		want int
	}{
		{"", 401}, {"wrong-bearer", 401}, {"cookie", 200}, {"query", 200}, {"bearer", 200},
	} {
		rec := adminReq(t, s, auth, http.MethodGet, "/api/library/admin/books", tc.kind)
		if rec.Code != tc.want {
			t.Fatalf("auth=%q status = %d, want %d (%s)", tc.kind, rec.Code, tc.want, rec.Body.String())
		}
	}
	rec := adminReq(t, s, auth, http.MethodGet, "/api/library/admin/books", "cookie")
	var reply adminBooksReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	byID := map[string]adminBook{}
	for _, b := range reply.Books {
		byID[b.ID] = b
	}
	b := byID["作者/书"]
	states := map[int]adminChapter{}
	for _, c := range b.Chapters {
		states[c.Num] = c
	}
	if states[1].State != publish.StateReady || states[2].State != publish.StateOffShelf || states[3].State != publish.StateUploading || states[3].Title != "重传章" {
		t.Fatalf("作者/书 chapters = %+v", b.Chapters)
	}
	if nb, ok := byID["新作者/新书"]; !ok || len(nb.Chapters) != 1 || nb.Chapters[0].Title != "新书首章" || nb.Chapters[0].State != publish.StateUploading {
		t.Fatalf("仅 uploading 的新书 = %+v ok=%v", nb, ok)
	}
}

func TestOffShelfRestoreAndDeleteChapter(t *testing.T) {
	s, auth, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("AUDIO-1"))
	writeTestFile(t, filepath.Join(ch1, "script.txt"), []byte("script"))
	ch2 := filepath.Join(bookDir, "chapters", "02")
	writeTestFile(t, filepath.Join(ch2, "meta.json"), []byte(`{"num":2,"title":"第二章","duration_seconds":8}`))
	writeTestFile(t, filepath.Join(ch2, "audio.mp3"), []byte("AUDIO-2"))
	store.Save(filepath.Join(bookDir, "book.json"), library.BookJSON{Author: "作者", Title: "书", TotalSeconds: 20})
	// 03 uploading
	ch3 := filepath.Join(bookDir, "chapters", "03")
	writeTestFile(t, filepath.Join(ch3, "meta.json"), []byte(`{"num":3,"title":"上传章","duration_seconds":3}`))
	store.Save(s.statePath("作者", "书", 3), chapterState{Num: 3, State: publish.StateUploading, Prev: publish.StateReady, UploadID: "u3"})

	base := "/api/library/admin/books/" + url.PathEscape("作者") + "/" + url.PathEscape("书")
	rec := adminReq(t, s, auth, http.MethodPost, base+"/chapters/1/off-shelf", "cookie")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"state":"off_shelf"`) {
		t.Fatalf("off-shelf: %d %s", rec.Code, rec.Body.String())
	}
	if rec := adminReq(t, s, auth, http.MethodPost, base+"/chapters/1/off-shelf", "cookie"); rec.Code != 409 {
		t.Fatalf("重复下架应 409，得到 %d %s", rec.Code, rec.Body.String())
	}
	if got := s.effectiveState("作者", "书", 1); got != publish.StateOffShelf {
		t.Fatalf("state = %q", got)
	}
	if _, err := os.Stat(filepath.Join(ch1, "audio.mp3")); err != nil {
		t.Fatalf("下架必须保留文件: %v", err)
	}
	var bj library.BookJSON
	store.Load(filepath.Join(bookDir, "book.json"), &bj)
	if bj.TotalSeconds != 8 { // 只剩章 2 ready；章 3 uploading 不计
		t.Fatalf("下架后总时长 = %v, want 8", bj.TotalSeconds)
	}
	// 播放页不列、播放接口 409
	rec = adminReq(t, s, auth, http.MethodGet, "/api/library", "cookie")
	if strings.Contains(rec.Body.String(), "第一章") {
		t.Fatalf("/api/library 不应列出 off_shelf 章: %s", rec.Body.String())
	}
	rec = adminReq(t, s, auth, http.MethodGet, "/api/audio?book="+url.QueryEscape("作者/书")+"&n=1", "cookie")
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), publish.CodeChapterOffShelf) {
		t.Fatalf("off_shelf audio = %d %s", rec.Code, rec.Body.String())
	}
	// 恢复
	if rec := adminReq(t, s, auth, http.MethodPost, base+"/chapters/1/restore", "cookie"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"state":"ready"`) {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body.String())
	}
	if rec := adminReq(t, s, auth, http.MethodPost, base+"/chapters/1/restore", "cookie"); rec.Code != 409 {
		t.Fatalf("重复恢复应 409，得到 %d %s", rec.Code, rec.Body.String())
	}
	store.Load(filepath.Join(bookDir, "book.json"), &bj)
	if bj.TotalSeconds != 20 {
		t.Fatalf("恢复后总时长 = %v, want 20", bj.TotalSeconds)
	}
	rec = adminReq(t, s, auth, http.MethodGet, "/api/library", "cookie")
	if !strings.Contains(rec.Body.String(), "第一章") {
		t.Fatalf("恢复后 /api/library 应列出: %s", rec.Body.String())
	}
	// uploading 章下架/恢复 409；不存在 404
	if rec := adminReq(t, s, auth, http.MethodPost, base+"/chapters/3/off-shelf", "cookie"); rec.Code != 409 || !strings.Contains(rec.Body.String(), publish.CodeChapterUploading) {
		t.Fatalf("uploading off-shelf = %d %s", rec.Code, rec.Body.String())
	}
	if rec := adminReq(t, s, auth, http.MethodPost, base+"/chapters/3/restore", "cookie"); rec.Code != 409 {
		t.Fatalf("uploading restore = %d", rec.Code)
	}
	if rec := adminReq(t, s, auth, http.MethodDelete, base+"/chapters/9", "cookie"); rec.Code != 404 {
		t.Fatalf("absent delete = %d", rec.Code)
	}
	// 删除 uploading 章 409
	if rec := adminReq(t, s, auth, http.MethodDelete, base+"/chapters/3", "cookie"); rec.Code != 409 || !strings.Contains(rec.Body.String(), publish.CodeChapterUploading) {
		t.Fatalf("delete uploading = %d %s", rec.Code, rec.Body.String())
	}
	// 删除单章 1：文件删、总时长重算
	if rec := adminReq(t, s, auth, http.MethodDelete, base+"/chapters/1", "cookie"); rec.Code != 204 || rec.Body.Len() != 0 {
		t.Fatalf("delete ch1: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(ch1); !os.IsNotExist(err) {
		t.Fatalf("章节目录没删: %v", err)
	}
	if stTomb, ok := s.readStateLocked("作者", "书", 1); !ok || stTomb.State != publish.StateAbsent {
		t.Fatalf("删除单章应写 absent tombstone: %+v ok=%v", stTomb, ok)
	}
	store.Load(filepath.Join(bookDir, "book.json"), &bj)
	if bj.TotalSeconds != 8 {
		t.Fatalf("删章后总时长 = %v, want 8", bj.TotalSeconds)
	}
	// 删最后一章（先物理清除上传中的 03 状态，模拟只剩 02；clearStateLocked 仅测试清场，非回退 absent）→ 书一起清掉
	if err := s.clearStateLocked("作者", "书", 3); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(ch3)
	rec = adminReq(t, s, auth, http.MethodDelete, base+"/chapters/2", "cookie")
	if rec.Code != 204 || rec.Body.Len() != 0 {
		t.Fatalf("删最后一章 = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(bookDir); !os.IsNotExist(err) {
		t.Fatalf("空书目录应清理: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "state", "作者", "书")); !os.IsNotExist(err) {
		t.Fatalf("空书状态目录应清理: %v", err)
	}
}

func TestAdminDeleteBookAbortsUploads(t *testing.T) {
	s, auth, bookDir := testServer(t)
	m, _ := manifestDirFixture(t)
	sess, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(s.stagingDir(sess.UploadID), "audio.mp3"), []byte("PARTIAL"))
	base := "/api/library/admin/books/" + url.PathEscape("作者") + "/" + url.PathEscape("书")
	rec := adminReq(t, s, auth, http.MethodDelete, base, "bearer")
	if rec.Code != 204 || rec.Body.Len() != 0 {
		t.Fatalf("delete book: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(bookDir); !os.IsNotExist(err) {
		t.Fatalf("书目录没删: %v", err)
	}
	if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("上传 session 没清理: %v", err)
	}
	if _, err := os.Stat(s.stagingDir(sess.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("暂存目录没清理: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "state", "作者", "书")); !os.IsNotExist(err) {
		t.Fatalf("状态目录没清理: %v", err)
	}
	rec = adminReq(t, s, auth, http.MethodDelete, base, "cookie")
	if rec.Code != 404 {
		t.Fatalf("再次删除应 404，得到 %d", rec.Code)
	}
}

func TestAdminRejectsInvalidSegments(t *testing.T) {
	s, auth, _ := testServer(t)
	cases := []string{
		"/api/library/admin/books/..%2Fetc/" + url.PathEscape("书"),
		"/api/library/admin/books/" + url.PathEscape("作者") + "/" + url.PathEscape("书") + "/chapters/0",
		"/api/library/admin/books/" + url.PathEscape("作者") + "/" + url.PathEscape("书") + "/chapters/abc/off-shelf",
	}
	for _, p := range cases {
		rec := adminReq(t, s, auth, http.MethodDelete, p, "cookie")
		if rec.Code != 422 {
			t.Fatalf("path %q status = %d, want 422 (%s)", p, rec.Code, rec.Body.String())
		}
	}
}
