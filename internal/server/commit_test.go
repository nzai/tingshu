package server

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nzai/tingshu/internal/config"
	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/pipeline"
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

type advancingReader struct {
	data     []byte
	pos      int
	advanced bool
	advance  func()
}

func (r *advancingReader) Read(p []byte) (int, error) {
	if !r.advanced {
		r.advanced = true
		r.advance()
	}
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("request body read failure")
}

func audioSHA(t *testing.T, m publish.ChapterManifest) string {
	t.Helper()
	for _, e := range m.Files {
		if e.Path == "audio.mp3" {
			return e.SHA256
		}
	}
	t.Fatal("清单缺 audio.mp3")
	return ""
}

func stageAllButAudio(t *testing.T, s *Server, uploadID string, m publish.ChapterManifest, srcDir string) {
	t.Helper()
	for _, e := range m.Files {
		if e.Path == "audio.mp3" {
			continue
		}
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

func TestStageRefreshesLastActiveAtAfterLongUpload(t *testing.T) {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	t.Run("long_put_then_immediate_commit_succeeds", func(t *testing.T) {
		s, _, _ := testServer(t)
		cur := base
		s.now = func() time.Time { return cur }
		m, src := manifestDirFixture(t)
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		stageAllButAudio(t, s, sess.UploadID, m, src)
		raw, err := os.ReadFile(filepath.Join(src, "audio.mp3"))
		if err != nil {
			t.Fatal(err)
		}
		r := &advancingReader{data: raw, advance: func() { cur = cur.Add(11 * time.Minute) }}
		if _, err := s.stageUploadFile(sess.UploadID, "audio.mp3", audioSHA(t, m), r); err != nil {
			t.Fatal(err)
		}
		var saved uploadSession
		if !store.Load(s.sessionPath(sess.UploadID), &saved) {
			t.Fatal("缺 session")
		}
		if !saved.LastActiveAt.Equal(cur) {
			t.Fatalf("LastActiveAt = %v, want 完成时间 %v", saved.LastActiveAt, cur)
		}
		// 长 PUT 完成后立即 commit：不应因请求开始时间已超过 10 分钟而被判超时。
		if _, err := s.commitUpload(sess.UploadID); err != nil {
			t.Fatalf("长 PUT 后立即 commit 应成功: %v", err)
		}
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("commit 后 state = %q, want ready", got)
		}
	})
	t.Run("idle_after_completion_expires", func(t *testing.T) {
		s, _, _ := testServer(t)
		cur := base
		s.now = func() time.Time { return cur }
		m, src := manifestDirFixture(t)
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		stageAllButAudio(t, s, sess.UploadID, m, src)
		raw, err := os.ReadFile(filepath.Join(src, "audio.mp3"))
		if err != nil {
			t.Fatal(err)
		}
		r := &advancingReader{data: raw, advance: func() { cur = cur.Add(11 * time.Minute) }}
		if _, err := s.stageUploadFile(sess.UploadID, "audio.mp3", audioSHA(t, m), r); err != nil {
			t.Fatal(err)
		}
		cur = cur.Add(uploadIdleTimeout + time.Second)
		_, err = s.commitUpload(sess.UploadID)
		mustServerAPIError(t, err, 404, "upload_not_found")
	})
}

func prepareCommitRestoreFailure(t *testing.T) (*Server, string, string, publish.ChapterManifest) {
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
	id := sess.UploadID
	s.renameFn = func(old, new string) error {
		if new == ch1 {
			return errors.New("injected target restore failure")
		}
		return os.Rename(old, new)
	}
	_, err = s.commitUpload(id)
	mustServerAPIError(t, err, 500, "replace_failed")
	if _, err := os.Stat(ch1); !os.IsNotExist(err) {
		t.Fatalf("替换失败后 target 应不存在: %v", err)
	}
	backup := s.stagingDir(id) + ".old"
	if raw, err := os.ReadFile(filepath.Join(backup, "audio.mp3")); err != nil || string(raw) != "OLD-AUDIO" {
		t.Fatalf("失败后旧版本应在 backup: %q err=%v", raw, err)
	}
	st, ok := s.readStateLocked("作者", "书", 1)
	if !ok || st.State != publish.StateUploading || st.UploadID != id {
		t.Fatalf("失败后状态应保留 uploading: %+v ok=%v", st, ok)
	}
	if _, err := os.Stat(s.sessionPath(id)); err != nil {
		t.Fatalf("失败后 session 应保留: %v", err)
	}
	return s, ch1, id, m
}

func checkOldVersionPreserved(t *testing.T, s *Server, ch1, id string) {
	t.Helper()
	backup := s.stagingDir(id) + ".old"
	if raw, err := os.ReadFile(filepath.Join(backup, "audio.mp3")); err != nil || string(raw) != "OLD-AUDIO" {
		t.Fatalf("旧版本备份丢失: %q err=%v", raw, err)
	}
	st, ok := s.readStateLocked("作者", "书", 1)
	if !ok || st.State != publish.StateUploading || st.UploadID != id {
		t.Fatalf("失败后状态应保留 uploading: %+v ok=%v", st, ok)
	}
	if _, err := os.Stat(s.sessionPath(id)); err != nil {
		t.Fatalf("失败后 session 应保留: %v", err)
	}
	if _, err := os.Stat(s.stagingDir(id)); err != nil {
		t.Fatalf("失败后暂存应保留: %v", err)
	}
	if _, err := os.Stat(ch1); !os.IsNotExist(err) {
		t.Fatalf("恢复失败时 target 不应被当作已恢复: %v", err)
	}
}

func TestCommitRestoreFailurePreservesOldVersion(t *testing.T) {
	t.Run("abort_restore_failure", func(t *testing.T) {
		s, ch1, id, _ := prepareCommitRestoreFailure(t)
		if _, err := s.abortUpload(id); err == nil {
			t.Fatal("恢复旧版本失败时 abort 应返回错误")
		}
		checkOldVersionPreserved(t, s, ch1, id)
	})
	t.Run("abort_after_rename_recovers_old", func(t *testing.T) {
		s, ch1, id, _ := prepareCommitRestoreFailure(t)
		s.renameFn = nil
		gotState, err := s.abortUpload(id)
		if err != nil {
			t.Fatalf("abort 恢复旧版本: %v", err)
		}
		if gotState != publish.StateReady {
			t.Fatalf("abort 返回 state = %q, want ready", gotState)
		}
		if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "OLD-AUDIO" {
			t.Fatalf("旧音频未恢复: %q", raw)
		}
		if _, err := os.Stat(s.stagingDir(id) + ".old"); !os.IsNotExist(err) {
			t.Fatalf(".old 应已清理: %v", err)
		}
		if _, err := os.Stat(s.sessionPath(id)); !os.IsNotExist(err) {
			t.Fatalf("session 应已清理: %v", err)
		}
	})
	t.Run("expire_restore_failure", func(t *testing.T) {
		s, ch1, id, _ := prepareCommitRestoreFailure(t)
		var sess uploadSession
		if !store.Load(s.sessionPath(id), &sess) {
			t.Fatal("缺 session")
		}
		sess.LastActiveAt = s.now().Add(-uploadIdleTimeout - time.Minute)
		if err := store.Save(s.sessionPath(id), sess); err != nil {
			t.Fatal(err)
		}
		if err := s.expireUploads(); err == nil {
			t.Fatal("恢复旧版本失败时 expire 应返回错误")
		}
		checkOldVersionPreserved(t, s, ch1, id)
	})
	t.Run("lazy_expire_restore_failure", func(t *testing.T) {
		s, ch1, id, _ := prepareCommitRestoreFailure(t)
		var sess uploadSession
		if !store.Load(s.sessionPath(id), &sess) {
			t.Fatal("缺 session")
		}
		sess.LastActiveAt = s.now().Add(-uploadIdleTimeout - time.Minute)
		if err := store.Save(s.sessionPath(id), sess); err != nil {
			t.Fatal(err)
		}
		if got := s.effectiveState("作者", "书", 1); got != publish.StateUploading {
			t.Fatalf("恢复失败后有效状态应仍为 uploading: %q", got)
		}
		checkOldVersionPreserved(t, s, ch1, id)
	})
	t.Run("retry_commit_succeeds_and_cleans_old", func(t *testing.T) {
		s, ch1, id, m := prepareCommitRestoreFailure(t)
		s.renameFn = nil
		resp, err := s.commitUpload(id)
		if err != nil {
			t.Fatalf("重试 commit: %v", err)
		}
		if resp.State != publish.StateReady || resp.Hash != m.Hash {
			t.Fatalf("resp = %+v", resp)
		}
		if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "NEW-AUDIO" {
			t.Fatalf("新音频未就位: %q", raw)
		}
		if _, err := os.Stat(s.stagingDir(id) + ".old"); !os.IsNotExist(err) {
			t.Fatalf("重试成功后 .old 不应残留: %v", err)
		}
		if _, err := os.Stat(s.sessionPath(id)); !os.IsNotExist(err) {
			t.Fatalf("重试成功后 session 不应残留: %v", err)
		}
		if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "staging")); len(entries) != 0 {
			t.Fatalf("重试成功后 staging 残留: %v", entries)
		}
		st, _ := s.readStateLocked("作者", "书", 1)
		if st.State != publish.StateReady || st.Hash != m.Hash || st.Prev != "" || st.UploadID != "" {
			t.Fatalf("重试后状态 = %+v", st)
		}
	})
}

