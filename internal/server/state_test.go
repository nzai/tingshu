package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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
			retState, err := s.abortUpload(sess.UploadID)
			if err != nil {
				t.Fatalf("abort: %v", err)
			}
			if retState != tc.prev {
				t.Fatalf("abort 返回 state = %q, want %q", retState, tc.prev)
			}
			if got := s.effectiveState(tc.author, tc.title, 1); got != tc.prev {
				t.Fatalf("abort 后 state = %q, want %q", got, tc.prev)
			}
			if tc.prev == publish.StateAbsent {
				st, ok := s.readStateLocked(tc.author, tc.title, 1)
				if !ok || st.State != publish.StateAbsent {
					t.Fatalf("absent 应写 tombstone 状态文件: %+v ok=%v", st, ok)
				}
				// 即使章节目录意外存在，显式 tombstone 也不得回落 legacy ready
				writeTestFile(t, filepath.Join(s.cfg.DataDir, "library", tc.author, tc.title, "chapters", "01", "audio.mp3"), []byte("ORPHAN"))
				if got := s.effectiveState(tc.author, tc.title, 1); got != publish.StateAbsent {
					t.Fatalf("absent tombstone 不得回落 legacy ready: %q", got)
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
	_, err = s.abortUpload(u1.UploadID)
	mustServerAPIError(t, err, 404, "upload_not_found")
	if got := s.effectiveState("作者", "书", 1); got != publish.StateUploading {
		t.Fatalf("旧 uploadId abort 不应回退新会话: %q", got)
	}
	gotState, err := s.abortUpload(u2.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	if gotState != publish.StateReady {
		t.Fatalf("abort 返回 state = %q, want ready", gotState)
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
	gotState, err := s.abortUpload(st.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	if gotState != publish.StateReady {
		t.Fatalf("abort 返回 state = %q, want ready", gotState)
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
		mustServerAPIError(t, s.touchUpload(sess.UploadID), 404, "upload_not_found")
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("超时后 state = %q, want ready", got)
		}
		// 过期后 uploadId 视为不存在
		_, err = s.abortUpload(sess.UploadID)
		mustServerAPIError(t, err, 404, "upload_not_found")
		if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
			t.Fatalf("过期后 session 应已清理: %v", err)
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
		mustServerAPIError(t, s.touchUpload(sess.UploadID), 404, "upload_not_found")
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("总时限超时后 state = %q, want ready", got)
		}
	})
	t.Run("lazy", func(t *testing.T) {
		s, _, _ := testServer(t)
		cur := base
		s.now = func() time.Time { return cur }
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		cur = base.Add(uploadIdleTimeout + time.Second)
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("惰性过期后 state = %q, want ready", got)
		}
		if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
			t.Fatalf("惰性过期应清理 session: %v", err)
		}
		_, err = s.abortUpload(sess.UploadID)
		mustServerAPIError(t, err, 404, "upload_not_found")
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
	// A 的状态记录 Num 故意与文件名 01 不一致，回退必须按文件名定位。
	store.Save(filepath.Join(dataDir, "state", "作者", "书A", "01.json"), chapterState{Num: 2, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "hA", UploadID: "uA"})
	store.Save(filepath.Join(dataDir, "state", "作者", "书B", "01.json"), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateOffShelf, PrevHash: "hB", UploadID: "uB"})
	store.Save(filepath.Join(dataDir, "state", "作者", "书C", "01.json"), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateAbsent, UploadID: "uC"})
	for _, id := range []string{"uA", "uB", "uC"} {
		store.Save(filepath.Join(dataDir, "uploads", id+".json"), uploadSession{UploadID: id, Author: "作者", Title: "书" + id[1:], Num: 1})
		writeTestFile(t, filepath.Join(dataDir, "staging", id, "audio.mp3"), []byte("partial"))
	}
	// uploads 清理只删 *.json，其余文件保留
	writeTestFile(t, filepath.Join(dataDir, "uploads", "keep.txt"), []byte("keep"))
	if err := os.MkdirAll(filepath.Join(dataDir, "uploads", "sub"), 0o755); err != nil {
		t.Fatal(err)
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
	if stA.Num != 1 || stA.Prev != "" || stA.PrevHash != "" || stA.UploadID != "" {
		t.Fatalf("A 回退应清空 prev/prev_hash/upload_id 且 Num=1: %+v", stA)
	}
	if _, err := os.Stat(s.statePath("作者", "书A", 2)); !os.IsNotExist(err) {
		t.Fatalf("不应按 st.Num 写出 02.json: %v", err)
	}
	stB, ok := s.readStateLocked("作者", "书B", 1)
	if !ok || stB.State != publish.StateOffShelf || stB.Hash != "hB" {
		t.Fatalf("B 应回退 off_shelf/hB: %+v", stB)
	}
	if stB.Num != 1 || stB.Prev != "" || stB.PrevHash != "" || stB.UploadID != "" {
		t.Fatalf("B 回退应清空 prev/prev_hash/upload_id: %+v", stB)
	}
	stC, ok := s.readStateLocked("作者", "书C", 1)
	if !ok || stC.State != publish.StateAbsent {
		t.Fatalf("C 应写回 absent tombstone 状态: %+v ok=%v", stC, ok)
	}
	if got := s.effectiveState("作者", "书C", 1); got != publish.StateAbsent {
		t.Fatalf("C absent tombstone 不得回落 legacy ready: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "library", "作者", "书C", "book.json")); !os.IsNotExist(err) {
		t.Fatalf("absent 的 C 不应创建 book.json: %v", err)
	}
	var bookAJSON, bookBJSON library.BookJSON
	if !store.Load(filepath.Join(bookA, "book.json"), &bookAJSON) || bookAJSON.TotalSeconds != 12 {
		t.Fatalf("书A 总时长应重算为 12: %+v", bookAJSON)
	}
	if !store.Load(filepath.Join(bookB, "book.json"), &bookBJSON) || bookBJSON.TotalSeconds != 0 {
		t.Fatalf("书B off_shelf 不计入总时长: %+v", bookBJSON)
	}
	if entries, _ := os.ReadDir(filepath.Join(dataDir, "uploads")); len(entries) != 2 {
		t.Fatalf("uploads 应只留非 json 项: %v", entries)
	} else {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".json") {
				t.Fatalf("upload session 没清: %v", e.Name())
			}
		}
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

func TestRecomputeUsesChapterDirNameAndPreservesBookMeta(t *testing.T) {
	s, _, bookDir := testServer(t)
	// 目录 01 的 meta.Num 写错成 2：状态查询必须按目录名 1，01 是旧数据 ready，应计入 12。
	writeTestFile(t, filepath.Join(bookDir, "chapters", "01", "meta.json"),
		[]byte(`{"num":2,"title":"错号","duration_seconds":12}`))
	// 目录 02 是 off_shelf（时长 99），不计入。
	writeTestFile(t, filepath.Join(bookDir, "chapters", "02", "meta.json"),
		[]byte(`{"num":2,"title":"二","duration_seconds":99}`))
	if err := store.Save(s.statePath("作者", "书", 2), chapterState{Num: 2, State: publish.StateOffShelf, Hash: "h2"}); err != nil {
		t.Fatal(err)
	}
	// 非数字目录名跳过
	writeTestFile(t, filepath.Join(bookDir, "chapters", "junk", "meta.json"),
		[]byte(`{"num":3,"duration_seconds":50}`))
	// book.json 里的书级设置必须保留
	writeTestFile(t, filepath.Join(bookDir, "book.json"),
		[]byte(`{"author":"作者","title":"书","total_seconds":999,"tts":{"engine":"edge","voice":"v1","rate":"+8%"}}`))

	if err := s.recomputeBookTotalLocked("作者", "书"); err != nil {
		t.Fatal(err)
	}
	var b library.BookJSON
	if !store.Load(filepath.Join(bookDir, "book.json"), &b) {
		t.Fatal("book.json 读不回来")
	}
	if b.TotalSeconds != 12 {
		t.Fatalf("total_seconds = %v, want 12", b.TotalSeconds)
	}
	if b.Author != "作者" || b.Title != "书" || b.TTS.Engine != "edge" || b.TTS.Voice != "v1" || b.TTS.Rate != "+8%" {
		t.Fatalf("书级设置被破坏: %+v", b)
	}
}

func TestRecomputeBookMetaParseErrorKeepsFile(t *testing.T) {
	s, _, bookDir := testServer(t)
	path := filepath.Join(bookDir, "book.json")
	bad := []byte(`{"author":"作者","title":"书","tts":`)
	writeTestFile(t, path, bad)
	if err := s.recomputeBookTotalLocked("作者", "书"); err == nil {
		t.Fatal("坏 book.json 应返回错误")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(bad) {
		t.Fatalf("坏 book.json 被覆盖: %q", raw)
	}
}

func TestRollbackDeletesSessionWithInvalidUploadID(t *testing.T) {
	s, _, bookDir := testServer(t)
	const badID = "../evil"
	writeTestFile(t, filepath.Join(bookDir, "chapters", "01", "audio.mp3"), []byte("OLD-AUDIO"))
	if err := store.Save(s.statePath("作者", "书", 1), chapterState{
		Num: 1, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "oldhash", UploadID: badID,
	}); err != nil {
		t.Fatal(err)
	}
	// 会话文件名本身安全，但内容里的 upload_id 非法。
	sessPath := filepath.Join(s.cfg.DataDir, "uploads", "weird.json")
	if err := store.Save(sessPath, uploadSession{
		UploadID: badID, Author: "作者", Title: "书", Num: 1,
	}); err != nil {
		t.Fatal(err)
	}
	// uploads 之外的哨兵文件绝不能被删。
	sentinel := filepath.Join(s.cfg.DataDir, "evil.json")
	writeTestFile(t, sentinel, []byte("keep"))

	sess := uploadSession{
		UploadID: badID, Author: "作者", Title: "书", Num: 1,
		Prev: publish.StateReady, PrevHash: "oldhash",
	}
	if err := s.rollbackSessionLocked(sess, time.Now()); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if _, err := os.Stat(sessPath); !os.IsNotExist(err) {
		t.Fatalf("非法 uploadId 的 session 文件应被删: %v", err)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("uploads 之外的文件被误删: %v", err)
	}
	st, ok := s.readStateLocked("作者", "书", 1)
	if !ok || st.State != publish.StateReady || st.Hash != "oldhash" {
		t.Fatalf("state = %+v ok=%v", st, ok)
	}
	raw, _ := os.ReadFile(filepath.Join(bookDir, "chapters", "01", "audio.mp3"))
	if string(raw) != "OLD-AUDIO" {
		t.Fatalf("旧音频被破坏: %q", raw)
	}
}

func TestAbortPropagatesStateSaveError(t *testing.T) {
	s, _, _ := testServer(t)
	sess, err := s.beginUpload("作者", "书", 1, manifestFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	// 让 store.Save 在 statePath+".tmp" 上失败（该路径是目录）
	if err := os.MkdirAll(s.statePath("作者", "书", 1)+".tmp", 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := s.abortUpload(sess.UploadID); err == nil {
		t.Fatal("状态保存失败应返回错误")
	}
	if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("即使状态保存失败 session 也应删除: %v", err)
	}
	_ = os.RemoveAll(s.statePath("作者", "书", 1) + ".tmp")
}

func TestBeginFailurePreservesOriginalState(t *testing.T) {
	m := manifestFixture(t)
	t.Run("staging failure keeps active session", func(t *testing.T) {
		s, _, _ := testServer(t)
		u1, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		// 把 staging 根换成普通文件，让新会话的 MkdirAll 失败
		if err := os.RemoveAll(filepath.Join(s.cfg.DataDir, "staging")); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(s.cfg.DataDir, "staging"), []byte("block"))
		if _, err := s.beginUpload("作者", "书", 1, m); err == nil {
			t.Fatal("staging 创建失败应报错")
		}
		st, ok := s.readStateLocked("作者", "书", 1)
		if !ok || st.State != publish.StateUploading || st.UploadID != u1.UploadID {
			t.Fatalf("原 uploading 状态被破坏: %+v ok=%v", st, ok)
		}
		var saved uploadSession
		if !store.Load(s.sessionPath(u1.UploadID), &saved) || saved.UploadID != u1.UploadID {
			t.Fatal("旧 session 应仍可用")
		}
		if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "uploads")); len(entries) != 1 {
			t.Fatalf("不应留下新 session: %v", entries)
		}
		// 恢复 staging 根后，旧会话仍可正常 abort 回退
		if err := os.Remove(filepath.Join(s.cfg.DataDir, "staging")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(s.cfg.DataDir, "staging"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := s.abortUpload(u1.UploadID); err != nil {
			t.Fatal(err)
		}
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("abort 后 = %q, want ready", got)
		}
	})
	t.Run("state save failure keeps ready state", func(t *testing.T) {
		s, _, _ := testServer(t)
		if err := store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateReady, Hash: "oldhash"}); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(s.statePath("作者", "书", 1)+".tmp", 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := s.beginUpload("作者", "书", 1, m); err == nil {
			t.Fatal("状态保存失败应报错")
		}
		st, ok := s.readStateLocked("作者", "书", 1)
		if !ok || st.State != publish.StateReady || st.Hash != "oldhash" {
			t.Fatalf("原状态被破坏: %+v ok=%v", st, ok)
		}
		if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "uploads")); len(entries) != 0 {
			t.Fatalf("不应留下 session: %v", entries)
		}
		if entries, err := os.ReadDir(filepath.Join(s.cfg.DataDir, "staging")); err == nil && len(entries) != 0 {
			t.Fatalf("不应留下暂存: %v", entries)
		}
	})
}

