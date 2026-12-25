-- Батч-догрузка истории в витрину mart_consumption_trend.
--
-- MV видит только новые вставки, а датасеты загружены в fact_invoice до создания
-- витрины — эту историю MV не видел. Поэтому историю догоняем батчем.
--
-- Двойного счёта нет: батч пишет сразу в витрину (mart_..._dist), а не в факт.
-- Если бы историю вставили в fact_invoice повторно, MV сработал бы на каждой
-- строке, а затем батч записал бы их второй раз — витрина удвоилась бы.
--
-- GLOBAL в джойнах: запрос через Distributed-обёртку разлетается по шардам,
-- и каждый шард джойнит локальный факт. GLOBAL раздаёт справочники на шарды
-- временными таблицами; без него ClickHouse запрещает джойн двух Distributed-
-- таблиц («Double-distributed IN/JOIN subqueries is denied», distributed_product_mode = deny).
--
-- insert_distributed_sync: без него вставка в Distributed уходит в фоновый режим,
-- и count() сразу после батча покажет промежуточное число. Синхронно — батч
-- завершается, когда все шарды подтвердили запись.
INSERT INTO energosbyt.mart_consumption_trend_dist
SETTINGS insert_distributed_sync = 1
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
FROM energosbyt.fact_invoice_dist AS f
GLOBAL LEFT JOIN energosbyt.dim_realty_dist AS r ON r.id = f.realty_id
GLOBAL LEFT JOIN energosbyt.dim_tariffs_dist AS t
    ON t.id = f.tariff_id AND t.valid_from <= f.created_at AND f.created_at < t.valid_to;