func TestRecoverQuarantinesCorruptUnparseableStateName(t *testing.T) {
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "state", "作者", "书X")
	badPath := filepath.Join(dir, "abc.json")
	writeTestFile(t, badPath, []byte("{broken"))
	chDir := filepath.Join(dataDir, "library", "作者", "书X", "chapters", "01")
	writeTestFile(t, filepath.Join(chDir, "audio.mp3"), []byte("KEEP"))
	auth, err := NewAuthenticator("tok", dataDir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s := New(&config.Config{DataDir: dataDir}, auth, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}}, pipeline.Deps{})
	if s.recoverErr == nil {
		t.Fatal("损坏且文件名无法解析的状态文件应记录恢复错误")
	}
	if _, err := os.Stat(badPath); !os.IsNotExist(err) {
		t.Fatalf("损坏的非规范状态文件应被隔离: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".invalid", "abc.json")); err != nil {
		t.Fatalf("应隔离到 .invalid/abc.json: %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(chDir, "audio.mp3")); err != nil || string(raw) != "KEEP" {
		t.Fatalf("章节目录不应被触碰: %q err=%v", raw, err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			t.Fatalf("不应写出状态文件: %v", e.Name())
		}
	}
}

func TestStageAndCommitRejectInvalidSessionIdentity(t *testing.T) {
	cases := []struct {
		name, author, title string
		num                 int
	}{
		{"bad_author", "../evil", "书", 1},
		{"bad_title", "作者", "../evil", 1},
		{"bad_num", "作者", "书", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := testServer(t)
			m, _ := manifestDirFixture(t)
			const id = "badid"
			now := time.Now()
			sess := uploadSession{
				UploadID: id, Author: tc.author, Title: tc.title, Num: tc.num,
				Hash: m.Hash, Files: m.Files, Prev: publish.StateReady,
				CreatedAt: now, LastActiveAt: now,
			}
			if err := store.Save(s.sessionPath(id), sess); err != nil {
				t.Fatal(err)
			}
			_, err := s.stageUploadFile(id, "audio.mp3", audioSHA(t, m), strings.NewReader("NEW-AUDIO"))
			mustServerAPIError(t, err, 500, "invalid_session")
			_, err = s.commitUpload(id)
			mustServerAPIError(t, err, 500, "invalid_session")
			if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "evil")); !os.IsNotExist(err) {
				t.Fatalf("非法会话标识不应在书库外写文件: %v", err)
			}
		})
	}
}

