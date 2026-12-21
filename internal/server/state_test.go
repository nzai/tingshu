package server

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nzai/tingshu/internal/config"
	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/pipeline"
	"github.com/nzai/tingshu/internal/publish"
	"github.com/nzai/tingshu/internal/store"
)

func writeTestFile(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func manifestFixture(t *testing.T) publish.ChapterManifest {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"meta.json":  `{"num":1,"title":"新章","duration_seconds":25}`,
		"audio.mp3":  "NEW-AUDIO",
		"cues.json":  `[{"s":0,"e":1,"t":"新。"}]`,
		"script.txt": "new script",
	} {
		writeTestFile(t, filepath.Join(dir, name), []byte(body))
	}
	m, err := publish.BuildManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func mustServerAPIError(t *testing.T, err error, status int, code string) *publish.APIError {
	t.Helper()
	var ae *publish.APIError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want *publish.APIError", err)
	}
	if ae.StatusCode != status || ae.Code != code {
		t.Fatalf("APIError = %d %q, want %d %q", ae.StatusCode, ae.Code, status, code)
	}
	return ae
}

func TestBeginAbortRollsBack(t *testing.T) {
	m := manifestFixture(t)
	cases := []struct {
		name, author, title, prev string
		hasDir                    bool
	}{
		{"ready", "作者", "书", publish.StateReady, true},
		{"off_shelf", "作者", "书", publish.StateOffShelf, true},
		{"absent", "新作者", "新书", publish.StateAbsent, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, bookDir := testServer(t)
			chDir := filepath.Join(bookDir, "chapters", "01")
			if tc.hasDir {
				writeTestFile(t, filepath.Join(chDir, "audio.mp3"), []byte("OLD-AUDIO"))
				writeTestFile(t, filepath.Join(chDir, "script.txt"), []byte("old script"))
				st := chapterState{Num: 1, State: tc.prev, Hash: "oldhash", UpdatedAt: time.Now()}
				if err := store.Save(s.statePath(tc.author, tc.title, 1), st); err != nil {
					t.Fatal(err)
				}
			}
			sess, err := s.beginUpload(tc.author, tc.title, 1, m)
			if err != nil {
				t.Fatal(err)
			}
			if got := s.effectiveState(tc.author, tc.title, 1); got != publish.StateUploading {
				t.Fatalf("begin 后 state = %q, want uploading", got)
			}
			if _, err := os.Stat(s.stagingDir(sess.UploadID)); err != nil {
				t.Fatalf("暂存目录没建: %v", err)
			}
			if err := s.abortUpload(sess.UploadID); err != nil {
				t.Fatalf("abort: %v", err)
			}
			if got := s.effectiveState(tc.author, tc.title, 1); got != tc.prev {
				t.Fatalf("abort 后 state = %q, want %q", got, tc.prev)
			}
			if tc.prev == publish.StateAbsent {
				if _, err := os.Stat(s.statePath(tc.author, tc.title, 1)); !os.IsNotExist(err) {
					t.Fatalf("absent 不应留下状态文件: %v", err)
				}
			} else {
				st, ok := s.readStateLocked(tc.author, tc.title, 1)
				if !ok || st.State != tc.prev || st.Hash != "oldhash" {
					t.Fatalf("回退状态 = %+v ok=%v", st, ok)
				}
				raw, _ := os.ReadFile(filepath.Join(chDir, "audio.mp3"))
				if string(raw) != "OLD-AUDIO" {
					t.Fatalf("旧音频被破坏: %q", raw)
				}
			}
			if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
				t.Fatalf("session 没删: %v", err)
			}
			if _, err := os.Stat(s.stagingDir(sess.UploadID)); !os.IsNotExist(err) {
				t.Fatalf("暂存目录没删: %v", err)
			}
		})
	}
}

