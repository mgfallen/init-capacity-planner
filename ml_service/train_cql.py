"""Обучение CQL на переходах и сохранение весов модели."""

from __future__ import annotations

import argparse
import json
import math
import os
import sys
import time

import numpy as np

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from cql import CQLAgent  # noqa: E402


# Модельная среда (заменитель живых микропроб)
BASE_F = 404.0   # кластерная база, vCPU (пример: examples/capacity-spec.yaml)
REC_F = 471.0    # верх 90% ДИ (без сжатия)
MARGIN = REC_F - BASE_F


def p95_ms(final, base95=80.0, expo=1.6, base=BASE_F, rec=REC_F):
    return base95 * (rec / final) ** expo


def breach_prob(final, z_up=1.0, base=BASE_F, rec=REC_F):
    # P(истинная потребность > final), D ~ N(base, std), верх ДИ на z_up*std.
    std = (rec - base) / z_up
    x = (final - base) / (std * math.sqrt(2.0))
    return 0.5 * (1.0 - math.erf(x))


def compute_reward(final, target, w_sla, base95, base=BASE_F, rec=REC_F):
    p95 = p95_ms(final, base95, base=base, rec=rec)
    sla_pen = w_sla * breach_prob(final, base=base, rec=rec)  # риск недорезервирования
    if p95 > target:                              # детерминированное нарушение SLA
        sla_pen += 15.0
    excess = (final / base - 1.0) * 100.0
    return 10.0 - 0.5 * excess - sla_pen


RATIOS = np.array([1.00, 0.85, 0.70, 0.55])
ACTION_CNT = len(RATIOS)

# Состояние: [slack, headroom, growth_idx, cpu_util].
HEADROOM_FRACTION = 1.645 * 0.10        # recommended/base − 1 (cv=0.10, cl=0.90)
STATE_HEADROOM = HEADROOM_FRACTION
STATE_GROWTH = 1.0
STATE_CPU = 0.6
STATE_DIM = 4


# Загрузка реальных переходов из Go-оркестратора (multi-step среды)
def load_transitions(path="ml_service/offline_dataset.json"):
    """Загружает переходы из JSON или JSONL."""
    if not os.path.exists(path):
        return None, "нет файла %s" % path
    trans = []
    with open(path, "r", encoding="utf-8") as f:
        if path.endswith(".jsonl"):
            for line in f:
                line = line.strip()
                if line:
                    trans.append(json.loads(line))
        else:
            data = json.load(f)
            trans = data.get("transitions", [])
    if not trans:
        return None, "файл %s пуст" % path
    S, A, R, Sn, D, M = [], [], [], [], [], []
    for t in trans:
        S.append(_features(t.get("state")))
        A.append(t["action"])
        R.append(t["reward"])
        Sn.append(_features(t.get("next_state") or t.get("next") or t.get("state")))
        D.append(1.0 if t.get("done") else 0.0)
        M.append(t.get("month", 0))  # месяц внутри эпизода (1-based), 0 — неизвестен
    return (np.array(S, dtype=float), np.array(A, dtype=int),
            np.array(R, dtype=float), np.array(Sn, dtype=float),
            np.array(D, dtype=float), np.array(M, dtype=int)), f"{len(trans)} переходов"


def _features(value):
    """Принимает state как список (JSONL сервиса) или как dict (Go-датасет)."""
    if isinstance(value, dict):
        return [value["slack"], value["headroom"], value["growth_idx"], value["cpu_util"]]
    return list(value)


