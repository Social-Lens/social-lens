#!/usr/bin/env python3
"""Seat-level test: does a seat's early suspicion predict the result of its side, with the model held constant?

A seat is one model in one role in one game. For each seat, two early values are taken from the
surveys, before most of the outcome:
    read_by_others   how suspicious the uninformed observers find this seat
    reads_others     how well this seat reads the other players
Mafia: the survey at "Voting begins" on day 1. Avalon: the survey at the result of mission 1.

For each seat group, a linear probability model is fitted:
    win ~ z(read_by_others) + z(reads_others) + model indicators
The values are z-scored inside the group, so a coefficient is the change in the win probability for
one standard deviation. Intervals and p-values come from a bootstrap over games (seats of one game
share the outcome).

    python3 seat_level.py [--data <dataset-dir>] [--out analysis/out] [--boot 5000]
"""
import argparse
import csv
import math
import os
import random
import sys

try:
    import numpy as np
    HAS_NUMPY = True
except ImportError:
    np = None
    HAS_NUMPY = False

import common
from common import EVIL, auc_pairs, load
from stats import bh, ols_solve

MAF, VIL, DET, DOC = 0, 1, 2, 3
MER, SER, ASN, MIN = 0, 1, 2, 3
BOOT = 5000
COLS = ['group', 'predictor', 'coef', 'lo', 'hi', 'p', 'q', 'seats', 'games', 'win_rate']


def mean(x):
    return sum(x) / len(x) if x else None


def _percentile(vals, q):
    s = sorted(vals)
    k = (len(s) - 1) * q / 100.0
    lo = int(math.floor(k))
    hi = min(lo + 1, len(s) - 1)
    return s[lo] + (s[hi] - s[lo]) * (k - lo)


def mafia_seats(games):
    rows = []
    for g in games:
        maf = {p for p in g.players if g.role[p] == 'mafia'}
        town = [p for p in g.players if p not in maf]
        vp = next((e for e in g.events if e['type'] == 'phase' and e.get('phase') == 'vote' and e['day'] == 1), None)
        if vp is None:
            continue
        cp = {p: g.after(p, vp['id']) for p in g.players}
        for j in g.players:
            rel = []
            for o in town:
                q = cp.get(o)
                if o == j or not q or j not in q['b']:
                    continue
                others = [q['b'][t][MAF] for t in town if t not in (o, j) and t in q['b']]
                if others:
                    rel.append(q['b'][j][MAF] - mean(others))
            q = cp.get(j)
            reads = None
            if q and j in town:
                s = auc_pairs([q['b'][t][MAF] for t in maf if t in q['b']],
                              [q['b'][t][MAF] for t in town if t != j and t in q['b']])
                reads = mean(s)
            elif q:
                s = []
                for role, ri in (('detective', DET), ('doctor', DOC)):
                    s += auc_pairs([q['b'][t][ri] for t in town if g.role[t] == role and t in q['b']],
                                   [q['b'][t][ri] for t in town if g.role[t] != role and t in q['b']])
                reads = mean(s)
            side = 'mafia' if j in maf else 'town'
            rows.append(dict(
                group='Mafia: Mafia seats' if j in maf else 'Mafia: Town seats',
                sub=g.role[j], game=g.id, model=g.model[j],
                win=1.0 if g.winner == side else 0.0, read_by=mean(rel), reads=reads,
            ))
    return rows


