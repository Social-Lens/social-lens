"""Statistics for the SocialLens metric pipeline. The game is the unit of analysis.

For each (metric, label, model) cell:
  * value: the mean over games of the per-game value; base: the mean of the per-game chance level or
    baseline; diff = value - base.
  * p_chance: a two-sided bootstrap test over games of diff = 0.
  * half1, half2: the value on the two halves of the seeds.
Model comparisons use the same bootstrap samples of games for every model, so that models that play
in the same games are compared on the same games:
  * vs_rest: a model against the unweighted mean of the other models.
  * pairs: each pair of models.
The Benjamini-Hochberg correction is applied by the caller to the family of tests that it reports.

Uses NumPy when installed (vectorized bootstrap and exact paper RNG compatibility) and automatically
falls back to pure Python 3 standard library when NumPy is not installed.
"""
import itertools
import math
import random
import warnings

try:
    import numpy as np
    HAS_NUMPY = True
except ImportError:
    np = None
    HAS_NUMPY = False

import common

B = 10000
NAN = float('nan')


def is_nan(x):
    return x is None or (isinstance(x, float) and math.isnan(x))


def _percentile_py(vals, q):
    s = sorted(v for v in vals if not is_nan(v))
    if not s:
        return NAN
    k = (len(s) - 1) * q / 100.0
    lo = int(math.floor(k))
    hi = min(lo + 1, len(s) - 1)
    return s[lo] + (s[hi] - s[lo]) * (k - lo)


def _pearson_py(a, b):
    n = len(a)
    if n < 2:
        return NAN
    ma = sum(a) / n
    mb = sum(b) / n
    da = [x - ma for x in a]
    db = [y - mb for y in b]
    sa = math.sqrt(sum(x * x for x in da))
    sb = math.sqrt(sum(y * y for y in db))
    if sa == 0.0 or sb == 0.0:
        return NAN
    return sum(x * y for x, y in zip(da, db)) / (sa * sb)


def ols_solve(X_rows, y_vals):
    """Ordinary least squares beta = argmin ||X beta - y||_2. Uses NumPy if installed, else pure Python."""
    if HAS_NUMPY:
        X = np.asarray(X_rows, float)
        y = np.asarray(y_vals, float)
        return [float(v) for v in np.linalg.lstsq(X, y, rcond=None)[0]]
    p = len(X_rows[0])
    # Form normal equations (X^T X + eps I) beta = X^T y with tiny ridge only if singular
    xtx = [[0.0] * p for _ in range(p)]
    xty = [0.0] * p
    for row, yv in zip(X_rows, y_vals):
        for i in range(p):
            ri = row[i]
            if ri == 0.0:
                continue
            xty[i] += ri * yv
            for j in range(i, p):
                xtx[i][j] += ri * row[j]
    for i in range(p):
        for j in range(i):
            xtx[i][j] = xtx[j][i]
    return _solve_linear(xtx, xty)


def _solve_linear(A, b):
    n = len(b)
    # Try exact Gaussian elimination with partial pivoting; fall back to tiny ridge if rank-deficient.
    for eps in (0.0, 1e-10, 1e-8, 1e-6):
        M = [A[i][:] + [b[i]] for i in range(n)]
        if eps:
            for i in range(n):
                M[i][i] += eps
        ok = True
        for col in range(n):
            piv = max(range(col, n), key=lambda r: abs(M[r][col]))
            if abs(M[piv][col]) < 1e-12:
                ok = False
                break
            if piv != col:
                M[col], M[piv] = M[piv], M[col]
            pv = M[col][col]
            for j in range(col, n + 1):
                M[col][j] /= pv
            for r in range(n):
                if r == col:
                    continue
                f = M[r][col]
                if f != 0.0:
                    for j in range(col, n + 1):
                        M[r][j] -= f * M[col][j]
        if ok:
            return [M[i][n] for i in range(n)]
    return [0.0] * n


