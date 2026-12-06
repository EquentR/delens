package server_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/callerkey"
	"github.com/EquentR/delens/internal/config"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/server"
)

type memLookup struct{ valid map[string]bool }

func (m memLookup) Authenticate(_ context.Context, hash []byte) (domain.CallerKeyIdentity, bool, error) {
	if !m.valid[string(hash)] {
		return domain.CallerKeyIdentity{}, false, nil
	}
	return domain.CallerKeyIdentity{ID: 1, Name: "test"}, true, nil
}

// TestCallerKeyAuth包裹V1 验证 server.New 的 CallerKeyAuth 接线：
// 无效密钥在到达网关前被 401 拒绝，有效密钥放行到下游。
func TestCallerKeyAuth包裹V1(t *testing.T) {
	cfg, err := config.Load(map[string]string{}, nil)
	require.NoError(t, err)

	key, err := callerkey.Generate()
	require.NoError(t, err)
	lookup := memLookup{valid: map[string]bool{string(callerkey.Hash(key)): true}}

	reached := false
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})

	h := server.New(cfg, server.Deps{
		Gateway: gw,
		CallerKeyAuth: func(next http.Handler) http.Handler {
			return callerkey.Middleware(lookup, nil, next)
		},
	})

	// 无 Authorization：拒绝且不进入网关。
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/systemone", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.False(t, reached)

	// 有效密钥：放行。
	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, reached)
}

// TestCallerKeyAuth不影响API路径 验证 /api/* 与 /healthz 不经过调用方鉴权。
func TestCallerKeyAuth不影响API路径(t *testing.T) {
	cfg, err := config.Load(map[string]string{}, nil)
	require.NoError(t, err)

	h := server.New(cfg, server.Deps{
		CallerKeyAuth: func(next http.Handler) http.Handler {
			return callerkey.Middleware(memLookup{valid: map[string]bool{}}, nil, next)
		},
	})

	// healthz 无鉴权要求。
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	assert.Equal(t, http.StatusOK, rec.Code)

	// /api/* 未命中返回 JSON 404 而非鉴权 401（鉴权只作用于 /v1/*）。
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/unknown", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
}
