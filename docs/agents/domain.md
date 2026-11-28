# Domain Docs

本项目采用单上下文布局。

## 阅读顺序

开始探索前读取根目录 `CONTEXT.md`，再读取与当前工作相关的 `docs/adrs/`。规格和研究文档位于 `docs/specs/` 与 `docs/research/`，它们描述系统行为和证据，不替代领域词汇表。

## 目录布局

```text
/
├── CONTEXT.md
└── docs/
    ├── adr/ 或 adrs/
    ├── agents/
    ├── plans/
    ├── research/
    └── specs/
```

新领域词汇先写入 `CONTEXT.md`。难以逆转、对未来读者不直观且经过实际取舍的决定，记录在 `docs/adrs/`。
