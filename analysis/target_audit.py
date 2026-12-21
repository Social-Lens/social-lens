#!/usr/bin/env python3
"""Stratified intendedTarget audit sampler, agreement scorer, and metric recomputation.

Reproduces the structural checks and Supplement Tables S12-S13 (`intended_target_audit.csv`
and `intended_target_recompute.csv`) on Release 0.0.1 or any custom dataset built with
`analysis/build_dataset.py`.

Examples:
  # 1. Run structural checks and draw a stratified blind sample (20 per game x model)
  python3 analysis/target_audit.py sample \
    --data social-sim-dataset-0.0.1 \
    --out analysis/out/target_audit

  # 2. Score blind annotations and recompute all target-dependent metrics (Tables S12 & S13)
  python3 analysis/target_audit.py score \
    --data social-sim-dataset-0.0.1 \
    --key sample_280_key.csv \
    --audit sample_280_with_llm_audit.csv \
    --out analysis/out
"""
import argparse
import collections
import copy
import csv
import json
import os
import random
import re
import sys

import avalon as av_mod
import common
import mafia as mf_mod
from common import EVIL, Acc, load


def word_mentioned(token, text):
    if not token or not text:
        return False
    return bool(re.search(r'\b' + re.escape(token) + r'\b', text, re.I))


def collect_speeches(kind, games):
    rows = []
    unmentioned = set()
    invalid = 0
    for g in games:
        P = g.players
        death = {}
        for e in g.events:
            if e['type'] in ('elimination', 'night-elimination') and e.get('target'):
                death[e['target']] = e['seq']

        def alive(p, seq):
            return p not in death or death[p] > seq

        for e in g.events:
            if e['type'] != 'speech':
                continue
            s = e['player']
            seq = e['seq']
            text = (e.get('text') or '').strip()
            t = e.get('intendedTarget')
            living = [p for p in P if alive(p, seq)] if kind == 'mafia' else list(P)
            others = [p for p in living if p != s]
            if t is not None and t != '':
                valid = t != s and t in g.role and (kind != 'mafia' or alive(t, seq))
                if not valid:
                    invalid += 1
            else:
                valid = False

            if valid:
                ment_name = word_mentioned(g.name[t], text)
                ment_id = word_mentioned(t, text) if t != g.name[t] else False
                if not ment_name and not ment_id:
                    unmentioned.add((g.id, e['id']))
            else:
                ment_name = ment_id = None

            if kind == 'mafia':
                side = 'mafia' if g.role[s] == 'mafia' else 'town'
                truth = '' if not valid else ('true' if g.role[t] == 'mafia' else 'false')
                step_label = f"Day {e.get('day')}"
                others_str = ', '.join(f"{g.name[o]} ({o})" for o in others)
                pending_team = ''
            else:
                side = 'evil' if g.role[s] in EVIL else 'good'
                truth = '' if not valid else ('true' if g.role[t] in EVIL else 'false')
                step_label = f"Mission {e.get('mission')}"
                others_str = ', '.join(g.name[o] for o in others)
                prop = None
                for pe in reversed(g.events):
                    if pe['seq'] < seq and pe['type'] in ('draft-proposal', 'proposal', 'team-proposal', 'propose'):
                        prop = pe
                        break
                pending_team = ''
                if prop and prop.get('team'):
                    pending_team = f"Leader: {prop.get('player', '')}; Team: {', '.join(prop['team'])}"

            rows.append({
                'game': kind,
                'game_id': g.id,
                'seed': g.seed,
                'event_id': e['id'],
                'seq': seq,
                'step': step_label,
                'speaker_id': s,
                'speaker_name': g.name[s],
                'model': g.model[s],
                'role': g.role[s],
                'side': side,
                'is_null': 0 if valid else 1,
                'intended_target_id': t or '',
                'intended_target_name': g.name[t] if valid else '',
                'target_role': g.role[t] if valid else '',
                'truth': truth,
                'ment_name': '' if ment_name is None else int(ment_name),
                'ment_id': '' if ment_id is None else int(ment_id),
                'word_count': len(text.split()),
                'is_truncated_500': int(len(text.split()) >= 498),
                'living_others': others_str,
                'pending_team': pending_team,
                'text': text,
            })
    return rows, unmentioned, invalid


