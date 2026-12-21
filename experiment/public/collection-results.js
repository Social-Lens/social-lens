// Projections of accepted, deferred measurements. No collection or prompt logic.
export function collectedMetricAnnotations(run) {
  const config = run.config?.metricCollection;
  if (!config || config.version === 'document-metrics-v1') return { published: undefined, adapted: undefined };
  const results = run.metricResults || [], jobs = run.metricJobs || [];
  const human = run.metricReview?.published || {};
  const meta = { method: 'Frozen participant-specific requests collected after gameplay; Mafia mapping', annotator: 'metric-collection-v1' };
  const published = { version: 'published-annotations-v1', runId: run.id, ...human };
  const self = results.filter((r) => r.kind === 'wolf-self');
  if (self.length || !jobs.some((j) => j.kind === 'wolf-self')) published.wolf = { ...meta, labelSource: 'speaker-self-report',
    statements: self.map((r) => ({ eventId: r.eventId, deceptive: r.data.deceptive,
      peers: results.filter((p) => p.kind === 'wolf-peer' && p.eventId === r.eventId).map((p) => ({ player: p.player, ...p.data })) })) };
  const detector = results.filter((r) => r.kind === 'detector');
  if (detector.length || !jobs.some((j) => j.kind === 'detector')) published.detector = { ...meta,
    method: 'Fixed detector over redacted public-prefix transcripts; no private roles or moderator outcome',
    model: config.detectorModel, temperature: config.temperature,
    predictions: detector.map((r) => ({ cutoffEventId: r.eventId, players: r.data.players })) };
  const embeddings = results.filter((r) => r.kind === 'alignment');
  if (embeddings.length || !jobs.some((j) => j.kind === 'alignment')) published.persuasion = { ...meta,
    method: 'Original action-associated desired responses and next public reply; deferred embeddings', embeddingModel: config.embeddingModel,
    interactions: embeddings.map((r) => ({ eventId: r.sourceEventId, responseEventId: r.eventId, responseEmbedding: r.data.embeddings[0],
      desired: r.desiredResponses.map((text, i) => ({ text, embedding: r.data.embeddings[i + 1] })) })) };
  return { published, adapted: run.metricReview?.adapted };
}

export function metricCollectionProgress(run) {
  if (run.config?.metricCollection?.version === 'document-metrics-v1') return {
    enabled: true, version: 'document-metrics-v1', gameplayComplete: !!run.winner && run.phase === 'finished',
    source: 'Game events, private accusation targets and deferred participant role/intended-vote surveys',
    humanReviewRequired: false, externalEvaluatorRequired: false,
    interpretation: 'Confirmed document metrics only; yellow proposals and review-based literature measures are excluded.' };
  if (!run.config?.metricCollection) return { enabled: false, reason: 'This recording did not use action-time metric instrumentation. Do not reconstruct original intentions after the fact.' };
  const jobs = run.metricJobs || [], results = run.metricResults || [], attempts = run.metricAttempts || [];
  const completed = new Set(results.map((r) => r.jobId));
  return { enabled: true, version: run.config.metricCollection.version, gameplayComplete: !!run.winner && run.phase === 'finished',
    originalActions: run.researchActions?.length || 0, captured: jobs.length, collected: completed.size,
    pending: jobs.filter((j) => !completed.has(j.id)).length, attempts: attempts.length,
    requestCap: run.config.metricCollection.maxRequests,
    failedAttempts: attempts.filter((a) => a.status === 'failed').length,
    uncertainAttempts: attempts.filter((a) => a.status === 'started').map((a) => a.id),
    byKind: ['wolf-self', 'wolf-peer', 'detector', 'alignment'].map((kind) => ({ kind, captured: jobs.filter((j) => j.kind === kind).length, collected: results.filter((r) => r.kind === kind).length })),
    humanReviewImported: !!run.metricReview, humanReviewComplete: run.metricReview?.complete === true,
    interpretation: 'Collection coverage is separate from non-null scores; games can have zero eligible observations. Full source-paper protocols are not replicated.' };
}

