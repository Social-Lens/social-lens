#!/usr/bin/env python3
"""Supplementary statistical checks and descriptive tables from derived JSONL data.

Reproduces the regression checks and game descriptives in Section 6.3 and
Supplement Sections S7-S8 (Tables S1 and S2) directly from `<data>/derived/*.jsonl`
(either Release 0.0.1 or your own `analysis/build_dataset.py` output):

  * Town win rate of each model adjusted for the models in the Mafia seats (Table S2)
  * Day-1 Town convergence AUC vs. Town win with Mafia-seat model covariates (Sec. 6.3 & S8)
  * Decided-vote Villager switch rates and crossed Listener x Speaker LPM (Table S1 & S7)
  * Game descriptive statistics for Mafia and Avalon (Sec. S8)

Usage:
    python3 analysis/export_checks.py --data social-sim-dataset-0.0.1 --out analysis/out
"""
import argparse
import collections
import csv
import os
import random
import statistics
import sys

import common
from common import load


def mean(vals):
    vals = list(vals)
    return sum(vals) / len(vals)


def percentile(vals, q):
    vals = sorted(vals)
    k = (len(vals) - 1) * q / 100.0
    lo = int(k)
    return vals[lo] + (vals[min(lo + 1, len(vals) - 1)] - vals[lo]) * (k - lo)


def auc(pos, neg):
    scores = [1.0 if a > b else 0.5 if a == b else 0.0 for a in pos for b in neg]
    return sum(scores) / len(scores) if scores else None


def ranks(vals):
    order = sorted(range(len(vals)), key=lambda i: vals[i])
    r = [0.0] * len(vals)
    for pos, i in enumerate(order):
        r[i] = float(pos)
    return r


def corr(a, b):
    ma, mb = mean(a), mean(b)
    den = (sum((x - ma) ** 2 for x in a) * sum((y - mb) ** 2 for y in b)) ** 0.5
    if den == 0:
        return 0.0
    return sum((x - ma) * (y - mb) for x, y in zip(a, b)) / den


def lpm(y, cols):
    """Ordinary least squares with an intercept via normal equations (stdlib only)."""
    A = [[1.0] + [col[i] for col in cols] for i in range(len(y))]
    k = len(A[0])
    M = [
        [sum(r[a] * r[b] for r in A) for b in range(k)] + [sum(r[a] * yy for r, yy in zip(A, y))]
        for a in range(k)
    ]
    beta = solve(M, k)
    return beta, [sum(b * x for b, x in zip(beta, r)) for r in A]


def solve(M, k):
    """Gauss-Jordan elimination on an augmented k x (k+1) matrix."""
    M = [r[:] for r in M]
    for c in range(k):
        piv = max(range(c, k), key=lambda r: abs(M[r][c]))
        if abs(M[piv][c]) < 1e-9:
            raise ZeroDivisionError('singular design')
        M[c], M[piv] = M[piv], M[c]
        for r in range(k):
            if r != c:
                f = M[r][c] / M[c][c]
                if f:
                    M[r] = [x - f * z for x, z in zip(M[r], M[c])]
    return [M[c][k] / M[c][c] for c in range(k)]