func TestRecoverInvalidPrevTreatedAsAbsent(t *testing.T) {
	dataDir := t.TempDir()
	statePath := filepath.Join(dataDir, "state", "作者", "书D", "01.json")
	if err := store.Save(statePath, chapterState{
		Num: 1, State: publish.StateUploading, Prev: "bogus", PrevHash: "h", UploadID: "uD",
	}); err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthenticator("tok", dataDir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s := New(&config.Config{DataDir: dataDir}, auth, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}}, pipeline.Deps{})
	st, ok := s.readStateLocked("作者", "书D", 1)
	if !ok || st.State != publish.StateAbsent {
		t.Fatalf("非法 Prev 应按 absent 写 tombstone: %+v ok=%v", st, ok)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "library", "作者", "书D", "book.json")); !os.IsNotExist(err) {
		t.Fatalf("不存在的书不应创建 book.json: %v", err)
	}
	if s.recoverErr == nil {
		t.Fatal("非法 Prev 应记录恢复错误")
	}
}

func TestEffectiveStateRejectsEmptyOrUnknownState(t *testing.T) {
	cases := []struct {
		name, body string
	}{
		{"empty", `{"num":1,"state":""}`},
		{"unknown", `{"num":1,"state":"bogus"}`},
		{"corrupt", `{bad`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := testServer(t) // chapters/01 存在（旧数据兜底本会 ready）
			writeTestFile(t, s.statePath("作者", "书", 1), []byte(tc.body))
			if got := s.effectiveState("作者", "书", 1); got != publish.StateAbsent {
				t.Fatalf("空/未知/损坏状态应视为 absent，得到 %q", got)
			}
		})
	}
	s, _, _ := testServer(t)
	if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
		t.Fatalf("无状态文件的旧章节应仍按 ready，得到 %q", got)
	}
}

