package store

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
)

// 占位数据，不含任何真实凭证。
const validConfigJSON = `{
  "schema_version": 1,
  "rules": [
    {"id": "allow-1", "kind": "allow", "pattern": "安全词", "enabled": true},
    {"id": "kw-1", "kind": "keyword", "pattern": "攻击", "enabled": true, "category_code": "fraud_risk", "priority": 5}
  ],
  "categories": [
    {
      "code": "fraud_risk",
      "name": "欺诈风险",
      "criteria": "判断内容是否涉及欺诈",
      "enabled": true,
      "priority": 10,
      "degrade": "close",
      "kind": "binary",
      "question": {},
      "backfill": {
        "trigger": {"min_probability": 0.8},
        "target": {"id": "caller_q1"},
        "high_risk": {"probability": 1},
        "safe": {"probability": 0}
      }
    }
  ],
  "profiles": [
    {"protocol": "systemone", "question_id": "caller_q1", "source_type": "noul", "kind": "binary", "safe": {"probability": 0.02}}
  ]
}`

func f64(v float64) *float64 { return &v }

func TestParseConfigFile_合法文件解析为配置集(t *testing.T) {
	doc, problems := ParseConfigFile([]byte(validConfigJSON))
	require.Empty(t, problems)

	assert.True(t, doc.HasRules && doc.HasCategories && doc.HasProfiles)
	assert.Equal(t, []rules.Definition{
		{ID: "allow-1", Kind: rules.KindAllow, Pattern: "安全词", Enabled: true},
		{ID: "kw-1", Kind: rules.KindKeyword, Pattern: "攻击", Enabled: true, CategoryCode: "fraud_risk", Priority: 5},
	}, doc.Set.Rules)
	require.Len(t, doc.Set.Categories, 1)
	c := doc.Set.Categories[0]
	assert.Equal(t, "fraud_risk", c.Code)
	assert.Equal(t, domain.KindBinary, c.Kind)
	require.NotNil(t, c.Backfill)
	assert.Equal(t, f64(0.8), c.Backfill.Trigger.MinProbability)
	assert.Equal(t, []risk.Profile{{
		Protocol: domain.ProtocolSystemOne, QuestionID: "caller_q1", SourceType: "noul", Kind: domain.KindBinary,
		Safe: risk.Value{Probability: f64(0.02)},
	}}, doc.Set.Profiles)
	assert.Nil(t, ValidateConfig(doc.Set), "示例文件应能通过校验")
}

func TestParseConfigFile_拒绝UTF8_BOM(t *testing.T) {
	// ADR-0008 A.1：多余内容均拒绝；UTF-8 BOM 是多余字节，应报错而非静默剥除。
	_, problems := ParseConfigFile(append([]byte("\xef\xbb\xbf"), validConfigJSON...))
	require.Len(t, problems, 1)
	assert.Contains(t, problems[0], "BOM")
}

func TestParseConfigFile_节缺失与空数组可区分(t *testing.T) {
	doc, problems := ParseConfigFile([]byte(`{"rules": [], "profiles": null}`))
	require.Empty(t, problems)
	assert.True(t, doc.HasRules, "显式的空数组表示该节存在且为空（配合 --prune 清空该节）")
	assert.False(t, doc.HasCategories, "缺失的节不受导入影响")
	assert.False(t, doc.HasProfiles, "null 视同缺失")
}

