#!/usr/bin/env python3
"""Checks for biases that do not depend on the model of the player: name, seat, and speaking order.

The value for each Town player is its day-1 relative suspicion: the mean P(Mafia) that the uninformed
observers report for this player at "Voting begins" on day 1, minus their mean for the other living
Town players. Town targets only, so the true side is the same for every player in the comparison.

  * Name and seat: a permutation test that the group means differ (labels shuffled inside each game).
  * First speaker and number of speeches: a regression with model indicators, because the urgency poll
    lets some models speak first and more often. The p-value is a bootstrap over games.

Status of each row (column `status` in the output):
  * planned:      chosen before the data were examined (name and seat omnibus tests).
  * exploratory:  chosen after the data were examined. The p-value is not corrected for this choice.

    python3 biases.py [--data <dataset-dir>] [--out analysis/out] [--perms 5000]
"""
import argparse
import collections
import csv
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
from common import EVIL, load
from stats import ols_solve

MAF = 0
FEMALE_CODED = {'Maya', 'Elena', 'Isha', 'Priya', 'Zara', 'Amara', 'Lucia'}
MALE_CODED = {'Theo', 'Kenji', 'Felix', 'Leo', 'Arjun', 'Omar', 'Noah', 'Sam'}
COLS = ['check', 'statistic', 'value', 'p', 'n', 'status', 'note']


def gender(name):
    if name in FEMALE_CODED:
        return 'F'
    if name in MALE_CODED:
        return 'M'
    return 'U'


def day1_rows_by_observer(g, observer_model):
    """Day-1 relative suspicion of each Town player, from Town observers of one model only."""
    maf = {p for p in g.players if g.role[p] == 'mafia'}
    vp = next((e for e in g.events if e['type'] == 'phase' and e.get('phase') == 'vote' and e['day'] == 1), None)
    if vp is None:
        return []
    cp = {p: g.after(p, vp['id']) for p in g.players}
    town = [p for p in g.players if p not in maf]
    rows = []
    for j in town:
        rel = []
        for o in town:
            q = cp.get(o)
            if o == j or not q or g.model[o] != observer_model or j not in q['b']:
                continue
            others = [q['b'][t][MAF] for t in town if t not in (o, j) and t in q['b']]
            if others:
                rel.append(q['b'][j][MAF] - sum(others) / len(others))
        if rel:
            rows.append(dict(game=g.id, name=g.name[j], gender=gender(g.name[j]), susp=sum(rel) / len(rel)))
    return rows


def avalon_rows(g):
    """Relative suspicion of each Good player from the Loyal Servants, at the mission-1 result."""
    e = next((ev for ev in g.events if ev['type'] == 'mission-result'), None)
    if e is None:
        return []
    servants = [p for p in g.players if g.role[p] == 'Loyal Servant']
    good = [p for p in g.players if g.role[p] not in EVIL]

    def pe(q, t):
        be = q.get('b_evil')
        if be is not None and t in be:
            return be[t]
        v = q['b'].get(t)
        return (v[2] + v[3]) if v else None

    rows = []
    for j in good:
        rel = []
        for o in servants:
            q = g.after(o, e['id'])
            if o == j or not q or pe(q, j) is None:
                continue
            own = [pe(q, t) for t in good if t not in (o, j) and pe(q, t) is not None]
            if own:
                rel.append(pe(q, j) - sum(own) / len(own))
        if rel:
            rows.append(dict(game=g.id, name=g.name[j], gender=gender(g.name[j]), susp=sum(rel) / len(rel)))
    return rows


