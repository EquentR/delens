# DeLens

[English](README.en.md) | [中文](README.md)

DeLens is an audit, cost control, and custom risk classification gateway for decision APIs compatible with System One and Decisions protocols. The project is built as a single Go binary, uses PostgreSQL to store configuration and audit data, and includes an embedded Vue 3 management console.

Supported decision APIs include TypeSafe, Alibaba Cloud Bailian Decision Model, and OpenAI Decisions.

## Tech Stack

- **Backend**: Gin, GORM, pgx, zap, PostgreSQL 16+
- **Frontend**: Vue 3, Vite, Headless UI, Pinia
- **Database Migration**: goose
- **See**: [ADR-0006](docs/adrs/0006-tech-stack.md)

## Current Stage

The repository is currently in the design and initialization phase. The first phase focuses on solidifying protocol boundaries, domain vocabulary, risk decision logic, and verifiable performance baselines, before implementing the minimal protocol adapter layer and rule engine.

## Documentation

- [Technical Specification](docs/specs/decision-audit-gateway.md)
- [Initialization Plan](docs/plans/initialization.md)
- [Research](docs/research/)
- [Architecture Decisions](docs/adrs/)
- [Domain Vocabulary](CONTEXT.md)

## Development Conventions

- Code comments, documentation, and commit messages use Chinese.
- Git commits follow conventional commit format, e.g., `feat(protocol): add System One adapter`.
- Commit types and scopes use English, commit descriptions use Chinese.
- All protocol-level changes must be accompanied by updates to specifications, fixtures, and tests.

## License

This project is licensed under Apache License 2.0. See [LICENSE](LICENSE).
