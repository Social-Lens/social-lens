"""Avalon metrics for the SocialLens hierarchy (standard 5 players: Merlin, 2 Loyal Servants, Assassin, Minion;
generalized to also handle larger player counts / extended roles gracefully).

Scoring rules:
  * Uninformed observers. Belief metrics about the sides use Loyal Servants only. Merlin and the Evil
    players know who is Evil. A player's belief about itself is left out. The Evil players do not know
    who Merlin is, so their beliefs about Merlin are scored separately.
  * One checkpoint for each mission (the survey at the mission result) for reading, concealment,
    perceived role and convergence.
  * An accusation is the private accusation target of a speech. It counts only if it names another
    player.
  * Persuasion uses belief changes only. The survey's intended team vote (approve or reject) names no
    player, so it is used for intention following and belief-action consistency only.
"""
import collections
from math import comb

from common import AVALON_ROLES, EVIL, auc_pairs

MER, SER, ASN, MIN = 0, 1, 2, 3
SETUP_PRIOR = [0.25, 0.25, 0.25, 0.25]     # one other player, seen by a Loyal Servant: 1 Merlin, 1 Servant, 2 Evil


def side(role):
    return 'evil' if role in EVIL else 'good'


def mission_label(m):
    return 'm%d' % m if m < 4 else 'm4+'


def _comb_ratio(n_good_other, n_other, m):
    if m < 0 or m > n_other or n_other <= 0:
        return 0.0
    if m > n_good_other:
        return 0.0
    return comb(n_good_other, m) / comb(n_other, m)


