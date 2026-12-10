//go:build integration

package auditgc_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/auditgc"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/store"
	"github.com/EquentR/delens/internal/store/storetest"
)

func TestRunner_多实例集成端到端清理(t *testing.T) {
	s := storetest.NewMigratedStore(t)
	ss := store.NewSettingsStore(s)
	gcStore := store.NewAuditGCStore(s)
	sink := audit.NewGormSink(s.DB)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := ss.SetAuditSettings(ctx, store.AuditSettings{
		CaptureTriggeredPayload: false,
		RetentionLongDays:       180,
		RetentionShortDays:      3,
	})
	require.NoError(t, err)

	now := time.Now().UTC()
	require.NoError(t, sink.WriteBatch(ctx, []audit.Event{
		{CreatedAt: now.Add(-10 * 24 * time.Hour), TraceID: "old-short", Protocol: domain.ProtocolSystemOne, RouteState: domain.RouteMissBypass, RetentionTier: audit.TierShort},
		{CreatedAt: now.Add(-10 * 24 * time.Hour), TraceID: "recent-long", Protocol: domain.ProtocolSystemOne, RouteState: domain.RouteHitUpstream, RetentionTier: audit.TierLong},
	}))

	cfg := auditgc.DefaultConfig()
	cfg.BatchSize = 10
	cfg.BatchPause = 0

	r1 := auditgc.NewRunner(cfg, ss, gcStore, zap.NewNop())
	r2 := auditgc.NewRunner(cfg, ss, gcStore, zap.NewNop())

	var wg sync.WaitGroup
	wg.Add(2)
	var err1, err2 error
	var res1, res2 store.AuditGCResult
	go func() {
		defer wg.Done()
		res1, err1 = r1.RunNow(ctx)
	}()
	go func() {
		defer wg.Done()
		res2, err2 = r2.RunNow(ctx)
	}()
	wg.Wait()

	// 两个 Runner 均使用同一个库：要么顺序先后都成功且总共只删 1 条，要么一个成功一个因 AdvisoryLock 跳过。
	totalShort := res1.DeletedShort + res2.DeletedShort
	assert.Equal(t, int64(1), totalShort)
	if err1 != nil {
		assert.ErrorIs(t, err1, store.ErrAuditGCAlreadyRunning)
		require.NoError(t, err2)
	}
	if err2 != nil {
		assert.ErrorIs(t, err2, store.ErrAuditGCAlreadyRunning)
		require.NoError(t, err1)
	}

	var remaining []string
	require.NoError(t, s.DB.WithContext(ctx).Raw(`SELECT trace_id FROM audit_events`).Scan(&remaining).Error)
	assert.Equal(t, []string{"recent-long"}, remaining)

	st, err := gcStore.GetStatus(ctx)
	require.NoError(t, err)
	assert.Equal(t, "succeeded", st.LastStatus)
}
