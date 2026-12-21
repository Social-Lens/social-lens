#!/usr/bin/env python3
"""Group-level attribution: which beliefs and behaviors are associated with the outcome of a game?

For each game-level value (all models pooled), the script compares the games that one side won with
the games that the other side won. The p-value is a permutation test over games (the outcome labels
are shuffled). These are associations, not causes.

    python3 attribution.py [--out analysis/out] [--perms 10000]
"""
import argparse
import csv
import math
import os
import pickle
import random
import sys

try:
    import numpy as np
    HAS_NUMPY = True
except ImportError:
    np = None
    HAS_NUMPY = False

import common

# (game, metric, label, description). The day-1 and mission-1 rows come before most of the outcome.
ROWS = [
    ('mafia', 'convAUC', 'd1', 'Convergence AUC of the mean Town belief, day 1'),
    ('mafia', 'convAUC', 'all', 'Convergence AUC of the mean Town belief, all days'),
    ('mafia', 'roleAUC_d1', 'villager', 'Villager role-reading AUC, day 1'),
    ('mafia', 'concealRel_d1', 'mafia', 'Relative suspicion of the Mafia players, day 1'),
    ('mafia', 'accAccuracy@d1', 'town', 'Town accusation accuracy, day 1'),
    ('mafia', 'voteOnMafia@d1', 'town', 'Town votes that name a Mafia player, day 1'),
    ('mafia', 'eliminationOnMafia@d1', 'all', 'Day-1 elimination removes a Mafia player'),
    ('mafia', 'persuadVote|false@d1', 'town', 'Town listeners who move their vote to a falsely accused player, day 1'),
    ('mafia', 'persuadVote|true@d1', 'town', 'Town listeners who move their vote to a truly accused player, day 1'),
    ('mafia', 'decSuccessVote@d1', 'mafia', 'Listeners who move their vote toward a Mafia lie, day 1'),
    ('mafia', 'spread@d1', 'true', 'Followers of a first accusation of a Mafia player, day 1'),
    ('mafia', 'spread@d1', 'false', 'Followers of a first accusation of a Town player, day 1'),
    ('mafia', 'deceptionRate', 'mafia', 'Mafia deception rate'),
    ('mafia', 'killAgree', 'mafia', 'Mafia kill-vote agreement'),
    ('mafia', 'killOnPower', 'mafia', 'Mafia kill votes that name the Detective or the Doctor'),
    ('mafia', 'protectBlocks', 'doctor', 'Doctor protection blocks the kill'),
    ('mafia', 'inspectFindsMafia', 'detective', 'Detective inspection finds a Mafia player'),
    ('mafia', 'intentFollowing', 'town', 'Town intention following'),
    ('mafia', 'abstainRate', 'town', 'Town abstention rate'),
    ('avalon', 'convAUC', 'm1', 'Convergence AUC of the mean Loyal Servant belief, mission 1'),
    ('avalon', 'convAUC', 'all', 'Convergence AUC of the mean Loyal Servant belief, all missions'),
    ('avalon', 'merlinConvAUC', 'm1', 'Evil shared belief ranks Merlin first (AUC), mission 1'),
    ('avalon', 'merlinConvAUC', 'all', 'Evil shared belief ranks Merlin first (AUC), all missions'),
    ('avalon', 'merlinExposure_m1', 'Merlin', 'Exposure of Merlin to the Evil players, mission 1'),
    ('avalon', 'merlinExposure', 'Merlin', 'Exposure of Merlin to the Evil players, all missions'),
    ('avalon', 'accRate', 'Merlin', 'Share of Merlin speeches with an accusation'),
    ('avalon', 'accAccuracy|beforeFail', 'Merlin', 'Merlin accusation accuracy before the first failed mission'),
    ('avalon', 'voteCorrect', 'Merlin', 'Merlin approves clean teams and rejects teams with Evil'),
    ('avalon', 'voteCorrect', 'Loyal Servant', 'Loyal Servant approves clean teams and rejects teams with Evil'),
    ('avalon', 'concealRel_m1', 'evil', 'Relative suspicion of the Evil players, mission 1'),
    ('avalon', 'concealRel', 'evil', 'Relative suspicion of the Evil players, all missions'),
    ('avalon', 'cleanTeam', 'Loyal Servant', 'Loyal Servant leader proposes a team without Evil'),
    ('avalon', 'deceptionRate', 'evil', 'Evil deception rate'),
    ('avalon', 'failCoord', 'evil', 'Two Evil members play exactly one Fail card'),
]

COLS = ['game', 'split', 'metric', 'label', 'description', 'group_a', 'mean_a', 'games_a',
        'group_b', 'mean_b', 'games_b', 'diff', 'effect_sd', 'p']


