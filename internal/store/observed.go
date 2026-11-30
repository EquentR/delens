package store

import (
	"container/list"
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
)

// ObservedQuestion 是调用方请求中观测到的目标题结构元数据（严禁包含原文或提示词，ADR-0010）。
type ObservedQuestion struct {
	Protocol    domain.Protocol     `json:"protocol" gorm:"column:protocol"`
	QuestionID  string              `json:"question_id" gorm:"column:question_id"`
	Kind        domain.QuestionKind `json:"kind" gorm:"column:kind"`
	SourceType  string              `json:"source_type" gorm:"column:source_type"`
	OptionCount int                 `json:"option_count" gorm:"column:option_count"`
	LevelCount  int                 `json:"level_count" gorm:"column:level_count"`
	FirstSeenAt time.Time           `json:"first_seen_at" gorm:"column:first_seen_at"`
	LastSeenAt  time.Time           `json:"last_seen_at" gorm:"column:last_seen_at"`
}

func (ObservedQuestion) TableName() string { return "observed_questions" }

// ObservedFilter 是查询观测目标题缓存的可选筛选条件。
type ObservedFilter struct {
	Protocol domain.Protocol
	Kind     domain.QuestionKind
	Query    string
	Limit    int
}

// DefaultMaxObservedQuestions 是数据库与内存观测缓存的默认容量上限（防爆保护）。
const DefaultMaxObservedQuestions = 1000

// ObservedQuestionStore 是调用方目标题观测缓存的持久化仓库。
type ObservedQuestionStore struct {
	s      *Store
	maxCap int
}

// NewObservedQuestionStore 返回基于 s 的观测缓存仓库。
func NewObservedQuestionStore(s *Store) *ObservedQuestionStore {
	return &ObservedQuestionStore{s: s, maxCap: DefaultMaxObservedQuestions}
}

// UpsertBatch 批量去重写入观测到的目标题元数据，按主键排序以避免并发死锁，并在超限时裁剪最旧条目。
func (os *ObservedQuestionStore) UpsertBatch(ctx context.Context, items []ObservedQuestion) error {
	if len(items) == 0 {
		return nil
	}
	// 批内按主键去重（保留最新时间）并按主键字典序排序，防止多实例并发写入发生 PostgreSQL 行锁死锁。
	dedup := make(map[obsKey]ObservedQuestion, len(items))
	for _, it := range items {
		k := obsKey{protocol: it.Protocol, id: it.QuestionID, kind: it.Kind}
		if prev, ok := dedup[k]; ok {
			if it.LastSeenAt.Before(prev.LastSeenAt) {
				continue
			}
			if it.OptionCount == 0 && prev.OptionCount > 0 {
				it.OptionCount = prev.OptionCount
			}
			if it.LevelCount == 0 && prev.LevelCount > 0 {
				it.LevelCount = prev.LevelCount
			}
		}
		dedup[k] = it
	}
	sorted := make([]ObservedQuestion, 0, len(dedup))
	for _, it := range dedup {
		sorted = append(sorted, it)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Protocol != sorted[j].Protocol {
			return sorted[i].Protocol < sorted[j].Protocol
		}
		if sorted[i].QuestionID != sorted[j].QuestionID {
			return sorted[i].QuestionID < sorted[j].QuestionID
		}
		return sorted[i].Kind < sorted[j].Kind
	})

	return os.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, it := range sorted {
			seenAt := it.LastSeenAt
			if seenAt.IsZero() {
				seenAt = time.Now().UTC()
			}
			firstAt := it.FirstSeenAt
			if firstAt.IsZero() {
				firstAt = seenAt
			}
			res := tx.Exec(`
				INSERT INTO observed_questions (protocol, question_id, kind, source_type, option_count, level_count, first_seen_at, last_seen_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (protocol, question_id, kind) DO UPDATE SET
					source_type = CASE WHEN EXCLUDED.source_type <> '' THEN EXCLUDED.source_type ELSE observed_questions.source_type END,
					option_count = CASE WHEN EXCLUDED.option_count > 0 THEN EXCLUDED.option_count ELSE observed_questions.option_count END,
					level_count = CASE WHEN EXCLUDED.level_count > 0 THEN EXCLUDED.level_count ELSE observed_questions.level_count END,
					last_seen_at = GREATEST(observed_questions.last_seen_at, EXCLUDED.last_seen_at)`,
				string(it.Protocol), it.QuestionID, string(it.Kind), it.SourceType,
				it.OptionCount, it.LevelCount, firstAt, seenAt)
			if res.Error != nil {
				return fmt.Errorf("写入调用方目标题观测缓存失败：%w", res.Error)
			}
		}
		if os.maxCap > 0 {
			res := tx.Exec(`
				DELETE FROM observed_questions
				WHERE (protocol, question_id, kind) IN (
					SELECT protocol, question_id, kind
					FROM observed_questions
					ORDER BY last_seen_at DESC
					OFFSET ?
				)`, os.maxCap)
			if res.Error != nil {
				return fmt.Errorf("裁剪调用方目标题观测缓存失败：%w", res.Error)
			}
		}
		return nil
	})
}

