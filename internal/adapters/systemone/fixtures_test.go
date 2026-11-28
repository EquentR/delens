package systemone_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapters/systemone"
	"github.com/EquentR/delens/internal/fixture"
)

func loadRegistry(t *testing.T) *fixture.Registry {
	t.Helper()
	set, err := systemone.Fixtures()
	require.NoError(t, err, "内嵌 fixture 必须能通过框架校验")
	reg := fixture.NewRegistry()
	require.NoError(t, reg.Register(set))
	return reg
}

// 三种已核实类型被覆盖且出处为 doc-derived；box 与 captured 门槛下均不覆盖。
func TestFixtures_Coverage(t *testing.T) {
	reg := loadRegistry(t)
	proto := string(systemone.Protocol)

	tests := []struct {
		name         string
		questionType string
		min          fixture.Level
		covered      bool
		safe         bool
	}{
		{"noul 满足 doc-derived", "noul", fixture.LevelDocDerived, true, true},
		{"choice 满足 doc-derived", "choice", fixture.LevelDocDerived, true, true},
		{"score 满足 doc-derived", "score", fixture.LevelDocDerived, true, true},
		{"noul 不满足 captured", "noul", fixture.LevelCaptured, false, false},
		{"box 未核实，不覆盖", "box", fixture.LevelDocDerived, false, false},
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

// 所有 fixture 都带出处；pending 的 fixture 必须在 notes 中标注信息缺口。
func TestFixtures_ProvenanceAndGapNotes(t *testing.T) {
	set, err := systemone.Fixtures()
	require.NoError(t, err)

	var pending, verified int
	for _, f := range set.All() {
		assert.Equal(t, string(systemone.Protocol), f.Protocol, f.ID)
		assert.Equal(t, fixture.LevelDocDerived, f.Provenance.Level, "%s：当前没有真实抓包，不得标 captured", f.ID)
		assert.NotEmpty(t, f.Provenance.Sources, f.ID)
		if f.Status == fixture.StatusPending {
			pending++
			assert.Contains(t, f.Notes, "I-01", "%s：pending fixture 必须标注信息缺口", f.ID)
			continue
		}
		verified++
	}
	assert.Positive(t, pending, "box 与未核实的错误体必须以 pending 记录")
	assert.Positive(t, verified)
}

// 错误体：只有 OpenAPI 给出了示例的 422 为 verified，其余保持 pending，不编造错误体。
func TestFixtures_ErrorBodiesNotInvented(t *testing.T) {
	set, err := systemone.Fixtures()
	require.NoError(t, err)

	byID := map[string]fixture.Fixture{}
	for _, f := range set.All() {
		byID[f.ID] = f
	}
	tests := []struct {
		id     string
		status fixture.Status
	}{
		{"systemone.error.422-validation", fixture.StatusVerified},
		{"systemone.error.400-bad-request", fixture.StatusPending},
		{"systemone.error.401-unauthorized", fixture.StatusPending},
		{"systemone.error.413-too-large", fixture.StatusPending},
		{"systemone.error.429-rate-limited", fixture.StatusPending},
		{"systemone.error.5xx-upstream", fixture.StatusPending},
	}
	for _, tc := range tests {
		f, ok := byID[tc.id]
		require.True(t, ok, "缺少错误体 fixture %s", tc.id)
		assert.Equal(t, fixture.KindError, f.Kind, tc.id)
		assert.Equal(t, tc.status, f.Status, tc.id)
		if tc.status == fixture.StatusPending {
			assert.Empty(t, f.Body, "%s：未核实的错误体不得编造 body", tc.id)
		}
	}
}
