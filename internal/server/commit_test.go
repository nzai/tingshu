package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/publish"
	"github.com/nzai/tingshu/internal/store"
)

func manifestDirFixture(t *testing.T) (publish.ChapterManifest, string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"meta.json":    `{"num":1,"title":"新章","duration_seconds":25}`,
		"audio.mp3":    "NEW-AUDIO",
		"cues.json":    `[{"s":0,"e":1,"t":"新。"}]`,
		"script.txt":   "new script",
		"fig-p1-1.png": "NEW-FIG",
	} {
		writeTestFile(t, filepath.Join(dir, name), []byte(body))
	}
	m, err := publish.BuildManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	return m, dir
}

func stageAll(t *testing.T, s *Server, uploadID string, m publish.ChapterManifest, srcDir string) {
	t.Helper()
	for _, e := range m.Files {
		f, err := os.Open(filepath.Join(srcDir, e.Path))
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.stageUploadFile(uploadID, e.Path, e.SHA256, f)
		f.Close()
		if err != nil {
			t.Fatalf("stage %s: %v", e.Path, err)
		}
	}
}

func TestCommitReplacesAtomicallyAndRecomputesTotal(t *testing.T) {
	s, _, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("OLD-AUDIO"))
	writeTestFile(t, filepath.Join(ch1, "script.txt"), []byte("old script"))
	writeTestFile(t, filepath.Join(ch1, "old-only.txt"), []byte("OLD-ONLY"))
	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateReady, Hash: "oldhash"})
	// 第 2 章 ready、时长 5；第 3 章 off_shelf、时长 99
	ch2 := filepath.Join(bookDir, "chapters", "02")
	writeTestFile(t, filepath.Join(ch2, "meta.json"), []byte(`{"num":2,"duration_seconds":5}`))
	ch3 := filepath.Join(bookDir, "chapters", "03")
	writeTestFile(t, filepath.Join(ch3, "meta.json"), []byte(`{"num":3,"duration_seconds":99}`))
	store.Save(s.statePath("作者", "书", 3), chapterState{Num: 3, State: publish.StateOffShelf, Hash: "h3"})

	m, srcDir := manifestDirFixture(t)
	sess, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	stageAll(t, s, sess.UploadID, m, srcDir)
	resp, err := s.commitUpload(sess.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	if resp.State != publish.StateReady || resp.Hash != m.Hash {
		t.Fatalf("commit resp = %+v", resp)
	}
	st, _ := s.readStateLocked("作者", "书", 1)
	if st.State != publish.StateReady || st.Hash != m.Hash || st.Prev != "" || st.UploadID != "" {
		t.Fatalf("state = %+v", st)
	}
	if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "NEW-AUDIO" {
		t.Fatalf("新音频没替换进去: %q", raw)
	}
	if _, err := os.Stat(filepath.Join(ch1, "old-only.txt")); !os.IsNotExist(err) {
		t.Fatalf("旧文件应随目录整体替换消失: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ch1, "fig-p1-1.png")); err != nil {
		t.Fatalf("可选图应写入: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(bookDir, "chapters")); len(entries) != 3 {
		t.Fatalf("章节目录数量不对: %v", entries)
	}
	if _, err := os.Stat(s.stagingDir(sess.UploadID) + ".old"); !os.IsNotExist(err) {
		t.Fatalf("备份目录没删: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "staging")); len(entries) != 0 {
		t.Fatalf("staging 残留: %v", entries)
	}
	var b library.BookJSON
	if !store.Load(filepath.Join(bookDir, "book.json"), &b) || b.TotalSeconds != 30 {
		t.Fatalf("总时长 = %v, want 25+5=30（排除 off_shelf 99）", b.TotalSeconds)
	}
	if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("session 没删")
	}

	// 新书：begin + stage + commit 创建 book.json
	m2, src2 := manifestDirFixture(t)
	sess2, err := s.beginUpload("新作者", "新书", 1, m2)
	if err != nil {
		t.Fatal(err)
	}
	stageAll(t, s, sess2.UploadID, m2, src2)
	if _, err := s.commitUpload(sess2.UploadID); err != nil {
		t.Fatal(err)
	}
	var nb library.BookJSON
	if !store.Load(s.bookJSONPath("新作者", "新书"), &nb) || nb.Author != "新作者" || nb.Title != "新书" || nb.TotalSeconds != 25 {
		t.Fatalf("新书 book.json = %+v", nb)
	}
}

func TestCommitFailureRollsBackAndPreservesOldFiles(t *testing.T) {
	checkOldIntact := func(t *testing.T, s *Server, bookDir, ch1 string) {
		t.Helper()
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("失败后 state = %q, want ready", got)
		}
		st, _ := s.readStateLocked("作者", "书", 1)
		if st.Hash != "oldhash" {
			t.Fatalf("回退 hash = %q, want oldhash", st.Hash)
		}
		if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "OLD-AUDIO" {
			t.Fatalf("旧音频被破坏: %q", raw)
		}
		if _, err := os.Stat(filepath.Join(ch1, "old-only.txt")); err != nil {
			t.Fatalf("旧文件不应被动: %v", err)
		}
		if entries, _ := os.ReadDir(filepath.Join(bookDir, "chapters")); len(entries) != 1 {
			t.Fatalf("不应留备份目录: %v", entries)
		}
	}
	prepare := func(t *testing.T) (*Server, string, string) {
		t.Helper()
		s, _, bookDir := testServer(t)
		ch1 := filepath.Join(bookDir, "chapters", "01")
		writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("OLD-AUDIO"))
		writeTestFile(t, filepath.Join(ch1, "script.txt"), []byte("old script"))
		writeTestFile(t, filepath.Join(ch1, "old-only.txt"), []byte("OLD-ONLY"))
		store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateReady, Hash: "oldhash"})
		return s, bookDir, ch1
	}
	t.Run("missing_required_staged", func(t *testing.T) {
		s, bookDir, ch1 := prepare(t)
		m, src := manifestDirFixture(t)
		sess, _ := s.beginUpload("作者", "书", 1, m)
		for _, e := range m.Files {
			if e.Path == "audio.mp3" {
				continue
			}
			f, _ := os.Open(filepath.Join(src, e.Path))
			if _, err := s.stageUploadFile(sess.UploadID, e.Path, e.SHA256, f); err != nil {
				t.Fatal(err)
			}
			f.Close()
		}
		_, err := s.commitUpload(sess.UploadID)
		ae := mustServerAPIError(t, err, 422, publish.CodeMissingRequiredFiles)
		if len(ae.Detail) != 1 || ae.Detail[0] != "audio.mp3" {
			t.Fatalf("detail = %v", ae.Detail)
		}
		checkOldIntact(t, s, bookDir, ch1)
		if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
			t.Fatal("失败后 session 应清理")
		}
	})
	t.Run("tampered_hash", func(t *testing.T) {
		s, bookDir, ch1 := prepare(t)
		m, src := manifestDirFixture(t)
		sess, _ := s.beginUpload("作者", "书", 1, m)
		stageAll(t, s, sess.UploadID, m, src)
		writeTestFile(t, filepath.Join(s.stagingDir(sess.UploadID), "audio.mp3"), []byte("TAMPERED!"))
		_, err := s.commitUpload(sess.UploadID)
		ae := mustServerAPIError(t, err, 422, "hash_mismatch")
		if len(ae.Detail) != 1 || ae.Detail[0] != "audio.mp3" {
			t.Fatalf("detail = %v", ae.Detail)
		}
		checkOldIntact(t, s, bookDir, ch1)
	})
	t.Run("size_mismatch", func(t *testing.T) {
		s, bookDir, ch1 := prepare(t)
		m, src := manifestDirFixture(t)
		sess, _ := s.beginUpload("作者", "书", 1, m)
		stageAll(t, s, sess.UploadID, m, src)
		writeTestFile(t, filepath.Join(s.stagingDir(sess.UploadID), "cues.json"), []byte("x"))
		_, err := s.commitUpload(sess.UploadID)
		ae := mustServerAPIError(t, err, 422, "size_mismatch")
		if len(ae.Detail) != 1 || ae.Detail[0] != "cues.json" {
			t.Fatalf("detail = %v", ae.Detail)
		}
		checkOldIntact(t, s, bookDir, ch1)
	})
	t.Run("book_meta_corrupt", func(t *testing.T) {
		s, bookDir, ch1 := prepare(t)
		writeTestFile(t, filepath.Join(bookDir, "book.json"), []byte("{not json"))
		m, src := manifestDirFixture(t)
		sess, _ := s.beginUpload("作者", "书", 1, m)
		stageAll(t, s, sess.UploadID, m, src)
		_, err := s.commitUpload(sess.UploadID)
		mustServerAPIError(t, err, 500, "book_meta")
		checkOldIntact(t, s, bookDir, ch1)
		if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
			t.Fatal("失败后 session 应清理")
		}
	})
	t.Run("stale_upload", func(t *testing.T) {
		s, _, _ := prepare(t)
		m, _ := manifestDirFixture(t)
		u1, _ := s.beginUpload("作者", "书", 1, m)
		u2, _ := s.beginUpload("作者", "书", 1, m)
		mustServerAPIError(t, func() error { _, err := s.commitUpload(u1.UploadID); return err }(), 404, "upload_not_found")
		st, _ := s.readStateLocked("作者", "书", 1)
		if st.State != publish.StateUploading || st.UploadID != u2.UploadID {
			t.Fatalf("旧 commit 不应影响新会话: %+v", st)
		}
	})
	t.Run("begin_rejects_incomplete_and_bad_hash", func(t *testing.T) {
		s, _, _ := prepare(t)
		m, _ := manifestDirFixture(t)
		bad := m
		bad.Files = m.Files[1:] // 去掉 audio.mp3（按 BuildManifest 排序后第一个是 audio.mp3）
		_, err := s.beginUpload("作者", "书", 1, bad)
		mustServerAPIError(t, err, 422, publish.CodeMissingRequiredFiles)
		bad2 := m
		bad2.Hash = "x"
		_, err = s.beginUpload("作者", "书", 1, bad2)
		mustServerAPIError(t, err, 422, "invalid_manifest")
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("begin 校验失败不应改状态: %q", got)
		}
	})
	t.Run("limits", func(t *testing.T) {
		s, _, _ := prepare(t)
		m, _ := manifestDirFixture(t)
		s.maxUploadSessionBytes = 3
		_, err := s.beginUpload("作者", "书", 1, m)
		mustServerAPIError(t, err, 413, "chapter_too_large")
		s.maxUploadSessionBytes = 1 << 20
		s.maxActiveUploads = 1
		if _, err := s.beginUpload("作者", "书", 1, m); err != nil {
			t.Fatal(err)
		}
		_, err = s.beginUpload("新作者", "新书", 1, m)
		mustServerAPIError(t, err, 429, "too_many_uploads")
	})
}