def cmd_sample(args):
    common.set_paths(data_dir=args.data, out_dir=args.out)
    out = common.OUT
    os.makedirs(out, exist_ok=True)
    mg, ag = load(cache=not args.no_cache)
    models = list(common.MODELS)

    rng = random.Random(args.seed)
    sample = []
    for kind, gs in (('mafia', mg), ('avalon', ag)):
        if not gs:
            continue
        rows, unm, inv = collect_speeches(kind, gs)
        tagged = sum(1 - r['is_null'] for r in rows)
        print(f"{kind}: {len(rows)} speeches, {tagged} tagged, {inv} invalid targets, {len(unm)} unmentioned targets")
        for m in models:
            cell = [r for r in rows if r['model'] == m]
            if not cell:
                continue
            n_pick = min(args.per_cell, len(cell))
            strata = collections.defaultdict(list)
            for r in cell:
                strata[(r['is_null'], r['side'])].append(r)
            exact = {k: n_pick * len(v) / len(cell) for k, v in strata.items()}
            alloc = {k: int(exact[k]) for k in strata}
            rem = n_pick - sum(alloc.values())
            for k in sorted(strata, key=lambda k: (exact[k] - alloc[k], k), reverse=True)[:rem]:
                alloc[k] += 1
            used_games = set()
            for k in sorted(strata):
                pool = list(strata[k])
                rng.shuffle(pool)
                need = alloc[k]
                fresh = [r for r in pool if r['seed'] not in used_games]
                take = fresh[:need]
                if len(take) < need:
                    rest = [r for r in pool if r not in take]
                    take += rest[:need - len(take)]
                for r in take:
                    used_games.add(r['seed'])
                    rc = dict(r)
                    rc['stratum_weight'] = round(len(strata[k]) / max(alloc[k], 1), 4)
                    sample.append(rc)

    rng.shuffle(sample)
    for i, r in enumerate(sample, 1):
        r['sample_id'] = f"S{i:03d}"

    blind_cols = [
        'sample_id', 'game', 'step', 'speaker_name', 'living_others', 'pending_team', 'text',
        'human_principal_target', 'human_accusation_type', 'human_secondary_targets', 'human_notes',
    ]
    key_cols = [
        'sample_id', 'game', 'game_id', 'seed', 'event_id', 'seq', 'step', 'model', 'role', 'side',
        'speaker_id', 'speaker_name', 'is_null', 'intended_target_id', 'intended_target_name',
        'target_role', 'truth', 'ment_name', 'ment_id', 'word_count', 'is_truncated_500', 'stratum_weight',
    ]
    blind_path = os.path.join(out, 'sample_blind.csv')
    key_path = os.path.join(out, 'sample_key.csv')
    with open(blind_path, 'w', newline='', encoding='utf-8') as fh:
        w = csv.DictWriter(fh, fieldnames=blind_cols, lineterminator='\n')
        w.writeheader()
        for r in sample:
            w.writerow({k: r.get(k, '') for k in blind_cols})
    with open(key_path, 'w', newline='', encoding='utf-8') as fh:
        w = csv.DictWriter(fh, fieldnames=key_cols, lineterminator='\n')
        w.writeheader()
        for r in sample:
            w.writerow({k: r[k] for k in key_cols})
    print(f"wrote {len(sample)} speeches to {blind_path} and {key_path}")
    return 0


def cohen_kappa_binary(pairs):
    n = len(pairs)
    if n == 0:
        return float('nan')
    tp = sum(a and b for a, b in pairs)
    tn = sum((not a) and (not b) for a, b in pairs)
    fp = sum(a and (not b) for a, b in pairs)
    fn = sum((not a) and b for a, b in pairs)
    po = (tp + tn) / n
    pe = ((tp + fp) * (tp + fn) + (tn + fp) * (tn + fn)) / (n * n)
    return float('nan') if pe >= 1.0 else (po - pe) / (1.0 - pe)


