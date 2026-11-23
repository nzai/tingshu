package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Config 是 tingshu 的全部启动配置。
type Config struct {
	Addr    string  `yaml:"addr"`
	DataDir string  `yaml:"data_dir"`
	Auth    Auth    `yaml:"auth"`
	LLM     LLM     `yaml:"llm"`
	TTS     TTS     `yaml:"tts"`
	Limits  Limits  `yaml:"limits"`
	Poppler Poppler `yaml:"poppler"`
	FFmpeg  FFmpeg  `yaml:"ffmpeg"`
}

// Auth 控制首次访问的 token 与 cookie 时长。
type Auth struct {
	Token     string        `yaml:"token"`
	CookieTTL time.Duration `yaml:"-"`
}

// UnmarshalYAML 让 cookie_ttl 接受 "2160h"。
func (a *Auth) UnmarshalYAML(n *yaml.Node) error {
	var raw struct {
		Token     string `yaml:"token"`
		CookieTTL string `yaml:"cookie_ttl"`
	}
	if err := n.Decode(&raw); err != nil {
		return err
	}
	a.Token = raw.Token
	if raw.CookieTTL != "" {
		d, err := time.ParseDuration(raw.CookieTTL)
		if err != nil {
			return fmt.Errorf("auth.cookie_ttl: %w", err)
		}
		a.CookieTTL = d
	}
	return nil
}

// LLM 指向一个 OpenAI 兼容端点。
type LLM struct {
	BaseURL     string        `yaml:"base_url"`
	APIKey      string        `yaml:"api_key"`
	Model       string        `yaml:"model"`
	VisionModel string        `yaml:"vision_model"`
	MaxTokens   int           `yaml:"max_tokens"`
	Temperature float64       `yaml:"temperature"`
	Timeout     time.Duration `yaml:"-"`
}

// UnmarshalYAML 让 timeout 接受 "10m"。
func (l *LLM) UnmarshalYAML(n *yaml.Node) error {
	var raw struct {
		BaseURL     string  `yaml:"base_url"`
		APIKey      string  `yaml:"api_key"`
		Model       string  `yaml:"model"`
		VisionModel string  `yaml:"vision_model"`
		MaxTokens   int     `yaml:"max_tokens"`
		Temperature float64 `yaml:"temperature"`
		Timeout     string  `yaml:"timeout"`
	}
	if err := n.Decode(&raw); err != nil {
		return err
	}
	l.BaseURL = raw.BaseURL
	l.APIKey = raw.APIKey
	l.Model = raw.Model
	l.VisionModel = raw.VisionModel
	l.MaxTokens = raw.MaxTokens
	l.Temperature = raw.Temperature
	if raw.Timeout != "" {
		d, err := time.ParseDuration(raw.Timeout)
		if err != nil {
			return fmt.Errorf("llm.timeout: %w", err)
		}
		l.Timeout = d
	}
	return nil
}

// TTS 是引擎注册表。Engines 里每一项对应一个可拔插的合成器。
type TTS struct {
	DefaultEngine string   `yaml:"default_engine"`
	DefaultVoice  string   `yaml:"default_voice"`
	DefaultRate   string   `yaml:"default_rate"`
	Workers       int      `yaml:"workers"`
	Engines       []Engine `yaml:"engines"`
}

// Engine 描述一个 TTS 引擎：exec 走子进程协议，http 走远程服务。
type Engine struct {
	ID      string   `yaml:"id"`
	Type    string   `yaml:"type"`
	Command []string `yaml:"command"`
	BaseURL string   `yaml:"base_url"`
}

// Limits 是上传等硬上限。
type Limits struct {
	UploadMB int `yaml:"upload_mb"`
}

// Poppler 是外部命令路径。
type Poppler struct {
	Pdftotext string `yaml:"pdftotext"`
	Pdfimages string `yaml:"pdfimages"`
	Pdfinfo   string `yaml:"pdfinfo"`
}

// FFmpeg 是外部命令路径。
type FFmpeg struct {
	FFmpeg  string `yaml:"ffmpeg"`
	FFprobe string `yaml:"ffprobe"`
}

// Load 读配置并补齐默认值。
func Load(path string) (*Config, error) {
	buf, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读配置 %s: %w", path, err)
	}
	var c Config
	if err := yaml.Unmarshal(buf, &c); err != nil {
		return nil, fmt.Errorf("解析配置 %s: %w", path, err)
	}
	c.applyDefaults()
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) applyDefaults() {
	if c.Addr == "" {
		c.Addr = "127.0.0.1:3999"
	}
	if c.DataDir == "" {
		c.DataDir = "./data"
	}
	if c.Auth.CookieTTL == 0 {
		c.Auth.CookieTTL = 2160 * time.Hour
	}
	if c.LLM.MaxTokens == 0 {
		c.LLM.MaxTokens = 32000
	}
	if c.LLM.Timeout == 0 {
		c.LLM.Timeout = 10 * time.Minute
	}
	if c.LLM.VisionModel == "" {
		c.LLM.VisionModel = c.LLM.Model
	}
	if c.TTS.DefaultEngine == "" {
		c.TTS.DefaultEngine = "edge"
	}
	if c.TTS.DefaultVoice == "" {
		c.TTS.DefaultVoice = "zh-CN-YunxiNeural"
	}
	if c.TTS.DefaultRate == "" {
		c.TTS.DefaultRate = "+8%"
	}
	if c.TTS.Workers == 0 {
		c.TTS.Workers = 2
	}
	if c.Limits.UploadMB == 0 {
		c.Limits.UploadMB = 300
	}
	if c.Poppler.Pdftotext == "" {
		c.Poppler.Pdftotext = "pdftotext"
	}
	if c.Poppler.Pdfimages == "" {
		c.Poppler.Pdfimages = "pdfimages"
	}
	if c.Poppler.Pdfinfo == "" {
		c.Poppler.Pdfinfo = "pdfinfo"
	}
	if c.FFmpeg.FFmpeg == "" {
		c.FFmpeg.FFmpeg = "ffmpeg"
	}
	if c.FFmpeg.FFprobe == "" {
		c.FFmpeg.FFprobe = "ffprobe"
	}
}

func (c *Config) validate() error {
	for _, e := range c.TTS.Engines {
		if e.ID == "" {
			return fmt.Errorf("tts 引擎缺少 id")
		}
		switch e.Type {
		case "exec":
			if len(e.Command) == 0 {
				return fmt.Errorf("tts 引擎 %q: exec 类型必须给 command", e.ID)
			}
		case "http":
			if e.BaseURL == "" {
				return fmt.Errorf("tts 引擎 %q: http 类型必须给 base_url", e.ID)
			}
		default:
			return fmt.Errorf("tts 引擎 %q: 不认识的类型 %q（只支持 exec / http）", e.ID, e.Type)
		}
	}
	return nil
}
