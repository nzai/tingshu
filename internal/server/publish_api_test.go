package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nzai/tingshu/internal/publish"
	"github.com/nzai/tingshu/internal/store"
)

func publishRequest(t *testing.T, s *Server, method, path string, body io.Reader, bearer string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, body)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func decodeAPIError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) publish.ErrorResponse {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, status, rec.Body.String())
	}
	var er publish.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &er); err != nil {
		t.Fatalf("error body: %v (%s)", err, rec.Body.String())
	}
	if er.Error != code {
		t.Fatalf("error = %q, want %q", er.Error, code)
	}
	return er
}

func TestPublishAuthBearerOnly(t *testing.T) {
	s, auth, _ := testServer(t)
	path := "/api/publish/books/" + url.PathEscape("作者") + "/" + url.PathEscape("书")
	decodeAPIError(t, publishRequest(t, s, http.MethodGet, path, nil, ""), 401, "unauthorized")
	decodeAPIError(t, publishRequest(t, s, http.MethodGet, path, nil, "wrong"), 401, "unauthorized")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: cookieName, Value: auth.Issue(time.Now())})
	s.Handler().ServeHTTP(rec, req)
	decodeAPIError(t, rec, 401, "unauthorized")

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+"?token="+auth.Token, nil))
	decodeAPIError(t, rec, 401, "unauthorized")

	if rec := publishRequest(t, s, http.MethodGet, path, nil, auth.Token); rec.Code != 200 {
		t.Fatalf("Bearer 正确应 200，得到 %d %s", rec.Code, rec.Body.String())
	}
}

