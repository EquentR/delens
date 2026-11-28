package risk_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
)

func golden(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return bytes.TrimSpace(b)
}

func resultCases() map[string]domain.StandardResult {
	c85, c70, c60 := 0.85, 0.7, 0.6
	i0, i1 := 0, 1
	return map[string]domain.StandardResult{
		"result_binary_noul.json": {
			SourceQuestionType: "noul", Kind: domain.KindBinary,
			Binary:   &domain.BinaryResult{Probability: 0.9, SourceType: "noul"},
			Metadata: domain.ResultMetadata{SourceProtocol: domain.ProtocolSystemOne, SourceQuestionID: "q1"},
		},
		"result_binary_predicate.json": {
			SourceQuestionType: "predicate", Kind: domain.KindBinary,
			Binary:   &domain.BinaryResult{Probability: 0.12, Confidence: &c85, SourceType: "predicate"},
			Metadata: domain.ResultMetadata{SourceProtocol: domain.ProtocolDecisions, SourceQuestionID: "n1"},
		},
		"result_categorical_bool.json": {
			SourceQuestionType: "choice", Kind: domain.KindCategorical,
			Categorical: &domain.CategoricalResult{
				SelectedValue: true,
				Probabilities: map[string]float64{"true": 0.75, "false": 0.25},
				SourceChoices: []domain.SourceChoice{{Value: true, OriginalIndex: &i0}, {Value: false, OriginalIndex: &i1}},
			},
			Metadata: domain.ResultMetadata{SourceProtocol: domain.ProtocolDecisions, SourceQuestionID: "c1"},
		},
		"result_categorical_string.json": {
			SourceQuestionType: "choice", Kind: domain.KindCategorical,
			Categorical: &domain.CategoricalResult{
				SelectedValue: "b",
				Probabilities: map[string]float64{"a": 0.1, "b": 0.9},
				Confidence:    &c70,
				SourceChoices: []domain.SourceChoice{{Value: "a"}, {Value: "b"}},
			},
			Metadata: domain.ResultMetadata{SourceProtocol: domain.ProtocolSystemOne, SourceQuestionID: "c2"},
		},
		"result_ordinal_expected_value.json": {
			SourceQuestionType: "score", Kind: domain.KindOrdinal,
			Ordinal: &domain.OrdinalResult{
				SelectedScore:        1.6,
				Probabilities:        map[string]float64{"0": 0.1, "1": 0.2, "2": 0.7},
				LevelLabels:          map[string]string{"0": "无", "1": "轻", "2": "重"},
				LevelCount:           3,
				SourceScoreSemantics: domain.ScoreExpectedValue,
			},
			Metadata: domain.ResultMetadata{SourceProtocol: domain.ProtocolSystemOne, SourceQuestionID: "s1"},
		},
		// Decisions 的 score 同样是加权期望（官方指南示例 1.1），不是选中等级；与 System One 的
		// 区别只剩 confidence 与题号形状，语义标记一致。
		"result_ordinal_decisions.json": {
			SourceQuestionType: "score", Kind: domain.KindOrdinal,
			Ordinal: &domain.OrdinalResult{
				SelectedScore:        1.6,
				Probabilities:        map[string]float64{"0": 0.1, "1": 0.2, "2": 0.7},
				Confidence:           &c60,
				LevelCount:           3,
				SourceScoreSemantics: domain.ScoreExpectedValue,
			},
			Metadata: domain.ResultMetadata{SourceProtocol: domain.ProtocolDecisions, SourceQuestionID: "s2"},
		},
		"result_refusal.json": {
			SourceQuestionType: "score",
			Refusal:            &domain.Refusal{Reason: "内容不适合评分"},
			Metadata:           domain.ResultMetadata{SourceProtocol: domain.ProtocolDecisions, SourceQuestionID: "s9"},
		},
	}
}