func TestStageLocalIOErrorVsReadError(t *testing.T) {
	t.Run("request_read_error_is_400", func(t *testing.T) {
		s, _, _ := testServer(t)
		m, _ := manifestDirFixture(t)
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.stageUploadFile(sess.UploadID, "audio.mp3", audioSHA(t, m), failingReader{})
		mustServerAPIError(t, err, 400, "read_failed")
	})
	t.Run("staging_create_failure_is_500", func(t *testing.T) {
		s, _, _ := testServer(t)
		m, _ := manifestDirFixture(t)
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(s.stagingDir(sess.UploadID)); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, s.stagingDir(sess.UploadID), []byte("block"))
		_, err = s.stageUploadFile(sess.UploadID, "audio.mp3", audioSHA(t, m), strings.NewReader("NEW-AUDIO"))
		mustServerAPIError(t, err, 500, "internal_error")
	})
	t.Run("session_save_failure_is_500", func(t *testing.T) {
		s, _, _ := testServer(t)
		m, _ := manifestDirFixture(t)
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(s.sessionPath(sess.UploadID)+".tmp", 0o755); err != nil {
			t.Fatal(err)
		}
		_, err = s.stageUploadFile(sess.UploadID, "audio.mp3", audioSHA(t, m), strings.NewReader("NEW-AUDIO"))
		mustServerAPIError(t, err, 500, "internal_error")
	})
}