func TestBeginLimitExcludesOwnChapterSession(t *testing.T) {
	s, _, _ := testServer(t)
	m := manifestFixture(t)
	s.maxActiveUploads = 1
	u1, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	// 新章被上限挡掉
	mustServerAPIError(t, func() error {
		_, err := s.beginUpload("新作者", "新书", 1, m)
		return err
	}(), 429, "too_many_uploads")
	// 同章重开不应被自己的旧会话挡住
	u2, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatalf("同章重开被上限挡住: %v", err)
	}
	if u1.UploadID == u2.UploadID {
		t.Fatal("重开应生成新 uploadId")
	}
	if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "uploads")); len(entries) != 1 {
		t.Fatalf("应只剩新会话: %v", entries)
	}
	if _, err := s.abortUpload(u2.UploadID); err != nil {
		t.Fatal(err)
	}
	if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
		t.Fatalf("abort 后 = %q, want ready", got)
	}
}

func TestBeginValidationLeavesStateUnchanged(t *testing.T) {
	s, _, bookDir := testServer(t)
	writeTestFile(t, filepath.Join(bookDir, "chapters", "01", "audio.mp3"), []byte("OLD-AUDIO"))
	if err := store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateReady, Hash: "oldhash"}); err != nil {
		t.Fatal(err)
	}
	m := manifestFixture(t)
	_, err := s.beginUpload("../evil", "书", 1, m)
	mustServerAPIError(t, err, 422, "invalid_path")
	_, err = s.beginUpload("作者", "书", 0, m)
	mustServerAPIError(t, err, 422, "invalid_path")

	bad := m
	bad.Hash = "not-a-hash"
	_, err = s.beginUpload("作者", "书", 1, bad)
	mustServerAPIError(t, err, 422, "invalid_manifest")

	mismatch := m
	mismatch.Hash = strings.Repeat("0", 64)
	_, err = s.beginUpload("作者", "书", 1, mismatch)
	mustServerAPIError(t, err, 422, "invalid_manifest")

	missing := m
	missing.Files = nil
	for _, f := range m.Files {
		if f.Path != "audio.mp3" {
			missing.Files = append(missing.Files, f)
		}
	}
	missing.Hash, _ = publish.ContentHash(missing.Files)
	_, err = s.beginUpload("作者", "书", 1, missing)
	mustServerAPIError(t, err, 422, publish.CodeMissingRequiredFiles)

	s.maxUploadSessionBytes = 1
	_, err = s.beginUpload("作者", "书", 1, m)
	mustServerAPIError(t, err, 413, "chapter_too_large")

	st, ok := s.readStateLocked("作者", "书", 1)
	if !ok || st.State != publish.StateReady || st.Hash != "oldhash" {
		t.Fatalf("失败的 begin 不应改状态: %+v ok=%v", st, ok)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "uploads")); len(entries) != 0 {
		t.Fatalf("失败的 begin 不应留下 session: %v", entries)
	}
	raw, _ := os.ReadFile(filepath.Join(bookDir, "chapters", "01", "audio.mp3"))
	if string(raw) != "OLD-AUDIO" {
		t.Fatalf("旧音频被破坏: %q", raw)
	}
}

