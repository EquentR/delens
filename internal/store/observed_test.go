package store_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/store"
)

type fakeObservedSink struct {
	mu      sync.Mutex
	batches [][]store.ObservedQuestion
}

func (f *fakeObservedSink) UpsertBatch(_ context.Context, items []store.ObservedQuestion) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := append([]store.ObservedQuestion(nil), items...)
	f.batches = append(f.batches, cp)
	return nil
}

func (f *fakeObservedSink) all() []store.ObservedQuestion {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.ObservedQuestion
	for _, b := range f.batches {
		out = append(out, b...)
	}
	return out
}

func TestQuestionObserver_过滤脱敏去重节流与重置(t *testing.T) {
	sink := &fakeObservedSink{}
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(d)
	}

	obs := store.NewQuestionObserver(sink, store.ObserverOptions{
		ThrottleWindow: 5 * time.Minute,
		MaxCacheSize:   100,
		QueueSize:      32,
		FlushInterval:  10 * time.Millisecond,
		Now:            clock,
	})

	req := &domain.ParsedRequest{
		Protocol: domain.ProtocolDecisions,
		Questions: []domain.Question{
			{ID: "caller_q1", Index: 0, SourceType: "predicate", Kind: domain.KindBinary},
			{ID: "caller_q2", Index: 1, SourceType: "choice", Kind: domain.KindCategorical, OptionCount: 3},
			{ID: "", Index: 2, SourceType: "predicate", Kind: domain.KindBinary},                              // 匿名题：跳过
			{ID: "__delens_risk", Index: 3, SourceType: "predicate", Kind: domain.KindBinary, Injected: true}, // 注入题：跳过
			{ID: "unknown_q", Index: 4, SourceType: "exotic", Kind: ""},                                       // 未知类型：跳过
			{ID: "bad\nid", Index: 5, SourceType: "predicate", Kind: domain.KindBinary},                       // 控制字符：跳过
		},
	}

	// 首次观测：仅合法的 caller_q1、caller_q2 入队落库
	obs.Observe(req)
	// 节流窗口内重复观测：应被内存去重拦截，不重复写入
	advance(1 * time.Minute)
	obs.Observe(req)

	// 结构变化（OptionCount 3 -> 4）：应绕过节流立即写入
	reqChanged := &domain.ParsedRequest{
		Protocol: domain.ProtocolDecisions,
		Questions: []domain.Question{
			{ID: "caller_q2", Index: 0, SourceType: "choice", Kind: domain.KindCategorical, OptionCount: 4},
		},
	}
	obs.Observe(reqChanged)

	// 超过节流窗口后再次观测 caller_q1：应刷新落库
	advance(5 * time.Minute)
	obs.Observe(&domain.ParsedRequest{
		Protocol:  domain.ProtocolDecisions,
		Questions: []domain.Question{{ID: "caller_q1", Index: 0, SourceType: "predicate", Kind: domain.KindBinary}},
	})

	// 清空缓存后再观测：即使未过节流窗口也应重新落库
	obs.ResetCache()
	obs.Observe(&domain.ParsedRequest{
		Protocol:  domain.ProtocolDecisions,
		Questions: []domain.Question{{ID: "caller_q1", Index: 0, SourceType: "predicate", Kind: domain.KindBinary}},
	})

	require.NoError(t, obs.Close(context.Background()))
	got := sink.all()
	// 期望：首次(q1, q2) + 结构变更(q2:4) + 超窗(q1) + 重置后(q1) = 5 条
	require.Len(t, got, 5)
	assert.Equal(t, "caller_q1", got[0].QuestionID)
	assert.Equal(t, "caller_q2", got[1].QuestionID)
	assert.Equal(t, 3, got[1].OptionCount)
	assert.Equal(t, "caller_q2", got[2].QuestionID)
	assert.Equal(t, 4, got[2].OptionCount)
	assert.Equal(t, "caller_q1", got[3].QuestionID)
	assert.Equal(t, "caller_q1", got[4].QuestionID)
	assert.Equal(t, uint64(0), obs.Dropped())
}

type blockingSink struct {
	block chan struct{}
}

func (b *blockingSink) UpsertBatch(ctx context.Context, _ []store.ObservedQuestion) error {
	select {
	case <-b.block:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestQuestionObserver_队满丢弃计数且关闭取消阻塞落库(t *testing.T) {
	sink := &blockingSink{block: make(chan struct{})}
	obs := store.NewQuestionObserver(sink, store.ObserverOptions{
		ThrottleWindow: 5 * time.Minute,
		MaxCacheSize:   100,
		QueueSize:      1,
		BatchSize:      1,
		FlushInterval:  10 * time.Millisecond,
	})
	for i := 0; i < 20; i++ {
		obs.Observe(&domain.ParsedRequest{
			Protocol:  domain.ProtocolDecisions,
			Questions: []domain.Question{{ID: "q_" + string(rune('a'+i)), Index: 0, SourceType: "predicate", Kind: domain.KindBinary}},
		})
	}
	assert.Greater(t, obs.Dropped(), uint64(0), "队列满时应记录丢弃计数")

	// 关闭时即便 sink 阻塞，也应能随超时取消并干净退出，不发生 goroutine 泄漏
	closeCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_ = obs.Close(closeCtx)
}
