package adminapi_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adminapi"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/upstream"
)

func newUpstreamTestAPI(ups *fakeUpstreamStore, pool adminapi.UpstreamPoolStatus) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := adminapi.New(adminapi.Deps{
		Auth:                   fakeAuthz{},
		Keys:                   &fakeKeys{},
		Upstream:               ups,
		UpstreamPool:           pool,
		DefaultUpstreamTimeout: 5 * time.Second,
		AppKey:                 testAppKey,
	})
	api.Mount(r)
	return r
}

func TestListUpstreams_返回账号与熔断状态且绝不回显凭证(t *testing.T) {
	openUntil := time.Date(2026, 12, 6, 12, 30, 0, 0, time.UTC)
	ups := &fakeUpstreamStore{
		effective: []store.EffectiveUpstreamAccount{
			{
				UpstreamAccount: store.UpstreamAccount{
					ID: 1, Protocol: "systemone", Name: "主节点", BaseURL: "https://s1.example.com/v1",
					TimeoutMS: 5000, Model: "glm-5", Priority: 100, Weight: 2, Enabled: true, HasCredential: true,
				},
				Credential: "super-secret-token",
			},
			{
				UpstreamAccount: store.UpstreamAccount{
					ID: 2, Protocol: "decisions", Name: "决策备用", BaseURL: "https://dec.example.com/v1",
					Priority: 50, Weight: 1, Enabled: false, HasCredential: false,
				},
			},
		},
	}
	pool := fakePoolStatus{
		statuses: []upstream.AccountStatus{
			{
				ID: 1, Protocol: domain.ProtocolSystemOne, Name: "主节点",
				State: upstream.BreakerOpen, ConsecutiveFailures: 3, OpenUntil: &openUntil, LastErrorKind: upstream.KindStatus429,
			},
		},
	}

	r := newUpstreamTestAPI(ups, pool)
	rec := do(r, http.MethodGet, "/api/upstreams", "")
	require.Equal(t, http.StatusOK, rec.Code)

	body := rec.Body.String()
	assert.NotContains(t, body, "super-secret-token", "响应绝不能包含上游凭证")

	var parsed struct {
		Accounts []struct {
			ID            int64  `json:"id"`
			Protocol      string `json:"protocol"`
			Name          string `json:"name"`
			BaseURL       string `json:"base_url"`
			Model         string `json:"model"`
			Priority      int    `json:"priority"`
			Weight        int    `json:"weight"`
			Enabled       bool   `json:"enabled"`
			HasCredential bool   `json:"has_credential"`
			Breaker       *struct {
				State               string `json:"state"`
				ConsecutiveFailures int    `json:"consecutive_failures"`
				LastErrorKind       string `json:"last_error_kind"`
			} `json:"breaker"`
		} `json:"accounts"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &parsed))
	require.Len(t, parsed.Accounts, 2)
	assert.Equal(t, "主节点", parsed.Accounts[0].Name)
	assert.Equal(t, "glm-5", parsed.Accounts[0].Model)
	require.NotNil(t, parsed.Accounts[0].Breaker)
	assert.Equal(t, "open", parsed.Accounts[0].Breaker.State)
	assert.Equal(t, 3, parsed.Accounts[0].Breaker.ConsecutiveFailures)
	assert.Equal(t, string(upstream.KindStatus429), parsed.Accounts[0].Breaker.LastErrorKind)
}

func TestCreateUpstream_新建成功与默认值填充(t *testing.T) {
	ups := &fakeUpstreamStore{}
	r := newUpstreamTestAPI(ups, nil)
	rec := do(r, http.MethodPost, "/api/upstreams", `{
		"protocol":"systemone",
		"name":"主上游",
		"base_url":"https://up.example.com/v1",
		"timeout_ms":4000,
		"model":"risk-v1",
		"priority":20,
		"credential":"cred-secret"
	}`)

	require.Equal(t, http.StatusCreated, rec.Code)
	assert.NotContains(t, rec.Body.String(), "cred-secret")
	require.Len(t, ups.createdInputs, 1)
	in := ups.createdInputs[0]
	assert.Equal(t, domain.ProtocolSystemOne, in.Protocol)
	assert.Equal(t, "主上游", in.Name)
	assert.Equal(t, "https://up.example.com/v1", in.BaseURL)
	assert.Equal(t, 4000, in.TimeoutMS)
	assert.Equal(t, "risk-v1", in.Model)
	assert.Equal(t, 20, in.Priority)
	assert.Equal(t, 1, in.Weight, "未填权重时默认应为 1")
	assert.True(t, in.Enabled, "未填 enabled 时默认应为 true")
	require.NotNil(t, in.Credential)
	assert.Equal(t, "cred-secret", *in.Credential)
}

func TestCreateUpstream_非法输入与同名冲突(t *testing.T) {
	ups := &fakeUpstreamStore{}
	r := newUpstreamTestAPI(ups, nil)

	cases := map[string]string{
		"未知协议":  `{"protocol":"other","name":"a","base_url":"https://x.com"}`,
		"空名称":   `{"protocol":"systemone","name":"  ","base_url":"https://x.com"}`,
		"空地址":   `{"protocol":"systemone","name":"a","base_url":""}`,
		"非http": `{"protocol":"systemone","name":"a","base_url":"ftp://x.com"}`,
		"内嵌账密":  `{"protocol":"systemone","name":"a","base_url":"https://u:p@x.com"}`,
		"超时负值":  `{"protocol":"systemone","name":"a","base_url":"https://x.com","timeout_ms":-1}`,
		"超时过大":  `{"protocol":"systemone","name":"a","base_url":"https://x.com","timeout_ms":120001}`,
		"权重为0":  `{"protocol":"systemone","name":"a","base_url":"https://x.com","weight":0}`,
		"权重负值":  `{"protocol":"systemone","name":"a","base_url":"https://x.com","weight":-1}`,
		"权重过大":  `{"protocol":"systemone","name":"a","base_url":"https://x.com","weight":1001}`,
		"凭证含空格": `{"protocol":"systemone","name":"a","base_url":"https://x.com","credential":"a b"}`,
		"凭证含换行": `{"protocol":"systemone","name":"a","base_url":"https://x.com","credential":"a\nb"}`,
	}
	for name, body := range cases {
		rec := do(r, http.MethodPost, "/api/upstreams", body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, name)
	}

	// 120000ms 边界合法。
	rec := do(r, http.MethodPost, "/api/upstreams", `{"protocol":"systemone","name":"max-timeout","base_url":"https://x.com","timeout_ms":120000}`)
	assert.Equal(t, http.StatusCreated, rec.Code)

	ups.createErr = store.ErrUpstreamAccountNameExists
	rec = do(r, http.MethodPost, "/api/upstreams", `{"protocol":"systemone","name":"dup","base_url":"https://x.com"}`)
	assert.Equal(t, http.StatusConflict, rec.Code)
}

func TestUpdateUpstream_三态凭证与404及409(t *testing.T) {
	ups := &fakeUpstreamStore{
		effective: []store.EffectiveUpstreamAccount{
			{
				UpstreamAccount: store.UpstreamAccount{
					ID: 7, Protocol: "decisions", Name: "dec-1", BaseURL: "https://d.example.com",
					TimeoutMS: 5000, Priority: 1, Weight: 1, Enabled: true, HasCredential: true,
				},
				Credential: "old-secret",
			},
		},
	}
	r := newUpstreamTestAPI(ups, nil)

	// credential 省略 -> 保持不变（nil）；weight 显式为 3。
	rec := do(r, http.MethodPut, "/api/upstreams/7", `{
		"protocol":"decisions","name":"dec-1-new","base_url":"https://d2.example.com","timeout_ms":3000,"model":"m2","priority":5,"weight":3,"enabled":false
	}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, ups.updatedInputs, 1)
	assert.Nil(t, ups.updatedInputs[0].Credential)
	assert.Equal(t, 3, ups.updatedInputs[0].Weight)
	assert.False(t, ups.updatedInputs[0].Enabled)

	// credential="" -> 清除凭证。
	rec = do(r, http.MethodPut, "/api/upstreams/7", `{
		"protocol":"decisions","name":"dec-1-new","base_url":"https://d2.example.com","credential":""
	}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, ups.updatedInputs[1].Credential)
	assert.Equal(t, "", *ups.updatedInputs[1].Credential)

	// 404 & 409 & invalid id
	rec = do(r, http.MethodPut, "/api/upstreams/999", `{"protocol":"decisions","name":"x","base_url":"https://d.com"}`)
	assert.Equal(t, http.StatusNotFound, rec.Code)

	ups.updateErr = store.ErrUpstreamAccountNameExists
	rec = do(r, http.MethodPut, "/api/upstreams/7", `{"protocol":"decisions","name":"dup","base_url":"https://d.com"}`)
	assert.Equal(t, http.StatusConflict, rec.Code)

	rec = do(r, http.MethodPut, "/api/upstreams/bad", `{"protocol":"decisions","name":"x","base_url":"https://d.com"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// 尝试把 decisions 账号改为 systemone -> 400。
	ups.updateErr = nil
	rec = do(r, http.MethodPut, "/api/upstreams/7", `{"protocol":"systemone","name":"dec-1","base_url":"https://d.com"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// 测试端点非法参数与坏 JSON -> 400。
	rec = do(r, http.MethodPost, "/api/upstreams/test", `{bad json`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	rec = do(r, http.MethodPost, "/api/upstreams/7/test", `{"timeout_ms":120001}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	rec = do(r, http.MethodPost, "/api/upstreams/7/test", `{"credential":"bad space"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestEnableDisableDeleteUpstream_启停与删除(t *testing.T) {
	ups := &fakeUpstreamStore{
		effective: []store.EffectiveUpstreamAccount{
			{UpstreamAccount: store.UpstreamAccount{ID: 5, Protocol: "systemone", Name: "n1", BaseURL: "https://x.com", Weight: 1, Enabled: false}},
		},
	}
	r := newUpstreamTestAPI(ups, nil)

	rec := do(r, http.MethodPost, "/api/upstreams/5/enable", `{}`)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"enabled":true`)

	rec = do(r, http.MethodPost, "/api/upstreams/5/disable", `{}`)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"enabled":false`)

	rec = do(r, http.MethodPost, "/api/upstreams/999/enable", `{}`)
	assert.Equal(t, http.StatusNotFound, rec.Code)

	rec = do(r, http.MethodDelete, "/api/upstreams/5", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"deleted":true`)

	rec = do(r, http.MethodDelete, "/api/upstreams/999", "")
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestTestUpstream_已保存账号诊断模型改写及未保存草稿无凭证401(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/systemone", r.URL.Path, "应对 base_url 自动补齐协议段")
		bodyBytes, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		bodyStr := string(bodyBytes)

		if r.Header.Get("Authorization") != "Bearer saved-key" && r.Header.Get("Authorization") != "Bearer override-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.Contains(bodyStr, `"model":"bad-model"`) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"model not found: bad-model"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	ups := &fakeUpstreamStore{
		effective: []store.EffectiveUpstreamAccount{
			{
				UpstreamAccount: store.UpstreamAccount{
					ID: 11, Protocol: "systemone", Name: "test-acc",
					BaseURL: srv.URL + "/v1", TimeoutMS: 2000, Model: "bad-model", Weight: 1, Enabled: true, HasCredential: true,
				},
				Credential: "saved-key",
			},
		},
	}
	r := newUpstreamTestAPI(ups, nil)

	// 1. 已保存账号默认带入 model="bad-model" 与已保存凭证（不传覆盖字段） -> http_error + 错误体摘要。
	rec := do(r, http.MethodPost, "/api/upstreams/11/test", `{}`)
	require.Equal(t, http.StatusOK, rec.Code)
	var testResp struct {
		Test struct {
			Outcome string `json:"outcome"`
			Status  int    `json:"status"`
			Message string `json:"message"`
		} `json:"test"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &testResp))
	assert.Equal(t, "http_error", testResp.Test.Outcome)
	assert.Equal(t, 400, testResp.Test.Status)
	assert.Contains(t, testResp.Test.Message, "model not found")
	assert.NotContains(t, rec.Body.String(), "saved-key")

	// 2. 覆盖草稿 model 与 credential -> reachable。
	rec = do(r, http.MethodPost, "/api/upstreams/11/test", `{"model":"good-model","credential":"override-key"}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &testResp))
	assert.Equal(t, "reachable", testResp.Test.Outcome)
	assert.NotContains(t, rec.Body.String(), "override-key")

	// 3. 未保存草稿接口且未填凭证 -> 发往上游触发 401 auth_rejected。
	rec = do(r, http.MethodPost, "/api/upstreams/test", `{"protocol":"systemone","base_url":"`+srv.URL+`/v1"}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &testResp))
	assert.Equal(t, "auth_rejected", testResp.Test.Outcome)
	assert.Equal(t, 401, testResp.Test.Status)

	// 4. 不存在的账号 id -> 404。
	rec = do(r, http.MethodPost, "/api/upstreams/999/test", `{}`)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestListUpstreams_仓储错误映射500且不泄漏细节(t *testing.T) {
	ups := &fakeUpstreamStore{err: errors.New("db secret host")}
	r := newUpstreamTestAPI(ups, nil)
	rec := do(r, http.MethodGet, "/api/upstreams", "")
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.NotContains(t, rec.Body.String(), "db secret host")
}
