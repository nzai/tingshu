package publish

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

func TestClientHappyPath(t *testing.T) {
	payload := "AUDIO-BYTES"
	entry := FileEntry{Path: "audio.mp3", SHA256: sha(payload), Size: int64(len(payload))}
	m := ChapterManifest{Hash: "hash-2", Files: []FileEntry{entry}}
	var auth []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		switch {
		case r.Method == http.MethodGet && r.URL.EscapedPath() == "/api/publish/books/Author%20X/Book%20Y":
			w.Write([]byte(`{"author":"Author X","title":"Book Y","chapters":[{"num":1,"state":"ready","hash":"h1"}]}`))
		case r.Method == http.MethodPost && r.URL.EscapedPath() == "/api/publish/books/Author%20X/Book%20Y/chapters/2/begin":
			var got ChapterManifest
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Errorf("begin body: %v", err)
			}
			if !reflect.DeepEqual(got, m) {
				t.Errorf("begin manifest = %+v, want %+v", got, m)
			}
			w.Write([]byte(`{"uploadId":"up-1","state":"uploading"}`))
		case r.Method == http.MethodPut && r.URL.EscapedPath() == "/api/publish/uploads/up-1/files/audio.mp3":
			if r.URL.Query().Get("sha256") != entry.SHA256 {
				t.Errorf("query sha256 = %q", r.URL.Query().Get("sha256"))
			}
			raw, _ := io.ReadAll(r.Body)
			if string(raw) != payload {
				t.Errorf("uploaded body = %q", raw)
			}
			w.Write([]byte(`{"path":"audio.mp3","sha256":"` + entry.SHA256 + `","size":11}`))
		case r.Method == http.MethodPost && r.URL.EscapedPath() == "/api/publish/uploads/up-1/commit":
			w.Write([]byte(`{"state":"ready","hash":"h2"}`))
		case r.Method == http.MethodPost && r.URL.EscapedPath() == "/api/publish/uploads/up-1/abort":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := NewClient(server.URL+"/", "secret")
	ctx := context.Background()

	st, err := c.BookStatus(ctx, "Author X", "Book Y")
	if err != nil || st.Author != "Author X" || len(st.Chapters) != 1 || st.Chapters[0].Hash != "h1" {
		t.Fatalf("BookStatus = %+v, err=%v", st, err)
	}
	beg, err := c.Begin(ctx, "Author X", "Book Y", 2, m)
	if err != nil || beg.UploadID != "up-1" || beg.State != StateUploading {
		t.Fatalf("Begin = %+v, err=%v", beg, err)
	}
	var sent []int64
	err = c.UploadFile(ctx, "up-1", entry, iotest.OneByteReader(strings.NewReader(payload)), func(n int64) { sent = append(sent, n) })
	if err != nil {
		t.Fatal(err)
	}
	if len(sent) == 0 || sent[len(sent)-1] != int64(len(payload)) {
		t.Fatalf("progress = %v, want 累计到 %d", sent, len(payload))
	}
	for i := 1; i < len(sent); i++ {
		if sent[i] < sent[i-1] {
			t.Fatalf("progress 必须单调不减: %v", sent)
		}
	}
	com, err := c.Commit(ctx, "up-1")
	if err != nil || com.State != StateReady || com.Hash != "h2" {
		t.Fatalf("Commit = %+v, err=%v", com, err)
	}
	if err := c.Abort(ctx, "up-1"); err != nil {
		t.Fatalf("Abort: %v", err)
	}
	for _, a := range auth {
		if a != "Bearer secret" {
			t.Fatalf("Authorization = %q, want Bearer secret", a)
		}
	}
}

func TestClientMapsAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/publish/uploads/missing/commit":
			w.WriteHeader(http.StatusUnprocessableEntity)
			w.Write([]byte(`{"error":"missing_required_files","detail":["audio.mp3","cues.json"]}`))
		case "/api/publish/uploads/nojson/commit":
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte("not json"))
		default:
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"state":"ready","hash":"h"}`))
		}
	}))
	defer server.Close()
	c := NewClient(server.URL, "tok")

	_, err := c.Commit(context.Background(), "missing")
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if ae.StatusCode != 422 || ae.Code != CodeMissingRequiredFiles || !reflect.DeepEqual(ae.Detail, []string{"audio.mp3", "cues.json"}) {
		t.Fatalf("APIError = %+v", ae)
	}
	_, err = c.Commit(context.Background(), "nojson")
	if !errors.As(err, &ae) || ae.StatusCode != 401 || ae.Code != "http_error" {
		t.Fatalf("非 JSON 错误应映射为 http_error: %+v err=%v", ae, err)
	}
}
