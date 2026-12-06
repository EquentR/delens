package upstream

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/EquentR/delens/internal/domain"
)

const (
	defaultFailureThreshold    = 3
	defaultOpenCooldown        = 30 * time.Second
	defaultRateLimitCooldown   = 15 * time.Second
	defaultAuthCooldown        = 60 * time.Second
	defaultMaxFailoverAttempts = 4
	minRetryAfterCooldown      = time.Second
	maxRetryAfterCooldown      = 5 * time.Minute
)

// Account 表示上游账号池中的单个协议专属端点账号。
type Account struct {
	ID       int64
	Protocol domain.Protocol
	Name     string
	// URL 是完整或基础请求地址（由调用方或保存阶段经 EndpointURL 规范化）。
	URL string
	// APIKey 是上游凭证，以 "Authorization: Bearer <key>" 发送。
	APIKey Secret
	// Model 为可选模型名覆盖：非空时在转发前替换请求 JSON 顶层 "model"，空则透传原值。
	Model string
	// Priority 数值越大越优先调度。
	Priority int
	// Weight 是同优先级层内的加权轮询权重（<=0 按 1 处理）。
	Weight int
	// Enabled 为 false 时不进入活跃调度池。
	Enabled bool
	// Timeout 是该账号单次请求超时；<=0 时回落全局 Config.Timeout。
	Timeout time.Duration
}

// BreakerState 是被动熔断器状态。
type BreakerState string

const (
	BreakerClosed   BreakerState = "closed"
	BreakerOpen     BreakerState = "open"
	BreakerHalfOpen BreakerState = "half_open"
)

// AccountStatus 是单个上游账号的实时熔断器观测快照（不含地址或凭证）。
type AccountStatus struct {
	ID                  int64           `json:"id"`
	Protocol            domain.Protocol `json:"protocol"`
	Name                string          `json:"name"`
	State               BreakerState    `json:"state"`
	ConsecutiveFailures int             `json:"consecutive_failures"`
	OpenUntil           *time.Time      `json:"open_until,omitempty"`
	LastErrorKind       Kind            `json:"last_error_kind,omitempty"`
}

type breakerSnapshot struct {
	state               BreakerState
	consecutiveFailures int
	openUntil           time.Time
	lastErrKind         Kind
}

type poolNode struct {
	account             Account
	state               BreakerState
	consecutiveFailures int
	openUntil           time.Time
	halfOpenInFlight    bool
	lastErrKind         Kind
	curWeight           int
}

type protocolPool struct {
	mu               sync.Mutex
	nodes            []*poolNode // 按 Priority 降序、ID 升序排列
	clock            func() time.Time
	failureThreshold int
	openCooldown     time.Duration
}

func newProtocolPool(accounts []Account, clock func() time.Time, threshold int, cooldown time.Duration) *protocolPool {
	if len(accounts) == 0 {
		return nil
	}
	sorted := make([]Account, len(accounts))
	copy(sorted, accounts)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Priority != sorted[j].Priority {
			return sorted[i].Priority > sorted[j].Priority
		}
		return sorted[i].ID < sorted[j].ID
	})
	nodes := make([]*poolNode, len(sorted))
	for i, acc := range sorted {
		if acc.Weight <= 0 {
			acc.Weight = 1
		}
		nodes[i] = &poolNode{
			account: acc,
			state:   BreakerClosed,
		}
	}
	return &protocolPool{
		nodes:            nodes,
		clock:            clock,
		failureThreshold: threshold,
		openCooldown:     cooldown,
	}
}

func (p *protocolPool) advanceHalfOpenLocked(n *poolNode, now time.Time) {
	if n.state == BreakerOpen && !now.Before(n.openUntil) {
		n.state = BreakerHalfOpen
		n.halfOpenInFlight = false
	}
}

func (p *protocolPool) isAvailableLocked(n *poolNode, now time.Time) bool {
	p.advanceHalfOpenLocked(n, now)
	switch n.state {
	case BreakerClosed:
		return true
	case BreakerOpen:
		return false
	case BreakerHalfOpen:
		return !n.halfOpenInFlight
	default:
		return true
	}
}

func (p *protocolPool) releaseHalfOpenProbe(n *poolNode) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n.state == BreakerHalfOpen {
		n.halfOpenInFlight = false
	}
}

// selectNext 从未在本次请求中尝试过且处于可用状态的最高优先级层内，
// 使用平滑加权轮询（SWRR）选择一个节点。
func (p *protocolPool) selectNext(tried map[int64]bool) (chosen *poolNode, isProbe bool, allOpen bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.clock()
	var (
		hasBest  bool
		bestPrio int
		sawOpen  bool
	)
	for _, n := range p.nodes {
		if tried[n.account.ID] {
			continue
		}
		if !p.isAvailableLocked(n, now) {
			sawOpen = true
			continue
		}
		if !hasBest || n.account.Priority > bestPrio {
			bestPrio = n.account.Priority
			hasBest = true
		}
	}
	if !hasBest {
		return nil, false, len(tried) == 0 && sawOpen
	}

	totalWeight := 0
	for _, n := range p.nodes {
		if tried[n.account.ID] || !p.isAvailableLocked(n, now) || n.account.Priority != bestPrio {
			continue
		}
		w := max(1, n.account.Weight)
		totalWeight += w
		n.curWeight += w
		if chosen == nil || n.curWeight > chosen.curWeight {
			chosen = n
		}
	}
	if chosen == nil {
		return nil, false, false
	}
	chosen.curWeight -= totalWeight
	if chosen.state == BreakerHalfOpen {
		chosen.halfOpenInFlight = true
		isProbe = true
	}
	return chosen, isProbe, false
}

