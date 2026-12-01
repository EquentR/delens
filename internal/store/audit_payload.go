package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/trace"
)

// ErrAuditPayloadNotFound 表示指定 trace_id 没有留存的完整请求体。
var ErrAuditPayloadNotFound = errors.New("未找到该事件的留存请求内容")

// MaxCapturedPayloadBytes 是单条触发阈值请求体留存的最大字节数（64 KiB），防止大请求拖垮数据库。
const MaxCapturedPayloadBytes = 64 << 10

// AuditPayload 是命中分类阈值时留存的完整请求内容视图（存于独立子表 audit_event_payloads）。
type AuditPayload struct {
	TraceID     string    `json:"trace_id"`
	CreatedAt   time.Time `json:"created_at"`
	Protocol    string    `json:"protocol"`
	RequestBody string    `json:"request_body"`
	Truncated   bool      `json:"truncated"`
}

// GetPayload 按 trace_id 读取最近一条留存的触发请求体；不存在时返回 ErrAuditPayloadNotFound。
func (a *AuditStore) GetPayload(ctx context.Context, traceID string) (AuditPayload, error) {
	if !trace.Valid(traceID) {
		return AuditPayload{}, fmt.Errorf("%w：trace_id 无效", ErrInvalidAuditQuery)
	}
	var rows []AuditPayload
	err := a.s.DB.WithContext(ctx).Raw(`
		SELECT trace_id, created_at, protocol, request_body, truncated
		FROM audit_event_payloads
		WHERE trace_id = ?
		ORDER BY created_at DESC
		LIMIT 1`, traceID).Scan(&rows).Error
	if err != nil {
		return AuditPayload{}, fmt.Errorf("查询留存请求内容失败：%w", err)
	}
	if len(rows) == 0 {
		return AuditPayload{}, ErrAuditPayloadNotFound
	}
	return rows[0], nil
}

type payloadCaptureItem struct {
	traceID   string
	protocol  string
	createdAt time.Time
	body      string
	truncated bool
}

// PayloadCapturer 异步将触发阈值的请求体写入 audit_event_payloads。
// 使用有界队列，队满直接丢弃，绝不阻塞网关请求主链路。
type PayloadCapturer struct {
	store  *Store
	logger *zap.Logger
	ch     chan payloadCaptureItem
	stop   chan struct{}
	wg     sync.WaitGroup
	once   sync.Once
}

// NewPayloadCapturer 创建并启动异步触发载荷留存器。
func NewPayloadCapturer(s *Store, logger *zap.Logger) *PayloadCapturer {
	if logger == nil {
		logger = zap.NewNop()
	}
	c := &PayloadCapturer{
		store:  s,
		logger: logger,
		ch:     make(chan payloadCaptureItem, 256),
		stop:   make(chan struct{}),
	}
	c.wg.Add(1)
	go c.loop()
	return c
}

// Capture 非阻塞入队一条触发阈值的请求体；超长按合法 UTF-8 截断。
func (c *PayloadCapturer) Capture(traceID string, protocol domain.Protocol, createdAt time.Time, rawBody []byte) {
	if c == nil || !trace.Valid(traceID) || len(rawBody) == 0 {
		return
	}
	body, truncated := truncateUTF8(rawBody, MaxCapturedPayloadBytes)
	item := payloadCaptureItem{
		traceID:   traceID,
		protocol:  string(protocol),
		createdAt: createdAt,
		body:      body,
		truncated: truncated,
	}
	select {
	case c.ch <- item:
	default:
		// 队满丢弃，不阻塞主链路
	}
}

// Close 停止后台写入协程并等待退出。
func (c *PayloadCapturer) Close() {
	if c == nil {
		return
	}
	c.once.Do(func() {
		close(c.stop)
		c.wg.Wait()
	})
}

func (c *PayloadCapturer) loop() {
	defer c.wg.Done()
	for {
		select {
		case item := <-c.ch:
			c.writeOne(item)
		case <-c.stop:
			for {
				select {
				case item := <-c.ch:
					c.writeOne(item)
				default:
					return
				}
			}
		}
	}
}

func (c *PayloadCapturer) writeOne(item payloadCaptureItem) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := c.store.DB.WithContext(ctx).Exec(`
		INSERT INTO audit_event_payloads (trace_id, created_at, protocol, request_body, truncated)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (trace_id, created_at) DO NOTHING`,
		item.traceID, item.createdAt, item.protocol, item.body, item.truncated).Error
	if err != nil {
		c.logger.Warn("写入触发阈值请求内容失败", zap.String("trace_id", item.traceID), zap.Error(err))
	}
}

func truncateUTF8(b []byte, maxBytes int) (string, bool) {
	if len(b) <= maxBytes {
		return string(b), false
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(b[n]) {
		n--
	}
	return string(b[:n]), true
}
