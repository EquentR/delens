package adapter

import "github.com/EquentR/delens/internal/domain"

// PassthroughSeverity 给透传原因排序：解析中同时出现多个原因时，插件取最严重者，保证结果确定。
// 顺序为 结构无效 > 不支持的特性 > 未知问题类型；其他原因返回 0。
func PassthroughSeverity(r domain.RouteReason) int {
	switch r {
	case domain.ReasonUnparseable:
		return 3
	case domain.ReasonUnsupportedFeature:
		return 2
	case domain.ReasonUnknownQuestionType:
		return 1
	}
	return 0
}
