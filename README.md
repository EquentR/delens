# DeLens / 决镜

[English](README.en.md) | [中文](README.md)

DeLens 是兼容 System One 和 Decisions 协议的决策 API 审计、成本控制与自定义风险分类网关。项目以 Go 单二进制为核心，使用 PostgreSQL 保存配置与审计数据，并内嵌 Vue 3 管理控制台。

支持的决策 API 包括 TypeSafe、阿里云百炼决策模型和 OpenAI Decisions。

## 技术栈

- **后端**：Gin、GORM、pgx、zap、PostgreSQL 16+
- **前端**：Vue 3、Vite、Headless UI、Pinia
- **数据库迁移**：goose
- **详见**：[ADR-0006](docs/adrs/0006-tech-stack.md)

## 当前阶段

当前仓库处于方案审查与初始化阶段。第一阶段先固化协议边界、领域词汇、风险决策和可验证的性能基线，再实现最小可用的协议适配层与规则引擎。

## 本地开发

```powershell
go build ./...
go vet ./...
go test ./...                 # 单元测试与架构（import 方向）测试
go test -race ./...           # 竞态检测，需要 cgo（CI 在 Linux 上运行）
go run ./cmd/server serve     # 默认监听 :8080，GET /healthz 检查存活
```

- 配置只来自环境变量（前缀 `DELENS_`）与命令行标志，命令行优先；完整键见 `internal/config`。
- OIDC 配置不能通过环境变量或文件提供，只能通过初始化界面写入数据库。
- 需要 Go 1.25+（由依赖链的 `go` 指令决定）。

## 文档

- [技术规格](docs/specs/decision-audit-gateway.md)
- [初始化计划](docs/plans/initialization.md)
- [研究资料](docs/research/)
- [架构决策](docs/adrs/)
- [领域词汇](CONTEXT.md)

## 开发约定

- 代码注释、文档和提交信息使用中文。
- Git 提交使用约定式提交格式，例如 `feat(protocol): 增加 System One 适配`。
- 提交类型和范围使用英文，提交说明使用中文。
- 所有对外协议变更必须同时更新规格、fixture 和测试。

## 许可证

本项目采用 Apache License 2.0 开源协议。详见 [LICENSE](LICENSE)。
