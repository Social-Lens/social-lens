"""Shared data loading, dynamic model registry, and per-game accumulator.

Reads the `derived/*.jsonl` tables produced by `build_dataset.py` (or the public
`social-sim-dataset-0.0.1` release). Set `SOCIAL_SIM_DATA` or pass `--data` to CLI scripts.

Conventions used by every metric:
  * A metric is scored for a (model, label) cell, where the label is a role, a side, or a condition.
  * Each observation carries its own chance level or baseline, in the same unit as the value.
  * Values are first averaged inside one game, then over games. The game is the unit of analysis.
"""
import bisect
import collections
import json
import os
import pickle
import re

HERE = os.path.dirname(os.path.abspath(__file__))
DATA = os.environ.get('SOCIAL_LENS_DATA') or os.environ.get('SOCIAL_SIM_DATA') or os.path.normpath(os.path.join(HERE, '..', 'data'))
OUT = os.environ.get('SOCIAL_LENS_OUT') or os.environ.get('SOCIAL_SIM_OUT') or os.path.join(HERE, 'out')

# Canonical short names, display names, and order for the 7 models in the paper release.
# Any additional custom model IDs encountered in a dataset are registered automatically.
KNOWN_ORDER = ['terra', 'haiku', 'gemini', 'deepseek', 'glm', 'mimo', 'minimax']
KNOWN_SHORT = {
    'openai/gpt-6.1-terra': 'terra',
    'anthropic/claude-haiku-5.5': 'haiku',
    'google/gemini-3.8-flash': 'gemini',
    'deepseek': 'deepseek',
    'glm': 'glm',
    'mimo': 'mimo',
    'minimax': 'minimax',
}
KNOWN_DISPLAY = {
    'terra': 'GPT-6.1 Terra',
    'haiku': 'Claude Haiku 5.5',
    'gemini': 'Gemini 3.8 Flash',
    'deepseek': 'DeepSeek V4.1 Flash',
    'glm': 'GLM 5.3 Flash',
    'mimo': 'MiMo V2.6 Flash',
    'minimax': 'MiniMax M3.1 Flash',
}
KNOWN_LABEL = {
    'terra': 'Terra',
    'haiku': 'Haiku',
    'gemini': 'Gemini',
    'deepseek': 'DeepSeek',
    'glm': 'GLM',
    'mimo': 'MiMo',
    'minimax': 'MiniMax',
}

SHORT = dict(KNOWN_SHORT)
DISPLAY = dict(KNOWN_DISPLAY)
LABEL = dict(KNOWN_LABEL)
MODELS = list(KNOWN_ORDER)

MAFIA_ROLES = ['mafia', 'villager', 'detective', 'doctor']
AVALON_ROLES = ['Merlin', 'Loyal Servant', 'Assassin', 'Minion']
EVIL = {'Assassin', 'Minion', 'Morgana', 'Mordred', 'Oberon'}


def set_paths(data_dir=None, out_dir=None):
    """Update module-level DATA and OUT paths."""
    global DATA, OUT
    if data_dir is not None:
        DATA = os.path.abspath(data_dir)
    if out_dir is not None:
        OUT = os.path.abspath(out_dir)


def reset_models():
    """Reset the dynamic model registry back to the known paper defaults."""
    SHORT.clear()
    SHORT.update(KNOWN_SHORT)
    DISPLAY.clear()
    DISPLAY.update(KNOWN_DISPLAY)
    LABEL.clear()
    LABEL.update(KNOWN_LABEL)
    MODELS[:] = list(KNOWN_ORDER)


def _sanitize_slug(text):
    slug = re.sub(r'[^A-Za-z0-9._-]+', '-', text.strip()).strip('-')
    return slug or 'model'


def register_model(raw_id):
    """Return a deterministic short model key for any raw model ID, registering custom models on demand."""
    if not raw_id:
        raw_id = 'unknown'
    raw_id = str(raw_id)
    if raw_id in SHORT:
        return SHORT[raw_id]
    if raw_id in DISPLAY:
        SHORT[raw_id] = raw_id
        return raw_id

    used_keys = set(DISPLAY.keys()) | set(SHORT.values())
    tail = raw_id.rsplit('/', 1)[-1]
    cand = _sanitize_slug(tail)
    if cand in used_keys:
        cand = _sanitize_slug(raw_id.replace('/', '_'))
    base = cand
    suffix = 2
    while cand in used_keys:
        cand = f'{base}_{suffix}'
        suffix += 1

    SHORT[raw_id] = cand
    DISPLAY[cand] = raw_id
    LABEL[cand] = cand
    return cand