func prepareBeginWithPendingBackup(t *testing.T) (*Server, string, string, publish.ChapterManifest) {
	t.Helper()
	s, _, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	if err := os.RemoveAll(ch1); err != nil {
		t.Fatal(err)
	}
	const oldID = "oldupload1"
	backup := s.stagingDir(oldID) + ".old"
	writeTestFile(t, filepath.Join(backup, "audio.mp3"), []byte("OLD-AUDIO"))
	writeTestFile(t, filepath.Join(backup, "meta.json"), []byte(`{"num":1,"duration_seconds":12}`))
	writeTestFile(t, filepath.Join(s.stagingDir(oldID), "audio.mp3"), []byte("PARTIAL-NEW"))
	writeTestFile(t, filepath.Join(s.stagingDir(oldID)+".discard", "junk"), []byte("OLD-DISCARD"))
	now := time.Now()
	if err := store.Save(s.sessionPath(oldID), uploadSession{
		UploadID: oldID, Author: "作者", Title: "书", Num: 1, Hash: "newhash",
		Prev: publish.StateReady, PrevHash: "oldhash", CreatedAt: now, LastActiveAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(s.statePath("作者", "书", 1), chapterState{
		Num: 1, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "oldhash", UploadID: oldID,
	}); err != nil {
		t.Fatal(err)
	}
	m, _ := manifestDirFixture(t)
	return s, ch1, oldID, m
}

func TestBeginRestoresPendingBackupBeforeDroppingOldUpload(t *testing.T) {
	t.Run("restore_failure_rejects_begin", func(t *testing.T) {
		s, ch1, oldID, m := prepareBeginWithPendingBackup(t)
		s.renameFn = func(old, new string) error {
			if new == ch1 {
				return errors.New("injected restore failure")
			}
			return os.Rename(old, new)
		}
		_, err := s.beginUpload("作者", "书", 1, m)
		mustServerAPIError(t, err, 500, "replace_failed")
		backup := s.stagingDir(oldID) + ".old"
		if raw, err := os.ReadFile(filepath.Join(backup, "audio.mp3")); err != nil || string(raw) != "OLD-AUDIO" {
			t.Fatalf("拒绝 begin 后旧版本备份必须保留: %q err=%v", raw, err)
		}
		if _, err := os.Stat(ch1); !os.IsNotExist(err) {
			t.Fatalf("恢复失败不应创建 target: %v", err)
		}
		st, ok := s.readStateLocked("作者", "书", 1)
		if !ok || st.State != publish.StateUploading || st.UploadID != oldID {
			t.Fatalf("拒绝 begin 后旧状态应原样保留: %+v ok=%v", st, ok)
		}
		if _, err := os.Stat(s.sessionPath(oldID)); err != nil {
			t.Fatalf("拒绝 begin 后旧 session 应保留: %v", err)
		}
		entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "uploads"))
		if len(entries) != 1 || entries[0].Name() != oldID+".json" {
			t.Fatalf("恢复失败不应创建新 session: %v", entries)
		}
	})
	t.Run("success_restores_old_then_reopen_abort_keeps_old", func(t *testing.T) {
		s, ch1, oldID, m := prepareBeginWithPendingBackup(t)
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatalf("rename 恢复后 begin 应成功: %v", err)
		}
		if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "OLD-AUDIO" {
			t.Fatalf("旧版本应先恢复到 target: %q", raw)
		}
		for _, p := range []string{
			s.sessionPath(oldID),
			s.stagingDir(oldID),
			s.stagingDir(oldID) + ".old",
			s.stagingDir(oldID) + ".discard",
		} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Fatalf("旧上传残留未清理 %s: %v", p, err)
			}
		}
		st, ok := s.readStateLocked("作者", "书", 1)
		if !ok || st.State != publish.StateUploading || st.UploadID != sess.UploadID ||
			st.Prev != publish.StateReady || st.PrevHash != "oldhash" {
			t.Fatalf("重开后状态 = %+v ok=%v", st, ok)
		}
		gotState, err := s.abortUpload(sess.UploadID)
		if err != nil {
			t.Fatal(err)
		}
		if gotState != publish.StateReady {
			t.Fatalf("abort 返回 state = %q, want ready", gotState)
		}
		if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "OLD-AUDIO" {
			t.Fatalf("重开会话 abort 后旧版仍应可播: %q", raw)
		}
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("abort 后有效状态 = %q, want ready", got)
		}
	})
}

