package upstream_test

import (
	"context"
	"net/http"
	"net/http/httptest"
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
