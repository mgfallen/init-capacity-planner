-- Проверка витрины: полнота, качество джойнов и живая реакция MV.
-- Выполнять после 01–04. Все запросы можно прогонять в SQL Lab Superset.

-- 1. Состояние витрины: строк столько же, сколько счетов в факте.
--    broken_* должны быть нулю на всей истории (пустой address/tariff_name
--    означал бы сломанный джойн справочника).
SELECT
    'mart_consumption_trend' AS mart,
    count() AS mart_rows,
    (SELECT count() FROM energosbyt.fact_invoice_dist) AS fact_rows,
    countIf(address = '') AS broken_realty_join,
    countIf(tariff_name = '') AS broken_tariff_join,
    countIf(realty_label = '') AS broken_labels,
    min(month) AS first_month,
    max(month) AS last_month
FROM energosbyt.mart_consumption_trend_dist;

-- 2. Сверка сумм витрины с фактом: копейки в факте, рубли в витрине.
SELECT
    round(sum(price_rub), 2) AS mart_total_rub,
    round((SELECT sum(price) FROM energosbyt.fact_invoice_dist) / 100, 2) AS fact_total_rub
FROM energosbyt.mart_consumption_trend_dist;

-- 3. Общий тренд потребления по месяцам (Line Chart №1).
SELECT
    month,
    sum(day_kw + night_kw) AS total_kwh
FROM energosbyt.mart_consumption_trend_dist
GROUP BY month
ORDER BY month;

-- 4. День против ночи по месяцам (Line Chart №2).
SELECT
    month,
    sum(day_kw) AS day_kwh,
    sum(night_kw) AS night_kwh
FROM energosbyt.mart_consumption_trend_dist
GROUP BY month
ORDER BY month;

-- 5. ТОП-20 объектов за последний месяц (Bar Chart).
SELECT
    realty_label,
    sum(day_kw + night_kw) AS total_kwh
FROM energosbyt.mart_consumption_trend_dist
WHERE month = (SELECT max(month) FROM energosbyt.mart_consumption_trend_dist)
GROUP BY realty_label
ORDER BY total_kwh DESC
LIMIT 20;

-- 6. Сезонность: среднее месячное потребление по номеру месяца в году.
SELECT
    month_no,
    sum(day_kw + night_kw) / count(DISTINCT month) AS avg_month_kwh
FROM energosbyt.mart_consumption_trend_dist
GROUP BY month_no
ORDER BY month_no;

-- 7. Живая проверка MV: вставляем синтетический счёт за ноябрь 2026 прямо в факт
--    (через Distributed-обёртку). Объект 42 есть в dim_realty, тариф 1 действует
--    до 2099 года. Витрина должна вырасти сама, без батча.
INSERT INTO energosbyt.fact_invoice_dist
    (realty_id, user_id, tariff_id, gauge_id, day_kw, night_kw, price, deadline, created_at)
VALUES (42, 101, 1, 42, 100, 50, 15500, '2026-12-10', '2026-11-27 10:00:00');

-- 8. Строка ноября 2026 прилетела через MV с заполненными адресом и тарифом.
SELECT
    month,
    realty_id,
    address,
    realty_number,
    porch,
    realty_label,
    tariff_name,
    day_kw,
    night_kw,
    price_rub,
    month_no
FROM energosbyt.mart_consumption_trend_dist
WHERE month = toDate('2026-11-01');