// List 按最近观测时间降序查询去重后的调用方目标题列表。
func (os *ObservedQuestionStore) List(ctx context.Context, f ObservedFilter) ([]ObservedQuestion, error) {
	q := os.s.DB.WithContext(ctx).Model(&ObservedQuestion{})
	if f.Protocol != "" {
		q = q.Where("protocol = ?", string(f.Protocol))
	}
	if f.Kind != "" {
		q = q.Where("kind = ?", string(f.Kind))
	}
	if s := strings.TrimSpace(f.Query); s != "" {
		q = q.Where(`question_id ILIKE ? ESCAPE '\'`, "%"+escapeLike(s)+"%")
	}
	limit := f.Limit
	if limit <= 0 || limit > os.maxCap {
		limit = os.maxCap
	}
	var out []ObservedQuestion
	if err := q.Order("last_seen_at DESC, protocol ASC, question_id ASC").Limit(limit).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("读取调用方目标题观测缓存失败：%w", err)
	}
	if out == nil {
		out = []ObservedQuestion{}
	}
	return out, nil
}

// Delete 删除单条观测缓存记录。
func (os *ObservedQuestionStore) Delete(ctx context.Context, protocol domain.Protocol, questionID string, kind domain.QuestionKind) error {
	res := os.s.DB.WithContext(ctx).Exec(
		`DELETE FROM observed_questions WHERE protocol = ? AND question_id = ? AND kind = ?`,
		string(protocol), questionID, string(kind))
	if res.Error != nil {
		return fmt.Errorf("删除观测目标题失败：%w", res.Error)
	}
	return nil
}