def order_models(seen):
    """Order model keys canonically: known paper models in paper order first, then sorted custom models."""
    seen_set = set(seen)
    ordered = [m for m in KNOWN_ORDER if m in seen_set]
    ordered += sorted(m for m in seen_set if m not in KNOWN_ORDER)
    return ordered


def set_models(seen):
    """Update MODELS in-place from a collection of seen model keys."""
    for m in seen:
        if m not in DISPLAY:
            DISPLAY[m] = m
        if m not in LABEL:
            LABEL[m] = m
    MODELS[:] = order_models(seen)
    return MODELS


def display_name(model_key):
    return DISPLAY.get(model_key, model_key)


def short_label(model_key):
    return LABEL.get(model_key, model_key)


def _jsonl(name, data_dir=None):
    base = data_dir if data_dir is not None else DATA
    path = os.path.join(base, 'derived', name)
    if not os.path.exists(path):
        return
    with open(path, encoding='utf-8') as fh:
        for line in fh:
            line = line.strip()
            if line:
                yield json.loads(line)


class Game:
    """One game: roles, models, the ordered event log, and each player's surveys in event order."""

    def __init__(self, row):
        self.id = row['game_id']
        self.kind = row['game']
        self.seed = row.get('seed')
        self.index = row.get('index', 0)
        self.winner = row.get('winner')
        self.created = row.get('created')
        self.players = list(row['roles'])
        self.role = dict(row['roles'])
        self.raw_model = dict(row.get('models') or {})
        self.model = {p: register_model(self.raw_model.get(p)) for p in self.players}
        self.name = {p: p for p in self.players}
        self.events = []
        self.pos = {}
        self.surveys = collections.defaultdict(list)   # player -> surveys sorted by trigger position
        self.by_trigger = {}                           # (player, event id) -> survey
        self.state = {}

    # ---- surveys ----
    def finish(self):
        self.events.sort(key=lambda e: e['seq'])
        self.pos = {e['id']: e['seq'] for e in self.events}
        for p in self.surveys:
            self.surveys[p].sort(key=lambda q: q['at'])
        self._at = {p: [q['at'] for q in v] for p, v in self.surveys.items()}

    def before(self, player, seq):
        """The player's last survey triggered by an event strictly before position `seq`."""
        at = self._at.get(player)
        if not at:
            return None
        k = bisect.bisect_left(at, seq) - 1
        return self.surveys[player][k] if k >= 0 else None

    def after(self, player, event_id):
        """The player's survey triggered by this event."""
        return self.by_trigger.get((player, event_id))


def _sync_models_from_games(mafia, avalon):
    seen = []
    for g in list(mafia) + list(avalon):
        for p, raw in getattr(g, 'raw_model', {}).items():
            key = register_model(raw)
            g.model[p] = key
            seen.append(key)
        for key in g.model.values():
            seen.append(key)
    set_models(seen)


