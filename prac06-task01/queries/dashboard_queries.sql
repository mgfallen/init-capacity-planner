-- SQL под чарты дашборда «Энергосбыт — тренды потребления» (вариант 01).
-- Эти запросы повторяют то, что Superset генерирует из датасета
-- energosbyt.mart_consumption_trend_dist; удобно прогонять в SQL Lab.

-- ❗ Line Chart №1 — общий тренд потребления (день + ночь) за всю историю.
SELECT
    month,
    sum(day_kw + night_kw) AS total_kwh
FROM energosbyt.mart_consumption_trend_dist
GROUP BY month
ORDER BY month;

-- ❗ Line Chart №2 — день против ночи по месяцам (две линии).
SELECT
    month,
    sum(day_kw) AS day_kwh,
    sum(night_kw) AS night_kwh
FROM energosbyt.mart_consumption_trend_dist
GROUP BY month
ORDER BY month;

-- ❗ Bar Chart — ТОП-20 объектов по потреблению за последний месяц.
-- realty_label — готовая подпись из витрины: адрес + «кв. N» / «нежилое».
SELECT
    realty_label,
    sum(day_kw + night_kw) AS total_kwh
FROM energosbyt.mart_consumption_trend_dist
WHERE month = (SELECT max(month) FROM energosbyt.mart_consumption_trend_dist)
GROUP BY realty_label
ORDER BY total_kwh DESC
LIMIT 20;

-- ❗ Big Number №1 — потребление за последний месяц.
SELECT sum(day_kw + night_kw) AS total_kwh
FROM energosbyt.mart_consumption_trend_dist
WHERE month = (SELECT max(month) FROM energosbyt.mart_consumption_trend_dist);

-- ❗ Big Number №2 — потребление за весь период.
SELECT sum(day_kw + night_kw) AS total_kwh
FROM energosbyt.mart_consumption_trend_dist;

-- Дополнительно — сезонность: среднее месячное потребление по номеру месяца.
SELECT
    month_no,
    sum(day_kw + night_kw) / count(DISTINCT month) AS avg_month_kwh
FROM energosbyt.mart_consumption_trend_dist
GROUP BY month_no
ORDER BY month_no;
