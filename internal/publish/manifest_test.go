package publish

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func sha(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func TestContentHashCanonical(t *testing.T) {
	a := []FileEntry{
		{Path: "meta.json", SHA256: strings.Repeat("a", 64), Size: 12},
		{Path: "audio.mp3", SHA256: strings.Repeat("b", 64), Size: 34},
	}
	got, err := ContentHash(a)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON := `[{"path":"audio.mp3","sha256":"` + strings.Repeat("b", 64) + `","size":34},` +
		`{"path":"meta.json","sha256":"` + strings.Repeat("a", 64) + `","size":12}]`
	if got != sha(wantJSON) {
		t.Fatalf("hash = %s, want %s (canonical=%s)", got, sha(wantJSON), wantJSON)
	}
	if a[0].Path != "meta.json" {
		t.Fatal("ContentHash 不得修改调用方切片顺序")
	}
	b := []FileEntry{a[1], a[0]}
	if hb, _ := ContentHash(b); hb != got {
		t.Fatalf("输入顺序不同应得到同一哈希: %s vs %s", got, hb)
	}
}

// TestContentHashGoldenVectors 的期望值逐字取自契约文档
// docs/superpowers/specs/2026-12-21-publish-contract.md 第 8.2 节；
// 实现须按 path 升序排序并输出紧凑 JSON 数组，空切片/空输入必须是 [] 而不是 null。
func TestContentHashGoldenVectors(t *testing.T) {
	empty := []FileEntry{}
	if got, err := ContentHash(empty); err != nil || got != "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945" {
		t.Fatalf("ContentHash([]) = %q, err=%v", got, err)
	}
	unordered := []FileEntry{
		{Path: "b.txt", SHA256: "3e23e8160039594a33894f6564e1b1348bbd7a0088d42c4acb73eeaed59c009d", Size: 1},
		{Path: "a.txt", SHA256: "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb", Size: 1},
	}
	if got, err := ContentHash(unordered); err != nil || got != "304711686ed3d8eb2b1426fd7774188d4e765abef14676dfd1578080db9fbcc0" {
		t.Fatalf("ContentHash(unordered) = %q, err=%v", got, err)
	}
}

func TestIsAllowedFile(t *testing.T) {
	allowed := []string{"meta.json", "script.txt", "cues.json", "source.json", "align.json", "audio.mp3", "fig-p12-1.png", "fig-cover.png"}
	denied := []string{"", ".", "..", "../meta.json", "chapters/01/meta.json", "/etc/passwd", `a\b`, "fig-../x.png", "fig-x.jpg", "fig-.png", "source.pdf", "done.json", "figcache.json", "pronounce.json", ".hidden"}
	for _, n := range allowed {
		if !IsAllowedFile(n) {
			t.Errorf("IsAllowedFile(%q) = false, want true", n)
		}
	}
	for _, n := range denied {
		if IsAllowedFile(n) {
			t.Errorf("IsAllowedFile(%q) = true, want false", n)
		}
	}
}

func mustAPIError(t *testing.T, err error, status int, code string) *APIError {
	t.Helper()
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if ae.StatusCode != status || ae.Code != code {
		t.Fatalf("APIError = %d %q, want %d %q", ae.StatusCode, ae.Code, status, code)
	}
	return ae
}

func TestValidateManifest(t *testing.T) {
	req := func() []FileEntry {
		return []FileEntry{
			{Path: "meta.json", SHA256: sha("meta"), Size: 4},
			{Path: "audio.mp3", SHA256: sha("audio"), Size: 5},
			{Path: "cues.json", SHA256: sha("cues"), Size: 4},
			{Path: "script.txt", SHA256: sha("script"), Size: 6},
		}
	}
	if err := ValidateManifest(req()); err != nil {
		t.Fatalf("四个必需文件 + 无可选文件应合法: %v", err)
	}
	withOpt := append(req(), FileEntry{Path: "fig-p1-1.png", SHA256: sha("fig"), Size: 3}, FileEntry{Path: "source.json", SHA256: sha("src"), Size: 2})
	if err := ValidateManifest(withOpt); err != nil {
		t.Fatalf("含可选文件应合法: %v", err)
	}
	missing := []FileEntry{req()[0], req()[2], req()[3]}
	ae := mustAPIError(t, ValidateManifest(missing), 422, CodeMissingRequiredFiles)
	if !reflect.DeepEqual(ae.Detail, []string{"audio.mp3"}) {
		t.Fatalf("detail = %v, want [audio.mp3]", ae.Detail)
	}
	ae = mustAPIError(t, ValidateManifest([]FileEntry{req()[0]}), 422, CodeMissingRequiredFiles)
	if !reflect.DeepEqual(ae.Detail, []string{"audio.mp3", "cues.json", "script.txt"}) {
		t.Fatalf("缺失列表应升序: %v", ae.Detail)
	}
	dup := append(req(), FileEntry{Path: "meta.json", SHA256: sha("x"), Size: 1})
	mustAPIError(t, ValidateManifest(dup), 422, "invalid_manifest")
	for _, bad := range []FileEntry{
		{Path: "../meta.json", SHA256: sha("x"), Size: 1},
		{Path: "done.json", SHA256: sha("x"), Size: 1},
		{Path: "meta.json", SHA256: "not-hex", Size: 1},
		{Path: "meta.json", SHA256: strings.Repeat("A", 64), Size: 1},
		{Path: "meta.json", SHA256: sha("x"), Size: -1},
	} {
		mustAPIError(t, ValidateManifest(append(req(), bad)), 422, "invalid_manifest")
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuildManifest(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"meta.json": `{"num":1}`, "audio.mp3": "AUDIO", "cues.json": "[]", "script.txt": "hello",
		"source.json": "[]", "fig-p1-1.png": "PNG",
		"source.pdf": "PDF", "done.json": "{}", "figcache.json": "{}", "pronounce.json": "{}", "notes.txt": "x",
	} {
		writeFile(t, filepath.Join(dir, name), body)
	}
	m, err := BuildManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range m.Files {
		paths = append(paths, f.Path)
	}
	wantPaths := []string{"audio.mp3", "cues.json", "fig-p1-1.png", "meta.json", "script.txt", "source.json"}
	if !reflect.DeepEqual(paths, wantPaths) {
		t.Fatalf("paths = %v, want %v", paths, wantPaths)
	}
	if h, _ := ContentHash(m.Files); m.Hash != h {
		t.Fatalf("Hash = %s, want %s", m.Hash, h)
	}
	for _, f := range m.Files {
		if f.Path == "audio.mp3" && (f.SHA256 != sha("AUDIO") || f.Size != 5) {
			t.Fatalf("audio entry = %+v", f)
		}
	}

	// 只有四个必需文件也合法；缺可选文件不影响
	dir2 := t.TempDir()
	for name, body := range map[string]string{"meta.json": "{}", "audio.mp3": "A", "cues.json": "[]", "script.txt": "s"} {
		writeFile(t, filepath.Join(dir2, name), body)
	}
	if _, err := BuildManifest(dir2); err != nil {
		t.Fatalf("只有必需文件应合法: %v", err)
	}

	// 缺必需文件报错并列出缺失项
	dir3 := t.TempDir()
	writeFile(t, filepath.Join(dir3, "meta.json"), "{}")
	ae := mustAPIError(t, func() error { _, err := BuildManifest(dir3); return err }(), 422, CodeMissingRequiredFiles)
	if !reflect.DeepEqual(ae.Detail, []string{"audio.mp3", "cues.json", "script.txt"}) {
		t.Fatalf("detail = %v", ae.Detail)
	}
}
