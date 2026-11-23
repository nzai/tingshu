// Package web 把前端三个文件打进二进制。
package web

import "embed"

// FS 是前端资源。
//
//go:embed index.html app.js style.css
var FS embed.FS
