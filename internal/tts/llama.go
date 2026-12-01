package tts

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nzai/tingshu/internal/util"
)

// LlamaEngine 驱动 llama.cpp 的 llama-server（/tts 接口）。
//
// 它是目前唯一能克隆音色的本地引擎：每次请求都带上参考音频，
// 由服务端做零样本克隆。服务端不返回句边界，所以时间轴靠上层按字数估算。
type LlamaEngine struct {
	IDValue    string
	BaseURL    string
	SpeakerRef string // 参考音频路径（wav/mp3）
	Lang       string
	Label      string
	// Client 可注入，测试用。
	Client *http.Client
}

// ID 返回引擎标识。
func (e *LlamaEngine) ID() string { return e.IDValue }

// Voices 报告一个音色：这个引擎的音色由参考音频决定。
func (e *LlamaEngine) Voices(context.Context) ([]Voice, Caps, error) {
	label := util.FirstNonEmpty(e.Label, filepath.Base(e.SpeakerRef), "克隆音色")
	return []Voice{{ID: "clone", Label: label, Lang: util.FirstNonEmpty(e.Lang, "zh")}},
		Caps{Boundaries: false, Rates: false}, nil
}

func (e *LlamaEngine) client() *http.Client {
	if e.Client != nil {
		return e.Client
	}
	return &http.Client{Timeout: 10 * time.Minute}
}

// Synth 合成一段文字。服务端返回 wav，直接落盘（上层统一转码）。
func (e *LlamaEngine) Synth(ctx context.Context, req Request) (Result, error) {
	if e.SpeakerRef == "" {
		return Result{}, fmt.Errorf("引擎 %s 没配 speaker_ref", e.IDValue)
	}
	ref, err := os.ReadFile(e.SpeakerRef)
	if err != nil {
		return Result{}, fmt.Errorf("读参考音频: %w", err)
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("input", req.Text)
	_ = mw.WriteField("lang", util.FirstNonEmpty(e.Lang, "zh"))
	// 服务端默认 n_predict=512 帧，而 12Hz 模型每秒 12.5 帧 —— 也就是每块最多 41 秒音频，
	// 超出的部分会被直接截掉（实测：400 字的块和不 200 字的块都卡在 41.0 秒）。
	// 帧数 ≈ 字数 / 5 (字/秒) × 12.5 (帧/秒) = 2.5 × 字数，再留一倍余量。
	if n := len([]rune(req.Text))*5 + 400; n > 512 {
		_ = mw.WriteField("n_predict", fmt.Sprintf("%d", n))
	}
	// 这个模型的 /tts 不接受 speed 参数（服务端会返回 400），
	// 语速统一由流水线在拼接后用 ffmpeg atempo 处理。
	part, err := mw.CreateFormFile("speaker_ref", filepath.Base(e.SpeakerRef))
	if err != nil {
		return Result{}, err
	}
	if _, err := part.Write(ref); err != nil {
		return Result{}, err
	}
	if err := mw.Close(); err != nil {
		return Result{}, err
	}

	// 合成偶发失败（模型偶发空音频），重试几次再报错。
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(time.Duration(attempt) * 3 * time.Second):
			case <-ctx.Done():
				return Result{}, ctx.Err()
			}
		}
		out, err := e.post(ctx, body.Bytes(), mw.FormDataContentType())
		if err != nil {
			lastErr = err
			continue
		}
		if len(out) < 1024 {
			lastErr = fmt.Errorf("返回的音频太小（%d 字节）", len(out))
			continue
		}
		if err := os.WriteFile(req.OutPath, out, 0o644); err != nil {
			return Result{}, err
		}
		return Result{AudioPath: req.OutPath, Boundaries: false}, nil
	}
	return Result{}, lastErr
}

func (e *LlamaEngine) post(ctx context.Context, payload []byte, contentType string) ([]byte, error) {
	url := strings.TrimRight(e.BaseURL, "/") + "/tts"
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	hr.Header.Set("Content-Type", contentType)
	resp, err := e.client().Do(hr)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("合成服务返回 %d: %s", resp.StatusCode, util.Truncate(string(data), 200))
	}
	return data, nil
}

// rateToSpeed 把 "+8%" / "-10%" 换成 1.08 / 0.90。
func rateToSpeed(rate string) (string, bool) {
	r := strings.TrimSpace(rate)
	if r == "" || r == "+0%" {
		return "", false
	}
	sign := 1.0
	switch r[0] {
	case '+':
		r = r[1:]
	case '-':
		sign = -1
		r = r[1:]
	default:
		return "", false
	}
	if !strings.HasSuffix(r, "%") {
		return "", false
	}
	var pct float64
	if _, err := fmt.Sscanf(strings.TrimSuffix(r, "%"), "%f", &pct); err != nil {
		return "", false
	}
	return fmt.Sprintf("%.2f", 1+sign*pct/100), true
}
