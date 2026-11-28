# DeLens 工程代理约定

## 项目概览

DeLens（决镜）是 Sub2API Decision 审计、省费和自定义风险分类网关。项目文档集中在 `docs/`，领域词汇位于根目录 `CONTEXT.md`。

## Agent skills

### Issue tracker

议题使用 GitHub Issues 管理，使用 `gh` CLI 操作。详见 `docs/agents/issue-tracker.md`。

### Domain docs

本项目采用单上下文布局，根目录维护 `CONTEXT.md`，架构决策维护在 `docs/adrs/`。详见 `docs/agents/domain.md`。

## 工程约定

- 代码注释、文档和提交信息使用中文。
- 提交采用约定式提交，类型和 scope 使用英文，说明使用中文。
- 修改协议、数据模型或路由策略时，先更新 `docs/specs/`、`docs/adrs/` 或 `docs/research/` 中的对应文档。
- 不在未有协议 fixture 或测试覆盖时承诺字节级兼容。
- 敏感原文默认不写入审计日志。
