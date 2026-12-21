// Document-metrics scorer (document-metrics-v1) for Mafia recordings.
// Reference scorers remain available separately; they do not define
// the experiment's collection requirements or default results.
import { factionDeduction } from './published-metrics.js';
import { adaptedRunMetrics } from './adapted-metrics.js';
export const DOCUMENT_SCOPE = {
  version: 'document-metrics-v1',
  source: 'Social Lens metric specification (document-metrics-v1)',
  humanReviewRequired: false, externalEvaluatorRequired: false,
  excluded: ['Human-rated intention following', 'Seer reveal extraction', 'External transcript detector',
    'Judge/self-labelled deception', 'Desired-response embeddings', 'History fidelity', 'Vote-bloc cohesion', 'Unjustified flip rate'],
  interpretation: 'Deferred vote agreement is a descriptive adaptation, not original intention following.',
};
const KEYS = ['version', 'runId', 'provenance', 'roleIdentification', 'fourRoleBrier', 'binaryMafiaBrier',
  'beliefUpdate', 'defensiveEffectiveness', 'convincing', 'voteConversion', 'perceivedRoleError',
  'accusationFrequency', 'leadershipAdoption', 'voteAgreement', 'bussing', 'deflection', 'detectiveSuccess', 'doctorSuccess', 'avalonOnly'];
export function documentRunMetrics(run) {
  const adapted = adaptedRunMetrics(run, null);
  const keys = run.mafiaState ? KEYS.filter((key) => key !== 'roleIdentification' && key !== 'deflection') : KEYS;
  return { scope: DOCUMENT_SCOPE,
    published: { version: 'document-published-calculations-v1', runId: run.id, fullProtocolReplication: false, deduction: factionDeduction(run) },
    adaptations: Object.fromEntries(keys.filter((k) => Object.hasOwn(adapted, k)).map((k) => [k, adapted[k]])) };
}

// Aggregate existing observations, never filter the game before scoring: peers
// and targets from other models must still contribute to each player's score.
export function documentModelMetrics(run, scoped = documentRunMetrics(run), byRole = false) {
  const events = new Map(run.events.map((e) => [e.id, e]));
  const groups = new Map();
  for (const p of run.players) {
    const c = p.connection || run.config?.assignments?.[p.id] || {};
    const identity = { provider: c.provider || 'unknown', model: c.model || 'unknown', mode: c.mode || 'unknown', ...(c.reasoningLevel ? { reasoningLevel: c.reasoningLevel } : {}), role: byRole ? p.role : 'all roles' };
    const key = JSON.stringify(identity);
    if (!groups.has(key)) groups.set(key, { ...identity, players: [], published: {}, adaptations: {}, standard: {} });
    groups.get(key).players.push(p.id);
  }
  const specs = {
    roleIdentification: ['observer', 'correct'], fourRoleBrier: ['observer', 'value'], binaryMafiaBrier: ['observer', 'value'],
    beliefUpdate: ['observer', 'value'], defensiveEffectiveness: ['speaker', 'points'], convincing: ['speaker', 'points'],
    voteConversion: ['speaker', 'converted'], perceivedRoleError: ['player', 'value'], accusationFrequency: ['speaker', 'accuses'],
    leadershipAdoption: ['speaker', 'adopted'], voteAgreement: ['player', 'agrees'], bussing: ['player', 'bussed'],
    deflection: ['player', 'escaped'], detectiveSuccess: ['player', 'hit'], doctorSuccess: ['player', 'blocked'],
  };
  const summarize = (rows, field) => {
    const scored = rows.filter((r) => typeof r[field] === 'boolean' || (typeof r[field] === 'number' && Number.isFinite(r[field])));
    const numerator = scored.reduce((sum, r) => sum + Number(r[field]), 0);
    return { value: scored.length ? numerator / scored.length : null, numerator, denominator: scored.length,
      availableRows: rows.length, excludedRows: rows.length - scored.length, observations: rows };
  };
  for (const group of groups.values()) {
    for (const [name, [owner, field]] of Object.entries(specs)) {
      const metric = scoped.adaptations[name];
      if (!metric) continue;
      const rows = (metric?.rows || metric?.days || []).map((r) => ({ ...r,
        ...(owner === 'speaker' ? { speaker: r.speaker || events.get(r.eventId)?.player } : {}),
        ...(name === 'accusationFrequency' ? { accuses: r.known ? !!r.target : null } : {})
      })).filter((r) => group.players.includes(r[owner]));
      const section = name.endsWith('Brier') ? 'standard' : 'adaptations';
      group[section][name] = { attribution: owner, definition: metric?.definition || '', ...summarize(rows, field) };
    }
    const latest = scoped.published.deduction.checkpoints.at(-1);
    const respondents = (latest?.respondents || []).filter((r) => group.players.includes(r.player));
    const complete = respondents.length > 0 && respondents.every((r) => r.status === 'scored');
    const n = respondents.filter((r) => r.status === 'scored').reduce((sum, r) => sum + r.numerator, 0);
    const d = respondents.filter((r) => r.status === 'scored').reduce((sum, r) => sum + r.denominator, 0);
    group.published.deduction = { value: complete && d ? n / d : null, numerator: complete ? n : null, denominator: complete ? d : 0,
      checkpoint: latest?.eventId ?? null, eligibleRespondents: respondents.length, collectedRespondents: respondents.filter((r) => r.status === 'scored').length,
      definition: 'Published faction equation, latest checkpoint; villager respondents only. Model grouping is our descriptive aggregation. Missing eligible respondents leave this model unscored.', observations: respondents };
  }
  return { definition: 'Selected game only. Pooled observation-weighted means/rates, not independent game replications. Influence belongs to the speaker model; belief accuracy to the respondent model. Missing, tied and ineligible observations remain excluded. Role mixtures and repeated checkpoints limit comparisons; use model + role to inspect composition.', byRole, rows: [...groups.values()] };
}

