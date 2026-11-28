package router_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/adapter"
	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
	"github.com/EquentR/delens/internal/router"
)

// 属性测试（验收门槛 G1）：对随机的问题类型/覆盖组合，MISS_BYPASS 一旦出现，
// 就必须满足“全部类型已覆盖、满足最小等级、安全值已声明、无截断、未命中、未采样、未透传”。
// 随机源使用固定种子，失败可复现。

const propertySeed = 20261128

// TestProperty_Decide_短路蕴含全部前提 在 Decide 层随机组合输入。
func TestProperty_Decide_短路蕴含全部前提(t *testing.T) {
	rng := rand.New(rand.NewPCG(propertySeed, 1))
	levels := []fixture.Level{fixture.LevelDocDerived, fixture.LevelCaptured, "", "bogus"}
	reasons := []domain.RouteReason{"", domain.ReasonUnknownQuestionType, domain.ReasonSafeValueUndeclared, domain.ReasonUnsupportedFeature, "WHATEVER"}
	bypasses := 0
	for i := 0; i < 20000; i++ {
		hit, pass, trunc, sampled := rng.IntN(2) == 0, rng.IntN(2) == 0, rng.IntN(2) == 0, rng.IntN(2) == 0
		bp := adapter.Bypass{OK: rng.IntN(3) != 0, Reason: reasons[rng.IntN(len(reasons))], QuestionIndex: -1}
		level := levels[rng.IntN(len(levels))]
		nilBypass, nilSampler := rng.IntN(10) == 0, rng.IntN(10) == 0

		in, s, b := baseInputs()
		s.hit, b.res, in.MinLevel = sampled, bp, level
		in.ExtractTruncated, in.Passthrough = trunc, pass
		in.PassthroughReason = reasons[rng.IntN(len(reasons))]
		if hit {
			in.Match = hitMatch()
		}
		if nilBypass {
			in.Bypass = nil
		}
		if nilSampler {
			in.Sampler = nil
		}

		d := router.Decide(in)
		if d.State != domain.RouteMissBypass {
			continue
		}
		bypasses++
		msg := fmt.Sprintf("反例：迭代 %d：hit=%v pass=%v trunc=%v sampled=%v bypass=%+v level=%q nilBypass=%v", i, hit, pass, trunc, sampled, bp, level, nilBypass)
		require.True(t, bp.OK, msg)
		require.False(t, nilBypass, msg)
		require.True(t, level.Valid(), msg)
		require.False(t, trunc, msg)
		require.False(t, hit, msg)
		require.False(t, pass, msg)
		require.False(t, sampled && !nilSampler, msg)
		require.False(t, d.CallUpstream, msg)
	}
	assert.Greater(t, bypasses, 100, "生成器应覆盖足够多的短路样本，否则属性测试没有意义")
}

type genQuestion struct {
	id, typ string
}

// 内嵌 fixture 与快照档案声明的事实（独立于被测代码）：
// 合成协议对 binary/categorical/ordinal 有 doc-derived 的已验证 fixture；
// 快照对 (q1,binary)、(q2,categorical)、(q3,ordinal) 声明了安全值。
var (
	fixtureTypes     = map[string]bool{"binary": true, "categorical": true, "ordinal": true}
	declaredProfiles = map[genQuestion]bool{{"q1", "binary"}: true, {"q2", "categorical"}: true, {"q3", "ordinal"}: true}
)

func questionJSON(q genQuestion) string {
	switch q.typ {
	case "categorical":
		return fmt.Sprintf(`{"id":%q,"type":"categorical","options":["a","b"]}`, q.id)
	case "ordinal":
		return fmt.Sprintf(`{"id":%q,"type":"ordinal","levels":3}`, q.id)
	}
	return fmt.Sprintf(`{"id":%q,"type":%q}`, q.id, q.typ)
}

// TestProperty_Handle_短路蕴含全部前提且条件充分 用真实合成协议插件与真实快照端到端随机组合。
func TestProperty_Handle_短路蕴含全部前提且条件充分(t *testing.T) {
	rng := rand.New(rand.NewPCG(propertySeed, 2))
	ids := []string{"q1", "q2", "q3", "q9"}
	types := []string{"binary", "categorical", "ordinal", "exotic"}
	bigText := strings.Repeat("a", 70000)

	bypasses, forwards := 0, 0
	for i := 0; i < 600; i++ {
		n := 1 + rng.IntN(4)
		qs := make([]genQuestion, n)
		parts := make([]string, n)
		for j := range qs {
			qs[j] = genQuestion{id: ids[rng.IntN(len(ids))], typ: types[rng.IntN(len(types))]}
			if rng.IntN(3) == 0 { // 偏向“已声明”的组合，使短路样本足够多
				qs[j] = genQuestion{id: []string{"q1", "q2", "q3"}[rng.IntN(3)]}
				qs[j].typ = map[string]string{"q1": "binary", "q2": "categorical", "q3": "ordinal"}[qs[j].id]
			}
			parts[j] = questionJSON(qs[j])
		}
		hit, trunc, sampled, stream := rng.IntN(5) == 0, rng.IntN(8) == 0, rng.IntN(6) == 0, rng.IntN(10) == 0
		level := []fixture.Level{fixture.LevelDocDerived, fixture.LevelDocDerived, fixture.LevelCaptured}[rng.IntN(3)]

		text := "普通内容"
		if hit {
			text = "badword"
		}
		if trunc {
			text += " " + bigText
		}
		raw, err := json.Marshal(map[string]any{
			"model": "m", "state": map[string]any{"text": text}, "stream": stream,
			"questions": json.RawMessage("[" + strings.Join(parts, ",") + "]"),
		})
		require.NoError(t, err)

		h := newHarness(t, func(h *harness) { h.cfg.MinLevel = level; h.samp.hit = sampled })
		out := h.handle(raw)

		// 独立于实现的期望：只由生成参数与已知 fixture/档案事实推出。
		allCovered, allDeclared := true, true
		for _, q := range qs {
			allCovered = allCovered && fixtureTypes[q.typ]
			allDeclared = allDeclared && declaredProfiles[q]
		}
		levelOK := level == fixture.LevelDocDerived // 合成协议的 fixture 全是 doc-derived
		mayBypass := allCovered && allDeclared && levelOK && !trunc && !hit && !sampled && !stream

		msg := fmt.Sprintf("迭代 %d：%v hit=%v trunc=%v sampled=%v stream=%v level=%s", i, parts, hit, trunc, sampled, stream, level)
		if out.State == domain.RouteMissBypass {
			bypasses++
			require.True(t, mayBypass, "反例（短路不蕴含全部前提）："+msg)
			require.Equal(t, 0, h.up.callCount(), msg)
		} else {
			// 充分性：满足全部前提时应当短路；否则就是漏掉了本可节省的调用（保守，但属于回归）。
			require.False(t, mayBypass, "满足全部前提却没有短路："+msg)
			forwards++
		}
		// 不论结果如何，状态必须是五态之一且 MISS_FORWARD 带原因码。
		if out.State == domain.RouteMissForward {
			require.NotEmpty(t, out.Reason, msg)
		}
	}
	assert.Greater(t, bypasses, 20, "生成器应覆盖足够多的短路样本")
	assert.Greater(t, forwards, 100, "生成器应覆盖足够多的非短路样本")
}