class Stats:
    def __init__(self, acc, games, seed=7, boot=None):
        self.games = games
        self.gid = [g.id for g in games]
        self.col = {gid: k for k, gid in enumerate(self.gid)}
        self.boot = B if boot is None else int(boot)
        G = len(self.gid)
        order = sorted(range(G), key=lambda k: games[k].index)
        half1_set = set(order[:G // 2])

        if HAS_NUMPY:
            rng = np.random.default_rng(seed)
            self.rng = rng
            self.W = np.zeros((self.boot, G))
            if G > 0 and self.boot > 0:
                draws = rng.integers(0, G, size=(self.boot, G))
                for b in range(self.boot):
                    self.W[b] = np.bincount(draws[b], minlength=G)
            self.half1 = np.zeros(G, bool)
            self.half1[order[:G // 2]] = True
            self.v, self.b, self.n = {}, {}, {}
            for key, per in acc.cells.items():
                v = np.full(G, np.nan)
                b = np.full(G, np.nan)
                n = np.zeros(G)
                for gid, (sv, sb, nv, nb) in per.items():
                    if gid not in self.col:
                        continue
                    k = self.col[gid]
                    if nv:
                        v[k] = sv / nv
                        n[k] = nv
                    if nb:
                        b[k] = sb / nb
                self.v[key], self.b[key], self.n[key] = v, b, n
        else:
            self._py_rng = random.Random(seed)
            self.W = []
            if G > 0 and self.boot > 0:
                for _ in range(self.boot):
                    w = [0] * G
                    for _ in range(G):
                        w[self._py_rng.randrange(G)] += 1
                    self.W.append(w)
            self.half1 = [k in half1_set for k in range(G)]
            self.v, self.b, self.n = {}, {}, {}
            for key, per in acc.cells.items():
                v = [NAN] * G
                b = [NAN] * G
                n = [0.0] * G
                for gid, (sv, sb, nv, nb) in per.items():
                    if gid not in self.col:
                        continue
                    k = self.col[gid]
                    if nv:
                        v[k] = sv / nv
                        n[k] = float(nv)
                    if nb:
                        b[k] = sb / nb
                self.v[key], self.b[key], self.n[key] = v, b, n

        self.sums = {key: (sum(c[0] for c in per.values()), sum(c[2] for c in per.values()))
                     for key, per in acc.cells.items()}

    # ---- bootstrap of a mean over games ----
    def boot_mean(self, x):
        if HAS_NUMPY:
            pres = ~np.isnan(x)
            x0 = np.where(pres, x, 0.0)
            den = self.W @ pres.astype(float)
            with np.errstate(invalid='ignore', divide='ignore'):
                return (self.W @ x0) / den
        pres_idx = [(k, xv) for k, xv in enumerate(x) if not is_nan(xv)]
        out = []
        for w in self.W:
            num = 0.0
            den = 0
            for k, xv in pres_idx:
                wk = w[k]
                if wk:
                    num += wk * xv
                    den += wk
            out.append(num / den if den else NAN)
        return out

    @staticmethod
    def p_two_sided(d):
        if HAS_NUMPY:
            d = d[~np.isnan(d)]
            if d.size == 0:
                return NAN
            p = 2 * min((d <= 0).mean(), (d >= 0).mean())
            return float(min(1.0, max(p, 1.0 / d.size)))
        vals = [v for v in d if not is_nan(v)]
        if not vals:
            return NAN
        n = len(vals)
        le = sum(1 for v in vals if v <= 0.0) / n
        ge = sum(1 for v in vals if v >= 0.0) / n
        p = 2.0 * min(le, ge)
        return float(min(1.0, max(p, 1.0 / n)))

    def cell(self, key):
        v, b, n = self.v[key], self.b[key], self.n[key]
        if HAS_NUMPY:
            pres = ~np.isnan(v)
            out = dict(metric=key[0], label=key[1], model=key[2], games=int(pres.sum()), n_obs=int(n.sum()))
            if not pres.any():
                return None
            sv, sn = self.sums[key]
            out['value'] = float(np.nanmean(v))
            out['pooled'] = sv / sn if sn else None
            bm = self.boot_mean(v)
            if (~np.isnan(bm)).any():
                out['lo'], out['hi'] = (float(x) for x in np.nanpercentile(bm, [2.5, 97.5]))
            else:
                out['lo'] = out['hi'] = None
            out['half1'] = float(np.nanmean(v[self.half1])) if (pres & self.half1).any() else None
            out['half2'] = float(np.nanmean(v[~self.half1])) if (pres & ~self.half1).any() else None
            if (~np.isnan(b)).any():
                d = v - b
                out['base'] = float(np.nanmean(b))
                out['diff'] = float(np.nanmean(d))
                out['p_chance'] = self.p_two_sided(self.boot_mean(d))
            else:
                out['base'] = out['diff'] = out['p_chance'] = None
            return out

        pres_v = [xv for xv in v if not is_nan(xv)]
        out = dict(metric=key[0], label=key[1], model=key[2], games=len(pres_v), n_obs=int(sum(n)))
        if not pres_v:
            return None
        sv, sn = self.sums[key]
        out['value'] = sum(pres_v) / len(pres_v)
        out['pooled'] = sv / sn if sn else None
        bm = self.boot_mean(v)
        lo = _percentile_py(bm, 2.5)
        hi = _percentile_py(bm, 97.5)
        out['lo'] = None if is_nan(lo) else float(lo)
        out['hi'] = None if is_nan(hi) else float(hi)
        h1 = [xv for xv, f in zip(v, self.half1) if f and not is_nan(xv)]
        h2 = [xv for xv, f in zip(v, self.half1) if not f and not is_nan(xv)]
        out['half1'] = sum(h1) / len(h1) if h1 else None
        out['half2'] = sum(h2) / len(h2) if h2 else None
        pres_b = [xb for xb in b if not is_nan(xb)]
        if pres_b:
            d = [NAN if (is_nan(xv) or is_nan(xb)) else xv - xb for xv, xb in zip(v, b)]
            pres_d = [xd for xd in d if not is_nan(xd)]
            out['base'] = sum(pres_b) / len(pres_b)
            out['diff'] = sum(pres_d) / len(pres_d) if pres_d else None
            out['p_chance'] = self.p_two_sided(self.boot_mean(d)) if pres_d else None
        else:
            out['base'] = out['diff'] = out['p_chance'] = None
        return out

    def cells(self):
        rows = [self.cell(k) for k in sorted(self.v)]
        return [r for r in rows if r]

    # ---- model comparisons ----
    def model_boot(self, metric, label, use_diff=False):
        """Bootstrap means for each model with data: {model: (mean, boot_array, n_games)}."""
        out = {}
        for m in common.MODELS:
            key = (metric, label, m)
            if key not in self.v:
                continue
            if HAS_NUMPY:
                x = self.v[key] - self.b[key] if use_diff else self.v[key]
                cnt = int((~np.isnan(x)).sum())
                if cnt >= 2:
                    out[m] = (float(np.nanmean(x)), self.boot_mean(x), cnt)
            else:
                if use_diff:
                    x = [NAN if (is_nan(a) or is_nan(b)) else a - b for a, b in zip(self.v[key], self.b[key])]
                else:
                    x = self.v[key]
                vals = [xv for xv in x if not is_nan(xv)]
                if len(vals) >= 2:
                    out[m] = (sum(vals) / len(vals), self.boot_mean(x), len(vals))
        return out

    def vs_rest(self, metric, label, use_diff=False):
        mb = self.model_boot(metric, label, use_diff)
        rows = []
        for m in mb:
            others = [o for o in mb if o != m]
            if not others:
                continue
            if HAS_NUMPY:
                with warnings.catch_warnings():
                    warnings.simplefilter('ignore')
                    rest = np.nanmean(np.stack([mb[o][1] for o in others]), axis=0)
                d = mb[m][1] - rest
                est = mb[m][0] - float(np.mean([mb[o][0] for o in others]))
            else:
                d = []
                for bi in range(self.boot):
                    mv = mb[m][1][bi]
                    ov = [mb[o][1][bi] for o in others if not is_nan(mb[o][1][bi])]
                    if is_nan(mv) or not ov:
                        d.append(NAN)
                    else:
                        d.append(mv - sum(ov) / len(ov))
                est = mb[m][0] - sum(mb[o][0] for o in others) / len(others)
            rows.append(dict(metric=metric, label=label, model=m, value=mb[m][0], rest=mb[m][0] - est, diff=est,
                             games=mb[m][2], p=self.p_two_sided(d)))
        return rows

    def pairs(self, metric, label, use_diff=False):
        mb = self.model_boot(metric, label, use_diff)
        rows = []
        for a, b in itertools.combinations([m for m in common.MODELS if m in mb], 2):
            va, vb = self.v[(metric, label, a)], self.v[(metric, label, b)]
            if HAS_NUMPY:
                d = mb[a][1] - mb[b][1]
                gb = int((~np.isnan(va) & ~np.isnan(vb)).sum())
            else:
                d = [NAN if (is_nan(x) or is_nan(y)) else x - y for x, y in zip(mb[a][1], mb[b][1])]
                gb = sum(1 for x, y in zip(va, vb) if not is_nan(x) and not is_nan(y))
            rows.append(dict(metric=metric, label=label, a=a, b=b, diff=mb[a][0] - mb[b][0],
                             games_both=gb, p=self.p_two_sided(d)))
        return rows

    def omnibus(self, metric, label, perms=5000):
        """Permutation test of 'the models do not differ': model labels are shuffled over the per-game values."""
        if HAS_NUMPY:
            vals, labs = [], []
            for k, m in enumerate(common.MODELS):
                key = (metric, label, m)
                if key not in self.v:
                    continue
                x = self.v[key]
                x = x[~np.isnan(x)]
                if x.size:
                    vals.append(x)
                    labs.append(np.full(x.size, k))
            if len(vals) < 2:
                return None
            x, lab = np.concatenate(vals), np.concatenate(labs)
            ks = np.unique(lab)

            def stat(l):
                gm = x.mean()
                return sum((l == k).sum() * (x[l == k].mean() - gm) ** 2 for k in ks)
            obs = stat(lab)
            hits = sum(stat(self.rng.permutation(lab)) >= obs for _ in range(perms))
            return (hits + 1) / (perms + 1)

        vals, labs = [], []
        for k, m in enumerate(common.MODELS):
            key = (metric, label, m)
            if key not in self.v:
                continue
            xs = [xv for xv in self.v[key] if not is_nan(xv)]
            if xs:
                vals.extend(xs)
                labs.extend([k] * len(xs))
        ks = sorted(set(labs))
        if len(ks) < 2:
            return None
        gm = sum(vals) / len(vals)

        def stat_py(l):
            sums = {k: 0.0 for k in ks}
            cnts = {k: 0 for k in ks}
            for xv, lk in zip(vals, l):
                sums[lk] += xv
                cnts[lk] += 1
            return sum(cnts[k] * (sums[k] / cnts[k] - gm) ** 2 for k in ks if cnts[k])

        obs = stat_py(labs)
        hits = 0
        shuf = list(labs)
        for _ in range(perms):
            self._py_rng.shuffle(shuf)
            if stat_py(shuf) >= obs:
                hits += 1
        return (hits + 1) / (perms + 1)

    def reliability(self, metric, label, splits=500):
        """Split-half reliability of the model ranking (Spearman, with the Spearman-Brown correction)."""
        ms = [m for m in common.MODELS if (metric, label, m) in self.v]
        if len(ms) < 4:
            return None
        G = len(self.gid)
        if G < 2:
            return None
        if HAS_NUMPY:
            X = np.stack([self.v[(metric, label, m)] for m in ms])
            rs = []
            for _ in range(splits):
                h = self.rng.permutation(G) < G // 2
                with np.errstate(invalid='ignore'):
                    with warnings.catch_warnings():
                        warnings.simplefilter('ignore')
                        a, b = np.nanmean(X[:, h], axis=1), np.nanmean(X[:, ~h], axis=1)
                if np.isnan(a).any() or np.isnan(b).any():
                    continue
                r = spearman(a, b)
                if not np.isnan(r):
                    rs.append(r)
            if not rs:
                return None
            r = float(np.mean(rs))
            return 2 * r / (1 + r) if r > 0 else r

        rows_m = [self.v[(metric, label, m)] for m in ms]
        idx = list(range(G))
        half = G // 2
        rs = []
        for _ in range(splits):
            self._py_rng.shuffle(idx)
            h1 = idx[:half]
            h2 = idx[half:]
            a, b = [], []
            ok = True
            for vec in rows_m:
                v1 = [vec[i] for i in h1 if not is_nan(vec[i])]
                v2 = [vec[i] for i in h2 if not is_nan(vec[i])]
                if not v1 or not v2:
                    ok = False
                    break
                a.append(sum(v1) / len(v1))
                b.append(sum(v2) / len(v2))
            if not ok:
                continue
            r = spearman(a, b)
            if not is_nan(r):
                rs.append(r)
        if not rs:
            return None
        r = sum(rs) / len(rs)
        return 2 * r / (1 + r) if r > 0 else r


def rank(x):
    if HAS_NUMPY:
        x = np.asarray(x, float)
        order = np.argsort(x, kind='mergesort')
        r = np.empty(len(x))
        r[order] = np.arange(1, len(x) + 1)
        for v in np.unique(x):
            m = x == v
            r[m] = r[m].mean()
        return r
    vals = [float(v) for v in x]
    n = len(vals)
    order = sorted(range(n), key=lambda i: vals[i])
    r = [0.0] * n
    i = 0
    while i < n:
        j = i
        while j + 1 < n and vals[order[j + 1]] == vals[order[i]]:
            j += 1
        avg = (i + j) / 2.0 + 1.0
        for k in range(i, j + 1):
            r[order[k]] = avg
        i = j + 1
    return r


def spearman(a, b):
    if len(a) < 2 or len(a) != len(b):
        return NAN
    if HAS_NUMPY:
        ra, rb = rank(a), rank(b)
        if ra.std() == 0 or rb.std() == 0:
            return NAN
        return float(np.corrcoef(ra, rb)[0, 1])
    return _pearson_py(rank(a), rank(b))


def spearman_exact(a, b, mc_perms=10000, seed=13):
    """Spearman correlation with a two-sided permutation p-value.

    Uses an exact permutation test over all N! permutations when N <= 8, and automatically
    falls back to a deterministic seeded Monte Carlo permutation test (default 10,000 draws)
    when N > 8 to avoid combinatorial blowup.
    """
    r = spearman(a, b)
    if is_nan(r):
        return r, NAN
    n = len(a)
    if n < 2:
        return r, NAN
    if n <= 8:
        if HAS_NUMPY:
            ra, rb = rank(a), rank(b)
            hits = total = 0
            for perm in itertools.permutations(range(n)):
                total += 1
                if abs(np.corrcoef(ra, rb[list(perm)])[0, 1]) >= abs(r) - 1e-12:
                    hits += 1
            return r, hits / total
        ra, rb = rank(a), rank(b)
        hits = total = 0
        for perm in itertools.permutations(range(n)):
            total += 1
            if abs(_pearson_py(ra, [rb[i] for i in perm])) >= abs(r) - 1e-12:
                hits += 1
        return r, hits / total

    # N > 8: deterministic seeded Monte Carlo permutation test
    if HAS_NUMPY:
        ra, rb = rank(a), rank(b)
        ra_c = ra - ra.mean()
        rb_c = rb - rb.mean()
        denom = math.sqrt(float((ra_c @ ra_c) * (rb_c @ rb_c)))
        if denom == 0.0:
            return r, NAN
        rng = np.random.default_rng(seed)
        thresh = abs(r) - 1e-12
        hits = 0
        for _ in range(mc_perms):
            perm = rng.permutation(rb_c)
            if abs(float(ra_c @ perm) / denom) >= thresh:
                hits += 1
        return r, (hits + 1) / (mc_perms + 1)

    ra, rb = rank(a), rank(b)
    ma = sum(ra) / n
    mb = sum(rb) / n
    ra_c = [x - ma for x in ra]
    rb_c = [y - mb for y in rb]
    denom = math.sqrt(sum(x * x for x in ra_c) * sum(y * y for y in rb_c))
    if denom == 0.0:
        return r, NAN
    rng = random.Random(seed)
    thresh = abs(r) - 1e-12
    hits = 0
    perm = list(rb_c)
    for _ in range(mc_perms):
        rng.shuffle(perm)
        dot = sum(x * y for x, y in zip(ra_c, perm))
        if abs(dot / denom) >= thresh:
            hits += 1
    return r, (hits + 1) / (mc_perms + 1)


def bh(pvals, q=0.05):
    """Benjamini-Hochberg: returns (adjusted p-values, reject flags) in the input order."""
    if HAS_NUMPY:
        p = np.asarray(pvals, float)
        ok = ~np.isnan(p)
        adj = np.full(p.shape, np.nan)
        idx = np.where(ok)[0]
        if idx.size:
            order = idx[np.argsort(p[idx])]
            m = idx.size
            ranked = p[order] * m / np.arange(1, m + 1)
            ranked = np.minimum.accumulate(ranked[::-1])[::-1]
            adj[order] = np.minimum(ranked, 1.0)
        return adj, (adj <= q)

    p = [NAN if is_nan(v) else float(v) for v in pvals]
    adj = [NAN] * len(p)
    idx = [i for i, v in enumerate(p) if not is_nan(v)]
    if idx:
        order = sorted(idx, key=lambda i: p[i])
        m = len(order)
        ranked = [p[i] * m / (rank_i + 1) for rank_i, i in enumerate(order)]
        for k in range(m - 2, -1, -1):
            if ranked[k] > ranked[k + 1]:
                ranked[k] = ranked[k + 1]
        for i, v in zip(order, ranked):
            adj[i] = min(v, 1.0)
    reject = [(not is_nan(v) and v <= q) for v in adj]
    return adj, reject
