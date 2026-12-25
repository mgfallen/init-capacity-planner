# AGENTS.md

`init-capacity-planner` — Go-модуль движка планирования ёмкости PostgreSQL.

- сборка: `go build ./...`
- тесты: `go test ./...` (часть тестов поднимает PostgreSQL через testcontainers)
- публичный API для встраивания: `pkg/capacity`
- внутренние пакеты: `internal/*`, gRPC-контракт: `api/proto`

Go 1.27. Модуль подключается как `github.com/mgfallen/init-capacity-planner`.
