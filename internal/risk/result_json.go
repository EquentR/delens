package risk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/EquentR/delens/internal/domain"
)

// ErrInvalidResult 表示 StandardResult 自相矛盾或其 JSON 无法还原：
// 载荷与类型不符、同时有多个载荷、选项值类型不受支持等。
var ErrInvalidResult = errors.New("标准层结果不合法")

// MarshalResult 把 StandardResult 序列化为稳定的 JSON：字段顺序固定、map 键升序、
// 不转义 HTML 字符、同一输入字节一致。形状沿用研究文档 §4.2（驼峰字段名）：
//
//	{"sourceQuestionType":…,"standardQuestionType":…,"binary"|"categorical"|"ordinal"|"refusal":{…},"metadata":{…}}
//
// confidence 缺失输出为 null；Kind 为空（refusal）时省略 standardQuestionType。
// domain.StandardResult 自身不带 JSON 标签，此形状的唯一定义在本包。
func MarshalResult(r domain.StandardResult) ([]byte, error) {
	w, err := toWire(r)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(w); err != nil {
		return nil, fmt.Errorf("%w：%v", ErrInvalidResult, err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// UnmarshalResult 是 MarshalResult 的逆操作。拒绝未知字段、尾随数据与自相矛盾的结果。
func UnmarshalResult(data []byte) (domain.StandardResult, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var w resultWire
	if err := dec.Decode(&w); err != nil {
		return domain.StandardResult{}, fmt.Errorf("%w：%v", ErrInvalidResult, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return domain.StandardResult{}, fmt.Errorf("%w：JSON 之后存在多余数据", ErrInvalidResult)
	}
	return fromWire(w)
}

type resultWire struct {
	SourceQuestionType string              `json:"sourceQuestionType"`
	StandardType       domain.QuestionKind `json:"standardQuestionType,omitempty"`
	Binary             *binaryWire         `json:"binary,omitempty"`
	Categorical        *categoricalWire    `json:"categorical,omitempty"`
	Ordinal            *ordinalWire        `json:"ordinal,omitempty"`
	Refusal            *refusalWire        `json:"refusal,omitempty"`
	Metadata           metadataWire        `json:"metadata"`
}

type binaryWire struct {
	Probability float64  `json:"probability"`
	Confidence  *float64 `json:"confidence"`
	SourceType  string   `json:"sourceType"`
}

type categoricalWire struct {
	SelectedValue any                `json:"selectedValue"`
	Probabilities map[string]float64 `json:"probabilities"`
	Confidence    *float64           `json:"confidence"`
	SourceChoices []sourceChoiceWire `json:"sourceChoices,omitempty"`
}

type sourceChoiceWire struct {
	Value         any  `json:"value"`
	OriginalIndex *int `json:"originalIndex,omitempty"`
}

type ordinalWire struct {
	SelectedScore        float64               `json:"selectedScore"`
	Probabilities        map[string]float64    `json:"probabilities"`
	LevelLabels          map[string]string     `json:"levelLabels,omitempty"`
	Confidence           *float64              `json:"confidence"`
	LevelCount           int                   `json:"levelCount"`
	SourceScoreSemantics domain.ScoreSemantics `json:"sourceScoreSemantics"`
}

type refusalWire struct {
	Reason string `json:"reason,omitempty"`
}

type metadataWire struct {
	SourceProtocol   domain.Protocol `json:"sourceProtocol"`
	SourceQuestionID string          `json:"sourceQuestionId"`
}

func invalidResult(format string, args ...any) error {
	return fmt.Errorf("%w：%s", ErrInvalidResult, fmt.Sprintf(format, args...))
}

// checkShape 校验恰有一个载荷且与 kind 相符（refusal 的 kind 可为任意值）。
func checkShape(kind domain.QuestionKind, bin, cat, ord, ref bool) error {
	n := 0
	for _, b := range []bool{bin, cat, ord, ref} {
		if b {
			n++
		}
	}
	if n != 1 {
		return invalidResult("必须恰有一个 binary/categorical/ordinal/refusal 载荷，实际 %d 个", n)
	}
	switch {
	case bin && kind != domain.KindBinary:
		return invalidResult("载荷为 binary，类型却是 %q", kind)
	case cat && kind != domain.KindCategorical:
		return invalidResult("载荷为 categorical，类型却是 %q", kind)
	case ord && kind != domain.KindOrdinal:
		return invalidResult("载荷为 ordinal，类型却是 %q", kind)
	}
	return nil
}

func checkScalar(v any, what string) error {
	switch v.(type) {
	case string, bool:
		return nil
	}
	return invalidResult("%s类型 %T 不受支持，只能是字符串或布尔", what, v)
}

func toWire(r domain.StandardResult) (resultWire, error) {
	if err := checkShape(r.Kind, r.Binary != nil, r.Categorical != nil, r.Ordinal != nil, r.Refusal != nil); err != nil {
		return resultWire{}, err
	}
	w := resultWire{
		SourceQuestionType: r.SourceQuestionType,
		StandardType:       r.Kind,
		Metadata:           metadataWire{SourceProtocol: r.Metadata.SourceProtocol, SourceQuestionID: r.Metadata.SourceQuestionID},
	}
	switch {
	case r.Binary != nil:
		b := r.Binary
		w.Binary = &binaryWire{Probability: b.Probability, Confidence: b.Confidence, SourceType: b.SourceType}
	case r.Categorical != nil:
		c := r.Categorical
		if err := checkScalar(c.SelectedValue, "选中值"); err != nil {
			return resultWire{}, err
		}
		cw := &categoricalWire{SelectedValue: c.SelectedValue, Probabilities: nonNil(c.Probabilities), Confidence: c.Confidence}
		for _, sc := range c.SourceChoices {
			if err := checkScalar(sc.Value, "源选项值"); err != nil {
				return resultWire{}, err
			}
			cw.SourceChoices = append(cw.SourceChoices, sourceChoiceWire{Value: sc.Value, OriginalIndex: sc.OriginalIndex})
		}
		w.Categorical = cw
	case r.Ordinal != nil:
		o := r.Ordinal
		w.Ordinal = &ordinalWire{
			SelectedScore: o.SelectedScore, Probabilities: nonNil(o.Probabilities), LevelLabels: o.LevelLabels,
			Confidence: o.Confidence, LevelCount: o.LevelCount, SourceScoreSemantics: o.SourceScoreSemantics,
		}
	case r.Refusal != nil:
		w.Refusal = &refusalWire{Reason: r.Refusal.Reason}
	}
	return w, nil
}

func fromWire(w resultWire) (domain.StandardResult, error) {
	if w.StandardType != "" && !validKind(w.StandardType) {
		return domain.StandardResult{}, invalidResult("标准问题类型 %q 未知", w.StandardType)
	}
	if err := checkShape(w.StandardType, w.Binary != nil, w.Categorical != nil, w.Ordinal != nil, w.Refusal != nil); err != nil {
		return domain.StandardResult{}, err
	}
	r := domain.StandardResult{
		SourceQuestionType: w.SourceQuestionType,
		Kind:               w.StandardType,
		Metadata:           domain.ResultMetadata{SourceProtocol: w.Metadata.SourceProtocol, SourceQuestionID: w.Metadata.SourceQuestionID},
	}
	switch {
	case w.Binary != nil:
		b := w.Binary
		r.Binary = &domain.BinaryResult{Probability: b.Probability, Confidence: b.Confidence, SourceType: b.SourceType}
	case w.Categorical != nil:
		c := w.Categorical
		if err := checkScalar(c.SelectedValue, "选中值"); err != nil {
			return domain.StandardResult{}, err
		}
		cr := &domain.CategoricalResult{SelectedValue: c.SelectedValue, Probabilities: c.Probabilities, Confidence: c.Confidence}
		for _, sc := range c.SourceChoices {
			if err := checkScalar(sc.Value, "源选项值"); err != nil {
				return domain.StandardResult{}, err
			}
			cr.SourceChoices = append(cr.SourceChoices, domain.SourceChoice{Value: sc.Value, OriginalIndex: sc.OriginalIndex})
		}
		r.Categorical = cr
	case w.Ordinal != nil:
		o := w.Ordinal
		r.Ordinal = &domain.OrdinalResult{
			SelectedScore: o.SelectedScore, Probabilities: o.Probabilities, LevelLabels: o.LevelLabels,
			Confidence: o.Confidence, LevelCount: o.LevelCount, SourceScoreSemantics: o.SourceScoreSemantics,
		}
	case w.Refusal != nil:
		r.Refusal = &domain.Refusal{Reason: w.Refusal.Reason}
	}
	return r, nil
}

func nonNil(m map[string]float64) map[string]float64 {
	if m == nil {
		return map[string]float64{}
	}
	return m
}
