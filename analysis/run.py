#!/usr/bin/env python3
"""Runs the SocialLens metric pipeline on a derived dataset and writes all result tables + report.

    python3 run.py --data <dataset-dir> --out <out-dir> [--boot 10000] [--no-cache]

Outputs written to `--out`:
    cells.csv        every game x metric x label x model: value, chance or baseline, test against chance,
                     number of games and observations, seed halves
    vs_rest.csv      each model against the mean of the other models (q: Benjamini-Hochberg over the
                     hierarchy; q_headline: over the headline metrics only)
    pairs.csv        each pair of models, with the same two corrections
    summary.csv      for each metric of the hierarchy: a test that the models differ, and the split-half
                     reliability of the model ranking
    crossgame.csv    rank agreement of the models between Mafia and Avalon (when both games exist)
    elo.csv          team Elo for each model and side, and solo Elo
    quality.csv      calls, invalid answers, cut-off speeches, tokens and cost for each model
    all_metrics.csv  flat Table-2-style export of every hierarchy metric across all models
    METRICS.md       formatted Markdown summary report (via report.py)
    pergame.pkl      per-game sums, for secondary scripts (attribution.py, etc.)
"""
import argparse
import csv
import math
import os
import pickle
import sys
import time

import all_metrics
import avalon
import common
import mafia
import outcome
import report
from common import Acc, load
from hierarchy import CROSS_GAME, entries
from stats import Stats, bh, is_nan, spearman_exact

CELL_COLS = [
    'game', 'metric', 'label', 'model', 'value', 'base', 'diff', 'p_chance',
    'lo', 'hi', 'games', 'n_obs', 'pooled', 'half1', 'half2',
]
VS_REST_COLS = ['game', 'metric', 'label', 'model', 'value', 'rest', 'diff', 'games', 'p', 'q', 'q_headline']
PAIRS_COLS = ['game', 'metric', 'label', 'a', 'b', 'diff', 'games_both', 'p', 'q', 'q_headline']
SUMMARY_COLS = ['game', 'level', 'axis', 'metric', 'label', 'name', 'better', 'headline', 'p_models', 'reliability']
CROSS_COLS = ['name', 'mafia', 'avalon', 'rho', 'p', 'q']
ELO_COLS = ['game', 'model', 'solo', 'team_town', 'team_mafia', 'team_good', 'team_evil']


def _nanmean(seq):
    vals = [float(v) for v in seq if not is_nan(v)]
    return sum(vals) / len(vals) if vals else float('nan')


def write(out_dir, name, cols, rows):
    with open(os.path.join(out_dir, name), 'w', newline='', encoding='utf-8') as fh:
        w = csv.DictWriter(fh, fieldnames=cols, extrasaction='ignore', lineterminator='\n')
        w.writeheader()
        for r in rows:
            out_row = {}
            for k in cols:
                v = r.get(k)
                if v is None or (isinstance(v, float) and math.isnan(v)):
                    out_row[k] = ''
                elif isinstance(v, float):
                    out_row[k] = round(v, 6)
                else:
                    out_row[k] = v
            w.writerow(out_row)


def add_q(rows, spec, headline):
    """Benjamini-Hochberg q-values over the hierarchy family and over the headline family."""
    for name, family in (('q', spec), ('q_headline', headline)):
        idx = [k for k, r in enumerate(rows) if (r['game'], r['metric'], r['label']) in family]
        if not idx:
            continue
        adj, _ = bh([rows[k]['p'] for k in idx])
        for k, a in zip(idx, adj):
            rows[k][name] = float(a)


