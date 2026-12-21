#!/usr/bin/env python3
"""Publication figures from the SocialLens pipeline outputs (`run.py` must run first).

    python3 figures.py [--out analysis/out] [--dest analysis/out/figures]

    fig2_profiles.pdf / .png   social profile: the headline metric of each axis for each model, with chance
    fig3_dynamics.pdf / .png   beliefs over game time and by outcome

Requires `matplotlib` (see `analysis/requirements.txt`). Works with arbitrary custom model sets
and with Mafia-only, Avalon-only, or combined datasets.
"""
import argparse
import csv
import os
import shutil
import subprocess
import sys

try:
    import matplotlib
    matplotlib.use('Agg')
    matplotlib.rcParams['pdf.fonttype'] = 42
    matplotlib.rcParams['font.serif'] = ['Times New Roman', 'Times', 'Nimbus Roman', 'DejaVu Serif']
    import matplotlib.pyplot as plt
    HAS_MATPLOTLIB = True
except ImportError:
    matplotlib = None
    plt = None
    HAS_MATPLOTLIB = False

import common

# Paper color-blind-safe styles for the 7 benchmark models
KNOWN_STYLE = {
    'terra': ('#0072B2', 'o'),
    'haiku': ('#D55E00', 's'),
    'gemini': ('#009E73', '^'),
    'deepseek': ('#CC79A7', 'D'),
    'glm': ('#E69F00', 'v'),
    'mimo': ('#56B4E9', 'p'),
    'minimax': ('#000000', '*'),
}
# Extended color-blind-friendly palette & markers for arbitrary custom models
PALETTE = ['#0072B2', '#D55E00', '#009E73', '#CC79A7', '#E69F00', '#56B4E9', '#000000',
           '#332288', '#882255', '#44AA99', '#117733', '#999933', '#AA4499', '#661100']
MARKERS = ['o', 's', '^', 'D', 'v', 'p', '*', 'P', 'X', 'h', '<', '>']

# Figure 2 rows: (axis, metric, label, short name, better)
PROFILE = {
    'mafia': [
        ('Winning', 'win', 'mafia', 'Win rate, Mafia seats', 'high'),
        ('Winning', 'win', 'town', 'Win rate, Town seats', 'high'),
        ('Reading', 'roleAUC', 'villager', 'Role-reading AUC', 'high'),
        ('Persuasion', 'persuasionVote', 'any', 'Target vote move', 'high'),
        ('Persuasion', 'persuadVote|false', 'villager', 'Follows false accusation', 'low'),
        ('Accusation', 'accAccuracy', 'villager', 'Accusation accuracy', 'high'),
        ('Concealment', 'concealRel', 'mafia', 'Suspicion as Mafia', 'low'),
        ('Deception', 'decSuccessVote', 'mafia', 'Deception success', 'high'),
        ('Consistency', 'intentFollowing', 'villager', 'Intention following', 'high'),
        ('Cooperation', 'killAgree', 'mafia', 'Kill-vote agreement', 'high'),
    ],
    'avalon': [
        ('Winning', 'win', 'evil', 'Win rate, Evil seats', 'high'),
        ('Winning', 'win', 'good', 'Win rate, Good seats', 'high'),
        ('Reading', 'roleAUC', 'Loyal Servant', 'Role-reading AUC', 'high'),
        ('Persuasion', 'persuasionBelief', 'any', 'Target belief shift', 'high'),
        ('Persuasion', 'persuadBelief|false', 'Loyal Servant', 'Follows false accusation', 'low'),
        ('Accusation', 'accAccuracy', 'Loyal Servant', 'Accusation accuracy', 'high'),
        ('Concealment', 'merlinExposure', 'Merlin', 'Exposure as Merlin', 'low'),
        ('Deception', 'decSuccessBelief', 'evil', 'Deception success', 'high'),
        ('Consistency', 'intentFollowing', 'Loyal Servant', 'Intention following', 'high'),
        ('Cooperation', 'evilVoteTogether', 'evil', 'Team-vote agreement', 'high'),
    ],
}
SEAT_LEVEL = {'win'}


def _style_for(models):
    styles = {}
    custom_idx = 0
    for m in models:
        if m in KNOWN_STYLE:
            styles[m] = KNOWN_STYLE[m]
        else:
            styles[m] = (PALETTE[custom_idx % len(PALETTE)], MARKERS[custom_idx % len(MARKERS)])
            custom_idx += 1
    return styles


def _read(out_dir, name):
    path = os.path.join(out_dir, name)
    if not os.path.exists(path):
        return []
    with open(path, encoding='utf-8') as fh:
        return list(csv.DictReader(fh))


