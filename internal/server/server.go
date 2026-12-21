package server

import (
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nzai/tingshu/internal/config"
	"github.com/nzai/tingshu/internal/publish"
)

// Server 把书库、认证与静态前端拼成一个 http.Handler。
type Server struct {
	cfg     *config.Config
	auth    *Authenticator
	web     fs.FS
	logFile *os.File
	logMu   sync.Mutex

	mu                    sync.Mutex
	now                   func() time.Time
	maxUploadFileBytes    int64
	maxUploadSessionBytes int64
	maxActiveUploads      int
	recoverErr            error

	// 测试注入钩子；nil 时分别走 os.Rename / store.Save。
	renameFn    func(old, new string) error
	saveStateFn func(path string, st chapterState) error
}

// New 建服务。
func New(cfg *config.Config, auth *Authenticator, web fs.FS) *Server {
	s := &Server{
		cfg: cfg, auth: auth, web: web,
		now:                   time.Now,
		maxUploadFileBytes:    defaultMaxUploadFileBytes,
		maxUploadSessionBytes: defaultMaxUploadSessionBytes,
		maxActiveUploads:      defaultMaxActiveUploads,
	}
	if f, err := os.OpenFile(filepath.Join(cfg.DataDir, "access.log"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		s.logFile = f
	}
	s.recoverErr = s.recoverUploading()
	if s.recoverErr != nil {
		s.logf("recoverUploading: %v\n", s.recoverErr)
	}
	return s
}

// logf 写一行到 data/access.log（没有日志文件时忽略）。
func (s *Server) logf(format string, args ...any) {
	if s.logFile == nil {
		return
	}
	s.logMu.Lock()
	defer s.logMu.Unlock()
	fmt.Fprintf(s.logFile, format, args...)
}

// Handler 组装路由与中间件。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/library", s.handleLibraryPage)
	mux.HandleFunc("/api/library", s.handleLibrary)
	mux.HandleFunc("/api/chapter", s.handleChapter)
	mux.HandleFunc("/api/audio", s.handleAudio)
	mux.HandleFunc("/api/fig", s.handleFigure)

	browser := s.withAuth(mux)
	publishAPI := s.withBearer(http.HandlerFunc(s.publishRouter))
	adminAPI := s.withBrowserOrBearer(http.HandlerFunc(s.adminRouter))
	dispatch := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		escaped := r.URL.EscapedPath()
		if strings.HasPrefix(escaped, publishPathPrefix) {
			publishAPI.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(escaped, adminPathPrefix) {
			adminAPI.ServeHTTP(w, r)
			return
		}
		browser.ServeHTTP(w, r)
	})
	return s.withAccessLog(dispatch)
}

// withBearer 只接受 Authorization: Bearer <token>；cookie 与 ?token= 一律不认。
func (s *Server) withBearer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const prefix = "Bearer "
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, prefix) ||
			!s.auth.CheckToken(strings.TrimPrefix(header, prefix)) {
			writePublishJSON(w, http.StatusUnauthorized, publish.ErrorResponse{Error: "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withBrowserOrBearer 是维护 API 的认证：带 Authorization 头时只接受合法
// Bearer <token>（失败 401，不回退 cookie）；否则依次接受有效 cookie 与
// 有效的 ?token= 查询参数（不重定向，顺手下发 cookie）。
func (s *Server) withBrowserOrBearer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Header["Authorization"]; ok {
			const prefix = "Bearer "
			header := r.Header.Get("Authorization")
			if !strings.HasPrefix(header, prefix) ||
				!s.auth.CheckToken(strings.TrimPrefix(header, prefix)) {
				writeErr(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		now := time.Now()
		if c, err := r.Cookie(cookieName); err == nil && s.auth.Valid(c.Value, now) {
			next.ServeHTTP(w, r)
			return
		}
		if token := r.URL.Query().Get("token"); token != "" {
			if !s.auth.CheckToken(token) {
				writeErr(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			http.SetCookie(w, &http.Cookie{
				Name: cookieName, Value: s.auth.Issue(now),
				Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
				Secure: r.Header.Get("X-Forwarded-Proto") == "https",
				MaxAge: int(s.auth.TTL.Seconds()),
			})
			next.ServeHTTP(w, r)
			return
		}
		writeErr(w, http.StatusUnauthorized, "unauthorized")
	})
}

// withAccessLog 把每条请求写进 data/access.log，手机上出问题时能看出是哪一步断了。
func (s *Server) withAccessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: 200}
		next.ServeHTTP(rec, r)
		s.logf("%s\t%d\t%s\t%s\t%s\n",
			time.Now().Format("2006-01-02 15:04:05"), rec.status,
			r.Method, r.URL.Path, r.UserAgent())
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// withAuth 处理 token 换 cookie，并校验其余请求。
func (s *Server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()

		if token := r.URL.Query().Get("token"); token != "" {
			if !s.auth.CheckToken(token) {
				http.Error(w, "token 不对", http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{
				Name: cookieName, Value: s.auth.Issue(now),
				Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
				Secure: r.Header.Get("X-Forwarded-Proto") == "https",
				MaxAge: int(s.auth.TTL.Seconds()),
			})
			// 把 token 从地址栏去掉
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}

		if c, err := r.Cookie(cookieName); err == nil && s.auth.Valid(c.Value, now) {
			next.ServeHTTP(w, r)
			return
		}
		http.Error(w, "需要登录：用带 ?token= 的地址打开一次", http.StatusUnauthorized)
	})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		s.serveAsset(w, r)
		return
	}
	raw, err := fs.ReadFile(s.web, "index.html")
	if err != nil {
		http.Error(w, "前端没打包进来", http.StatusInternalServerError)
		return
	}
	// 不做缓存：手机 Safari 会缓存旧 JS，导致"电脑正常、手机白屏"这种幽灵问题
	w.Header().Set("Cache-Control", "no-store, must-revalidate")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(raw)
}

func (s *Server) handleLibraryPage(w http.ResponseWriter, r *http.Request) {
	raw, err := fs.ReadFile(s.web, "library.html")
	if err != nil {
		http.Error(w, "前端没打包进来", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store, must-revalidate")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(raw)
}

func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	raw, err := fs.ReadFile(s.web, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store, must-revalidate")
	switch {
	case strings.HasSuffix(name, ".js"):
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	case strings.HasSuffix(name, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case strings.HasSuffix(name, ".svg"):
		w.Header().Set("Content-Type", "image/svg+xml")
	case strings.HasSuffix(name, ".png"):
		w.Header().Set("Content-Type", "image/png")
	case strings.HasSuffix(name, ".webmanifest"):
		w.Header().Set("Content-Type", "application/manifest+json")
	}
	w.Write(raw)
}
