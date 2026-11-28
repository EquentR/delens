# GitHub 议题跟踪

本仓库使用 GitHub Issues 管理需求、缺陷、研究和实现任务，使用 `gh` CLI 操作。仓库远程地址以 `git remote -v` 为准。

## 常用操作

- 创建议题：`gh issue create --title "..." --body-file <file>`
- 查看议题：`gh issue view <number> --comments`
- 列出议题：`gh issue list --state open`
- 添加评论：`gh issue comment <number> --body-file <file>`
- 关闭议题：`gh issue close <number> --comment "..."`

PR 不作为默认需求入口。议题正文和评论使用中文，提交信息遵循仓库约定式提交格式。