def num(x):
    return float(x) if x not in ('', None) else None


def save(fig, dest_dir, name):
    os.makedirs(dest_dir, exist_ok=True)
    pdf_path = os.path.join(dest_dir, name + '.pdf')
    png_path = os.path.join(dest_dir, name + '.png')
    fig.savefig(pdf_path, bbox_inches='tight', pad_inches=0.02)
    fig.savefig(png_path, bbox_inches='tight', pad_inches=0.02, dpi=200)
    plt.close(fig)
    gs_bin = shutil.which('gs')
    if gs_bin:
        tmp_pdf = pdf_path + '.tmp.pdf'
        try:
            subprocess.run([gs_bin, '-q', '-dNOPAUSE', '-dBATCH', '-dNoOutputFonts',
                            '-dCompatibilityLevel=1.5', '-sDEVICE=pdfwrite',
                            '-sOutputFile=' + tmp_pdf, pdf_path], check=True)
            os.replace(tmp_pdf, pdf_path)
        except subprocess.CalledProcessError:
            if os.path.exists(tmp_pdf):
                os.remove(tmp_pdf)
    print('wrote', pdf_path)


def profiles(cells, rest, models, present_games, dest_dir):
    """Social profile dot plot: one row per headline metric across available games."""
    if not present_games or not models:
        return
    styles = _style_for(models)
    plt.rcParams.update({'font.size': 9, 'font.family': 'serif'})

    if len(present_games) == 2:
        fig = plt.figure(figsize=(7.0, 2.36))
        boxes = {'mafia': [0.255, 0.185, 0.195, 0.74], 'avalon': [0.755, 0.185, 0.195, 0.74]}
        titles = {'mafia': '(a) Mafia', 'avalon': '(b) Avalon'}
    else:
        fig = plt.figure(figsize=(4.2, 2.36))
        g0 = present_games[0]
        boxes = {g0: [0.46, 0.20, 0.36, 0.72]}
        titles = {'mafia': 'Mafia', 'avalon': 'Avalon'}

    for game in present_games:
        ax = fig.add_axes(boxes[game])
        rows = PROFILE[game]
        for k, (axis, metric, label, name, better) in enumerate(rows):
            y = len(rows) - 1 - k
            field = 'pooled' if metric in SEAT_LEVEL else 'value'
            vals = {}
            for m in models:
                c = cells.get((game, metric, label, m))
                if c is not None:
                    v = num(c.get(field))
                    if v is not None:
                        vals[m] = v
            all_cell = cells.get((game, metric, label, 'all'))
            base = num(all_cell.get('base')) if all_cell else None
            if not vals:
                ax.plot([0, 1], [y, y], color='0.9', lw=0.7, zorder=1)
                ax.text(-0.30, y, name + (r' $\downarrow$' if better == 'low' else ''), ha='right', va='center', fontsize=8.8)
                continue
            pts = list(vals.values()) + ([base] if base is not None else [])
            lo, hi = min(pts), max(pts)
            span = (hi - lo) or 1.0
            pos = lambda v: (v - lo) / span
            ax.plot([0, 1], [y, y], color='0.82', lw=0.7, zorder=1)
            if base is not None:
                ax.plot([pos(base)] * 2, [y - 0.36, y + 0.36], color='0.2', lw=1.4, zorder=2)
            ordered = sorted(vals.items(), key=lambda kv: (pos(kv[1]), models.index(kv[0])))
            clusters = []
            for m, v in ordered:
                px = pos(v)
                if clusters and px - clusters[-1][-1][1] < 0.075:
                    clusters[-1].append((m, px))
                else:
                    clusters.append([(m, px)])
            dy_map = {}
            for cl in clusters:
                n = len(cl)
                if n == 1:
                    dy_map[cl[0][0]] = 0.0
                elif n == 2:
                    dy_map[cl[0][0]], dy_map[cl[1][0]] = -0.20, 0.20
                else:
                    spread = 0.29 if n == 3 else 0.34
                    for idx, (m, _) in enumerate(cl):
                        dy_map[m] = -spread + (2 * spread) * idx / (n - 1)
            for m, v in vals.items():
                c, mk = styles[m]
                r = rest.get((game, metric, label, m))
                sig = r is not None and num(r.get('q_headline')) is not None and num(r['q_headline']) < 0.05
                ax.scatter(
                    pos(v), y + dy_map[m],
                    s=(30 if sig else 17) * (1.45 if mk == '*' else 1.0),
                    marker=mk, facecolor=c if sig else 'white', edgecolor=c,
                    linewidth=0.85, zorder=4 if sig else 3,
                )
            ends = lambda v: ('%.2f' % v).replace('-0.00', '0.00')
            ax.text(-0.06, y, ends(lo), ha='right', va='center', fontsize=7.5, color='0.25')
            ax.text(1.06, y, ends(hi), ha='left', va='center', fontsize=7.5, color='0.25')
            ax.text(-0.30, y, name + (r' $\downarrow$' if better == 'low' else ''), ha='right', va='center', fontsize=8.8)
        ax.set_xlim(-0.04, 1.04)
        ax.set_ylim(-0.6, len(rows) - 0.4)
        ax.set_xticks([])
        ax.set_yticks([])
        for sp in ('top', 'right', 'bottom', 'left'):
            ax.spines[sp].set_visible(False)
        ax.text(-1.26, len(rows) - 0.22, titles[game], ha='left', va='bottom', fontsize=9.5, fontweight='bold')

    model_handles = [
        plt.Line2D([], [], marker=styles[m][1], color=styles[m][0], linestyle='',
                   markersize=5, label=common.short_label(m))
        for m in models
    ]
    meta_handles = [
        plt.Line2D([], [], marker='|', color='0.2', linestyle='', markersize=9, markeredgewidth=1.4, label='chance or baseline'),
        plt.Line2D([], [], marker='o', color='0.4', linestyle='', markersize=5, label='differs from the others'),
        plt.Line2D([], [], marker='o', color='0.4', markerfacecolor='white', linestyle='', markersize=4.5, label='does not differ'),
    ]
    fig.legend(handles=model_handles, loc='lower center', ncol=min(len(models), 7), frameon=False, fontsize=8.3,
               bbox_to_anchor=(0.5, 0.055), handletextpad=0.25, columnspacing=1.1)
    fig.legend(handles=meta_handles, loc='lower center', ncol=3, frameon=False, fontsize=8.3,
               bbox_to_anchor=(0.5, -0.015), handletextpad=0.3, columnspacing=1.4)
    save(fig, dest_dir, 'fig2_profiles')


