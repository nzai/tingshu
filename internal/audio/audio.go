// Package audio 是 ffmpeg/ffprobe 的薄封装：取时长、转 wav、无损拼接。
package audio

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Duration 返回音频秒数。
func Duration(ctx context.Context, ffprobe, path string) (float64, error) {
	out, err := run(ctx, ffprobe, "-v", "error", "-show_entries", "format=duration",
		"-of", "csv=p=0", path)
	if err != nil {
		return 0, err
	}
	d, err := strconv.ParseFloat(strings.TrimSpace(out), 64)
	if err != nil {
		return 0, fmt.Errorf("ffprobe 时长不是数字: %q", out)
	}
	return d, nil
}

// ToWAV 把任意音频转成 24k 单声道 PCM。
func ToWAV(ctx context.Context, ffmpeg, in, out string) error {
	_, err := run(ctx, ffmpeg, "-y", "-v", "error", "-i", in,
		"-ar", "24000", "-ac", "1", out)
	return err
}

// Concat 用 concat 分离器把多个同格式文件拼成一个（-c copy，不重编码）。
func Concat(ctx context.Context, ffmpeg string, files []string, out string) error {
	if len(files) == 0 {
		return fmt.Errorf("没有可拼接的文件")
	}
	// 清单文件放在输出目录里，不要用 /tmp：沙箱里子进程对 /tmp 的可见性
	// 不保证，而工作目录一定可见。
	listPath := out + ".concat.txt"
	list, err := os.Create(listPath)
	if err != nil {
		return err
	}
	defer os.Remove(listPath)
	for _, f := range files {
		// concat 分离器把相对路径按清单文件所在目录解析，所以这里必须转绝对路径
		abs, err := filepath.Abs(f)
		if err != nil {
			list.Close()
			return err
		}
		if _, err := fmt.Fprintf(list, "file '%s'\n", abs); err != nil {
			list.Close()
			return err
		}
	}
	list.Close()
	_, err = run(ctx, ffmpeg, "-y", "-v", "error", "-f", "concat", "-safe", "0",
		"-i", listPath, "-c", "copy", out)
	return err
}

// EncodeMP3 把 wav 编成 48kbps 单声道 mp3（统一在最后编一次，避免逐块漂移）。
func EncodeMP3(ctx context.Context, ffmpeg, in, out string) error {
	_, err := run(ctx, ffmpeg, "-y", "-v", "error", "-i", in,
		"-c:a", "libmp3lame", "-b:a", "48k", "-ar", "24000", "-ac", "1", out)
	return err
}

func run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w（%s）", name, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// ApplyFilter 用一个 ffmpeg 音频滤镜处理整段音频。
func ApplyFilter(ctx context.Context, ffmpeg, in, out, filter string) error {
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error",
		"-y", "-i", in, "-af", filter, out)
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg -af %s: %w %s", filter, err, strings.TrimSpace(string(b)))
	}
	return nil
}