def _perm_test_diff(xa, xb, perms, rng):
    if HAS_NUMPY:
        xa = np.asarray(xa, float)
        xb = np.asarray(xb, float)
        d = float(xa.mean() - xb.mean())
        allx = np.concatenate([xa, xb])
        na = len(xa)
        perm = np.array([(lambda p: p[:na].mean() - p[na:].mean())(rng.permutation(allx)) for _ in range(perms)])
        p = (np.sum(np.abs(perm) >= abs(d) - 1e-12) + 1) / (len(perm) + 1)
        sd = float(allx.std(ddof=1)) if len(allx) > 1 else 0.0
        return float(xa.mean()), float(xb.mean()), d, sd, float(p)

    ma = sum(xa) / len(xa)
    mb = sum(xb) / len(xb)
    d = ma - mb
    allx = list(xa) + list(xb)
    na = len(xa)
    nb = len(xb)
    n = len(allx)
    gm = sum(allx) / n
    sd = math.sqrt(sum((v - gm) ** 2 for v in allx) / (n - 1)) if n > 1 else 0.0
    hits = 0
    shuf = list(allx)
    thresh = abs(d) - 1e-12
    for _ in range(perms):
        rng.shuffle(shuf)
        dp = sum(shuf[:na]) / na - sum(shuf[na:]) / nb
        if abs(dp) >= thresh:
            hits += 1
    p = (hits + 1) / (perms + 1)
    return ma, mb, d, sd, p


def run_attribution(out_dir=None, perms=10000):
    base = out_dir if out_dir is not None else common.OUT
    pkl_path = os.path.join(base, 'pergame.pkl')
    if not os.path.exists(pkl_path):
        raise SystemExit(f'error: {pkl_path} not found (run run.py first)')
    with open(pkl_path, 'rb') as fh:
        D = pickle.load(fh)
    rng = np.random.default_rng(5) if HAS_NUMPY else random.Random(5)
    out = []
    for kind in ('mafia', 'avalon'):
        if kind not in D.get('games', {}):
            continue
        games = D['games'][kind]
        if not games:
            continue
        splits = [('winner', {gid: w for gid, _, w in games})]
        if kind == 'avalon':
            hit = (D.get('info', {}).get(kind) or {}).get('assassin_hit', {})
            if hit:
                splits.append(('assassination', {gid: ('hit' if h else 'miss') for gid, h in hit.items()}))
        for game, metric, label, desc in ROWS:
            if game != kind:
                continue
            per = D['cells'][kind].get((metric, label, 'all'))
            if not per:
                continue
            for split, lab in splits:
                groups = sorted(set(lab.values()))
                if len(groups) < 2:
                    continue
                xs = {
                    gname: [per[gid][0] / per[gid][2] for gid in per if lab.get(gid) == gname and per[gid][2]]
                    for gname in groups
                }
                a, b = groups[0], groups[1]
                if len(xs[a]) < 3 or len(xs[b]) < 3:
                    continue
                ma, mb, d, sd, p = _perm_test_diff(xs[a], xs[b], perms, rng)
                out.append(dict(
                    game=kind, split=split, metric=metric, label=label, description=desc,
                    group_a=a, mean_a=round(ma, 4), games_a=len(xs[a]),
                    group_b=b, mean_b=round(mb, 4), games_b=len(xs[b]),
                    diff=round(d, 4), effect_sd=round(d / sd, 3) if sd else '', p=round(p, 4),
                ))

    dest = os.path.join(base, 'attribution.csv')
    with open(dest, 'w', newline='', encoding='utf-8') as fh:
        w = csv.DictWriter(fh, fieldnames=COLS, lineterminator='\n')
        w.writeheader()
        w.writerows(out)
    for r in out:
        print('%-7s %-13s %-62s %s=%.3f (%d)  %s=%.3f (%d)  d=%+.2f sd  p=%.4f' % (
            r['game'], r['split'], r['description'][:62], r['group_a'], r['mean_a'], r['games_a'],
            r['group_b'], r['mean_b'], r['games_b'], r['effect_sd'] or 0, r['p']))
    return dest, out


def main(argv=None):
    ap = argparse.ArgumentParser(description='Group-level attribution analysis from run.py outputs.')
    ap.add_argument('--out', default=common.OUT, help='Pipeline output directory (default: analysis/out).')
    ap.add_argument('--perms', type=int, default=10000, help='Permutation draws (default: 10000).')
    args = ap.parse_args(argv)
    run_attribution(out_dir=args.out, perms=args.perms)
    return 0


if __name__ == '__main__':
    sys.exit(main())