func TestBeginRebeginInvalidatesOldUpload(t *testing.T) {
	s, _, _ := testServer(t)
	m := manifestFixture(t)
	u1, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	u2, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	if u1.UploadID == u2.UploadID {
		t.Fatal("重开应生成新 uploadId")
	}
	st, _ := s.readStateLocked("作者", "书", 1)
	if st.UploadID != u2.UploadID || st.Prev != publish.StateReady {
		t.Fatalf("state = %+v", st)
	}
	if _, err := os.Stat(s.sessionPath(u1.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("旧 session 没清理: %v", err)
	}
	mustServerAPIError(t, s.abortUpload(u1.UploadID), 404, "upload_not_found")
	if got := s.effectiveState("作者", "书", 1); got != publish.StateUploading {
		t.Fatalf("旧 uploadId abort 不应回退新会话: %q", got)
	}
	if err := s.abortUpload(u2.UploadID); err != nil {
		t.Fatal(err)
	}
	if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
		t.Fatalf("abort 后 = %q, want ready", got)
	}
}

func TestConcurrentBeginKeepsOneActiveSession(t *testing.T) {
	s, _, _ := testServer(t)
	m := manifestFixture(t)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.beginUpload("作者", "书", 1, m); err != nil {
				t.Errorf("begin: %v", err)
			}
		}()
	}
	wg.Wait()
	entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "uploads"))
	if len(entries) != 1 {
		t.Fatalf("并发 begin 后只应有一个活动 session，得到 %d", len(entries))
	}
	st, _ := s.readStateLocked("作者", "书", 1)
	if st.State != publish.StateUploading || st.UploadID == "" {
		t.Fatalf("state = %+v", st)
	}
	if err := s.abortUpload(st.UploadID); err != nil {
		t.Fatal(err)
	}
	if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
		t.Fatalf("abort 后 = %q, want ready", got)
	}
}

func TestTimeoutRollbackIdleAndTotal(t *testing.T) {
	m := manifestFixture(t)
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	t.Run("idle", func(t *testing.T) {
		s, _, _ := testServer(t)
		cur := base
		s.now = func() time.Time { return cur }
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		cur = base.Add(10 * time.Minute) // 恰好 10m 不算超时
		if err := s.touchUpload(sess.UploadID); err != nil {
			t.Fatalf("恰好 10m 不应过期: %v", err)
		}
		cur = base.Add(20*time.Minute + time.Second) // 距上次活动 10m1s
		mustServerAPIError(t, s.touchUpload(sess.UploadID), 409, "upload_expired")
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("超时后 state = %q, want ready", got)
		}
	})
	t.Run("total", func(t *testing.T) {
		s, _, _ := testServer(t)
		cur := base
		s.now = func() time.Time { return cur }
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 11; i++ {
			cur = base.Add(time.Duration(i*5) * time.Minute)
			if err := s.touchUpload(sess.UploadID); err != nil {
				t.Fatalf("第 %d 次活动不应过期: %v", i, err)
			}
		}
		cur = base.Add(60*time.Minute + time.Second) // 距上次活动 5m1s，但总时长 >60m
		mustServerAPIError(t, s.touchUpload(sess.UploadID), 409, "upload_expired")
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("总时限超时后 state = %q, want ready", got)
		}
	})
}

