package web

import (
	"io/fs"
	"strings"
	"testing"
)

func mustRead(t *testing.T, name string) string {
	t.Helper()
	raw, err := fs.ReadFile(FS, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestPlayerPageHasNoGenerationOrMaintenanceUI(t *testing.T) {
	index := mustRead(t, "index.html")
	app := mustRead(t, "app.js")
	for _, s := range []string{`id="import-btn"`, `id="import"`, `id="regen-modal"`, `id="imp-file"`, `导入`, `重生`} {
		if strings.Contains(index, s) {
			t.Fatalf("播放页不应包含 %q", s)
		}
	}
	for _, s := range []string{"/api/engines", "/api/build", "/api/buildall", "/api/regen", "/api/jobs", "/api/job", "/api/books", "/api/book", "/api/library/admin", `href="/library"`} {
		if strings.Contains(index, s) || strings.Contains(app, s) {
			t.Fatalf("播放页资源不应包含 %q", s)
		}
	}
	for _, s := range []string{`id="player"`, `id="view"`, `id="theme-btn"`, `id="seek"`, `manifest.webmanifest`} {
		if !strings.Contains(index, s) {
			t.Fatalf("播放页缺少 %q", s)
		}
	}
	for _, s := range []string{"/api/library", "/api/chapter", "/api/audio", "uploading", "上传中", "THEMES"} {
		if !strings.Contains(app, s) {
			t.Fatalf("app.js 缺少 %q", s)
		}
	}
}
