package upstream_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/upstream"
)

func TestDynamic未配置时返回NotConfigured(t *testing.T) {
	d := upstream.NewDynamic(time.Second, 1024, nil)
	_, err := d.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{}`), upstream.Meta{})
	var ue *upstream.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, upstream.KindNotConfigured, ue.Kind)
}

func TestDynamic配置后转发且可热更新(t *testing.T) {
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	d := upstream.NewDynamic(time.Second, 1024, nil)
	d.Update(map[domain.Protocol]upstream.Endpoint{
		domain.ProtocolSystemOne: {URL: srv.URL, APIKey: upstream.NewSecret("key-one")},
	})

	_, err := d.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{}`), upstream.Meta{})
	require.NoError(t, err)
	require.Equal(t, []string{"Bearer key-one"}, hits)

	// 热更新凭证：新请求使用新凭证，旧 client 被替换。
	d.Update(map[domain.Protocol]upstream.Endpoint{
		domain.ProtocolSystemOne: {URL: srv.URL, APIKey: upstream.NewSecret("key-two")},
	})
	_, err = d.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{}`), upstream.Meta{})
	require.NoError(t, err)
	require.Equal(t, []string{"Bearer key-one", "Bearer key-two"}, hits)
}

// 清除凭证后端点集不再含该协议：必须替换旧 client，调用按未配置处理，旧凭证不得继续使用。
func TestDynamic端点集移除协议后返回NotConfigured(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	d := upstream.NewDynamic(time.Second, 1024, nil)
	d.Update(map[domain.Protocol]upstream.Endpoint{
		domain.ProtocolSystemOne: {URL: srv.URL, APIKey: upstream.NewSecret("key")},
	})
	_, err := d.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{}`), upstream.Meta{})
	require.NoError(t, err)

	d.Update(map[domain.Protocol]upstream.Endpoint{})
	require.NoError(t, d.LastError())
	_, err = d.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{}`), upstream.Meta{})
	var ue *upstream.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, upstream.KindNotConfigured, ue.Kind)
	assert.Equal(t, 1, hits, "清除后不得再打到上游")
}

func TestDynamic非法更新保持旧客户端(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	d := upstream.NewDynamic(time.Second, 1024, nil)
	d.Update(map[domain.Protocol]upstream.Endpoint{
		domain.ProtocolSystemOne: {URL: srv.URL, APIKey: upstream.NewSecret("key")},
	})
	require.NoError(t, d.LastError())

	// 非法更新（地址非法）：保持旧配置，LastError 非空。
	// 注意：凭证缺失不属于此类，装配层会把它视为"未配置"并从端点集中剔除。
	d.Update(map[domain.Protocol]upstream.Endpoint{
		domain.ProtocolSystemOne: {URL: "ftp://bad", APIKey: upstream.NewSecret("key")},
	})
	assert.Error(t, d.LastError())

	_, err := d.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{}`), upstream.Meta{})
	assert.NoError(t, err, "旧的有效 client 仍应可用")
}

func TestDynamic_UpdateAccounts保留未变更账号熔断并在变更凭证后清除(t *testing.T) {
	var hits1 atomic.Int32
	var hits2 atomic.Int32
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits1.Add(1)
		w.WriteHeader(http.StatusUnauthorized) // 401 立即触发 60s 熔断
	}))
	defer srv1.Close()
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits2.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m","answers":{}}`))
	}))
	defer srv2.Close()

	d := upstream.NewDynamic(time.Second, 4096, nil)
	acc1 := upstream.Account{
		ID: 1, Protocol: domain.ProtocolSystemOne, Name: "a1", URL: srv1.URL,
		APIKey: upstream.NewSecret("bad-k"), Priority: 100, Weight: 1, Enabled: true,
	}
	acc2 := upstream.Account{
		ID: 2, Protocol: domain.ProtocolSystemOne, Name: "a2", URL: srv2.URL,
		APIKey: upstream.NewSecret("ok-k"), Priority: 10, Weight: 1, Enabled: true,
	}
	d.UpdateAccounts([]upstream.Account{acc1, acc2})

	// 第一次请求触发 acc1 401 熔断并故障转移至 acc2。
	_, err := d.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	require.NoError(t, err)
	assert.Equal(t, int32(1), hits1.Load())
	assert.Equal(t, int32(1), hits2.Load())

	// 仅调整权重热更新（URL 和凭证未变）：acc1 保持熔断状态，直接跳过，不打向 srv1。
	acc2.Weight = 2
	d.UpdateAccounts([]upstream.Account{acc1, acc2})
	st := d.PoolStatus()
	require.Len(t, st, 2)
	assert.Equal(t, upstream.BreakerOpen, st[0].State)

	_, err = d.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{"model":"m"}`), upstream.Meta{})
	require.NoError(t, err)
	assert.Equal(t, int32(1), hits1.Load(), "热更新后未变凭证的熔断状态应延续")
	assert.Equal(t, int32(2), hits2.Load())

	// 修复 acc1 凭证：熔断状态清除，恢复闭合。
	acc1.APIKey = upstream.NewSecret("fixed-k")
	d.UpdateAccounts([]upstream.Account{acc1, acc2})
	st = d.PoolStatus()
	assert.Equal(t, upstream.BreakerClosed, st[0].State)
}
