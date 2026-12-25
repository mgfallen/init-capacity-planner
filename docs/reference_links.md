# Ссылки на исследования (верифицированные)

Только реально существующие работы, используемые в проекте (проверено по
Crossref/OpenAlex/arXiv, статусы — из `docs/article_verification.md` и
`docs/research_synthesis.md`). Ссылки ведут на DOI-резолвер или страницу arXiv.

## LLM-управляемое планирование / «холодный старт»
- **GPTuner** (Lao et al., PVLDB 2024) — arXiv: https://arxiv.org/abs/2311.03157 · DOI: https://doi.org/10.14778/3659437.3659449
- **DB-BERT** (Trummer, SIGMOD 2022) — arXiv: https://arxiv.org/abs/2112.10925 · DOI: https://doi.org/10.1145/3514221.3517843
- **LGTune** (LLM + RL тюнинг, ICIC 2025) — DOI: https://doi.org/10.1007/978-981-96-9815-8_16

## Офлайн-RL / тюнеры ёмкости СУБД (база архитектуры)
- **Conservative Q-Learning (CQL)** (Kumar et al., NeurIPS 2020) — arXiv: https://arxiv.org/abs/2006.04779
- **OtterTune** (Van Aken et al., SIGMOD 2017) — DOI: https://doi.org/10.1145/3035918.3064029
- **Van Aken et al., PVLDB 2021** (cold-start, оверхед микропроб) — DOI: https://doi.org/10.14778/3450980.3450992
- **CDBTune+** (Zhang et al., VLDB Journal 2021) — DOI: https://doi.org/10.1007/s00778-021-00670-9

## RL-автоскейлинг (контраст для новизны)
- **CoScal** (Xu et al., IEEE TNSM 2022) — DOI: https://doi.org/10.1109/TNSM.2022.3210211
- **Garí et al.** (обзор RL-autoscaling, Eng. Appl. of AI 2021) — DOI: https://doi.org/10.1016/j.engappai.2021.104288
- **AWARE** (Qiu et al., USENIX ATC 2023) — страница: https://www.usenix.org/conference/atc23/presentation/qiu
- **Christofidi et al.** (нужен ли ML для прогноза ресурсов, ACM SoCC 2023) — DOI: https://doi.org/10.1145/3620678.3624790
- **MagicScaler** (Pan & Yang, PVLDB 2023) — DOI: https://doi.org/10.14778/3611540.3611566

## Теория очередей / аналитическая нижняя граница
- **Harchol-Balter** «Performance Modeling and Design of Computer Systems» (книга, 2013) — https://www.cambridge.org/... (кафедральное издание, без DOI)
- **Jenq, Kohler, Towsley, ICDE 1987** — DOI: https://doi.org/10.1109/ICDE.1987.7272357
- **Scalar / USL** (Heyman et al., FiCloud 2014) — DOI: https://doi.org/10.1109/FiCloud.2014.88

## Модель кэша / hit-ratio (обоснование upscale)
- **Mattson et al. 1970** (stack/reuse-distance) — DOI: https://doi.org/10.1147/sj.92.0078
- **Denning 1968** (working set, thrashing) — DOI: https://doi.org/10.1145/363095.363141
- **Smith 1982** (обзор saturating hit-ratio) — DOI: https://doi.org/10.1145/356887.356892
- **Gray & Graefe 1997** («Five-Minute Rule») — DOI: https://doi.org/10.1145/271074.271094
- **Huang et al., SOSP 2013** (Facebook) — DOI: https://doi.org/10.1145/2517349.2522722
- **Yang et al., TOS 2021** (Twitter) — DOI: https://doi.org/10.1145/3468521

## Границы масштабируемости / lock contention
- **Amdahl 1967** — DOI: https://doi.org/10.1145/1465482.1465560
- **Ren, Faleiro, Abadi, SIGMOD 2016** — DOI: https://doi.org/10.1145/2882903.2882958

## Шардирование
- **Citus** (Cubukcu et al., SIGMOD 2021) — DOI: https://doi.org/10.1145/3448016.3457551
- **Consistent hashing** (Karger et al., STOC 1997) — DOI: https://doi.org/10.1145/258533.258660

## Бенчмарк / генерация нагрузки
- **YCSB** (Cooper et al., SoCC 2010) — DOI: https://doi.org/10.1145/1807128.1807152

## Стек / микросервисы / изоляция
- **Amaral et al. 2015** (контейнеры, IEEE NCA) — DOI: https://doi.org/10.1109/NCA.2015.49
- **Felter et al. 2015** (VM vs контейнеры, IEEE ISPASS) — DOI: https://doi.org/10.1109/ISPASS.2015.7095802
- **Niswar et al. 2024** (REST/GraphQL/gRPC) — DOI: https://doi.org/10.24425/ijet.2024.149562

## Цифровой двойник / power-model (альтернативная парадигма C)
- **Zhu & Lin, Applied Energy 2024** (digital twin ЦОД) — DOI: https://doi.org/10.1016/j.apenergy.2024.123840
- **Power modeling, IEEE TSG 2022** — DOI: https://doi.org/10.1109/tsg.2021.3125275

---

## ⚠️ Не включать (фабрикации/нет в базах) — из исходного списка
Эти позиции в научных базах не найдены или имеют DOI-заглушки; при сдаче ВКР их
нельзя оставлять без замены: №2 (Alowaidi), №6 (Chen survey), №12 (Gunasekaran,
arXiv:2305.00000 — заглушка), №16 (Khan, arXiv:2103.00000 — заглушка), №17
(Krajewska), №19 (PASS), №25 (Podolskiy), №31 (Zhang Y.), №33 (Zijm), №36
(Alharthi Workload Char.).
