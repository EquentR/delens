package adapter

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/EquentR/delens/internal/domain"
)

// Registry 按路径与协议登记协议插件。
type Registry struct {
	mu         sync.RWMutex
	byPath     map[string]ProtocolAdapter
	byProtocol map[domain.Protocol]ProtocolAdapter
}

// NewRegistry 创建空注册表。
func NewRegistry() *Registry {
	return &Registry{
		byPath:     map[string]ProtocolAdapter{},
		byProtocol: map[domain.Protocol]ProtocolAdapter{},
	}
}

// Register 登记一个插件。路径或协议与已登记的重复、路径不以 "/" 开头、协议为空时拒绝，
// 拒绝后注册表保持不变。
func (r *Registry) Register(a ProtocolAdapter) error {
	if a == nil {
		return errors.New("插件不能为空")
	}
	path, proto := a.Path(), a.Protocol()
	if !strings.HasPrefix(path, "/") {
		return fmt.Errorf("插件路径 %q 非法：必须以 / 开头", path)
	}
	if proto == "" {
		return fmt.Errorf("插件 %s 的协议标识为空", path)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.byPath[path]; dup {
		return fmt.Errorf("路径 %s 已被其他插件注册", path)
	}
	if _, dup := r.byProtocol[proto]; dup {
		return fmt.Errorf("协议 %s 已被其他插件注册", proto)
	}
	r.byPath[path] = a
	r.byProtocol[proto] = a
	return nil
}

// ByPath 按入口路径查找插件。
func (r *Registry) ByPath(path string) (ProtocolAdapter, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.byPath[path]
	return a, ok
}

// ByProtocol 按协议标识查找插件。
func (r *Registry) ByProtocol(p domain.Protocol) (ProtocolAdapter, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.byProtocol[p]
	return a, ok
}

// All 返回全部插件，按路径排序。
func (r *Registry) All() []ProtocolAdapter {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ProtocolAdapter, 0, len(r.byPath))
	for _, a := range r.byPath {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path() < out[j].Path() })
	return out
}