func TestRollbackStaleSessionKeepsCommittedTarget(t *testing.T) {
	s, _, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("NEW-AUDIO"))
	writeTestFile(t, filepath.Join(ch1, "meta.json"), []byte(`{"num":1,"duration_seconds":25}`))
	if err := store.Save(s.statePath("作者", "书", 1), chapterState{
		Num: 1, State: publish.StateReady, Hash: "newhash",
	}); err != nil {
		t.Fatal(err)
	}
	const staleID = "stale-old-session"
	writeTestFile(t, filepath.Join(s.stagingDir(staleID), "audio.mp3"), []byte("PARTIAL-NEW"))
	writeTestFile(t, filepath.Join(s.stagingDir(staleID)+".old", "audio.mp3"), []byte("OLD-AUDIO"))
	writeTestFile(t, filepath.Join(s.stagingDir(staleID)+".discard", "junk"), []byte("OLD-DISCARD"))
	old := time.Now().Add(-uploadIdleTimeout - time.Minute)
	if err := store.Save(s.sessionPath(staleID), uploadSession{
		UploadID: staleID, Author: "作者", Title: "书", Num: 1, Hash: "newhash",
		Prev: publish.StateReady, PrevHash: "oldhash", CreatedAt: old, LastActiveAt: old,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.expireUploads(); err != nil {
		t.Fatalf("清理已提交后的残留旧会话不应报错: %v", err)
	}
	if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "NEW-AUDIO" {
		t.Fatalf("state=ready 时旧 session 不得用 .old 覆盖新 target: %q", raw)
	}
	st, ok := s.readStateLocked("作者", "书", 1)
	if !ok || st.State != publish.StateReady || st.Hash != "newhash" {
		t.Fatalf("state 应保持 ready/newhash: %+v ok=%v", st, ok)
	}
	for _, p := range []string{
		s.sessionPath(staleID),
		s.stagingDir(staleID),
		s.stagingDir(staleID) + ".old",
		s.stagingDir(staleID) + ".discard",
	} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("旧会话残留未清理 %s: %v", p, err)
		}
	}
}