func TestMarshalResult_黄金测试(t *testing.T) {
	for name, r := range resultCases() {
		t.Run(name, func(t *testing.T) {
			got, err := risk.MarshalResult(r)
			require.NoError(t, err)
			assert.Equal(t, string(golden(t, name)), string(got))
		})
	}
}

func TestMarshalResult_重复序列化字节一致(t *testing.T) {
	for name, r := range resultCases() {
		t.Run(name, func(t *testing.T) {
			first, err := risk.MarshalResult(r)
			require.NoError(t, err)
			for i := 0; i < 30; i++ {
				again, err := risk.MarshalResult(r)
				require.NoError(t, err)
				require.Equal(t, string(first), string(again), "map 键顺序必须稳定")
			}
		})
	}
}

func TestUnmarshalResult_黄金文件往返(t *testing.T) {
	for name, want := range resultCases() {
		t.Run(name, func(t *testing.T) {
			got, err := risk.UnmarshalResult(golden(t, name))
			require.NoError(t, err)
			assert.Equal(t, want, got)

			again, err := risk.MarshalResult(got)
			require.NoError(t, err)
			assert.Equal(t, string(golden(t, name)), string(again))
		})
	}
}

func TestMarshalResult_拒绝不一致的结果(t *testing.T) {
	bin := &domain.BinaryResult{Probability: 0.5, SourceType: "noul"}
	tests := []struct {
		name string
		r    domain.StandardResult
	}{
		{"没有任何载荷", domain.StandardResult{Kind: domain.KindBinary}},
		{"类型与载荷不符", domain.StandardResult{Kind: domain.KindOrdinal, Binary: bin}},
		{"同时有两个载荷", domain.StandardResult{Kind: domain.KindBinary, Binary: bin, Refusal: &domain.Refusal{}}},
		{"选中值类型不受支持", domain.StandardResult{Kind: domain.KindCategorical, Categorical: &domain.CategoricalResult{SelectedValue: 3}}},
		{"选项值类型不受支持", domain.StandardResult{Kind: domain.KindCategorical, Categorical: &domain.CategoricalResult{
			SelectedValue: "a", SourceChoices: []domain.SourceChoice{{Value: 1.5}}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := risk.MarshalResult(tt.r)
			require.Error(t, err)
			assert.ErrorIs(t, err, risk.ErrInvalidResult)
		})
	}
}

func TestUnmarshalResult_拒绝非法输入(t *testing.T) {
	tests := []struct {
		name string
		in   string
	}{
		{"不是 JSON", `not json`},
		{"未知字段", `{"sourceQuestionType":"noul","standardQuestionType":"binary","binary":{"probability":0.5,"confidence":null,"sourceType":"noul"},"extra":1}`},
		{"标准类型未知", `{"sourceQuestionType":"noul","standardQuestionType":"weird","binary":{"probability":0.5,"confidence":null,"sourceType":"noul"}}`},
		{"类型与载荷不符", `{"sourceQuestionType":"noul","standardQuestionType":"ordinal","binary":{"probability":0.5,"confidence":null,"sourceType":"noul"}}`},
		{"没有载荷", `{"sourceQuestionType":"noul","standardQuestionType":"binary"}`},
		{"选中值是数字", `{"sourceQuestionType":"choice","standardQuestionType":"categorical","categorical":{"selectedValue":3,"probabilities":{}}}`},
		{"尾随数据", `{"sourceQuestionType":"score","refusal":{}} {}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := risk.UnmarshalResult([]byte(tt.in))
			require.Error(t, err)
			assert.ErrorIs(t, err, risk.ErrInvalidResult)
		})
	}
}

func TestMarshalResult_输出是合法JSON且不转义HTML字符(t *testing.T) {
	r := domain.StandardResult{SourceQuestionType: "score", Refusal: &domain.Refusal{Reason: "a<b & c>d"}}
	got, err := risk.MarshalResult(r)
	require.NoError(t, err)
	assert.True(t, json.Valid(got))
	assert.Contains(t, string(got), `"a<b & c>d"`)
}
