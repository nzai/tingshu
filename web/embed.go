// Package web 把前端文件打进二进制。
package web

import "embed"

// FS 是前端资源。
//
//go:embed index.html app.js style.css library.html library.js icon.svg icon-180.png icon-512.png manifest.webmanifest
var FS embed.FS
