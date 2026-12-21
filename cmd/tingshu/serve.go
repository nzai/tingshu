package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/nzai/tingshu/internal/config"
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
	auth, err := server.NewAuthenticator(cfg.Auth.Token, cfg.DataDir, time.Duration(cfg.Auth.CookieTTL))
	if err != nil {
		return err
	}
	deps, err := newDeps(cfg, nil)
	if err != nil {
		return err
	}
	srv := server.New(cfg, auth, web.FS, deps)

	host, port, _ := net.SplitHostPort(cfg.Addr)
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	fmt.Fprintf(os.Stderr, "听书服务已启动\n  带 token 的地址：http://%s:%s/?token=%s\n", host, port, auth.Token)
	return http.ListenAndServe(cfg.Addr, srv.Handler())
}
