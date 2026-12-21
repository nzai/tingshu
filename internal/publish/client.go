package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Client 是发布契约的 HTTP 客户端。所有请求带 Bearer token。
type Client struct {
	baseURL string
	token   string
	hc      *http.Client
}

// NewClient 建客户端；baseURL 末尾的 / 会被去掉。
func NewClient(baseURL, token string) *Client {
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), token: token, hc: &http.Client{}}
}

func (c *Client) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	return req, nil
}

func (c *Client) send(req *http.Request, out any) error {
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if readErr == nil {
			var er ErrorResponse
			if json.Unmarshal(raw, &er) == nil && er.Error != "" {
				return &APIError{StatusCode: resp.StatusCode, Code: er.Error, Detail: er.Detail}
			}
		}
		return &APIError{StatusCode: resp.StatusCode, Code: "http_error"}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) do(ctx context.Context, method, path string, body io.Reader, out any) error {
	req, err := c.newRequest(ctx, method, path, body)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.send(req, out)
}

// BookStatus 查询整本书各章的已持久化状态与内容哈希。
func (c *Client) BookStatus(ctx context.Context, author, title string) (*BookStatus, error) {
	path := "/api/publish/books/" + url.PathEscape(author) + "/" + url.PathEscape(title)
	var out BookStatus
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Begin 开始或重开某章上传。
func (c *Client) Begin(ctx context.Context, author, title string, num int, m ChapterManifest) (*BeginResponse, error) {
	body, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	path := "/api/publish/books/" + url.PathEscape(author) + "/" + url.PathEscape(title) +
		"/chapters/" + strconv.Itoa(num) + "/begin"
	var out BeginResponse
	if err := c.do(ctx, http.MethodPost, path, bytes.NewReader(body), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

type countReader struct {
	r       io.Reader
	onBytes func(sent int64)
	sent    int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.sent += int64(n)
		if c.onBytes != nil {
			c.onBytes(c.sent)
		}
	}
	return n, err
}

// UploadFile 把单个文件原样 PUT 到暂存会话；onBytes 收到累计已发送字节数。
func (c *Client) UploadFile(ctx context.Context, uploadID string, e FileEntry, r io.Reader, onBytes func(sent int64)) error {
	path := "/api/publish/uploads/" + url.PathEscape(uploadID) + "/files/" + url.PathEscape(e.Path) +
		"?" + url.Values{"sha256": {e.SHA256}}.Encode()
	req, err := c.newRequest(ctx, http.MethodPut, path, &countReader{r: r, onBytes: onBytes})
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	if e.Size >= 0 {
		req.ContentLength = e.Size
	}
	return c.send(req, nil)
}

// Commit 校验整个暂存会话并提交章节。
func (c *Client) Commit(ctx context.Context, uploadID string) (*CommitResponse, error) {
	path := "/api/publish/uploads/" + url.PathEscape(uploadID) + "/commit"
	var out CommitResponse
	if err := c.do(ctx, http.MethodPost, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Abort 主动中止上传会话。
func (c *Client) Abort(ctx context.Context, uploadID string) error {
	path := "/api/publish/uploads/" + url.PathEscape(uploadID) + "/abort"
	return c.do(ctx, http.MethodPost, path, nil, nil)
}
