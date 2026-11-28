package callerkey_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/callerkey"
)

type fakeLookup struct {
	valid map[string]bool
	err   error
}

func (f fakeLookup) Authenticate(_ context.Context, hash []byte) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	return f.valid[string(hash)], nil
}

func keyWithHash(t *testing.T) (string, []byte) {
	t.Helper()
	key, err := callerkey.Generate()
	require.NoError(t, err)
	return key, callerkey.Hash(key)
}

func serveRequest(lookup callerkey.Lookup, onError func(error), next http.Handler) func(*http.Request) *httptest.ResponseRecorder {
	h := callerkey.Middleware(lookup, onError, next)
	return func(req *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
}

func TestMiddleware缺失Authorization拒绝且不进入下游(t *testing.T) {
	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true })
	h := callerkey.Middleware(fakeLookup{}, nil, next)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/systemone", nil))

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.False(t, reached)

	var body struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "invalid_request_error", body.Error.Type)
	assert.Equal(t, "invalid_api_key", body.Error.Code)
	assert.NotEmpty(t, body.Error.Message)
}

func TestMiddleware形状非法的密钥拒绝(t *testing.T) {
	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true })
	h := callerkey.Middleware(fakeLookup{}, nil, next)

	for _, header := range []string{
		"Basic abc",
		"Bearer",
		"Bearer not-a-valid-key",
		"Bearer sk-xxxxxxxx",
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/decisions", nil)
		req.Header.Set("Authorization", header)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, header)
	}
	assert.False(t, reached)
}

func TestMiddleware不存在或禁用的密钥拒绝(t *testing.T) {
	key, hash := keyWithHash(t)
	// valid 为空：任何密钥都视为不存在/禁用。
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("不应进入下游") })
	h := callerkey.Middleware(fakeLookup{valid: map[string]bool{}}, nil, next)

	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	_ = hash
}

func TestMiddleware有效密钥放行(t *testing.T) {
	key, hash := keyWithHash(t)
	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})
	lookup := fakeLookup{valid: map[string]bool{string(hash): true}}
	h := callerkey.Middleware(lookup, nil, next)

	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, reached)
}

func TestMiddleware查询出错拒绝并回调(t *testing.T) {
	key, _ := keyWithHash(t)
	dbErr := errors.New("数据库连接失败（含敏感细节）")
	var reported error
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("不应进入下游") })
	h := callerkey.Middleware(fakeLookup{err: dbErr}, func(err error) { reported = err }, next)

	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.ErrorIs(t, reported, dbErr)
	// 响应不暴露内部错误细节。
	assert.NotContains(t, rec.Body.String(), "敏感细节")
}

func TestMiddleware响应不区分禁用与不存在(t *testing.T) {
	key, _ := keyWithHash(t)
	// 两种情形都走同一 lookup=false 路径，响应体一致。
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	h := callerkey.Middleware(fakeLookup{valid: map[string]bool{}}, nil, next)

	req := httptest.NewRequest(http.MethodPost, "/v1/decisions", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Contains(t, rec.Body.String(), "invalid_api_key")
}