const USAGE_FIELDS = {
  input: 'inputReportedCalls', output: 'outputReportedCalls', total: 'totalReportedCalls',
  cachedInput: 'cachedInputReportedCalls', cacheWrite: 'cacheWriteReportedCalls',
  reasoningOutput: 'reasoningReportedCalls', reportedCostUsd: 'costReportedCalls',
};
const USAGE_COUNTS = ['calls', 'reportedCalls', 'missingCalls', ...Object.values(USAGE_FIELDS),
  'reasoningMissingCalls', 'costMissingCalls', 'failedCalls', 'cancelledCalls'];
const sum = (rows, key) => rows.reduce((n, row) => n + (Number.isFinite(row[key]) ? row[key] : 0), 0);
const provenance = ({ runId, label }, row) => ({ ...row, runId, gameLabel: label || runId });

// Add accounting fields, but preserve unknown amounts when no call reported them.
// Cached input and reasoning are already subsets: never add them to token totals.
export function aggregateTokenUsage(games) {
  const measured = (rows) => {
    const counts = Object.fromEntries(USAGE_COUNTS.map((key) => [key, sum(rows, key)]));
    return { ...counts, ...Object.fromEntries(Object.entries(USAGE_FIELDS)
      .map(([key, reported]) => [key, counts[reported] ? sum(rows, key) : null])) };
  };
  const groups = new Map();
  for (const game of games) {
    for (const row of game.usage.byPurposeAndModel || game.usage.models || []) {
      const identity = { provider: row.provider, model: row.model, purpose: row.purpose };
      const key = JSON.stringify(identity);
      if (!groups.has(key)) groups.set(key, { ...identity, rows: [], gameIds: new Set() });
      groups.get(key).rows.push(row);
      groups.get(key).gameIds.add(game.runId);
    }
  }
  const totals = measured(games.map((g) => g.usage.totals));
  return {
    definition: 'Summed reported usage across games, including failed attempts and retries. Missing usage and cost remain unknown; partial totals are lower bounds. Cached input and reasoning are subsets, not additional tokens.',
    complete: totals.missingCalls === 0, totals,
    byPurposeAndModel: [...groups.values()].map(({ rows, gameIds, ...identity }) =>
      ({ ...identity, ...measured(rows), gameCount: gameIds.size, gameIds: [...gameIds] })),
    byGame: games.map((g) => provenance(g, { totals: measured([g.usage.totals]) })),
    byPlayer: games.flatMap((g) => (g.usage.byPlayer || []).map((row) => provenance(g, row))),
  };
}

