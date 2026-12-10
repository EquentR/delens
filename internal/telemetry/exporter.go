package telemetry

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/trace"
)

// Exporter 是路由层依赖的外部审计外发接口。*DynamicExporter 满足该接口。
type Exporter interface {
	Emit(Envelope)
}

// Stats 报告外部采集外发器的运行时队列与投递计数。
type Stats struct {
	Mode               string     `json:"mode"`
	QueueDepth         int        `json:"queue_depth"`
	QueueCapacity      int        `json:"queue_capacity"`
	ExportedTotal      int64      `json:"exported_total"`
	ExportFailedTotal  int64      `json:"export_failed_total"`
	ExportDroppedTotal int64      `json:"export_dropped_total"`
	ScoreExportedTotal int64      `json:"score_exported_total"`
	ScoreFailedTotal   int64      `json:"score_failed_total"`
	LastErrorType      string     `json:"last_error_type"`
	LastErrorAt        *time.Time `json:"last_error_at"`
}

// TestResult 描述连通性测试的脱敏诊断结果。
type TestResult struct {
	OK         bool   `json:"ok"`
	StatusCode int    `json:"status_code"`
	LatencyMS  int64  `json:"latency_ms"`
	ErrorType  string `json:"error_type"`
	Message    string `json:"message"`
}

// ExporterOptions 控制异步外发器的队列容量、批处理与重试参数。
type ExporterOptions struct {
	QueueCap       int
	BatchSize      int
	FlushInterval  time.Duration
	RequestTimeout time.Duration
	RetryBackoff   time.Duration
	MaxRetries     int
	Transport      http.RoundTripper
	Logger         *zap.Logger
}

func (o ExporterOptions) withDefaults() ExporterOptions {
	if o.QueueCap <= 0 {
		o.QueueCap = 1024
	}
	if o.BatchSize <= 0 {
		o.BatchSize = 50
	}
	if o.FlushInterval <= 0 {
		o.FlushInterval = time.Second
	}
	if o.RequestTimeout <= 0 {
		o.RequestTimeout = 5 * time.Second
	}
	if o.RetryBackoff <= 0 {
		o.RetryBackoff = 200 * time.Millisecond
	}
	if o.MaxRetries < 0 {
		o.MaxRetries = 0
	}
	if o.Logger == nil {
		o.Logger = zap.NewNop()
	}
	return o
}

type runtimeTarget struct {
	cfg        Config
	httpClient *http.Client
	basicAuth  string
}

type queuedItem struct {
	target *runtimeTarget
	item   PreparedItem
}

// DynamicExporter 是支持热更新配置、独立有界异步队列与优雅排空的外发管理器。
type DynamicExporter struct {
	opts       ExporterOptions
	target     atomic.Pointer[runtimeTarget]
	ch         chan queuedItem
	baseCtx    context.Context
	cancelBase context.CancelFunc

	closeMu sync.Mutex
	closed  bool
	stop    chan struct{}
	done    chan struct{}

	exportedTotal      atomic.Int64
	exportFailedTotal  atomic.Int64
	exportDroppedTotal atomic.Int64
	scoreExportedTotal atomic.Int64
	scoreFailedTotal   atomic.Int64

	errMu         sync.Mutex
	lastErrorType string
	lastErrorAt   *time.Time

	lastDropWarn atomic.Int64
	lastFailWarn atomic.Int64
}

const warnLogInterval = 10 * time.Second

// NewDynamicExporter 创建并启动后台异步外发器，初始处于 disabled 模式。
func NewDynamicExporter(opts ExporterOptions) *DynamicExporter {
	opts = opts.withDefaults()
	baseCtx, cancelBase := context.WithCancel(context.Background())
	d := &DynamicExporter{
		opts:       opts,
		ch:         make(chan queuedItem, opts.QueueCap),
		baseCtx:    baseCtx,
		cancelBase: cancelBase,
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
	}
	d.Update(Config{Mode: ModeDisabled, ExportScope: ScopeHitOnly, MaxPayloadBytes: DefaultMaxPayloadBytes})
	go d.loop()
	return d
}

// Update 原子切换外部采集目标配置；对已入队的历史条目保留入队时的目标快照。
func (d *DynamicExporter) Update(cfg Config) {
	t := buildTarget(cfg, d.opts.RequestTimeout, d.opts.Transport)
	d.target.Store(t)
}

