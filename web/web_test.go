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

func TestPlayerAssetsHaveNoLegacyGenerationOrMaintenanceCode(t *testing.T) {
	app := mustRead(t, "app.js")
	css := mustRead(t, "style.css")
	for _, s := range []string{
		"import-btn", "#import", "regen-modal", "startBuild", "pollJobs", "pollJobsSoon",
		"watchJob", "openRegen", "runBook", "fetchEngines", "loadEngines", "voiceList",
		"fillVoiceSelect", "pickedVoice", "findBook", "jobShort", "progressText",
		"PHASE_LABEL", "activeJobIds", "regenCtx", "engineData", "book-run", "book-del",
		"ch-regen", "imp-file", "imp-msg",
	} {
		if strings.Contains(app, s) {
			t.Fatalf("app.js 不应包含旧生成/维护符号 %q", s)
		}
	}
	for _, s := range []string{
		".imp-", ".ch-regen", "#regen-modal", ".progress", ".book-del", ".book-run",
		"#import", ".ch-row", ".imp-check",
	} {
		if strings.Contains(css, s) {
			t.Fatalf("style.css 不应包含旧生成/维护规则 %q", s)
		}
	}
}

func TestPlayerChapterStatesAndRestoreAreGuarded(t *testing.T) {
	app := mustRead(t, "app.js")
	for _, s := range []string{
		`btn.classList.add("uploading")`,
		`btn.disabled = true`,
		`btn.setAttribute("aria-disabled", "true")`,
		`上传中`,
		`暂无音频`,
		`ch.state === "ready" && ch.ready`,
		`findChapter(lib, last.book, last.num)`,
		`ch.state === "ready" && ch.ready === true`,
		`if (!res.ok || !data)`,
		`这一章暂时不能播放`,
		`renderEmptyLibrary`,
	} {
		if !strings.Contains(app, s) {
			t.Fatalf("app.js 缺少状态/恢复保护逻辑 %q", s)
		}
	}
	css := mustRead(t, "style.css")
	for _, s := range []string{
		`#tree .ch.uploading .dur, #tree .ch:disabled .dur`,
		`color:var(--ch-status)`,
		`opacity:1`,
	} {
		if !strings.Contains(css, s) {
			t.Fatalf("style.css 缺少可读的禁用/上传中标签样式 %q", s)
		}
	}
	if n := strings.Count(css, "--ch-status:"); n != 4 {
		t.Fatalf("style.css 应为四套主题各定义 --ch-status，实际 %d 处", n)
	}
	if strings.Contains(css, "opacity:.55") {
		t.Fatal("style.css 不应整体降低禁用章透明度")
	}
}