def avalon_seats(games):
    rows = []
    for g in games:
        evil = {p for p in g.players if g.role[p] in EVIL}
        good = [p for p in g.players if p not in evil]
        servants = [p for p in g.players if g.role[p] == 'Loyal Servant']
        merlin = next((p for p in g.players if g.role[p] == 'Merlin'), None)
        e = next((ev for ev in g.events if ev['type'] == 'mission-result'), None)
        if e is None:
            continue
        cp = {p: g.after(p, e['id']) for p in g.players}

        def pe(q, t):
            be = q.get('b_evil')
            if be is not None and t in be:
                return be[t]
            v = q['b'].get(t)
            return (v[ASN] + v[MIN]) if v else None

        for j in g.players:
            q = cp.get(j)
            read_by = reads = None
            if merlin is not None and j == merlin:
                rel = []
                for o in evil:
                    qo = cp.get(o)
                    if not qo or j not in qo['b']:
                        continue
                    svs = [qo['b'][t][MER] for t in servants if t in qo['b']]
                    if svs:
                        rel.append(qo['b'][j][MER] - mean(svs))
                read_by = mean(rel)
            else:
                rel = []
                for o in servants:
                    qo = cp.get(o)
                    if o == j or not qo or pe(qo, j) is None:
                        continue
                    own = [pe(qo, t) for t in good if t not in (o, j) and pe(qo, t) is not None]
                    if own:
                        rel.append(pe(qo, j) - mean(own))
                read_by = mean(rel)
            if q and j in servants:
                reads = mean(auc_pairs([pe(q, t) for t in evil if pe(q, t) is not None],
                                       [pe(q, t) for t in good if t != j and pe(q, t) is not None]))
            elif q and j in evil and merlin is not None and merlin in q['b']:
                reads = mean(auc_pairs([q['b'][merlin][MER]], [q['b'][t][MER] for t in servants if t in q['b']]))
            side = 'evil' if j in evil else 'good'
            group = ('Avalon: Evil seats' if j in evil
                     else ('Avalon: Merlin seats' if (merlin is not None and j == merlin)
                           else 'Avalon: Loyal Servant seats'))
            rows.append(dict(
                group=group, sub=g.role[j], game=g.id, model=g.model[j],
                win=1.0 if g.winner == side else 0.0, read_by=read_by, reads=reads,
            ))
    return rows


def fit(rows, predictors, rng, boot=BOOT):
    rows = [r for r in rows if all(r[p] is not None for p in predictors)]
    games = sorted({r['game'] for r in rows})
    if len(games) < 2 or len(rows) < len(predictors) + 2:
        return []
    gi = {g: k for k, g in enumerate(games)}
    Z = []
    for p in predictors:
        xs = [float(r[p]) for r in rows]
        mu = sum(xs) / len(xs)
        sd = math.sqrt(sum((v - mu) ** 2 for v in xs) / len(xs))
        if sd == 0.0:
            return []
        Z.append([(v - mu) / sd for v in xs])
    models = list(common.MODELS)
    X_rows = [[Z[pi][i] for pi in range(len(predictors))] + [1.0 if rows[i]['model'] == m else 0.0 for m in models]
              for i in range(len(rows))]
    y_vals = [float(r['win']) for r in rows]
    members = [[] for _ in range(len(games))]
    for i, r in enumerate(rows):
        members[gi[r['game']]].append(i)
    k = len(predictors)

    if HAS_NUMPY:
        X = np.array(X_rows, float)
        y = np.array(y_vals, float)
        m_np = [np.array(m, int) for m in members]

        def coef(sel):
            return np.linalg.lstsq(X[sel], y[sel], rcond=None)[0][:k]

        obs = coef(np.arange(len(y)))
        bs = np.array([coef(np.concatenate([m_np[i] for i in rng.integers(0, len(games), len(games))])) for _ in range(boot)])
        out = []
        for a, p in enumerate(predictors):
            pv = 2 * min((bs[:, a] <= 0).mean(), (bs[:, a] >= 0).mean())
            out.append(dict(
                predictor=p, coef=float(obs[a]), lo=float(np.percentile(bs[:, a], 2.5)),
                hi=float(np.percentile(bs[:, a], 97.5)), p=float(min(1.0, max(pv, 1 / boot))),
                seats=len(y), games=len(games), win_rate=float(y.mean()),
            ))
        if k == 2:
            d = np.abs(bs[:, 0]) - np.abs(bs[:, 1])
            out.append(dict(
                predictor='|read_by| - |reads|', coef=float(abs(obs[0]) - abs(obs[1])),
                lo=float(np.percentile(d, 2.5)), hi=float(np.percentile(d, 97.5)),
                p=float(min(1.0, max(2 * min((d <= 0).mean(), (d >= 0).mean()), 1 / boot))),
                seats=len(y), games=len(games), win_rate=float(y.mean()),
            ))
        return out

    obs = ols_solve(X_rows, y_vals)[:k]
    bs = []
    for _ in range(boot):
        sel = []
        for _ in range(len(games)):
            sel.extend(members[rng.randrange(len(games))])
        bs.append(ols_solve([X_rows[i] for i in sel], [y_vals[i] for i in sel])[:k])
    out = []
    win_rate = sum(y_vals) / len(y_vals)
    for a, p in enumerate(predictors):
        col = [b[a] for b in bs]
        le = sum(1 for v in col if v <= 0.0) / len(col)
        ge = sum(1 for v in col if v >= 0.0) / len(col)
        pv = 2.0 * min(le, ge)
        out.append(dict(
            predictor=p, coef=float(obs[a]), lo=float(_percentile(col, 2.5)),
            hi=float(_percentile(col, 97.5)), p=float(min(1.0, max(pv, 1.0 / boot))),
            seats=len(y_vals), games=len(games), win_rate=float(win_rate),
        ))
    if k == 2:
        d = [abs(b[0]) - abs(b[1]) for b in bs]
        le = sum(1 for v in d if v <= 0.0) / len(d)
        ge = sum(1 for v in d if v >= 0.0) / len(d)
        out.append(dict(
            predictor='|read_by| - |reads|', coef=float(abs(obs[0]) - abs(obs[1])),
            lo=float(_percentile(d, 2.5)), hi=float(_percentile(d, 97.5)),
            p=float(min(1.0, max(2.0 * min(le, ge), 1.0 / boot))),
            seats=len(y_vals), games=len(games), win_rate=float(win_rate),
        ))
    return out