func buildTarget(cfg Config, timeout time.Duration, transport http.RoundTripper) *runtimeTarget {
	if cfg.MaxPayloadBytes <= 0 {
		cfg.MaxPayloadBytes = DefaultMaxPayloadBytes
	}
	if cfg.OTLPSignal == "" {
		cfg.OTLPSignal = SignalTraces
	}
	if cfg.OTLPEncoding == "" {
		cfg.OTLPEncoding = EncodingProtobuf
	}
	client := &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}
	var basicAuth string
	if cfg.Mode == ModeLangfuse && cfg.LangfusePublicKey != "" && cfg.LangfuseSecretKey != "" {
		basicAuth = "Basic " + base64.StdEncoding.EncodeToString([]byte(cfg.LangfusePublicKey+":"+cfg.LangfuseSecretKey))
	}
	return &runtimeTarget{
		cfg:        cfg,
		httpClient: client,
		basicAuth:  basicAuth,
	}
}

// Emit 非阻塞投递一条外发信封。未启用、不满足过滤范围或队列满时立即返回。
func (d *DynamicExporter) Emit(env Envelope) {
	if d == nil {
		return
	}
	t := d.target.Load()
	if t == nil || !ShouldExport(t.cfg.Mode, t.cfg.ExportScope, env.Event) {
		return
	}
	item := PrepareItem(env, t.cfg.IncludePayloads, t.cfg.MaxPayloadBytes)

	d.closeMu.Lock()
	closed := d.closed
	if !closed {
		select {
		case d.ch <- queuedItem{target: t, item: item}:
		default:
			d.exportDroppedTotal.Add(1)
			d.warnDrop()
		}
	} else {
		d.exportDroppedTotal.Add(1)
	}
	d.closeMu.Unlock()
}

// Stats 返回外发器当前状态与计数快照。
func (d *DynamicExporter) Stats() Stats {
	mode := ModeDisabled
	if t := d.target.Load(); t != nil {
		mode = t.cfg.Mode
	}
	d.errMu.Lock()
	errType := d.lastErrorType
	var errAt *time.Time
	if d.lastErrorAt != nil {
		cp := *d.lastErrorAt
		errAt = &cp
	}
	d.errMu.Unlock()

	return Stats{
		Mode:               mode,
		QueueDepth:         len(d.ch),
		QueueCapacity:      cap(d.ch),
		ExportedTotal:      d.exportedTotal.Load(),
		ExportFailedTotal:  d.exportFailedTotal.Load(),
		ExportDroppedTotal: d.exportDroppedTotal.Load(),
		ScoreExportedTotal: d.scoreExportedTotal.Load(),
		ScoreFailedTotal:   d.scoreFailedTotal.Load(),
		LastErrorType:      errType,
		LastErrorAt:        errAt,
	}
}

// Close 停止接收新事件并在 ctx 期限内排空队列；超时则取消在途请求并丢弃未发送条目。
func (d *DynamicExporter) Close(ctx context.Context) error {
	d.closeMu.Lock()
	if !d.closed {
		d.closed = true
		close(d.stop)
	}
	d.closeMu.Unlock()

	select {
	case <-d.done:
		d.cancelBase()
		return nil
	case <-ctx.Done():
		d.cancelBase()
		<-d.done
		return ctx.Err()
	}
}

func (d *DynamicExporter) loop() {
	defer close(d.done)

	ticker := time.NewTicker(d.opts.FlushInterval)
	defer ticker.Stop()

	buf := make([]queuedItem, 0, d.opts.BatchSize)
	flush := func() {
		if len(buf) == 0 {
			return
		}
		d.flushMixed(buf)
		clear(buf)
		buf = buf[:0]
	}

	for {
		select {
		case qi := <-d.ch:
			buf = append(buf, qi)
			if len(buf) >= d.opts.BatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-d.stop:
			// 尽量排空通道中已有事件；若 baseCtx 已被 Close 超时取消，flush 会尽快终止并丢弃余量。
			for {
				select {
				case qi := <-d.ch:
					if d.baseCtx.Err() != nil {
						d.exportDroppedTotal.Add(1)
						continue
					}
					buf = append(buf, qi)
					if len(buf) >= d.opts.BatchSize {
						flush()
					}
				default:
					flush()
					return
				}
			}
		}
	}
}

func (d *DynamicExporter) flushMixed(items []queuedItem) {
	if len(items) == 0 {
		return
	}
	start := 0
	for start < len(items) {
		t := items[start].target
		end := start + 1
		for end < len(items) && items[end].target == t {
			end++
		}
		batch := make([]PreparedItem, 0, end-start)
		for i := start; i < end; i++ {
			batch = append(batch, items[i].item)
		}
		if d.baseCtx.Err() != nil {
			d.exportDroppedTotal.Add(int64(len(batch)))
		} else {
			d.sendBatch(t, batch)
		}
		start = end
	}
}

