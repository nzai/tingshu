package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTempConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadAppliesDefaults(t *testing.T) {
	p := writeTempConfig(t, "data_dir: /tmp/x\nllm:\n  model: m1\n")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.TTS.Workers != 2 {
		t.Fatalf("workers = %d, want 2", c.TTS.Workers)
	}
	if c.Poppler.Pdftotext != "pdftotext" {
		t.Fatalf("pdftotext = %q", c.Poppler.Pdftotext)
	}
	if c.LLM.MaxTokens != 32000 {
		t.Fatalf("max_tokens = %d, want 32000", c.LLM.MaxTokens)
	}
	if c.TTS.DefaultVoice != "zh-CN-YunxiNeural" || c.TTS.DefaultRate != "+8%" {
		t.Fatalf("默认音色没补上: %q %q", c.TTS.DefaultVoice, c.TTS.DefaultRate)
	}
	if c.TTS.DefaultEngine != "edge" {
		t.Fatalf("default engine = %q, want edge", c.TTS.DefaultEngine)
	}
}

func TestLoadParsesDurationAndEngines(t *testing.T) {
	p := writeTempConfig(t, `
data_dir: /tmp/x
auth:
  token: abc
  cookie_ttl: 2160h
llm:
  base_url: http://127.0.0.1:3425/v1
  model: m1
tts:
  default_engine: edge
  engines:
    - id: edge
      type: exec
      command: [python, tools/edge_bridge.py]
    - id: cloud
      type: http
      base_url: http://127.0.0.1:5055
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(c.Auth.CookieTTL) != 2160*time.Hour {
		t.Fatalf("cookie_ttl = %v", c.Auth.CookieTTL)
	}
	if len(c.TTS.Engines) != 2 {
		t.Fatalf("engines = %d, want 2", len(c.TTS.Engines))
	}
	if got := c.TTS.Engines[0].Command; len(got) != 2 || got[1] != "tools/edge_bridge.py" {
		t.Fatalf("command = %v", got)
	}
	if c.TTS.Engines[1].BaseURL != "http://127.0.0.1:5055" {
		t.Fatalf("base_url = %q", c.TTS.Engines[1].BaseURL)
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Fatal("want error for missing config")
	}
}

func TestLoadRejectsUnknownEngineType(t *testing.T) {
	p := writeTempConfig(t, `
data_dir: /tmp/x
tts:
  engines:
    - id: x
      type: carrier-pigeon
`)
	if _, err := Load(p); err == nil {
		t.Fatal("want error for unknown engine type")
	}
}

func TestLoadMinimalServeConfig(t *testing.T) {
	p := writeTempConfig(t, "addr: 127.0.0.1:3999\ndata_dir: ./data\nauth:\n  cookie_ttl: 2160h\n")
	c, err := Load(p)
	if err != nil {
		t.Fatalf("serve 最小配置应能加载: %v", err)
	}
	if c.Addr != "127.0.0.1:3999" || c.DataDir != "./data" || time.Duration(c.Auth.CookieTTL) != 2160*time.Hour {
		t.Fatalf("minimal config = %+v", c)
	}
}

func TestExampleConfigLoads(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatalf("config.example.yaml 必须可加载: %v", err)
	}
	if c.Addr == "" || c.DataDir == "" {
		t.Fatalf("示例缺少 serve 必需默认字段: %+v", c)
	}
}

func TestExampleConfigIsServeOnly(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"llm:", "tts:", "asr:", "poppler:", "ffmpeg:"} {
		if strings.Contains(string(raw), field) {
			t.Fatalf("serve 示例不应包含生成配置 %q", field)
		}
	}
}
