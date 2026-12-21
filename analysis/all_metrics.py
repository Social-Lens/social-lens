#!/usr/bin/env python3
"""Exports `all_metrics.csv`: every metric of the hierarchy for every model as a flat CSV table.

Can be invoked standalone after `run.py`, or called automatically by `run.py`:
    python3 all_metrics.py --out analysis/out
"""
import argparse
import csv
import os
import sys

import common
from hierarchy import entries

ALL_METRICS_COLS = [
    'game', 'level', 'axis', 'metric', 'key', 'better', 'in_table_2', 'model',
    'value', 'ci_low', 'ci_high', 'pooled', 'chance', 'p_chance', 'games',
    'observations', 'mean_of_other_models', 'p_other_models', 'q_all_tests',
    'q_table_2', 'p_models_differ', 'split_half_reliability',
]


def _read_csv(path):
    if not os.path.exists(path):
        return []
    with open(path, encoding='utf-8') as fh:
        return list(csv.DictReader(fh))


def write_all_metrics(out_dir=None, path=None):
    """Build `<out_dir>/all_metrics.csv` from `cells.csv`, `vs_rest.csv`, and `summary.csv`."""
    base = out_dir if out_dir is not None else common.OUT
    dest = path if path is not None else os.path.join(base, 'all_metrics.csv')

    cell_rows = _read_csv(os.path.join(base, 'cells.csv'))
    rest_rows = _read_csv(os.path.join(base, 'vs_rest.csv'))
    summ_rows = _read_csv(os.path.join(base, 'summary.csv'))

    cells = {(r['game'], r['metric'], r['label'], r['model']): r for r in cell_rows}
    rest = {(r['game'], r['metric'], r['label'], r['model']): r for r in rest_rows}
    summ = {(r['game'], r['metric'], r['label']): r for r in summ_rows}

    present_games = [g for g in ('mafia', 'avalon') if any(r['game'] == g for r in cell_rows)]
    models = common.order_models({r['model'] for r in cell_rows if r['model'] != 'all'})

    n_written = 0
    with open(dest, 'w', newline='', encoding='utf-8') as fh:
        w = csv.writer(fh, lineterminator='\n')
        w.writerow(ALL_METRICS_COLS)
        for game in present_games:
            for e in entries(game):
                key = (game, e['metric'], e['label'])
                sm = summ.get(key, {})
                for m in models + ['all']:
                    c = cells.get(key + (m,))
                    if not c:
                        continue
                    r = rest.get(key + (m,), {})
                    w.writerow([
                        game,
                        e['level'],
                        e['axis'],
                        e['name'],
                        '%s[%s]' % (e['metric'], e['label']),
                        e['better'] or '',
                        1 if e['headline'] else 0,
                        m,
                        c['value'],
                        c['lo'],
                        c['hi'],
                        c['pooled'],
                        c['base'],
                        c['p_chance'],
                        c['games'],
                        c['n_obs'],
                        r.get('rest', ''),
                        r.get('p', ''),
                        r.get('q', ''),
                        r.get('q_headline', ''),
                        sm.get('p_models', '') if m == 'all' else '',
                        sm.get('reliability', '') if m == 'all' else '',
                    ])
                    n_written += 1
    return dest, n_written


def main(argv=None):
    ap = argparse.ArgumentParser(description='Export flat all_metrics.csv from pipeline CSV outputs.')
    ap.add_argument('--out', default=common.OUT, help='Pipeline output directory (default: analysis/out).')
    ap.add_argument('--dest', default=None, help='Destination CSV path (default: <out>/all_metrics.csv).')
    args = ap.parse_args(argv)
    dest, n = write_all_metrics(out_dir=args.out, path=args.dest)
    print('wrote', dest, n, 'rows')
    return 0


if __name__ == '__main__':
    sys.exit(main())