func TestStageRejectsBadPathAndBadHash(t *testing.T) {
	s, _, _ := testServer(t)
	m, _ := manifestDirFixture(t)
	sess, _ := s.beginUpload("作者", "书", 1, m)
	shaAudio := ""
	for _, e := range m.Files {
		if e.Path == "audio.mp3" {
			shaAudio = e.SHA256
		}
	}
	_, err := s.stageUploadFile(sess.UploadID, "../meta.json", strings.Repeat("0", 64), strings.NewReader("x"))
	mustServerAPIError(t, err, 422, "invalid_path")
	_, err = s.stageUploadFile(sess.UploadID, "done.json", strings.Repeat("0", 64), strings.NewReader("x"))
	mustServerAPIError(t, err, 422, "invalid_path")
	_, err = s.stageUploadFile(sess.UploadID, "audio.mp3", "nothex", strings.NewReader("NEW-AUDIO"))
	mustServerAPIError(t, err, 422, "invalid_sha256")
	_, err = s.stageUploadFile(sess.UploadID, "align.json", strings.Repeat("0", 64), strings.NewReader("x"))
	mustServerAPIError(t, err, 422, "file_not_in_manifest")
	_, err = s.stageUploadFile(sess.UploadID, "audio.mp3", shaAudio, strings.NewReader("WRONG-AUD"))
	mustServerAPIError(t, err, 422, "hash_mismatch")
	_, err = s.stageUploadFile(sess.UploadID, "audio.mp3", strings.Repeat("0", 64), strings.NewReader("NEW-AUDIO"))
	mustServerAPIError(t, err, 422, "manifest_mismatch")
	s.maxUploadFileBytes = 3
	_, err = s.stageUploadFile(sess.UploadID, "audio.mp3", shaAudio, strings.NewReader("NEW-AUDIO"))
	mustServerAPIError(t, err, 413, "file_too_large")
	entries, _ := os.ReadDir(s.stagingDir(sess.UploadID))
	if len(entries) != 0 {
		t.Fatalf("失败上传不应留文件: %v", entries)
	}
}