def train_offline(S, A, R, Sn, done, epochs=1500, batch=256, seed=0,
                  val_fraction=0.15, test_fraction=0.15):
    """Обучает CQL с train/val/test-разделением."""
    n = S.shape[0]
    rng = np.random.default_rng(seed)
    order = rng.permutation(n)
    n_test = int(n * test_fraction)
    n_val = int(n * val_fraction)
    test_idx = order[:n_test]
    val_idx = order[n_test:n_test + n_val]
    train_idx = order[n_test + n_val:]
    if len(train_idx) == 0:
        train_idx = order

    agent = CQLAgent(state_dim=S.shape[1], n_actions=ACTION_CNT, alpha=0.2,
                     gamma=0.99, lr=1e-3, seed=seed)
    train_rng = np.random.default_rng(seed + 1)
    for ep in range(epochs):
        idx = train_rng.choice(train_idx, min(batch, len(train_idx)))
        _, td_, reg_ = agent.train_step(S[idx], A[idx], R[idx], Sn[idx], done[idx])
        if ep % 300 == 299:
            print(f"  epoch {ep + 1}: td={td_:.4f} reg={reg_:.4f}")

    print(f"  split: train={len(train_idx)} val={len(val_idx)} test={len(test_idx)}")
    if len(val_idx):
        print(f"  val agreement: {validate_offline(agent, S[val_idx], A[val_idx], R[val_idx]) * 100:.1f}%")
    if len(test_idx):
        print(f"  test agreement: {validate_offline(agent, S[test_idx], A[test_idx], R[test_idx]) * 100:.1f}%")
    return agent


def predict_and_log_real(agent):
    """Печатает пример решения CQL."""
    target, base95 = 100.0, 80.0
    hf = 1.645 * 0.10
    slack = (target - base95) / target
    s = np.array([[slack, hf, 1.0, 0.6]])
    idx, ratio, q = agent.act(s, RATIOS)

    final_vcpu = int(round(BASE_F * (1 + ratio * hf)))
    final_ram = int(round(base_ram_ * (1 + ratio * hf)))
    final_disk = int(round(base_disk_ * (1 + ratio * hf)))
    opf_done = (final_vcpu / BASE_F - 1.0)
    return {
        "state_features": [slack, hf, 1.0, 0.6],
        "chosen_ratio": ratio,
        "q_values": [round(float(x), 3) for x in q],
        "base_vcpu": int(BASE_F),
        "final_vcpu": final_vcpu,
        "final_ram_mb": final_ram,
        "final_disk_gb": final_disk,
        "opf": round(opf_done, 4),
        "note": "обучен на реальном офлайн-датасете (multi-step среда, done=учтён)",
    }


base_ram_, base_disk_ = 55464.0, 27896.0  # GB/MB база примера (кластер, горизонт)


def validate_offline(agent, S, A, R):
    """argmax Q против лучшего действия по средней эмпирической награде."""
    uq, inv = np.unique(S, axis=0, return_inverse=True)
    best = np.zeros((len(uq), 1), dtype=int)
    n_rows = S.shape[0]
    # средняя награда каждого действия в каждом уникальном состоянии
    for u in range(len(uq)):
        mask = inv == u
        agg = {}
        for j in np.nonzero(mask)[0]:
            agg.setdefault(A[j], []).append(R[j])
        best[u] = max(agg, key=lambda k: float(np.mean(agg[k])))
    q_mat = np.array([agent.online_q(s[None, :])[0] for s in uq])
    ag_idx = np.argmax(q_mat, axis=1)
    match = int((ag_idx == best.ravel()).sum())
    return match / len(uq)


def save_weights(agent, path, metadata=None):
    """Сохраняет параметры онлайн-сети CQL и метаданные модели в npz."""
    d = {}
    for i, (w, b) in enumerate(agent.online):
        d[f"w{i}"] = w
        d[f"b{i}"] = b
    meta = {
        "state_schema": "v1",
        "state_dim": STATE_DIM,
        "action_ratios": RATIOS.tolist(),
        "headroom_fraction": HEADROOM_FRACTION,
        "algorithm": "conservative-q-learning",
        "created_at": time.time(),
    }
    if metadata:
        meta.update(metadata)
    d["meta"] = np.array(json.dumps(meta, ensure_ascii=False))
    np.savez(path, **d)
    print(f"веса CQL сохранены: {path} (слоёв={len(agent.online)})")


