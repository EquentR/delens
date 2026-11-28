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

	// 非法更新（缺凭证）：保持旧配置，LastError 非空。
	d.Update(map[domain.Protocol]upstream.Endpoint{
		domain.ProtocolSystemOne: {URL: srv.URL, APIKey: upstream.NewSecret("")},
	})
	assert.Error(t, d.LastError())

	_, err := d.Do(context.Background(), domain.ProtocolSystemOne, []byte(`{}`), upstream.Meta{})
	assert.NoError(t, err, "旧的有效 client 仍应可用")
}
