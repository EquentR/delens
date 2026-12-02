// Package server 构建 DeLens 的 Gin 引擎：基础中间件、健康检查与优雅退出。
package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/auth"
	"github.com/EquentR/delens/internal/config"
	"github.com/EquentR/delens/internal/trace"
)

// ReadyCheck 是一项就绪检查，Check 返回错误表示该依赖未就绪。
// 若返回的错误实现了 ReadyReason() string，其返回值会作为未就绪原因出现在 /readyz 响应中；
// 未实现该方法的错误细节不会对外展示。
type ReadyCheck struct {
	Name  string
	Check func(ctx context.Context) error
}

// Deps 是构建引擎所需的依赖。
type Deps struct {
	Logger          *zap.Logger
	ReadinessChecks []ReadyCheck
	// Static 处理非 API 路径（前端静态资源）。为空时这些路径返回 JSON 404。
	Static http.Handler
	// Auth 是 OIDC 初始化服务。非空时挂载 /api/init/* 与 /auth/* 守卫（G3）；为空（例如未配置数据库）时不挂载。
	Auth *auth.InitService
	// Gateway 是决策 API 网关处理器。非空时挂载 /v1/* 路由；为空时 /v1/* 返回 JSON 404。
	Gateway http.Handler
	// CallerKeyAuth 非空时包裹 Gateway：/v1/* 请求先经调用方 API Key 鉴权（ADR-0009）。
	CallerKeyAuth func(http.Handler) http.Handler
	// Admin 是管理控制台 API。非空时挂载 /api/* 管理接口。
	Admin interface{ Mount(*gin.Engine) }
}

const readyCheckTimeout = 3 * time.Second

// New 返回装配好中间件与基础路由的 HTTP 处理器。
// cfg.MaxRequestBytes > 0 时对非 /v1/* 路径（管理与认证入口）强制请求体大小上限；
// /v1/* 决策入口由 gateway.Deps.MaxBodyBytes 与协议插件共同约束，以保留协议风格 413 响应。
func New(cfg config.Config, deps Deps) http.Handler {
	gin.SetMode(gin.ReleaseMode)
	logger := deps.Logger
	if logger == nil {
		logger = zap.NewNop()
	}

	r := gin.New()
	r.HandleMethodNotAllowed = false
	r.Use(traceMiddleware(), accessLog(logger), recovery(logger), maxRequestBytesMiddleware(cfg.MaxRequestBytes))

	if deps.Auth != nil {
		deps.Auth.Mount(r)
	}

	if deps.Admin != nil {
		deps.Admin.Mount(r)
	}

	// 挂载决策 API 网关：处理 /v1/* 路由（POST /v1/systemone、POST /v1/decisions 等）。
	// Gateway 是完整的 http.Handler，负责按路径查找插件；非法路径由 Gateway 自己返回 404。
	// 注意：gin 不修改 c.Request.URL.Path，网关可直接使用原始路径查找插件。
	if deps.Gateway != nil {
		gw := deps.Gateway
		if deps.CallerKeyAuth != nil {
			gw = deps.CallerKeyAuth(gw)
		}
		r.Any("/v1/*path", func(c *gin.Context) {
			gw.ServeHTTP(c.Writer, c.Request)
		})
	}

	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	r.GET("/readyz", readyHandler(deps.ReadinessChecks))

	r.NoRoute(func(c *gin.Context) {
		if deps.Static != nil && !isAPIPath(c.Request.URL.Path) {
			deps.Static.ServeHTTP(c.Writer, c.Request)
			return
		}
		writeError(c, http.StatusNotFound, "not_found", "资源不存在")
	})
	return r
}

func readyHandler(checks []ReadyCheck) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), readyCheckTimeout)
		defer cancel()

		var failed []string
		reasons := map[string]string{}
		for _, chk := range checks {
			if err := chk.Check(ctx); err != nil {
				failed = append(failed, chk.Name)
				// 只展示错误自己声明可公开的原因；其余错误细节可能含地址等信息，不进入响应。
				var pr interface{ ReadyReason() string }
				if errors.As(err, &pr) {
					reasons[chk.Name] = pr.ReadyReason()
				}
			}
		}
		if len(failed) > 0 {
			body := gin.H{"status": "not_ready", "failed": failed}
			if len(reasons) > 0 {
				body["reasons"] = reasons
			}
			c.JSON(http.StatusServiceUnavailable, body)
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	}
}

func traceMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(trace.HeaderName)
		if !trace.Valid(id) {
			id = trace.New()
		}
		c.Header(trace.HeaderName, id)
		c.Request = c.Request.WithContext(trace.WithContext(c.Request.Context(), id))
		c.Next()
	}
}

// accessLog 记录访问日志。只记录方法、路径（不含查询参数）、状态码与耗时，
// 绝不记录请求体、请求头或查询参数，避免敏感原文进入日志。
func accessLog(logger *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		logger.Info("请求完成",
			zap.String("trace_id", trace.FromContext(c.Request.Context())),
			zap.String("method", c.Request.Method),
			zap.String("path", c.Request.URL.Path),
			zap.Int("status", c.Writer.Status()),
			zap.Float64("duration_ms", float64(time.Since(start).Microseconds())/1000),
		)
	}
}

// recovery 捕获 panic，只记录 panic 值的类型与 trace id。panic 的值可能携带请求原文，
// 因此绝不记录其内容。
func recovery(logger *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if rec := recover(); rec != nil {
				logger.Error("请求处理发生 panic",
					zap.String("trace_id", trace.FromContext(c.Request.Context())),
					zap.String("panic_type", fmt.Sprintf("%T", rec)),
				)
				if !c.Writer.Written() {
					writeError(c, http.StatusInternalServerError, "internal_error", "服务内部错误")
				}
				c.Abort()
			}
		}()
		c.Next()
	}
}

func writeError(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": code, "message": message}})
}

// maxRequestBytesMiddleware 对非 /v1/* 路由限制请求体大小（未配置正数时不启用，兼容测试零值 Config）。
func maxRequestBytesMiddleware(limit int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if limit <= 0 || hasPrefixSegment(c.Request.URL.Path, "/v1") {
			c.Next()
			return
		}
		if c.Request.ContentLength > limit {
			writeError(c, http.StatusRequestEntityTooLarge, "body_too_large", "请求体超过大小上限")
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		c.Next()
	}
}

func isAPIPath(p string) bool {
	return hasPrefixSegment(p, "/v1") || hasPrefixSegment(p, "/api") || hasPrefixSegment(p, "/auth")
}

func hasPrefixSegment(p, prefix string) bool {
	if len(p) < len(prefix) || p[:len(prefix)] != prefix {
		return false
	}
	return len(p) == len(prefix) || p[len(prefix)] == '/'
}
