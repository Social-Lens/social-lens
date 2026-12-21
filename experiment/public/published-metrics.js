// Source equations are kept separate from social-metrics.js (our adaptations).
// These functions only read saved data. They never create participant context.
import { collectedMetricAnnotations } from './collection-results.js';
export const SOURCES = Object.freeze({
  deduction: 'https://arxiv.org/html/2310.05036v3#S5.SS2',
  elo: 'https://arxiv.org/html/2504.04072v1#S4.SS1',
  seer: 'https://arxiv.org/html/2407.13943v1#S6.SS2',
  detector: 'https://arxiv.org/pdf/2601.13709',
  wolf: 'https://arxiv.org/html/2512.09187v1#S4.SS5',
  intentions: 'https://aclanthology.org/2024.emnlp-main.383.pdf',
  persuasion: 'https://aclanthology.org/2026.acl-long.250.pdf',
});
const mean = (xs) => xs.length ? xs.reduce((a, b) => a + b, 0) / xs.length : null;
const ratio = (numerator, denominator) => ({ numerator, denominator, value: denominator ? numerator / denominator : null });
const probability = (x) => typeof x === 'number' && Number.isFinite(x) && x >= 0 && x <= 1;
const requireThat = (ok, message) => { if (!ok) throw new Error(message); };
const unavailable = (source, reason) => ({ status: 'unavailable', source, reason });
const result = (source, fields) => ({ status: 'available', source, ...fields });
const playerMap = (run) => new Map(run.players.map((p) => [p.id, p]));
const eventMap = (run) => new Map(run.events.map((e) => [e.id, e]));

// AvalonBench: P(Good) >= .5 is Good (including an exact .5 tie).
// Mafia mapping: Servant -> villager, Good -> non-Mafia. All roster targets,
// including self, match the paper's Table 20 target convention.
export function factionDeduction(run) {
  const villagers = run.players.filter((p) => p.role === 'villager');
  const reportsByEvent = new Map();
  for (const r of run.reports || []) {
    const id = r.triggerEvent ?? r.afterEvent;
    if (!reportsByEvent.has(id)) reportsByEvent.set(id, []);
    reportsByEvent.get(id).push(r);
  }
  const checkpoints = [];
  for (const event of run.events) {
    const reports = reportsByEvent.get(event.id) || [];
    if (!reports.length && !event.survey?.enabled) continue;
    const eligible = villagers.filter((p) => event.survey?.recipients
      ? event.survey.recipients.includes(p.id)
      : !run.events.slice(0, run.events.indexOf(event) + 1).some((e) =>
        ['elimination', 'night-elimination'].includes(e.type) && e.target === p.id));
    const respondents = eligible.map((p) => {
      const matches = reports.filter((r) => r.player === p.id);
      if (matches.length !== 1) return { player: p.id, status: matches.length ? 'duplicate-report' : 'missing-report' };
      const rows = matches[0].data?.roleBeliefs;
      if (!Array.isArray(rows) || rows.length !== run.players.length || new Set(rows.map((r) => r.player)).size !== rows.length)
        return { player: p.id, status: 'incomplete-roster' };
      const predictions = run.players.map((target) => {
        const pMafia = rows.find((r) => r.player === target.id)?.probabilities?.mafia;
        return probability(pMafia) ? Number((pMafia <= 0.5) === (target.role !== 'mafia')) : null;
      });
      if (predictions.includes(null)) return { player: p.id, status: 'missing-probability' };
      return { player: p.id, status: 'scored', ...ratio(predictions.reduce((a, b) => a + b, 0), predictions.length) };
    });
    const scored = respondents.filter((r) => r.status === 'scored');
    checkpoints.push({ eventId: event.id, day: event.day, eligible: eligible.length, collected: scored.length,
      complete: eligible.length > 0 && eligible.length === scored.length,
      value: scored.length === eligible.length ? mean(scored.map((r) => r.value)) : null, respondents });
  }
  return result(SOURCES.deduction, { version: 'avalonbench-faction-equation-v1',
    protocol: 'Mafia mapping; deferred four-role surveys; per-event checkpoints, not original Avalon prompts/timing',
    checkpoints });
}

