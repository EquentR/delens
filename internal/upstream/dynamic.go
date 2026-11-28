package upstream

import (
	"context"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/domain"
)

// Dynamic 是端点配置可热更新的上游客户端。它实现与 *Client 相同的 Do 签名，
// 内部持有当前生效的 *Client，配置变化时原子替换。
//
// 端点缺失或配置非法时构造 client 失败：保持最近一个有效 client；若从未有过有效配置，
// 调用按 KindNotConfigured 处理（与未配置上游一致）。
type Dynamic struct {
	mu      sync.RWMutex
	client  *Client
	timeout time.Duration
	maxResp int64
	logger  *zap.Logger
	// lastErr 是最近一次重建失败的原因（不含地址/凭证），供状态查询。
	lastErr error
}

// NewDynamic 创建动态客户端。timeout/maxResp 是全局传输参数（不随端点热更新）。
func NewDynamic(timeout time.Duration, maxResp int64, logger *zap.Logger) *Dynamic {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Dynamic{timeout: timeout, maxResp: maxResp, logger: logger}
}

// Update 用新的端点集合重建内部 client。endpoints 为空或非法时保持旧 client 并记录原因。
func (d *Dynamic) Update(endpoints map[domain.Protocol]Endpoint) {
	c, err := New(Config{Endpoints: endpoints, Timeout: d.timeout, MaxResponseBytes: d.maxResp}, d.logger)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		d.lastErr = err
		d.logger.Warn("上游端点配置非法，保持当前上游客户端", zap.String("error_type", errTypeName(err)))
		return
	}
	d.client = c
	d.lastErr = nil
}

func errTypeName(err error) string {
	if err == nil {
		return ""
	}
	return "config_error"
}

// LastError 返回最近一次 Update 的失败原因（无失败或从未失败为 nil）。用于状态展示。
func (d *Dynamic) LastError() error {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.lastErr
}

// Do 用当前生效的 client 转发请求。从未有过有效配置时返回 KindNotConfigured。
func (d *Dynamic) Do(ctx context.Context, protocol domain.Protocol, body []byte, meta Meta) (Response, error) {
	d.mu.RLock()
	c := d.client
	d.mu.RUnlock()
	if c == nil {
		return Response{}, newError(KindNotConfigured, 0)
	}
	return c.Do(ctx, protocol, body, meta)
}
