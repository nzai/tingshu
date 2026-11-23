package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/nzai/tingshu/internal/config"
)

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
		&cobra.Command{
			Use:   "serve",
			Short: "启动听书网站",
			RunE: func(cmd *cobra.Command, _ []string) error {
				if _, err := config.Load(cfgPath); err != nil {
					return err
				}
				return fmt.Errorf("serve 还没实现（计划二）")
			},
		},
		&cobra.Command{
			Use:   "add <book.pdf>",
			Short: "把一本 PDF 做成内容包",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, _ []string) error {
				if _, err := config.Load(cfgPath); err != nil {
					return err
				}
				return fmt.Errorf("add 还没实现")
			},
		},
		&cobra.Command{
			Use:   "rebuild",
			Short: "重跑某本书（可按章、按步骤）",
			RunE: func(cmd *cobra.Command, _ []string) error {
				if _, err := config.Load(cfgPath); err != nil {
					return err
				}
				return fmt.Errorf("rebuild 还没实现")
			},
		},
	)

	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}
