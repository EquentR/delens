package adaptertest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter/adaptertest"
	"github.com/EquentR/delens/internal/adapter/adaptertest/fakeadapter"
)

func failedChecks(fs []adaptertest.Failure) map[string]bool {
	out := map[string]bool{}
	for _, f := range fs {
		out[f.Check] = true
	}
	return out
}

// 合规替身通过全部检查，且每个检查项确实被执行过（防止空转）。
func TestCheck_CompliantAdapterPasses(t *testing.T) {
	report := adaptertest.CheckReport(fakeadapter.New(fakeadapter.Faults{}), fakeadapter.Cases())
	require.Empty(t, report.Failures, "合规替身不应有失败：%v", report.Failures)
	for _, name := range adaptertest.AllChecks() {
		assert.Contains(t, report.Executed, name, "检查项 %s 未被执行", name)
	}
}

// Run 对合规替身直接通过。
func TestRun_CompliantAdapter(t *testing.T) {
	adaptertest.Run(t, fakeadapter.New(fakeadapter.Faults{}), fakeadapter.Cases())
}

// 每种故意违规的替身，必须被对应的检查项捕获。
func TestCheck_ViolatingAdaptersAreCaught(t *testing.T) {
	cases := []struct {
		name   string
		faults fakeadapter.Faults
		want   string
	}{
		{"不限制请求体", fakeadapter.Faults{NoBodyLimit: true}, adaptertest.CheckBodyLimit},
		{"不校验 trace id", fakeadapter.Faults{SkipTraceCheck: true}, adaptertest.CheckTraceID},
		{"非法 JSON 不被拒", fakeadapter.Faults{AcceptInvalidJSON: true}, adaptertest.CheckInvalidJSON},
		{"未知类型可短路", fakeadapter.Faults{BypassIgnoresCoverage: true}, adaptertest.CheckUnknownTypeNoBypass},
		{"无档案也短路", fakeadapter.Faults{BypassIgnoresSafeValues: true}, adaptertest.CheckNoProfileNoBypass},
		{"透传原因丢失", fakeadapter.Faults{DropPassthroughReason: true}, adaptertest.CheckPassthroughPreserved},
		{"透传请求仍被注入", fakeadapter.Faults{InjectsPassthrough: true}, adaptertest.CheckPassthroughNoInject},
		{"注入题前置", fakeadapter.Faults{InjectPrepend: true}, adaptertest.CheckInjectionAppended},
		{"泄漏注入题", fakeadapter.Faults{LeakInjected: true}, adaptertest.CheckInjectionStripped},
		{"调用方答案乱序", fakeadapter.Faults{ShuffleAnswers: true}, adaptertest.CheckCallerOrder},
		{"错误体不稳定", fakeadapter.Faults{UnstableErrors: true}, adaptertest.CheckErrorShape},
		{"错误体不是 JSON", fakeadapter.Faults{NonJSONErrors: true}, adaptertest.CheckErrorShape},
		{"允许覆盖注入题", fakeadapter.Faults{OverrideInjected: true}, adaptertest.CheckOverrides},
		{"忽略覆盖", fakeadapter.Faults{IgnoreOverrides: true}, adaptertest.CheckOverrides},
		{"安全响应缺答案", fakeadapter.Faults{SafeResponseDropsAnswer: true}, adaptertest.CheckSafeResponse},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			failures := adaptertest.Check(fakeadapter.New(tc.faults), fakeadapter.Cases())
			got := failedChecks(failures)
			assert.True(t, got[tc.want], "期望检查项 %s 失败，实际失败：%v", tc.want, failures)
		})
	}
}

// BypassableRequest 是必填项：缺失时套件必须报告，而不是悄悄跳过安全响应检查。
func TestCheck_MissingBypassableRequestFails(t *testing.T) {
	c := fakeadapter.Cases()
	c.BypassableRequest = nil
	failures := adaptertest.Check(fakeadapter.New(fakeadapter.Faults{}), c)
	assert.True(t, failedChecks(failures)[adaptertest.CheckSafeResponse], "失败：%v", failures)
}