func TestRollbackIgnoresRecomputeError(t *testing.T) {
	m := manifestFixture(t)
	t.Run("abort still succeeds with corrupt book.json", func(t *testing.T) {
		s, _, bookDir := testServer(t)
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(bookDir, "book.json"), []byte("{broken"))
		gotState, err := s.abortUpload(sess.UploadID)
		if err != nil {
			t.Fatalf("book.json 重算失败不应让 abort 报错: %v", err)
		}
		if gotState != publish.StateReady {
			t.Fatalf("abort 返回 state = %q, want ready", gotState)
		}
		st, ok := s.readStateLocked("作者", "书", 1)
		if !ok || st.State != publish.StateReady {
			t.Fatalf("state 未回退 ready: %+v ok=%v", st, ok)
		}
		if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
			t.Fatalf("session 应被删: %v", err)
		}
	})
	t.Run("timeout still returns 404 with corrupt book.json", func(t *testing.T) {
		s, _, bookDir := testServer(t)
		cur := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		s.now = func() time.Time { return cur }
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(bookDir, "book.json"), []byte("{broken"))
		cur = cur.Add(uploadIdleTimeout + time.Second)
		mustServerAPIError(t, s.touchUpload(sess.UploadID), 404, "upload_not_found")
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("超时回退后 state = %q, want ready", got)
		}
	})
}

func TestBeginCleanupFailureStillSucceeds(t *testing.T) {
	s, _, _ := testServer(t)
	m := manifestFixture(t)
	// 旧 state 指向 uold；uploads/uold.json 是非空目录，删它必失败。
	if err := store.Save(s.statePath("作者", "书", 1), chapterState{
		Num: 1, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "oldhash", UploadID: "uold",
	}); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "uploads", "uold.json", "child"), []byte("x"))

	sess, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatalf("旧会话清理失败不应让 begin 返回错误: %v", err)
	}
	if sess == nil {
		t.Fatal("清理失败仍应返回新 session")
	}
	st, ok := s.readStateLocked("作者", "书", 1)
	if !ok || st.State != publish.StateUploading || st.UploadID != sess.UploadID {
		t.Fatalf("新状态未持久化: %+v ok=%v", st, ok)
	}
	if _, err := os.Stat(s.sessionPath(sess.UploadID)); err != nil {
		t.Fatalf("新 session 应存在: %v", err)
	}
	_, err = s.abortUpload("uold")
	mustServerAPIError(t, err, 404, "upload_not_found")
	gotState, err := s.abortUpload(sess.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	if gotState != publish.StateReady {
		t.Fatalf("abort 返回 state = %q, want ready", gotState)
	}
}

