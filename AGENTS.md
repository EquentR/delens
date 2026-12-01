# DeLens 工程代理约定

## 项目概览

DeLens（决镜）是兼容 System One 和 Decisions 协议的决策 API 审计、成本控制与自定义风险分类网关。项目文档集中在 `docs/`，领域词汇位于根目录 `CONTEXT.md`。

## Agent skills

### Issue tracker

议题使用 GitHub Issues 管理，使用 `gh` CLI 操作。详见 `docs/agents/issue-tracker.md`。

### Domain docs

本项目采用单上下文布局，根目录维护 `CONTEXT.md`，架构决策维护在 `docs/adrs/`。详见 `docs/agents/domain.md`。

## 工程约定

- 代码注释、文档和提交信息使用中文。
- 提交采用约定式提交，类型和 scope 使用英文，说明使用中文。
- 提交前必须保证与 `.github/workflows/ci.yml` 等价的检查与测试全部通过：
  - Go 变更：`gofmt -l .` 无未格式化文件、`go vet ./...`、`go test -race ./...`（若本地配置了 `DELENS_TEST_DATABASE_URL`，同步执行 `go test -race -tags integration ./...`）；
  - 前端变更（`web/`）：`pnpm run typecheck`、`pnpm test`、`pnpm run build`；
  - 若因本地环境限制（如缺少测试数据库或磁盘配额）导致个别检查无法执行，提交前必须显式向用户说明，不得静默跳过。
- 修改协议、数据模型或路由策略时，先更新 `docs/specs/`、`docs/adrs/` 或 `docs/research/` 中的对应文档。
- 不在未有协议 fixture 或测试覆盖时承诺字节级兼容。
- 敏感原文默认不写入审计日志。

## 待研究标记

规格、ADR 或计划文档中出现"待研究"、"未完成 fixture"、"需按部署版本核查"等标记时，相关工作任务中 Agent 应主动指出该决策点依赖的信息缺口，避免基于不确定的假设进行承诺或实现。待研究项清除前，不对涉及该决策的性能、兼容性等指标做对外承诺。

## 开源协议

本项目采用 Apache License 2.0。项目定位为通用决策 API 审查网关，支持兼容 System One 和 Decisions 协议的任何决策服务，不绑定特定调用方或上游提供商。文档、代码和对外沟通中避免 Sub2API、百炼等特定系统的专用表述，改用"决策上游"、"协议适配"等通用术语。