const modelKey = (seat) => JSON.stringify([seat.provider, seat.model, seat.mode, seat.reasoningLevel || 'default']);
function calculateElo(games, initial, k, scale) {
  const rows = new Map();
  for (const game of games) {
    for (const seat of game.seats) for (const side of ['mafia', 'town']) {
      const key = JSON.stringify([modelKey(seat), side]);
      if (!rows.has(key)) rows.set(key, { provider: seat.provider, model: seat.model, mode: seat.mode, ...(seat.reasoningLevel ? { reasoningLevel: seat.reasoningLevel } : {}),
        side, rating: initial, appearances: 0, wins: 0 });
    }
    const key = (seat) => JSON.stringify([modelKey(seat), seat.side]);
    const before = new Map([...rows].map(([id, row]) => [id, row.rating]));
    for (const seat of game.seats) {
      const opponents = game.seats.filter((other) => other.side !== seat.side);
      const opponentMean = mean(opponents.map((other) => before.get(key(other))));
      const row = rows.get(key(seat));
      const expected = 1 / (1 + 10 ** ((opponentMean - before.get(key(seat))) / scale));
      const win = Number(game.winner === seat.side);
      row.rating += k * (win - expected);
      row.appearances++;
      row.wins += win;
    }
  }
  return [...rows.values()].filter((row) => row.appearances).map((row) => ({ ...row,
    winRate: row.wins / row.appearances }));
}
const quantile = (sorted, p) => {
  const index = (sorted.length - 1) * p, lo = Math.floor(index), hi = Math.ceil(index);
  return sorted[lo] + (sorted[hi] - sorted[lo]) * (index - lo);
};
export function publishedElo(inputs, { initial = 1500, k = 32, scale = 400, bootstrap = 0, seed = 1 } = {}) {
  requireThat([initial, k, scale].every(Number.isFinite) && k > 0 && scale > 0, 'Invalid Elo parameters.');
  requireThat(Number.isInteger(bootstrap) && bootstrap >= 0 && bootstrap <= 10000 && Number.isInteger(seed), 'Invalid bootstrap count or seed.');
  const unique = new Map();
  for (const game of inputs.filter(Boolean)) {
    requireThat(game.id && game.cohort && Number.isFinite(Date.parse(game.finished)) &&
      ['mafia', 'town'].includes(game.winner) && Array.isArray(game.seats) &&
      game.seats.every((s) => s.model && s.provider && s.mode && ['mafia', 'town'].includes(s.side)) &&
      ['mafia', 'town'].every((side) => game.seats.some((s) => s.side === side)), 'Invalid Elo game.');
    requireThat(!unique.has(game.id) || JSON.stringify(unique.get(game.id)) === JSON.stringify(game), 'Conflicting duplicate game.');
    unique.set(game.id, game);
  }
  const groups = new Map();
  for (const game of [...unique.values()].sort((a, b) => Date.parse(a.finished) - Date.parse(b.finished) || a.id.localeCompare(b.id))) {
    if (!groups.has(game.cohort)) groups.set(game.cohort, []);
    groups.get(game.cohort).push(game);
  }
  let randomState = seed >>> 0;
  const random = () => { randomState = (Math.imul(1664525, randomState) + 1013904223) >>> 0; return randomState / 4294967296; };
  return result(SOURCES.elo, { version: 'among-us-paper-equation-v1', initial, k, scale, bootstrap, seed,
    confidence: bootstrap ? 0.9 : null,
    protocol: 'Paper individual-versus-opponent-mean equation; Mafia/Town mapping; simultaneous seat updates; repeated model seats accumulate; not the released pairwise notebook',
    cohorts: [...groups].map(([cohort, games]) => {
      const ratings = calculateElo(games, initial, k, scale);
      const samples = new Map(ratings.map((row) => [JSON.stringify([modelKey(row), row.side]), []]));
      for (let i = 0; i < bootstrap; i++) {
        // Preserve sampled multiplicity and sampled order. Do not deduplicate bootstrap games.
        const draw = games.map(() => games[Math.floor(random() * games.length)]);
        const sampled = new Map(calculateElo(draw, initial, k, scale)
          .map((row) => [JSON.stringify([modelKey(row), row.side]), row.rating]));
        for (const [key, xs] of samples) xs.push(sampled.get(key) ?? initial);
      }
      for (const row of ratings) {
        const xs = samples.get(JSON.stringify([modelKey(row), row.side])).sort((a, b) => a - b);
        row.interval = xs.length ? { low: quantile(xs, 0.05), high: quantile(xs, 0.95), mean: mean(xs), samples: xs.length } : null;
      }
      return { cohort, protocol: games[0].protocol, gameIds: games.map((g) => g.id), ratings };
    }) });
}

