package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nzai/tingshu/internal/config"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return New(config.LLM{
		BaseURL:   srv.URL,
		Model:     "m1",
		MaxTokens: 1000,
		Timeout:   config.Duration(5 * time.Second),
	})
}

func chatReply(content, finish string) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{{
			"finish_reason": finish,
			"message":       map[string]string{"content": content},
		}},
	})
	return string(b)
}

func TestChatRetriesOnTruncationAndDoublesMaxTokens(t *testing.T) {
	var calls int
	var secondMaxTokens float64
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			MaxTokens int `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if calls == 1 {
			w.Write([]byte(chatReply("半句话", "length")))
			return
		}
		secondMaxTokens = float64(body.MaxTokens)
		w.Write([]byte(chatReply("完整的稿子。", "stop")))
	})

	got, err := c.Chat(context.Background(), "sys", "user")
	if err != nil {
		t.Fatal(err)
	}
	if got != "完整的稿子。" {
		t.Fatalf("got %q", got)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
	if secondMaxTokens != 2000 {
		t.Fatalf("第二次 max_tokens = %v, want 2000", secondMaxTokens)
	}
}

func TestChatReturnsErrTruncatedAfterRepeatedTruncation(t *testing.T) {
	var calls int
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Write([]byte(chatReply("还是半句", "length")))
	})
	_, err := c.Chat(context.Background(), "s", "u")
	if !errors.Is(err, ErrTruncated) {
		t.Fatalf("err = %v, want ErrTruncated", err)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
}

func TestChatRejectsEmptyContent(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(chatReply("", "stop")))
	})
	if _, err := c.Chat(context.Background(), "s", "u"); err == nil {
		t.Fatal("空内容应报错")
	}
}

func TestDescribeSendsImage(t *testing.T) {
	var sawImage bool
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content []struct {
					Type     string `json:"type"`
					ImageURL struct {
						URL string `json:"url"`
					} `json:"image_url"`
				} `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, m := range body.Messages {
			for _, c := range m.Content {
				if c.Type == "image_url" && len(c.ImageURL.URL) > 20 {
					sawImage = true
				}
			}
		}
		w.Write([]byte(chatReply("三条均线向上发散。", "stop")))
	})

	got, err := c.Describe(context.Background(), "看图说话", "这张图在讲什么", []byte{0x89, 0x50, 0x4e, 0x47})
	if err != nil {
		t.Fatal(err)
	}
	if !sawImage {
		t.Fatal("请求里没有 image_url")
	}
	if got != "三条均线向上发散。" {
		t.Fatalf("got %q", got)
	}
}

func TestDescribeTimesOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		w.Write([]byte(chatReply("太晚了", "stop")))
	}))
	defer srv.Close()
	c := New(config.LLM{BaseURL: srv.URL, Model: "m", Timeout: config.Duration(10 * time.Second)})
	old := visionTimeout
	visionTimeout = 150 * time.Millisecond
	defer func() { visionTimeout = old }()

	start := time.Now()
	if _, err := c.Describe(context.Background(), "s", "u", []byte("x")); err == nil {
		t.Fatal("看图超时必须报错，不能挂在一次调用上十几分钟")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("超时没生效: %v", time.Since(start))
	}
}