func TestExpireInvalidIdentitySessionDoesNotBlockBegin(t *testing.T) {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	s, _, _ := testServer(t)
	cur := base
	s.now = func() time.Time { return cur }
	const badID = "badsess"
	if err := store.Save(s.sessionPath(badID), uploadSession{
		UploadID: badID, Author: "../evil", Title: "书", Num: 1, Hash: "h",
		CreatedAt: base, LastActiveAt: base,
	}); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(s.stagingDir(badID), "audio.mp3"), []byte("PARTIAL"))
	cur = base.Add(uploadIdleTimeout + time.Minute)
	m, _ := manifestDirFixture(t)
	if _, err := s.beginUpload("作者", "书", 1, m); err != nil {
		t.Fatalf("非法标识会话不应阻塞 begin: %v", err)
	}
	if _, err := os.Stat(s.sessionPath(badID)); !os.IsNotExist(err) {
		t.Fatalf("非法标识 session 应清理: %v", err)
	}
	if _, err := os.Stat(s.stagingDir(badID)); !os.IsNotExist(err) {
		t.Fatalf("非法标识 session 的 staging 应清理: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "evil")); !os.IsNotExist(err) {
		t.Fatalf("不应拼出越界路径: %v", err)
	}
}

func TestStageTotalTimeoutDuringLongUpload(t *testing.T) {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	s, _, _ := testServer(t)
	cur := base
	s.now = func() time.Time { return cur }
	m, src := manifestDirFixture(t)
	sess, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(src, "audio.mp3"))
	if err != nil {
		t.Fatal(err)
	}
	r := &advancingReader{data: raw, advance: func() { cur = cur.Add(uploadTotalTimeout + time.Minute) }}
	_, err = s.stageUploadFile(sess.UploadID, "audio.mp3", audioSHA(t, m), r)
	mustServerAPIError(t, err, 404, "upload_not_found")
	if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("超过总时限后 session 应清理: %v", err)
	}
	if _, err := os.Stat(s.stagingDir(sess.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("超过总时限后暂存应清理: %v", err)
	}
	st, ok := s.readStateLocked("作者", "书", 1)
	if !ok || st.State != publish.StateReady || st.UploadID != "" {
		t.Fatalf("超过总时限后状态应回退: %+v ok=%v", st, ok)
	}
}

func TestOrphanRollbackRestoresBackupBeforeCleanup(t *testing.T) {
	s, _, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	if err := os.RemoveAll(ch1); err != nil {
		t.Fatal(err)
	}
	const orphanID = "orphanold"
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "uploads", orphanID+".json"), []byte("{broken"))
	writeTestFile(t, filepath.Join(s.stagingDir(orphanID), "audio.mp3"), []byte("PARTIAL-NEW"))
	writeTestFile(t, filepath.Join(s.stagingDir(orphanID)+".old", "audio.mp3"), []byte("OLD-AUDIO"))
	if err := store.Save(s.statePath("作者", "书", 1), chapterState{
		Num: 1, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "oldhash", UploadID: orphanID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.expireUploads(); err != nil {
		t.Fatalf("孤儿会话清理: %v", err)
	}
	if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "OLD-AUDIO" {
		t.Fatalf("孤儿回退应先用 .old 恢复旧版本: %q", raw)
	}
	st, ok := s.readStateLocked("作者", "书", 1)
	if !ok || st.State != publish.StateReady || st.Hash != "oldhash" {
		t.Fatalf("状态应回退 ready/oldhash: %+v ok=%v", st, ok)
	}
	for _, p := range []string{s.stagingDir(orphanID), s.stagingDir(orphanID) + ".old"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("恢复后备份/暂存应清理 %s: %v", p, err)
		}
	}
}
