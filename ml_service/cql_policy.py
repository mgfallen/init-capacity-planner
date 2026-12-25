"""
Настоящий CQL-агент для Блока 7.

ratio = доля доверительного запаса (headroom), которую ОСТАВЛЯЕМ:
    final = base·(1 + ratio·hf)
где hf — рекомендуемый относительный запас поверх базы.

Состояние — ЕДИНЫЙ 4-признаковый формат реальной среды (internal/env):
    [slack, headroom, growth_idx, cpu_util]
Оно же используется при обучении в train_cql (реальные переходы и синтетика).
headroom/growth_idx в запросе фиксируются начальной точкой горизонта, cpu — из
реальной телеметрии микро-теста.

Два источника политики:
  * веса CQL из train_cql.py (ml_service/cql_weights.npz) — предпочтительно;
  * синтетическое обучение по train_cql.build_dataset, если весов ещё нет.
"""

from __future__ import annotations

import os

import numpy as np

from cql import CQLAgent
import train_cql

RATIOS = train_cql.RATIOS             # [1.00, 0.85, 0.70, 0.55] — доля headroom
HEADROOM_FRACTION = train_cql.HEADROOM_FRACTION   # recommended/base − 1
STATE_HEADROOM = train_cql.STATE_HEADROOM
W_SLA_DEFAULT = 18.0
WEIGHTS_PATH = os.environ.get("CQL_WEIGHTS", "ml_service/cql_weights.npz")


def load_weights(path: str) -> list:
    """Читает параметры онлайн-сети из npz (формат train_cql.save_weights)."""
    z = np.load(path)
    params, i = [], 0
    while f"w{i}" in z:
        params.append((z[f"w{i}"], z[f"b{i}"]))
        i += 1
    if not params:
        raise ValueError(f"npz {path} не содержит слоёв w0/b0..")
    return params


def make_state(slack: float, base95: float, cpu_util_percent: float) -> np.ndarray:
    """Формирует 4-признаковое состояние из данных запроса Adjust."""
    return np.array([[slack, STATE_HEADROOM, train_cql.STATE_GROWTH,
                      cpu_util_percent / 100.0]])


class CQLPolicy:
    """Обученная политика: state → доля оставляемого headroom (ratio)."""

    def __init__(self, epochs: int = 1500, seed: int = 0,
                 weights_path: str = WEIGHTS_PATH):
        if os.path.exists(weights_path):
            self.agent = CQLAgent(state_dim=train_cql.STATE_DIM,
                                  n_actions=len(RATIOS), alpha=0.2, gamma=0.99,
                                  lr=1e-3, seed=seed)
            self.agent.online = load_weights(weights_path)
            self.agent.target = [(w.copy(), b.copy()) for w, b in self.agent.online]
            self.source = f"weights:{weights_path}"
            print(f"CQLPolicy: загружены веса из {weights_path}", flush=True)
        else:
            S, A, R = train_cql.build_dataset(n_scen_per_cell=16, seed=0)
            n = S.shape[0]
            self.agent = CQLAgent(state_dim=train_cql.STATE_DIM,
                                  n_actions=len(RATIOS), alpha=0.2, gamma=0.99,
                                  lr=1e-3, seed=seed)
            rng = np.random.default_rng(1)
            for ep in range(epochs):
                idx = rng.choice(n, 256)
                self.agent.train_step(S[idx], A[idx], R[idx], S[idx], np.ones(256))
            self.source = "synthetic-train"
            print(f"CQLPolicy: весов нет, синтетическое обучение ({epochs} эпох)",
                  flush=True)

    def choose_ratio(self, slack: float, base95: float,
                     cpu_util_percent: float) -> float:
        s = make_state(slack, base95, cpu_util_percent)
        q = self.agent.online_q(s)[0]
        idx = int(np.argmax(q))
        return float(RATIOS[idx])
