-- Материализованное представление витрины «Тренды потребления».
--
-- Наполняет витрину новыми счетами: каждая вставка в локальную fact_invoice
-- (через Distributed-обёртку строка попадает на один узел шарда) срабатывает как
-- триггер — MV денормализует счёт и пишет готовую строку в витрину. Репликация
-- витрины внутри шарда идёт через ReplicatedMergeTree, как у фактов.
--
-- Джойны:
--   dim_realty      — локальный справочник; факты и объекты шардированы
--                     согласованно (fact_invoice.realty_id ↔ dim_realty.id),
--                     поэтому строка объекта лежит на том же шарде, что и счета;
--   dim_tariffs_dist — Distributed-обёртка: тарифов мало и локально на большинстве
--                     шардов их нет, поэтому версию тарифа ищем по всему кластеру.
--                     Версия выбирается по дате счёта: valid_from <= created_at < valid_to.
--
-- MV видит только НОВЫЕ вставки. История, загруженная до создания витрины,
-- догоняется батчем: script 04.backfill_mart_consumption_trend.sql.
--
-- Порядок колонок в SELECT совпадает с порядком колонок целевой таблицы:
-- для MV ... TO <table> ClickHouse сопоставляет столбцы по позиции.
CREATE MATERIALIZED VIEW IF NOT EXISTS energosbyt.mv_mart_consumption_trend ON CLUSTER energosbyt
TO energosbyt.mart_consumption_trend
AS
SELECT
    toStartOfMonth(f.created_at) AS month,
    f.realty_id,
    r.address AS address,
    r.type AS realty_type,
    r.number AS realty_number,
    r.porch AS porch,
    concat(r.address, ', ', if(r.number = '', 'нежилое', 'кв. ' || r.number)) AS realty_label,
    t.name AS tariff_name,
    f.day_kw,
    f.night_kw,
    f.price / 100 AS price_rub,
    toMonth(f.created_at) AS month_no
FROM energosbyt.fact_invoice AS f
LEFT JOIN energosbyt.dim_realty AS r ON r.id = f.realty_id
LEFT JOIN energosbyt.dim_tariffs_dist AS t
    ON t.id = f.tariff_id AND t.valid_from <= f.created_at AND f.created_at < t.valid_to;
