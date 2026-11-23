package audio

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
)

func tone(t *testing.T, seconds string, dir string) string {
	t.Helper()
	out := filepath.Join(dir, "tone.mp3")
	cmd := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi",
		"-i", "sine=frequency=440:duration="+seconds, "-ar", "24000", "-ac", "1",
		"-b:a", "48k", out)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDuration(t *testing.T) {
	dir := t.TempDir()
	p := tone(t, "1.5", dir)
	d, err := Duration(context.Background(), "ffprobe", p)
	if err != nil {
		t.Fatal(err)
	}
	// mp3 编码器会在头尾加约 50~60ms 的填充，所以只能容忍到 1.62
	if d < 1.45 || d > 1.62 {
		t.Fatalf("duration = %f, want ~1.5", d)
	}
}

func TestConcatWAVExact(t *testing.T) {
	dir := t.TempDir()
	var wavs []string
	for i := 0; i < 3; i++ {
		wav := filepath.Join(dir, "c"+string(rune('0'+i))+".wav")
		cmd := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi",
			"-i", "sine=frequency=440:duration=1.0", "-ar", "24000", "-ac", "1", wav)
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
		wavs = append(wavs, wav)
	}
	out := filepath.Join(dir, "all.wav")
	if err := Concat(context.Background(), "ffmpeg", wavs, out); err != nil {
		t.Fatal(err)
	}
	d, err := Duration(context.Background(), "ffprobe", out)
	if err != nil {
		t.Fatal(err)
	}
	if d < 2.9 || d > 3.1 {
		t.Fatalf("拼接后时长 = %f, want ~3.0", d)
	}
}

func TestConcatWithRelativePaths(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	var wavs []string
	for i := 0; i < 2; i++ {
		name := "c" + string(rune('0'+i)) + ".wav"
		cmd := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi",
			"-i", "sine=frequency=440:duration=1.0", "-ar", "24000", "-ac", "1", name)
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
		wavs = append(wavs, name) // 相对路径：清单解析必须自己转绝对
	}
	out := "all.wav"
	if err := Concat(context.Background(), "ffmpeg", wavs, out); err != nil {
		t.Fatal(err)
	}
	d, err := Duration(context.Background(), "ffprobe", out)
	if err != nil {
		t.Fatal(err)
	}
	if d < 1.9 || d > 2.1 {
		t.Fatalf("时长 = %f, want ~2.0", d)
	}
}