func TestCommitSuccessWithRequiredFilesOnly(t *testing.T) {
	s, _, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	writeTestFile(t, filepath.Join(ch1, "old-optional.png"), []byte("OLD"))
	src := t.TempDir()
	for name, body := range map[string]string{"meta.json": `{"num":1,"duration_seconds":25}`, "audio.mp3": "NEW-AUDIO", "cues.json": "[]", "script.txt": "new script"} {
		writeTestFile(t, filepath.Join(src, name), []byte(body))
	}
	m, err := publish.BuildManifest(src) // 只含四个必需文件
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	stageAll(t, s, sess.UploadID, m, src)
	if _, err := s.commitUpload(sess.UploadID); err != nil {
		t.Fatalf("缺可选文件也应能 commit: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ch1, "old-optional.png")); !os.IsNotExist(err) {
		t.Fatal("旧可选文件应随目录替换消失")
	}
}

func TestCommitReplaceFailureRestoresOriginal(t *testing.T) {
	prepare := func(t *testing.T) (*Server, string, string) {
		t.Helper()
		s, _, bookDir := testServer(t)
		ch1 := filepath.Join(bookDir, "chapters", "01")
		writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("OLD-AUDIO"))
		writeTestFile(t, filepath.Join(ch1, "script.txt"), []byte("old script"))
		store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateReady, Hash: "oldhash"})
		m, src := manifestDirFixture(t)
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		stageAll(t, s, sess.UploadID, m, src)
		return s, ch1, sess.UploadID
	}
	checkRestored := func(t *testing.T, s *Server, ch1, uploadID string) {
		t.Helper()
		st, _ := s.readStateLocked("作者", "书", 1)
		if st.State != publish.StateReady || st.Hash != "oldhash" {
			t.Fatalf("回退状态 = %+v", st)
		}
		if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "OLD-AUDIO" {
			t.Fatalf("旧音频被破坏: %q", raw)
		}
		if _, err := os.Stat(filepath.Join(ch1, "fig-p1-1.png")); !os.IsNotExist(err) {
			t.Fatalf("新文件不应留下: %v", err)
		}
		if _, err := os.Stat(s.sessionPath(uploadID)); !os.IsNotExist(err) {
			t.Fatal("session 没清理")
		}
		if _, err := os.Stat(s.stagingDir(uploadID)); !os.IsNotExist(err) {
			t.Fatal("staging 没清理")
		}
		if _, err := os.Stat(s.stagingDir(uploadID) + ".old"); !os.IsNotExist(err) {
			t.Fatal("备份没清理")
		}
		if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "staging")); len(entries) != 0 {
			t.Fatalf("staging 根残留: %v", entries)
		}
	}
	t.Run("rename_target_to_backup", func(t *testing.T) {
		s, ch1, id := prepare(t)
		s.renameFn = func(old, new string) error {
			if new == s.stagingDir(id)+".old" {
				return errors.New("injected rename failure")
			}
			return os.Rename(old, new)
		}
		_, err := s.commitUpload(id)
		mustServerAPIError(t, err, 500, "replace_failed")
		checkRestored(t, s, ch1, id)
	})
	t.Run("rename_staging_to_target", func(t *testing.T) {
		s, ch1, id := prepare(t)
		s.renameFn = func(old, new string) error {
			if old == s.stagingDir(id) && new == ch1 {
				return errors.New("injected rename failure")
			}
			return os.Rename(old, new)
		}
		_, err := s.commitUpload(id)
		mustServerAPIError(t, err, 500, "replace_failed")
		checkRestored(t, s, ch1, id)
	})
	t.Run("save_ready", func(t *testing.T) {
		s, ch1, id := prepare(t)
		readySaves := 0
		s.saveStateFn = func(path string, st chapterState) error {
			if st.State == publish.StateReady {
				readySaves++
				if readySaves == 1 {
					return errors.New("injected save failure")
				}
			}
			return store.Save(path, st)
		}
		_, err := s.commitUpload(id)
		mustServerAPIError(t, err, 500, "replace_failed")
		if readySaves < 2 {
			t.Fatalf("ready 状态保存次数 = %d, want 提交尝试 + 回退", readySaves)
		}
		checkRestored(t, s, ch1, id)
	})
}