// Clear 清空全部观测缓存记录。
func (os *ObservedQuestionStore) Clear(ctx context.Context) error {
	if err := os.s.DB.WithContext(ctx).Exec(`DELETE FROM observed_questions`).Error; err != nil {
		return fmt.Errorf("清空观测目标题缓存失败：%w", err)
	}
	return nil
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// ObservedSink 接收批量落库的观测目标题（*ObservedQuestionStore 满足它）。
type ObservedSink interface {
	UpsertBatch(ctx context.Context, items []ObservedQuestion) error
}

// ObserverOptions 配置异步去重目标题观测器的节流与缓冲参数。
type ObserverOptions struct {
	ThrottleWindow time.Duration
	MaxCacheSize   int
	QueueSize      int
	BatchSize      int
	FlushInterval  time.Duration
	Now            func() time.Time
	Logger         *zap.Logger
}

type obsKey struct {
	protocol domain.Protocol
	id       string
	kind     domain.QuestionKind
}

type obsEntry struct {
	key         obsKey
	sourceType  string
	optionCount int
	levelCount  int
	lastFlushed time.Time
}

// QuestionObserver 在主链路上做零阻塞内存去重与节流（RWMutex 快路径 + O(1) LRU），后台异步批量落库。
// 满足 router.QuestionObserver 接口。
type QuestionObserver struct {
	sink           ObservedSink
	throttleWindow time.Duration
	maxCacheSize   int
	batchSize      int
	flushInterval  time.Duration
	now            func() time.Time
	logger         *zap.Logger

	mu      sync.RWMutex
	cache   map[obsKey]*list.Element
	lru     *list.List
	closed  bool
	dropped atomic.Uint64

	baseCtx    context.Context
	cancelBase context.CancelFunc
	closeOnce  sync.Once
	ch         chan ObservedQuestion
	stop       chan struct{}
	done       chan struct{}
}

// NewQuestionObserver 创建并启动后台刷盘协程的观测器。sink 为 nil 时为无操作观测器。
func NewQuestionObserver(sink ObservedSink, opts ObserverOptions) *QuestionObserver {
	if opts.ThrottleWindow <= 0 {
		opts.ThrottleWindow = 5 * time.Minute
	}
	if opts.MaxCacheSize <= 0 {
		opts.MaxCacheSize = DefaultMaxObservedQuestions
	}
	if opts.QueueSize <= 0 {
		opts.QueueSize = 512
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 64
	}
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = 2 * time.Second
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = zap.NewNop()
	}

	baseCtx, cancelBase := context.WithCancel(context.Background())
	o := &QuestionObserver{
		sink:           sink,
		throttleWindow: opts.ThrottleWindow,
		maxCacheSize:   opts.MaxCacheSize,
		batchSize:      opts.BatchSize,
		flushInterval:  opts.FlushInterval,
		now:            opts.Now,
		logger:         opts.Logger,
		cache:          make(map[obsKey]*list.Element, 64),
		lru:            list.New(),
		baseCtx:        baseCtx,
		cancelBase:     cancelBase,
		ch:             make(chan ObservedQuestion, opts.QueueSize),
		stop:           make(chan struct{}),
		done:           make(chan struct{}),
	}
	go o.loop()
	return o
}

// Dropped 返回因队列满而被丢弃的观测事件累计数量。
func (o *QuestionObserver) Dropped() uint64 {
	if o == nil {
		return 0
	}
	return o.dropped.Load()
}

// Observe 从已解析请求中提取安全的调用方目标题元数据并异步去重入队，绝不阻塞主链路。
func (o *QuestionObserver) Observe(req *domain.ParsedRequest) {
	if o == nil || req == nil || req.Protocol == "" || len(req.Questions) == 0 {
		return
	}
	// 在锁外完成过滤与校验，避免占用锁。
	var valid []domain.Question
	for _, q := range req.Questions {
		if observableQuestion(q) {
			valid = append(valid, q)
		}
	}
	if len(valid) == 0 {
		return
	}

	now := o.now().UTC()

	// 读锁快路径：绝大多数稳态请求全命中节流缓存且无结构变化，零写锁竞争。
	o.mu.RLock()
	if o.closed {
		o.mu.RUnlock()
		return
	}
	needWrite := false
	for _, q := range valid {
		key := obsKey{protocol: req.Protocol, id: q.ID, kind: q.Kind}
		el, exists := o.cache[key]
		if !exists {
			needWrite = true
			break
		}
		prev := el.Value.(*obsEntry)
		if prev.sourceType != q.SourceType ||
			prev.optionCount != q.OptionCount ||
			prev.levelCount != q.LevelCount ||
			now.Sub(prev.lastFlushed) >= o.throttleWindow {
			needWrite = true
			break
		}
	}
	o.mu.RUnlock()
	if !needWrite {
		return
	}

	// 写锁路径：二次检查并直接非阻塞入队；只有成功入队的项才更新节流时间戳，防止队满丢弃后长时间不再重试。
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return
	}
	var droppedNow uint64
	for _, q := range valid {
		key := obsKey{protocol: req.Protocol, id: q.ID, kind: q.Kind}
		if el, exists := o.cache[key]; exists {
			prev := el.Value.(*obsEntry)
			unchanged := prev.sourceType == q.SourceType &&
				prev.optionCount == q.OptionCount &&
				prev.levelCount == q.LevelCount
			if unchanged && now.Sub(prev.lastFlushed) < o.throttleWindow {
				continue
			}
		}

		item := ObservedQuestion{
			Protocol:    req.Protocol,
			QuestionID:  q.ID,
			Kind:        q.Kind,
			SourceType:  q.SourceType,
			OptionCount: q.OptionCount,
			LevelCount:  q.LevelCount,
			FirstSeenAt: now,
			LastSeenAt:  now,
		}
		select {
		case o.ch <- item:
			o.upsertCacheLocked(key, q, now)
		default:
			droppedNow++
		}
	}
	o.mu.Unlock()

	if droppedNow > 0 {
		total := o.dropped.Add(droppedNow)
		if total == droppedNow || total%100 == 0 {
			o.logger.Warn("调用方目标题观测队列已满，部分观测记录已丢弃", zap.Uint64("dropped_total", total))
		}
	}
}

