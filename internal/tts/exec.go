package tts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	synthAttempts = 4
	synthBackoff  = 1500 * time.Millisecond
	synthTimeout  = 180 * time.Second
)

// ExecEngine 通过子进程协议驱动任意可执行文件：
//
//	<cmd> --list-voices            → stdout 输出 {"boundaries":bool,"voices":[...]}
//	<cmd> --synth req.json out.mp3 → 写 out.mp3 与 out.events.json
type ExecEngine struct {
	IDValue string
	Command []string

	// 下面三个留空则用默认值；测试里会调小。
	Attempts int
	Backoff  time.Duration
	Timeout  time.Duration
}

func (e *ExecEngine) attempts() int {
	if e.Attempts > 0 {
		return e.Attempts
	}
	return synthAttempts
}

func (e *ExecEngine) backoff(attempt int) time.Duration {
	base := e.Backoff
	if base <= 0 {
		base = synthBackoff
	}
	return time.Duration(attempt) * base
}

// ID 返回引擎标识。
func (e *ExecEngine) ID() string { return e.IDValue }

type voicesReply struct {
	Engine     string  `json:"engine"`
	Boundaries bool    `json:"boundaries"`
	Rates      bool    `json:"rates"`
	Voices     []Voice `json:"voices"`
}

// Voices 跑 `--list-voices` 并解析。
func (e *ExecEngine) Voices(ctx context.Context) ([]Voice, Caps, error) {
	out, err := runCapture(ctx, e.Command, "--list-voices")
	if err != nil {
		return nil, Caps{}, fmt.Errorf("引擎 %s 列举音色: %w", e.IDValue, err)
	}
	var reply voicesReply
	if err := json.Unmarshal(out, &reply); err != nil {
		return nil, Caps{}, fmt.Errorf("引擎 %s 的音色列表不是合法 JSON: %w", e.IDValue, err)
	}
	return reply.Voices, Caps{Boundaries: reply.Boundaries, Rates: reply.Rates}, nil
}

// Synth 跑 `--synth`，校验音频非空，并对瞬时失败（限流、空响应）重试。
func (e *ExecEngine) Synth(ctx context.Context, req Request) (Result, error) {
	var lastErr error
	for attempt := 1; attempt <= e.attempts(); attempt++ {
		res, err := e.synthOnce(ctx, req)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if attempt == e.attempts() {
			break
		}
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-time.After(e.backoff(attempt)):
		}
	}
	return Result{}, lastErr
}

func (e *ExecEngine) synthOnce(ctx context.Context, req Request) (Result, error) {
	// 单块超时：edge-tts 的 websocket 偶发卡死会挂住整个构建，实测挂过 13 分钟。
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = synthTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// 请求文件必须按块唯一：同一个 WorkDir 下并发合成两个块时，
	// 共用一个 req.json 会让后写的覆盖先写的，两块念成同一段（真书里发生过）。
	reqPath := strings.TrimSuffix(req.OutPath, filepath.Ext(req.OutPath)) + ".req.json"
	defer os.Remove(reqPath)
	payload, err := json.Marshal(map[string]string{
		"text": req.Text, "voice": req.Voice, "rate": req.Rate, "pitch": req.Pitch,
	})
	if err != nil {
		return Result{}, err
	}
	if err := os.WriteFile(reqPath, payload, 0o600); err != nil {
		return Result{}, err
	}
	if _, err := runCapture(ctx, e.Command, "--synth", reqPath, req.OutPath); err != nil {
		return Result{}, fmt.Errorf("引擎 %s 合成: %w", e.IDValue, err)
	}

	fi, err := os.Stat(req.OutPath)
	if err != nil {
		return Result{}, fmt.Errorf("引擎 %s 没有产出音频: %w", e.IDValue, err)
	}
	if fi.Size() < 1024 {
		return Result{}, fmt.Errorf("引擎 %s 产出的音频只有 %d 字节，视为空响应", e.IDValue, fi.Size())
	}

	eventsPath := replaceExt(req.OutPath, ".events.json")
	defer os.Remove(eventsPath)
	var events []Event
	if raw, err := os.ReadFile(eventsPath); err == nil {
		if err := json.Unmarshal(raw, &events); err != nil {
			return Result{}, fmt.Errorf("引擎 %s 的 events 不是合法 JSON: %w", e.IDValue, err)
		}
	}
	return Result{
		AudioPath:  req.OutPath,
		Events:     events,
		Boundaries: len(events) > 0,
	}, nil
}

func runCapture(ctx context.Context, cmdline []string, args ...string) ([]byte, error) {
	if len(cmdline) == 0 {
		return nil, fmt.Errorf("引擎命令为空")
	}
	full := append(append([]string{}, cmdline[1:]...), args...)
	cmd := exec.CommandContext(ctx, cmdline[0], full...)
	// 超时被杀时，孙进程可能还攥着管道；到点强制关掉，否则 Wait 会一直挂着。
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%w（stderr: %s）", err, trimTo(stderr.String(), 400))
	}
	return stdout.Bytes(), nil
}

func replaceExt(path, suffix string) string {
	ext := filepath.Ext(path)
	return path[:len(path)-len(ext)] + suffix
}

func trimTo(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
