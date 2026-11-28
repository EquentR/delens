package webui_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/EquentR/delens/internal/config"
	"github.com/EquentR/delens/internal/server"
	"github.com/EquentR/delens/internal/webui"
)

// get 对处理器发起一次 GET 请求并返回记录结果。
func get(h http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// 未构建前端（只有 .gitkeep 占位）时，根路径返回中文占位页。
func TestNewHandler_未构建时返回中文占位页(t *testing.T) {
	h := webui.NewHandler(fstest.MapFS{".gitkeep": {}})

	rec := get(h, "/")

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q，期望 text/html", ct)
	}
	if !strings.Contains(rec.Body.String(), "前端尚未构建") {
		t.Errorf("占位页应包含“前端尚未构建”，实际：%q", rec.Body.String())
	}
}

// 已构建前端时，根路径返回 index.html。
func TestNewHandler_已构建时根路径返回index(t *testing.T) {
	h := webui.NewHandler(fstest.MapFS{
		"index.html": {Data: []byte("<!doctype html><title>真实前端</title>")},
	})

	rec := get(h, "/")

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q，期望 text/html", ct)
	}
	if body := rec.Body.String(); !strings.Contains(body, "真实前端") || strings.Contains(body, "前端尚未构建") {
		t.Errorf("应返回 index.html 而非占位页，实际：%q", body)
	}
}

// 已构建时的路径行为：静态资源、SPA 回退、带扩展名的缺失资源。
func TestNewHandler_已构建时的路径行为(t *testing.T) {
	h := webui.NewHandler(fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><title>真实前端</title>")},
		"assets/app.js": {Data: []byte("console.log('app')")},
		"favicon.svg":   {Data: []byte("<svg xmlns='http://www.w3.org/2000/svg'/>")},
	})

	tests := []struct {
		name       string
		path       string
		wantStatus int
		wantType   string // Content-Type 前缀
		wantBody   string // 响应体需包含的片段
	}{
		{"静态脚本", "/assets/app.js", 200, "text/javascript", "console.log('app')"},
		{"静态图标", "/favicon.svg", 200, "image/svg+xml", "<svg"},
		{"前端路由回退到index", "/init", 200, "text/html", "真实前端"},
		{"多级前端路由回退到index", "/settings/users/", 200, "text/html", "真实前端"},
		{"缺失的带扩展名资源返回404", "/assets/missing.js", 404, "", ""},
		{"缺失的根级带扩展名资源返回404", "/robots.txt", 404, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := get(h, tt.path)

			if rec.Code != tt.wantStatus {
				t.Fatalf("GET %s 状态码 = %d，期望 %d", tt.path, rec.Code, tt.wantStatus)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, tt.wantType) {
				t.Errorf("GET %s Content-Type = %q，期望前缀 %q", tt.path, ct, tt.wantType)
			}
			if !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("GET %s 响应体 = %q，期望包含 %q", tt.path, rec.Body.String(), tt.wantBody)
			}
		})
	}
}

// 通过 server.New + webui.Handler() 验证分流：API 路径未命中时必须返回 JSON 404，
// 绝不回退到前端页面；非 API 路径由前端处理。结果与前端是否已构建无关。
func TestServer集成_API路径不回退前端(t *testing.T) {
	h := server.New(config.Config{}, server.Deps{Static: webui.Handler()})

	tests := []struct {
		name       string
		path       string
		wantStatus int
		wantJSON   bool
	}{
		{"v1未命中为JSON404", "/v1/unknown", 404, true},
		{"api未命中为JSON404", "/api/unknown", 404, true},
		{"auth未命中为JSON404", "/auth/unknown", 404, true},
		{"v1根路径为JSON404", "/v1", 404, true},
		{"健康检查不受影响", "/healthz", 200, true},
		{"根路径由前端处理", "/", 200, false},
		{"前端路由由前端处理", "/login", 200, false},
		{"相似前缀不是API路径", "/apix", 200, false},
		{"缺失的静态资源为404", "/assets/missing.js", 404, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := get(h, tt.path)

			if rec.Code != tt.wantStatus {
				t.Fatalf("GET %s 状态码 = %d，期望 %d", tt.path, rec.Code, tt.wantStatus)
			}
			ct := rec.Header().Get("Content-Type")
			if tt.wantJSON {
				if !strings.HasPrefix(ct, "application/json") {
					t.Errorf("GET %s Content-Type = %q，期望 application/json", tt.path, ct)
				}
				if strings.Contains(rec.Body.String(), "<html") {
					t.Errorf("GET %s 不应返回前端页面：%q", tt.path, rec.Body.String())
				}
			} else if strings.HasPrefix(ct, "application/json") {
				t.Errorf("GET %s 不应返回 JSON：%q", tt.path, rec.Body.String())
			}
		})
	}

	rec := get(h, "/v1/unknown")
	if want := `"code":"not_found"`; !strings.Contains(rec.Body.String(), want) {
		t.Errorf("API 404 响应体 = %q，期望包含 %s", rec.Body.String(), want)
	}
}
