"""CQL-агент: MLP Q-функция, CQL-объектив, target-сеть и Adam."""

from __future__ import annotations

import numpy as np


def init_mlp(sizes: list[int], seed: int = 0):
    rng = np.random.default_rng(seed)
    params = []
    for i in range(len(sizes) - 1):
        w = rng.standard_normal((sizes[i + 1], sizes[i])) * np.sqrt(2.0 / sizes[i])
        params.append((w, np.zeros(sizes[i + 1])))
    return params


def relu(x):
    return np.maximum(0.0, x)


def mlp_forward(x, params):
    """x: (N, in) -> (out=1,), returns (out, activations)."""
    # Подавляем ложные floating warnings macOS BLAS.
    with np.errstate(all="ignore"):
        acts = [x]
        a = x
        for w, b in params[:-1]:
            a = relu(a @ w.T + b)
            acts.append(a)
        w, b = params[-1]
        return a @ w.T + b, acts


def mlp_backward(dout, x, params, acts):
    """Обратное распространение: dout (N, out) -> градиенты (param-список (dw,db))."""
    with np.errstate(all="ignore"):
        grads = [None] * len(params)
        w, b = params[-1]
        a = acts[-1]
        grads[-1] = (dout.T @ a, dout.sum(0))
        grad = dout @ w  # (N, hidden)
        for i in range(len(params) - 2, -1, -1):
            w, b = params[i]
            g_act = grad * (acts[i + 1] > 0)  # ReLU'
            grads[i] = (g_act.T @ acts[i], g_act.sum(0))
            grad = g_act @ w
    return grads


def build_X(S, A_onehot):
    """Конкатенация признаков состояния и one-hot действия: (N, f+nA)."""
    return np.concatenate([S, A_onehot], axis=1)


def stable_logsumexp(Q, axis=-1):
    m = Q.max(axis=axis, keepdims=True)
    return m + np.log(np.exp(Q - m).sum(axis=axis, keepdims=True))


class CQLAgent:
    def __init__(self, state_dim: int, n_actions: int, hidden=(64, 64),
                 alpha: float = 1.0, gamma: float = 0.99, lr: float = 1e-3,
                 tau: float = 0.01, seed: int = 0):
        self.n_actions = n_actions
        self.alpha = alpha
        self.gamma = gamma
        self.lr = lr
        self.tau = tau
        sizes = [state_dim + n_actions] + list(hidden) + [1]
        self.online = init_mlp(sizes, seed)
        self.target = [ (w.copy(), b.copy()) for w, b in self.online ]
        # Адам-моменты для параметров.
        self._m = [ (np.zeros_like(w), np.zeros_like(b)) for w, b in self.online ]
        self._v = [ (np.zeros_like(w), np.zeros_like(b)) for w, b in self.online ]
        self._t = 0

    def q_matrix(self, S, params):
        n = S.shape[0]
        nA = self.n_actions
        S_all = np.tile(S, (1, nA)).reshape(n * nA, -1)
        A_all = np.repeat(np.eye(nA)[None, :, :], n, axis=0).reshape(n * nA, nA)
        out, _ = mlp_forward(build_X(S_all, A_all), params)
        return out.reshape(n, nA)

    def target_q(self, S):
        return self.q_matrix(S, self.target)

    def online_q(self, S):
        return self.q_matrix(S, self.online)

    # ----- действия.
    def act(self, S, ratios):
        """Выбор действия (коэффициента) по максимуму консервативной Q."""
        q = self.online_q(np.atleast_2d(S))
        idx = int(np.argmax(q[0]))
        return idx, float(ratios[idx]), q[0]

    # ----- CQL: один шаг обучения на мини-батче.
    def train_step(self, S, A_idx, R, S_next, done):
        n = S.shape[0]
        self._t += 1
        with np.errstate(all="ignore"):
            Q = self.online_q(S)                              # (n, nA)
            Q_target = self.target_q(S_next).max(axis=1)      # (n,)
        Q_target = np.clip(Q_target, -1e3, 1e3)
        Q_data = Q[np.arange(n), A_idx]

        y = R + self.gamma * (1.0 - done) * Q_target           # TD-таргет
        y = np.clip(y, -1e3, 1e3)
        td = np.mean((Q_data - y) ** 2)

        # CQL-регуляризатор: logsumexp(Q(s)) - Q(s, a_data).
        lse = stable_logsumexp(Q)[:, 0]
        p = np.exp(np.clip(Q - lse[:, None], -30.0, 0.0))       # softmax (n,nA)
        reg = np.mean(lse - Q_data)
        loss = td + self.alpha * reg

        # Клип Q-градиента защищает от NaN при distribution shift.
        U = (self.alpha / n) * p
        U[np.arange(n), A_idx] += (2.0 / n) * (Q_data - y) - (self.alpha / n)
        U = np.clip(U, -10.0, 10.0)

        # Backprop через общую сеть (все состояния x все действия).
        nA = self.n_actions
        S_all = np.tile(S, (1, nA)).reshape(n * nA, -1)
        A_all = np.repeat(np.eye(nA)[None, :, :], n, axis=0).reshape(n * nA, nA)
        X = build_X(S_all, A_all)
        _, acts = mlp_forward(X, self.online)
        dU = U.reshape(n * nA, 1)
        grads = mlp_backward(dU, X, self.online, acts)
        # Глобальный клип нормы на слой: страхует от редких выбросов.
        clipped = []
        for dw, db in grads:
            norm = float(np.sqrt(np.sum(dw ** 2) + np.sum(db ** 2)))
            scale = 5.0 / norm if norm > 5.0 else 1.0
            clipped.append((dw * scale, db * scale))
        grads = clipped

        corr1 = 1 - 0.9 ** self._t
        corr2 = 1 - 0.999 ** self._t
        for (w, b), (dw, db), (m, vm), (v, vv) in zip(
                self.online, grads, self._m, self._v):
            # веса
            m[:] = 0.9 * m + 0.1 * dw
            v[:] = 0.999 * v + 0.001 * (dw ** 2)
            mh = m / corr1
            vh = v / corr2
            w -= self.lr * mh / (np.sqrt(vh) + 1e-8)
            # смещения (свои моменты)
            vm[:] = 0.9 * vm + 0.1 * db
            vv[:] = 0.999 * vv + 0.001 * (db ** 2)
            mhb = vm / corr1
            vhb = vv / corr2
            b -= self.lr * mhb / (np.sqrt(vhb) + 1e-8)
            # Последний рубеж: параметры обязаны остаться конечными.
            w[:] = np.nan_to_num(w, nan=0.0, posinf=1e3, neginf=-1e3)
            b[:] = np.nan_to_num(b, nan=0.0, posinf=1e3, neginf=-1e3)

        # Плавное обновление target-сети.
        for (tw, tb), (w, b) in zip(self.target, self.online):
            tw[:] = self.tau * w + (1 - self.tau) * tw
            tb[:] = self.tau * b + (1 - self.tau) * tb

        return float(loss), float(td), float(reg)