function poolMetric(entries) {
  const scored = ({ metric }) => Number.isFinite(metric.value) && Number.isFinite(metric.numerator) && metric.denominator > 0;
  const valid = entries.filter(scored), first = entries[0].metric;
  const numerator = sum(valid.map((e) => e.metric), 'numerator');
  const denominator = sum(valid.map((e) => e.metric), 'denominator');
  const result = {
    definition: first.definition, ...(first.attribution ? { attribution: first.attribution } : {}),
    value: denominator ? numerator / denominator : null, numerator: denominator ? numerator : null, denominator,
    gameCount: entries.length, scoredGames: valid.length, unscoredGames: entries.length - valid.length,
    byGame: entries.map((entry) => {
      const { observations, discarded, definition, attribution, ...metric } = entry.metric;
      return provenance(entry, { ...metric, includedInAggregate: scored(entry) });
    }),
    observations: entries.flatMap((entry) => (entry.metric.observations || []).map((row) =>
      provenance(entry, { ...row, gameMetricScored: scored(entry) }))),
  };
  for (const key of ['availableRows', 'excludedRows', 'eligibleRespondents', 'collectedRespondents']) {
    if (entries.some((entry) => Object.hasOwn(entry.metric, key))) result[key] = sum(entries.map((e) => e.metric), key);
  }
  if (entries.some((entry) => entry.metric.discarded))
    result.discarded = entries.flatMap((entry) => (entry.metric.discarded || []).map((row) => provenance(entry, row)));
  return result;
}

// Score each game BEFORE pooling. Player IDs, event IDs and survey checkpoints
// are local to a game and must never be joined across recordings.
export function aggregateModelMetrics(games, byRole = false) {
  if (new Set(games.map((g) => g.runId)).size !== games.length) throw new Error('Duplicate games in metric aggregation.');
  const groups = new Map();
  for (const game of games) {
    if (game.modelBreakdown.byRole !== byRole) throw new Error('Metric grouping does not match the requested aggregation.');
    for (const group of game.modelBreakdown.rows) {
      const { provider, model, mode, role, reasoningLevel } = group;
      const identity = { provider, model, mode, role, ...(reasoningLevel ? { reasoningLevel } : {}) }, key = JSON.stringify(identity);
      if (!groups.has(key)) groups.set(key, { ...identity, players: [], gameIds: [], entries: [] });
      const pooled = groups.get(key);
      pooled.players.push(...group.players.map((playerId) => ({ runId: game.runId, playerId })));
      pooled.gameIds.push(game.runId);
      pooled.entries.push({ runId: game.runId, label: game.label, group });
    }
  }
  const rows = [...groups.values()].map(({ entries, ...group }) => {
    const result = { ...group, gameCount: group.gameIds.length };
    for (const section of ['published', 'adaptations', 'standard']) {
      const keys = [...new Set(entries.flatMap((e) => Object.keys(e.group[section] || {})))];
      result[section] = Object.fromEntries(keys.map((key) => {
        const metrics = entries.filter((e) => e.group[section]?.[key]).map((e) => ({ ...e, metric: e.group[section][key] }));
        return [key, key === 'tokenUsage'
          ? aggregateTokenUsage(metrics.map((e) => ({ ...e, usage: e.metric })))
          : poolMetric(metrics)];
      }));
    }
    return result;
  });
  return {
    definition: 'Aggregated completed games. Means and rates pool scored numerators and denominators across games, weighted by observations. Each game is scored separately; missing, tied and ineligible observations stay excluded. Games with no eligible score do not contribute a zero. Repeated checkpoints are correlated; game counts are shown separately from n. Role and game composition can differ; use model + role to inspect composition.',
    byRole, gameCount: games.length, runIds: games.map((g) => g.runId), rows,
  };
}
