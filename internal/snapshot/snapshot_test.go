package snapshot_test

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/rules"
	"github.com/EquentR/delens/internal/snapshot"
)

func kw(id, pattern string) rules.Definition {
	return rules.Definition{ID: id, Kind: rules.KindKeyword, Pattern: pattern, Enabled: true}
}

func TestHolder_初始无可用快照(t *testing.T) {
	var h snapshot.Holder
	assert.Nil(t, h.Load())
	assert.False(t, h.Ready())
}

func TestHolder_有效候选替换成功(t *testing.T) {
	var h snapshot.Holder
	errs := h.TryReplace(1, []rules.Definition{kw("k1", "alpha")})
	require.Empty(t, errs)

	snap := h.Load()
	require.NotNil(t, snap)
	assert.True(t, h.Ready())
	assert.EqualValues(t, 1, snap.Version)
	assert.False(t, snap.BuiltAt.IsZero())
	assert.True(t, snap.Rules.Match("alpha").Hit)
}

func TestHolder_非法候选不替换且保持旧快照(t *testing.T) {
	var h snapshot.Holder
	require.Empty(t, h.TryReplace(1, []rules.Definition{kw("k1", "alpha")}))
	before := h.Load()

	errs := h.TryReplace(2, []rules.Definition{
		kw("k1", "alpha"),
		{ID: "bad", Kind: rules.KindRegex, Pattern: `(unclosed`, Enabled: true},
	})
	require.NotEmpty(t, errs)

	after := h.Load()
	assert.Same(t, before, after, "失败的更新不得替换当前快照")
	assert.EqualValues(t, 1, after.Version)
	assert.True(t, after.Rules.Match("alpha").Hit)
}

func TestHolder_首次候选非法时仍无快照(t *testing.T) {
	var h snapshot.Holder
	errs := h.TryReplace(1, []rules.Definition{{ID: "bad", Kind: "magic", Pattern: "x", Enabled: true}})
	require.NotEmpty(t, errs)
	assert.Nil(t, h.Load())
	assert.False(t, h.Ready())
}

func TestHolder_已取得的快照不受后续替换影响(t *testing.T) {
	var h snapshot.Holder
	require.Empty(t, h.TryReplace(1, []rules.Definition{kw("k1", "alpha")}))
	old := h.Load()

	require.Empty(t, h.TryReplace(2, []rules.Definition{kw("k2", "beta")}))

	// 持有旧快照的请求继续使用旧规则。
	assert.True(t, old.Rules.Match("alpha").Hit)
	assert.False(t, old.Rules.Match("beta").Hit)
	assert.True(t, h.Load().Rules.Match("beta").Hit)
}

func TestHolder_并发读取与替换(t *testing.T) {
	var h snapshot.Holder
	require.Empty(t, h.TryReplace(1, []rules.Definition{kw("k", "alpha")}))

	var (
		wg      sync.WaitGroup
		stop    atomic.Bool
		version atomic.Int64
	)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				snap := h.Load()
				if snap == nil || !snap.Rules.Match("alpha beta").Hit {
					t.Error("读取到不一致的快照")
					return
				}
			}
		}()
	}
	for v := int64(2); v < 200; v++ {
		pattern := "alpha"
		if v%2 == 0 {
			pattern = "beta"
		}
		require.Empty(t, h.TryReplace(v, []rules.Definition{kw("k", pattern)}))
		version.Store(v)
	}
	stop.Store(true)
	wg.Wait()
	assert.EqualValues(t, 199, h.Load().Version)
}
