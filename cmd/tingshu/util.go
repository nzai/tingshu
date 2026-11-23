package main

import (
	"encoding/json"
	"os"
	"time"

	"github.com/nzai/tingshu/internal/config"
)

var started = time.Now()

func elapsed() string {
	d := time.Since(started)
	return fmtDuration(d)
}

func fmtDuration(d time.Duration) string {
	s := int(d.Seconds())
	return twoDigits(s/60) + ":" + twoDigits(s%60)
}

func twoDigits(n int) string {
	if n < 10 {
		return "0" + string(rune('0'+n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

func loadConfig(path string) (string, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return "", err
	}
	return cfg.DataDir, nil
}

func writeJSONFile(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}
