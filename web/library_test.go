package web

import (
	"strings"
	"testing"
)

func TestLibraryPageIsMaintenanceOnly(t *testing.T) {
	html := mustRead(t, "library.html")
	js := mustRead(t, "library.js")
	for _, s := range []string{`id="books"`, "书库维护", `/library.js`, `/style.css`, `href="/"`} {
		if !strings.Contains(html, s) {
			t.Fatalf("library.html 缺少 %q", s)
		}
	}
	for _, s := range []string{"/api/library/admin/books", "/off-shelf", "/restore", "DELETE", "confirm", "encodeURIComponent", "上传中", "已下架", "恢复上架", "删除整本"} {
		if !strings.Contains(js, s) {
			t.Fatalf("library.js 缺少 %q", s)
		}
	}
	for _, s := range []string{"/api/engines", "/api/build", "/api/buildall", "/api/regen", "/api/jobs", "/api/job", "/api/books", "/api/publish"} {
		if strings.Contains(js, s) || strings.Contains(html, s) {
			t.Fatalf("维护页不应包含 %q", s)
		}
	}
}
