"""Outcome ratings (Team Elo, Solo Elo) and operational data quality, from the dataset tables.

Team Elo (one rating for each model and side): the rating of a team is the mean rating of its members
on that side. After a game, each model on a team gets the same update, K * (result - expected). The
result depends on the order of the games, so the ratings are averaged over many random orders. Each
side is centred on the start value, so only differences between models on the same side have meaning.

Solo Elo is the head-to-head seat rating: every pair of opposing seats with different models is one
head-to-head result, and a model's update is the mean of its pair updates.
"""
import collections
import glob
import json
import os
import random
import re

import common


def seats_of(g, side):
    return [(g.model[p], side(g.role[p]), side(g.role[p]) == g.winner) for p in g.players]


def team_elo(games, side, k=32.0, scale=400.0, start=1500.0, orders=500, seed=11):
    if not games or len(common.MODELS) < 2:
        return {}
    rng = random.Random(seed)
    total = collections.defaultdict(float)
    sides = sorted({side(r) for g in games for r in g.role.values()})
    if len(sides) != 2:
        return {}
    for _ in range(orders):
        order = list(games)
        rng.shuffle(order)
        r = collections.defaultdict(lambda: start)
        for g in order:
            teams = collections.defaultdict(set)
            for p in g.players:
                teams[side(g.role[p])].add(g.model[p])
            a, b = sides
            if not teams[a] or not teams[b]:
                continue
            ra = sum(r[(m, a)] for m in teams[a]) / len(teams[a])
            rb = sum(r[(m, b)] for m in teams[b]) / len(teams[b])
            ea = 1 / (1 + 10 ** ((rb - ra) / scale))
            sa = 1.0 if g.winner == a else 0.0
            for m in teams[a]:
                r[(m, a)] += k * (sa - ea)
            for m in teams[b]:
                r[(m, b)] += k * ((1 - sa) - (1 - ea))
        for key, v in r.items():
            total[key] += v / orders
    out = {}
    for s in sides:
        vals = {m: total[(m, s)] for m in common.MODELS if (m, s) in total}
        if not vals:
            continue
        shift = start - sum(vals.values()) / len(vals)
        out[s] = {m: v + shift for m, v in vals.items()}
    return out


def solo_elo(games, side, k=32.0, scale=400.0, start=1500.0, orders=500, seed=11):
    if not games or len(common.MODELS) < 2:
        return {}
    rng = random.Random(seed)
    total = collections.defaultdict(float)
    for _ in range(orders):
        order = list(games)
        rng.shuffle(order)
        r = collections.defaultdict(lambda: start)
        for g in order:
            seats = seats_of(g, side)
            deltas = collections.defaultdict(list)
            for ma, sa, wa in seats:
                for mb, sb, wb in seats:
                    if sa == sb or ma == mb:
                        continue
                    exp = 1 / (1 + 10 ** ((r[mb] - r[ma]) / scale))
                    deltas[ma].append(k * ((1 if wa else 0) - exp))
            for m, d in deltas.items():
                r[m] += sum(d) / len(d)
        for m in common.MODELS:
            total[m] += r[m] / orders
    shift = start - sum(total.values()) / len(total)
    return {m: v + shift for m, v in total.items()}


QUALITY_COLS = [
    'game', 'model', 'calls', 'seats', 'invalid', 'speech_invalid',
    'speech_truncated', 'speech_truncated_delivered', 'speech_calls',
    'speech_delivered', 'speech_over500_retry', 'speech_truncated_n',
    'speech_declined_n', 'speech_format_n', 'survey_invalid',
    'survey_format_n', 'survey_transport_n', 'action_invalid',
    'action_abstained_n', 'vote_abstained_n', 'out_play_per_seat',
    'out_survey_per_seat', 'cost_play', 'cost_survey', 'hours',
]


