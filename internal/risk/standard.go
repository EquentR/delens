// Package risk 实现通用风险标准层：自定义分类模型、问题档案、配置校验与标准层辅助函数。
//
// 本包只依赖 domain，不 import adapter 或任何协议插件（计划 §5.4）。对外只有几个窄入口：
//
//   - ValidateCategory / BuildIndex：分类校验与"非法分类不进入索引"的索引构建；
//   - ValidateProfile / BuildProfiles：问题档案校验、冲突检测与安全值查询；
//   - Argmax、ExpectedValue、Normalize 等标准层辅助函数，OptionKey 选项键序列化
//     （实现位于 domain/standardmath.go，本包只做薄转发，ADR-0005 附录 B）；
//   - MarshalResult / UnmarshalResult：StandardResult 的稳定 JSON 形状。
//
// 校验的全部细则（等级数范围、键冲突、容差等）见 ADR-0005 附录 A 与计划 OD-01/02/03/11。
package risk

import "github.com/EquentR/delens/internal/domain"

// ProbabilityTolerance 是概率之和与 1 的容差（OD-11）；超出视为答案格式异常。
const ProbabilityTolerance = domain.ProbabilityTolerance

// ErrMalformedDistribution 表示概率分布格式异常：为空、含非法值、等级键不完整或和超出容差。
// 与 domain.ErrMalformedDistribution 是同一个值，errors.Is 对两者都成立。
var ErrMalformedDistribution = domain.ErrMalformedDistribution

// OptionKey 把 categorical 选项值序列化为概率分布使用的字符串键，见 domain.OptionKey。
func OptionKey(v any) (string, error) { return domain.OptionKey(v) }

// Argmax 返回概率最高的等级下标；并列时取较高等级（OD-11），见 domain.Argmax。
func Argmax(p []float64) int { return domain.Argmax(p) }

// ExpectedValue 返回分布的加权期望 Σ i·p[i]，见 domain.ExpectedValue。
func ExpectedValue(p []float64) float64 { return domain.ExpectedValue(p) }

// Normalize 校验概率分布并返回归一化后的副本，见 domain.Normalize。
func Normalize(p []float64) ([]float64, error) { return domain.Normalize(p) }

// NormalizeMap 是 Normalize 的映射版本，见 domain.NormalizeMap。
func NormalizeMap(m map[string]float64) (map[string]float64, error) { return domain.NormalizeMap(m) }

// LevelProbabilities 把 ordinal 的概率映射按等级顺序排成切片，见 domain.LevelProbabilities。
func LevelProbabilities(m map[string]float64, levelCount int) ([]float64, error) {
	return domain.LevelProbabilities(m, levelCount)
}