func TestRecoverUploadingOnStartup(t *testing.T) {
	dataDir := t.TempDir()
	bookA := filepath.Join(dataDir, "library", "作者", "书A")
	chA := filepath.Join(bookA, "chapters", "01")
	writeTestFile(t, filepath.Join(bookA, "book.json"), []byte(`{"author":"作者","title":"书A","total_seconds":999}`))
	for name, body := range map[string]string{"meta.json": `{"num":1,"duration_seconds":12}`, "audio.mp3": "OLD-A", "cues.json": "[]", "script.txt": "a"} {
		writeTestFile(t, filepath.Join(chA, name), []byte(body))
	}
	bookB := filepath.Join(dataDir, "library", "作者", "书B")
	chB := filepath.Join(bookB, "chapters", "01")
	writeTestFile(t, filepath.Join(bookB, "book.json"), []byte(`{"author":"作者","title":"书B","total_seconds":99}`))
	for name, body := range map[string]string{"meta.json": `{"num":1,"duration_seconds":77}`, "audio.mp3": "OLD-B", "cues.json": "[]", "script.txt": "b"} {
		writeTestFile(t, filepath.Join(chB, name), []byte(body))
	}
	// 残留 uploading：A 原 ready、B 原 off_shelf、C 原 absent
	store.Save(filepath.Join(dataDir, "state", "作者", "书A", "01.json"), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "hA", UploadID: "uA"})
	store.Save(filepath.Join(dataDir, "state", "作者", "书B", "01.json"), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateOffShelf, PrevHash: "hB", UploadID: "uB"})
	store.Save(filepath.Join(dataDir, "state", "作者", "书C", "01.json"), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateAbsent, UploadID: "uC"})
	for _, id := range []string{"uA", "uB", "uC"} {
		store.Save(filepath.Join(dataDir, "uploads", id+".json"), uploadSession{UploadID: id, Author: "作者", Title: "书" + id[1:], Num: 1})
		writeTestFile(t, filepath.Join(dataDir, "staging", id, "audio.mp3"), []byte("partial"))
	}
	cfg := &config.Config{DataDir: dataDir}
	auth, err := NewAuthenticator("tok", dataDir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s := New(cfg, auth, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}}, pipeline.Deps{})
	_ = s
	stA, ok := s.readStateLocked("作者", "书A", 1)
	if !ok || stA.State != publish.StateReady || stA.Hash != "hA" {
		t.Fatalf("A 应回退 ready/hA: %+v", stA)
	}
	stB, ok := s.readStateLocked("作者", "书B", 1)
	if !ok || stB.State != publish.StateOffShelf || stB.Hash != "hB" {
		t.Fatalf("B 应回退 off_shelf/hB: %+v", stB)
	}
	if _, err := os.Stat(s.statePath("作者", "书C", 1)); !os.IsNotExist(err) {
		t.Fatalf("C 应回到 absent 并删状态文件: %v", err)
	}
	var bookAJSON, bookBJSON library.BookJSON
	if !store.Load(filepath.Join(bookA, "book.json"), &bookAJSON) || bookAJSON.TotalSeconds != 12 {
		t.Fatalf("书A 总时长应重算为 12: %+v", bookAJSON)
	}
	if !store.Load(filepath.Join(bookB, "book.json"), &bookBJSON) || bookBJSON.TotalSeconds != 0 {
		t.Fatalf("书B off_shelf 不计入总时长: %+v", bookBJSON)
	}
	if entries, _ := os.ReadDir(filepath.Join(dataDir, "uploads")); len(entries) != 0 {
		t.Fatalf("upload session 没清: %v", entries)
	}
	if entries, _ := os.ReadDir(filepath.Join(dataDir, "staging")); len(entries) != 0 {
		t.Fatalf("staging 没清: %v", entries)
	}
	raw, _ := os.ReadFile(filepath.Join(chA, "audio.mp3"))
	if string(raw) != "OLD-A" {
		t.Fatalf("旧文件被破坏: %q", raw)
	}
}

func TestLegacyStateAndTotalRecompute(t *testing.T) {
	s, _, bookDir := testServer(t) // 造了 作者/书 chapters/01（无状态文件，meta duration=12）
	if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
		t.Fatalf("无状态文件的旧章节应按 ready，得到 %q", got)
	}
	if got := s.effectiveState("作者", "书", 2); got != publish.StateAbsent {
		t.Fatalf("不存在的章 = %q, want absent", got)
	}
	if err := s.recomputeBookTotalLocked("作者", "书"); err != nil {
		t.Fatal(err)
	}
	var b library.BookJSON
	if !store.Load(filepath.Join(bookDir, "book.json"), &b) || b.TotalSeconds != 12 {
		t.Fatalf("旧数据总时长应重算为 12: %+v", b)
	}
}
