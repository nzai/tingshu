// Package web 把前端三个文件打进二进制。
package web

import "embed"

// FS 是前端资源。
//
//go:embed index.html theme.html app.js style.css icon.svg icon-180.png icon-512.png manifest.webmanifest
var FS embed.FS
