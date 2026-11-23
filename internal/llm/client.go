// Package llm 是 OpenAI 兼容端点的最小客户端。
//
// 关键行为：模型因为 max_tokens 用尽而被截断（finish_reason == "length"）时，
// 提高上限重试；三次都截断就返回 ErrTruncated，调用方绝不能把半句话落盘。
package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
	"github.com/nzai/tingshu/internal/config"
)

// ErrTruncated 表示模型连续多次因长度上限被截断。
var ErrTruncated = errors.New("llm: 输出被截断（finish_reason=length）")

const (
	maxAttempts   = 3
	maxTokensCeil = 64000
)

// visionTimeout 是单张图的上限。看图本来就该几秒钟出结果，
// 实测卡住时会一直占着连接，把一章的图注拖成十几分钟。
var visionTimeout = 90 * time.Second

// Client 是一次配置好的连接。
type Client struct {
	cfg  config.LLM
	http *http.Client
}

// New 建客户端。
func New(cfg config.LLM) *Client {
	return &Client{cfg: cfg, http: &http.Client{Timeout: cfg.Timeout}}
}

type message struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type request struct {
	Model       string    `json:"model"`
	Messages    []message `json:"messages"`
	MaxTokens   int       `json:"max_tokens,omitempty"`
	Temperature float64   `json:"temperature,omitempty"`
}

type response struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Chat 问一次，被截断就翻倍重试。
func (c *Client) Chat(ctx context.Context, system, user string) (string, error) {
	return c.complete(ctx, c.cfg.Model, []message{
		{Role: "system", Content: system},
		{Role: "user", Content: user},
	})
}

// Describe 带一张图问一次。
func (c *Client) Describe(ctx context.Context, system, user string, imagePNG []byte) (string, error) {
	model := c.cfg.VisionModel
	if model == "" {
		model = c.cfg.Model
	}
	ctx, cancel := context.WithTimeout(ctx, visionTimeout)
	defer cancel()

	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(imagePNG)
	return c.complete(ctx, model, []message{
		{Role: "system", Content: system},
		{Role: "user", Content: []any{
			map[string]string{"type": "text", "text": user},
			map[string]any{"type": "image_url", "image_url": map[string]string{"url": dataURL}},
		}},
	})
}

func (c *Client) complete(ctx context.Context, model string, msgs []message) (string, error) {
	if model == "" {
		return "", fmt.Errorf("llm: 没有配置 model")
	}
	tokens := c.cfg.MaxTokens
	if tokens <= 0 {
		tokens = 32000
	}
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		content, finish, err := c.once(ctx, model, msgs, tokens)
		if err != nil {
			return "", err
		}
		if finish == "length" {
			lastErr = ErrTruncated
			tokens *= 2
			if tokens > maxTokensCeil {
				tokens = maxTokensCeil
			}
			continue
		}
		if content == "" {
			return "", fmt.Errorf("llm: 返回空内容")
		}
		return content, nil
	}
	return "", lastErr
}

func (c *Client) once(ctx context.Context, model string, msgs []message, tokens int) (string, string, error) {
	payload, err := json.Marshal(request{
		Model:       model,
		Messages:    msgs,
		MaxTokens:   tokens,
		Temperature: c.cfg.Temperature,
	})
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.cfg.BaseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("llm: 请求失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("llm: %d %s", resp.StatusCode, truncate(string(raw), 300))
	}
	var out response
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", "", fmt.Errorf("llm: 响应不是合法 JSON: %w", err)
	}
	if out.Error != nil {
		return "", "", fmt.Errorf("llm: %s", out.Error.Message)
	}
	if len(out.Choices) == 0 {
		return "", "", fmt.Errorf("llm: 没有 choices")
	}
	return out.Choices[0].Message.Content, out.Choices[0].FinishReason, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