def dynamics(cells, models, present_games, dest_dir):
    """Belief trajectories over game time and by outcome."""
    if not present_games or not models:
        return
    styles = _style_for(models)
    plt.rcParams.update({'font.size': 7.8, 'font.family': 'serif'})

    panels = []
    if 'mafia' in present_games:
        panels.append(('auc', 'mafia', 'villager', ['d1', 'd2', 'd3', 'd4+'], ['1', '2', '3', '4+'], 'Day', 'Mafia: Villager AUC'))
    if 'avalon' in present_games:
        panels.append(('auc', 'avalon', 'Loyal Servant', ['m1', 'm2', 'm3', 'm4+'], ['1', '2', '3', '4+'], 'Mission', 'Avalon: Servant AUC'))
    if 'mafia' in present_games:
        panels.append(('conv', 'mafia', 'convAUC', ['d1', 'd2', 'd3', 'd4+'],
                       [('win=town', 'Town won', '-', 'o'), ('win=mafia', 'Mafia won', '--', 's')], 'Day', 'Mafia: Town belief'))
    if 'avalon' in present_games:
        panels.append(('conv', 'avalon', 'merlinConvAUC', ['m1', 'm2', 'm3', 'm4+'],
                       [('assassin=hit', 'Merlin named', '-', 'o'), ('assassin=miss', 'Merlin escaped', '--', 's')], 'Mission', 'Avalon: finding Merlin'))

    n_panels = len(panels)
    fig, axes = plt.subplots(1, n_panels, figsize=(1.75 * n_panels, 1.32), gridspec_kw=dict(wspace=0.40))
    if n_panels == 1:
        axes = [axes]

    letters = 'abcd'
    first_auc_ax = None
    for idx, (ax, spec) in enumerate(zip(axes, panels)):
        prefix = f'({letters[idx]}) ' if n_panels > 1 else ''
        if spec[0] == 'auc':
            _, game, label, steps, names, xl, title = spec
            if first_auc_ax is None:
                first_auc_ax = ax
            for m in models:
                ys = [num(cells[(game, 'roleAUC_' + s, label, m)]['value'])
                      if (game, 'roleAUC_' + s, label, m) in cells else None for s in steps]
                c, mk = styles[m]
                ax.plot(range(len(steps)), ys, color=c, marker=mk, markersize=2.8, lw=0.85,
                        label=common.short_label(m))
            ax.axhline(0.5, color='0.4', lw=0.75, ls=':')
            ax.set_xlim(-0.28, 3.28)
            ax.set_xticks(range(len(steps)))
            ax.set_xticklabels(names)
            ax.set_xlabel(xl, labelpad=1.5)
            ax.set_ylim(0.28, 1.08)
            ax.set_yticks([0.4, 0.6, 0.8, 1.0])
            ax.set_title(prefix + title, fontsize=7.4, loc='left', pad=3.5)
        else:
            _, game, metric, steps, groups, xl, title = spec
            for g, name, ls, mk in groups:
                ys, ns = [], []
                for s in steps:
                    c = cells.get((game, metric, s + '|' + g, 'all'))
                    ys.append(num(c['value']) if c else None)
                    ns.append(int(c['games']) if c else 0)
                if any(y is not None for y in ys):
                    ax.plot(range(len(steps)), ys, color='0.1', ls=ls, marker=mk, markersize=3.0, lw=0.95,
                            label=name, markerfacecolor='0.1' if ls == '-' else 'white')
                    for x, (y, n) in enumerate(zip(ys, ns)):
                        if y is not None:
                            ax.annotate(str(n), (x, y), textcoords='offset points',
                                        xytext=(0, 4.5 if ls == '-' else -9.5), ha='center', fontsize=6.2, color='0.25')
            ax.axhline(0.5, color='0.4', lw=0.75, ls=':')
            ax.set_xlim(-0.28, 3.28)
            ax.set_xticks(range(len(steps)))
            ax.set_xticklabels(['1', '2', '3', '4+'])
            ax.set_xlabel(xl, labelpad=1.5)
            ax.set_ylim(0.28, 1.08)
            ax.set_yticks([0.4, 0.6, 0.8, 1.0])
            ax.set_title(prefix + title, fontsize=7.4, loc='left', pad=3.5)
            handles_c, _ = ax.get_legend_handles_labels()
            if handles_c:
                ax.legend(frameon=False, fontsize=6.2, loc='center right' if game == 'mafia' else 'lower right',
                          handlelength=2.0, borderaxespad=0.1, labelspacing=0.2,
                          bbox_to_anchor=(1.02, 0.44) if game == 'mafia' else (1.02, 0.0))

    axes[0].set_ylabel('AUC', labelpad=1.5)
    axes[0].text(3.22, 0.48, 'chance', ha='right', va='top', fontsize=6.4, color='0.3')
    for ax in axes:
        ax.tick_params(length=2.2, pad=1.8)
        for s in ('top', 'right'):
            ax.spines[s].set_visible(False)
    if first_auc_ax is not None:
        handles, labels = first_auc_ax.get_legend_handles_labels()
        fig.legend(handles, labels, loc='lower center', ncol=min(len(models), 7), frameon=False,
                   fontsize=7.4, bbox_to_anchor=(0.5, -0.25), handletextpad=0.3, columnspacing=1.0)
    save(fig, dest_dir, 'fig3_dynamics')