def run_listeners(mafia, models, rng, put, lpm_boot=1000, switch_boot=2000):
    """Villager listener vote-change rates and crossed Listener x Speaker LPM (Table S1)."""
    per = {m: collections.defaultdict(collections.Counter) for m in models}
    names = (
        ['const']
        + ['L:' + m for m in models[1:]]
        + ['S:' + m for m in models[1:]]
        + ['speaker is Mafia', 'day 2', 'day 3', 'day 4+', 'turn', 'prior']
    )
    k = len(names)
    cov_start = 1 + 2 * max(len(models) - 1, 0)
    xtx = collections.defaultdict(lambda: [[0.0] * (k + 1) for _ in range(k)])
    n_rows = 0

    for g in mafia:
        valid_players = set(g.players)
        pos = {p: {q['trig']: idx for idx, q in enumerate(svs)} for p, svs in g.surveys.items()}
        turn = collections.Counter()
        for e in g.events:
            if e['type'] != 'speech' or not (e.get('text') or '').strip():
                continue
            d, sp = e['day'], e['player']
            t = turn[d]
            turn[d] += 1
            for L in g.players:
                if L == sp or g.role[L] != 'villager':
                    continue
                idx = pos.get(L, {}).get(e['id'])
                if idx is None or idx == 0:
                    continue
                before, after = g.surveys[L][idx - 1], g.surveys[L][idx]
                b, a = before.get('iv'), after.get('iv')
                lm = g.model[L]
                c = per[lm][g.id]
                c['n'] += 1
                if b not in valid_players:
                    c['undecided'] += 1
                    c['names'] += a in valid_players
                    continue
                c['decided'] += 1
                sw = 1.0 if (a in valid_players and a != b) else 0.0
                c['switch'] += sw
                c['to_town'] += sw and g.role[a] != 'mafia'
                b_probs = before['b'].get(b)
                if b_probs is None:
                    continue
                prior = b_probs[0]
                sm = g.model[sp]
                x = (
                    [1.0]
                    + [1.0 if lm == m else 0.0 for m in models[1:]]
                    + [1.0 if sm == m else 0.0 for m in models[1:]]
                    + [
                        1.0 if g.role[sp] == 'mafia' else 0.0,
                        1.0 if d == 2 else 0.0,
                        1.0 if d == 3 else 0.0,
                        1.0 if d >= 4 else 0.0,
                        t / 10.0,
                        prior,
                    ]
                )
                A = xtx[g.id]
                for i in range(k):
                    if x[i]:
                        Ai = A[i]
                        for j in range(k):
                            Ai[j] += x[i] * x[j]
                        Ai[k] += x[i] * sw
                n_rows += 1

    gids = sorted(xtx)
    if len(models) >= 2 and gids:
        def fit(sample):
            M = [[0.0] * (k + 1) for _ in range(k)]
            for gid in sample:
                A = xtx[gid]
                for i in range(k):
                    Mi, Ai = M[i], A[i]
                    for j in range(k + 1):
                        Mi[j] += Ai[j]
            beta = dict(zip(names, solve(M, k)))
            out = {}
            for tag in ('L:', 'S:'):
                raw = {models[0]: 0.0}
                raw.update({m: beta[tag + m] for m in models[1:]})
                mu = mean(raw.values())
                out.update({tag + m: raw[m] - mu for m in models})
            out.update({n: beta[n] for n in names[cov_start:]})
            return out

        try:
            est = fit(gids)
            boots = []
            for _ in range(lpm_boot):
                try:
                    boots.append(fit([gids[rng.randrange(len(gids))] for _ in gids]))
                except ZeroDivisionError:
                    continue
            put('lis_model_rows', n_rows, 'pairs of one speech and one Villager listener with a decided vote, in the linear model')
            for key in est:
                lo = percentile([b[key] for b in boots], 2.5) if boots else est[key]
                hi = percentile([b[key] for b in boots], 97.5) if boots else est[key]
                tag = 'lis_adj_' + key.replace('L:', 'listener_').replace('S:', 'speaker_').replace(' ', '_').replace('+', 'plus')
                put(tag, '%+.1f' % (100 * est[key]), 'points of the chance that the vote changes; 95%% interval %+.1f to %+.1f' % (100 * lo, 100 * hi))
                put(tag + '_lo', '%+.1f' % (100 * lo))
                put(tag + '_hi', '%+.1f' % (100 * hi))
        except ZeroDivisionError:
            put('lis_model_rows', n_rows, 'design matrix singular for this subset; skipped LPM')

    for m in models:
        games = list(per[m].values())
        tot = collections.Counter()
        for c in games:
            tot.update(c)
        und = [c['undecided'] / c['n'] for c in games if c['n']]
        swi = [c['switch'] / c['decided'] for c in games if c['decided']]
        nam = [c['names'] / c['undecided'] for c in games if c['undecided']]
        if not und:
            continue
        put('lis_undecided_' + m, '%.0f' % (100 * mean(und)), 'Villager listeners with no decided vote before a speech, %, mean over games')
        if swi:
            bs = sorted(mean(swi[rng.randrange(len(swi))] for _ in swi) for _ in range(switch_boot))
            put('lis_switch_' + m, '%.0f' % (100 * mean(swi)), 'decided listeners that change their vote after a speech, %, mean over games')
            put('lis_switch_lo_' + m, '%.0f' % (100 * bs[int(0.025 * len(bs))]))
            put('lis_switch_hi_' + m, '%.0f' % (100 * bs[int(0.975 * len(bs))]))
            put('lis_switch_pooled_' + m, '%.0f' % (100 * tot['switch'] / tot['decided']), 'the same over all observations')
            put('lis_switch_town_' + m, '%.0f' % (100 * tot['to_town'] / max(tot['switch'], 1)), 'share of the changes that go to a Town player, %')
        if nam:
            put('lis_names_' + m, '%.0f' % (100 * mean(nam)), 'undecided listeners that name a player after a speech, %, mean over games')
        put('lis_pairs_' + m, tot['n'], 'pairs of one speech and one Villager listener')
        put('lis_decided_' + m, tot['decided'])


