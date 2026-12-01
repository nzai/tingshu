package tts

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/nzai/tingshu/internal/util"
	"time"
)

// HTTPEngine 驱动一个远程合成服务：
//
//	POST /voices      → {"boundaries":bool,"voices":[...]}
//	POST /synthesize  → {"audio_b64":"...","events":[...]}
type HTTPEngine struct {
	IDValue string
	BaseURL string
	// Client 可注入，测试用；nil 则 60s 超时。
	Client *http.Client
}

// ID 返回引擎标识。
func (e *HTTPEngine) ID() string { return e.IDValue }

type httpVoicesReply struct {
	Boundaries bool    `json:"boundaries"`
	Rates      bool    `json:"rates"`
	Voices     []Voice `json:"voices"`
}

type httpSynthReply struct {
	AudioB64 string  `json:"audio_b64"`
	Events   []Event `json:"events"`
}

func (e *HTTPEngine) client() *http.Client {
	if e.Client != nil {
		return e.Client
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (e *HTTPEngine) post(ctx context.Context, path string, body any) ([]byte, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	url := strings.TrimRight(e.BaseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("引擎 %s 请求 %s: %w", e.IDValue, path, err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("引擎 %s 返回 %d: %s", e.IDValue, resp.StatusCode, util.Truncate(buf.String(), 300))
	}
	return buf.Bytes(), nil
}

// Voices 拉取音色列表。
func (e *HTTPEngine) Voices(ctx context.Context) ([]Voice, Caps, error) {
	raw, err := e.post(ctx, "/voices", struct{}{})
	if err != nil {
		return nil, Caps{}, err
	}
	var reply httpVoicesReply
	if err := json.Unmarshal(raw, &reply); err != nil {
		return nil, Caps{}, fmt.Errorf("引擎 %s 的音色列表不是合法 JSON: %w", e.IDValue, err)
	}
	return reply.Voices, Caps{Boundaries: reply.Boundaries, Rates: reply.Rates}, nil
}

// Synth 请求合成并落盘。
func (e *HTTPEngine) Synth(ctx context.Context, req Request) (Result, error) {
	raw, err := e.post(ctx, "/synthesize", map[string]string{
		"text": req.Text, "voice": req.Voice, "rate": req.Rate, "pitch": req.Pitch,
	})
	if err != nil {
		return Result{}, err
	}
	var reply httpSynthReply
	if err := json.Unmarshal(raw, &reply); err != nil {
		return Result{}, fmt.Errorf("引擎 %s 的合成响应不是合法 JSON: %w", e.IDValue, err)
	}
	audio, err := base64.StdEncoding.DecodeString(reply.AudioB64)
	if err != nil {
		return Result{}, fmt.Errorf("引擎 %s 的音频不是合法 base64: %w", e.IDValue, err)
	}
	if len(audio) < 1024 {
		return Result{}, fmt.Errorf("引擎 %s 返回的音频只有 %d 字节，视为空响应", e.IDValue, len(audio))
	}
	if err := os.WriteFile(req.OutPath, audio, 0o644); err != nil {
		return Result{}, err
	}
	return Result{AudioPath: req.OutPath, Events: reply.Events, Boundaries: len(reply.Events) > 0}, nil
}