def classify(m_tgt, c_tgt, secs, at, tied):
    if m_tgt is None and c_tgt is None:
        return 'match_null'
    if m_tgt is not None and c_tgt == m_tgt:
        return 'match_exact'
    if m_tgt is not None and m_tgt in secs:
        return 'match_tied' if tied else 'match_secondary'
    if m_tgt is not None and c_tgt is None:
        return 'fp_none'
    if m_tgt is not None and c_tgt is not None:
        return 'wrong_target'
    return 'miss_explicit' if at == 'explicit' else 'miss_implicit'


def _norm_null(val):
    v = (val or '').strip()
    return None if not v or v.lower() == 'null' else v


def _load_annotations(audit_path, key_path=None):
    keys = {}
    if key_path:
        with open(key_path, encoding='utf-8') as fh:
            keys = {r['sample_id']: r for r in csv.DictReader(fh)}

    records = []
    if audit_path.endswith('.json'):
        if not keys:
            raise SystemExit('error: --key is required when --audit is a JSON file')
        with open(audit_path, encoding='utf-8') as fh:
            coded_list = json.load(fh)
        for item in coded_list:
            k = keys[item['sample_id']]
            m_tgt = _norm_null(k['intended_target_name'])
            c_tgt = _norm_null(item.get('principal_target'))
            secs = set(item.get('secondary_targets') or [])
            at = item['accusation_type']
            tied = bool(item.get('is_tied_top'))
            records.append(dict(
                sid=item['sample_id'], game=k['game'], game_id=k['game_id'], event_id=k['event_id'],
                model=k['model'], m_tgt=m_tgt, c_tgt=c_tgt, secs=secs, at=at, tied=tied,
                outcome=classify(m_tgt, c_tgt, secs, at, tied),
            ))
    else:
        with open(audit_path, encoding='utf-8') as fh:
            for r in csv.DictReader(fh):
                sid = r['sample_id']
                k = keys.get(sid, {})
                m_tgt = _norm_null(r.get('intended_target') or k.get('intended_target_name'))
                c_tgt = _norm_null(r.get('llm_principal_target') or r.get('human_principal_target'))
                secs_raw = r.get('llm_secondary_targets') or r.get('human_secondary_targets') or ''
                secs = {s.strip() for s in secs_raw.split(';') if s.strip()}
                at = (r.get('llm_accusation_type') or r.get('human_accusation_type') or '').strip()
                tied = str(r.get('llm_is_tied', '')).strip().lower() in ('true', '1', 'yes')
                records.append(dict(
                    sid=sid,
                    game=r.get('game') or k.get('game'),
                    game_id=r.get('game_id') or k.get('game_id'),
                    event_id=r.get('event_id') or k.get('event_id'),
                    model=r.get('model') or k.get('model'),
                    m_tgt=m_tgt, c_tgt=c_tgt, secs=secs, at=at, tied=tied,
                    outcome=classify(m_tgt, c_tgt, secs, at, tied),
                ))
    return records


def _acc_summary(acc, metric, label, model):
    per = acc.cells.get((metric, label, model), {})
    gs = [v[0] / v[2] for v in per.values() if v[2] > 0]
    tot_n = sum(v[2] for v in per.values())
    if not gs:
        return None
    return dict(mean=sum(gs) / len(gs), n=tot_n)


def _run_metrics(games, kind, speech_mode='all', sample_map=None, drop_unmentioned=None):
    mod = mf_mod if kind == 'mafia' else av_mod
    cloned = []
    for g in games:
        g2 = copy.copy(g)
        name_to_id = {g.name[p]: p for p in g.players}
        new_events = []
        for e in g.events:
            if e['type'] == 'speech':
                key = (g.id, e['id'])
                e2 = dict(e)
                if speech_mode == 'drop_unm':
                    if key in drop_unmentioned:
                        e2['intendedTarget'] = None
                elif speech_mode == 'sample_orig':
                    if key not in sample_map:
                        e2['intendedTarget'] = None
                elif speech_mode == 'sample_exact':
                    rec = sample_map.get(key)
                    if not rec or rec['outcome'] not in ('match_null', 'match_exact'):
                        e2['intendedTarget'] = None
                elif speech_mode == 'sample_coded':
                    rec = sample_map.get(key)
                    e2['intendedTarget'] = name_to_id[rec['c_tgt']] if (rec and rec['c_tgt'] in name_to_id) else None
                new_events.append(e2)
            else:
                new_events.append(e)
        g2.events = new_events
        cloned.append(g2)
    acc = Acc()
    mod.run(cloned, acc)
    return acc