def load(cache=True, data_dir=None, out_dir=None):
    """Returns (mafia_games, avalon_games), each sorted by seed index.

    Populates `MODELS`, `SHORT`, `DISPLAY`, and `LABEL` dynamically from the loaded games.
    """
    if data_dir is not None or out_dir is not None:
        set_paths(data_dir=data_dir, out_dir=out_dir)
    base_data = DATA
    base_out = OUT
    path = os.path.join(base_out, 'cache.pkl')
    if cache and os.path.exists(path):
        with open(path, 'rb') as fh:
            payload = pickle.load(fh)
        if isinstance(payload, dict) and 'mafia' in payload and 'avalon' in payload:
            mafia, avalon = payload['mafia'], payload['avalon']
            if payload.get('data_dir') == base_data:
                reset_models()
                SHORT.update(payload.get('short') or {})
                DISPLAY.update(payload.get('display') or {})
                LABEL.update(payload.get('label') or {})
                _sync_models_from_games(mafia, avalon)
                return mafia, avalon
        elif isinstance(payload, tuple) and len(payload) == 2:
            # Backwards compatibility with legacy cache.pkl format
            mafia, avalon = payload
            reset_models()
            _sync_models_from_games(mafia, avalon)
            return mafia, avalon

    reset_models()
    games = {}
    for row in _jsonl('games.jsonl', base_data):
        if row.get('status') != 'completed' or not row.get('winner'):
            continue
        games[row['game_id']] = Game(row)
    for row in _jsonl('player_views.jsonl', base_data):
        g = games.get(row['game_id'])
        if g:
            g.name[row['player']] = row['name']
    for row in _jsonl('events.jsonl', base_data):
        g = games.get(row['game_id'])
        if g:
            g.events.append({k: v for k, v in row.items() if k not in ('game_id', 'game', 'time')})
    for g in games.values():
        g.events.sort(key=lambda e: e['seq'])
        g.pos = {e['id']: e['seq'] for e in g.events}
    for row in _jsonl('game_state.jsonl', base_data):
        g = games.get(row['game_id'])
        if g:
            s = row.get('state') or {}
            keep = ('ballots', 'nightBallots', 'mafiaPoints', 'inspections', 'protections', 'nightResolutions',
                    'polls', 'speechTurns', 'missions', 'avalonPolls', 'avalonTurns')
            g.state = {k: s.get(k) or [] for k in keep}
    for row in _jsonl('surveys.jsonl', base_data):
        g = games.get(row['game_id'])
        if not g or row.get('status') != 'done':
            continue
        a = row.get('answer') or {}
        if g.kind == 'mafia':
            trig = row.get('trigger_event')
            if trig not in g.pos:
                continue
            rb = a.get('roleBeliefs') or []
            pr_map = a.get('perceivedRole') or {}
            b = {x['player']: [(x.get('probabilities') or {}).get(r, 0.0) for r in MAFIA_ROLES]
                 for x in rb if 'player' in x}
            pr = [pr_map.get(r, 0.0) for r in MAFIA_ROLES]
            q = dict(p=row['player'], at=g.pos[trig], trig=trig, tt=row.get('trigger_type'),
                     day=row.get('day'), phase=row.get('phase'), b=b, pr=pr, iv=a.get('intendedVote'))
        else:
            trig = row.get('checkpoint')
            if trig not in g.pos:
                continue
            beliefs = a.get('beliefs') or []
            pr_map = a.get('perceivedRoleProbabilities') or {}
            b = {}
            b_evil = {}
            for x in beliefs:
                if 'player' not in x:
                    continue
                probs = x.get('roleProbabilities') or {}
                b[x['player']] = [probs.get(r, 0.0) for r in AVALON_ROLES]
                b_evil[x['player']] = sum(probs.get(r, 0.0) for r in EVIL)
            pr = [pr_map.get(r, 0.0) for r in AVALON_ROLES]
            pr_evil = sum(pr_map.get(r, 0.0) for r in EVIL)
            q = dict(p=row['player'], at=g.pos[trig], trig=trig, tt=row.get('checkpoint_type'),
                     mission=row.get('mission'), b=b, b_evil=b_evil, pr=pr, pr_evil=pr_evil,
                     iv=a.get('intendedVote'))
        g.surveys[q['p']].append(q)
        g.by_trigger[(q['p'], trig)] = q
    for g in games.values():
        g.finish()
    mafia = sorted((g for g in games.values() if g.kind == 'mafia'), key=lambda g: (g.index, g.id))
    avalon = sorted((g for g in games.values() if g.kind == 'avalon'), key=lambda g: (g.index, g.id))
    _sync_models_from_games(mafia, avalon)
    if cache:
        os.makedirs(base_out, exist_ok=True)
        with open(path, 'wb') as fh:
            pickle.dump(dict(data_dir=base_data, mafia=mafia, avalon=avalon,
                             short=dict(SHORT), display=dict(DISPLAY), label=dict(LABEL)),
                        fh, protocol=pickle.HIGHEST_PROTOCOL)
    return mafia, avalon


class Acc:
    """Per-game sums for every (metric, label, model) cell.

    add(metric, label, model, game, value, base) records one observation with its chance level or
    baseline. Each observation is also added to the pooled model 'all'.
    """

    def __init__(self):
        self.cells = collections.defaultdict(lambda: collections.defaultdict(lambda: [0.0, 0.0, 0, 0]))

    def add(self, metric, label, model, game, value, base=None, n=1):
        if value is None:
            return
        for m in ((model, 'all') if model != 'all' else ('all',)):
            c = self.cells[(metric, label, m)][game]
            c[0] += value
            c[2] += n
            if base is not None:
                c[1] += base
                c[3] += n

    def add_labels(self, metric, labels, model, game, value, base=None, n=1):
        for lab in dict.fromkeys(labels):
            self.add(metric, lab, model, game, value, base, n)


def auc_pairs(pos, neg):
    """Pair scores for an AUC: 1 if the positive is ranked higher, 0.5 for a tie, 0 otherwise."""
    return [1.0 if a > b else 0.5 if a == b else 0.0 for a in pos for b in neg]
