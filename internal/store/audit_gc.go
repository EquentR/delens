package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// AuditGCAdvisoryLockKey 是多层实例互斥执行审计分批 GC 所用的 PostgreSQL Advisory Lock 键。
const AuditGCAdvisoryLockKey int64 = 0x64656c656e736763

// ErrAuditGCAlreadyRunning 表示已有其他实例或触发正在持有审计 GC 锁。
var ErrAuditGCAlreadyRunning = errors.New("审计日志清理任务正在执行中")

// AuditGCStatus 描述最近一次分层审计 GC 的持久化状态（来自 audit_gc_status 表）。
type AuditGCStatus struct {
	LastRunAt           *time.Time `json:"last_run_at"`
	LastTrigger         string     `json:"last_trigger"`
	LastStatus          string     `json:"last_status"`
	LastDeletedLong     int64      `json:"last_deleted_long"`
	LastDeletedShort    int64      `json:"last_deleted_short"`
	LastDeletedPayloads int64      `json:"last_deleted_payloads"`
	LastDurationMS      int64      `json:"last_duration_ms"`
	LastErrorType       string     `json:"last_error_type"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// AuditGCParams 控制单轮分批 GC 的保留期与批量上限。
type AuditGCParams struct {
	Now        time.Time
	Trigger    string // "scheduled" | "manual"
	LongDays   int
	ShortDays  int
	BatchSize  int
	MaxBatches int
	BatchPause time.Duration
}

// DefaultAuditGCParams 返回单轮 GC 的默认批量与让步参数。
func DefaultAuditGCParams() AuditGCParams {
	return AuditGCParams{
		Trigger:    "scheduled",
		LongDays:   DefaultRetentionLongDays,
		ShortDays:  DefaultRetentionShortDays,
		BatchSize:  1000,
		MaxBatches: 500,
		BatchPause: 50 * time.Millisecond,
	}
}

// AuditGCResult 报告单轮 GC 的执行统计。
type AuditGCResult struct {
	Trigger         string
	SkippedLocked   bool
	DeletedLong     int64
	DeletedShort    int64
	DeletedPayloads int64
	DurationMS      int64
}

// AuditGCStore 负责在 PostgreSQL 上执行分批异步分层审计清理与状态读写。
type AuditGCStore struct {
	s *Store
}

// NewAuditGCStore 返回审计 GC 仓储。
func NewAuditGCStore(s *Store) *AuditGCStore {
	return &AuditGCStore{s: s}
}

type auditGCStatusRow struct {
	LastRunAt           *time.Time `gorm:"column:last_run_at"`
	LastTrigger         string     `gorm:"column:last_trigger"`
	LastStatus          string     `gorm:"column:last_status"`
	LastDeletedLong     int64      `gorm:"column:last_deleted_long"`
	LastDeletedShort    int64      `gorm:"column:last_deleted_short"`
	LastDeletedPayloads int64      `gorm:"column:last_deleted_payloads"`
	LastDurationMS      int64      `gorm:"column:last_duration_ms"`
	LastErrorType       string     `gorm:"column:last_error_type"`
	UpdatedAt           time.Time  `gorm:"column:updated_at"`
}

// GetStatus 读取最近一次审计 GC 执行状态。
func (g *AuditGCStore) GetStatus(ctx context.Context) (AuditGCStatus, error) {
	var rows []auditGCStatusRow
	err := g.s.DB.WithContext(ctx).Raw(`
		SELECT last_run_at, last_trigger, last_status,
		       last_deleted_long, last_deleted_short, last_deleted_payloads,
		       last_duration_ms, last_error_type, updated_at
		FROM audit_gc_status
		WHERE id = 1`).Scan(&rows).Error
	if err != nil {
		return AuditGCStatus{}, fmt.Errorf("读取审计 GC 状态失败：%w", err)
	}
	if len(rows) == 0 {
		return AuditGCStatus{LastStatus: "idle"}, nil
	}
	r := rows[0]
	return AuditGCStatus{
		LastRunAt:           r.LastRunAt,
		LastTrigger:         r.LastTrigger,
		LastStatus:          r.LastStatus,
		LastDeletedLong:     r.LastDeletedLong,
		LastDeletedShort:    r.LastDeletedShort,
		LastDeletedPayloads: r.LastDeletedPayloads,
		LastDurationMS:      r.LastDurationMS,
		LastErrorType:       r.LastErrorType,
		UpdatedAt:           r.UpdatedAt,
	}, nil
}

// Execute 获取会话级 PostgreSQL Advisory Lock，按分层保留天数分批清理过期审计与载荷记录。
func (g *AuditGCStore) Execute(ctx context.Context, p AuditGCParams) (AuditGCResult, error) {
	if !ValidRetentionDays(p.LongDays) || !ValidRetentionDays(p.ShortDays) {
		return AuditGCResult{}, fmt.Errorf("%w：long=%d short=%d", ErrInvalidRetentionDays, p.LongDays, p.ShortDays)
	}
	if p.Now.IsZero() {
		p.Now = time.Now().UTC()
	}
	if p.Trigger != "manual" {
		p.Trigger = "scheduled"
	}
	if p.BatchSize <= 0 {
		p.BatchSize = 1000
	}
	if p.MaxBatches <= 0 {
		p.MaxBatches = 500
	}

	// Advisory Lock 是连接会话级锁，必须在同一条 *sql.Conn 上加锁与解锁。
	conn, err := g.s.SQLDB().Conn(ctx)
	if err != nil {
		return AuditGCResult{}, fmt.Errorf("获取数据库连接失败：%w", err)
	}
	defer func() { _ = conn.Close() }()

	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, AuditGCAdvisoryLockKey).Scan(&locked); err != nil {
		return AuditGCResult{}, fmt.Errorf("尝试获取审计 GC 互斥锁失败：%w", err)
	}
	if !locked {
		return AuditGCResult{Trigger: p.Trigger, SkippedLocked: true}, ErrAuditGCAlreadyRunning
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = conn.ExecContext(unlockCtx, `SELECT pg_advisory_unlock($1)`, AuditGCAdvisoryLockKey)
	}()

	start := time.Now()
	_ = g.markRunning(p.Trigger)

	res := AuditGCResult{Trigger: p.Trigger}
	var runErr error

	if p.ShortDays > 0 {
		cutoff := p.Now.Add(-time.Duration(p.ShortDays) * 24 * time.Hour)
		res.DeletedShort, runErr = g.deleteAuditTierBatches(ctx, "short", cutoff, p)
	}
	if runErr == nil && p.LongDays > 0 {
		cutoff := p.Now.Add(-time.Duration(p.LongDays) * 24 * time.Hour)
		res.DeletedLong, runErr = g.deleteAuditTierBatches(ctx, "long", cutoff, p)
		if runErr == nil {
			res.DeletedPayloads, runErr = g.deletePayloadBatches(ctx, cutoff, p)
		}
	}

	res.DurationMS = time.Since(start).Milliseconds()
	g.finishStatus(res, runErr)
	if runErr != nil {
		return res, runErr
	}
	return res, nil
}

func (g *AuditGCStore) deleteAuditTierBatches(ctx context.Context, tier string, cutoff time.Time, p AuditGCParams) (int64, error) {
	var total int64
	for batch := 0; batch < p.MaxBatches; batch++ {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		tx := g.s.DB.WithContext(ctx).Exec(`
			WITH victims AS (
				SELECT id, created_at
				FROM audit_events
				WHERE retention_tier = ? AND created_at < ?
				ORDER BY created_at ASC, id ASC
				LIMIT ?
			)
			DELETE FROM audit_events a
			USING victims v
			WHERE a.id = v.id AND a.created_at = v.created_at`,
			tier, cutoff, p.BatchSize)
		if tx.Error != nil {
			return total, fmt.Errorf("清理 %s 审计事件失败：%w", tier, tx.Error)
		}
		total += tx.RowsAffected
		if tx.RowsAffected < int64(p.BatchSize) {
			break
		}
		if err := pauseWithContext(ctx, p.BatchPause); err != nil {
			return total, err
		}
	}
	return total, nil
}

func (g *AuditGCStore) deletePayloadBatches(ctx context.Context, cutoff time.Time, p AuditGCParams) (int64, error) {
	var total int64
	for batch := 0; batch < p.MaxBatches; batch++ {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		tx := g.s.DB.WithContext(ctx).Exec(`
			WITH victims AS (
				SELECT trace_id, created_at
				FROM audit_event_payloads
				WHERE created_at < ?
				ORDER BY created_at ASC, trace_id ASC
				LIMIT ?
			)
			DELETE FROM audit_event_payloads p
			USING victims v
			WHERE p.trace_id = v.trace_id AND p.created_at = v.created_at`,
			cutoff, p.BatchSize)
		if tx.Error != nil {
			return total, fmt.Errorf("清理触发载荷子表失败：%w", tx.Error)
		}
		total += tx.RowsAffected
		if tx.RowsAffected < int64(p.BatchSize) {
			break
		}
		if err := pauseWithContext(ctx, p.BatchPause); err != nil {
			return total, err
		}
	}
	return total, nil
}

func pauseWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (g *AuditGCStore) markRunning(trigger string) error {
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return g.s.DB.WithContext(c).Exec(`
		INSERT INTO audit_gc_status (id, last_trigger, last_status, last_error_type, updated_at)
		VALUES (1, ?, 'running', '', now())
		ON CONFLICT (id) DO UPDATE SET
			last_trigger = EXCLUDED.last_trigger,
			last_status = 'running',
			last_error_type = '',
			updated_at = now()`,
		trigger).Error
}

func (g *AuditGCStore) finishStatus(res AuditGCResult, runErr error) {
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status := "succeeded"
	errType := ""
	if runErr != nil {
		status = "failed"
		if errors.Is(runErr, context.Canceled) {
			errType = "canceled"
		} else if errors.Is(runErr, context.DeadlineExceeded) {
			errType = "timeout"
		} else {
			errType = "db_error"
		}
	}
	_ = g.s.DB.WithContext(c).Exec(`
		INSERT INTO audit_gc_status (
			id, last_run_at, last_trigger, last_status,
			last_deleted_long, last_deleted_short, last_deleted_payloads,
			last_duration_ms, last_error_type, updated_at
		) VALUES (1, now(), ?, ?, ?, ?, ?, ?, ?, now())
		ON CONFLICT (id) DO UPDATE SET
			last_run_at = EXCLUDED.last_run_at,
			last_trigger = EXCLUDED.last_trigger,
			last_status = EXCLUDED.last_status,
			last_deleted_long = EXCLUDED.last_deleted_long,
			last_deleted_short = EXCLUDED.last_deleted_short,
			last_deleted_payloads = EXCLUDED.last_deleted_payloads,
			last_duration_ms = EXCLUDED.last_duration_ms,
			last_error_type = EXCLUDED.last_error_type,
			updated_at = now()`,
		res.Trigger, status, res.DeletedLong, res.DeletedShort, res.DeletedPayloads, res.DurationMS, errType).Error
}