func TestPublishFlowAndErrorStatuses(t *testing.T) {
	s, auth, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("OLD-AUDIO"))
	writeTestFile(t, filepath.Join(ch1, "script.txt"), []byte("old script"))
	m, src := manifestDirFixture(t)
	base := "/api/publish/books/" + url.PathEscape("作者") + "/" + url.PathEscape("书")

	// 旧数据无状态文件：ready，且返回实际内容哈希
	rec := publishRequest(t, s, http.MethodGet, base, nil, auth.Token)
	if rec.Code != 200 {
		t.Fatalf("status: %d %s", rec.Code, rec.Body.String())
	}
	var st publish.BookStatus
	json.Unmarshal(rec.Body.Bytes(), &st)
	if len(st.Chapters) != 1 || st.Chapters[0].State != publish.StateReady || st.Chapters[0].Hash == "" {
		t.Fatalf("legacy status = %+v", st)
	}
	decodeAPIError(t, publishRequest(t, s, http.MethodGet, "/api/publish/books/nope/nope", nil, auth.Token), 404, "not_found")

	// begin 缺必需文件 → 422 missing_required_files 且不改状态
	bad := m
	bad.Files = m.Files[1:] // 去掉 audio.mp3（BuildManifest 排序后首个）
	body, _ := json.Marshal(bad)
	rec = publishRequest(t, s, http.MethodPost, base+"/chapters/1/begin", bytes.NewReader(body), auth.Token)
	er := decodeAPIError(t, rec, 422, publish.CodeMissingRequiredFiles)
	if len(er.Detail) != 1 || er.Detail[0] != "audio.mp3" {
		t.Fatalf("detail = %v", er.Detail)
	}

	// begin → uploading；PUT 文件；commit → ready
	body, _ = json.Marshal(m)
	rec = publishRequest(t, s, http.MethodPost, base+"/chapters/1/begin", bytes.NewReader(body), auth.Token)
	if rec.Code != 200 {
		t.Fatalf("begin: %d %s", rec.Code, rec.Body.String())
	}
	var beg publish.BeginResponse
	json.Unmarshal(rec.Body.Bytes(), &beg)
	if beg.UploadID == "" || beg.State != publish.StateUploading {
		t.Fatalf("begin resp = %+v", beg)
	}
	rec = publishRequest(t, s, http.MethodGet, base, nil, auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &st)
	foundUploading := false
	for _, c := range st.Chapters {
		if c.Num == 1 && c.State == publish.StateUploading {
			foundUploading = true
		}
	}
	if !foundUploading {
		t.Fatalf("uploading 应出现在 book status: %+v", st)
	}
	// 路径穿越与白名单外文件名
	decodeAPIError(t, publishRequest(t, s, http.MethodPut, "/api/publish/uploads/"+beg.UploadID+"/files/..%2Fmeta.json?sha256="+strings.Repeat("0", 64), strings.NewReader("x"), auth.Token), 422, "invalid_path")
	decodeAPIError(t, publishRequest(t, s, http.MethodPut, "/api/publish/uploads/"+beg.UploadID+"/files/done.json?sha256="+strings.Repeat("0", 64), strings.NewReader("x"), auth.Token), 422, "invalid_path")
	// 错误字节 → 422 hash_mismatch（stage 不留文件）
	for _, e := range m.Files {
		if e.Path != "audio.mp3" {
			continue
		}
		decodeAPIError(t, publishRequest(t, s, http.MethodPut, "/api/publish/uploads/"+beg.UploadID+"/files/audio.mp3?sha256="+e.SHA256, strings.NewReader("WRONG-AUD"), auth.Token), 422, "hash_mismatch")
	}
	for _, e := range m.Files {
		f, err := os.Open(filepath.Join(src, e.Path))
		if err != nil {
			t.Fatal(err)
		}
		rec = publishRequest(t, s, http.MethodPut, "/api/publish/uploads/"+beg.UploadID+"/files/"+url.PathEscape(e.Path)+"?sha256="+e.SHA256, f, auth.Token)
		f.Close()
		if rec.Code != 200 {
			t.Fatalf("put %s: %d %s", e.Path, rec.Code, rec.Body.String())
		}
	}
	rec = publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+beg.UploadID+"/commit", nil, auth.Token)
	if rec.Code != 200 {
		t.Fatalf("commit: %d %s", rec.Code, rec.Body.String())
	}
	var com publish.CommitResponse
	json.Unmarshal(rec.Body.Bytes(), &com)
	if com.State != publish.StateReady || com.Hash != m.Hash {
		t.Fatalf("commit resp = %+v", com)
	}
	rec = publishRequest(t, s, http.MethodGet, base, nil, auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &st)
	if st.Chapters[0].State != publish.StateReady || st.Chapters[0].Hash != m.Hash {
		t.Fatalf("commit 后 status = %+v", st)
	}

	// abort → 200 {"state":"ready"}，回到 ready；旧文件仍在
	body, _ = json.Marshal(m)
	rec = publishRequest(t, s, http.MethodPost, base+"/chapters/1/begin", bytes.NewReader(body), auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &beg)
	rec = publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+beg.UploadID+"/abort", nil, auth.Token)
	if rec.Code != 200 {
		t.Fatalf("abort = %d %s", rec.Code, rec.Body.String())
	}
	var abortResp struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &abortResp); err != nil || abortResp.State != publish.StateReady {
		t.Fatalf("abort resp = %+v err=%v body=%s", abortResp, err, rec.Body.String())
	}
	rec = publishRequest(t, s, http.MethodGet, base, nil, auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &st)
	if st.Chapters[0].State != publish.StateReady || st.Chapters[0].Hash != m.Hash {
		t.Fatalf("abort 后 status = %+v", st)
	}

	// 新章（absent）abort 返回 {"state":"absent"}
	rec = publishRequest(t, s, http.MethodPost, base+"/chapters/2/begin", bytes.NewReader(body), auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &beg)
	rec = publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+beg.UploadID+"/abort", nil, auth.Token)
	if rec.Code != 200 {
		t.Fatalf("absent abort = %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &abortResp); err != nil || abortResp.State != publish.StateAbsent {
		t.Fatalf("absent abort resp = %+v err=%v body=%s", abortResp, err, rec.Body.String())
	}

	// 重开：旧 uploadId 的 commit/abort 404，不影响新会话
	rec = publishRequest(t, s, http.MethodPost, base+"/chapters/1/begin", bytes.NewReader(body), auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &beg)
	u1 := beg.UploadID
	rec = publishRequest(t, s, http.MethodPost, base+"/chapters/1/begin", bytes.NewReader(body), auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &beg)
	u2 := beg.UploadID
	if u1 == u2 {
		t.Fatal("重开应生成新 uploadId")
	}
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+u1+"/commit", nil, auth.Token), 404, "upload_not_found")
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+u1+"/abort", nil, auth.Token), 404, "upload_not_found")
	rec = publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+u2+"/abort", nil, auth.Token)
	if rec.Code != 200 {
		t.Fatalf("abort u2 = %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &abortResp); err != nil || abortResp.State != publish.StateReady {
		t.Fatalf("abort u2 resp = %+v err=%v", abortResp, err)
	}

	// 超时：commit 返回 404 upload_not_found（失效 uploadId 按不存在处理）并回退 ready
	cur := time.Now()
	s.now = func() time.Time { return cur }
	rec = publishRequest(t, s, http.MethodPost, base+"/chapters/1/begin", bytes.NewReader(body), auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &beg)
	cur = cur.Add(10*time.Minute + time.Second)
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+beg.UploadID+"/commit", nil, auth.Token), 404, "upload_not_found")
	rec = publishRequest(t, s, http.MethodGet, base, nil, auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &st)
	if st.Chapters[0].State != publish.StateReady {
		t.Fatalf("超时后应回退 ready: %+v", st)
	}

	// 非法书路径/章号
	badPath := "/api/publish/books/..%2Fetc/x/chapters/1/begin"
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, badPath, bytes.NewReader(body), auth.Token), 422, "invalid_path")
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, base+"/chapters/0/begin", bytes.NewReader(body), auth.Token), 422, "invalid_path")
	decodeAPIError(t, publishRequest(t, s, http.MethodGet, "/api/publish/unknown", nil, auth.Token), 404, "not_found")
}

