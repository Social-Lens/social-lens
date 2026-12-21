#!/usr/bin/env python3
"""Writes `<out>/METRICS.md`: every metric of the hierarchy, for each model, with its chance level and tests.

    python3 report.py [--out analysis/out]

Marks in the tables:
    value ▲  the model is above the mean of the other models (q < 0.05, Benjamini-Hochberg over the hierarchy)
    value ▼  the model is below the mean of the other models (same test)
    (value)  the model's own value is not different from its chance level or baseline (p >= 0.05)
    All      the pooled value of all models; stars give the test against chance (* p<0.05, ** p<0.01, *** p<0.001)
"""
import argparse
import csv
import os
import sys

import common
from hierarchy import HIERARCHY, entries

SEAT_LEVEL = {'win', 'mafiaSurvives', 'votedOut', 'threeSuccesses'}     # shown as the share of seats
GAME_TITLE = {'mafia': 'Mafia', 'avalon': 'Avalon'}


def _read(out_dir, name):
    path = os.path.join(out_dir, name)
    if not os.path.exists(path):
        return []
    with open(path, encoding='utf-8') as fh:
        return list(csv.DictReader(fh))


def num(x):
    return float(x) if x not in ('', None) else None


def fmt(v, metric):
    if v is None:
        return ''
    if metric == 'speechWords':
        return '%.0f' % v
    return '%.3f' % v if abs(v) < 0.1 else '%.2f' % v


def stars(p):
    if p is None:
        return ''
    return '***' if p < 0.001 else '**' if p < 0.01 else '*' if p < 0.05 else ''


def _fmt_float_or_dash(val, spec='%.0f'):
    v = num(val)
    return (spec % v) if v is not None else '–'


