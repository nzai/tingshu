package asr

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nzai/tingshu/internal/config"
)

// Runner 把一段音频送到台式机的 whisper.cpp 上转写，拿回带时间戳的片段。
//
// 走的是现成的 ssh 通道（就是 start-tts.ps1 建立的那条），不额外开端口：
// 音频 scp 过去、whisper-cli 在那边跑、JSON scp 回来。
type Runner struct {
	Cfg    config.ASR
	FFmpeg string
}

type whisperJSON struct {
	Transcription []struct {
		Offsets struct {
			From int `json:"from"`
			To   int `json:"to"`
		} `json:"offsets"`
		Text   string `json:"text"`
		Tokens []struct {
			Offsets struct {
				From int `json:"from"`
				To   int `json:"to"`
			} `json:"offsets"`
			Text string `json:"text"`
		} `json:"tokens"`
	} `json:"transcription"`
}

// Transcribe 返回按时间排序的片段。
func (r *Runner) Transcribe(ctx context.Context, audioPath string) ([]Segment, error) {
	if r.Cfg.SSHHost == "" || r.Cfg.Model == "" {
		return nil, fmt.Errorf("asr 没配置完整（需要 ssh_host / model）")
	}
	tmp, err := os.MkdirTemp("", "asr-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)

	wav := filepath.Join(tmp, "in.wav")
	ff := r.FFmpeg
	if ff == "" {
		ff = "ffmpeg"
	}
	conv := exec.CommandContext(ctx, ff, "-hide_banner", "-loglevel", "error", "-y",
		"-i", audioPath, "-ar", "16000", "-ac", "1", "-c:a", "pcm_s16le", wav)
	if out, err := conv.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("转 16k wav 失败: %w %s", err, strings.TrimSpace(string(out)))
	}

	remoteBase := strings.TrimRight(r.Cfg.WorkDir, `\`) + `\asr-` + filepath.Base(tmp)
	remoteWAV := remoteBase + ".wav"
	remoteOut := remoteBase

	if err := r.scp(ctx, wav, remoteWAV); err != nil {
		return nil, err
	}
	// PowerShell 会把原生程序写到 stderr 的日志当成错误，导致 ssh 返回 1；
	// 这里以"JSON 文件是否生成"作为成功判据。
	runCmd := fmt.Sprintf(`& "%s" -m "%s" -f "%s" -l zh -ojf -of "%s" -t 4 2>$null; if (Test-Path "%s.json") { exit 0 } else { exit 1 }`,
		r.Cfg.WhisperCLI, r.Cfg.Model, remoteWAV, remoteOut, remoteOut)
	if out, err := exec.CommandContext(ctx, "ssh", r.Cfg.SSHHost, runCmd).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("whisper 转写失败: %w %s", err, strings.TrimSpace(string(out)))
	}
	localJSON := filepath.Join(tmp, "out.json")
	if err := r.scpFrom(ctx, remoteOut+".json", localJSON); err != nil {
		return nil, err
	}

	raw, err := os.ReadFile(localJSON)
	if err != nil {
		return nil, err
	}
	var parsed whisperJSON
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析 whisper JSON: %w", err)
	}
	var segs []Segment
	for _, t := range parsed.Transcription {
		if strings.TrimSpace(t.Text) == "" {
			continue
		}
		// 有 token 级时间就用 token（10ms 精度），否则退回整段
		if len(t.Tokens) > 0 {
			for _, tk := range t.Tokens {
				if strings.TrimSpace(tk.Text) == "" {
					continue
				}
				segs = append(segs, Segment{
					Start: float64(tk.Offsets.From) / 1000,
					End:   float64(tk.Offsets.To) / 1000,
					Text:  tk.Text,
				})
			}
			continue
		}
		segs = append(segs, Segment{
			Start: float64(t.Offsets.From) / 1000,
			End:   float64(t.Offsets.To) / 1000,
			Text:  t.Text,
		})
	}
	if len(segs) == 0 {
		return nil, fmt.Errorf("whisper 没有返回任何片段")
	}
	return segs, nil
}

func (r *Runner) scp(ctx context.Context, local, remote string) error {
	target := r.Cfg.SSHHost + ":" + strings.ReplaceAll(remote, `\`, "/")
	out, err := exec.CommandContext(ctx, "scp", "-q", local, target).CombinedOutput()
	if err != nil {
		return fmt.Errorf("scp 上传失败: %w %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (r *Runner) scpFrom(ctx context.Context, remote, local string) error {
	src := r.Cfg.SSHHost + ":" + strings.ReplaceAll(remote, `\`, "/")
	out, err := exec.CommandContext(ctx, "scp", "-q", src, local).CombinedOutput()
	if err != nil {
		return fmt.Errorf("scp 取回失败: %w %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ParseRate 只是给测试用的占位，避免这个包依赖 pipeline。
func itoa(i int) string { return strconv.Itoa(i) }