func TestRollbackNormalizesInvalidPrev(t *testing.T) {
	s, _, _ := testServer(t)
	m := manifestFixture(t)
	sess, err := s.beginUpload("新作者", "新书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	st, ok := s.readStateLocked("新作者", "新书", 1)
	if !ok {
		t.Fatal("缺状态记录")
	}
	st.Prev = "bogus"
	st.PrevHash = "hh"
	if err := store.Save(s.statePath("新作者", "新书", 1), st); err != nil {
		t.Fatal(err)
	}
	var saved uploadSession
	if !store.Load(s.sessionPath(sess.UploadID), &saved) {
		t.Fatal("缺会话记录")
	}
	saved.Prev = "bogus"
	saved.PrevHash = "hh"
	if err := store.Save(s.sessionPath(sess.UploadID), saved); err != nil {
		t.Fatal(err)
	}
	gotState, err := s.abortUpload(sess.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	if gotState != publish.StateAbsent {
		t.Fatalf("abort 返回 state = %q, want absent", gotState)
	}
	st, ok = s.readStateLocked("新作者", "新书", 1)
	if !ok || st.State != publish.StateAbsent {
		t.Fatalf("非法 Prev 应按 absent 写 tombstone: %+v ok=%v", st, ok)
	}
	if got := s.effectiveState("新作者", "新书", 1); got != publish.StateAbsent {
		t.Fatalf("effectiveState = %q, want absent", got)
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "library", "新作者", "新书", "book.json")); !os.IsNotExist(err) {
		t.Fatalf("只剩 absent tombstone 的书不应创建 book.json: %v", err)
	}
}

func TestCorruptSessionDoesNotBlockBegin(t *testing.T) {
	s, _, _ := testServer(t)
	m := manifestFixture(t)
	s.maxActiveUploads = 1
	corrupt := filepath.Join(s.cfg.DataDir, "uploads", "bad.json")
	writeTestFile(t, corrupt, []byte("{broken"))
	sess, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatalf("损坏 session 不应阻断 begin 或占用上限: %v", err)
	}
	if _, err := os.Stat(corrupt); !os.IsNotExist(err) {
		t.Fatalf("损坏 session 应被清理: %v", err)
	}
	gotState, err := s.abortUpload(sess.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	if gotState != publish.StateReady {
		t.Fatalf("abort 返回 state = %q, want ready", gotState)
	}
}

func TestCheckActiveRejectsStaleSession(t *testing.T) {
	m := manifestFixture(t)
	t.Run("state not uploading", func(t *testing.T) {
		s, _, _ := testServer(t)
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		st, ok := s.readStateLocked("作者", "书", 1)
		if !ok {
			t.Fatal("缺状态记录")
		}
		st.State = publish.StateReady
		if err := store.Save(s.statePath("作者", "书", 1), st); err != nil {
			t.Fatal(err)
		}
		mustServerAPIError(t, s.touchUpload(sess.UploadID), 404, "upload_not_found")
		_, err = s.abortUpload(sess.UploadID)
		mustServerAPIError(t, err, 404, "upload_not_found")
	})
	t.Run("session uploadID mismatch", func(t *testing.T) {
		s, _, _ := testServer(t)
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		var saved uploadSession
		if !store.Load(s.sessionPath(sess.UploadID), &saved) {
			t.Fatal("缺会话记录")
		}
		saved.UploadID = "other-id"
		if err := store.Save(s.sessionPath(sess.UploadID), saved); err != nil {
			t.Fatal(err)
		}
		mustServerAPIError(t, s.touchUpload(sess.UploadID), 404, "upload_not_found")
	})
}

func TestEffectiveStateStatErrorDoesNotFallbackLegacyReady(t *testing.T) {
	s, _, _ := testServer(t)
	// 把状态路径的父目录做成普通文件，os.Stat(statePath) 返回 ENOTDIR（非 NotExist）
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "state", "作者", "书"), []byte("not a dir"))
	if got := s.effectiveState("作者", "书", 1); got != publish.StateAbsent {
		t.Fatalf("状态路径 Stat 出错应按 absent，得到 %q", got)
	}
}

func TestRecoverQuarantinesNonCanonicalStateName(t *testing.T) {
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "state", "作者", "书E")
	badPath := filepath.Join(dir, "1.json")
	if err := store.Save(badPath, chapterState{
		Num: 1, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "h", UploadID: "u",
	}); err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthenticator("tok", dataDir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s := New(&config.Config{DataDir: dataDir}, auth, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}}, pipeline.Deps{})
	if s.recoverErr == nil {
		t.Fatal("非规范状态文件名应记录错误")
	}
	if _, err := os.Stat(badPath); !os.IsNotExist(err) {
		t.Fatalf("非规范 uploading 状态文件应被隔离: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".invalid", "1.json")); err != nil {
		t.Fatalf("原非规范文件应隔离到 .invalid/1.json: %v", err)
	}
	// 可解析的非规范记录先按其章号与 Prev 回退写入规范 01.json
	st, ok := s.readStateLocked("作者", "书E", 1)
	if !ok || st.State != publish.StateReady || st.Hash != "h" || st.Num != 1 ||
		st.Prev != "" || st.PrevHash != "" || st.UploadID != "" {
		t.Fatalf("规范状态 = %+v ok=%v", st, ok)
	}
	if got := s.effectiveState("作者", "书E", 1); got != publish.StateReady {
		t.Fatalf("恢复后 state = %q, want ready", got)
	}
}