def run_pipeline(data_dir=None, out_dir=None, boot=10000, cache=True, write_report=True):
    t0 = time.time()
    common.set_paths(data_dir=data_dir, out_dir=out_dir)
    out = common.OUT
    os.makedirs(out, exist_ok=True)

    mg, ag = load(cache=cache)
    print('loaded', len(mg), 'Mafia and', len(ag), 'Avalon games in %.1fs' % (time.time() - t0))
    if not mg and not ag:
        raise SystemExit(f'error: no completed games found in {os.path.join(common.DATA, "derived")}')

    all_games = {'mafia': mg, 'avalon': ag}
    active = [kind for kind in ('mafia', 'avalon') if all_games[kind]]
    mods = {'mafia': mafia, 'avalon': avalon}
    models = list(common.MODELS)

    perms = min(5000, max(int(boot), 50))
    splits = min(500, max(int(boot), 50))
    elo_orders = min(500, max(int(boot), 50))

    accs, info, stats = {}, {}, {}
    for kind in active:
        accs[kind] = Acc()
        info[kind] = mods[kind].run(all_games[kind], accs[kind])
        stats[kind] = Stats(accs[kind], all_games[kind], boot=boot)

    spec = {(e['game'], e['metric'], e['label']) for kind in active for e in entries(kind)}
    headline = {(e['game'], e['metric'], e['label']) for kind in active for e in entries(kind) if e['headline']}
    missing = [k for k in spec if not any((k[1], k[2], m) in stats[k[0]].v for m in models + ['all'])]
    if missing:
        print('WARNING: hierarchy metrics without data:', len(missing))

    cells, rest, pairs, summary = [], [], [], []
    for kind in active:
        st = stats[kind]
        for r in st.cells():
            cells.append(dict(r, game=kind))
        if len(models) >= 2:
            for metric, label in sorted({(k[0], k[1]) for k in st.v if k[2] in models}):
                rest += [dict(r, game=kind) for r in st.vs_rest(metric, label)]
                pairs += [dict(r, game=kind) for r in st.pairs(metric, label)]
        for e in entries(kind):
            if not any((e['metric'], e['label'], m) in st.v for m in models):
                continue
            p_models = st.omnibus(e['metric'], e['label'], perms=perms) if len(models) >= 2 else None
            rel = st.reliability(e['metric'], e['label'], splits=splits) if len(models) >= 4 else None
            summary.append(dict(
                game=kind, level=e['level'], axis=e['axis'], metric=e['metric'], label=e['label'],
                name=e['name'], better=e['better'], headline=int(e['headline']),
                p_models=p_models, reliability=rel,
            ))
        print(kind, 'done in %.1fs' % (time.time() - t0))
    add_q(rest, spec, headline)
    add_q(pairs, spec, headline)

    # rank agreement of the models between the two games (only when both games and >=2 models exist)
    cross = []
    if 'mafia' in stats and 'avalon' in stats and len(models) >= 2:
        for name, mk, ak in CROSS_GAME:
            a = [_nanmean(stats['mafia'].v[mk + (m,)]) if mk + (m,) in stats['mafia'].v else float('nan') for m in models]
            b = [_nanmean(stats['avalon'].v[ak + (m,)]) if ak + (m,) in stats['avalon'].v else float('nan') for m in models]
            if any(is_nan(v) for v in a) or any(is_nan(v) for v in b):
                continue
            rho, p = spearman_exact(a, b)
            if is_nan(rho):
                continue
            cross.append(dict(name=name, mafia='%s[%s]' % mk, avalon='%s[%s]' % ak, rho=rho, p=p))
        if cross:
            qs, _ = bh([r['p'] for r in cross])
            for r, qv in zip(cross, qs):
                r['q'] = float(qv)

    elo = []
    if len(models) >= 2:
        for kind, side in (('mafia', mafia.side), ('avalon', avalon.side)):
            if kind not in active:
                continue
            te = outcome.team_elo(all_games[kind], side, orders=elo_orders)
            so = outcome.solo_elo(all_games[kind], side, orders=elo_orders)
            for m in models:
                if m not in so:
                    continue
                row = dict(game=kind, model=m, solo=so[m])
                for s, v in te.items():
                    row['team_' + s] = v.get(m)
                elo.append(row)

    write(out, 'cells.csv', CELL_COLS, cells)
    write(out, 'vs_rest.csv', VS_REST_COLS, rest)
    write(out, 'pairs.csv', PAIRS_COLS, pairs)
    write(out, 'summary.csv', SUMMARY_COLS, summary)
    write(out, 'crossgame.csv', CROSS_COLS, cross)
    write(out, 'elo.csv', ELO_COLS, elo)
    q = outcome.quality(data_dir=common.DATA)
    q_cols = list(q[0].keys()) if q else outcome.QUALITY_COLS
    write(out, 'quality.csv', q_cols, q)

    with open(os.path.join(out, 'pergame.pkl'), 'wb') as fh:
        pickle.dump(dict(
            cells={k: {key: dict(per) for key, per in a.cells.items()} for k, a in accs.items()},
            games={k: [(g.id, g.index, g.winner) for g in all_games[k]] for k in active},
            info=info,
        ), fh)

    all_metrics.write_all_metrics(out_dir=out)
    if write_report:
        report.generate_report(out_dir=out, game_counts={k: len(all_games[k]) for k in active})

    print(len(cells), 'cells,', len(rest), 'model-vs-rest tests,', len(pairs),
          'pair tests; %.1fs' % (time.time() - t0))
    return 0


def parse_args(argv=None):
    ap = argparse.ArgumentParser(description='Run the SocialLens statistical metric pipeline.')
    ap.add_argument('--data', default=None,
                    help='Dataset directory containing derived/*.jsonl (default: $SOCIAL_SIM_DATA or ./data).')
    ap.add_argument('--out', default=None,
                    help='Output directory for CSVs and METRICS.md (default: $SOCIAL_SIM_OUT or analysis/out).')
    ap.add_argument('--boot', type=int, default=10000,
                    help='Bootstrap replicates over games (default: 10000).')
    ap.add_argument('--no-cache', action='store_true',
                    help='Disable reading/writing <out>/cache.pkl.')
    ap.add_argument('--no-report', action='store_true',
                    help='Skip generating METRICS.md.')
    return ap.parse_args(argv)


def main(argv=None):
    args = parse_args(argv)
    return run_pipeline(
        data_dir=args.data,
        out_dir=args.out,
        boot=args.boot,
        cache=not args.no_cache,
        write_report=not args.no_report,
    )


if __name__ == '__main__':
    sys.exit(main())