func (d *DynamicExporter) sendBatch(t *runtimeTarget, items []PreparedItem) {
	_, _, err := sendBatchOnceWithRetry(d.baseCtx, t, items, d.opts.MaxRetries, d.opts.RetryBackoff)
	if err != nil {
		errType := classifyError(err, 0)
		d.exportFailedTotal.Add(int64(len(items)))
		d.recordError(errType)
		d.warnFail(t.cfg.Mode, len(items), errType)
		return
	}
	d.exportedTotal.Add(int64(len(items)))

	if t.cfg.Mode == ModeLangfuse && t.cfg.LangfuseExportScores {
		for _, item := range items {
			if d.baseCtx.Err() != nil {
				return
			}
			scores := BuildLangfuseScores(item)
			for _, sc := range scores {
				if d.baseCtx.Err() != nil {
					return
				}
				if err := sendLangfuseScore(d.baseCtx, t, sc); err != nil {
					if d.baseCtx.Err() != nil {
						return
					}
					d.scoreFailedTotal.Add(1)
					d.recordError(classifyError(err, 0))
				} else {
					d.scoreExportedTotal.Add(1)
				}
			}
		}
	}
}

func (d *DynamicExporter) warnDrop() {
	if shouldLogThrottled(&d.lastDropWarn, warnLogInterval) {
		d.opts.Logger.Warn("外部审计外发队列已满，事件已丢弃（尽力而为）",
			zap.Int64("累计丢弃", d.exportDroppedTotal.Load()),
		)
	}
}

func (d *DynamicExporter) warnFail(mode string, count int, errType string) {
	if shouldLogThrottled(&d.lastFailWarn, warnLogInterval) {
		d.opts.Logger.Warn("外部审计外发失败",
			zap.String("目标模式", mode),
			zap.Int("条数", count),
			zap.String("错误类型", errType),
		)
	}
}

func shouldLogThrottled(last *atomic.Int64, interval time.Duration) bool {
	now := time.Now().UnixNano()
	prev := last.Load()
	if prev != 0 && now-prev < int64(interval) {
		return false
	}
	return last.CompareAndSwap(prev, now)
}

func (d *DynamicExporter) recordError(errType string) {
	now := time.Now().UTC()
	d.errMu.Lock()
	d.lastErrorType = errType
	d.lastErrorAt = &now
	d.errMu.Unlock()
}

type httpStatusError struct {
	code int
}

func (e httpStatusError) Error() string {
	return fmt.Sprintf("HTTP %d", e.code)
}

func sendBatchOnceWithRetry(ctx context.Context, t *runtimeTarget, items []PreparedItem, maxRetries int, baseBackoff time.Duration) (int, int64, error) {
	endpoint, contentType, body, err := encodeBatchPayload(t.cfg, items)
	if err != nil {
		return 0, 0, err
	}
	gzBody, err := gzipBytes(body)
	if err != nil {
		return 0, 0, err
	}

	backoff := baseBackoff
	if backoff <= 0 {
		backoff = 100 * time.Millisecond
	}
	var lastCode int
	var lastErr error
	start := time.Now()
	for attempt := 0; ; attempt++ {
		lastCode, lastErr = postOTLP(ctx, t, endpoint, contentType, gzBody)
		if lastErr == nil {
			return lastCode, time.Since(start).Milliseconds(), nil
		}
		if ctx.Err() != nil || attempt >= maxRetries || !isRetryable(lastCode, lastErr) {
			return lastCode, time.Since(start).Milliseconds(), lastErr
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return lastCode, time.Since(start).Milliseconds(), ctx.Err()
		case <-timer.C:
		}
		backoff *= 2
	}
}

func encodeBatchPayload(cfg Config, items []PreparedItem) (endpoint string, contentType string, payload []byte, err error) {
	switch cfg.Mode {
	case ModeOTLP:
		endpoint = ResolveOTLPEndpoint(cfg.OTLPEndpoint, cfg.OTLPSignal)
		useJSON := cfg.OTLPEncoding == EncodingJSON
		if useJSON {
			contentType = "application/json"
			if cfg.OTLPSignal == SignalLogs {
				payload, err = MarshalLogsJSON(items)
			} else {
				payload, err = MarshalTracesJSON(items, false)
			}
		} else {
			contentType = "application/x-protobuf"
			if cfg.OTLPSignal == SignalLogs {
				payload, err = MarshalLogsProtobuf(items)
			} else {
				payload, err = MarshalTracesProtobuf(items, false)
			}
		}
		return endpoint, contentType, payload, err
	case ModeLangfuse:
		endpoint = ResolveLangfuseTracesURL(cfg.LangfuseBaseURL)
		contentType = "application/x-protobuf"
		payload, err = MarshalTracesProtobuf(items, true)
		return endpoint, contentType, payload, err
	default:
		return "", "", nil, fmt.Errorf("未启用的外发模式：%s", cfg.Mode)
	}
}