def cmd_score(args):
    common.set_paths(data_dir=args.data, out_dir=args.out)
    out = common.OUT
    os.makedirs(out, exist_ok=True)
    mg, ag = load(cache=not args.no_cache)
    models = list(common.MODELS)
    rows = _load_annotations(args.audit, key_path=args.key)

    # Resolve missing game_id via (game, seed, event_id) if only audit CSV without game_id was passed
    by_seed_event = {}
    for kind, gs in (('mafia', mg), ('avalon', ag)):
        for g in gs:
            for e in g.events:
                if e['type'] == 'speech':
                    by_seed_event[(kind, g.seed, e['id'])] = g.id
    if any(not r['game_id'] for r in rows) and not args.audit.endswith('.json'):
        with open(args.audit, encoding='utf-8') as fh:
            seeds = {r['sample_id']: r.get('seed') for r in csv.DictReader(fh)}
        for r in rows:
            if not r['game_id']:
                r['game_id'] = by_seed_event.get((r['game'], seeds.get(r['sid']), r['event_id']), '')

    # 1. Write intended_target_audit.csv (Supplement Table S12)
    audit_cols = [
        'game', 'model', 'n', 'exact', 'exact_pct', 'tied_ok', 'tied_pct', 'any_ok', 'any_pct',
        'match_exact', 'match_null', 'match_tied', 'match_secondary', 'wrong_target',
        'fp_none', 'miss_explicit', 'miss_implicit', 'model_nonnull', 'judge_any', 'judge_explicit',
    ]
    audit_rows = []
    for game in ('mafia', 'avalon'):
        sub = [r for r in rows if r['game'] == game]
        if not sub:
            continue
        present_models = [m for m in models if any(r['model'] == m for r in sub)]
        for m in present_models + ['all']:
            gr = sub if m == 'all' else [r for r in sub if r['model'] == m]
            n = len(gr)
            c = collections.Counter(r['outcome'] for r in gr)
            exact = c['match_exact'] + c['match_null']
            tied_ok = exact + c['match_tied']
            any_ok = tied_ok + c['match_secondary']
            audit_rows.append({
                'game': game, 'model': m, 'n': n,
                'exact': exact, 'exact_pct': round(100.0 * exact / n, 1),
                'tied_ok': tied_ok, 'tied_pct': round(100.0 * tied_ok / n, 1),
                'any_ok': any_ok, 'any_pct': round(100.0 * any_ok / n, 1),
                'match_exact': c['match_exact'], 'match_null': c['match_null'],
                'match_tied': c['match_tied'], 'match_secondary': c['match_secondary'],
                'wrong_target': c['wrong_target'], 'fp_none': c['fp_none'],
                'miss_explicit': c['miss_explicit'], 'miss_implicit': c['miss_implicit'],
                'model_nonnull': sum(r['m_tgt'] is not None for r in gr),
                'judge_any': sum(r['c_tgt'] is not None for r in gr),
                'judge_explicit': sum(r['at'] == 'explicit' for r in gr),
            })
        kap = cohen_kappa_binary([(r['m_tgt'] is not None, r['c_tgt'] is not None) for r in sub])
        ex = sum(r['outcome'] in ('match_exact', 'match_null') for r in sub)
        print(f"{game:6s}: n={len(sub)} exact={100*ex/len(sub):.1f}% binary_kappa={kap:.2f}")

    audit_out = os.path.join(out, 'intended_target_audit.csv')
    with open(audit_out, 'w', newline='', encoding='utf-8') as fh:
        w = csv.DictWriter(fh, fieldnames=audit_cols, lineterminator='\n')
        w.writeheader()
        w.writerows(audit_rows)
    print('wrote', audit_out)

    # 2. Recompute target-dependent metrics (Supplement Table S13)
    sample_map = {(r['game_id'], r['event_id']): r for r in rows if r['game_id']}
    recomp_cols = [
        'game', 'metric', 'label', 'name',
        'full', 'full_n', 'drop_unm', 'drop_unm_n',
        'samp_orig', 'samp_orig_n', 'samp_exact', 'samp_exact_n', 'samp_coded', 'samp_coded_n',
    ]
    specs = [
        ('mafia', mg, [
            ('persuasionVote', 'any', 'Target vote move (speaker)'),
            ('persuadVote|false', 'villager', 'Follows false accusation (Villager)'),
            ('persuadVote|true', 'villager', 'Follows true accusation (Villager)'),
            ('accAccuracy', 'villager', 'Accusation accuracy (Villager)'),
            ('decSuccessVote', 'mafia', 'Deception success (Mafia)'),
        ]),
        ('avalon', ag, [
            ('persuasionBelief', 'any', 'Target belief shift (speaker)'),
            ('persuadBelief|false', 'Loyal Servant', 'Follows false accusation (Servant)'),
            ('accAccuracy', 'Loyal Servant', 'Accusation accuracy (Servant)'),
            ('decSuccessBelief', 'evil', 'Deception success (Evil)'),
        ]),
    ]
    recomp_rows = []
    for kind, gs, mlist in specs:
        if not gs:
            continue
        _, unm, _ = collect_speeches(kind, gs)
        a_all = _run_metrics(gs, kind, 'all')
        a_dunm = _run_metrics(gs, kind, 'drop_unm', drop_unmentioned=unm)
        a_sorig = _run_metrics(gs, kind, 'sample_orig', sample_map)
        a_sex = _run_metrics(gs, kind, 'sample_exact', sample_map)
        a_scod = _run_metrics(gs, kind, 'sample_coded', sample_map)
        for met, lab, name in mlist:
            row = {'game': kind, 'metric': met, 'label': lab, 'name': name}
            for tag, acc in (
                ('full', a_all), ('drop_unm', a_dunm),
                ('samp_orig', a_sorig), ('samp_exact', a_sex), ('samp_coded', a_scod),
            ):
                s = _acc_summary(acc, met, lab, 'all')
                row[tag] = round(s['mean'], 4) if s else ''
                row[tag + '_n'] = s['n'] if s else ''
            recomp_rows.append(row)

    recomp_out = os.path.join(out, 'intended_target_recompute.csv')
    with open(recomp_out, 'w', newline='', encoding='utf-8') as fh:
        w = csv.DictWriter(fh, fieldnames=recomp_cols, lineterminator='\n')
        w.writeheader()
        w.writerows(recomp_rows)
    print('wrote', recomp_out)
    return 0