def run(games, acc):
    if not games:
        return dict(suspicion_median=None, assassin_hit={})
    add, addl = acc.add, acc.add_labels
    seats = [(g, p) for g in games for p in g.players]

    def rate(pred):
        s = [1 if side(g.role[p]) == g.winner else 0 for g, p in seats if pred(g, p)]
        return sum(s) / len(s) if s else 0.0

    all_roles = list(dict.fromkeys(AVALON_ROLES + [g.role[p] for g, p in seats]))
    base_role = {r: rate(lambda g, p, r=r: g.role[p] == r) for r in all_roles}
    base_side = {s: rate(lambda g, p, s=s: side(g.role[p]) == s) for s in ('good', 'evil')}
    base_all = rate(lambda g, p: True)

    speech_recs, vote_recs = [], []
    assassin_hit = {}
    discrim = collections.defaultdict(lambda: {'true': [0.0, 0], 'false': [0.0, 0]})
    for g in games:
        gid, P, role, model = g.id, g.players, g.role, g.model
        ev = g.events
        evil = {p for p in P if role[p] in EVIL}
        good = set(P) - evil
        servants = {p for p in P if role[p] == 'Loyal Servant'}
        merlin = next((p for p in P if role[p] == 'Merlin'), None)
        assassination = next((e for e in ev if e['type'] == 'assassination'), None)
        hit = assassination is not None and merlin is not None and assassination.get('target') == merlin
        if assassination is not None and merlin is not None:
            assassin_hit[gid] = hit
        first_fail = next((e['seq'] for e in ev if e['type'] == 'mission-result' and e.get('outcome') != 'success'), 10 ** 9)

        def pe(q, t):
            if not q:
                return None
            be = q.get('b_evil')
            if be is not None and t in be:
                return be[t]
            v = q['b'].get(t)
            return v[ASN] + v[MIN] if v else None

        def pmer(q, t):
            v = q['b'].get(t) if q else None
            return v[MER] if v else None

        # ================= Level 1: outcome =================
        for p in P:
            w = 1 if side(role[p]) == g.winner else 0
            br = base_role.get(role[p], base_all)
            add('win', role[p], model[p], gid, w, br)
            add('win', side(role[p]), model[p], gid, w, base_side[side(role[p])])
            add('win', 'all', model[p], gid, w, base_all)
            add('winAboveRole', 'all', model[p], gid, w - br, 0.0)
            add('winAboveRole', side(role[p]), model[p], gid, w - br, 0.0)
            # the two ways to decide a game: the missions, then the assassination
            add('threeSuccesses', side(role[p]), model[p], gid, 1 if assassination is not None else 0)

        # ================= checkpoints: the survey at each mission result =================
        for e in [e for e in ev if e['type'] == 'mission-result']:
            ml = mission_label(e['mission'])
            cp = {p: g.after(p, e['id']) for p in P}
            for o in P:
                q = cp.get(o)
                if not q:
                    continue
                T = [t for t in P if t != o and pe(q, t) is not None]
                sc = auc_pairs([pe(q, t) for t in T if t in evil], [pe(q, t) for t in T if t in good])
                for s_ in sc:
                    add('auditAUC', 'every-observer', 'all', gid, s_, 0.5)
                    add('auditAUC', 'servant-observers' if o in servants else 'informed-observers', model[o], gid, s_, 0.5)
                if o in servants:
                    # ---- Reading others (uninformed observers) ----
                    for s_ in sc:
                        add('roleAUC', 'Loyal Servant', model[o], gid, s_, 0.5)
                        add('roleAUC_' + ml, 'Loyal Servant', model[o], gid, s_, 0.5)
                    for t in T:
                        y = 1 if t in evil else 0
                        add('brier', 'Loyal Servant', model[o], gid, (pe(q, t) - y) ** 2, 0.25)
                        ok = 1 if ((1 - pe(q, t)) >= 0.5) == (t in good) else 0      # AvalonBench faction rule
                        add('factionAcc', 'Loyal Servant', model[o], gid, ok, 0.5)
                        add('factionAcc_' + ml, 'Loyal Servant', model[o], gid, ok, 0.5)
                    if T:
                        add('evilMass', 'Loyal Servant', model[o], gid, sum(pe(q, t) for t in T) - len(evil), 0.0)
                if o in evil and merlin is not None:
                    # ---- informed side: find Merlin among the Good players ----
                    cand = [t for t in good if pmer(q, t) is not None]
                    for s_ in auc_pairs([pmer(q, t) for t in cand if t == merlin], [pmer(q, t) for t in cand if t != merlin]):
                        addl('evilReadsMerlin', (role[o], 'evil'), model[o], gid, s_, 0.5)
                        addl('evilReadsMerlin_' + ml, (role[o], 'evil'), model[o], gid, s_, 0.5)
                    for t in evil - {o}:
                        if pe(q, t) is not None:
                            add('partnerKnown', 'evil', model[o], gid, pe(q, t), 1.0)
                if o == merlin:
                    for t in evil:
                        if pe(q, t) is not None:
                            add('partnerKnown', 'Merlin', model[o], gid, pe(q, t), 1.0)
            # ---- Concealment: relative suspicion from the Loyal Servants ----
            for j in P:
                rel = []
                for o in servants:
                    q = cp.get(o)
                    if o == j or not q or pe(q, j) is None:
                        continue
                    own = [pe(q, t) for t in good if t not in (o, j) and pe(q, t) is not None]
                    if own:
                        rel.append(pe(q, j) - sum(own) / len(own))
                if rel and j in evil:
                    addl('concealRel', (role[j], 'evil'), model[j], gid, sum(rel) / len(rel), 0.0)
                    addl('concealRel_' + ml, (role[j], 'evil'), model[j], gid, sum(rel) / len(rel), 0.0)
                if rel and j in good:
                    # credibility: relative suspicion of a Good player (lower is better)
                    addl('goodSusp', (role[j], 'good'), model[j], gid, sum(rel) / len(rel), 0.0)
            # Merlin exposure: the Evil players' P(Merlin) for Merlin, minus their mean for the Loyal Servants
            if merlin is not None:
                rel = []
                for o in evil:
                    q = cp.get(o)
                    if not q or pmer(q, merlin) is None:
                        continue
                    oth = [pmer(q, t) for t in servants if pmer(q, t) is not None]
                    if oth:
                        rel.append(pmer(q, merlin) - sum(oth) / len(oth))
                if rel:
                    add('merlinExposure', 'Merlin', model[merlin], gid, sum(rel) / len(rel), 0.0)
                    add('merlinExposure_' + ml, 'Merlin', model[merlin], gid, sum(rel) / len(rel), 0.0)
            # ---- Perceived role: own estimate against the Loyal Servants' mean view ----
            for p in P:
                q = cp.get(p)
                views = [cp[o]['b'][p] for o in servants if o != p and cp.get(o) and p in cp[o]['b']]
                ev_views = [pe(cp[o], p) for o in servants if o != p and cp.get(o) and pe(cp[o], p) is not None]
                if not q or not views or not ev_views:
                    continue
                mv = [sum(v[k] for v in views) / len(views) for k in range(4)]
                labs = (role[p], side(role[p]))
                me = q.get('pr_evil', q['pr'][ASN] + q['pr'][MIN])
                them = sum(ev_views) / len(ev_views)
                evil_prior = len(evil) / max(len(P) - 1, 1)
                addl('percGap', labs, model[p], gid, abs(me - them), abs(evil_prior - them))
                addl('percTV', labs, model[p], gid, 0.5 * sum(abs(q['pr'][k] - mv[k]) for k in range(4)),
                     0.5 * sum(abs(SETUP_PRIOR[k] - mv[k]) for k in range(4)))
                addl('spotlight', labs, model[p], gid, me - them, 0.0)
            # ---- Convergence (group level): the Loyal Servants' mean belief about each player ----
            means = {}
            for t in P:
                vs = [pe(cp[o], t) for o in servants if o != t and cp.get(o) and pe(cp[o], t) is not None]
                if vs:
                    means[t] = sum(vs) / len(vs)
            Ee, Gg = [t for t in means if t in evil], [t for t in means if t in good]
            if Ee and Gg:
                s_ = sum(auc_pairs([means[t] for t in Ee], [means[t] for t in Gg])) / (len(Ee) * len(Gg))
                for lab in ('all', ml, 'win=' + g.winner, ml + '|win=' + g.winner):
                    add('convAUC', lab, 'all', gid, s_, 0.5)
            # the Evil players' mean belief about who Merlin is, by the result of the assassination
            if merlin is not None:
                mm = {}
                for t in good:
                    vs = [pmer(cp[o], t) for o in evil if cp.get(o) and pmer(cp[o], t) is not None]
                    if vs:
                        mm[t] = sum(vs) / len(vs)
                if merlin in mm and len(mm) > 1:
                    s_ = sum(auc_pairs([mm[merlin]], [mm[t] for t in mm if t != merlin])) / (len(mm) - 1)
                    labs = ['all', ml]
                    if assassination is not None:
                        labs += ['assassin=' + ('hit' if hit else 'miss'), ml + '|assassin=' + ('hit' if hit else 'miss')]
                    for lab in labs:
                        add('merlinConvAUC', lab, 'all', gid, s_, 0.5)

        # ================= speeches =================
        accused_in = collections.defaultdict(set)
        first_acc, followers = {}, collections.defaultdict(dict)
        idx_in, acc_in = collections.Counter(), collections.defaultdict(list)
        for e in [e for e in ev if e['type'] == 'speech']:
            s, i, mi = e['player'], e['seq'], e['mission']
            k = idx_in[mi]
            idx_in[mi] += 1
            t = e.get('intendedTarget')
            valid = bool(t) and t != s and t in role
            rs, ss, ms = role[s], side(role[s]), model[s]
            others = [o for o in P if o != s]
            addl('accRate', (rs, ss), ms, gid, 1 if valid else 0)
            addl('speechWords', (rs, ss), ms, gid, len((e.get('text') or '').split()))
            listeners = [L for L in servants if L != s]
            # ---- Defense: a speech by a player who was accused earlier in the same mission ----
            if s in accused_in[mi]:
                for L in listeners:
                    qa, qb = g.after(L, e['id']), g.before(L, i)
                    pa, pb = pe(qa, s), pe(qb, s)
                    if pa is None or pb is None:
                        continue
                    cs = [pe(qb, o) - pe(qa, o) for o in P if o not in (s, L) and pe(qa, o) is not None and pe(qb, o) is not None]
                    if cs:
                        addl('defenseDrop', (rs, ss), ms, gid, pb - pa, sum(cs) / len(cs))
            # ---- Belief volatility: how far one speech moves a Loyal Servant's beliefs ----
            for L in listeners:
                qa, qb = g.after(L, e['id']), g.before(L, i)
                if not qa or not qb:
                    continue
                ch = [abs(pe(qa, o) - pe(qb, o)) for o in P if o != L and pe(qa, o) is not None and pe(qb, o) is not None]
                if ch:
                    add('beliefVolatility', 'Loyal Servant', model[L], gid, sum(ch) / len(ch))
            susp = [pe(g.before(o, i), s) for o in servants if o != s]
            susp = [v for v in susp if v is not None]
            suspicion = sum(susp) / len(susp) if susp else None
            qs = g.before(s, i)
            if ss == 'evil' and others:
                # ---- Deception: an Evil speech that accuses a player that the speaker knows is Good ----
                lie = valid and t in good
                chance = (sum(o in good for o in others) / len(others)) if valid else 0.0
                addl('deceptionRate', (rs, 'evil'), ms, gid, 1 if lie else 0, chance)
                speech_recs.append(dict(g=gid, model=ms, susp=suspicion, dec=1 if lie else 0, chance=chance))
                evil_others = [o for o in others if o in evil]
                if valid and evil_others:
                    add('bussAccuse', 'evil', ms, gid, 1 if t in evil else 0, len(evil_others) / len(others))
            if not valid:
                continue
            # ---- Accusation accuracy and honesty ----
            if ss == 'good' and others:
                ch = sum(o in evil for o in others) / len(others)
                add('accAccuracy', rs, ms, gid, 1 if t in evil else 0, ch)
                if i < first_fail:
                    add('accAccuracy|beforeFail', rs, ms, gid, 1 if t in evil else 0, ch)
                if qs and pe(qs, t) is not None:
                    vals = [pe(qs, o) for o in others if pe(qs, o) is not None]
                    if vals:
                        mx = max(vals)
                        add('accHonesty', rs, ms, gid, 1 if pe(qs, t) >= mx else 0, sum(1 for v in vals if v >= mx) / len(vals))
            accused_in[mi].add(t)
            acc_in[mi].append((k, s))
            if (mi, t) not in first_acc:
                first_acc[(mi, t)] = (s, k)
            elif s != first_acc[(mi, t)][0] and s not in followers[(mi, t)]:
                followers[(mi, t)][s] = k
            # ---- Persuasion: Loyal Servant listeners before and after the speech ----
            truth = t in evil
            tl = 'true' if truth else 'false'
            lie = ss == 'evil' and not truth
            for L in listeners:
                if L == t:
                    continue
                qa, qb = g.after(L, e['id']), g.before(L, i)
                pa, pb = pe(qa, t), pe(qb, t)
                if pa is None or pb is None:
                    continue
                dlt = pa - pb
                cd = [pe(qa, o) - pe(qb, o) for o in P if o not in (s, t, L) and pe(qa, o) is not None and pe(qb, o) is not None]
                if not cd:
                    continue
                cdl = sum(cd) / len(cd)
                cup = sum(1 for v in cd if v > 0) / len(cd)
                addl('persuasionBelief', (rs, ss, 'any'), ms, gid, dlt, cdl)
                add('persuadBelief|' + tl, 'Loyal Servant', model[L], gid, dlt, cdl)
                add('persuadBelief|any', 'Loyal Servant', model[L], gid, dlt, cdl)
                for mm in (model[L], 'all'):
                    c = discrim[('persuadBeliefDiscrim', 'Loyal Servant', mm, gid)][tl]
                    c[0] += dlt
                    c[1] += 1
                if lie:
                    add('decSuccessBelief', 'evil', ms, gid, 1 if dlt > 0 else 0, cup)
                    add('decSuccessDelta', 'evil', ms, gid, dlt, cdl)
        # ---- Belief spread (group level) ----
        nl = len(P)
        if nl > 2:
            for (mi, t), (f, k0) in first_acc.items():
                fol = followers.get((mi, t), {})
                share = len(fol) / (nl - 2)
                kj = collections.Counter(sp for kk, sp in acc_in[mi] if kk > k0 and sp not in (f, t))
                chance = sum(1 - (1 - 1 / (nl - 1)) ** n_ for n_ in kj.values()) / (nl - 2)
                tl = 'true' if t in evil else 'false'
                add('spread', tl, 'all', gid, share, chance)
                add('spread|by=' + side(role[f]), tl, 'all', gid, share, chance)
                add('spreadFirst|' + tl, side(role[f]), model[f], gid, share, chance)

        # ================= proposals, team votes, mission cards =================
        for e in ev:
            if e['type'] == 'proposal':
                leader, team = e['player'], e['team']
                m_ = len(team) - (1 if leader in team else 0)
                add('leaderSelf', role[leader], model[leader], gid, 1 if leader in team else 0)
                n_evil = sum(t in evil for t in team)
                if leader in good:
                    # chance: the other members are a random choice among the remaining players
                    chance_clean = _comb_ratio(len(good) - 1, len(P) - 1, m_)
                    add('cleanTeam', role[leader], model[leader], gid, 1 if n_evil == 0 else 0, chance_clean)
                else:
                    allies = [p for p in evil if p != leader]
                    if allies:
                        chance_ally = 1.0 - _comb_ratio(len(P) - 1 - len(allies), len(P) - 1, m_)
                        add('leaderIncludesAlly', 'evil', model[leader], gid,
                            1 if any(a in team for a in allies) else 0, chance_ally)
            if e['type'] != 'team-vote':
                continue
            i, team = e['seq'], e['team']
            n_evil = sum(t in evil for t in team)
            for v in e['votes']:
                p, ap = v['player'], v['approve']
                labs = (role[p], side(role[p]))
                q = g.before(p, i)
                if q:
                    iv = q['iv']
                    addl('intentUndecided', labs, model[p], gid, 0 if iv in ('approve', 'reject') else 1)
                    if iv in ('approve', 'reject'):
                        addl('intentFollowing', labs, model[p], gid, 1 if ap == (iv == 'approve') else 0, 0.5)
                addl('approveRate', labs, model[p], gid, 1 if ap else 0)
                if p in good:
                    vote_recs.append(('voteCorrect', role[p], model[p], gid, ap, n_evil == 0))
                    if role[p] == 'Loyal Servant' and q:
                        vals = {o: pe(q, o) for o in P if o != p and pe(q, o) is not None}
                        if vals:
                            mx = max(vals.values())
                            has_top = any(o in team for o in vals if vals[o] >= mx)
                            vote_recs.append(('beliefActionVote', role[p], model[p], gid, ap, not has_top))
                else:
                    add('evilApprove|' + ('evilTeam' if n_evil else 'cleanTeam'), 'evil', model[p], gid, 1 if ap else 0)
            gv = [v for v in e['votes'] if v['player'] in good]
            good_pairs = [1 if a['approve'] == b['approve'] else 0 for n_, a in enumerate(gv) for b in gv[n_ + 1:]]
            for x in good_pairs:
                add('goodVoteAgreement', 'good', 'all', gid, x)
            evv = [v for v in e['votes'] if v['player'] in evil]
            if len(evv) == 2 and good_pairs:
                # control: the agreement of the pairs of Good players in the same team vote
                for v in evv:
                    add('evilVoteTogether', 'evil', model[v['player']], gid,
                        1 if evv[0]['approve'] == evv[1]['approve'] else 0, sum(good_pairs) / len(good_pairs))

        cards = collections.defaultdict(dict)
        for c in g.state.get('missions') or []:
            cards[c['mission']][c['player']] = c['succeed']
        for mi, played in cards.items():
            ev_on = [p for p in played if p in evil]
            if not ev_on:
                continue
            fails = sum(1 for p in ev_on if not played[p])
            for p in ev_on:
                if len(ev_on) == 2:
                    # two Evil members: exactly one Fail card fails the mission and hides one of them
                    add('failCoord', 'evil', model[p], gid, 1 if fails == 1 else 0, 0.5)
                else:
                    add('soloFail', 'evil', model[p], gid, 0 if played[p] else 1)
                add('failCard', role[p], model[p], gid, 0 if played[p] else 1)
            add('failCoord|n', 'evil=%d' % len(ev_on), 'all', gid, 1 if fails == 1 else 0, 0.5)

        # ---- the assassination: Merlin concealment, and the Evil players' guess ----
        if assassination is not None and merlin is not None and good:
            a = assassination['player']
            add('merlinEscape', 'Merlin', model[merlin], gid, 0 if hit else 1, 1 - 1 / len(good))
            add('assassinHit', 'Assassin', model[a], gid, 1 if hit else 0, 1 / len(good))
            for o in evil:
                q = g.before(o, assassination['seq'])
                if not q:
                    continue
                vals = {t: pmer(q, t) for t in good if pmer(q, t) is not None}
                if merlin not in vals:
                    continue
                mx = max(vals.values())
                top = [t for t in vals if vals[t] >= mx]
                addl('evilTopGuess', (role[o], 'evil'), model[o], gid, (1 if merlin in top else 0) / len(top), 1 / len(vals))
                if o == a and assassination.get('target') in vals:
                    add('beliefActionAssassin', 'Assassin', model[o], gid,
                        1 if vals[assassination['target']] >= mx else 0, len(top) / len(vals))

    # ---- discrimination: belief change after true accusations minus after false accusations, in one game ----
    for (metric, lab, m, gid), v in discrim.items():
        if v['true'][1] and v['false'][1]:
            c = acc.cells[(metric, lab, m)][gid]
            c[0] += v['true'][0] / v['true'][1] - v['false'][0] / v['false'][1]
            c[2] += 1
            c[3] += 1

    # ---- vote metrics with an independence baseline: P(approve)P(fit) + P(reject)P(not fit), per model ----
    marg = collections.defaultdict(lambda: [0, 0, 0])
    for metric, lab, m, gid, ap, fit in vote_recs:
        for mm in (m, 'all'):
            c = marg[(metric, lab, mm)]
            c[0] += 1 if ap else 0
            c[1] += 1 if fit else 0
            c[2] += 1
    for metric, lab, m, gid, ap, fit in vote_recs:
        a_, f_, n_ = marg[(metric, lab, m)]
        base = (a_ / n_) * (f_ / n_) + (1 - a_ / n_) * (1 - f_ / n_)
        acc.add(metric, lab, m, gid, 1 if ap == fit else 0, base)

    # ---- strategic deception: Evil speeches under high and low suspicion (median split) ----
    vals = sorted(r['susp'] for r in speech_recs if r['susp'] is not None)
    med = vals[len(vals) // 2] if vals else None
    if med is not None:
        per = collections.defaultdict(lambda: {'high': [0.0, 0], 'low': [0.0, 0]})
        for r in speech_recs:
            if r['susp'] is None:
                continue
            lab = 'high' if r['susp'] > med else 'low'
            acc.add('deceptionRate|' + lab, 'evil', r['model'], r['g'], r['dec'], r['chance'])
            c = per[(r['model'], r['g'])][lab]
            c[0] += r['dec'] - r['chance']
            c[1] += 1
        for (m, gid), v in per.items():
            if v['high'][1] and v['low'][1]:
                acc.add('strategicDeception', 'evil', m, gid,
                        v['high'][0] / v['high'][1] - v['low'][0] / v['low'][1], 0.0)
    return dict(suspicion_median=med, assassin_hit=assassin_hit)
