package adapter_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
)

// stub 只覆盖注册表关心的两个方法；其余方法为 nil，调用即 panic。
type stub struct {
	adapter.ProtocolAdapter
	path  string
	proto domain.Protocol
}

func (s stub) Path() string              { return s.path }
func (s stub) Protocol() domain.Protocol { return s.proto }

func TestRegistry_RegisterAndLookup(t *testing.T) {
	r := adapter.NewRegistry()
	one := stub{path: "/v1/one", proto: "one"}
	two := stub{path: "/v1/two", proto: "two"}
	require.NoError(t, r.Register(one))
	require.NoError(t, r.Register(two))

	got, ok := r.ByPath("/v1/one")
	require.True(t, ok)
	assert.Equal(t, domain.Protocol("one"), got.Protocol())

	got, ok = r.ByProtocol("two")
	require.True(t, ok)
	assert.Equal(t, "/v1/two", got.Path())

	_, ok = r.ByPath("/v1/none")
	assert.False(t, ok)
	_, ok = r.ByProtocol("none")
	assert.False(t, ok)
}

func TestRegistry_RejectsDuplicates(t *testing.T) {
	r := adapter.NewRegistry()
	require.NoError(t, r.Register(stub{path: "/v1/one", proto: "one"}))

	err := r.Register(stub{path: "/v1/one", proto: "other"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "/v1/one")

	err = r.Register(stub{path: "/v1/other", proto: "one"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "one")

	// 拒绝后注册表保持不变。
	assert.Len(t, r.All(), 1)
	_, ok := r.ByPath("/v1/other")
	assert.False(t, ok)
}

func TestRegistry_RejectsInvalid(t *testing.T) {
	r := adapter.NewRegistry()
	assert.Error(t, r.Register(nil))
	assert.Error(t, r.Register(stub{path: "", proto: "x"}), "空路径")
	assert.Error(t, r.Register(stub{path: "v1/x", proto: "x"}), "路径必须以 / 开头")
	assert.Error(t, r.Register(stub{path: "/v1/x", proto: ""}), "空协议")
	assert.Empty(t, r.All())
}

func TestRegistry_AllSortedByPath(t *testing.T) {
	r := adapter.NewRegistry()
	require.NoError(t, r.Register(stub{path: "/v1/b", proto: "b"}))
	require.NoError(t, r.Register(stub{path: "/v1/a", proto: "a"}))
	all := r.All()
	require.Len(t, all, 2)
	assert.Equal(t, "/v1/a", all[0].Path())
	assert.Equal(t, "/v1/b", all[1].Path())
}