func (o *QuestionObserver) upsertCacheLocked(key obsKey, q domain.Question, now time.Time) {
	if el, exists := o.cache[key]; exists {
		ent := el.Value.(*obsEntry)
		ent.sourceType = q.SourceType
		ent.optionCount = q.OptionCount
		ent.levelCount = q.LevelCount
		ent.lastFlushed = now
		o.lru.MoveToFront(el)
		return
	}
	if len(o.cache) >= o.maxCacheSize {
		if back := o.lru.Back(); back != nil {
			ent := back.Value.(*obsEntry)
			delete(o.cache, ent.key)
			o.lru.Remove(back)
		}
	}
	el := o.lru.PushFront(&obsEntry{
		key:         key,
		sourceType:  q.SourceType,
		optionCount: q.OptionCount,
		levelCount:  q.LevelCount,
		lastFlushed: now,
	})
	o.cache[key] = el
}

// ResetCache 清空内存去重节流状态（在管理端删除/清空观测缓存后调用）。
func (o *QuestionObserver) ResetCache() {
	if o == nil {
		return
	}
	o.mu.Lock()
	clear(o.cache)
	o.lru.Init()
	o.mu.Unlock()
}

// Close 停止接收新项并在 ctx 期限内排空队列；若超时则主动取消后台刷盘并等待协程彻底退出，防止访问已关闭数据库。
func (o *QuestionObserver) Close(ctx context.Context) error {
	if o == nil {
		return nil
	}
	o.closeOnce.Do(func() {
		o.mu.Lock()
		o.closed = true
		close(o.stop)
		o.mu.Unlock()
	})

	select {
	case <-o.done:
		o.cancelBase()
		return nil
	case <-ctx.Done():
		o.cancelBase()
		<-o.done
		return ctx.Err()
	}
}

func (o *QuestionObserver) loop() {
	defer close(o.done)
	ticker := time.NewTicker(o.flushInterval)
	defer ticker.Stop()

	buf := make([]ObservedQuestion, 0, o.batchSize)
	flush := func() {
		if len(buf) == 0 {
			return
		}
		if o.sink != nil && o.baseCtx.Err() == nil {
			ctx, cancel := context.WithTimeout(o.baseCtx, 5*time.Second)
			if err := o.sink.UpsertBatch(ctx, buf); err != nil && o.baseCtx.Err() == nil {
				o.logger.Warn("批量写入调用方目标题观测缓存失败", zap.Int("batch_size", len(buf)), zap.Error(err))
			}
			cancel()
		}
		buf = buf[:0]
	}

	for {
		select {
		case item := <-o.ch:
			buf = append(buf, item)
			if len(buf) >= o.batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-o.stop:
			for {
				if o.baseCtx.Err() != nil {
					return
				}
				select {
				case item := <-o.ch:
					buf = append(buf, item)
					if len(buf) >= o.batchSize {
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

func observableQuestion(q domain.Question) bool {
	if q.Injected || q.ID == "" || domain.IsInjectedID(q.ID) {
		return false
	}
	switch q.Kind {
	case domain.KindBinary, domain.KindCategorical, domain.KindOrdinal:
	default:
		return false
	}
	if strings.TrimSpace(q.ID) != q.ID || utf8.RuneCountInString(q.ID) > risk.MaxSelectorLength || !utf8.ValidString(q.ID) {
		return false
	}
	for _, r := range q.ID {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
