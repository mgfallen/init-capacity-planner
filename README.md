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
| 7 | `pkg/agent_client` + `ml_service` | Политика по gRPC: модель возвращает `ratio`, Go применяет его и держит Safety Floor |
| 8 | `cmd/capacity-planner` | Финальный вектор, метаданные модели и сверка over/under-provisioning |

## Входная спецификация

Вход конвейера — YAML-спецификация вида `CapacitySpec`; версия задаётся в `apiVersion`.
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

### Опциональная схема

Секция `schema` задаёт таблицы, размеры строк и индексы. Если она отсутствует,
работает legacy-оценка через `schema_and_growth.indexes_per_table`. Схема
используется для размера heap/index, DDL и smoke-загрузки; `schema_source` в
отчёте равен `declared` или `legacy`.

```yaml
schema:
  tables:
    orders:
      rows: 1000000
      row_bytes: 256
      columns:
        - {name: tenant_id, type: bigint, not_null: true}
        - {name: order_id, type: bigint, not_null: true}
        - {name: customer_id, type: bigint}
      primary_key: [tenant_id, order_id]
      fillfactor: 90
      indexes:
        - {name: orders_customer_idx, columns: [tenant_id, customer_id], key_bytes: 16}
```

Проверка DDL и smoke-строк:

```bash
go run ./cmd/schema -config examples/schema-spec.yaml -ddl
go run ./cmd/schema -config examples/schema-spec.yaml -rows 5
```

## Сборка и тесты

```
make build       # go build ./...
make test        # go test ./...
make test-race   # go test -race ./...
make test-real   # реальный PostgreSQL-микротест, нужен Docker
```

`make test-real` поднимает `postgres:16-alpine` через testcontainers-go,
один раз выполняет `pgbench -i`, прогревает БД 30 секунд и делает три
измерительных прогона по 180 секунд. pgbench запускается в отдельном
клиентском контейнере, поэтому его CPU не входит в cgroup PostgreSQL. P95
считается по per-transaction log pgbench (`-l --sampling-rate=0.01`), а cache
hit ratio берётся из `pg_stat_database` до и после каждого прогона. Если лог
недоступен, P95 оценивается как `mean * P95TailFactor`, а в отчёте выставляется
`p95_estimated: true`. Full-отчёт помечается как cold start: production-истории
у ядра нет, а synthetic samples учитываются отдельно.

В CI job `policy-postgres` поднимает Python `server_cql.py`, запускает
`cmd/capacity-planner` в full mode и проверяет живой отчёт. Матрица:
`capacity-spec`, `short_hl_spec`, `prod_candidate`, `06-join-heavy-analytics`,
`13-strict-sla-uncertain` (heuristic). Для каждого профиля проверяются remote-политика,
измеренный P95 (`p95_samples > 0`, `p95_estimated=false`) и вердикт
`validation`. Отчёты и логи сохраняются в artifacts.
Job `policy-unit` запускает `make test-python` на Python 3.11.

Локально без Docker тест пропускается:

```
CAPACITY_DOCKER_TEST=1 go test ./pkg/capacity -run FullModeReal -v -count=1
```

## Запуск (аналитическая валидация без Docker)

```
go run ./cmd/capacity-planner -config examples/capacity-spec.yaml -dry-run
```

## Политика и онлайн-обучение

Контракт `CapacityPolicy` разделяет ответственность:

- Python (`ml_service`, `CapacityPolicy`) владеет только моделью и возвращает
  `ratio` — какую долю рекомендованного запаса оставить;
- Go (`pkg/capacity`) строит состояние, применяет
  `final = base + ratio * (recommended - base)`, держит Safety Floor,
  агрегирует шарды и пересчитывает награду. Поэтому `ratio=0` — аналитическая
  база, `ratio=1` — ровно рекомендация, а модель не может заказать больше неё.

`Info` отдаёт метаданные модели: имя, версию, схему состояния, набор действий,
`headroom_fraction`, готовность и размер онлайн-буфера. Поэтому к одному порту
можно подключать разные алгоритмы; сейчас доступны `cql` и `heuristic`.

Холодный старт (M4): на нулевой итерации датасета нет. CQL без весов работает
как консервативная эвристика (`source=cold-start`, `ready=true`) и не требует
предварительного файла. Каждый расчёт может отправить `Observe`; переходы
складываются в `ml_service/online_dataset.jsonl` и учитываются при следующем
обучении.

1. Сгенерировать стабы (если контракт менялся):
   ```
   export BUF_CACHE_DIR="$TMPDIR/bufcache"
   PATH="$PATH:$(go env GOPATH)/bin" buf generate
   ```
2. Запустить политику:
   ```
   python ml_service/server_cql.py --port 50053          # CQL, cold-start ок
   python ml_service/server.py --port 50051 --model heuristic
   ```
3. Запустить оркестратор:
   ```
   go run ./cmd/capacity-planner -config examples/capacity-spec.yaml \
       -agent localhost:50053 -policy cql
   ```
   `-policy heuristic` выбирает baseline из того же реестра. Если сервис
   недоступен, Go не падает: срабатывает локальная политика, а причина попадает
   в `policy.diagnostics`.

В отчёте появились два блока:

- `policy` — модель, версия, `ratio`, `headroom_fraction`, состояние и
  диагностика;
- `validation` — `balanced` / `overprovisioned` / `underprovisioned`,
  проценты относительно `base_vector` и `recommended`, нарушения SLA.

### Детали реализации

- Состояние `v1`: `[slack, headroom, growth_idx, cpu_util]`, все признаки
  нормированы. `headroom` — запас `recommended - base`.
- `ratio=0` возвращает базу, `ratio=1` — рекомендацию. Диск не растёт от
  performance-headroom, только от собственного запаса рекомендации.
- `overprovisioned` ставится при превышении рекомендации более чем на 5%.
  `underprovisioned` важнее: он срабатывает при заказе ниже базы, ошибках
  микро-теста выше 1% или нарушении SLA.
- CQL без весов работает эвристикой и пишет `source=cold-start`; эвристика
  также ограничивает CQL снизу, если SLA под угрозой.
- `Observe` складывает переходы в `ml_service/online_dataset.jsonl`.
  `train_cql.py` читает и этот JSONL, и старый `offline_dataset.json`,
  делит данные на train/val/test и сохраняет метаданные в `.npz`.
- pgbench пишет длительность транзакции в микросекундах; P95 переводится
  в миллисекунды до расчёта SLA.
- CQL клипует TD-цель, Q-градиент и норму градиента, чтобы обучение не
  уходило в NaN на редких переходах.

## Генерация gRPC-стабов

```
export BUF_CACHE_DIR="$TMPDIR/bufcache"
PATH="$PATH:$(go env GOPATH)/bin" buf generate
```

Требуются `buf`, `protoc-gen-go`, `protoc-gen-go-grpc`.