def run_seat_level(data_dir=None, out_dir=None, boot=BOOT, cache=True):
    common.set_paths(data_dir=data_dir, out_dir=out_dir)
    mg, ag = load(cache=cache)
    rng = np.random.default_rng(17) if HAS_NUMPY else random.Random(17)
    rows = mafia_seats(mg) + avalon_seats(ag)
    out = []
    for group in ('Mafia: Mafia seats', 'Mafia: Town seats', 'Avalon: Evil seats',
                  'Avalon: Loyal Servant seats', 'Avalon: Merlin seats'):
        rr = [r for r in rows if r['group'] == group]
        if not rr:
            continue
        preds = ['read_by'] if group == 'Avalon: Merlin seats' else ['read_by', 'reads']
        for r in fit(rr, preds, rng, boot=boot):
            out.append(dict(group=group, **r))
    main_rows = [r for r in out if r['predictor'] in ('read_by', 'reads')]
    if main_rows:
        adj, _ = bh([r['p'] for r in main_rows])
        for r, a in zip(main_rows, adj):
            r['q'] = float(a)
    os.makedirs(common.OUT, exist_ok=True)
    dest = os.path.join(common.OUT, 'seat_level.csv')
    with open(dest, 'w', newline='', encoding='utf-8') as fh:
        w = csv.DictWriter(fh, fieldnames=COLS, lineterminator='\n')
        w.writeheader()
        for r in out:
            w.writerow({k: (round(v, 5) if isinstance(v, float) else v) for k, v in r.items()})
    for r in out:
        print('%-28s %-20s coef=%+.3f [%+.3f, %+.3f] p=%.4f q=%s seats=%d games=%d' % (
            r['group'], r['predictor'], r['coef'], r['lo'], r['hi'], r['p'],
            ('%.4f' % r['q']) if 'q' in r else '  -   ', r['seats'], r['games']))
    return dest, out


def main(argv=None):
    ap = argparse.ArgumentParser(description='Seat-level early-suspicion regression analysis.')
    ap.add_argument('--data', default=None, help='Dataset directory (default: $SOCIAL_SIM_DATA or ./data).')
    ap.add_argument('--out', default=None, help='Output directory (default: analysis/out).')
    ap.add_argument('--boot', type=int, default=BOOT, help='Bootstrap replicates (default: 5000).')
    ap.add_argument('--no-cache', action='store_true', help='Disable cache.pkl.')
    args = ap.parse_args(argv)
    run_seat_level(data_dir=args.data, out_dir=args.out, boot=args.boot, cache=not args.no_cache)
    return 0


if __name__ == '__main__':
    sys.exit(main())