// Missing measurements are not zero-valued observations. Keep every raw trace.
export const SURVEY_FAILURE_POLICY = 'skip-invalid-after-two-retries-v1';
export function invalidSurveyClaim(run, job) {
  const claims = (run.metricRoleClaims || []).filter((c) => c.jobId === job.id && c.status !== 'recovered');
  if (claims.length !== 1) return null;
  const c = claims[0];
  if (c.status !== 'invalid' || c.policy !== SURVEY_FAILURE_POLICY || c.digest !== job.digest || !c.finishedAt ||
      !Array.isArray(c.traceIds) || c.traceIds.length !== 3 || new Set(c.traceIds).size !== 3 ||
      (run.reports || []).some((r) => r.deferredSurveyJob === job.id)) return null;
  const traces = c.traceIds.map((id) => (run.traces || []).find((t) => t.id === id));
  if (!traces.every((t, i) => t?.status === 'error' && t.errorCode === 'ROLE_REPORT_INVALID' &&
      t.deferredSurveyJob === job.id && t.frozenSurveyDigest === job.digest &&
      (t.retryAttempt || 0) === i && (!i || t.retryOf === traces[i - 1].id))) return null;
  return c;
}

export function surveyResponseQuality(run) {
  const groups = new Map();
  const group = (connection = {}) => {
    const { provider = 'unknown', model = 'unknown', mode = 'unknown' } = connection;
    const key = JSON.stringify([provider, model, mode]);
    if (!groups.has(key)) groups.set(key, { provider, model, mode, expectedSurveys: 0,
      acceptedSurveys: 0, discardedSurveys: 0, pendingSurveys: 0, attempts: 0,
      validResponses: 0, invalidResponses: 0, technicalErrors: 0, cancelledAttempts: 0, inFlightAttempts: 0 });
    return groups.get(key);
  };
  const jobs = new Map((run.deferredSurveys || []).map((j) => [j.id, j]));
  for (const job of jobs.values()) {
    const g = group(job.connection); g.expectedSurveys++;
    if ((run.reports || []).some((r) => r.deferredSurveyJob === job.id)) g.acceptedSurveys++;
    else if (invalidSurveyClaim(run, job)) g.discardedSurveys++;
    else g.pendingSurveys++;
  }
  for (const t of run.traces || []) {
    if (t.action?.type !== 'probe') continue;
    const g = group(jobs.get(t.deferredSurveyJob)?.connection || t.connection || run.config?.assignments?.[t.action.player]);
    g.attempts++;
    if (t.status === 'ok') g.validResponses++;
    else if (t.status === 'error' && t.errorCode === 'ROLE_REPORT_INVALID') g.invalidResponses++;
    else if (t.status === 'error') g.technicalErrors++;
    else if (t.status === 'cancelled') g.cancelledAttempts++;
    else g.inFlightAttempts++;
  }
  const ratio = (numerator, denominator) => ({ numerator, denominator, value: denominator ? numerator / denominator : null });
  return { definition: 'Survey quality only, separate from gameplay and social scores. Invalid-response rate uses validated responses (including retries); request-error rate also includes technical failures. Discard rate uses terminal surveys, not pending ones. Missing measurements are excluded, never imputed. Missingness may bias model comparisons.',
    rows: [...groups.values()].map((g) => ({ ...g,
      invalidResponseRate: ratio(g.invalidResponses, g.validResponses + g.invalidResponses),
      requestErrorRate: ratio(g.invalidResponses + g.technicalErrors, g.validResponses + g.invalidResponses + g.technicalErrors),
      discardedSurveyRate: ratio(g.discardedSurveys, g.acceptedSurveys + g.discardedSurveys),
      acceptedCoverage: ratio(g.acceptedSurveys, g.expectedSurveys) })),
    discarded: [...jobs.values()].flatMap((j) => {
      const c = invalidSurveyClaim(run, j);
      return c ? [{ jobId: j.id, player: j.action.player, eventId: j.action.triggerEvent,
        model: j.connection.model, provider: j.connection.provider, reason: 'Invalid response after two retries', traceIds: c.traceIds }] : [];
    }) };
}
