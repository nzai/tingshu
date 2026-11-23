package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Figure 是一张图及其图注。
type Figure struct {
	File    string `json:"file"`
	Name    string `json:"name"`
	Page    int    `json:"page"`
	Hash    string `json:"hash"`
	Caption string `json:"caption"`
}

// Captioner 是看图说话的能力（llm.Client 满足它）。
type Captioner interface {
	Describe(ctx context.Context, system, user string, imagePNG []byte) (string, error)
}

const captionPromptSystem = `你在给一本投资书配图注。看这张图，用 1~3 句中文说清楚：它在展示什么、读者该看哪里、最该注意的那个细节是什么。
只描述你看见的东西。看不清就说"这张图看不清"，不要猜。`

// CaptionCache 按图片内容哈希缓存图注，跨书、跨章复用。
type CaptionCache struct {
	mu   sync.Mutex
	data map[string]string
}

// NewCaptionCache 建一个空缓存。
func NewCaptionCache() *CaptionCache {
	return &CaptionCache{data: map[string]string{}}
}

// Get 查缓存。
func (c *CaptionCache) Get(hash string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.data[hash]
	return v, ok
}

// Put 写缓存。
func (c *CaptionCache) Put(hash, caption string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data[hash] = caption
}

// Save 落盘到 dir/figcache.json。
func (c *CaptionCache) Save(dir string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	raw, err := json.MarshalIndent(c.data, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "figcache.json"), raw, 0o644)
}

// Load 从 dir/figcache.json 读回。
func (c *CaptionCache) Load(dir string) error {
	raw, err := os.ReadFile(filepath.Join(dir, "figcache.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return json.Unmarshal(raw, &c.data)
}

// DescribeFigures 逐张图写图注。认不出的图留空，不中断。
func DescribeFigures(ctx context.Context, c Captioner, figs []Figure, cache *CaptionCache, dir string,
	onProgress func(done, total int)) ([]Figure, error) {
	out := make([]Figure, len(figs))
	copy(out, figs)
	for i := range out {
		if onProgress != nil {
			onProgress(i, len(out))
		}
		f := &out[i]
		path := f.File
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, filepath.Base(f.File))
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(raw)
		f.Hash = hex.EncodeToString(sum[:8])

		if cached, ok := cache.Get(f.Hash); ok {
			f.Caption = cached
			continue
		}
		caption, err := c.Describe(ctx, captionPromptSystem,
			fmt.Sprintf("这张图在第 %d 页，书名见上下文。它在说什么？", f.Page), raw)
		if err != nil {
			continue // 一张图认不出，不毁整章
		}
		f.Caption = caption
		cache.Put(f.Hash, caption)
	}
	return out, nil
}