func TestEffectiveStateExplicitAbsentWithChapterDir(t *testing.T) {
	s, _, _ := testServer(t) // chapters/01 存在，旧数据兜底本会 ready
	if err := store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateAbsent}); err != nil {
		t.Fatal(err)
	}
	if got := s.effectiveState("作者", "书", 1); got != publish.StateAbsent {
		t.Fatalf("显式 absent 状态文件应遮蔽旧章节目录，得到 %q", got)
	}
	// 显式 absent 上再 begin→abort 仍回到 absent
	sess, err := s.beginUpload("作者", "书", 1, manifestFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	gotState, err := s.abortUpload(sess.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	if gotState != publish.StateAbsent {
		t.Fatalf("abort 返回 state = %q, want absent", gotState)
	}
	if got := s.effectiveState("作者", "书", 1); got != publish.StateAbsent {
		t.Fatalf("abort 后 state = %q, want absent", got)
	}
	st, ok := s.readStateLocked("作者", "书", 1)
	if !ok || st.State != publish.StateAbsent {
		t.Fatalf("应保留显式 absent tombstone: %+v ok=%v", st, ok)
	}
}

func TestBeginAbortCorruptOrUnknownStateWritesTombstone(t *testing.T) {
	cases := []struct {
		name, body string
	}{
		{"corrupt", `{bad`},
		{"unknown", `{"num":1,"state":"bogus"}`},
		{"empty", `{"num":1,"state":""}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := testServer(t) // chapters/01 存在
			writeTestFile(t, s.statePath("作者", "书", 1), []byte(tc.body))
			if got := s.effectiveState("作者", "书", 1); got != publish.StateAbsent {
				t.Fatalf("begin 前 state = %q, want absent", got)
			}
			sess, err := s.beginUpload("作者", "书", 1, manifestFixture(t))
			if err != nil {
				t.Fatal(err)
			}
			gotState, err := s.abortUpload(sess.UploadID)
			if err != nil {
				t.Fatal(err)
			}
			if gotState != publish.StateAbsent {
				t.Fatalf("abort 返回 state = %q, want absent", gotState)
			}
			if got := s.effectiveState("作者", "书", 1); got != publish.StateAbsent {
				t.Fatalf("abort 后 effectiveState = %q, want absent（不能回落 legacy ready）", got)
			}
			st, ok := s.readStateLocked("作者", "书", 1)
			if !ok || st.State != publish.StateAbsent {
				t.Fatalf("应写显式 absent tombstone: %+v ok=%v", st, ok)
			}
		})
	}
}

func TestRecoverNonCanonicalPrevWithChapterDir(t *testing.T) {
	t.Run("prev ready recomputes total", func(t *testing.T) {
		dataDir := t.TempDir()
		chDir := filepath.Join(dataDir, "library", "作者", "书R", "chapters", "01")
		writeTestFile(t, filepath.Join(chDir, "meta.json"), []byte(`{"num":1,"duration_seconds":30}`))
		badPath := filepath.Join(dataDir, "state", "作者", "书R", "1.json")
		if err := store.Save(badPath, chapterState{
			Num: 1, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "hR", UploadID: "uR",
		}); err != nil {
			t.Fatal(err)
		}
		auth, err := NewAuthenticator("tok", dataDir, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		s := New(&config.Config{DataDir: dataDir}, auth, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}}, pipeline.Deps{})
		if got := s.effectiveState("作者", "书R", 1); got != publish.StateReady {
			t.Fatalf("应按 ready，得到 %q", got)
		}
		st, ok := s.readStateLocked("作者", "书R", 1)
		if !ok || st.State != publish.StateReady || st.Hash != "hR" || st.Num != 1 ||
			st.Prev != "" || st.PrevHash != "" || st.UploadID != "" {
			t.Fatalf("规范状态 = %+v ok=%v", st, ok)
		}
		if _, err := os.Stat(badPath); !os.IsNotExist(err) {
			t.Fatalf("原非规范文件应被隔离: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dataDir, "state", "作者", "书R", ".invalid", "1.json")); err != nil {
			t.Fatalf("原非规范文件应移入 .invalid/1.json: %v", err)
		}
		var b library.BookJSON
		if !store.Load(filepath.Join(dataDir, "library", "作者", "书R", "book.json"), &b) || b.TotalSeconds != 30 {
			t.Fatalf("ready 章总时长应重算为 30: %+v", b)
		}
	})
	t.Run("prev off_shelf", func(t *testing.T) {
		dataDir := t.TempDir()
		chDir := filepath.Join(dataDir, "library", "作者", "书F", "chapters", "01")
		writeTestFile(t, filepath.Join(chDir, "meta.json"), []byte(`{"num":1,"duration_seconds":30}`))
		badPath := filepath.Join(dataDir, "state", "作者", "书F", "1.json")
		if err := store.Save(badPath, chapterState{
			Num: 1, State: publish.StateUploading, Prev: publish.StateOffShelf, PrevHash: "hF", UploadID: "uF",
		}); err != nil {
			t.Fatal(err)
		}
		auth, err := NewAuthenticator("tok", dataDir, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		s := New(&config.Config{DataDir: dataDir}, auth, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}}, pipeline.Deps{})
		if got := s.effectiveState("作者", "书F", 1); got != publish.StateOffShelf {
			t.Fatalf("非规范记录应回退为 off_shelf，得到 %q（不能是 legacy ready）", got)
		}
		if _, err := os.Stat(badPath); !os.IsNotExist(err) {
			t.Fatalf("原非规范文件应被隔离: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dataDir, "state", "作者", "书F", ".invalid", "1.json")); err != nil {
			t.Fatalf("原非规范文件应移入 .invalid/1.json: %v", err)
		}
		st, ok := s.readStateLocked("作者", "书F", 1)
		if !ok || st.State != publish.StateOffShelf || st.Hash != "hF" || st.Num != 1 ||
			st.Prev != "" || st.PrevHash != "" || st.UploadID != "" {
			t.Fatalf("规范状态 = %+v ok=%v", st, ok)
		}
		var b library.BookJSON
		if !store.Load(filepath.Join(dataDir, "library", "作者", "书F", "book.json"), &b) || b.TotalSeconds != 0 {
			t.Fatalf("off_shelf 章不计入总时长: %+v", b)
		}
	})
	t.Run("prev absent writes tombstone", func(t *testing.T) {
		dataDir := t.TempDir()
		chDir := filepath.Join(dataDir, "library", "作者", "书G", "chapters", "01")
		writeTestFile(t, filepath.Join(chDir, "meta.json"), []byte(`{"num":1,"duration_seconds":30}`))
		badPath := filepath.Join(dataDir, "state", "作者", "书G", "001.json")
		if err := store.Save(badPath, chapterState{
			Num: 1, State: publish.StateUploading, Prev: publish.StateAbsent, UploadID: "uG",
		}); err != nil {
			t.Fatal(err)
		}
		auth, err := NewAuthenticator("tok", dataDir, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		s := New(&config.Config{DataDir: dataDir}, auth, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}}, pipeline.Deps{})
		if got := s.effectiveState("作者", "书G", 1); got != publish.StateAbsent {
			t.Fatalf("Prev=absent 应按 absent，得到 %q", got)
		}
		st, ok := s.readStateLocked("作者", "书G", 1)
		if !ok || st.State != publish.StateAbsent {
			t.Fatalf("应写规范 absent tombstone: %+v ok=%v", st, ok)
		}
		if _, err := os.Stat(filepath.Join(dataDir, "state", "作者", "书G", ".invalid", "001.json")); err != nil {
			t.Fatalf("原非规范文件应移入 .invalid/001.json: %v", err)
		}
	})
}

func TestRecoverUnparseableStateNameOnlyQuarantined(t *testing.T) {
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "state", "作者", "书H")
	badPath := filepath.Join(dir, "abc.json")
	if err := store.Save(badPath, chapterState{
		Num: 1, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "h", UploadID: "u",
	}); err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthenticator("tok", dataDir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s := New(&config.Config{DataDir: dataDir}, auth, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}}, pipeline.Deps{})
	if s.recoverErr == nil {
		t.Fatal("无法解析的状态文件名应记录错误")
	}
	if _, err := os.Stat(badPath); !os.IsNotExist(err) {
		t.Fatalf("无法解析的文件名应被隔离: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".invalid", "abc.json")); err != nil {
		t.Fatalf("应隔离到 .invalid/abc.json: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil {
		t.Fatal(err)
	} else {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".json") {
				t.Fatalf("无法解析的不应留下 .json 状态: %v", e.Name())
			}
		}
	}
	if got := s.effectiveState("作者", "书H", 1); got != publish.StateAbsent {
		t.Fatalf("隔离后 state = %q, want absent", got)
	}
}

func TestExpireCorruptSessionRollsBackState(t *testing.T) {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name, prev, wantState string
		wantTotal             float64
	}{
		{"ready", publish.StateReady, publish.StateReady, 12},
		{"off_shelf", publish.StateOffShelf, publish.StateOffShelf, 0},
		{"absent", publish.StateAbsent, publish.StateAbsent, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, bookDir := testServer(t) // chapters/01 存在，meta duration=12
			s.now = func() time.Time { return base }
			corrupt := filepath.Join(s.cfg.DataDir, "uploads", "up1.json")
			writeTestFile(t, corrupt, []byte("{broken"))
			writeTestFile(t, filepath.Join(s.cfg.DataDir, "staging", "up1", "audio.mp3"), []byte("partial"))
			if err := store.Save(s.statePath("作者", "书", 1), chapterState{
				Num: 1, State: publish.StateUploading, Prev: tc.prev, PrevHash: "h1", UploadID: "up1",
			}); err != nil {
				t.Fatal(err)
			}
			if got := s.effectiveState("作者", "书", 1); got != tc.wantState {
				t.Fatalf("损坏 session 应回退为 %q，得到 %q", tc.wantState, got)
			}
			if _, err := os.Stat(corrupt); !os.IsNotExist(err) {
				t.Fatalf("损坏 session 应删除: %v", err)
			}
			if _, err := os.Stat(s.stagingDir("up1")); !os.IsNotExist(err) {
				t.Fatalf("残留暂存应删除: %v", err)
			}
			st, ok := s.readStateLocked("作者", "书", 1)
			if !ok || st.State != tc.wantState || st.Prev != "" || st.PrevHash != "" || st.UploadID != "" {
				t.Fatalf("回退状态 = %+v ok=%v", st, ok)
			}
			wantHash := "h1"
			if tc.wantState == publish.StateAbsent {
				wantHash = ""
			}
			if st.Hash != wantHash {
				t.Fatalf("hash = %q, want %q", st.Hash, wantHash)
			}
			var b library.BookJSON
			if !store.Load(filepath.Join(bookDir, "book.json"), &b) || b.TotalSeconds != tc.wantTotal {
				t.Fatalf("book.json 总时长 = %+v, want %v", b, tc.wantTotal)
			}
			_, err := s.abortUpload("up1")
			mustServerAPIError(t, err, 404, "upload_not_found")
		})
	}
}

func TestRollbackOnlyWhenStateUploading(t *testing.T) {
	s, _, _ := testServer(t)
	sess := uploadSession{
		UploadID: "uid1", Author: "作者", Title: "书", Num: 1,
		Prev: publish.StateAbsent, PrevHash: "",
	}
	if err := store.Save(s.sessionPath("uid1"), sess); err != nil {
		t.Fatal(err)
	}
	// 状态不是 uploading（防御性条件），即便 UploadID 相同也不得回退
	if err := store.Save(s.statePath("作者", "书", 1), chapterState{
		Num: 1, State: publish.StateReady, Hash: "oldhash", UploadID: "uid1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.rollbackSessionLocked(sess, time.Now()); err != nil {
		t.Fatal(err)
	}
	st, ok := s.readStateLocked("作者", "书", 1)
	if !ok || st.State != publish.StateReady || st.Hash != "oldhash" {
		t.Fatalf("非 uploading 状态不应被回退: %+v ok=%v", st, ok)
	}
}

func TestRecoverNonCanonicalDoesNotOverwriteCanonical(t *testing.T) {
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "state", "作者", "书I")
	chDir := filepath.Join(dataDir, "library", "作者", "书I", "chapters", "01")
	writeTestFile(t, filepath.Join(chDir, "meta.json"), []byte(`{"num":1,"duration_seconds":30}`))
	updated := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	canonical := filepath.Join(dir, "01.json")
	if err := store.Save(canonical, chapterState{
		Num: 1, State: publish.StateOffShelf, Hash: "hcanon", UpdatedAt: updated,
	}); err != nil {
		t.Fatal(err)
	}
	badPath := filepath.Join(dir, "1.json")
	if err := store.Save(badPath, chapterState{
		Num: 1, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "hbad", UploadID: "u",
	}); err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthenticator("tok", dataDir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s := New(&config.Config{DataDir: dataDir}, auth, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}}, pipeline.Deps{})
	if s.recoverErr == nil {
		t.Fatal("非规范状态文件应记录错误")
	}
	st, ok := s.readStateLocked("作者", "书I", 1)
	if !ok || st.State != publish.StateOffShelf || st.Hash != "hcanon" || !st.UpdatedAt.Equal(updated) {
		t.Fatalf("规范状态应原样保留（不被非规范覆盖）: %+v ok=%v", st, ok)
	}
	if got := s.effectiveState("作者", "书I", 1); got != publish.StateOffShelf {
		t.Fatalf("effectiveState = %q, want off_shelf", got)
	}
	if _, err := os.Stat(badPath); !os.IsNotExist(err) {
		t.Fatalf("非规范原文件应被隔离: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".invalid", "1.json")); err != nil {
		t.Fatalf("非规范原文件应移入 .invalid/1.json: %v", err)
	}
}

func TestRecoverNonCanonicalWriteFailureKeepsOriginal(t *testing.T) {
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "state", "作者", "书J")
	badPath := filepath.Join(dir, "1.json")
	if err := store.Save(badPath, chapterState{
		Num: 1, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "h", UploadID: "u",
	}); err != nil {
		t.Fatal(err)
	}
	// 让规范 01.json 的写入失败：store.Save 先写 01.json.tmp，这里把它做成目录。
	if err := os.MkdirAll(filepath.Join(dir, "01.json.tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthenticator("tok", dataDir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s := New(&config.Config{DataDir: dataDir}, auth, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}}, pipeline.Deps{})
	if s.recoverErr == nil {
		t.Fatal("规范写入失败应记录错误")
	}
	if _, err := os.Stat(badPath); err != nil {
		t.Fatalf("规范写入失败时非规范原文件应保留: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".invalid", "1.json")); !os.IsNotExist(err) {
		t.Fatalf("规范写入失败时不应隔离原文件: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "01.json")); !os.IsNotExist(err) {
		t.Fatalf("规范文件不应存在: %v", err)
	}
}

func TestRecoverNonUploadingNonCanonicalMigrates(t *testing.T) {
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "state", "作者", "书K")
	chDir := filepath.Join(dataDir, "library", "作者", "书K", "chapters", "01")
	writeTestFile(t, filepath.Join(chDir, "meta.json"), []byte(`{"num":1,"duration_seconds":20}`))
	badPath := filepath.Join(dir, "1.json")
	if err := store.Save(badPath, chapterState{
		Num: 1, State: publish.StateOffShelf, Hash: "hk",
	}); err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthenticator("tok", dataDir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s := New(&config.Config{DataDir: dataDir}, auth, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}}, pipeline.Deps{})
	if s.recoverErr == nil {
		t.Fatal("非规范状态文件应记录错误")
	}
	st, ok := s.readStateLocked("作者", "书K", 1)
	if !ok || st.State != publish.StateOffShelf || st.Hash != "hk" || st.Num != 1 {
		t.Fatalf("非 uploading 非规范状态应写回规范 off_shelf: %+v ok=%v", st, ok)
	}
	if got := s.effectiveState("作者", "书K", 1); got != publish.StateOffShelf {
		t.Fatalf("effectiveState = %q, want off_shelf（不能回落 legacy ready）", got)
	}
	if _, err := os.Stat(badPath); !os.IsNotExist(err) {
		t.Fatalf("非规范原文件应被隔离: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".invalid", "1.json")); err != nil {
		t.Fatalf("非规范原文件应移入 .invalid/1.json: %v", err)
	}
	var b library.BookJSON
	if !store.Load(filepath.Join(dataDir, "library", "作者", "书K", "book.json"), &b) || b.TotalSeconds != 0 {
		t.Fatalf("off_shelf 不计入总时长且应重算 book.json: %+v", b)
	}
}

func TestOrphanRollbackNonCanonicalState(t *testing.T) {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	t.Run("canonical absent migrates then quarantines", func(t *testing.T) {
		s, _, _ := testServer(t)
		s.now = func() time.Time { return base }
		dir := filepath.Join(s.cfg.DataDir, "state", "作者", "书")
		badPath := filepath.Join(dir, "1.json")
		if err := store.Save(badPath, chapterState{
			Num: 1, State: publish.StateUploading, Prev: publish.StateOffShelf, PrevHash: "h1", UploadID: "orphan1",
		}); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(s.cfg.DataDir, "uploads", "orphan1.json"), []byte("{broken"))
		writeTestFile(t, filepath.Join(s.cfg.DataDir, "staging", "orphan1", "audio.mp3"), []byte("partial"))
		if got := s.effectiveState("作者", "书", 1); got != publish.StateOffShelf {
			t.Fatalf("孤儿回退应写规范 off_shelf，得到 %q", got)
		}
		st, ok := s.readStateLocked("作者", "书", 1)
		if !ok || st.State != publish.StateOffShelf || st.Hash != "h1" || st.Num != 1 ||
			st.Prev != "" || st.PrevHash != "" || st.UploadID != "" {
			t.Fatalf("规范状态 = %+v ok=%v", st, ok)
		}
		if _, err := os.Stat(badPath); !os.IsNotExist(err) {
			t.Fatalf("非规范原文件应被隔离: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, ".invalid", "1.json")); err != nil {
			t.Fatalf("非规范原文件应移入 .invalid/1.json: %v", err)
		}
		if _, err := os.Stat(s.stagingDir("orphan1")); !os.IsNotExist(err) {
			t.Fatalf("损坏会话暂存应删除: %v", err)
		}
	})
	t.Run("canonical wins over noncanonical", func(t *testing.T) {
		s, _, _ := testServer(t)
		s.now = func() time.Time { return base }
		dir := filepath.Join(s.cfg.DataDir, "state", "作者", "书")
		if err := store.Save(s.statePath("作者", "书", 1), chapterState{
			Num: 1, State: publish.StateOffShelf, Hash: "hcanon",
		}); err != nil {
			t.Fatal(err)
		}
		badPath := filepath.Join(dir, "1.json")
		if err := store.Save(badPath, chapterState{
			Num: 1, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "hbad", UploadID: "orphan2",
		}); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(s.cfg.DataDir, "uploads", "orphan2.json"), []byte("{broken"))
		if got := s.effectiveState("作者", "书", 1); got != publish.StateOffShelf {
			t.Fatalf("规范优先，effectiveState = %q, want off_shelf", got)
		}
		st, ok := s.readStateLocked("作者", "书", 1)
		if !ok || st.State != publish.StateOffShelf || st.Hash != "hcanon" {
			t.Fatalf("规范状态应保留: %+v ok=%v", st, ok)
		}
		if _, err := os.Stat(filepath.Join(dir, ".invalid", "1.json")); err != nil {
			t.Fatalf("非规范原文件应移入 .invalid/1.json: %v", err)
		}
	})
}