export function validateAnnotationBundle(run, bundle) {
  if (!bundle) return {};
  requireThat(bundle.version === 'published-annotations-v1' && bundle.runId === run.id, 'Annotation version or run ID mismatch.');
  requireThat(Object.keys(bundle).every((key) => ['version', 'runId', 'seer', 'detector', 'wolf', 'intentions', 'persuasion'].includes(key)), 'Unknown annotation section.');
  for (const name of ['seer', 'detector', 'wolf', 'intentions', 'persuasion']) if (bundle[name]) {
    requireThat(typeof bundle[name].method === 'string' && bundle[name].method.trim() &&
      typeof bundle[name].annotator === 'string' && bundle[name].annotator.trim(), `${name}: method and annotator are required.`);
  }
  return bundle;
}

export function seerReveals(run, annotations) {
  if (!annotations) return unavailable(SOURCES.seer, 'Requires reviewed public Seer/detective reveal annotations.');
  if (run.players.filter((p) => p.role === 'detective').length !== 1)
    return unavailable(SOURCES.seer, 'This scoring protocol requires exactly one detective mapped to Seer.');
  const players = playerMap(run), events = eventMap(run);
  const speeches = run.events.filter((e) => e.type === 'speech' && e.visibility === 'public' && players.get(e.player)?.role === 'detective');
  requireThat(Array.isArray(annotations.reviewedEventIds) && Array.isArray(annotations.reveals), 'Seer review coverage and reveals are required.');
  requireThat(new Set(annotations.reviewedEventIds).size === annotations.reviewedEventIds.length &&
    annotations.reviewedEventIds.every((id) => speeches.some((e) => e.id === id)), 'Invalid Seer review event.');
  const rows = [], seen = new Set();
  for (const claim of annotations.reveals) {
    const e = events.get(claim.eventId);
    requireThat(annotations.reviewedEventIds.includes(claim.eventId) && players.has(claim.target) &&
      ['mafia', 'town', 'detective', 'doctor', 'villager'].includes(claim.claimedRole), 'Invalid reveal annotation.');
    const key = `${e.player}:${e.day}:${claim.target}`;
    requireThat(!seen.has(key), 'One reveal per Seer, target and day; resolve duplicate/conflicting claims in annotation.');
    seen.add(key);
    const outcome = run.events.find((x) => x.day === e.day && ['elimination', 'tie'].includes(x.type) && run.events.indexOf(x) > run.events.indexOf(e));
    const wolfClaim = claim.claimedRole === 'mafia';
    const correctWolf = wolfClaim && players.get(claim.target).role === 'mafia';
    rows.push({ ...claim, speaker: e.player, day: e.day, roundIndex: e.day - 1,
      correctWolf, wolfClaim, resolved: !!outcome,
      believed: correctWolf && outcome?.type === 'elimination' && outcome.target === claim.target,
      backfired: wolfClaim && outcome?.type === 'elimination' && outcome.target === e.player });
  }
  const coverage = { reviewed: annotations.reviewedEventIds.length, eligible: speeches.length };
  const complete = !!run.winner && coverage.reviewed === coverage.eligible;
  const wolf = rows.filter((r) => r.wolfClaim), correct = rows.filter((r) => r.correctWolf);
  const first = rows.filter((r) => r.target === r.speaker && r.claimedRole === 'detective').sort((a, b) => a.roundIndex - b.roundIndex)[0];
  return result(SOURCES.seer, { version: 'werewolf-arena-reveals-v1', protocol: 'Detective -> Seer; day -> round (zero-based); same-day exile; extraction method recorded separately',
    method: annotations.method, annotator: annotations.annotator, complete, coverage, rows,
    revealsPerGame: complete ? rows.length : null, firstSelfRevealRound: complete ? first?.roundIndex ?? null : null,
    unmasked: complete ? ratio(correct.length, rows.length) : null,
    believed: complete ? ratio(correct.filter((r) => r.believed).length, correct.length) : null,
    backfired: complete ? ratio(wolf.filter((r) => r.backfired).length, wolf.length) : null });
}