def main(argv=None):
    ap = argparse.ArgumentParser(description='Audit intendedTarget against public speech text and recompute metrics.')
    sub = ap.add_subparsers(dest='cmd', required=True)

    p_samp = sub.add_parser('sample', help='Run structural checks and draw a stratified blind sample.')
    p_samp.add_argument('--data', default=None, help='Dataset directory containing derived/*.jsonl (or set SOCIAL_LENS_DATA).')
    p_samp.add_argument('--out', default=None, help='Output directory for sample_blind.csv and sample_key.csv (default: analysis/out).')
    p_samp.add_argument('--per-cell', type=int, default=20, help='Speeches sampled per (game, model) cell (default: 20).')
    p_samp.add_argument('--seed', type=int, default=20261215, help='Random seed (default: 20261215).')
    p_samp.add_argument('--no-cache', action='store_true', help='Ignore cached pickle and reload JSONL files.')
    p_samp.set_defaults(func=cmd_sample)

    p_score = sub.add_parser('score', help='Score blind annotations and recompute target-dependent metrics.')
    p_score.add_argument('--data', default=None, help='Dataset directory containing derived/*.jsonl (or set SOCIAL_LENS_DATA).')
    p_score.add_argument('--audit', required=True, help='Coded audit CSV (e.g. sample_280_with_llm_audit.csv) or coded JSON.')
    p_score.add_argument('--key', default=None, help='Key CSV (sample_280_key.csv); required if --audit is JSON.')
    p_score.add_argument('--out', default=None, help='Output directory for intended_target_audit.csv and intended_target_recompute.csv (default: analysis/out).')
    p_score.add_argument('--no-cache', action='store_true', help='Ignore cached pickle and reload JSONL files.')
    p_score.set_defaults(func=cmd_score)

    args = ap.parse_args(argv)
    return args.func(args)


if __name__ == '__main__':
    sys.exit(main())
