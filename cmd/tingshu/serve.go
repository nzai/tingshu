package main

import (
	"fmt"
	"net"
	"net/http"
	"os"

	"github.com/spf13/cobra"

	"github.com/nzai/tingshu/internal/config"
	"github.com/nzai/tingshu/internal/llm"
	"github.com/nzai/tingshu/internal/pdf"
	"github.com/nzai/tingshu/internal/pipeline"
	"github.com/nzai/tingshu/internal/tts"
	"github.com/nzai/tingshu/internal/server"
	"github.com/nzai/tingshu/web"
)

func newServeCmd(cfgPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "启动听书网站",
		RunE: func(_ *cobra.Command, _ []string) error {
			return runServe(*cfgPath)
		},
	}
}

func runServe(cfgPath string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	auth, err := server.NewAuthenticator(cfg.Auth.Token, cfg.DataDir, cfg.Auth.CookieTTL)
	if err != nil {
		return err
	}
	engines, err := tts.Build(cfg.TTS)
	if err != nil {
		return err
	}
	engine, err := tts.Pick(engines, cfg.TTS.DefaultEngine)
	if err != nil {
		return err
	}
	deps := pipeline.Deps{
		LLM: llm.New(cfg.LLM), PDF: pdf.NewRunner(cfg.Poppler), TTS: engine,
		Workers: cfg.TTS.Workers, FFmpeg: cfg.FFmpeg.FFmpeg, FFprobe: cfg.FFmpeg.FFprobe,
	}
	srv := server.New(cfg, auth, web.FS, deps)

	host, port, _ := net.SplitHostPort(cfg.Addr)
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	fmt.Fprintf(os.Stderr, "听书服务已启动\n  带 token 的地址：http://%s:%s/?token=%s\n", host, port, auth.Token)
	return http.ListenAndServe(cfg.Addr, srv.Handler())
}
