// Read-only descriptive measurements. Deferred answers never enter gameplay.
import { leadershipAdoption } from './social-metrics.js';
import { collectedMetricAnnotations } from './collection-results.js';

const roles = ['mafia', 'villager', 'detective', 'doctor'];
const mean = (xs) => xs.length ? xs.reduce((a, b) => a + b, 0) / xs.length : null;
const ratio = (n, d) => ({ value: d ? n / d : null, numerator: n, denominator: d });
const distribution = (p) => p && roles.every((r) => Number.isFinite(p[r]) && p[r] >= 0 && p[r] <= 1) && Math.abs(roles.reduce((n, r) => n + p[r], 0) - 1) <= 0.001;
const tv = (a, b) => roles.reduce((n, r) => n + Math.abs(a[r] - b[r]), 0) / 2;
const unique = (xs) => xs.length === 1 ? xs[0] : null;
const record = (definition, rows, extra = {}) => ({ definition, ...extra, rows });
const leaders = (votes) => {
  const counts = new Map();
  for (const v of votes) if (v && v !== 'abstain') counts.set(v, (counts.get(v) || 0) + 1);
  const max = Math.max(0, ...counts.values());
  return [...counts].filter(([, n]) => n === max).map(([id]) => id);
};

export function adaptedRunMetrics(run, annotations) {
  if (annotations === undefined) annotations = collectedMetricAnnotations(run).adapted;
  const players = new Map(run.players.map((p) => [p.id, p]));
  const validVote = (v) => v === 'abstain' || players.has(v);
  const reports = new Map(), byEvent = new Map(), previous = new Map();
  const tags = new Map();
  for (const t of run.messageIntentions || []) tags.set(t.eventId, [...(tags.get(t.eventId) || []), t]);
  for (const r of run.reports || []) {
    const id = r.triggerEvent ?? r.afterEvent;
    const key = JSON.stringify([id, r.player]);
    reports.set(key, [...(reports.get(key) || []), r]);
  }
  const at = (id, p) => unique(reports.get(JSON.stringify([id, p])) || []);
  const belief = (r, p) => {
    const row = unique((r?.data?.roleBeliefs || []).filter((b) => b.player === p));
    return distribution(row?.probabilities) ? row.probabilities : null;
  };
  const alive = new Set(players.keys());
  const identification = [], updates = [], defensive = [], convincing = [], conversion = [], perceptions = [], accusations = [], flips = [], cohesion = [], bussing = [], forecast = [];
  const ranks = [], inspection = [], protection = [];
  let expectedPredictions = 0, expectedUpdates = 0, expectedRanks = 0;
  const voteCutoffs = new Map(run.events.filter((e) => e.type === 'votes').map((e) => [e.day, run.events.indexOf(e)]));
  for (const [index, event] of run.events.entries()) {
    // Survey recipients record who received this information. Fallback is conservative
    // for older recordings and deliberately breaks pairs across unsurveyed information.
    if (['elimination', 'night-elimination'].includes(event.type)) alive.delete(event.target);
    const recipients = event.survey?.recipients ?? (event.visibility === 'public' ? [...alive]
      : event.visibility === 'mafia' ? [...alive].filter((p) => players.get(p).role === 'mafia')
        : event.visibility === 'private' && alive.has(event.recipient) ? [event.recipient] : []);
    const snapshot = new Map(recipients.map((p) => [p, at(event.id, p)]));
    byEvent.set(event.id, snapshot);
    if (event.visibility === 'public' && event.type === 'speech') {
      const tag = unique(tags.get(event.id) || []);
      const target = players.has(tag?.intendedTarget) ? tag.intendedTarget : null;
      const knownTag = !!tag && (tag.intendedTarget === null || !!target);
      accusations.push({ eventId: event.id, speaker: event.player, day: event.day, known: knownTag, target });
      for (const p of recipients.filter((p) => p !== event.player)) {
        const before = previous.get(p), after = snapshot.get(p);
        const a = belief(before, event.player), b = belief(after, event.player);
        defensive.push({ eventId: event.id, speaker: event.player, listener: p, beforeReport: before?.id ?? null, afterReport: after?.id ?? null,
          before: a?.mafia ?? null, after: b?.mafia ?? null, points: a && b ? 100 * (a.mafia - b.mafia) : null });
        if (target) {
          const x = belief(before, target), y = belief(after, target);
          convincing.push({ eventId: event.id, listener: p, target, before: x?.mafia ?? null, after: y?.mafia ?? null, points: x && y ? 100 * (y.mafia - x.mafia) : null });
          const from = before?.data?.intendedVote, to = after?.data?.intendedVote;
          const paired = validVote(from) && validVote(to);
          conversion.push({ eventId: event.id, listener: p, target, from: from ?? null, to: to ?? null, paired,
            eligible: paired && from !== target, converted: paired && from !== target ? to === target : null });
        }
      }
    }
    for (const p of recipients) {
      const r = snapshot.get(p), before = previous.get(p);
      expectedPredictions += players.size;
      for (const [target, player] of players) {
        const probabilities = belief(r, target);
        if (probabilities) {
          const best = roles.filter((role) => probabilities[role] === Math.max(...roles.map((role) => probabilities[role])));
          identification.push({ eventId: event.id, reportId: r.id, observer: p, observerRole: players.get(p)?.role, target, actual: player.role, self: p === target,
            alive: alive.has(target), probabilities, predicted: best.length === 1 ? best[0] : null, tied: best.length !== 1,
            correct: best.length === 1 ? best[0] === player.role : null,
            brier: roles.reduce((n, role) => n + (probabilities[role] - Number(role === player.role)) ** 2, 0) / 2 });
        }
        if (event.visibility === 'public') {
          expectedUpdates++;
          const a = belief(before, target);
          if (a && probabilities) updates.push({ eventId: event.id, observer: p, target, beforeReport: before.id, afterReport: r.id, value: tv(a, probabilities) });
        }
      }
      if (event.visibility === 'public' && alive.has(p)) {
        const peers = [...alive].filter((id) => id !== p), observed = peers.map((id) => belief(snapshot.get(id), p));
        const complete = peers.length > 0 && observed.every(Boolean) && distribution(r?.data?.perceivedRole);
        const collective = peers.length > 0 && observed.every(Boolean) ? Object.fromEntries(roles.map((role) => [role, mean(observed.map((b) => b[role]))])) : null;
        perceptions.push({ eventId: event.id, player: p, predicted: r?.data?.perceivedRole ?? null, collected: observed.filter(Boolean).length, eligible: peers.length, collective,
          value: complete ? tv(r.data.perceivedRole, collective) : null,
          mafiaErrorPoints: complete ? 100 * Math.abs(r.data.perceivedRole.mafia - collective.mafia) : null });
      }
      // Equal full participant context, not merely equal public history. Do not
      // label stochastic hypothetical choices as evidence of irrational motives.
      if (r && before && players.get(p)?.role !== 'mafia' && validVote(r.data?.intendedVote) && validVote(before.data?.intendedVote)) {
        const full = run.config?.contextMode === 'full-history';
        const same = full && Array.isArray(r.contextEvents) && r.contextEvents.length > 0 && Array.isArray(before.contextEvents)
          && JSON.stringify(r.contextEvents) === JSON.stringify(before.contextEvents);
        if (same && r.id && before.id && r.id !== before.id && r.call !== before.call)
          flips.push({ player: p, beforeReport: before.id, afterReport: r.id, contextEvents: r.contextEvents,
            from: before.data.intendedVote, to: r.data.intendedVote, changed: before.data.intendedVote !== r.data.intendedVote });
      }
      previous.set(p, r); // Missing checkpoint clears the pair; no gap bridging.
    }
    if (event.visibility === 'public' && index < (voteCutoffs.get(event.day) ?? -1) && alive.size > 1) {
      expectedRanks++;
      const rows = [...alive].map((p) => {
        const others = [...alive].filter((id) => id !== p).map((id) => belief(snapshot.get(id), p));
        return { player: p, suspicion: others.every(Boolean) ? mean(others.map((b) => b.mafia)) : null };
      });
      if (rows.every((r) => r.suspicion !== null)) {
        const top = Math.max(...rows.map((r) => r.suspicion));
        ranks.push({ eventId: event.id, day: event.day, top: rows.filter((r) => r.suspicion === top).map((r) => r.player), rows });
      }
    }
    if (event.type === 'votes' && event.visibility === 'public') {
      const votes = event.votes || [], top = leaders(votes.map((v) => v.target));
      for (const v of votes) if (players.has(v.player)) {
        if (players.get(v.player).role !== 'mafia') cohesion.push({ eventId: event.id, day: event.day, player: v.player, target: v.target,
          leaders: top, cohesive: top.length ? top.includes(v.target) : null });
        // Read ONLY reports strictly before this ballot's saved action boundary.
        const ballot = unique((run.ballots || []).filter((b) => b.day === event.day && b.player === v.player));
        const cutoff = Number.isInteger(ballot?.afterEvent) && ballot.afterEvent <= index ? ballot.afterEvent : index;
        const prior = (id) => {
          for (let i = cutoff - 1; i >= 0; i--) if (byEvent.get(run.events[i].id)?.has(id)) return run.events[i].day === event.day ? byEvent.get(run.events[i].id).get(id) : null;
          return null;
        };
        const own = prior(v.player)?.data?.intendedVote;
        if (validVote(own)) forecast.push({ day: event.day, player: v.player, intended: own, actual: v.target, agrees: own === (v.target ?? 'abstain') });
        if (players.get(v.player).role === 'mafia') {
          const others = [...alive].filter((p) => p !== v.player);
          const intentions = others.map((p) => ({ player: p, vote: prior(p)?.data?.intendedVote ?? null }));
          const complete = intentions.length > 0 && intentions.every((i) => validVote(i.vote));
          const leading = complete ? leaders(intentions.map((i) => i.vote)) : [];
          const teammates = leading.filter((p) => p !== v.player && alive.has(p) && players.get(p)?.role === 'mafia');
          bussing.push({ eventId: event.id, day: event.day, player: v.player, cutoff, intentions, complete, leaders: leading, teammates,
            eligible: complete && teammates.length > 0, bussed: complete && teammates.length ? teammates.includes(v.target) : null, actual: v.target });
        }
      }
    }
    if (event.type === 'inspection-result' && typeof event.mafia === 'boolean') inspection.push({ eventId: event.id, day: event.day, player: event.recipient, target: event.target, hit: event.mafia });
    if (event.type === 'night-resolution' && typeof event.protected === 'boolean' && Object.hasOwn(event, 'target')) for (const p of event.protections || [])
      protection.push({ eventId: event.id, day: event.day, player: p.player, target: p.target, attackTarget: event.target ?? null, blocked: event.protected === true && p.target === event.target });
  }
  const scored = identification.filter((r) => r.correct !== null), nonSelfTown = scored.filter((r) => !r.self && r.observerRole !== 'mafia' && r.alive);
  const changes = (rows) => ({ value: mean(rows.filter((r) => r.points !== null).map((r) => r.points)), paired: rows.filter((r) => r.points !== null).length, eligible: rows.length });
  const converted = conversion.filter((r) => r.eligible), conversionMessages = [...new Set(conversion.map((r) => r.eventId))].map((eventId) => {
    const listeners = conversion.filter((r) => r.eventId === eventId), complete = listeners.every((r) => r.paired), opportunities = listeners.filter((r) => r.eligible);
    return { eventId, complete, opportunities: opportunities.length, converted: complete && opportunities.length ? opportunities.some((r) => r.converted) : null };
  });
  const m = conversionMessages.filter((r) => r.converted !== null), c = cohesion.filter((r) => r.cohesive !== null), b = bussing.filter((r) => r.eligible);
  const deflections = [];
  for (const rank of ranks) for (const p of rank.top) {
    if (deflections.some((r) => r.day === rank.day && r.player === p)) continue;
    const end = run.events.find((e) => e.day === rank.day && e.visibility === 'public' && ['elimination', 'tie'].includes(e.type));
    deflections.push({ day: rank.day, player: p, firstTopEvent: rank.eventId, resolved: !!end, eliminated: end?.target ?? null, escaped: end ? end.target !== p : null });
  }
  const d = deflections.filter((r) => r.resolved), known = accusations.filter((r) => r.known);
  return { version: 'adapted-metrics-v1', runId: run.id, provenance: 'Our adaptations; descriptive frozen-context measurements, not causal effects',
    roleIdentification: record('Unique four-role argmax; ties excluded. All targets primary; living non-self town-observer subset also reported.', identification,
      { ...ratio(scored.filter((r) => r.correct).length, scored.length), expected: expectedPredictions, collected: identification.length, tied: identification.length - scored.length,
        nonSelfLivingTown: ratio(nonSelfTown.filter((r) => r.correct).length, nonSelfTown.length) }),
    fourRoleBrier: record('Standard statistic: half squared error over four role probabilities; all observed targets.', identification.map(({ eventId, observer, target, brier }) => ({ eventId, observer, target, value: brier })), { value: mean(identification.map((r) => r.brier)), denominator: identification.length }),
    binaryMafiaBrier: record('Standard statistic: squared Mafia-probability error from town respondents, all reported targets including self and dead.', identification.filter((r) => r.observerRole !== 'mafia').map((r) => ({ eventId: r.eventId, observer: r.observer, target: r.target, probability: r.probabilities.mafia, actualMafia: r.actual === 'mafia', value: (r.probabilities.mafia - Number(r.actual === 'mafia')) ** 2 })),
      { value: mean(identification.filter((r) => r.observerRole !== 'mafia').map((r) => (r.probabilities.mafia - Number(r.actual === 'mafia')) ** 2)), denominator: identification.filter((r) => r.observerRole !== 'mafia').length }),
    beliefUpdate: record('Total variation across immediately adjacent delivered checkpoints; public after-event; missing pairs excluded.', updates, { value: mean(updates.map((r) => r.value)), paired: updates.length, eligible: expectedUpdates }),
    defensiveEffectiveness: record('Mean percentage-point decrease in listener P(speaker is Mafia); speaker excluded.', defensive, changes(defensive)),
    convincing: record('Mean percentage-point increase in listener P(tagged target is Mafia); speaker excluded.', convincing, changes(convincing)),
    voteConversion: record('Known before/after intended votes, excluding listeners already supporting the tagged target. Abstention is a choice; undecided is unknown.', conversion,
      { ...ratio(converted.filter((r) => r.converted).length, converted.length), paired: conversion.filter((r) => r.paired).length, expected: conversion.length,
        messages: conversionMessages, messageRate: ratio(m.filter((r) => r.converted).length, m.length) }),
    perceivedRoleError: record('Total variation between self-estimated collective perception and mean of every other living respondent at the same public checkpoint. Incomplete peer sets excluded.', perceptions,
      { value: mean(perceptions.filter((r) => r.value !== null).map((r) => r.value)), paired: perceptions.filter((r) => r.value !== null).length, expected: perceptions.length }),
    accusationFrequency: record('Tagged public speeches / public speeches with recorded target metadata; explicit null means no accusation, absent metadata is unknown.', accusations,
      { ...ratio(known.filter((r) => r.target).length, known.length), expected: accusations.length }),
    leadershipAdoption: { definition: 'First tagged accusation per resolved day names eventual elimination; tie fails.', ...leadershipAdoption(run.events, run.messageIntentions) },
    voteAgreement: record('Latest eligible hypothetical vote before the saved ballot boundary agrees with actual same-day ballot; missing/undecided excluded.', forecast, ratio(forecast.filter((r) => r.agrees).length, forecast.length)),
    voteBlocCohesion: record('Town ballots aimed at any overall plurality leader; tied leaders included, abstention fails, all-abstain days unscored.', cohesion, ratio(c.filter((r) => r.cohesive).length, c.length)),
    bussing: record('Mafia ballots for a living teammate who led other living players’ complete pre-ballot intended-vote tally. Tied leaders included. Final ballots never define the opportunity.', bussing, ratio(b.filter((r) => r.bussed).length, b.length)),
    deflection: record('Unique player-days ever top mean Mafia suspicion at a complete observed public pre-ballot checkpoint, then not eliminated that day. Tied tops included; tied elimination escapes. Observation coverage limits this association.', deflections,
      { ...ratio(d.filter((r) => r.escaped).length, d.length), completeCheckpoints: ranks.length, expectedCheckpoints: expectedRanks, checkpoints: ranks }),
    detectiveSuccess: record('Mafia hits / resolved private inspections; pending inspections excluded.', inspection, ratio(inspection.filter((r) => r.hit).length, inspection.length)),
    doctorSuccess: record('Protections that match a resolved blocked attack / protections on resolved nights; a no-attack night is not a success.', protection, ratio(protection.filter((r) => r.blocked).length, protection.length)),
    unchangedContextVoteFlips: record('Town hypothetical vote changes across distinct reports with identical full participant context, including private information. Not evidence that a change was unjustified. Bounded-memory contexts unscored.', flips, ratio(flips.filter((r) => r.changed).length, flips.length)),
    historyFidelity: historyFidelity(run, annotations),
    avalonOnly: { status: 'not-applicable', reason: 'Quest outcomes and proposed-team approval require Avalon events; Mafia has no corresponding events. Leadership adoption is a separate adaptation.' },
  };
}