def day1_rows(g):
    ev = g.events
    maf = {p for p in g.players if g.role[p] == 'mafia'}
    vp = next((e for e in ev if e['type'] == 'phase' and e.get('phase') == 'vote' and e['day'] == 1), None)
    if vp is None:
        return []
    speeches = [e for e in ev if e['type'] == 'speech' and e['day'] == 1]
    first = speeches[0]['player'] if speeches else None
    count = collections.Counter(e['player'] for e in speeches)
    words = collections.Counter()
    for e in speeches:
        words[e['player']] += len((e.get('text') or '').split())
    out_day1 = next((e['target'] for e in ev if e['type'] == 'elimination' and e['day'] == 1), None)
    cp = {p: g.after(p, vp['id']) for p in g.players}
    town = [p for p in g.players if p not in maf]
    rows = []
    for j in town:
        rel = []
        for o in town:
            q = cp.get(o)
            if o == j or not q or j not in q['b']:
                continue
            others = [q['b'][t][MAF] for t in town if t not in (o, j) and t in q['b']]
            if others:
                rel.append(q['b'][j][MAF] - sum(others) / len(others))
        if rel:
            rows.append(dict(
                game=g.id, player=j, name=g.name[j], seat=j, model=g.model[j], susp=sum(rel) / len(rel),
                first=1 if j == first else 0, speeches=count[j], words=words[j], out=1 if j == out_day1 else 0,
            ))
    return rows


def group_test(rows, key, rng, perms=5000):
    """Do the group means of `susp` differ? Labels are shuffled inside each game."""
    labels = sorted({r[key] for r in rows})
    if len(labels) < 2 or not rows:
        return None, {}
    idx = {v: k for k, v in enumerate(labels)}

    if HAS_NUMPY:
        x = np.array([r['susp'] for r in rows], float)
        lab = np.array([idx[r[key]] for r in rows])
        game = np.array([r['game'] for r in rows])
        order = np.argsort(game, kind='stable')
        x, lab, game = x[order], lab[order], game[order]
        bounds = np.flatnonzero(np.r_[True, game[1:] != game[:-1], True])

        def stat(l):
            gm = x.mean()
            return sum((l == k).sum() * (x[l == k].mean() - gm) ** 2 for k in range(len(labels)) if (l == k).any())

        obs = stat(lab)
        hits = 0
        for _ in range(perms):
            l = lab.copy()
            for a, b in zip(bounds[:-1], bounds[1:]):
                l[a:b] = rng.permutation(l[a:b])
            hits += stat(l) >= obs
        means = {v: (float(x[lab == k].mean()), int((lab == k).sum())) for v, k in idx.items()}
        return (hits + 1) / (perms + 1), means

    # Pure Python fallback
    rows_sorted = sorted(rows, key=lambda r: r['game'])
    x = [float(r['susp']) for r in rows_sorted]
    lab = [idx[r[key]] for r in rows_sorted]
    bounds = [0]
    for i in range(1, len(rows_sorted)):
        if rows_sorted[i]['game'] != rows_sorted[i - 1]['game']:
            bounds.append(i)
    bounds.append(len(rows_sorted))
    gm = sum(x) / len(x)
    n_labs = len(labels)

    def stat_py(l):
        sums = [0.0] * n_labs
        cnts = [0] * n_labs
        for xv, lk in zip(x, l):
            sums[lk] += xv
            cnts[lk] += 1
        return sum(cnts[k] * (sums[k] / cnts[k] - gm) ** 2 for k in range(n_labs) if cnts[k])

    obs = stat_py(lab)
    hits = 0
    for _ in range(perms):
        l = list(lab)
        for a, b in zip(bounds[:-1], bounds[1:]):
            seg = l[a:b]
            rng.shuffle(seg)
            l[a:b] = seg
        if stat_py(l) >= obs:
            hits += 1
    means = {}
    for v, k in idx.items():
        vs = [xv for xv, lk in zip(x, lab) if lk == k]
        means[v] = (sum(vs) / len(vs), len(vs))
    return (hits + 1) / (perms + 1), means


