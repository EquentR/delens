package decisions_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapters/decisions"
	"github.com/EquentR/delens/internal/fixture"
)

func loadRegistry(t *testing.T) *fixture.Registry {
	t.Helper()
	set, err := decisions.Fixtures()
	require.NoError(t, err, "内嵌 fixture 必须能通过框架校验")
	reg := fixture.NewRegistry()
	require.NoError(t, reg.Register(set))
	return reg
}

// 三种已核实类型被覆盖且出处为 doc-derived；captured 门槛下均不覆盖。
func TestFixtures_Coverage(t *testing.T) {
	reg := loadRegistry(t)
	proto := string(decisions.Protocol)

	tests := []struct {
		name         string
		questionType string
		min          fixture.Level
		covered      bool
		safe         bool
	}{
		{"predicate 满足 doc-derived", "predicate", fixture.LevelDocDerived, true, true},
		{"choice 满足 doc-derived", "choice", fixture.LevelDocDerived, true, true},
		{"score 满足 doc-derived", "score", fixture.LevelDocDerived, true, true},
		{"predicate 不满足 captured", "predicate", fixture.LevelCaptured, false, false},
		{"未知类型不覆盖", "exotic", fixture.LevelDocDerived, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cov := reg.Coverage(proto, tc.questionType, tc.min)
			assert.Equal(t, tc.covered, cov.Covered)
			assert.Equal(t, tc.safe, reg.HasSafeResponse(proto, tc.questionType, tc.min))
		})
	}
}

// 所有 fixture 都带出处；pending 的 fixture 必须在 notes 中标注信息缺口，不得编造 body。
func TestFixtures_ProvenanceAndGapNotes(t *testing.T) {
	set, err := decisions.Fixtures()
	require.NoError(t, err)

	var pending, verified int
	for _, f := range set.All() {
		assert.Equal(t, string(decisions.Protocol), f.Protocol, f.ID)
		assert.Equal(t, fixture.LevelDocDerived, f.Provenance.Level, "%s：当前没有真实抓包，不得标 captured", f.ID)
		assert.NotEmpty(t, f.Provenance.Sources, f.ID)
		if f.Status == fixture.StatusPending {
			pending++
			assert.Contains(t, f.Notes, "I-01", "%s：pending fixture 必须标注信息缺口", f.ID)
			if f.Kind == fixture.KindError {
				assert.Empty(t, f.Body, "%s：未核实的错误体不得编造 body", f.ID)
			}
			continue
		}
		verified++
	}
	assert.Positive(t, pending, "错误体与图片请求必须以 pending 记录")
	assert.Positive(t, verified)
}

// I-02 已按官方 Returns schema 核实：predicate 答案没有 confidence。该结论必须记录在 fixture notes 中，
// 并且 predicate 响应 fixture 的 body 不含 confidence。
func TestFixtures_PredicateConfidenceResolution(t *testing.T) {
	set, err := decisions.Fixtures()
	require.NoError(t, err)
	var found bool
	for _, f := range set.All() {
		if f.ID != "decisions.predicate.response" {
			continue
		}
		found = true
		assert.Contains(t, f.Notes, "I-02")
		assert.NotContains(t, string(f.Body), "confidence")
	}
	require.True(t, found)
}

// 错误体 fixture 全部 pending：官方文档只给出 error.type / error.code / error.param 字段名，
// 没有 Decisions 端点的完整示例体，不编造。
func TestFixtures_ErrorBodiesPending(t *testing.T) {
	set, err := decisions.Fixtures()
	require.NoError(t, err)
	var n int
	for _, f := range set.All() {
		if f.Kind != fixture.KindError {
			continue
		}
		n++
		assert.Equal(t, fixture.StatusPending, f.Status, f.ID)
	}
	assert.GreaterOrEqual(t, n, 4)
}