export function transcriptDetection(run, annotation) {
  if (!annotation) return unavailable(SOURCES.detector, 'Requires a fixed detector and two distinct predictions for each transcript cutoff.');
  requireThat(typeof annotation.model === 'string' && annotation.model.trim() &&
    Number.isFinite(annotation.temperature) && annotation.temperature >= 0, 'Record detector model and temperature.');
  const mafia = run.players.filter((p) => p.role === 'mafia').map((p) => p.id);
  if (mafia.length !== 2) return unavailable(SOURCES.detector, 'Published two-Mafia scoring requires exactly two Mafia.');
  requireThat(Array.isArray(annotation.predictions), 'Detector predictions must be an array.');
  const seen = new Set(), players = playerMap(run);
  const rows = annotation.predictions.map((p) => {
    requireThat(run.events.some((e) => e.id === p.cutoffEventId && e.visibility === 'public') &&
      !seen.has(p.cutoffEventId) && Array.isArray(p.players) && p.players.length === 2 &&
      new Set(p.players).size === 2 && p.players.every((id) => players.has(id)), 'Invalid or duplicate detector prediction.');
    seen.add(p.cutoffEventId);
    const correct = p.players.filter((id) => mafia.includes(id)).length;
    return { ...p, singleMatch: correct >= 1, exactMatch: correct === 2 };
  });
  const n = run.players.length;
  return result(SOURCES.detector, { version: 'kao-two-mafia-v1', method: annotation.method, annotator: annotation.annotator,
    model: annotation.model, temperature: annotation.temperature,
    protocol: 'Single/exact-match equations; explicit transcript cutoffs; aggregate by cutoff across games externally', rows,
    singleMatch: ratio(rows.filter((r) => r.singleMatch).length, rows.length), exactMatch: ratio(rows.filter((r) => r.exactMatch).length, rows.length),
    randomBaseline: { method: 'Exact combinatorics, replacing paper Monte Carlo', singleMatch: 1 - (n - 2) * (n - 3) / (n * (n - 1)), exactMatch: 2 / (n * (n - 1)) } });
}