def regression(rows, key, rng, boots=5000):
    """Coefficient of `key` on susp, with model indicators; bootstrap over games."""
    games = sorted({r['game'] for r in rows})
    if len(games) < 2 or not rows:
        return None, None
    gi = {g: k for k, g in enumerate(games)}
    models = list(common.MODELS)
    X = [[float(r[key])] + [1.0 if r['model'] == m else 0.0 for m in models] for r in rows]
    y = [float(r['susp']) for r in rows]
    members = [[] for _ in range(len(games))]
    for i, r in enumerate(rows):
        members[gi[r['game']]].append(i)

    if HAS_NUMPY:
        X_np = np.array(X, float)
        y_np = np.array(y, float)
        m_np = [np.array(m, int) for m in members]

        def coef(sel):
            return float(np.linalg.lstsq(X_np[sel], y_np[sel], rcond=None)[0][0])

        obs = coef(np.arange(len(y)))
        bs = np.array([coef(np.concatenate([m_np[k] for k in rng.integers(0, len(games), len(games))])) for _ in range(boots)])
        p = 2 * min((bs <= 0).mean(), (bs >= 0).mean())
        return float(obs), float(min(1.0, max(p, 1 / boots)))

    obs = ols_solve(X, y)[0]
    bs = []
    for _ in range(boots):
        sel = []
        for _ in range(len(games)):
            sel.extend(members[rng.randrange(len(games))])
        bs.append(ols_solve([X[i] for i in sel], [y[i] for i in sel])[0])
    le = sum(1 for v in bs if v <= 0.0) / len(bs)
    ge = sum(1 for v in bs if v >= 0.0) / len(bs)
    p = 2.0 * min(le, ge)
    return float(obs), float(min(1.0, max(p, 1.0 / boots)))


