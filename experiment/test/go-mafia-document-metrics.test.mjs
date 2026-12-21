import test from 'node:test';
import assert from 'node:assert/strict';
import { documentRunMetrics } from '../public/document-metrics.js';
import { goMafiaMetricRun } from '../public/go-mafia-recording.js';

test('the document scorers read Go survey, accusation, vote, and night observations', () => {
  const roles = ['mafia', 'villager', 'detective', 'doctor'];
  const players = roles.map((role) => ({ id: role, role }));
  const event = (id, type, fields) => ({ id, type, day: 1, visibility: 'public', ...fields });
  const events = [
    event('e1', 'phase'),
    event('e2', 'speech', { player: 'villager', intendedTarget: 'mafia' }),
    event('e3', 'votes', { ballots: [{ player: 'villager', target: 'mafia' }] }),
    event('e4', 'inspection-result', { visibility: 'private', recipient: 'detective', target: 'mafia', mafia: true }),
    event('e5', 'no-death'),
  ];
  const jobs = ['e1', 'e2'].flatMap((triggerEvent) => players.map(({ id: player }) => ({ player, triggerEvent })));
  const distribution = (correct) => Object.fromEntries(roles.map((role) => [role, Number(role === correct)]));
  const reports = jobs.map((job, i) => ({ ...job, call: `c${i + 1}`, data: {
    roleBeliefs: players.map((target) => ({ player: target.id, probabilities: distribution(target.role) })),
    perceivedRole: distribution(job.player), intendedVote: 'mafia',
  } }));
  const scored = documentRunMetrics(goMafiaMetricRun({ game: 'mafia', players, events, mafiaState: {
    frozenSurveys: jobs, reports, ballots: [{ day: 1, player: 'villager', target: 'mafia' }],
    protections: [{ day: 1, player: 'doctor', target: 'villager' }],
    nightResolutions: [{ day: 1, target: 'villager', blocked: true }],
  } }));
  assert.equal(scored.published.deduction.checkpoints.at(-1).value, 1);
  assert.equal(scored.adaptations.roleIdentification, undefined);
  assert.equal(scored.adaptations.fourRoleBrier.value, 0);
  assert.equal(scored.adaptations.accusationFrequency.value, 1);
  assert.equal(scored.adaptations.voteAgreement.value, 1);
  assert.equal(scored.adaptations.detectiveSuccess.value, 1);
  assert.equal(scored.adaptations.doctorSuccess.value, 1);
});
