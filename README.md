# init-capacity-planner

Гибридная модель **Initial Capacity Planning** для СУБД PostgreSQL: по
декларативной спецификации бизнес-нагрузки (YAML), без исторических логов
(«холодный старт»), предсказывает аппаратный профиль (vCPU, RAM, диск).

## Архитектура (Блоки 1–8)

| Блок | Модуль | Назначение |
| --- | --- | --- |
| 1–2 | `internal/config` | YAML-спецификация → нормализованные метрики (write ratio, WAL, bloat, working set) |
| 3 | `internal/analyzer` | Ядро теории очередей (M/G/m) → базовый вектор (нижняя граница) |
| 4 | `internal/transformer` | Downscale: сжатие до параметров микро-теста |
| 5 | `internal/testbench` + `telemetry` | Эфемерный PostgreSQL (testcontainers-go, cgroups) + pgbench |
| 6 | `internal/transformer` | Upscale: обратное проецирование, компенсация Cache Hit Ratio |
| 7 | `pkg/agent_client` + `ml_service` | RL-агент (CQL) по gRPC, пересчёт вектора, Safety Overrides |
| 8 | `cmd/capacity-planner` | Финальный верифицированный вектор ресурсов |

## Входная спецификация

Вход конвейера — YAML-контракт `capacity.ozon.ru/v1` (вид `CapacitySpec`).
Обязательные поля верхнего уровня — `apiVersion` и `kind`; разбор строгий:
неизвестные поля, опечатки и неподдерживаемая версия отклоняются с указанием
пути к полю. Дополнительно проверяются диапазоны и кросс-полевые ограничения
(доли, проценты, горизонт, шардирование).

Секция `model_params` переопределяет коэффициенты гибридной модели; незаданные
поля берут значения из `DefaultModelParams`, поэтому в файле достаточно указать
только отклонения от базовой калибровки.

Итоговый JSON-отчёт содержит `api_version`, `input_hash` и эффективные
`model_params` — по ним расчёт можно воспроизвести и сопоставить с входом.

Пример: `examples/capacity-spec.yaml`; набор профилей — `examples/profiles/`.

## Сборка и тесты

```
make build       # go build ./...
make test        # go test ./...
make test-race   # go test -race ./...
make test-real   # реальный PostgreSQL-микротест, нужен Docker
```

`make test-real` поднимает `postgres:16-alpine` через testcontainers-go,
один раз выполняет `pgbench -i` и делает три измерительных прогона по 30
секунд. P95 считается по per-transaction log pgbench (`-l
--sampling-rate=0.01`), а cache hit ratio берётся из `pg_stat_database` до и
после каждого прогона. Если лог недоступен, P95 оценивается как
`mean * P95TailFactor`, а в отчёте выставляется `p95_estimated: true`.

В CI job `real-postgres` запускает этот же тест на Ubuntu с Docker. Локально
без Docker тест пропускается:

```
CAPACITY_DOCKER_TEST=1 go test ./pkg/capacity -run FullModeReal -v -count=1
```

## Запуск (аналитическая валидация без Docker)

```
go run ./cmd/capacity-planner -config examples/capacity-spec.yaml -dry-run
```

## Запуск полного конвейера (с Docker + Python-CQL)

1. Запустить ML-агент:
   ```
   python -m grpc_tools.protoc -I api/proto --python_out=ml_service \
       --grpc_python_out=ml_service api/proto/agent.proto
   python ml_service/server.py --port 50051
   ```
2. Запустить оркестратор:
   ```
   go run ./cmd/capacity-planner -config examples/capacity-spec.yaml \
       -agent localhost:50051
   ```
   Если агент недоступен — автоматически срабатывает локальная политика.

## Генерация gRPC-стабов

```
export BUF_CACHE_DIR="$TMPDIR/bufcache"
PATH="$PATH:$(go env GOPATH)/bin" buf generate
```

Требуются `buf`, `protoc-gen-go`, `protoc-gen-go-grpc`.
