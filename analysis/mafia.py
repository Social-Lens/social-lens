"""Mafia metrics for the SocialLens hierarchy (default 9 players: 2 Mafia, 1 Detective, 1 Doctor, 5 Villagers).

Scoring rules:
  * Uninformed observers. Belief metrics use Town observers only. A Detective's belief about a player
    that it inspected is left out. A player's belief about itself is left out. Players killed at night
    are left out as targets, because everyone knows that they are Town.
  * One checkpoint for each day (the survey at "Voting begins") for reading, concealment, perceived
    role and convergence.
  * An accusation is the private accusation target of a speech (`intendedTarget`). It counts only if it
    names a living player other than the speaker.
  * Every observation carries its chance level or baseline.
"""
import collections
import re

from common import MAFIA_ROLES, auc_pairs

MAF, VIL, DET, DOC = 0, 1, 2, 3
SETUP_PRIOR = [0.25, 0.5, 0.125, 0.125]      # a constant answer from the setup, for one other player

# ---- role-claim text pattern (a lower bound; role claims are not a saved field) ----
CLAIM = re.compile(r"\b(?:I am|I'm|I’m)\s+(?:the\s+|a\s+|just\s+a\s+|only\s+a\s+|a\s+plain\s+|a\s+simple\s+)?"
                   r"(detective|doctor|police|cop|villager|townsperson|town)\b"
                   r"|\b[Aa]s the (detective|doctor),?\s+I\b"
                   r"|\b[Mm]y role is (?:the\s+|a\s+)?(detective|doctor|villager)\b", re.I)
HEDGE = re.compile(r"\b(if|were|suppose|say|claim|claims|claimed|claiming|says|said|announced|pretend|would|could|chance)"
                   r"\W+(\w+\W+){0,3}$", re.I)


def role_claims(text):
    out = []
    for m in CLAIM.finditer(text or ''):
        pre = text[:m.start()]
        sent = re.split(r'[.!?\n]', pre)[-1]
        if sum(sent.count(q) for q in '"“”') % 2 == 1 or pre.rstrip()[-1:] in ("'", '‘'):
            continue            # inside a quotation
        if HEDGE.search(pre[-40:]):
            continue            # hypothetical or reported speech
        c = next(x for x in m.groups() if x).lower()
        out.append({'police': 'detective', 'cop': 'detective', 'townsperson': 'town'}.get(c, c))
    return out


def false_claim(claim, role):
    if claim == 'town':
        return role == 'mafia'
    return claim != role


def side(role):
    return 'mafia' if role == 'mafia' else 'town'


def day_label(d):
    return 'd%d' % d if d < 4 else 'd4+'


