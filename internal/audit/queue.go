package audit

import "sync"

// PushResult 描述一次 Push 造成的丢弃：按被丢弃事件的层级计数。
// 被丢弃的可能是新事件本身，也可能是被挤掉的旧短期事件。
type PushResult struct {
	DroppedLong  int
	DroppedShort int
}

// DropCounts 是按层级累计的丢弃数量。
type DropCounts struct {
	Long  int64
	Short int64
}

// Queue 是两级有界队列（长期、短期），所有方法并发安全且不阻塞（仅短暂持有互斥锁）。
//
// 满载策略（尽力而为，不承诺可靠性）：
//   - 短期事件：短期队列已满则丢弃新事件。
//   - 长期事件：优先进入长期队列；长期队列已满时借用短期队列的空位；
//     仍无空位则挤掉短期队列中最旧的短期事件；短期队列已无短期事件可挤时丢弃新事件。
//   - 出队顺序：先长期队列，再短期队列（含借用空位的长期事件）。
type Queue struct {
	mu       sync.Mutex
	long     []Event
	short    []Event
	longCap  int
	shortCap int
	dropped  DropCounts
}

// NewQueue 创建两级队列；容量小于 1 时按 1 处理。
func NewQueue(longCap, shortCap int) *Queue {
	if longCap < 1 {
		longCap = 1
	}
	if shortCap < 1 {
		shortCap = 1
	}
	return &Queue{longCap: longCap, shortCap: shortCap}
}

// Push 入队一个事件；事件的层级取自其 RetentionTier（非 TierLong 视为短期）。
func (q *Queue) Push(e Event) PushResult {
	q.mu.Lock()
	defer q.mu.Unlock()

	if e.RetentionTier != TierLong {
		if len(q.short) >= q.shortCap {
			q.dropped.Short++
			return PushResult{DroppedShort: 1}
		}
		q.short = append(q.short, e)
		return PushResult{}
	}

	if len(q.long) < q.longCap {
		q.long = append(q.long, e)
		return PushResult{}
	}
	if len(q.short) < q.shortCap {
		q.short = append(q.short, e)
		return PushResult{}
	}
	for i := range q.short {
		if q.short[i].RetentionTier != TierLong {
			q.short = append(q.short[:i], q.short[i+1:]...)
			q.short = append(q.short, e)
			q.dropped.Short++
			return PushResult{DroppedShort: 1}
		}
	}
	q.dropped.Long++
	return PushResult{DroppedLong: 1}
}

// PopBatch 取出至多 max 个事件，长期队列优先。
func (q *Queue) PopBatch(max int) []Event {
	q.mu.Lock()
	defer q.mu.Unlock()

	if max <= 0 {
		return nil
	}
	n := min(max, len(q.long)+len(q.short))
	if n == 0 {
		return nil
	}
	out := make([]Event, 0, n)
	k := min(n, len(q.long))
	out = append(out, q.long[:k]...)
	q.long = trimFront(q.long, k)
	if rest := n - k; rest > 0 {
		out = append(out, q.short[:rest]...)
		q.short = trimFront(q.short, rest)
	}
	return out
}

// trimFront 去掉切片前 k 个元素，清空被移除位置以便回收，并在排空时释放底层数组。
func trimFront(s []Event, k int) []Event {
	if k >= len(s) {
		return nil
	}
	clear(s[:k])
	return s[k:]
}

// Len 返回两级队列中的事件总数。
func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.long) + len(q.short)
}

// Dropped 返回按层级累计的丢弃数量。
func (q *Queue) Dropped() DropCounts {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.dropped
}