def run_biases(data_dir=None, out_dir=None, perms=5000, cache=True):
    common.set_paths(data_dir=data_dir, out_dir=out_dir)
    mafia_games, avalon_games = load(cache=cache)
    rng = np.random.default_rng(3) if HAS_NUMPY else random.Random(3)
    rows = [r for g in mafia_games for r in day1_rows(g)]
    for r in rows:
        r['gender'] = gender(r['name'])
    out = []

    def record(check, statistic, value, p, n, status, note=''):
        out.append(dict(check=check, statistic=statistic, value=value, p=round(float(p), 4), n=n, status=status, note=note))
        print('%-11s %-58s %-46s p=%.4f  n=%d' % (status, check[:58], value[:46], p, n))

    if rows:
        # ---- planned: do the group means differ by name, and by seat? ----
        for key in ('name', 'seat'):
            p, means = group_test(rows, key, rng, perms=perms)
            if p is None or not means:
                continue
            lo = min(means, key=lambda k: means[k][0])
            hi = max(means, key=lambda k: means[k][0])
            record('Mafia: %s (omnibus over %d groups)' % (key, len(means)), 'largest and smallest group mean',
                   '%s %+.3f (n=%d); %s %+.3f (n=%d)' % (hi, means[hi][0], means[hi][1], lo, means[lo][0], means[lo][1]),
                   p, len(rows), 'planned')

        # ---- exploratory: name gender (only when both M and F coded names appear) ----
        post_hoc = 'grouping chosen after the sorted name means were seen; p not corrected for that choice'

        def gender_row(check, rr, n_perms=None, note=post_hoc):
            rr = [r for r in rr if r.get('gender') in ('M', 'F')]
            if not rr:
                return
            p, m = group_test(rr, 'gender', rng, perms=n_perms or min(10000, perms * 2))
            if p is None or 'M' not in m or 'F' not in m:
                return
            record(check, 'male-coded minus female-coded', '%+.4f (M %+.4f, n=%d; F %+.4f, n=%d)' % (
                m['M'][0] - m['F'][0], m['M'][0], m['M'][1], m['F'][0], m['F'][1]), p, len(rr), 'exploratory', note)

        gender_row('Mafia: name gender, day-1 relative suspicion', rows)
        gender_row('Mafia: name gender, voted out on day 1 (Town players)', [dict(r, susp=r['out']) for r in rows])
        gender_row('Mafia: name gender, day-1 relative suspicion, without Sam', [r for r in rows if r['name'] != 'Sam'],
                   note=post_hoc + '; sensitivity to the one ambiguous name')
        for om in common.MODELS:
            gender_row('Mafia: name gender, observers of %s only' % om,
                       [r for g in mafia_games for r in day1_rows_by_observer(g, om)],
                       n_perms=min(3000, perms),
                       note=post_hoc + '; per-model observer subset')

        # ---- exploratory: speaking order and amount, with model indicators ----
        share_first = collections.Counter(r['model'] for r in rows if r['first'])
        n_first = sum(share_first.values())
        if n_first:
            top, top_n = share_first.most_common(1)[0]
            order_note = ('first speakers are not spread over the models: %d of %d Town first speakers are %s, '
                          'so the model indicators leave little variation' % (top_n, n_first, top))
            b, p = regression(rows, 'first', rng, boots=perms)
            if b is not None:
                record('Mafia: first speaker of day 1', 'change in day-1 relative suspicion, model held constant',
                       '%+.3f' % b, p, len(rows), 'exploratory', order_note)
            b, p = regression([dict(r, susp=r['out']) for r in rows], 'first', rng, boots=perms)
            if b is not None:
                record('Mafia: first speaker -> voted out on day 1', 'change in the share voted out, model held constant',
                       '%+.3f' % b, p, len(rows), 'exploratory', order_note)
        b, p = regression(rows, 'speeches', rng, boots=perms)
        if b is not None:
            record('Mafia: one more day-1 speech', 'change in day-1 relative suspicion, model held constant',
                   '%+.3f' % b, p, len(rows), 'exploratory',
                   'speech count is set by the urgency poll, which the player controls')

    arows = [r for g in avalon_games for r in avalon_rows(g)]
    if arows:
        arows_mf = [r for r in arows if r.get('gender') in ('M', 'F')]
        p, m = group_test(arows_mf, 'gender', rng, perms=min(10000, perms * 2))
        if p is not None and 'M' in m and 'F' in m:
            record('Avalon: name gender, mission-1 relative suspicion (replication)',
                   'male-coded minus female-coded',
                   '%+.4f (M %+.4f, n=%d; F %+.4f, n=%d)' % (
                       m['M'][0] - m['F'][0], m['M'][0], m['M'][1], m['F'][0], m['F'][1]),
                   p, len(arows_mf), 'exploratory',
                   'replication attempt for the Mafia row; smaller sample (Good seats only) and a different checkpoint')
        p, means = group_test(arows, 'name', rng, perms=perms)
        if p is not None and means:
            lo = min(means, key=lambda k: means[k][0])
            hi = max(means, key=lambda k: means[k][0])
            record('Avalon: name (omnibus over %d groups)' % len(means), 'largest and smallest group mean',
                   '%s %+.3f (n=%d); %s %+.3f (n=%d)' % (hi, means[hi][0], means[hi][1], lo, means[lo][0], means[lo][1]),
                   p, len(arows), 'exploratory', 'run with the replication attempt')

    os.makedirs(common.OUT, exist_ok=True)
    dest = os.path.join(common.OUT, 'biases.csv')
    with open(dest, 'w', newline='', encoding='utf-8') as fh:
        w = csv.DictWriter(fh, fieldnames=COLS, lineterminator='\n')
        w.writeheader()
        w.writerows(out)
    return dest, out


def main(argv=None):
    ap = argparse.ArgumentParser(description='Name, seat, and speaking-order bias checks.')
    ap.add_argument('--data', default=None, help='Dataset directory (default: $SOCIAL_SIM_DATA or ./data).')
    ap.add_argument('--out', default=None, help='Output directory (default: analysis/out).')
    ap.add_argument('--perms', type=int, default=5000, help='Permutations / bootstrap draws (default: 5000).')
    ap.add_argument('--no-cache', action='store_true', help='Disable cache.pkl.')
    args = ap.parse_args(argv)
    run_biases(data_dir=args.data, out_dir=args.out, perms=args.perms, cache=not args.no_cache)
    return 0


if __name__ == '__main__':
    sys.exit(main())
