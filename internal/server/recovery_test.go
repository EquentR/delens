package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type sensitiveValue struct{ raw string }

func (s sensitiveValue) String() string { return s.raw }

func TestRecovery_panic时日志只记录类型而不记录值(t *testing.T) {
	const sentinel = "SENTINEL-RAW-7f3a"
	panicValues := map[string]any{
		"字符串":   "解析请求失败：" + sentinel,
		"error": assert.AnError,
		"自定义类型": sensitiveValue{raw: sentinel},
		"map":   map[string]string{"body": sentinel},
	}
	for name, v := range panicValues {
		t.Run(name, func(t *testing.T) {
			core, logs := observer.New(zap.DebugLevel)
			gin.SetMode(gin.ReleaseMode)
			r := gin.New()
			r.Use(traceMiddleware(), recovery(zap.New(core)))
			r.GET("/boom", func(c *gin.Context) { panic(v) })

			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))

			assert.Equal(t, http.StatusInternalServerError, rec.Code)
			assert.Contains(t, rec.Header().Get("Content-Type"), "application/json")
			assert.NotContains(t, rec.Body.String(), sentinel)

			entries := logs.FilterMessage("请求处理发生 panic").All()
			require.Len(t, entries, 1)
			fields := entries[0].ContextMap()
			assert.NotEmpty(t, fields["panic_type"], "应记录 panic 的类型")
			assert.NotContains(t, fields, "panic", "不得以任何形式记录 panic 的值")
			for _, e := range logs.All() {
				assert.NotContains(t, e.Message, sentinel)
				for k, val := range e.ContextMap() {
					assert.NotContains(t, k, sentinel)
					assert.NotContains(t, fmt.Sprint(val), sentinel)
				}
			}
		})
	}
}