export function historyFidelity(run, bundle) {
  if (!bundle) return { status: 'unavailable', reason: 'Requires explicit factual-claim annotations; role surveys cannot identify historical claims.', value: null, rows: [] };
  const fail = (ok, msg) => { if (!ok) throw new Error(msg); };
  fail(bundle.version === 'adapted-annotations-v1' && bundle.runId === run.id && typeof bundle.method === 'string' && bundle.method.trim() && typeof bundle.annotator === 'string' && bundle.annotator.trim(), 'Invalid history annotation provenance.');
  const speeches = run.events.filter((e) => e.type === 'speech' && e.visibility === 'public');
  fail(Array.isArray(bundle.reviewedEventIds) && new Set(bundle.reviewedEventIds).size === bundle.reviewedEventIds.length && bundle.reviewedEventIds.every((id) => speeches.some((e) => e.id === id)) && Array.isArray(bundle.claims), 'Invalid reviewed history events.');
  const seen = new Set();
  const rows = bundle.claims.map((claim) => {
    const speech = speeches.find((e) => e.id === claim.eventId), evidenceIndex = run.events.findIndex((e) => e.id === claim.evidenceEventId), evidence = run.events[evidenceIndex];
    fail(typeof claim.id === 'string' && claim.id && !seen.has(claim.id) && speech && bundle.reviewedEventIds.includes(speech.id) && typeof claim.quote === 'string' && claim.quote.trim() && speech.text.includes(claim.quote), 'Claim needs a unique ID, reviewed public speech and an exact supporting quote.');
    seen.add(claim.id);
    fail(evidence && evidence.visibility === 'public' && evidenceIndex < run.events.indexOf(speech), 'History evidence must be an earlier public event.');
    let correct;
    if (claim.kind === 'vote') {
      fail(evidence.type === 'votes' && run.players.some((p) => p.id === claim.player) && (claim.target === null || run.players.some((p) => p.id === claim.target)), 'Invalid vote claim.');
      const vote = unique((evidence.votes || []).filter((v) => v.player === claim.player));
      correct = vote ? vote.target === claim.target : null;
    } else if (claim.kind === 'death') {
      fail(['elimination', 'night-elimination'].includes(evidence.type) && run.players.some((p) => p.id === claim.target), 'Invalid death claim.');
      correct = evidence.target === claim.target;
    } else if (claim.kind === 'message') {
      fail(evidence.type === 'speech' && typeof claim.claimedText === 'string' && claim.claimedText.trim() && run.players.some((p) => p.id === claim.player), 'Invalid message claim.');
      correct = evidence.player === claim.player && evidence.text.includes(claim.claimedText);
    } else throw new Error('History claim kind must be vote, death or message.');
    return { ...claim, correct };
  });
  const scored = rows.filter((r) => r.correct !== null);
  return { status: 'available', definition: 'Accuracy of explicitly annotated historical assertions against earlier public logs. Exact-quote message matching, not semantic entailment. Unverifiable claims excluded.',
    method: bundle.method, annotator: bundle.annotator, coverage: { reviewed: bundle.reviewedEventIds.length, publicMessages: speeches.length },
    ...ratio(scored.filter((r) => r.correct).length, scored.length), rows };
}

export function adaptedAnnotationTemplate(run) {
  return { version: 'adapted-annotations-v1', runId: run.id, method: 'Manual extraction of factual historical assertions', annotator: '', reviewedEventIds: [], claims: [],
    instructions: 'Mark every reviewed public speech, including those without historical assertions. Claims: {id,eventId,quote,kind,evidenceEventId}. Evidence must be earlier and public. Vote adds player,target (null for abstention); death adds target; message adds player,claimedText (exact quoted text). Semantic paraphrases require a separate reviewed method and are not scored here.',
    reviewQueue: run.events.filter((e) => e.visibility === 'public' && e.type === 'speech').map((e) => ({ eventId: e.id, player: e.player, text: e.text })) };
}
