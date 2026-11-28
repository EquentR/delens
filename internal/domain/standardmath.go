package domain

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
)

// 本文件是通用风险标准层的纯函数：概率分布的校验、归一化、取最高等级与加权期望，
// 以及 categorical 选项键的序列化。它们只依赖标准库，供协议插件（插件不得 import risk，
// ADR-0004 A.1）与 risk 共同使用；risk 保留同名导出符号作为对本文件的薄转发
// （ADR-0005 附录 B）。

// ProbabilityTolerance 是概率之和与 1 的容差（OD-11）；超出视为答案格式异常。
const ProbabilityTolerance = 1e-3

// ErrMalformedDistribution 表示概率分布格式异常：为空、含非法值、等级键不完整或和超出容差。
// 协议插件应把它包装为 adapter.ErrMalformedAnswer，并按分类降级策略处理（ADR-0007 第 4 条）。
var ErrMalformedDistribution = errors.New("概率分布格式异常")

// OptionKey 把 categorical 选项值序列化为概率分布使用的字符串键。
// 值只能是非空 string 或 bool：bool 序列化为 "true"/"false"，因此布尔 true 与字符串 "true" 同键。
func OptionKey(v any) (string, error) {
	switch x := v.(type) {
	case string:
		if x == "" {
			return "", errors.New("选项值不能为空字符串")
		}
		return x, nil
	case bool:
		return strconv.FormatBool(x), nil
	default:
		return "", fmt.Errorf("选项值类型 %T 不受支持，只能是字符串或布尔", v)
	}
}

// Argmax 返回概率最高的等级下标；并列时取较高等级（OD-11）。空分布返回 -1。
// p[i] 是等级 i 的概率，等级从 0 开始、由低到高。
func Argmax(p []float64) int {
	best := -1
	for i, v := range p {
		if best < 0 || v >= p[best] {
			best = i
		}
	}
	return best
}

// ExpectedValue 返回分布的加权期望 Σ i·p[i]，等级下标从 0 开始。调用方应先 Normalize。
// 两个协议的 score 字段都是这个量（System One 与 Decisions 的官方示例分别为 1.7 与 1.1）。
func ExpectedValue(p []float64) float64 {
	var sum float64
	for i, v := range p {
		sum += float64(i) * v
	}
	return sum
}

// ExpectedScore 是出映射写入协议 score 字段的值：ExpectedValue 四舍五入到 12 位小数，
// 消除浮点累加噪声（1×0.1 + 2×0.8 直接相加得 1.7000000000000002，而官方示例写作 1.7）。
func ExpectedScore(p []float64) float64 {
	return math.Round(ExpectedValue(p)*scoreScale) / scoreScale
}

const scoreScale = 1e12

// Normalize 校验概率分布并返回归一化后的副本（和恰为 1）。
// 每项必须是 [0,1] 内的有限数；和与 1 的差超过 ProbabilityTolerance 视为格式异常。入参不被改动。
func Normalize(p []float64) ([]float64, error) {
	if len(p) == 0 {
		return nil, fmt.Errorf("%w：分布为空", ErrMalformedDistribution)
	}
	var sum float64
	for i, v := range p {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
			return nil, fmt.Errorf("%w：第 %d 项 %v 不在 [0,1] 内", ErrMalformedDistribution, i, v)
		}
		sum += v
	}
	if math.Abs(sum-1) > ProbabilityTolerance {
		return nil, fmt.Errorf("%w：概率之和 %v 与 1 的差超过容差 %v", ErrMalformedDistribution, sum, ProbabilityTolerance)
	}
	out := make([]float64, len(p))
	for i, v := range p {
		out[i] = v / sum
	}
	return out, nil
}

// NormalizeMap 是 Normalize 的映射版本，供 categorical 的概率分布（键为 OptionKey）使用。
func NormalizeMap(m map[string]float64) (map[string]float64, error) {
	if len(m) == 0 {
		return nil, fmt.Errorf("%w：分布为空", ErrMalformedDistribution)
	}
	keys := sortedKeys(m)
	vals := make([]float64, len(keys))
	for i, k := range keys {
		vals[i] = m[k]
	}
	norm, err := Normalize(vals)
	if err != nil {
		return nil, err
	}
	out := make(map[string]float64, len(m))
	for i, k := range keys {
		out[k] = norm[i]
	}
	return out, nil
}

// sortedKeys 返回映射的键（升序），使依赖遍历顺序的计算对同一输入结果确定。
func sortedKeys(m map[string]float64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// LevelProbabilities 把 ordinal 的概率映射（键为等级下标的规范十进制字符串 "0"、"1"……）
// 按等级顺序排成切片。键必须恰为 0..levelCount-1，缺少、多出或写法不规范（如 "01"）都是格式异常。
func LevelProbabilities(m map[string]float64, levelCount int) ([]float64, error) {
	if levelCount <= 0 {
		return nil, fmt.Errorf("%w：等级数 %d 必须为正", ErrMalformedDistribution, levelCount)
	}
	if len(m) != levelCount {
		return nil, fmt.Errorf("%w：等级键数量 %d 与等级数 %d 不一致", ErrMalformedDistribution, len(m), levelCount)
	}
	out := make([]float64, levelCount)
	for i := range out {
		v, ok := m[strconv.Itoa(i)]
		if !ok {
			return nil, fmt.Errorf("%w：缺少等级键 %q", ErrMalformedDistribution, strconv.Itoa(i))
		}
		out[i] = v
	}
	return out, nil
}