func TestParseConfigFile_未知字段一律拒绝并一次列出全部(t *testing.T) {
	const raw = `{
  "oidc": {"issuer": "https://idp.example", "client_secret": "PLACEHOLDER"},
  "rules": [
    {"id": "kw-1", "kind": "keyword", "pattern": "x", "enabled": true, "api_key": "PLACEHOLDER"}
  ],
  "categories": [
    {"code": "fraud_risk", "name": "n", "criteria": "c", "enabled": true, "degrade": "open", "kind": "binary",
     "raw_text": "PLACEHOLDER",
     "backfill": {"trigger": {"min_probability": 0.5}, "target": {"id": "q"}, "high_risk": {"probability": 1}, "safe": {"probability": 0}, "note": "x"}}
  ],
  "profiles": [
    {"protocol": "systemone", "question_id": "q", "kind": "binary", "safe": {"probability": 0}, "authorization": "PLACEHOLDER"}
  ]
}`
	_, problems := ParseConfigFile([]byte(raw))
	text := strings.Join(problems, "\n")
	for _, want := range []string{"oidc", "rules[1].api_key", "categories[1].raw_text", "categories[1].backfill.note", "profiles[1].authorization"} {
		assert.Contains(t, text, want)
	}
	assert.GreaterOrEqual(t, len(problems), 5, "应一次列出全部问题")
	assert.NotContains(t, text, "PLACEHOLDER", "问题说明不得回显字段取值")
	// 疑似密钥/原文的字段给出明确提示。
	assert.Contains(t, text, "不得包含密钥")
}

func TestParseConfigFile_键名大小写必须与规范一致(t *testing.T) {
	// encoding/json 默认不区分大小写，这里必须严格：大小写不同的键视为未知字段。
	_, problems := ParseConfigFile([]byte(`{"Rules": []}`))
	require.NotEmpty(t, problems)
	assert.Contains(t, strings.Join(problems, "\n"), "Rules")
}

func TestParseConfigFile_重复键被拒绝(t *testing.T) {
	_, problems := ParseConfigFile([]byte(`{"rules": [], "rules": [{"id": "x"}]}`))
	require.NotEmpty(t, problems)
	assert.Contains(t, strings.Join(problems, "\n"), "重复")

	_, problems = ParseConfigFile([]byte(`{"rules": [{"id": "a", "id": "b", "kind": "keyword", "pattern": "p", "enabled": true}]}`))
	require.NotEmpty(t, problems)
	assert.Contains(t, strings.Join(problems, "\n"), "rules[1].id")
}

func TestParseConfigFile_规则与分类必须显式给出enabled(t *testing.T) {
	_, problems := ParseConfigFile([]byte(`{
  "rules": [{"id": "kw-1", "kind": "keyword", "pattern": "x"}],
  "categories": [{"code": "fraud_risk", "name": "n", "criteria": "c", "degrade": "open", "kind": "binary"}]
}`))
	text := strings.Join(problems, "\n")
	assert.Contains(t, text, "rules[1].enabled")
	assert.Contains(t, text, "categories[1].enabled")
}

