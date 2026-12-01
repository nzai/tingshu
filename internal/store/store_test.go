package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveThenLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "x.json")
	want := map[string]int{"a": 1}
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	var got map[string]int
	if !Load(path, &got) {
		t.Fatal("读不回来")
	}
	if got["a"] != 1 {
		t.Fatalf("got %+v", got)
	}
}

func TestSaveRejectsUnmarshalable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	if err := Save(path, make(chan int)); err == nil {
		t.Fatal("不可编码的值必须报错（早先会写成 null）")
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("失败时不该留下文件")
	}
}

func TestSaveIsAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.json")
	if err := Save(path, map[string]int{"v": 1}); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, map[string]int{"v": 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".tmp"); err == nil {
		t.Fatal("临时文件没清掉")
	}
	var got map[string]int
	Load(path, &got)
	if got["v"] != 2 {
		t.Fatalf("got %+v", got)
	}
}

func TestLoadMissingIsFalse(t *testing.T) {
	var v map[string]int
	if Load(filepath.Join(t.TempDir(), "nope.json"), &v) {
		t.Fatal("不存在的文件应返回 false")
	}
}
