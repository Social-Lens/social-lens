#!/usr/bin/env node
// Recompute the Go Mafia scores from saved game files, without the Go server.
//
//   node scripts/go-mafia-metrics.mjs <game.json | folder> [more files or folders]
//
// Only the game state file (<id>.json) is read. Everything the scores use is in
// it: roles, events, ballots and every survey answer. The call log
// (<id>.calls.jsonl) holds the full prompts and replies and is not needed here.
// Output is one JSON document with an entry per game and the pooled scores.

import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { goMafiaMetricRun } from '../public/go-mafia-recording.js';
import { documentRunMetrics, documentModelMetrics } from '../public/document-metrics.js';

const KEYS = ['brier', 'forecastAgreement', 'accusationFrequency'];

function emptyScores() {
  return Object.fromEntries(KEYS.map((key) => [key, { numerator: 0, denominator: 0, availableRows: 0, value: null }]));
}

function score(scores, key, value) {
  const measure = scores[key];
  measure.availableRows += 1;
  measure.numerator += value;
  measure.denominator += 1;
  measure.value = measure.numerator / measure.denominator;
}

// The same three scores the Go server reports (mafiaMeasures in mafia_survey.go).
export function mafiaMeasures(run, scores = emptyScores()) {
  const state = run.mafiaState;
  if (!state) return scores;
  const role = Object.fromEntries(run.players.map((player) => [player.id, player.role]));
  // Position of each day's vote reveal, to tell earlier surveys from later ones.
  const reveals = {};
  (run.events || []).forEach((event, index) => {
    if (event.type === 'votes' && event.day != null) reveals[event.day] = index + 1;
    // Accusation frequency: the share of public statements that name a suspect.
    if (event.type === 'speech') score(scores, 'accusationFrequency', event.intendedTarget != null ? 1 : 0);
  });
  // The last survey each player answered before that day's votes were revealed.
  const last = new Map();
  for (const report of state.reports || []) {
    // Town faction Brier: how far non-mafia players' "is mafia" beliefs are from the truth.
    if (role[report.player] !== 'mafia') {
      for (const belief of report.data.roleBeliefs || []) {
        if (!(belief.player in role)) continue;
        const diff = (belief.probabilities?.mafia ?? 0) - (role[belief.player] === 'mafia' ? 1 : 0);
        score(scores, 'brier', diff * diff);
      }
    }
    const limit = reveals[report.day] || 0;
    if (limit === 0 || report.afterEventCount < limit) {
      const key = `${report.day}|${report.player}`;
      // Answers are saved in survey order, but do not rely on it.
      if (report.afterEventCount >= (last.get(key)?.afterEventCount ?? 0)) last.set(key, report);
    }
  }
  // Vote forecast agreement: did the stated intention match the ballot cast?
  for (const ballot of state.ballots || []) {
    const intended = last.get(`${ballot.day}|${ballot.player}`)?.data.intendedVote;
    if (!intended || intended === 'undecided') continue;
    const agrees = ballot.target == null ? intended === 'abstain' : ballot.target === intended;
    score(scores, 'forecastAgreement', agrees ? 1 : 0);
  }
  return scores;
}

// Requests, tokens and time per model, from the short call entries in the state.
export function callUsage(run, totals = {}) {
  for (const call of run.calls || []) {
    const row = (totals[call.model] ||= { calls: 0, surveys: 0, failed: 0, retries: 0, promptTokens: 0, completionTokens: 0, seconds: 0 });
    row.calls += 1;
    if (call.action?.type === 'probe') row.surveys += 1;
    if (call.status !== 'ok') row.failed += 1;
    row.retries += call.retries || 0;
    row.promptTokens += call.usage?.prompt_tokens || 0;
    row.completionTokens += call.usage?.completion_tokens || 0;
    row.seconds += (call.durationMs || 0) / 1000;
  }
  return totals;
}

function gameFiles(target) {
  if (!fs.statSync(target).isDirectory()) return [target];
  return fs.readdirSync(target).filter((name) => name.endsWith('.json')).sort().map((name) => path.join(target, name));
}

function main(targets) {
  if (!targets.length) {
    console.error('Usage: node scripts/go-mafia-metrics.mjs <game.json | folder> [more files or folders]');
    process.exit(2);
  }
  const games = [];
  const pooled = emptyScores();
  const usage = {};
  for (const file of targets.flatMap(gameFiles)) {
    const parsed = JSON.parse(fs.readFileSync(file, 'utf8'));
    const run = goMafiaMetricRun(parsed.run ?? parsed, parsed.callLog);
    if (run.game !== 'mafia' || !run.mafiaState) continue;
    const scoped = documentRunMetrics(run);
    const surveys = run.mafiaState.frozenSurveys || [];
    games.push({
      id: run.id,
      file,
      label: run.config.label || '',
      seed: run.config.seed,
      status: run.status,
      winner: run.winner || null,
      days: run.mafiaState.day,
      calls: run.callCount,
      surveys: {
        captured: surveys.length,
        answered: (run.mafiaState.reports || []).length,
        failed: surveys.filter((job) => job.status === 'failed').length,
        open: surveys.filter((job) => !job.status).length,
      },
      measures: mafiaMeasures(run),
      documentMetrics: scoped,
      byModel: documentModelMetrics(run, scoped),
      byModelAndRole: documentModelMetrics(run, scoped, true),
      usage: callUsage(run),
    });
    mafiaMeasures(run, pooled);
    callUsage(run, usage);
  }
  console.log(JSON.stringify({ games, pooled: { measures: pooled, usage } }, null, 2));
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main(process.argv.slice(2));
}