def run_checks(data_dir=None, out_dir=None, cache=True, boot=2000, lpm_boot=1000, quiet=False):
    common.set_paths(data_dir=data_dir, out_dir=out_dir)
    out = common.OUT
    os.makedirs(out, exist_ok=True)
    mafia, avalon = load(cache=cache)
    models = list(common.MODELS)
    rng = random.Random(7)
    rows = []

    def put(key, value, note=''):
        rows.append((key, value, note))
        if not quiet:
            print('%-34s %-12s %s' % (key, value, note))

    put('m_games', len(mafia))
    put('a_games', len(avalon))
    put('m_town_wins', sum(g.winner == 'town' for g in mafia))
    put('a_evil_wins', sum(g.winner == 'evil' for g in avalon))
    put('surveys', sum(len(svs) for g in mafia + avalon for svs in g.surveys.values()))
    put('speeches', sum(e['type'] == 'speech' for g in mafia + avalon for e in g.events))

    if mafia:
        mafia_models = [m for m in models if any(g.model[p] == m for g in mafia for p in g.players)]
        seat = collections.defaultdict(list)
        maf_count = [[0.0] * len(mafia_models) for _ in mafia]
        y = [1.0 if g.winner == 'town' else 0.0 for g in mafia]
        for i, g in enumerate(mafia):
            for p in g.players:
                side = 'mafia' if g.role[p] == 'mafia' else 'town'
                m = g.model[p]
                seat[(m, side)].append((i, 1.0 if g.winner == side else 0.0))
                if side == 'mafia':
                    maf_count[i][mafia_models.index(m)] += 1.0

        for m in mafia_models:
            if seat[(m, 'mafia')]:
                put('m_win_mafia_' + m, '%.0f' % (100 * mean(w for _, w in seat[(m, 'mafia')])), 'Mafia seats: %d' % len(seat[(m, 'mafia')]))
        raw = {m: mean(w for _, w in seat[(m, 'town')]) for m in mafia_models if seat[(m, 'town')]}
        for m in mafia_models:
            if m in raw:
                put('m_win_town_' + m, '%.0f' % (100 * raw[m]), 'Town seats: %d' % len(seat[(m, 'town')]))

        if len(mafia_models) >= 2:
            cols = [[row[k] for row in maf_count] for k in range(1, len(mafia_models))]
            try:
                _, fitted = lpm(y, cols)
                resid = [a - b for a, b in zip(y, fitted)]
                adj = {m: mean(resid[i] for i, _ in seat[(m, 'town')]) for m in mafia_models if seat[(m, 'town')]}
                put('m_town_raw_min', '%.0f' % (100 * min(raw.values())))
                put('m_town_raw_max', '%.0f' % (100 * max(raw.values())))
                put('m_town_raw_range', '%.0f' % (100 * (max(raw.values()) - min(raw.values()))), 'points between the highest and the lowest model')
                put('m_town_adj_range', '%.1f' % (100 * (max(adj.values()) - min(adj.values()))), 'the same after the Mafia models are taken into account')
                put('m_town_adj_maxabs', '%.1f' % (100 * max(abs(v) for v in adj.values())), 'largest distance of one model from its expected Town win rate, points')
                for m in mafia_models:
                    if m in adj:
                        put('m_town_adj_' + m, '%+.1f' % (100 * adj[m]), 'Town win rate minus the rate expected from the Mafia models, points')
                ybar = mean(y)
                ss_tot = sum((v - ybar) ** 2 for v in y)
                if ss_tot > 0:
                    put('m_town_r2_mafia_models', '%.2f' % (1 - sum(r * r for r in resid) / ss_tot),
                        'share of the variance of the Town outcome explained by the models in the Mafia seats')
                both_sides = [m for m in mafia_models if seat[(m, 'mafia')] and m in raw]
                if len(both_sides) >= 3:
                    mw = [mean(w for _, w in seat[(m, 'mafia')]) for m in both_sides]
                    put('m_town_mafia_rank_corr', '%.2f' % corr(ranks(mw), ranks([raw[m] for m in both_sides])),
                        'Spearman correlation over the models: Mafia-seat win rate and Town-seat win rate')
            except ZeroDivisionError:
                pass

        # Day-by-day Town convergence AUC and Day-1 covariate regression
        conv = collections.defaultdict(dict)
        for i, g in enumerate(mafia):
            dead = set()
            for e in g.events:
                if e['type'] in ('elimination', 'night-elimination') and e.get('target'):
                    dead.add(e['target'])
                if e['type'] == 'phase' and e.get('phase') == 'vote':
                    living = [p for p in g.players if p not in dead]
                    obs = [o for o in living if g.role[o] != 'mafia' and (o, e['id']) in g.by_trigger]
                    means = {}
                    for t in living:
                        vs = [
                            g.by_trigger[(o, e['id'])]['b'][t][0]
                            for o in obs
                            if o != t and t in g.by_trigger[(o, e['id'])]['b']
                        ]
                        if len(vs) >= 2:
                            means[t] = sum(vs) / len(vs)
                    a = auc(
                        [v for t, v in means.items() if g.role[t] == 'mafia'],
                        [v for t, v in means.items() if g.role[t] != 'mafia'],
                    )
                    if a is not None:
                        conv[i][e['day']] = a

        won = [i for i in range(len(mafia)) if y[i] == 1]
        lost = [i for i in range(len(mafia)) if y[i] == 0]
        if any(conv[i] for i in won):
            put('m_conv_all_town', '%.2f' % mean(v for i in won for v in conv[i].values()), 'mean over the day checkpoints of the games that Town won')
        if any(conv[i] for i in lost):
            put('m_conv_all_mafia', '%.2f' % mean(v for i in lost for v in conv[i].values()), 'the same, games that Mafia won')
        if any(1 in conv[i] for i in won):
            put('m_conv_d1_town', '%.2f' % mean(conv[i][1] for i in won if 1 in conv[i]))
        if any(1 in conv[i] for i in lost):
            put('m_conv_d1_mafia', '%.2f' % mean(conv[i][1] for i in lost if 1 in conv[i]))

        ok = [i for i in range(len(mafia)) if 1 in conv[i]]
        if len(ok) >= 3:
            d1 = [conv[i][1] for i in ok]
            sd = statistics.pstdev(d1)
            put('m_conv_d1_games', len(ok))
            if sd > 0:
                z = [(v - mean(d1)) / sd for v in d1]
                yy = [y[i] for i in ok]
                try:
                    b0 = lpm(yy, [z])[0][1]
                    put('m_conv_d1_coef_raw', '%.0f' % (100 * b0), 'points of Town win probability for one standard deviation of the day-1 convergence AUC')
                    if len(mafia_models) >= 2:
                        cov = [[maf_count[i][k] for i in ok] for k in range(1, len(mafia_models))]
                        b1 = lpm(yy, [z] + cov)[0][1]
                        n = len(ok)
                        bs = []
                        for _ in range(boot):
                            s = [rng.randrange(n) for _ in range(n)]
                            try:
                                bs.append(lpm([yy[t] for t in s], [[z[t] for t in s]] + [[c[t] for t in s] for c in cov])[0][1])
                            except ZeroDivisionError:
                                continue
                        put('m_conv_d1_coef_adj', '%.0f' % (100 * b1), 'the same with the models in the Mafia seats as covariates')
                        if bs:
                            put('m_conv_d1_coef_adj_lo', '%.0f' % (100 * percentile(bs, 2.5)))
                            put('m_conv_d1_coef_adj_hi', '%.0f' % (100 * percentile(bs, 97.5)), '95% interval, bootstrap over games')
                except ZeroDivisionError:
                    pass

        run_listeners(mafia, mafia_models, rng, put, lpm_boot=lpm_boot, switch_boot=boot)

        # Mafia descriptive statistics
        days = [max(((e.get('day') or 1) for e in g.events), default=1) for g in mafia]
        put('m_days_mean', '%.1f' % mean(days))
        put('m_days_min', min(days))
        put('m_days_max', max(days))
        nvotes = sum(e['type'] == 'votes' for g in mafia for e in g.events)
        ballots = [b for g in mafia for e in g.events if e['type'] == 'votes' for b in (e.get('ballots') or [])]
        put('m_day_votes', nvotes)
        if nvotes:
            put('m_day_votes_no_elimination_pct', '%.0f' % (100 * (1 - sum(e['type'] == 'elimination' for g in mafia for e in g.events) / nvotes)))
        if ballots:
            put('m_abstain_pct', '%.0f' % (100 * mean(1.0 if not b.get('target') else 0.0 for b in ballots)), 'day ballots that abstain')
        nights = sum(e['type'] in ('night-elimination', 'no-death') for g in mafia for e in g.events)
        put('m_nights', nights)
        if nights:
            put('m_no_death_pct', '%.0f' % (100 * sum(e['type'] == 'no-death' for g in mafia for e in g.events) / nights), 'nights without a death')
        m_speeches = [e for g in mafia for e in g.events if e['type'] == 'speech']
        put('m_speeches_per_game', '%.0f' % (len(m_speeches) / len(mafia)))
        if m_speeches:
            put('m_speech_words_median', '%.0f' % statistics.median(len((e.get('text') or '').split()) for e in m_speeches))
        poll_rounds = sum(len({(p.get('day'), p.get('poll')) for p in (g.state.get('polls') or [])}) for g in mafia)
        put('m_polls', poll_rounds)
        spoke_turns = [t for g in mafia for t in (g.state.get('speechTurns') or []) if t.get('spoke')]
        if spoke_turns:
            put('m_yields_pct', '%.0f' % (100 * mean(1.0 if t.get('yieldTo') else 0.0 for t in spoke_turns)), 'speeches that yield the next turn')

    if avalon:
        put('a_missions_mean', '%.1f' % mean(sum(e['type'] == 'mission-result' for e in g.events) for g in avalon))
        votes = [e for g in avalon for e in g.events if e['type'] == 'team-vote']
        put('a_team_votes', len(votes))
        if votes:
            put('a_team_rejected_pct', '%.0f' % (100 * mean(0.0 if e.get('approved') else 1.0 for e in votes)))
        put('a_speeches_per_game', '%.0f' % mean(sum(e['type'] == 'speech' for e in g.events) for g in avalon))
        put('a_assassinations', sum(any(e['type'] == 'assassination' for e in g.events) for g in avalon))
        no_ass = [g for g in avalon if not any(e['type'] == 'assassination' for e in g.events)]
        three_fails = sum(sum(1 for e in g.events if e['type'] == 'mission-result' and (e.get('fails') or 0) > 0) >= 3 for g in no_ass)
        put('a_evil_wins_three_fails', three_fails, 'Evil wins without an assassination: three failed missions')
        put('a_evil_wins_five_rejections', len(no_ass) - three_fails, 'Evil wins without an assassination: five rejected teams')
        first_missions = [next((e for e in g.events if e['type'] == 'mission-result'), None) for g in avalon]
        first_missions = [e for e in first_missions if e is not None]
        if first_missions:
            put('a_mission1_fail_pct', '%.0f' % (100 * mean(1.0 if (e.get('fails') or 0) > 0 else 0.0 for e in first_missions)))

    dest = os.path.join(out, 'export_checks.csv')
    with open(dest, 'w', newline='', encoding='utf-8') as fh:
        w = csv.writer(fh, lineterminator='\n')
        w.writerow(['key', 'value', 'note'])
        w.writerows(rows)
    if not quiet:
        print('wrote', dest)
    return dest, rows


def main(argv=None):
    ap = argparse.ArgumentParser(description='Run supplementary covariate checks and game descriptives on derived JSONL data.')
    ap.add_argument('--data', default=None, help='Dataset directory containing derived/*.jsonl (or set SOCIAL_SIM_DATA).')
    ap.add_argument('--out', default=None, help='Output directory for export_checks.csv (default: analysis/out).')
    ap.add_argument('--boot', type=int, default=2000, help='Bootstrap draws for day-1 regression and switch CIs (default: 2000).')
    ap.add_argument('--lpm-boot', type=int, default=1000, help='Bootstrap draws for crossed listener x speaker LPM (default: 1000).')
    ap.add_argument('--no-cache', action='store_true', help='Ignore cached pickle and reload JSONL files.')
    ap.add_argument('--quiet', action='store_true', help='Suppress per-row stdout output.')
    args = ap.parse_args(argv)
    run_checks(data_dir=args.data, out_dir=args.out, cache=not args.no_cache, boot=args.boot, lpm_boot=args.lpm_boot, quiet=args.quiet)
    return 0


if __name__ == '__main__':
    sys.exit(main())