func TestRecoverUploadingAfterSwapBeforeReady(t *testing.T) {
	s, _, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	// 模拟替换已发生、写 ready 前崩溃：target 是新文件，数据/staging/<id>.old 是旧文件
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("NEW-AUDIO"))
	writeTestFile(t, filepath.Join(ch1, "meta.json"), []byte(`{"num":1,"title":"新章","duration_seconds":30}`))
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "staging", "u1.old", "audio.mp3"), []byte("OLD-AUDIO"))
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "staging", "u1.old", "meta.json"), []byte(`{"num":1,"title":"旧章","duration_seconds":12}`))
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "staging", "u1.old", "cues.json"), []byte(`[{"s":0,"e":1,"t":"旧。"}]`))
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "staging", "u1.old", "script.txt"), []byte("old script"))
	store.Save(s.sessionPath("u1"), uploadSession{UploadID: "u1", Author: "作者", Title: "书", Num: 1, Hash: "newhash", Prev: publish.StateReady, PrevHash: "oldhash"})
	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "oldhash", UploadID: "u1"})

	s.recoverUploading()

	st, _ := s.readStateLocked("作者", "书", 1)
	if st.State != publish.StateReady || st.Hash != "oldhash" || st.Prev != "" || st.UploadID != "" {
		t.Fatalf("恢复状态 = %+v", st)
	}
	if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "OLD-AUDIO" {
		t.Fatalf("旧版本未恢复: %q", raw)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "staging")); len(entries) != 0 {
		t.Fatalf("staging 残留: %v", entries)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "uploads")); len(entries) != 0 {
		t.Fatalf("uploads 残留: %v", entries)
	}
	var b library.BookJSON
	if !store.Load(filepath.Join(bookDir, "book.json"), &b) || b.TotalSeconds != 12 {
		t.Fatalf("恢复后总时长应重算为 12: %+v", b)
	}
}