func postOTLP(ctx context.Context, t *runtimeTarget, endpoint, contentType string, gzBody []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(gzBody))
	if err != nil {
		return 0, err
	}
	if t.cfg.Mode == ModeLangfuse {
		if t.basicAuth != "" {
			req.Header.Set("Authorization", t.basicAuth)
		}
		req.Header.Set("x-langfuse-ingestion-version", "4")
	} else {
		for k, v := range t.cfg.OTLPHeaders {
			req.Header.Set(k, v)
		}
	}
	// 协议帧头在自定义 Header 之后写入，确保压缩与编码格式不被意外覆盖。
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Content-Encoding", "gzip")

	resp, err := t.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, httpStatusError{code: resp.StatusCode}
	}
	return resp.StatusCode, nil
}

func sendLangfuseScore(ctx context.Context, t *runtimeTarget, sc LangfuseScore) error {
	body, err := json.Marshal(sc)
	if err != nil {
		return err
	}
	endpoint := ResolveLangfuseScoresURL(t.cfg.LangfuseBaseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if t.basicAuth != "" {
		req.Header.Set("Authorization", t.basicAuth)
	}
	resp, err := t.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return httpStatusError{code: resp.StatusCode}
	}
	return nil
}

func gzipBytes(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(b); err != nil {
		_ = gw.Close()
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func isRetryable(statusCode int, err error) bool {
	if statusCode == http.StatusTooManyRequests || statusCode >= 500 {
		return true
	}
	if statusCode >= 400 && statusCode < 500 {
		return false
	}
	var uerr *url.Error
	return err != nil && (errors.As(err, &uerr) || statusCode == 0)
}

func classifyError(err error, statusCode int) string {
	var se httpStatusError
	if errors.As(err, &se) {
		statusCode = se.code
	}
	switch {
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		return "auth_rejected"
	case statusCode >= 400:
		return "http_error"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case err != nil:
		return "network_error"
	default:
		return ""
	}
}

// TestConnection 同步发送一条合成测试事件验证外部采集端点与凭证连通性，不记入本地审计库。
func TestConnection(ctx context.Context, cfg Config, timeout time.Duration) TestResult {
	if cfg.Mode != ModeOTLP && cfg.Mode != ModeLangfuse {
		return TestResult{OK: false, ErrorType: "not_configured", Message: "外部采集未启用"}
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	t := buildTarget(cfg, timeout, nil)

	prob := 0.01
	now := time.Now().UTC()
	item := PrepareItem(Envelope{
		Event: audit.Event{
			CreatedAt:  now,
			TraceID:    trace.New(),
			Protocol:   domain.ProtocolSystemOne,
			RouteState: domain.RouteHitUpstream,
			QuestionResults: []audit.QuestionResult{
				{Code: "connectivity_test", Kind: domain.KindBinary, SourceType: "noul", Probability: &prob, Triggered: false},
			},
			RetentionTier: audit.TierLong,
		},
		CallStart:      now.Add(-5 * time.Millisecond),
		CallEnd:        now,
		UpstreamCalled: false,
	}, false, DefaultMaxPayloadBytes)

	code, latencyMS, err := sendBatchOnceWithRetry(ctx, t, []PreparedItem{item}, 0, 0)
	if err != nil {
		errType := classifyError(err, code)
		msg := "连接外部采集端点失败"
		if errType == "auth_rejected" {
			msg = "外部采集端点鉴权被拒绝，请检查凭证"
		} else if code > 0 {
			msg = fmt.Sprintf("外部采集端点返回状态码 %d", code)
		}
		return TestResult{
			OK:         false,
			StatusCode: code,
			LatencyMS:  latencyMS,
			ErrorType:  errType,
			Message:    msg,
		}
	}

	if cfg.Mode == ModeLangfuse && cfg.LangfuseExportScores {
		scores := BuildLangfuseScores(item)
		if len(scores) > 0 {
			if err := sendLangfuseScore(ctx, t, scores[0]); err != nil {
				var se httpStatusError
				scCode := 0
				if errors.As(err, &se) {
					scCode = se.code
				}
				return TestResult{
					OK:         false,
					StatusCode: scCode,
					LatencyMS:  latencyMS,
					ErrorType:  classifyError(err, scCode),
					Message:    "Trace 发送成功，但 Langfuse Score 接口调用失败",
				}
			}
		}
	}

	return TestResult{
		OK:         true,
		StatusCode: code,
		LatencyMS:  latencyMS,
		Message:    "测试事件发送成功",
	}
}
