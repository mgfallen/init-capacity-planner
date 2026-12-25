# Задание 01. Аналитика трендов потребления во времени

Решение варианта 01 из [`prac/06/tasks/01`](https://github.com/sitnikovik/abds/tree/master/prac/06/tasks/01).

## Что в поставке

```
prac06-task01/
├── sql/
│   ├── 01.mart_consumption_trend.table.sql       # локальная таблица витрины (ReplicatedMergeTree)
│   ├── 02.mart_consumption_trend.dist.table.sql  # Distributed-обёртка, ключ realty_id
│   ├── 03.mv_mart_consumption_trend.sql          # MV: новые счета → витрина
│   ├── 04.backfill_mart_consumption_trend.sql    # батч-догрузка истории (GLOBAL LEFT JOIN)
│   └── 05.verify.sql                             # проверки + живая вставка счёта за ноябрь 2026
├── queries/dashboard_queries.sql                 # SQL под чарты (для SQL Lab)
├── superset/                                     # экспорт дашборда в формате Superset
└── mart_consumption_trend_dashboard.zip          # готовый архив для импорта в Superset
```

## Витрина `mart_consumption_trend`

Детальная: **одна строка = один выставленный счёт**. Атрибуты объекта и тарифа
денормализованы в момент записи, поэтому дашборд читает одну плоскую таблицу.

Колонки:

| Колонка | Тип | Смысл |
| --- | --- | --- |
| `month` | `Date` | месяц, за который выставлен счёт (`toStartOfMonth(created_at)`) |
| `realty_id` | `UInt64` | связь с объектом; ключ шардирования |
| `address` | `String` | адрес объекта |
| `realty_type` | `LowCardinality(String)` | `flat` / `nrcp` |
| `realty_number` | `String` | номер квартиры |
| `porch` | `UInt8` | подъезд |
| `realty_label` | `String` | готовая подпись для осей: «адрес, кв. N» / «адрес, нежилое» |
| `tariff_name` | `LowCardinality(String)` | название тарифа, действовавшего на дату счёта |
| `day_kw` | `UInt32` | дельта потребления днём, кВт·ч |
| `night_kw` | `UInt32` | дельта потребления ночью, кВт·ч |
| `price_rub` | `Float64` | сумма счёта в рублях (`price / 100`) |
| `month_no` | `UInt8` | номер месяца 1..12 — для графика сезонности |

### Паттерн наполнения

1. **Таблица** `ReplicatedMergeTree` через `ON CLUSTER` +
   **Distributed-обёртка** с ключом `realty_id` — витрина физически лежит на кластере
   и ко-лоцирована с `fact_invoice`.
2. **MV** `mv_mart_consumption_trend` (`TO mart_consumption_trend`) — каждая новая
   вставка в локальную `fact_invoice` автоматически денормализуется в витрину.
   Объект джойнится локально (`dim_realty`, ко-локация по `realty_id ↔ id`),
   тариф — через `dim_tariffs_dist` с выбором версии по дате счёта
   (`valid_from <= created_at < valid_to`).
3. **Батч** `04.backfill_...sql` — догружает историю, загруженную до создания MV.
   Пишет сразу в витрину (не в факт), поэтому двойного счёта нет. Справочники —
   через `GLOBAL LEFT JOIN`, иначе ClickHouse отклоняет джойн двух Distributed-таблиц.

## Как применить

Из корня репозитория `abds/prac/06` (стек уже поднят и `make setup` выполнен):

```sh
./script/sh/run_sql.sh \
  /path/to/prac06-task01/sql/01.mart_consumption_trend.table.sql \
  /path/to/prac06-task01/sql/02.mart_consumption_trend.dist.table.sql \
  /path/to/prac06-task01/sql/03.mv_mart_consumption_trend.sql \
  /path/to/prac06-task01/sql/04.backfill_mart_consumption_trend.sql
```

Проверка:

```sh
docker exec energosbyt_ch1 clickhouse-client --user default --database energosbyt \
  --query "SELECT count() FROM mart_consumption_trend_dist"
# ожидается 51 522 строки (по одной на счёт)
```

Живая проверка MV — выполнить `sql/05.verify.sql` (запросы 7–8): синтетический
счёт за ноябрь 2026 вставляется в `fact_invoice_dist`, и строка
`2026-11-01` сама появляется в витрине с заполненными `address`, `porch` и
`tariff_name`, без повторного батча.

## Дашборд Superset

В архиве `mart_consumption_trend_dashboard.zip`:

| Чарт | Тип | Что показывает |
| --- | --- | --- |
| Потребление за последний месяц | Big Number | `SUM(day_kw + night_kw)` за `max(month)` |
| Потребление за весь период | Big Number | `SUM(day_kw + night_kw)` за всю историю |
| Общий тренд потребления по месяцам | Line | суммарное потребление по месяцам, 2019–2026 |
| День против ночи по месяцам | Line | две линии: `SUM(day_kw)` и `SUM(night_kw)` |
| ТОП-20 объектов за последний месяц | Bar (horizontal) | группировка по `realty_label`, топ-20 |
| Сезонность: среднее по месяцу года | Bar | `SUM(kwh) / count(DISTINCT month)` по `month_no` |

Импорт: Superset → **Dashboards → Import** → выбрать zip.
База в экспорте: `clickhousedb://default@energosbyt_ch1:8123/energosbyt?prefer_column_name_to_alias=1`
(как в README семинара). Если база с таким URI уже создана вручную, Superset
свяжет её по имени; при конфликте URI удалите старую базу или переименуйте её
перед импортом.

«Последний месяц» в чартах — Custom SQL фильтр
`month = (SELECT max(month) FROM energosbyt.mart_consumption_trend_dist)`,
поэтому после живой вставки за ноябрь 2026 дашборд сам переключится на ноябрь.

## Замечание о проверке

В среде, где готовилось решение, Docker/ClickHouse/Superset были недоступны,
поэтому SQL не исполнялся на живом кластере: артефакты проверены статически
(согласованность YAML, UUID, порядок колонок `SELECT` ↔ целевая таблица).
Перед сдачей прогоните `make setup`, примените SQL и импортируйте дашборд.
