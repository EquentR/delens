// Package adapters 本身不含任何运行时代码，只是协议插件（systemone、decisions）的公共父目录，
// 并容纳唯一允许同时 import 两个插件的位置：外部测试包 adapters_test 中的跨协议往返矩阵
// （System One → 标准层 → Decisions → 标准层 → System One，TASK-12）。
//
// 两个插件之间、核心包对插件之间的 import 仍由 internal/archtest 禁止；测试 import 不在
// archtest 的检查范围内，所以这个包不得有任何非测试的 import。
package adapters