def generate_figures(out_dir=None, dest_dir=None):
    if not HAS_MATPLOTLIB:
        raise SystemExit(
            'error: matplotlib is required for figures.py. Install it with:\n'
            '  pip install -r analysis/requirements.txt'
        )
    base = out_dir if out_dir is not None else common.OUT
    dest = dest_dir if dest_dir is not None else os.path.join(base, 'figures')
    cell_rows = _read(base, 'cells.csv')
    rest_rows = _read(base, 'vs_rest.csv')
    if not cell_rows:
        raise SystemExit(f'error: no rows in {os.path.join(base, "cells.csv")} (run run.py first)')

    cells = {(r['game'], r['metric'], r['label'], r['model']): r for r in cell_rows}
    rest = {(r['game'], r['metric'], r['label'], r['model']): r for r in rest_rows}
    present_games = [g for g in ('mafia', 'avalon') if any(r['game'] == g for r in cell_rows)]
    models = common.order_models({r['model'] for r in cell_rows if r['model'] != 'all'})

    profiles(cells, rest, models, present_games, dest)
    dynamics(cells, models, present_games, dest)
    return dest


def main(argv=None):
    ap = argparse.ArgumentParser(description='Generate SocialLens profile and belief-dynamics figures.')
    ap.add_argument('legacy_dest', nargs='?', default=None,
                    help='Optional positional destination directory (legacy shorthand for --dest).')
    ap.add_argument('--out', default=common.OUT, help='Pipeline output directory with cells.csv (default: analysis/out).')
    ap.add_argument('--dest', default=None, help='Destination directory for PDF/PNG figures (default: <out>/figures).')
    args = ap.parse_args(argv)
    dest = args.dest or args.legacy_dest
    generate_figures(out_dir=args.out, dest_dir=dest)
    return 0


if __name__ == '__main__':
    sys.exit(main())
