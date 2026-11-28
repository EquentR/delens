// Package server 构建 DeLens 的 Gin 引擎：基础中间件、健康检查与优雅退出。
package server

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/config"
	"github.com/EquentR/delens/internal/trace"
)

// ReadyCheck 是一项就绪检查，Check 返回错误表示该依赖未就绪。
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
}

const readyCheckTimeout = 3 * time.Second

// New 返回装配好中间件与基础路由的 HTTP 处理器。
// cfg 目前尚未被读取，后续任务（请求体上限等）会使用它。
func New(cfg config.Config, deps Deps) http.Handler {
	gin.SetMode(gin.ReleaseMode)
	logger := deps.Logger
	if logger == nil {
		logger = zap.NewNop()
	}

	r := gin.New()
	r.HandleMethodNotAllowed = false
	r.Use(traceMiddleware(), accessLog(logger), recovery(logger))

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
		for _, chk := range checks {
			if err := chk.Check(ctx); err != nil {
				failed = append(failed, chk.Name)
			}
		}
		if len(failed) > 0 {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready", "failed": failed})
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

func isAPIPath(p string) bool {
	return hasPrefixSegment(p, "/v1") || hasPrefixSegment(p, "/api") || hasPrefixSegment(p, "/auth")
}

func hasPrefixSegment(p, prefix string) bool {
	if len(p) < len(prefix) || p[:len(prefix)] != prefix {
		return false
	}
	return len(p) == len(prefix) || p[len(prefix)] == '/'
}
