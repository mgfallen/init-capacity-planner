-- Distributed-обёртка витрины mart_consumption_trend.
--
-- Ключ шардирования realty_id: строки витрины ложатся на те же шарды, что и
-- строки fact_invoice, поэтому MV на каждом узле джойнит локальный факт с
-- локальным справочником объектов (ко-локация по realty_id ↔ dim_realty.id).
CREATE TABLE IF NOT EXISTS energosbyt.mart_consumption_trend_dist ON CLUSTER energosbyt
AS energosbyt.mart_consumption_trend
ENGINE = Distributed(energosbyt, energosbyt, mart_consumption_trend, realty_id);