// onResult 根据单次请求结果更新节点熔断器状态；非可重试 4xx 与调用方取消不触发惩罚。
func (p *protocolPool) onResult(n *poolNode, isProbe bool, resp Response, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if err == nil {
		n.state = BreakerClosed
		n.consecutiveFailures = 0
		n.openUntil = time.Time{}
		n.lastErrKind = ""
		if isProbe {
			n.halfOpenInFlight = false
		}
		return
	}

	var ue *Error
	if !errors.As(err, &ue) {
		if isProbe {
			n.halfOpenInFlight = false
		}
		return
	}
	switch ue.Kind {
	case KindStatus4xx:
		// 4xx 说明请求已到达健康上游并完成鉴权，半开探测也可恢复闭合。
		if isProbe {
			n.state = BreakerClosed
			n.consecutiveFailures = 0
			n.openUntil = time.Time{}
			n.lastErrKind = ""
			n.halfOpenInFlight = false
		}
		return
	case KindCanceled:
		if isProbe {
			n.halfOpenInFlight = false
		}
		return
	}

	now := p.clock()
	n.lastErrKind = ue.Kind
	cooldown := p.cooldownForFailure(ue.Kind, resp.Header, now)

	if isProbe {
		n.halfOpenInFlight = false
		n.state = BreakerOpen
		n.openUntil = now.Add(cooldown)
		n.consecutiveFailures++
		return
	}

	n.consecutiveFailures++
	switch ue.Kind {
	case KindStatus429, KindAuth:
		// 限流与凭证错误立即进入对应冷却，避免后续请求继续打向受限或失效账号。
		n.state = BreakerOpen
		n.openUntil = now.Add(cooldown)
	default:
		if n.consecutiveFailures >= p.failureThreshold {
			n.state = BreakerOpen
			n.openUntil = now.Add(cooldown)
		}
	}
}

func (p *protocolPool) cooldownForFailure(kind Kind, hdr http.Header, now time.Time) time.Duration {
	switch kind {
	case KindStatus429:
		return parseRetryAfter(hdr.Get("Retry-After"), now, defaultRateLimitCooldown)
	case KindAuth:
		return defaultAuthCooldown
	default:
		return p.openCooldown
	}
}

func (p *protocolPool) statuses() []AccountStatus {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.clock()
	out := make([]AccountStatus, 0, len(p.nodes))
	for _, n := range p.nodes {
		// 访问状态视图前同步惰性检查冷却到期转换，避免 UI 展示过期的 open 状态。
		p.advanceHalfOpenLocked(n, now)
		st := AccountStatus{
			ID:                  n.account.ID,
			Protocol:            n.account.Protocol,
			Name:                n.account.Name,
			State:               n.state,
			ConsecutiveFailures: n.consecutiveFailures,
			LastErrorKind:       n.lastErrKind,
		}
		if n.state == BreakerOpen && !n.openUntil.IsZero() {
			t := n.openUntil
			st.OpenUntil = &t
		}
		out = append(out, st)
	}
	return out
}

func (p *protocolPool) exportBreakers() map[accountKey]breakerSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()

	out := make(map[accountKey]breakerSnapshot, len(p.nodes))
	for _, n := range p.nodes {
		out[accountKeyOf(n.account)] = breakerSnapshot{
			state:               n.state,
			consecutiveFailures: n.consecutiveFailures,
			openUntil:           n.openUntil,
			lastErrKind:         n.lastErrKind,
		}
	}
	return out
}

func (p *protocolPool) importBreakers(prev map[accountKey]breakerSnapshot) {
	if len(prev) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.nodes {
		if snap, ok := prev[accountKeyOf(n.account)]; ok {
			n.state = snap.state
			n.consecutiveFailures = snap.consecutiveFailures
			n.openUntil = snap.openUntil
			n.lastErrKind = snap.lastErrKind
		}
	}
}

type accountKey struct {
	id  int64
	url string
	key string
}

func accountKeyOf(a Account) accountKey {
	return accountKey{id: a.ID, url: a.URL, key: a.APIKey.Reveal()}
}

func parseRetryAfter(raw string, now time.Time, fallback time.Duration) time.Duration {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fallback
	}
	if secs, err := strconv.ParseInt(s, 10, 64); err == nil {
		if secs < 0 {
			return fallback
		}
		maxSecs := int64(maxRetryAfterCooldown / time.Second)
		if secs >= maxSecs {
			return maxRetryAfterCooldown
		}
		return clampCooldown(time.Duration(secs) * time.Second)
	}
	if ts, err := http.ParseTime(s); err == nil {
		return clampCooldown(ts.Sub(now))
	}
	return fallback
}

func clampCooldown(d time.Duration) time.Duration {
	if d < minRetryAfterCooldown {
		return minRetryAfterCooldown
	}
	if d > maxRetryAfterCooldown {
		return maxRetryAfterCooldown
	}
	return d
}

// rewriteModel 返回仅替换顶层 JSON "model" 字段的新切片与是否实际改写。
// model 仅为空白或载荷非 JSON 对象时原样返回。绝不就地修改入参 body。
func rewriteModel(body []byte, model string) ([]byte, bool) {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" || len(body) == 0 {
		return body, false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return body, false
	}
	encoded, err := json.Marshal(trimmed)
	if err != nil {
		return body, false
	}
	obj["model"] = json.RawMessage(encoded)
	out, err := json.Marshal(obj)
	if err != nil {
		return body, false
	}
	return out, true
}