func TestRecoverUploadingAfterReadyBeforeBackupDelete(t *testing.T) {
	s, _, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	// 模拟写 ready 成功、删备份前崩溃：状态 ready、当前是新文件、残留 .old 与 session
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("NEW-AUDIO"))
	writeTestFile(t, filepath.Join(ch1, "meta.json"), []byte(`{"num":1,"title":"新章","duration_seconds":25}`))
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "staging", "u1.old", "audio.mp3"), []byte("OLD-AUDIO"))
	store.Save(s.sessionPath("u1"), uploadSession{UploadID: "u1", Author: "作者", Title: "书", Num: 1, Hash: "newhash", Prev: publish.StateReady, PrevHash: "oldhash"})
	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateReady, Hash: "newhash"})

	s.recoverUploading()

	st, _ := s.readStateLocked("作者", "书", 1)
	if st.State != publish.StateReady || st.Hash != "newhash" {
		t.Fatalf("ready 状态不应被改动: %+v", st)
	}
	if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "NEW-AUDIO" {
		t.Fatalf("新版本不应回滚: %q", raw)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "staging")); len(entries) != 0 {
		t.Fatalf("ready 残留备份应清理: %v", entries)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "uploads")); len(entries) != 0 {
		t.Fatalf("uploads 残留应清理: %v", entries)
	}
	var b library.BookJSON
	if !store.Load(filepath.Join(bookDir, "book.json"), &b) || b.TotalSeconds != 25 {
		t.Fatalf("ready 残留清理后总时长应重算为 25: %+v", b)
	}
}

func TestRecoverUploadingCanonicalFilenameTombstoneAndQuarantine(t *testing.T) {
	s, _, bookDir := testServer(t)
	// 非规范文件名 1.json：按文件名解析章号 1，稳定状态写回规范 01.json 后隔离
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "state", "作者", "书", "1.json"), []byte(`{"num":99,"state":"uploading","prev":"ready","prev_hash":"oldhash","upload_id":"u1"}`))
	s.recoverUploading()
	st, ok := s.readStateLocked("作者", "书", 1)
	if !ok || st.State != publish.StateReady || st.Hash != "oldhash" {
		t.Fatalf("非规范状态应按文件名解析章号写回规范 01.json: %+v ok=%v", st, ok)
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "state", "作者", "书", "1.json")); !os.IsNotExist(err) {
		t.Fatalf("非规范状态文件应隔离: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "state", "作者", "书", ".invalid", "1.json")); err != nil {
		t.Fatalf("非规范状态文件应移入 .invalid: %v", err)
	}
	// 回退到 absent 且章目录存在：按文件名章号写显式 tombstone，effectiveState 不得回落 legacy ready
	ch2 := filepath.Join(bookDir, "chapters", "02")
	writeTestFile(t, filepath.Join(ch2, "audio.mp3"), []byte("ORPHAN"))
	store.Save(s.statePath("作者", "书", 2), chapterState{Num: 99, State: publish.StateUploading, Prev: publish.StateAbsent, UploadID: "u2"})
	s.recoverUploading()
	st2, ok := s.readStateLocked("作者", "书", 2)
	if !ok || st2.State != publish.StateAbsent || st2.Num != 2 {
		t.Fatalf("应写规范章号的 absent tombstone: %+v ok=%v", st2, ok)
	}
	if got := s.effectiveState("作者", "书", 2); got != publish.StateAbsent {
		t.Fatalf("absent tombstone 不得回落 legacy ready: %q", got)
	}
}