func TestPublishAPIValidationAndStatusMapping(t *testing.T) {
	s, auth, bookDir := testServer(t)
	base := "/api/publish/books/" + url.PathEscape("作者") + "/" + url.PathEscape("书")

	// 方法不对 405
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, base, nil, auth.Token), 405, "method_not_allowed")
	decodeAPIError(t, publishRequest(t, s, http.MethodGet, base+"/chapters/1/begin", nil, auth.Token), 405, "method_not_allowed")

	// 坏 JSON → 422 bad_request
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, base+"/chapters/1/begin", strings.NewReader("{not json"), auth.Token), 422, "bad_request")

	// 未知 uploadID → 404 upload_not_found
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, "/api/publish/uploads/nope/commit", nil, auth.Token), 404, "upload_not_found")
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, "/api/publish/uploads/nope/abort", nil, auth.Token), 404, "upload_not_found")

	// 非法 uploadID/路径 → 422 invalid_path
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, "/api/publish/uploads/..%2Fetc/commit", nil, auth.Token), 422, "invalid_path")
	decodeAPIError(t, publishRequest(t, s, http.MethodPut, "/api/publish/uploads/nope/files/..%2Fmeta.json?sha256="+strings.Repeat("0", 64), strings.NewReader("x"), auth.Token), 422, "invalid_path")
	decodeAPIError(t, publishRequest(t, s, http.MethodPut, "/api/publish/uploads/nope/files/done.json?sha256="+strings.Repeat("0", 64), strings.NewReader("x"), auth.Token), 422, "invalid_path")

	// 合法会话：sha256 格式错 → 422 invalid_sha256；清单外文件 → 422 file_not_in_manifest
	m, _ := manifestDirFixture(t)
	body, _ := json.Marshal(m)
	rec := publishRequest(t, s, http.MethodPost, base+"/chapters/1/begin", bytes.NewReader(body), auth.Token)
	if rec.Code != 200 {
		t.Fatalf("begin: %d %s", rec.Code, rec.Body.String())
	}
	var beg publish.BeginResponse
	json.Unmarshal(rec.Body.Bytes(), &beg)
	decodeAPIError(t, publishRequest(t, s, http.MethodPut, "/api/publish/uploads/"+beg.UploadID+"/files/audio.mp3?sha256=bad", strings.NewReader("x"), auth.Token), 422, "invalid_sha256")
	decodeAPIError(t, publishRequest(t, s, http.MethodPut, "/api/publish/uploads/"+beg.UploadID+"/files/source.json?sha256="+strings.Repeat("0", 64), strings.NewReader("x"), auth.Token), 422, "file_not_in_manifest")
	publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+beg.UploadID+"/abort", nil, auth.Token)

	// off_shelf 列出并保留哈希；absent tombstone 不列出
	writeTestFile(t, filepath.Join(bookDir, "chapters", "02", "meta.json"), []byte(`{"num":2,"title":"第二章","duration_seconds":5}`))
	if err := store.Save(s.statePath("作者", "书", 2), chapterState{Num: 2, State: publish.StateOffShelf, Hash: "offhash", UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(s.statePath("作者", "书", 3), chapterState{Num: 3, State: publish.StateAbsent, Hash: "gone", UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	rec = publishRequest(t, s, http.MethodGet, base, nil, auth.Token)
	if rec.Code != 200 {
		t.Fatalf("status: %d %s", rec.Code, rec.Body.String())
	}
	var st publish.BookStatus
	json.Unmarshal(rec.Body.Bytes(), &st)
	foundOff := false
	for _, c := range st.Chapters {
		if c.Num == 2 {
			foundOff = c.State == publish.StateOffShelf && c.Hash == "offhash"
		}
		if c.Num == 3 {
			t.Fatalf("absent 章节不应列出: %+v", st.Chapters)
		}
	}
	if !foundOff {
		t.Fatalf("off_shelf 章节应列出并保留哈希: %+v", st.Chapters)
	}

	// 只有 absent tombstone、无书库目录的书 → 404
	if err := store.Save(s.statePath("新作者", "新书", 1), chapterState{Num: 1, State: publish.StateAbsent, UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	decodeAPIError(t, publishRequest(t, s, http.MethodGet, "/api/publish/books/"+url.PathEscape("新作者")+"/"+url.PathEscape("新书"), nil, auth.Token), 404, "not_found")
}
