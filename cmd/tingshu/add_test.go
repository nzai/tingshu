package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeConfig(t *testing.T, dataDir string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "c.yaml")
	body := "data_dir: " + dataDir + "\nllm:\n  model: m\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const miniPDF = "../../internal/pdf/testdata/mini.pdf"

func TestAddRequiresAuthorAndTitle(t *testing.T) {
	dataDir := t.TempDir()
	err := runAdd(writeConfig(t, dataDir), miniPDF, &addFlags{voice: "v1", rate: "+8%"})
	var ee *exitError
	if !errors.As(err, &ee) {
		t.Fatalf("err = %v, want exitError", err)
	}
	if ee.code != 2 {
		t.Fatalf("code = %d, want 2", ee.code)
	}
}

func TestAddRefusesDuplicateBook(t *testing.T) {
	dataDir := t.TempDir()
	bookDir := filepath.Join(dataDir, "library", "Mark", "Wizard")
	os.MkdirAll(bookDir, 0o755)
	os.WriteFile(filepath.Join(bookDir, "book.json"), []byte("{}"), 0o644)

	err := runAdd(writeConfig(t, dataDir), miniPDF,
		&addFlags{author: "Mark", title: "Wizard", voice: "v1", rate: "+8%"})
	var ee *exitError
	if !errors.As(err, &ee) {
		t.Fatalf("err = %v, want exitError", err)
	}
	if ee.code != 3 {
		t.Fatalf("code = %d, want 3", ee.code)
	}
}