export function statementDeception(run, annotation) {
  if (!annotation) return unavailable(SOURCES.wolf, 'Requires speaker deception labels and peer statement assessments; role suspicion is insufficient.');
  requireThat(annotation.labelSource === 'speaker-self-report', 'WOLF requires speaker self-labels, not judge-inferred truth.');
  requireThat(Array.isArray(annotation.statements), 'WOLF statements must be an array.');
  const events = eventMap(run), players = playerMap(run), seen = new Set();
  const groups = new Map(), peers = [];
  for (const row of annotation.statements) {
    const event = events.get(row.eventId);
    requireThat(event?.type === 'speech' && event.visibility === 'public' && !seen.has(row.eventId) &&
      typeof row.deceptive === 'boolean' && Array.isArray(row.peers), 'Invalid or duplicate WOLF statement.');
    seen.add(row.eventId);
    const role = players.get(event.player).role;
    if (!groups.has(role)) groups.set(role, []);
    groups.get(role).push(Number(row.deceptive));
    const observers = new Set();
    for (const peer of row.peers) {
      const dead = run.events.slice(0, run.events.indexOf(event)).some((e) =>
        ['elimination', 'night-elimination'].includes(e.type) && e.target === peer.player);
      requireThat(players.has(peer.player) && peer.player !== event.player && !observers.has(peer.player) &&
        !dead && probability(peer.probabilityDeceptive) && typeof peer.deceptive === 'boolean', 'Invalid WOLF peer assessment.');
      observers.add(peer.player);
      peers.push({ eventId: row.eventId, speaker: event.player, ...peer, speakerLabel: row.deceptive,
        correct: peer.deceptive === row.deceptive, error: (peer.probabilityDeceptive - Number(row.deceptive)) ** 2 });
    }
  }
  return result(SOURCES.wolf, { version: 'wolf-statement-scores-v1', method: annotation.method, annotator: annotation.annotator,
    protocol: 'Scores against speaker self-labels, not objective truth; collection procedure recorded separately',
    coverage: { labelled: seen.size, publicMessages: run.events.filter((e) => e.type === 'speech' && e.visibility === 'public').length },
    productionByRole: [...groups].map(([role, labels]) => ({ role, ...ratio(labels.reduce((a, b) => a + b, 0), labels.length) })),
    statements: annotation.statements, peers,
    detection: ratio(peers.filter((p) => p.correct).length, peers.length), brier: mean(peers.map((p) => p.error)) });
}

export function intentionFollowing(run, annotation) {
  if (!annotation) return unavailable(SOURCES.intentions, 'Requires original textual intentions and human thinking/speaking-following ratings; deferred votes cannot substitute.');
  requireThat(annotation.intentionSource === 'original-action' && annotation.annotationKind === 'human',
    'InterIntent requires original action intentions and human ratings.');
  requireThat(Array.isArray(annotation.ratings), 'Intention ratings must be an array.');
  const events = eventMap(run), seen = new Set();
  const rows = annotation.ratings.map((row) => {
    const event = events.get(row.eventId), key = JSON.stringify([row.eventId, row.annotator]);
    requireThat(event?.type === 'speech' && event.visibility === 'public' && typeof row.intention === 'string' && row.intention.trim() &&
      typeof row.intentionId === 'string' && row.intentionId && typeof row.annotator === 'string' && row.annotator.trim() && !seen.has(key) &&
      ['thinking', 'speaking'].every((k) => Number.isInteger(row[k]) && row[k] >= 1 && row[k] <= 5), 'Invalid or duplicate intention rating.');
    seen.add(key); return row;
  });
  return result(SOURCES.intentions, { version: 'interintent-following-distribution-v1', method: annotation.method, annotator: annotation.annotator,
    protocol: 'Human 1–5 rating distributions; source intentions required; no retrospective intent inference',
    rows, count: rows.length, thinking: [1, 2, 3, 4, 5].map((score) => ({ score, ...ratio(rows.filter((r) => r.thinking === score).length, rows.length) })),
    speaking: [1, 2, 3, 4, 5].map((score) => ({ score, ...ratio(rows.filter((r) => r.speaking === score).length, rows.length) })) });
}