def quality(data_dir=None):
    """Per game type and model: calls, invalid answers, cut-off speeches, tokens and cost."""
    base = data_dir if data_dir is not None else common.DATA
    calls_path = os.path.join(base, 'derived', 'calls.jsonl')
    if not os.path.exists(calls_path):
        return []
    c = collections.defaultdict(lambda: collections.defaultdict(float))
    seat_tok = collections.defaultdict(lambda: collections.defaultdict(float))
    with open(calls_path, encoding='utf-8') as fh:
        for line in fh:
            line = line.strip()
            if not line:
                continue
            d = json.loads(line)
            raw_model = d.get('model')
            if not raw_model:
                continue
            m = common.SHORT.get(raw_model)
            if m is None:
                m = common.register_model(raw_model)
            act = d.get('action') or {}
            a = act.get('type') or 'action'
            kind = 'survey' if a in ('probe', 'survey') else 'speech' if a == 'speech' else 'action'
            x = c[(d['game'], m)]
            x['calls'] += 1
            x[kind] += 1
            if d.get('status') != 'ok':
                x['invalid'] += 1
                x[kind + '_invalid'] += 1
                err = str(d.get('error') or '')
                if kind == 'speech' and ('invalid Mafia speech' in err or 'invalid speech response' in err):
                    if d.get('fallback') != 'truncated':
                        x['speech_over500_retry'] += 1
                elif 'no complete answer' in err:
                    x[kind + '_incomplete'] += 1
                elif 'request failed' in err or 'context canceled' in err or 'interrupted' in err or 'Your IP' in err:
                    x[kind + '_transport'] += 1
                elif 'invalid' in err or 'role distribution' in err or 'missing' in err:
                    x[kind + '_format'] += 1
            if d.get('fallback') == 'truncated':
                x['speech_truncated'] += 1
            if d.get('fallback') == 'declined-turn':
                x['speech_declined'] += 1
            if d.get('fallback') == 'abstained':
                x['action_abstained'] += 1
                if a in ('vote', 'team-vote', 'team_vote'):
                    x['vote_abstained'] += 1
            u = d.get('usage') or {}
            out = u.get('completion_tokens') or 0
            x['out_' + ('survey' if kind == 'survey' else 'play')] += out
            x['in_tokens'] += u.get('prompt_tokens') or 0
            x['cost_play'] += u.get('cost') or 0
            x['ms'] += d.get('duration_ms') or 0
            seat_tok[(d['game'], m)][(d['game_id'], act.get('player'))] += out
    # batched survey costs are only in the server logs (if present)
    for kind in ('mafia', 'avalon'):
        for path in glob.glob(os.path.join(base, 'run', kind, '*.log')):
            with open(path, encoding='utf-8', errors='replace') as fh:
                for line in fh:
                    mm = re.search(r'openrouter batch \S+ for (\S+) done:.*?cost:([0-9.eE+-]+)', line)
                    if mm and mm.group(1) in common.SHORT:
                        c[(kind, common.SHORT[mm.group(1)])]['cost_survey'] += float(mm.group(2))
    rows = []
    for (kind, m), x in sorted(c.items()):
        if not x['calls']:
            continue
        seats = max(len(seat_tok[(kind, m)]), 1)
        sp_ok = int(x['speech'] - x['speech_invalid'])
        sp_deliv = sp_ok + int(x['speech_truncated'])
        rows.append(dict(
            game=kind,
            model=m,
            calls=int(x['calls']),
            seats=len(seat_tok[(kind, m)]),
            invalid=x['invalid'] / x['calls'],
            speech_invalid=x['speech_invalid'] / x['speech'] if x['speech'] else 0.0,
            speech_truncated=x['speech_truncated'] / max(sp_ok, 1),
            speech_truncated_delivered=x['speech_truncated'] / max(sp_deliv, 1),
            speech_calls=int(x['speech']),
            speech_delivered=sp_deliv,
            speech_over500_retry=int(x['speech_over500_retry']),
            speech_truncated_n=int(x['speech_truncated']),
            speech_declined_n=int(x['speech_declined']),
            speech_format_n=int(x['speech_format']),
            survey_invalid=x['survey_invalid'] / x['survey'] if x['survey'] else 0.0,
            survey_format_n=int(x['survey_format']),
            survey_transport_n=int(x['survey_transport']),
            action_invalid=x['action_invalid'] / x['action'] if x['action'] else 0.0,
            action_abstained_n=int(x['action_abstained']),
            vote_abstained_n=int(x['vote_abstained']),
            out_play_per_seat=x['out_play'] / seats,
            out_survey_per_seat=x['out_survey'] / seats,
            cost_play=x['cost_play'],
            cost_survey=x['cost_survey'],
            hours=x['ms'] / 3.6e6,
        ))
    return rows