def monthly_policy(agent, S, M):
    """Строит политику по месяцам."""
    rows = []
    for m in np.unique(M):
        s_mean = S[M == m].mean(axis=0)
        q = agent.online_q(s_mean[None, :])[0]
        idx = int(np.argmax(q))
        rows.append({
            "month": int(m),
            "growth_idx": round(float(s_mean[2]), 3),
            "cpu_util": round(float(s_mean[3]), 3),
            "action": idx,
            "ratio": float(RATIOS[idx]),
            "q_values": [round(float(x), 3) for x in q],
        })
    return rows


def build_dataset(n_scen_per_cell=16, seed=0, base=BASE_F, rec=REC_F,
                  headroom=STATE_HEADROOM, cpu=STATE_CPU):
    """Строит синтетический датасет для cold-start."""
    rng = np.random.default_rng(seed)
    S, A, R = [], [], []
    margin = rec - base
    w_range = [4.0, 10.0, 18.0, 28.0, 40.0]
    for w_sla in w_range:
        for base95 in np.linspace(75, 95, 5):
            for target in np.linspace(base95 + 5, base95 + 55, 7):
                for _ in range(n_scen_per_cell):
                    slack = (target - base95) / target
                    s = np.array([slack, headroom, STATE_GROWTH, cpu])
                    for a_idx in range(len(RATIOS)):
                        final = base + RATIOS[a_idx] * margin
                        r = compute_reward(final, target, w_sla, base95,
                                           base=base, rec=rec)
                        S.append(s); A.append(a_idx); R.append(r)
    return np.array(S), np.array(A), np.array(R)


# Обучение
def train(S, A, R, epochs=1500, batch=256, seed=0):
    agent = CQLAgent(state_dim=STATE_DIM, n_actions=len(RATIOS), alpha=0.2,
                     gamma=0.99, lr=1e-3, seed=seed)
    n = S.shape[0]
    rng = np.random.default_rng(seed + 1)
    for ep in range(epochs):
        idx = rng.choice(n, batch)
        _, td_, reg_ = agent.train_step(S[idx], A[idx], R[idx], S[idx], np.ones(batch))
        if ep % 300 == 299:
            print(f"  epoch {ep+1}: td={td_:.4f} reg={reg_:.4f}")
    return agent


# Предсказание для примера и логирование
def predict_and_log(agent):
    # Состояние примера: target=100, base95=80 (upscaled), цена отказа по умолчанию.
    target, base95, w_sla = 100.0, 80.0, 18.0
    slack = (target - base95) / target
    s = np.array([[slack, STATE_HEADROOM, STATE_GROWTH, STATE_CPU]])
    idx, ratio, q = agent.act(s, RATIOS)

    final_vcpu = int(round(BASE_F + ratio * MARGIN))
    # RAM / диск: та же доля доверительного запаса (headroom) поверх базы.
    base_ram, rec_ram = 55464.0, 64584.0     # МБ (кластер, горизонт)
    base_disk, rec_disk = 27896.0, 32488.0   # ГБ (кластер, горизонт)
    final_ram = int(round(base_ram + ratio * (rec_ram - base_ram)))
    final_disk = int(round(base_disk + ratio * (rec_disk - base_disk)))

    opf_rec = (REC_F / BASE_F - 1.0)
    opf_fin = (final_vcpu / BASE_F - 1.0)

    log = {
        "state_slack_ratio": round(slack, 3),
        "state_w_sla": w_sla,
        "state_base95_ms": base95,
        "chosen_ratio": ratio,
        "q_values": [round(float(x), 3) for x in q],
        "base_vcpu": int(BASE_F),
        "recommended_vcpu": int(REC_F),
        "final_vcpu": final_vcpu,
        "final_ram_mb": final_ram,
        "final_disk_gb": final_disk,
        "opf_before_cql": round(opf_rec, 4),
        "opf_after_cql": round(opf_fin, 4),
        "opf_reduction_pct": round((1 - opf_fin / opf_rec) * 100, 1),
        "reward": round(float(compute_reward(final_vcpu, target, w_sla, base95)), 3),
        "note": "модельная генерация микропроб (Docker в песочнице недоступен)",
    }
    return log


