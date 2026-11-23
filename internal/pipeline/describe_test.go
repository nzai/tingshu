package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

type fakeCaptioner struct {
	calls map[string]int
}

func (f *fakeCaptioner) Describe(_ context.Context, _, _ string, img []byte) (string, error) {
	key := string(img)
	f.calls[key]++
	if key == "IMAGE-B" {
		return "三条均线向上发散。", nil
	}
	return "", nil // 认不出
}

func TestDescribeFiguresCachesByContentHash(t *testing.T) {
	dir := t.TempDir()
	imgA := filepath.Join(dir, "a.png")
	imgB := filepath.Join(dir, "b.png")
	os.WriteFile(imgA, []byte("IMAGE-A"), 0o644)
	os.WriteFile(imgB, []byte("IMAGE-B"), 0o644)

	fake := &fakeCaptioner{calls: map[string]int{}}

	figs := []Figure{{File: imgA, Name: "a.png", Page: 10}, {File: imgB, Name: "b.png", Page: 11}}
	cache := NewCaptionCache()
	out, err := DescribeFigures(context.Background(), fake, figs, cache, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 {
		t.Fatalf("figures = %d", len(out))
	}
	if out[0].Caption != "" {
		t.Fatalf("认不出的图应留空，得到 %q", out[0].Caption)
	}
	if out[1].Caption != "三条均线向上发散。" {
		t.Fatalf("caption = %q", out[1].Caption)
	}

	// 再跑一次：命中缓存，不再调模型
	before := fake.calls["IMAGE-B"]
	if _, err := DescribeFigures(context.Background(), fake, figs, cache, dir, nil); err != nil {
		t.Fatal(err)
	}
	if fake.calls["IMAGE-B"] != before {
		t.Fatalf("第二次不该再调模型，calls = %d", fake.calls["IMAGE-B"])
	}
}

func TestCaptionCachePersists(t *testing.T) {
	dir := t.TempDir()
	cache := NewCaptionCache()
	cache.Put("abc123", "图注")
	if err := cache.Save(dir); err != nil {
		t.Fatal(err)
	}
	again := NewCaptionCache()
	if err := again.Load(dir); err != nil {
		t.Fatal(err)
	}
	if got, ok := again.Get("abc123"); !ok || got != "图注" {
		t.Fatalf("缓存没持久化: %q %v", got, ok)
	}
}
