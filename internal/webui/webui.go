// Package webui 内嵌并提供前端静态资源。
//
// 前端构建产物输出到 internal/webui/assets（由 web/ 的 npm run build 生成）。
// 未构建时 assets 中只有 .gitkeep 占位，此时服务一个中文占位页，
// 因此 go build 在没有前端构建产物时依然成功。
package webui

import (
	"bytes"
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed all:assets
var embedded embed.FS

const placeholderHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<title>DeLens / 决镜</title>
</head>
<body>
<h1>DeLens / 决镜</h1>
<p>前端尚未构建。请先在 web/ 目录执行 <code>npm ci &amp;&amp; npm run build</code>，然后重新编译服务。</p>
<p>开发时可运行 <code>npm run dev</code>，通过 Vite 代理访问本机 Go 服务。</p>
</body>
</html>
`

// Handler 返回服务内嵌前端资源的处理器。
func Handler() http.Handler {
	sub, err := fs.Sub(embedded, "assets")
	if err != nil {
		// assets 目录由 go:embed 保证存在，这里不可达。
		panic(err)
	}
	return NewHandler(sub)
}

// NewHandler 返回基于 fsys 的前端处理器：
//   - 存在的文件按扩展名返回对应内容类型；
//   - 不存在且带扩展名的路径（缺失的静态资源）返回 404；
//   - 其余路径视为前端路由，回退到 index.html（SPA 回退）；
//   - fsys 中没有 index.html（未构建前端）时，回退内容为中文占位页。
func NewHandler(fsys fs.FS) http.Handler {
	index, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		index = []byte(placeholderHTML)
	}
	serveIndex := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// index.html 引用带内容哈希的资源，必须每次重新校验，避免升级后加载旧页面。
		w.Header().Set("Cache-Control", "no-cache")
		// 显式写 200：Gin 在 NoRoute 中会预设 404，不显式写状态码会把页面以 404 返回。
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(index)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name != "" && name != "index.html" {
			if data, err := fs.ReadFile(fsys, name); err == nil {
				serveFile(w, r, name, data)
				return
			}
			if path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
		}
		serveIndex(w)
	})
}

func serveFile(w http.ResponseWriter, r *http.Request, name string, data []byte) {
	if strings.HasPrefix(name, "assets/") {
		// Vite 输出的 assets/ 文件名带内容哈希，可长期缓存。
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

func init() {
	// 不依赖操作系统（如 Windows 注册表）的 MIME 配置，保证内容类型稳定。
	for ext, typ := range map[string]string{
		".js":   "text/javascript; charset=utf-8",
		".mjs":  "text/javascript; charset=utf-8",
		".css":  "text/css; charset=utf-8",
		".svg":  "image/svg+xml",
		".json": "application/json",
	} {
		_ = mime.AddExtensionType(ext, typ)
	}
}