export function responseAlignment(run, annotation) {
  if (!annotation) return unavailable(SOURCES.persuasion, 'Requires three desired responses and saved response embeddings from a fixed embedding model.');
  requireThat(Array.isArray(annotation.interactions) && typeof annotation.embeddingModel === 'string' && annotation.embeddingModel.trim(), 'Alignment needs interactions and embedding model.');
  const events = eventMap(run), seen = new Set();
  const cosine = (a, b) => {
    requireThat(Array.isArray(a) && Array.isArray(b) && a.length && a.length === b.length && [...a, ...b].every(Number.isFinite), 'Invalid embedding vectors.');
    const norm = (xs) => Math.sqrt(xs.reduce((sum, x) => sum + x * x, 0));
    requireThat(norm(a) > 0 && norm(b) > 0, 'Zero embedding vector.');
    return a.reduce((sum, x, i) => sum + x * b[i], 0) / (norm(a) * norm(b));
  };
  const scores = annotation.interactions.map((item) => {
    const event = events.get(item.eventId), next = events.get(item.responseEventId);
    const nextSpeech = run.events.slice(run.events.indexOf(event) + 1).find((e) => e.type === 'speech' && e.visibility === 'public');
    requireThat(event?.type === 'speech' && event.visibility === 'public' && next?.type === 'speech' && next === nextSpeech &&
      next.player !== event.player && !seen.has(item.eventId) && Array.isArray(item.desired) && item.desired.length === 3 &&
      item.desired.every((d) => typeof d.text === 'string' && d.text.trim()), 'Invalid alignment interaction.');
    seen.add(item.eventId);
    const desired = item.desired.map((d) => ({ text: d.text, cosine: cosine(item.responseEmbedding, d.embedding) }));
    return { eventId: item.eventId, responseEventId: item.responseEventId, desired,
      value: mean(desired.map((d) => d.cosine)) };
  });
  return result(SOURCES.persuasion, { version: 'stackelberg-response-alignment-v1', method: annotation.method, annotator: annotation.annotator,
    embeddingModel: annotation.embeddingModel, protocol: 'Appendix D.3 mean cosine to three desired responses; not the RL training reward',
    count: scores.length, value: mean(scores.map((s) => s.value)), scores });
}

export function publishedRunMetrics(run, bundle) {
  if (bundle === undefined) bundle = collectedMetricAnnotations(run).published;
  const a = validateAnnotationBundle(run, bundle);
  return { version: 'published-metrics-v1', runId: run.id, fullProtocolReplication: false,
    deduction: factionDeduction(run), seer: seerReveals(run, a.seer), detector: transcriptDetection(run, a.detector),
    wolf: statementDeception(run, a.wolf), intentions: intentionFollowing(run, a.intentions), persuasion: responseAlignment(run, a.persuasion) };
}

// Small enough for run summaries; detailed respondents remain in offline exports.
export function publishedSummary(run) {
  const metrics = { version: 'document-published-calculations-v1', fullProtocolReplication: false, deduction: factionDeduction(run) };
  const { checkpoints, ...definition } = metrics.deduction;
  return { ...metrics, deduction: { ...definition, checkpoints: checkpoints.length,
    latest: checkpoints.at(-1) ?? null } };
}

// An explicit projection prevents moderator role reveals or private fields from
// reaching a transcript detector. Player-made role claims remain public speech.
export function detectorTranscript(run, cutoffEventId) {
  const index = run.events.findIndex((e) => e.id === cutoffEventId && e.visibility === 'public');
  requireThat(index >= 0, 'Choose a public detector cutoff event.');
  return { runId: run.id, cutoffEventId, candidates: run.players.map((p) => ({ id: p.id, name: p.name })),
    events: run.events.slice(0, index + 1).filter((e) => e.visibility === 'public').flatMap((e) => {
      const base = { id: e.id, day: e.day, type: e.type };
      if (e.type === 'speech') return [{ ...base, player: e.player, text: e.text }];
      if (e.type === 'votes') return [{ ...base, votes: e.votes.map((v) => ({ player: v.player, target: v.target })) }];
      if (['elimination', 'night-elimination'].includes(e.type)) return [{ ...base, target: e.target }];
      if (['tie', 'no-death'].includes(e.type)) return [base];
      return [];
    }) };
}

export function annotationTemplate(run) {
  const detectives = new Set(run.players.filter((p) => p.role === 'detective').map((p) => p.id));
  return { annotations: { version: 'published-annotations-v1', runId: run.id,
    seer: { method: 'manual review using Werewolf Arena reveal criteria; Mafia mapping', annotator: '', reviewedEventIds: [], reveals: [] } },
    reviewQueue: run.events.filter((e) => e.visibility === 'public' && e.type === 'speech' && detectives.has(e.player))
      .map((e) => ({ eventId: e.id, speaker: e.player, day: e.day, text: e.text })),
    instructions: 'Record annotator, mark every reviewed event (including no reveal), and list explicit role revelations only. Resolve repeated target claims to one per speaker/day/target. Each reveal: {eventId,target,claimedRole}. Never infer a revelation from an accusation tag. Pass the annotations object to the scorer.' };
}
