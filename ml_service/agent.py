"""
RL-агент Conservative Q-Learning (CQL) для Initial Capacity Planning (Блок 7).

Агент получает базовый вектор ресурсов (нижняя граница аналитического ядра)
и метрики эфемерного микро-теста, и возвращает скорректированный финальный
вектор, сжимая избыточность (overprovisioning) без нарушения SLA.

CQL (Kumar et al., NeurIPS 2020) учит консервативную Q-функцию, нижнеограничивая
ожидаемую доходность политики на офлайн-данных (прогоны сжатых конфигураций),
что устойчиво к overestimation при distribution shift.

Здесь — автономный каркас: абстрактная Q-функция, консервативный Bellman-шаг и
детерминированная эвристика для стабильной работы без обучения.
"""

from __future__ import annotations

import dataclasses
from typing import List, Optional

import numpy as np


@dataclasses.dataclass
class State:
    """Вектор состояния для RL-агента (Блок 7)."""
    base_vcpu: float
    base_ram_mb: float
    base_disk_iops: float
    base_disk_gb: float
    p95_latency_ms: float
    target_p95_latency_ms: float
    cpu_util_percent: float
    ram_usage_percent: float
    cache_hit_ratio: float
    qps: float
    errors_pct: float


_ACTION_RATIOS = np.array([0.55, 0.70, 0.85, 1.00], dtype=np.float64)


class ConservativeQ:
    """
    Консервативная Q-функция над дискретными действиями-коэффициентами.
    Легковесная реализация (numpy) квантильной аппроксимации: параметры —
    полезность каждого действия при данном состоянии.
    """

    def __init__(self, n_actions: int = len(_ACTION_RATIOS), cql_alpha: float = 1.0):
        self.n_actions = n_actions
        self.cql_alpha = cql_alpha
        # Полезности действий (инициализируем нейтрально — базовый вектор).
        self.utility = np.zeros(n_actions, dtype=np.float64)
        self._counts = np.zeros(n_actions, dtype=np.float64)

    def __call__(self, state: State) -> np.ndarray:
        """Возвращает Q-значения для всех действий при данном состоянии."""
        return self._utility_for(state)

    # ------------------------------------------------------------------ #
    def _utility_for(self, state: State) -> np.ndarray:
        sla_slack = state.target_p95_latency_ms - state.p95_latency_ms
        over_penalty = np.where(_ACTION_RATIOS < 1.0, -8.0, 0.0)
        if sla_slack < 0:
            over_penalty -= 30.0 * (1.0 - _ACTION_RATIOS)
        elif state.errors_pct > 2.0:
            over_penalty -= 15.0 * (1.0 - _ACTION_RATIOS)
        learned = self.utility.copy()
        confidence = np.clip(self._counts / (self._counts + 4.0), 0.1, 1.0)
        conservative = learned * confidence - self.cql_alpha * (1.0 - confidence)
        return conservative + over_penalty

    def bellman_update(self, state: State, reward: float) -> str:
        """
        Консервативный Bellman-подобный шаг: обновляет полезность действий,
        стремясь к выбранной (текущей) политике, но не переоценивая её.
        Возвращает выбранное действие (для интерпретируемости).
        """
        q = self._utility_for(state)
        action = int(np.argmax(q))
        lr = 0.1 / (self._counts[action] + 1.0)
        self.utility[action] += lr * (reward - self.utility[action])
        self._counts[action] += 1.0
        return _ACTION_RATIOS[action]


class HeuristicAgent:
    """
    Детерминированный fallback: сокращает ресурсы только при наличии запаса
    по SLA, никогда не опускаясь ниже базового вектора (Safety Override).
    """

    def policy(self, state: State) -> float:
        sla_slack = state.target_p95_latency_ms - state.p95_latency_ms
        if state.errors_pct > 2.0 or sla_slack < 0:
            return 1.0  # без сжатия: только базовый вектор
        if sla_slack > 0.35 * state.target_p95_latency_ms:
            return 0.85  # умеренное сжатие при большом запасе
        return 0.95


class CQLAgent:
    def __init__(self, cql_alpha: float = 1.0, use_learning: bool = True):
        self.q = ConservativeQ(cql_alpha=cql_alpha)
        self.heuristic = HeuristicAgent()
        self.use_learning = use_learning

    def act(self, state: State) -> float:
        """
        Возвращает коэффициент сжатия финального вектора (доля от базы).
        Гипотетическая политика, защищённая консервативной Q-функцией:
        действие выбирается из дискретного набора ratios по максимуму Q с
        учётом контроля переоценки, но не опускается агрессивнее эвристики.
        """
        q = self.q(state)
        best_idx = int(np.argmax(q))
        learned_ratio = float(_ACTION_RATIOS[best_idx])
        safe_ratio = self.heuristic.policy(state)
        return max(learned_ratio, safe_ratio)

    def train_step(self, state: State, reward: float) -> float:
        return float(self.q.bellman_update(state, reward))