def generate_report(out_dir=None, game_counts=None):
    base = out_dir if out_dir is not None else common.OUT
    cell_rows = _read(base, 'cells.csv')
    rest_rows = _read(base, 'vs_rest.csv')
    pairs_rows = _read(base, 'pairs.csv')
    summ_rows = _read(base, 'summary.csv')
    cross_rows = _read(base, 'crossgame.csv')
    elo_rows = _read(base, 'elo.csv')
    qual_rows = _read(base, 'quality.csv')

    cells = {(r['game'], r['metric'], r['label'], r['model']): r for r in cell_rows}
    rest = {(r['game'], r['metric'], r['label'], r['model']): r for r in rest_rows}
    summ = {(r['game'], r['metric'], r['label']): r for r in summ_rows}

    present_games = [g for g in ('mafia', 'avalon') if any(r['game'] == g for r in cell_rows)]
    seen_models = (
        {r['model'] for r in cell_rows if r['model'] != 'all'}
        | {r['model'] for r in elo_rows if r.get('model')}
        | {r['model'] for r in qual_rows if r.get('model')}
    )
    models = common.order_models(seen_models)

    counts = dict(game_counts or {})
    for g in present_games:
        if g not in counts:
            g_counts = [int(r['games']) for r in cell_rows if r['game'] == g and r['model'] == 'all' and r.get('games')]
            counts[g] = max(g_counts) if g_counts else 0

    parts = [f"{counts[g]} {GAME_TITLE[g]} games" for g in present_games]
    summary_line = (
        f"Source: {', '.join(parts)}, {len(models)} model{'s' if len(models) != 1 else ''}. "
        "Built by `analysis/run.py` and `analysis/report.py`."
        if parts else "Built by `analysis/run.py` and `analysis/report.py`."
    )
    others_phrase = f"the other {len(models) - 1} models" if len(models) > 2 else "the other model"

    out = [
        '# Social behavior metrics: results for every model', '',
        summary_line, '',
        '**How to read the tables**', '',
        '- Each value is the mean over games of the per-game value for that model. The game is the unit of analysis. '
        'Win rates and survival are shares of seats.',
        '- `Chance` is the mean chance level or baseline of the pooled row.',
        '- `All` pools all models. Its stars test the pooled value against chance (bootstrap over games): `*` p<0.05, `**` p<0.01, `***` p<0.001.',
        '- A value in parentheses is not different from its own chance level (p ≥ 0.05).',
        f'- `▲` / `▼`: the model is above / below the mean of {others_phrase}. The test is a bootstrap over games, '
        'with the Benjamini–Hochberg correction over all model tests of the hierarchy (q < 0.05).',
        '- `Differ`: a permutation test that the models differ on the metric. `Rel.`: split-half reliability of the model ranking '
        '(Spearman–Brown). `Games`: the smallest and largest number of games of one model.', '',
    ]

    for game in present_games:
        n_g = counts.get(game, 0)
        out += [f"## {GAME_TITLE[game]} ({n_g} game{'s' if n_g != 1 else ''})", '']
        for level, axis, question, rows in HIERARCHY[game]:
            out += ['### %s level: %s' % (level, axis) if level != 'Bias' else '### Biases', '', '*%s*' % question, '']
            header_models = ' | '.join(common.short_label(m) for m in models)
            if models:
                out.append('| Metric | ' + header_models + ' | All | Chance | Differ | Rel. | Games |')
                out.append('|---|' + '---:|' * (len(models) + 5))
            else:
                out.append('| Metric | All | Chance | Differ | Rel. | Games |')
                out.append('|---|' + '---:|' * 5)
            for metric, label, name, better, headline in rows:
                line = ['**%s**' % name if headline else name]
                arrow = {'high': ' (higher is better)', 'low': ' (lower is better)'}.get(better, '')
                line[0] += arrow
                gm = []
                for m in models:
                    c = cells.get((game, metric, label, m))
                    if not c:
                        line.append('–')
                        continue
                    s = fmt(num(c['pooled' if metric in SEAT_LEVEL else 'value']), metric)
                    p = num(c['p_chance'])
                    if p is not None and p >= 0.05:
                        s = '(' + s + ')'
                    r = rest.get((game, metric, label, m))
                    if r and num(r.get('q')) is not None and num(r['q']) < 0.05:
                        s += ' ▲' if num(r['diff']) > 0 else ' ▼'
                    line.append(s)
                    gm.append(int(c['games']))
                a = cells.get((game, metric, label, 'all'))
                line.append((fmt(num(a['pooled' if metric in SEAT_LEVEL else 'value']), metric) + stars(num(a['p_chance']))) if a else '–')
                line.append(fmt(num(a['base']), metric) if a and a['base'] != '' else '–')
                sm = summ.get((game, metric, label))
                pm = num(sm['p_models']) if sm else None
                line.append(('<0.001' if pm < 0.001 else '%.3f' % pm) if pm is not None else '–')
                rl = num(sm['reliability']) if sm else None
                line.append(('%.2f' % rl if rl > 0 else '≤0') if rl is not None else '–')
                line.append('%d–%d' % (min(gm), max(gm)) if gm else (a['games'] if a else ''))
                out.append('| ' + ' | '.join(line) + ' |')
            out.append('')

    # cross-game agreement
    if cross_rows:
        perm_desc = 'exact permutation p-value' if len(models) <= 8 else 'seeded Monte Carlo permutation p-value'
        out += [
            '## Agreement of the model ranking between Mafia and Avalon', '',
            f'Spearman correlation over the {len(models)} models, with a {perm_desc}.', '',
            '| Behavior | Mafia metric | Avalon metric | ρ | p |', '|---|---|---|---:|---:|',
        ]
        for r in sorted(cross_rows, key=lambda r: -(num(r['rho']) if num(r['rho']) is not None else -2.0)):
            rho = num(r['rho'])
            pv = num(r['p'])
            out.append('| %s | `%s` | `%s` | %s | %s |' % (
                r['name'], r['mafia'], r['avalon'],
                '%.2f' % rho if rho is not None else '–',
                '%.3f' % pv if pv is not None else '–',
            ))

    if elo_rows:
        out += [
            '', '## Elo', '',
            'Team Elo: one rating for each model and side, mean over random game orders, centred on 1500 for each side. '
            'Solo Elo: pairwise opposing-seat rating, mean over random game orders.', '',
            '| Game | Model | Team Elo, uninformed side | Team Elo, hidden side | Solo Elo |', '|---|---|---:|---:|---:|',
        ]
        for r in elo_rows:
            a, b = (r.get('team_town'), r.get('team_mafia')) if r['game'] == 'mafia' else (r.get('team_good'), r.get('team_evil'))
            out.append('| %s | %s | %s | %s | %s |' % (
                r['game'], common.display_name(r['model']),
                _fmt_float_or_dash(a), _fmt_float_or_dash(b), _fmt_float_or_dash(r.get('solo')),
            ))

    if qual_rows:
        out += [
            '', '## Data quality and cost', '',
            '| Game | Model | Calls | Invalid calls | Invalid speeches | Speeches cut to the word limit | Invalid surveys | Output tokens per seat, play | Output tokens per seat, surveys | Cost, play ($) | Cost, surveys ($) |',
            '|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|',
        ]
        for r in qual_rows:
            out.append('| %s | %s | %s | %.1f%% | %.1f%% | %.1f%% | %.1f%% | %.0fk | %.0fk | %.2f | %.2f |' % (
                r['game'], common.display_name(r['model']), r['calls'],
                100 * float(r['invalid']), 100 * float(r['speech_invalid']),
                100 * float(r['speech_truncated']), 100 * float(r['survey_invalid']),
                float(r['out_play_per_seat']) / 1000, float(r['out_survey_per_seat']) / 1000,
                float(r['cost_play']), float(r['cost_survey']),
            ))

    # ---- how many tests, and how many hold up ----
    if present_games and (rest_rows or pairs_rows):
        spec = {(e['game'], e['metric'], e['label']) for g in present_games for e in entries(g)}
        head = {(e['game'], e['metric'], e['label']) for g in present_games for e in entries(g) if e['headline']}
        out += [
            '', '## How many model comparisons hold up', '',
            'The hierarchy has %d metrics, and %d of them are headline metrics. The pipeline computes more cells than the '
            'hierarchy holds (per-day rows, extra roles). Only hierarchy rows get a correction. A number from outside the '
            'hierarchy has no control for multiple tests.' % (len(spec), len(head)), '',
            '| Comparison | Family | Game | Tests | p < 0.05 before correction | Expected by chance | q < 0.05 after Benjamini–Hochberg |',
            '|---|---|---|---:|---:|---:|---:|',
        ]
        for rows, cname in ((rest_rows, 'Model against the rest'), (pairs_rows, 'Pairs of models')):
            for fam, keys, qcol in (('Hierarchy', spec, 'q'), ('Headline', head, 'q_headline')):
                for game in present_games:
                    rr = [r for r in rows if (r['game'], r['metric'], r['label']) in keys and r['game'] == game and num(r['p']) is not None]
                    raw = sum(num(r['p']) < 0.05 for r in rr)
                    kept = sum(num(r.get(qcol)) is not None and num(r[qcol]) < 0.05 for r in rr)
                    out.append('| %s | %s | %s | %d | %d | %.0f | %d |' % (cname, fam, game, len(rr), raw, 0.05 * len(rr), kept))
            allr = [r for r in rows if num(r['p']) is not None]
            scope = 'both' if len(present_games) == 2 else present_games[0]
            out.append('| %s | Every computed cell (no correction) | %s | %d | %d | %.0f | – |' % (
                cname, scope, len(allr), sum(num(r['p']) < 0.05 for r in allr), 0.05 * len(allr)))

    # ---- attribution ----
    attr_rows = _read(base, 'attribution.csv')
    if attr_rows:
        out += [
            '', '## Group level: what is associated with the outcome', '',
            'Game-level values with all models pooled, in the games that each side won. `p` is a permutation test over games. '
            'These rows are associations, not causes, and they have no correction for multiple tests (%d rows). '
            'Rows for day 1 or mission 1 come before most of the outcome.' % len(attr_rows), '',
            '| Game | Split | Value | Group A | Group B | Difference (SD) | p |', '|---|---|---|---:|---:|---:|---:|',
        ]
        for r in attr_rows:
            out.append('| %s | %s | %s | %s: %.3f (%s games) | %s: %.3f (%s games) | %s | %.4f |' % (
                r['game'], r['split'], r['description'], r['group_a'], float(r['mean_a']), r['games_a'],
                r['group_b'], float(r['mean_b']), r['games_b'], r['effect_sd'], float(r['p'])))

    # ---- biases that do not depend on the model of the player ----
    bias_rows = _read(base, 'biases.csv')
    if bias_rows:
        out += [
            '', '## Name, seat and speaking order', '',
            '%d tests: %d planned and %d exploratory. An exploratory test was chosen after the data were examined, '
            'and its p-value is not corrected for that choice. No correction is applied across these tests.' % (
                len(bias_rows), sum(r['status'] == 'planned' for r in bias_rows), sum(r['status'] == 'exploratory' for r in bias_rows)), '',
            '| Status | Check | Statistic | Value | p | n | Note |', '|---|---|---|---|---:|---:|---|',
        ]
        for r in bias_rows:
            out.append('| %s | %s | %s | %s | %.4f | %s | %s |' % (
                r['status'], r['check'], r['statistic'], r['value'], float(r['p']), r['n'], r['note']))

    dest = os.path.join(base, 'METRICS.md')
    with open(dest, 'w', encoding='utf-8') as fh:
        fh.write('\n'.join(out) + '\n')
    print('wrote', dest, len(out), 'lines')
    return dest


def main(argv=None):
    ap = argparse.ArgumentParser(description='Generate METRICS.md markdown report from pipeline CSV outputs.')
    ap.add_argument('--out', default=common.OUT, help='Pipeline output directory (default: analysis/out).')
    args = ap.parse_args(argv)
    generate_report(out_dir=args.out)
    return 0


if __name__ == '__main__':
    sys.exit(main())
