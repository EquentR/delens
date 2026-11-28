package audit_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
)

func longEv(id string) audit.Event {
	return audit.Event{TraceID: id, RouteState: domain.RouteHitUpstream, RetentionTier: audit.TierLong}
}

func shortEv(id string) audit.Event {
	return audit.Event{TraceID: id, RouteState: domain.RouteMissBypass, RetentionTier: audit.TierShort}
}

func ids(evs []audit.Event) []string {
	out := make([]string, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.TraceID)
	}
	return out
}

func TestQueue_未满时全部接收且长期优先出队(t *testing.T) {
	q := audit.NewQueue(2, 2)
	for _, e := range []audit.Event{shortEv("s1"), longEv("l1"), shortEv("s2"), longEv("l2")} {
		assert.Equal(t, audit.PushResult{}, q.Push(e))
	}
	assert.Equal(t, 4, q.Len())
	assert.Equal(t, []string{"l1", "l2", "s1"}, ids(q.PopBatch(3)))
	assert.Equal(t, []string{"s2"}, ids(q.PopBatch(10)))
	assert.Equal(t, 0, q.Len())
	assert.Empty(t, q.PopBatch(10))
}

func TestQueue_满载策略(t *testing.T) {
	fill := func(q *audit.Queue, prefix string, n int, mk func(string) audit.Event) {
		for i := 0; i < n; i++ {
			require.Equal(t, audit.PushResult{}, q.Push(mk(fmt.Sprintf("%s%d", prefix, i))))
		}
	}

	t.Run("短期队列满：丢弃新的短期事件并按短期计数", func(t *testing.T) {
		q := audit.NewQueue(2, 2)
		fill(q, "s", 2, shortEv)
		fill(q, "l", 2, longEv)
		assert.Equal(t, audit.PushResult{DroppedShort: 1}, q.Push(shortEv("s-new")))
		assert.Equal(t, audit.DropCounts{Short: 1}, q.Dropped())
		assert.Equal(t, []string{"l0", "l1", "s0", "s1"}, ids(q.PopBatch(10)))
	})

	t.Run("长期队列满但短期队列有空位：长期事件借用空位，不丢弃", func(t *testing.T) {
		q := audit.NewQueue(1, 2)
		fill(q, "l", 1, longEv)
		assert.Equal(t, audit.PushResult{}, q.Push(longEv("l-borrow")))
		assert.Equal(t, audit.DropCounts{}, q.Dropped())
		assert.Equal(t, 2, q.Len())
	})

	t.Run("两级都满：长期事件挤掉最旧的短期事件", func(t *testing.T) {
		q := audit.NewQueue(1, 2)
		fill(q, "l", 1, longEv)
		fill(q, "s", 2, shortEv)
		assert.Equal(t, audit.PushResult{DroppedShort: 1}, q.Push(longEv("l-new")))
		assert.Equal(t, audit.DropCounts{Short: 1}, q.Dropped())
		assert.Equal(t, []string{"l0", "s1", "l-new"}, ids(q.PopBatch(10)))
	})

	t.Run("短期队列被借用的长期事件占满：新短期事件被丢弃", func(t *testing.T) {
		q := audit.NewQueue(1, 1)
		fill(q, "l", 2, longEv) // 第二条借用短期队列
		assert.Equal(t, audit.PushResult{DroppedShort: 1}, q.Push(shortEv("s")))
		assert.Equal(t, []string{"l0", "l1"}, ids(q.PopBatch(10)))
	})

	t.Run("两级都被长期事件占满：新的长期事件被丢弃并按长期计数", func(t *testing.T) {
		q := audit.NewQueue(1, 1)
		fill(q, "l", 2, longEv)
		assert.Equal(t, audit.PushResult{DroppedLong: 1}, q.Push(longEv("l-new")))
		assert.Equal(t, audit.DropCounts{Long: 1}, q.Dropped())
		assert.Equal(t, []string{"l0", "l1"}, ids(q.PopBatch(10)))
	})

	t.Run("总量永不超过两级容量之和", func(t *testing.T) {
		q := audit.NewQueue(3, 4)
		for i := 0; i < 100; i++ {
			q.Push(longEv("l"))
			q.Push(shortEv("s"))
			require.LessOrEqual(t, q.Len(), 7)
		}
	})
}

func TestQueue_容量下限为1(t *testing.T) {
	q := audit.NewQueue(0, -3)
	assert.Equal(t, audit.PushResult{}, q.Push(longEv("l")))
	assert.Equal(t, audit.PushResult{}, q.Push(shortEv("s")))
}
