package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

)

// exitError 让命令自己决定退出码：2 = 参数问题，3 = 目标已存在。
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }

func main() {
	var cfgPath string

	root := &cobra.Command{
		Use:           "tingshu",
		Short:         "把 PDF 书讲成音频",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringVar(&cfgPath, "config", "config.yaml", "配置文件路径")

	root.AddCommand(
		newServeCmd(&cfgPath),
		newAddCmd(&cfgPath),
		newRebuildCmd(&cfgPath),
		newVerifyCmd(&cfgPath),
		newAlignASRCmd(&cfgPath),
		newTOCCmd(&cfgPath),
	)

	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		var ee *exitError
		if errors.As(err, &ee) {
			os.Exit(ee.code)
		}
		os.Exit(1)
	}
}
