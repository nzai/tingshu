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
	ASR     ASR     `yaml:"asr"`
	Limits  Limits  `yaml:"limits"`
	Poppler Poppler `yaml:"poppler"`
	FFmpeg  FFmpeg  `yaml:"ffmpeg"`
}

// Duration 让 YAML 里直接写 "2160h"、"10m" 这类人类可读的时长。
// 之前是给每个含时长的结构体手写一遍 UnmarshalYAML，等于把字段抄了两遍，
// 加字段时忘了同步就会静默丢值。
type Duration time.Duration

// UnmarshalYAML 解析 "2160h" / "10m" / "90s"。
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var raw string
	if err := n.Decode(&raw); err != nil {
		return err
	}
	if raw == "" {
		*d = 0
		return nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return err
	}
	*d = Duration(parsed)
	return nil
}

// MarshalYAML 回写成人类可读的字符串。
func (d Duration) MarshalYAML() (any, error) { return time.Duration(d).String(), nil }

// Auth 控制首次访问的 token 与 cookie 时长。
type Auth struct {
	Token     string   `yaml:"token"`
	CookieTTL Duration `yaml:"cookie_ttl"`
}

// LLM 指向一个 OpenAI 兼容端点。
type LLM struct {
	BaseURL     string        `yaml:"base_url"`
	APIKey      string        `yaml:"api_key"`
	Model       string        `yaml:"model"`
	VisionModel string        `yaml:"vision_model"`
	MaxTokens   int      `yaml:"max_tokens"`
	Temperature float64  `yaml:"temperature"`
	Timeout     Duration `yaml:"timeout"`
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
	// llama_tts 用：参考音频、语言、界面显示名
	SpeakerRef string `yaml:"speaker_ref"`
	Lang       string `yaml:"lang"`
	Label      string `yaml:"label"`
}

// ASR 是可选的字幕对齐器：把生成的音频送到台式机上的 whisper 转写，
// 用带时间戳的文本校正每句话的起止时间。
type ASR struct {
	Enabled    bool   `yaml:"enabled"`
	SSHHost    string `yaml:"ssh_host"`
	WorkDir    string `yaml:"work_dir"`
	WhisperCLI string `yaml:"whisper_cli"`
	Model      string `yaml:"model"`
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
		c.Auth.CookieTTL = Duration(2160 * time.Hour)
	}
	if c.LLM.MaxTokens == 0 {
		c.LLM.MaxTokens = 32000
	}
	if c.LLM.Timeout == 0 {
		c.LLM.Timeout = Duration(10 * time.Minute)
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
		case "llama_tts":
			if e.BaseURL == "" {
				return fmt.Errorf("tts 引擎 %q: llama_tts 类型必须给 base_url", e.ID)
			}
			if e.SpeakerRef == "" {
				return fmt.Errorf("tts 引擎 %q: llama_tts 类型必须给 speaker_ref（参考音频）", e.ID)
			}
		default:
			return fmt.Errorf("tts 引擎 %q: 不认识的类型 %q（只支持 exec / http / llama_tts）", e.ID, e.Type)
		}
	}
	return nil
}