def main():
    rng = np.random.default_rng(0)
    parser = argparse.ArgumentParser(description="CQL: обучение на офлайн-датасете")
    parser.add_argument("--weights", default="ml_service/cql_weights.npz",
                        help="куда сохранять веса онлайн-сети ('' — не сохранять)")
    parser.add_argument("--online", default="ml_service/online_dataset.jsonl",
                        help="JSONL с переходами, накопленными gRPC-сервисом")
    args = parser.parse_args()
    weights_path = args.weights if args.weights else None

    offline, info = load_transitions()
    online, online_info = load_transitions(args.online)
    if offline is not None and online is not None:
        S = np.concatenate([offline[0], online[0]])
        A = np.concatenate([offline[1], online[1]])
        R = np.concatenate([offline[2], online[2]])
        Sn = np.concatenate([offline[3], online[3]])
        D = np.concatenate([offline[4], online[4]])
        M = np.concatenate([offline[5], online[5]])
        offline = (S, A, R, Sn, D, M)
        info = f"{info} + online {online_info}"
    elif online is not None:
        offline = online
        info = f"online {online_info}"
    if offline is not None:
        S, A, R, Sn, D, M = offline
        print(f"[offline] датасет реальных переходов: {info}, "
              f"признаков = {S.shape[1]}, действий = {ACTION_CNT}")
        print("[offline] обучение CQL на многошаговых переходах (done учитывается)...")
        agent = train_offline(S, A, R, Sn, D)
        uq, inv = np.unique(S, axis=0, return_inverse=True)
        match = validate_offline(agent, S, A, R)
        print(f"[offline] валидация (argmax Q vs эмпирически лучший action): "
              f"{match * 100:.1f}% на {len(uq)} уникальных состояниях")
        if np.any(M > 0):
            print("\n=== ПОЛИТИКА ПО МЕСЯЦАМ (argmax Q по среднему состоянию) ===")
            print("месяц  growth_idx  cpu_util  action  ratio  q_values")
            for row in monthly_policy(agent, S, M):
                print(f"{row['month']:<6} {row['growth_idx']:<11.3f} "
                      f"{row['cpu_util']:<9.3f} {row['action']:<7} "
                      f"{row['ratio']:<7.2f} {row['q_values']}")
        print("\n=== ВЕКТОР ПРЕДСКАЗАНИЯ (CQL по реальному датасету) ===")
        log = predict_and_log_real(agent)
        print(json.dumps(log, ensure_ascii=False, indent=2))
        with open("ml_service/prediction_log.json", "w") as f:
            json.dump(log, f, ensure_ascii=False, indent=2)
        print("\nсохранено в ml_service/prediction_log.json")
        if weights_path:
            save_weights(agent, weights_path)
        return

    print(f"[fallback] офлайн-датасет недоступен: {info}; синтетическая генерация")
    S, A, R = build_dataset()
    print(f"датасет: {len(S)} переходов, признаков состояния = {S.shape[1]}, "
          f"действий = {len(RATIOS)}")
    print("действия (доля доверительного запаса):", RATIOS.tolist())
    print("обучение CQL (alpha=1.0, target-net, Adam)...")
    agent = train(S, A, R)

    # Валидация: argmax Q против лучшего действия по эмпирической награде.
    match = validate_offline(agent, S, A, R)
    print(f"валидация (argmax Q vs эмпирически лучший action): "
          f"{match * 100:.1f}% совпадений")

    print("\n=== ВЕКТОР ПРЕДСКАЗАНИЯ (CQL) ===")
    log = predict_and_log(agent)
    print(json.dumps(log, ensure_ascii=False, indent=2))
    with open("ml_service/prediction_log.json", "w") as f:
        json.dump(log, f, ensure_ascii=False, indent=2)
    print("\nсохранено в ml_service/prediction_log.json")
    if weights_path:
        save_weights(agent, weights_path)


if __name__ == "__main__":
    main()