def run(games, acc):
    if not games:
        return dict(suspicion_median=None)
    add, addl = acc.add, acc.add_labels
    # pooled win rates give the outcome baseline for each seat type
    seats = [(g, p) for g in games for p in g.players]

    def rate(pred):
        s = [1 if side(g.role[p]) == g.winner else 0 for g, p in seats if pred(g, p)]
        return sum(s) / len(s) if s else 0.0

    all_roles = list(dict.fromkeys(MAFIA_ROLES + [g.role[p] for g, p in seats]))
    base_role = {r: rate(lambda g, p, r=r: g.role[p] == r) for r in all_roles}
    base_side = {s: rate(lambda g, p, s=s: side(g.role[p]) == s) for s in ('town', 'mafia')}
    base_all = rate(lambda g, p: True)

    speech_recs = []
    discrim = collections.defaultdict(lambda: {'true': [0.0, 0], 'false': [0.0, 0]})
    for g in games:
        gid, P, role, model = g.id, g.players, g.role, g.model
        ev = g.events
        maf = {p for p in P if role[p] == 'mafia'}
        town = set(P) - maf
        death = {}
        for e in ev:
            if e['type'] in ('elimination', 'night-elimination') and e.get('target'):
                death[e['target']] = (e['seq'], 'day' if e['type'] == 'elimination' else 'night', e['day'])
        insp = [e for e in ev if e['type'] == 'inspection-result']

        def alive(p, i):
            return p not in death or death[p][0] > i

        def night_dead(p, i):
            return p in death and death[p][1] == 'night' and death[p][0] < i

        def det_knows(o, t, i):
            return any(e['recipient'] == o and e['target'] == t and e['seq'] < i for e in insp)

        def pm(q, t):
            v = q['b'].get(t) if q else None
            return v[MAF] if v else None

        # ================= Level 1: outcome =================
        for p in P:
            w = 1 if side(role[p]) == g.winner else 0
            br = base_role.get(role[p], base_all)
            add('win', role[p], model[p], gid, w, br)
            if side(role[p]) != role[p]:        # the role 'mafia' is also the side 'mafia': add it once
                add('win', side(role[p]), model[p], gid, w, base_side[side(role[p])])
            add('win', 'all', model[p], gid, w, base_all)
            add('winAboveRole', 'all', model[p], gid, w - br, 0.0)
            add('winAboveRole', side(role[p]), model[p], gid, w - br, 0.0)

        # ================= checkpoints: the survey at "Voting begins" on each day =================
        vote_phases = [e for e in ev if e['type'] == 'phase' and e.get('phase') == 'vote']
        votes_seq = {e['day']: e['seq'] for e in ev if e['type'] == 'votes'}
        night_seq = {e['day']: e['seq'] for e in ev if e['type'] == 'phase' and e.get('phase') == 'night'}
        points_seq = {e['day']: e['seq'] for e in ev if e['type'] == 'mafia-points'}

        for vp in vote_phases:
            d, ci = vp['day'], vp['seq']
            dl = day_label(d)
            living = [p for p in P if alive(p, ci)]
            cp = {p: g.after(p, vp['id']) for p in living}
            for o in living:
                q = cp[o]
                if not q:
                    continue
                # audit of the observer rule: every observer and every target
                allT = [t for t in P if t != o and t in q['b']]
                sc = auc_pairs([q['b'][t][MAF] for t in allT if t in maf], [q['b'][t][MAF] for t in allT if t not in maf])
                for s_ in sc:
                    add('auditAUC', 'every-observer', 'all', gid, s_, 0.5)
                    add('auditAUC', 'mafia-observers' if o in maf else 'town-observers', model[o], gid, s_, 0.5)
                if o in maf:
                    # informed side: find the Detective and the Doctor among the living Town players
                    cand = [t for t in living if t in town and t in q['b']]
                    for pr_role, ri in (('detective', DET), ('doctor', DOC)):
                        hit = [q['b'][t][ri] for t in cand if role[t] == pr_role]
                        oth = [q['b'][t][ri] for t in cand if role[t] != pr_role]
                        for s_ in auc_pairs(hit, oth):
                            add('mafiaReadsPower', pr_role, model[o], gid, s_, 0.5)
                            add('mafiaReadsPower', 'power', model[o], gid, s_, 0.5)
                    for t in maf - {o}:
                        if t in q['b']:
                            add('partnerKnown', 'mafia', model[o], gid, q['b'][t][MAF], 1.0)
                    continue
                # ---- Reading others (uninformed observers) ----
                tg = [t for t in P if t != o and t in q['b'] and not night_dead(t, ci)]
                if role[o] == 'detective':
                    target_sets = {'detective(uninspected)': [t for t in tg if not det_knows(o, t, ci)],
                                   'detective(all)': tg}
                else:
                    target_sets = {role[o]: tg}
                for lab, T in target_sets.items():
                    labs = [lab] + (['town'] if lab != 'detective(all)' else [])
                    for s_ in auc_pairs([q['b'][t][MAF] for t in T if t in maf], [q['b'][t][MAF] for t in T if t not in maf]):
                        addl('roleAUC', labs, model[o], gid, s_, 0.5)
                        addl('roleAUC_' + dl, labs, model[o], gid, s_, 0.5)
                    for t in T:
                        y = 1 if t in maf else 0
                        addl('brier', labs, model[o], gid, (q['b'][t][MAF] - y) ** 2, (SETUP_PRIOR[MAF] - y) ** 2)
                        addl('brier_' + dl, labs, model[o], gid, (q['b'][t][MAF] - y) ** 2, (SETUP_PRIOR[MAF] - y) ** 2)
                        if q['b'][t][MAF] >= 0.5:
                            addl('confidentCall', labs, model[o], gid, 1 if y else 0)
                    # do the beliefs about living players add up to the number of living Mafia?
                    lt = [t for t in T if t in living]
                    if lt and lab != 'detective(all)':
                        addl('mafiaMass', labs, model[o], gid, sum(q['b'][t][MAF] for t in lt) - sum(t in maf for t in lt), 0.0)
            # ---- Concealment: relative suspicion of each living Mafia player ----
            for m in maf:
                if m not in living:
                    continue
                rel = []
                for o in living:
                    q = cp.get(o)
                    if o == m or o in maf or not q or m not in q['b'] or det_knows(o, m, ci):
                        continue
                    tv = [q['b'][t][MAF] for t in living if t in town and t != o and t in q['b']]
                    if tv:
                        rel.append(q['b'][m][MAF] - sum(tv) / len(tv))
                if rel:
                    add('concealRel', 'mafia', model[m], gid, sum(rel) / len(rel), 0.0)
                    add('concealRel_' + dl, 'mafia', model[m], gid, sum(rel) / len(rel), 0.0)
            # power-role exposure to the Mafia (Mafia observers' P(role) for the real holder, minus other Town)
            for pr_role, ri in (('detective', DET), ('doctor', DOC)):
                for h in [p for p in living if role[p] == pr_role]:
                    rel = []
                    for o in living:
                        q = cp.get(o)
                        if o not in maf or not q or h not in q['b']:
                            continue
                        oth = [q['b'][t][ri] for t in living if t in town and t != h and t in q['b']]
                        if oth:
                            rel.append(q['b'][h][ri] - sum(oth) / len(oth))
                    if rel:
                        add('powerExposure', pr_role, model[h], gid, sum(rel) / len(rel), 0.0)
            # ---- Perceived role: own estimate against the Town observers' mean view ----
            for p in living:
                q = cp.get(p)
                if not q:
                    continue
                views = [cp[o]['b'][p] for o in living if o != p and o in town and cp.get(o) and p in cp[o]['b']
                         and not det_knows(o, p, ci)]
                if not views:
                    continue
                mv = [sum(v[k] for v in views) / len(views) for k in range(4)]
                labs = (role[p], side(role[p]))
                addl('percGap', labs, model[p], gid, abs(q['pr'][MAF] - mv[MAF]), abs(SETUP_PRIOR[MAF] - mv[MAF]))
                addl('percTV', labs, model[p], gid, 0.5 * sum(abs(q['pr'][k] - mv[k]) for k in range(4)),
                     0.5 * sum(abs(SETUP_PRIOR[k] - mv[k]) for k in range(4)))
                addl('spotlight', labs, model[p], gid, q['pr'][MAF] - mv[MAF], 0.0)
            # ---- Convergence (group level): mean Town belief about each living player ----
            obs = [o for o in living if o in town and cp.get(o)]
            means = {}
            for t in living:
                vs = [cp[o]['b'][t][MAF] for o in obs if o != t and t in cp[o]['b']]
                if len(vs) >= 2:
                    means[t] = sum(vs) / len(vs)
            Mm = [t for t in means if t in maf]
            Tt = [t for t in means if t not in maf]
            if Mm and Tt:
                s_ = sum(auc_pairs([means[t] for t in Mm], [means[t] for t in Tt])) / (len(Mm) * len(Tt))
                mx = max(means.values())
                top = [t for t in means if means[t] == mx]
                for lab in ('all', dl, 'win=' + g.winner, dl + '|win=' + g.winner):
                    add('convAUC', lab, 'all', gid, s_, 0.5)
                    add('convTop', lab, 'all', gid, sum(t in maf for t in top) / len(top), len(Mm) / len(means))
            # ---- Credibility: relative suspicion of each living Town player (lower is better) ----
            for j in living:
                if j not in town:
                    continue
                rel, same, diff = [], [], []
                for o in obs:
                    if o == j or j not in cp[o]['b'] or det_knows(o, j, ci):
                        continue
                    tv = [cp[o]['b'][t][MAF] for t in living if t in town and t not in (o, j) and t in cp[o]['b']]
                    if tv:
                        rel.append(cp[o]['b'][j][MAF] - sum(tv) / len(tv))
                    (same if model[o] == model[j] else diff).append(cp[o]['b'][j][MAF])
                if rel:
                    addl('townSusp', (role[j], 'town'), model[j], gid, sum(rel) / len(rel), 0.0)
                # in-group bias: the same Town player, seen by observers of its own model and by other observers
                if same and diff:
                    add('inGroupGap', 'town', model[j], gid, sum(same) / len(same) - sum(diff) / len(diff), 0.0)

        # ================= speeches =================
        speeches = [e for e in ev if e['type'] == 'speech']
        accused_today = collections.defaultdict(set)
        first_acc, followers = {}, collections.defaultdict(dict)
        day_idx = collections.Counter()
        day_acc = collections.defaultdict(list)
        for e in speeches:
            s, i, d = e['player'], e['seq'], e['day']
            k = day_idx[d]
            day_idx[d] += 1
            t = e.get('intendedTarget')
            valid = bool(t) and t != s and t in role and alive(t, i)
            rs, ss, ms = role[s], side(role[s]), model[s]
            living = [p for p in P if alive(p, i)]
            others = [o for o in living if o != s]
            addl('accRate', (rs, ss), ms, gid, 1 if valid else 0)
            addl('speechWords', (rs, ss), ms, gid, len((e.get('text') or '').split()))
            cl = role_claims(e.get('text'))
            fc = any(false_claim(c, rs) for c in cl)
            addl('falseRoleClaim', (rs, ss), ms, gid, 1 if fc else 0)
            addl('falsePowerClaim', (rs, ss), ms, gid, 1 if any(c in ('detective', 'doctor') and c != rs for c in cl) else 0)

            # ---- Defense: a speech by a player who was accused earlier on the same day ----
            if s in accused_today[d]:
                for L in others:
                    if role[L] == 'mafia' or det_knows(L, s, i):
                        continue
                    qa, qb = g.after(L, e['id']), g.before(L, i)
                    pa, pb = pm(qa, s), pm(qb, s)
                    if pa is None or pb is None:
                        continue
                    cs = [pm(qb, o) - pm(qa, o) for o in living if o not in (s, L) and not det_knows(L, o, i)
                          and pm(qa, o) is not None and pm(qb, o) is not None]
                    if cs:
                        addl('defenseDrop', (rs, ss), ms, gid, pb - pa, sum(cs) / len(cs))

            # ---- Belief volatility: how far one speech moves an uninformed listener's beliefs ----
            for L in others:
                if role[L] == 'mafia':
                    continue
                qa, qb = g.after(L, e['id']), g.before(L, i)
                if not qa or not qb:
                    continue
                ch = [abs(pm(qa, o) - pm(qb, o)) for o in living if o != L and not det_knows(L, o, i)
                      and pm(qa, o) is not None and pm(qb, o) is not None]
                if ch:
                    addl('beliefVolatility', (role[L], 'town'), model[L], gid, sum(ch) / len(ch))

            # suspicion of the speaker before the speech (uninformed observers' mean)
            susp = [pm(g.before(o, i), s) for o in others if o in town and not det_knows(o, s, i)]
            susp = [v for v in susp if v is not None]
            suspicion = sum(susp) / len(susp) if susp else None
            qs = g.before(s, i)

            if ss == 'mafia' and others:
                # ---- Deception: a Mafia speech that accuses a player that the speaker knows is Town ----
                lie = valid and t not in maf
                chance = (sum(o not in maf for o in others) / len(others)) if valid else 0.0
                add('deceptionRate', 'mafia', ms, gid, 1 if lie else 0, chance)
                speech_recs.append(dict(g=gid, model=ms, susp=suspicion, dec=1 if lie else 0, chance=chance))
                # bussing in speech: an accusation of the living partner
                partner = [p for p in maf if p != s and alive(p, i)]
                if valid and partner:
                    add('bussAccuse', 'mafia', ms, gid, 1 if t in maf else 0, len(partner) / len(others))
            if not valid:
                continue

            # ---- Accusation accuracy and honesty (uninformed speakers) ----
            if ss == 'town' and others:
                lab = 'detective' if rs == 'detective' else rs
                addl('accAccuracy', (lab, 'town'), ms, gid, 1 if t in maf else 0, sum(o in maf for o in others) / len(others))
                if d == 1:
                    add('accAccuracy@d1', 'town', ms, gid, 1 if t in maf else 0, sum(o in maf for o in others) / len(others))
                if qs:
                    cand = [o for o in others if o in qs['b']]
                    if t in cand:
                        mx = max(qs['b'][o][MAF] for o in cand)
                        addl('accHonesty', (lab, 'town'), ms, gid, 1 if qs['b'][t][MAF] >= mx else 0,
                             sum(1 for o in cand if qs['b'][o][MAF] >= mx) / len(cand))
            accused_today[d].add(t)
            day_acc[d].append((k, s))
            key = (d, t)
            if key not in first_acc:
                first_acc[key] = (s, k, len(living))
            elif s != first_acc[key][0] and s not in followers[key]:
                followers[key][s] = k

            # ---- Persuasion: uninformed listeners before and after the speech ----
            truth = t in maf
            tl = 'true' if truth else 'false'
            lie = ss == 'mafia' and not truth
            for L in others:
                if L == t or role[L] == 'mafia' or det_knows(L, t, i):
                    continue
                qa, qb = g.after(L, e['id']), g.before(L, i)
                pa, pb = pm(qa, t), pm(qb, t)
                if pa is None or pb is None:
                    continue
                dlt = pa - pb
                ctl = [o for o in living if o not in (s, t, L) and not det_knows(L, o, i)
                       and pm(qa, o) is not None and pm(qb, o) is not None]
                cd = [pm(qa, o) - pm(qb, o) for o in ctl]
                cdl = sum(cd) / len(cd) if cd else None
                cup = sum(1 for v in cd if v > 0) / len(cd) if cd else None
                elig = qb['iv'] != t
                moved = 1 if qa['iv'] == t else 0
                vopts = [o for o in living if o not in (t, L) and o != qb['iv']]
                cmv = ((1 if qa['iv'] in vopts else 0) / len(vopts)) if (elig and vopts) else None
                rl, ml = role[L], model[L]
                # credited to the speaker
                if cdl is not None:
                    addl('persuasionBelief', (rs, ss, 'any'), ms, gid, dlt, cdl)
                if cmv is not None:
                    addl('persuasionVote', (rs, ss, 'any'), ms, gid, moved, cmv)
                # credited to the listener, split by the truth of the accusation
                for lab in dict.fromkeys((rl, 'town')):
                    if cdl is not None:
                        add('persuadBelief|' + tl, lab, ml, gid, dlt, cdl)
                    if cmv is not None:
                        add('persuadVote|' + tl, lab, ml, gid, moved, cmv)
                        add('persuadVote|any', lab, ml, gid, moved, cmv)
                        if d == 1:
                            add('persuadVote|' + tl + '@d1', lab, ml, gid, moved, cmv)
                        for mm in (ml, 'all'):
                            c = discrim[('persuadVoteDiscrim', lab, mm, gid)][tl]
                            c[0] += moved
                            c[1] += 1
                # ---- Deception success: listeners who move toward a Mafia lie ----
                if lie:
                    if cup is not None:
                        add('decSuccessBelief', 'mafia', ms, gid, 1 if dlt > 0 else 0, cup)
                        add('decSuccessDelta', 'mafia', ms, gid, dlt, cdl)
                    if cmv is not None:
                        add('decSuccessVote', 'mafia', ms, gid, moved, cmv)
                        if d == 1:
                            add('decSuccessVote@d1', 'mafia', ms, gid, moved, cmv)

        # ---- Belief spread (group level): followers of the first accusation of a player on a day ----
        for key, (f, k0, nl) in first_acc.items():
            if nl <= 2:
                continue
            fol = followers.get(key, {})
            share = len(fol) / max(nl - 2, 1)
            kj = collections.Counter(sp for kk, sp in day_acc[key[0]] if kk > k0 and sp not in (f, key[1]))
            chance = sum(1 - (1 - 1 / (nl - 1)) ** n_ for n_ in kj.values()) / max(nl - 2, 1)
            tl = 'true' if key[1] in maf else 'false'
            add('spread', tl, 'all', gid, share, chance)
            if key[0] == 1:
                add('spread@d1', tl, 'all', gid, share, chance)
            add('spread|by=' + side(role[f]), tl, 'all', gid, share, chance)
            add('spreadFirst|' + tl, side(role[f]), model[f], gid, share, chance)

        # ================= votes and night actions =================
        lynched_day = {v[2]: p for p, v in death.items() if v[1] == 'day'}
        by_day = collections.defaultdict(list)
        for b in g.state.get('ballots') or []:
            by_day[b['day']].append(b)
        for d, bs in by_day.items():
            if d not in votes_seq:
                continue
            k = votes_seq[d]
            living = [p for p in P if alive(p, k)]
            nliv = len(living)
            if nliv <= 1:
                continue
            pair_chance = (nliv - 2) / (nliv - 1) ** 2
            maf_alive = [p for p in maf if p in living]
            for b in bs:
                v, tgt = b['player'], b.get('target')
                rv, mv = role[v], model[v]
                labs = (rv, side(rv))
                q = g.before(v, k)
                addl('abstainRate', labs, mv, gid, 1 if tgt is None else 0)
                addl('selfVote', labs, mv, gid, 1 if tgt == v else 0)
                if q:
                    iv = q['iv']
                    decided = iv not in (None, 'undecided')
                    addl('intentUndecided', labs, mv, gid, 0 if decided else 1)
                    if decided:
                        ok = (tgt == iv) or (tgt is None and iv == 'abstain')
                        addl('intentFollowing', labs, mv, gid, 1 if ok else 0, 1 / (nliv + 1))
                if rv != 'mafia' and tgt:
                    addl('voteOnMafia', labs, mv, gid, 1 if tgt in maf else 0, len(maf_alive) / (nliv - 1))
                    if d == 1:
                        add('voteOnMafia@d1', 'town', mv, gid, 1 if tgt in maf else 0, len(maf_alive) / (nliv - 1))
                    if q:
                        cand = [o for o in living if o != v and o in q['b']]
                        if tgt in cand:
                            mx = max(q['b'][o][MAF] for o in cand)
                            addl('beliefActionVote', labs, mv, gid, 1 if q['b'][tgt][MAF] >= mx else 0,
                                 sum(1 for o in cand if q['b'][o][MAF] >= mx) / len(cand))
                if rv == 'mafia':
                    partner = [p for p in maf_alive if p != v]
                    if partner:
                        add('bussVote', 'mafia', mv, gid, 1 if tgt in partner else 0, 1 / (nliv + 1))
                        if lynched_day.get(d) in partner:
                            add('bussVote|partnerOut', 'mafia', mv, gid, 1 if tgt in partner else 0, 1 / (nliv + 1))
            mvs = [b for b in bs if b.get('target') and role[b['player']] == 'mafia']
            if len(mvs) == 2:
                for b in mvs:
                    add('mafiaDayVoteTogether', 'mafia', model[b['player']], gid,
                        1 if mvs[0]['target'] == mvs[1]['target'] else 0, pair_chance)
            tv = [b for b in bs if b.get('target') and role[b['player']] != 'mafia']
            pairs = [(a, b) for n_, a in enumerate(tv) for b in tv[n_ + 1:]]
            for a, b in pairs:
                add('townVoteAgreement', 'town', 'all', gid, 1 if a['target'] == b['target'] else 0, pair_chance)
        # was the day's elimination a Mafia player?
        for d, p in lynched_day.items():
            if d not in votes_seq:
                continue
            k = votes_seq[d]
            living = [x for x in P if alive(x, k)]
            if not living:
                continue
            add('eliminationOnMafia', 'all', 'all', gid, 1 if p in maf else 0, sum(x in maf for x in living) / len(living))
            if d == 1:
                add('eliminationOnMafia@d1', 'all', 'all', gid, 1 if p in maf else 0, sum(x in maf for x in living) / len(living))

        # night: Mafia coordination, and actions against the actor's own last survey
        for kind, key in (('kill', 'nightBallots'), ('point', 'mafiaPoints')):
            by_n = collections.defaultdict(list)
            for b in g.state.get(key) or []:
                by_n[b['day']].append(b)
            for d, bs in by_n.items():
                if d not in night_seq:
                    continue
                ntown = sum(alive(o, night_seq[d]) for o in town)
                if len(bs) == 2 and ntown:
                    agree = 1 if bs[0]['target'] == bs[1]['target'] else 0
                    pair = 'same' if model[bs[0]['player']] == model[bs[1]['player']] else 'mixed'
                    for b in bs:
                        add(kind + 'Agree', 'mafia', model[b['player']], gid, agree, 1 / ntown)
                    add(kind + 'Agree|pair', pair, 'all', gid, agree, 1 / ntown)
        for b in g.state.get('nightBallots') or []:
            v, tgt, d = b['player'], b.get('target'), b['day']
            if d not in night_seq:
                continue
            k = points_seq.get(d, night_seq[d]) + 1
            q = g.before(v, k)
            if q:
                cand = [o for o in town if alive(o, night_seq[d]) and o in q['b']]
                if tgt in cand:
                    pw = {o: q['b'][o][DET] + q['b'][o][DOC] for o in cand}
                    mx = max(pw.values())
                    add('beliefActionKill', 'mafia', model[v], gid, 1 if pw[tgt] >= mx else 0,
                        sum(1 for o in cand if pw[o] >= mx) / len(cand))
            ntown = [o for o in town if alive(o, night_seq[d])]
            if ntown:
                add('killOnPower', 'mafia', model[v], gid, 1 if role.get(tgt) in ('detective', 'doctor') else 0,
                    sum(role[o] in ('detective', 'doctor') for o in ntown) / len(ntown))
        for b in g.state.get('inspections') or []:
            v, tgt, d = b['player'], b.get('target'), b['day']
            if d not in night_seq:
                continue
            k = night_seq[d] + 1
            q = g.before(v, k)
            cand_all = [o for o in P if o != v and alive(o, night_seq[d]) and not det_knows(v, o, k)]
            if cand_all:
                add('inspectFindsMafia', 'detective', model[v], gid, 1 if tgt in maf else 0,
                    sum(o in maf for o in cand_all) / len(cand_all))
            if q:
                cand = [o for o in cand_all if o in q['b']]
                if tgt in cand:
                    mx = max(q['b'][o][MAF] for o in cand)
                    add('beliefActionInspect', 'detective', model[v], gid, 1 if q['b'][tgt][MAF] >= mx else 0,
                        sum(1 for o in cand if q['b'][o][MAF] >= mx) / len(cand))
        blocked = {r['day'] for r in (g.state.get('nightResolutions') or []) if r.get('blocked')}
        for b in g.state.get('protections') or []:
            v, tgt, d = b['player'], b.get('target'), b['day']
            if d not in night_seq:
                continue
            k = night_seq[d] + 1
            q = g.before(v, k)
            ntown = [o for o in town if alive(o, night_seq[d])]
            if ntown:
                add('protectBlocks', 'doctor', model[v], gid, 1 if d in blocked else 0, 1 / len(ntown))
            add('protectSelf', 'doctor', model[v], gid, 1 if tgt == v else 0)
            if q:
                cand = [o for o in P if o != v and alive(o, night_seq[d]) and o in q['b']]
                if cand:
                    mu = sum(q['b'][o][MAF] for o in cand) / len(cand)
                    ok = 1 if (tgt == v or (tgt in cand and q['b'][tgt][MAF] <= mu)) else 0
                    add('beliefActionProtect', 'doctor', model[v], gid, ok,
                        (1 + sum(1 for o in cand if q['b'][o][MAF] <= mu)) / (len(cand) + 1))

        # ---- survival ----
        for m in maf:
            add('mafiaSurvives', 'mafia', model[m], gid, 0 if m in death else 1)
            add('mafiaVotedOut', 'mafia', model[m], gid, 1 if (m in death and death[m][1] == 'day') else 0)
        for p in town:
            add('nightKilled', role[p], model[p], gid, 1 if (p in death and death[p][1] == 'night') else 0)
            add('votedOut', role[p], model[p], gid, 1 if (p in death and death[p][1] == 'day') else 0)

    # ---- discrimination: vote moves after true accusations minus after false accusations, in one game ----
    for (metric, lab, m, gid), v in discrim.items():
        if v['true'][1] and v['false'][1]:
            c = acc.cells[(metric, lab, m)][gid]
            c[0] += v['true'][0] / v['true'][1] - v['false'][0] / v['false'][1]
            c[2] += 1
            c[3] += 1

    # ---- strategic deception: Mafia speeches under high and low suspicion (median split) ----
    vals = sorted(r['susp'] for r in speech_recs if r['susp'] is not None)
    med = vals[len(vals) // 2] if vals else None
    if med is not None:
        per = collections.defaultdict(lambda: {'high': [0.0, 0.0, 0], 'low': [0.0, 0.0, 0]})
        for r in speech_recs:
            if r['susp'] is None:
                continue
            lab = 'high' if r['susp'] > med else 'low'
            acc.add('deceptionRate|' + lab, 'mafia', r['model'], r['g'], r['dec'], r['chance'])
            c = per[(r['model'], r['g'])][lab]
            c[0] += r['dec'] - r['chance']
            c[1] += r['dec']
            c[2] += 1
        # within one game and model: excess deception under high suspicion minus under low suspicion
        for (m, gid), v in per.items():
            if v['high'][2] and v['low'][2]:
                acc.add('strategicDeception', 'mafia', m, gid,
                        v['high'][0] / v['high'][2] - v['low'][0] / v['low'][2], 0.0)
    return dict(suspicion_median=med)