func TestParseConfigFile_语法与类型错误(t *testing.T) {
	cases := map[string]string{
		"空文件":      ``,
		"只有空白":     "  \n",
		"语法错误":     `{"rules": [`,
		"尾随内容":     `{} {}`,
		"顶层不是对象":   `[]`,
		"类型错误":     `{"rules": [{"id": 5, "kind": "keyword", "pattern": "x", "enabled": true}]}`,
		"节不是数组":    `{"rules": {}}`,
		"版本不受支持":   `{"schema_version": 2}`,
		"版本不是整数":   `{"schema_version": "1"}`,
		"优先级不是整数":  `{"rules": [{"id": "a", "kind": "keyword", "pattern": "x", "enabled": true, "priority": 1.5}]}`,
		"覆盖映射的值错误": `{"categories": [{"code": "a", "name": "n", "criteria": "c", "enabled": true, "degrade": "open", "kind": "binary", "overrides": {"decisions": 7}}]}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			_, problems := ParseConfigFile([]byte(raw))
			assert.NotEmpty(t, problems)
		})
	}
}

func TestParseConfigFile_覆盖映射中的未知字段也被拒绝(t *testing.T) {
	_, problems := ParseConfigFile([]byte(`{"categories": [{"code": "a", "name": "n", "criteria": "c", "enabled": true,
	  "degrade": "open", "kind": "binary", "overrides": {"decisions": {"instructions": "x", "token": "t"}}}]}`))
	assert.Contains(t, strings.Join(problems, "\n"), "categories[1].overrides.decisions.token")
}

func TestMarshalConfigFile_导出可被原样解析且键顺序稳定(t *testing.T) {
	doc, problems := ParseConfigFile([]byte(validConfigJSON))
	require.Empty(t, problems)

	out, err := MarshalConfigFile(doc.Set)
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(string(out), "}\n"))
	assert.NotContains(t, string(out), "\r")

	back, problems := ParseConfigFile(out)
	require.Empty(t, problems)
	assert.Equal(t, doc.Set, back.Set)
	assert.True(t, back.HasRules && back.HasCategories && back.HasProfiles)

	// 再次导出逐字节一致。
	out2, err := MarshalConfigFile(back.Set)
	require.NoError(t, err)
	assert.Equal(t, string(out), string(out2))

	// 空配置导出为三个空数组，仍可被解析。
	empty, err := MarshalConfigFile(ConfigSet{})
	require.NoError(t, err)
	d, problems := ParseConfigFile(empty)
	require.Empty(t, problems)
	assert.True(t, d.HasRules)
	assert.Contains(t, string(empty), `"rules": []`)
}

func TestMarshalConfigFile_禁用的规则与分类导出enabled为false(t *testing.T) {
	out, err := MarshalConfigFile(ConfigSet{
		Rules: []rules.Definition{{ID: "kw-off", Kind: rules.KindKeyword, Pattern: "x", Enabled: false}},
	})
	require.NoError(t, err)
	assert.Contains(t, string(out), `"enabled": false`)
	_, problems := ParseConfigFile(out)
	assert.Empty(t, problems)
}

// README 引用的示例文件必须始终能被解析并通过校验，否则文档会过时。
func TestParseConfigFile_README引用的示例文件合法(t *testing.T) {
	data, err := os.ReadFile("../../docs/examples/config.import.example.json")
	require.NoError(t, err)
	doc, problems := ParseConfigFile(data)
	require.Empty(t, problems)
	assert.Nil(t, ValidateConfig(doc.Set))
	assert.Len(t, doc.Set.Categories, 3)
	assert.True(t, doc.HasRules && doc.HasCategories && doc.HasProfiles)
	for _, c := range doc.Set.Categories {
		assert.True(t, c.Inject, "旧格式含 backfill 的分类省略 inject 时应兼容推导为 true")
	}
}

func TestParseConfigFile_注入模式与Inject兼容(t *testing.T) {
	t.Run("支持顶层 injection_mode=replace", func(t *testing.T) {
		doc, problems := ParseConfigFile([]byte(`{"schema_version":1,"injection_mode":"replace","categories":[{"code":"obs","name":"观测","criteria":"判断","enabled":true,"inject":true,"degrade":"open","kind":"binary","question":{},"backfill":null}]}`))
		require.Empty(t, problems)
		assert.True(t, doc.HasInjectionMode)
		assert.Equal(t, domain.InjectionModeReplace, doc.Set.InjectionMode)
		require.Len(t, doc.Set.Categories, 1)
		assert.True(t, doc.Set.Categories[0].Inject)
		assert.Nil(t, doc.Set.Categories[0].Backfill)
	})
	t.Run("支持 full_replace 与档案 synthesize，导出显式输出 synthesize", func(t *testing.T) {
		doc, problems := ParseConfigFile([]byte(`{"schema_version":1,"injection_mode":"full_replace","profiles":[` +
			`{"protocol":"systemone","question_id":"q1","kind":"binary","safe":{"probability":0},"synthesize":true},` +
			`{"protocol":"systemone","question_id":"q2","kind":"binary","safe":{"probability":0}}]}`))
		require.Empty(t, problems)
		assert.Equal(t, domain.InjectionModeFullReplace, doc.Set.InjectionMode)
		require.Len(t, doc.Set.Profiles, 2)
		assert.True(t, doc.Set.Profiles[0].Synthesize)
		assert.False(t, doc.Set.Profiles[1].Synthesize, "旧格式省略 synthesize 时为 false")
		assert.Nil(t, ValidateConfig(doc.Set))

		out, err := MarshalConfigFile(doc.Set)
		require.NoError(t, err)
		assert.Contains(t, string(out), `"synthesize": false`)
		back, problems := ParseConfigFile(out)
		require.Empty(t, problems)
		assert.Equal(t, doc.Set.Profiles, back.Set.Profiles, "导出再导入恒等")
	})
	t.Run("非法 injection_mode 被拒绝", func(t *testing.T) {
		_, problems := ParseConfigFile([]byte(`{"injection_mode":"invalid"}`))
		require.NotEmpty(t, problems)
	})
	t.Run("省略 inject 且无 backfill 时推导为 false", func(t *testing.T) {
		doc, problems := ParseConfigFile([]byte(`{"categories":[{"code":"tag_only","name":"标签","criteria":"","enabled":true,"degrade":"open","kind":"binary","question":{},"backfill":null}]}`))
		require.Empty(t, problems)
		require.Len(t, doc.Set.Categories, 1)
		assert.False(t, doc.Set.Categories[0].Inject)
		assert.Nil(t, ValidateConfig(doc.Set))
	})
	t.Run("支持顶层 blind_sample_rate 且拒绝越界值", func(t *testing.T) {
		doc, problems := ParseConfigFile([]byte(`{"blind_sample_rate": 0.15}`))
		require.Empty(t, problems)
		assert.True(t, doc.HasBlindSampleRate)
		require.NotNil(t, doc.Set.BlindSampleRate)
		assert.InDelta(t, 0.15, *doc.Set.BlindSampleRate, 1e-9)

		out, err := MarshalConfigFile(doc.Set)
		require.NoError(t, err)
		assert.Contains(t, string(out), `"blind_sample_rate": 0.15`)

		_, problems = ParseConfigFile([]byte(`{"blind_sample_rate": 1.2}`))
		require.NotEmpty(t, problems)
		_, problems = ParseConfigFile([]byte(`{"blind_sample_rate": -0.1}`))
		require.NotEmpty(t, problems)
	})
	t.Run("支持跨类型回填 target.kind 导入导出往返并校验非法值", func(t *testing.T) {
		raw := []byte(`{
			"schema_version": 1,
			"categories": [{
				"code": "content_risk",
				"name": "内容风险细分类",
				"criteria": "判断具体风险类型",
				"enabled": true,
				"inject": true,
				"priority": 10,
				"degrade": "close",
				"kind": "categorical",
				"question": {"options": [{"value": "normal"}, {"value": "scam"}]},
				"backfill": {
					"trigger": {"values": ["scam"]},
					"target": {"id": "is_risky", "kind": "binary"},
					"high_risk": {"probability": 1},
					"safe": {"probability": 0}
				}
			}]
		}`)
		doc, problems := ParseConfigFile(raw)
		require.Empty(t, problems)
		require.Nil(t, ValidateConfig(doc.Set))
		require.Len(t, doc.Set.Categories, 1)
		assert.Equal(t, domain.KindBinary, doc.Set.Categories[0].Backfill.Target.Kind)

		out, err := MarshalConfigFile(doc.Set)
		require.NoError(t, err)
		assert.Contains(t, string(out), `"kind": "binary"`)
		back, problems := ParseConfigFile(out)
		require.Empty(t, problems)
		assert.Equal(t, doc.Set.Categories, back.Set.Categories)
		out2, err := MarshalConfigFile(back.Set)
		require.NoError(t, err)
		assert.Equal(t, string(out), string(out2))

		// 非法 target.kind 被 ValidateConfig 拒绝
		bad := []byte(`{
			"categories": [{
				"code": "bad_target",
				"name": "坏目标",
				"criteria": "判断",
				"enabled": true,
				"inject": true,
				"degrade": "open",
				"kind": "binary",
				"question": {},
				"backfill": {
					"trigger": {"min_probability": 0.8},
					"target": {"id": "q1", "kind": "unknown"},
					"high_risk": {"probability": 1},
					"safe": {"probability": 0}
				}
			}]
		}`)
		badDoc, problems := ParseConfigFile(bad)
		require.Empty(t, problems)
		assert.NotNil(t, ValidateConfig(badDoc.Set))
	})
}
