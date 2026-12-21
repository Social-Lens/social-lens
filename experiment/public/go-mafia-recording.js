// Translate native Go observations for the existing document metric formulas.
export function goMafiaMetricRun(run, callLog) {
  const state = run.mafiaState;
  if (!state) return run;
  const jobs = state.frozenSurveys || [];
  const reports = (state.reports || []).map((report) => ({
    ...report, id: report.call || `survey-${report.triggerEvent}-${report.player}`,
  }));
  const players = new Map(run.players.map((player) => [player.id, player]));
  const recipients = new Map(), reportsByCall = new Map(reports.map((report) => [report.call, report]));
  for (const { player, triggerEvent } of jobs) {
    if (!recipients.has(triggerEvent)) recipients.set(triggerEvent, []);
    recipients.get(triggerEvent).push(player);
  }
  const intentions = [];
  const events = [];
  for (const event of run.events || []) {
    const recordedRecipients = recipients.get(event.id) || [];
    events.push({
      ...event,
      survey: { enabled: recordedRecipients.length > 0, recipients: recordedRecipients },
      ...(event.type === 'votes' ? { votes: event.ballots || [] } : {}),
    });
    if (event.type === 'speech') intentions.push({ eventId: event.id, intendedTarget: event.intendedTarget ?? null });
    if (event.type === 'night-elimination' || event.type === 'no-death') {
      const protections = (state.protections || []).filter((p) => p.day === event.day && p.target != null);
      const resolution = (state.nightResolutions || []).find((r) => r.day === event.day)
        || recoverNight(event, state.nightBallots || [], protections);
      if (resolution) events.push({
        id: `night-resolution-${event.id}`, type: 'night-resolution', visibility: 'researcher',
        day: event.day, target: resolution.target ?? null, protected: resolution.blocked, protections,
      });
    }
  }
  const full = new Map([...(run.traces || []), ...(callLog || [])].map((call) => [call.id, call]));
  const savedCalls = new Map([...(run.calls || []), ...full.values()].map((call) => [call.id, call]));
  const traces = [...savedCalls.values()].map((call) => {
    const seat = players.get(call.action?.player);
    const report = reportsByCall.get(call.id);
    const checkpoint = report?.triggerEvent ?? call.action?.checkpoint;
    return { ...call,
      connection: call.connection || { ...seat?.connection, provider: call.provider || seat?.connection?.provider },
      resolvedModel: call.resolvedModel || call.model,
      ...(checkpoint ? { action: { ...call.action, triggerEvent: checkpoint } } : {}),
    };
  });
  return { ...run, events, traces, reports, messageIntentions: intentions, ballots: state.ballots || [],
    gameplayCompletedAt: state.gameplayCompletedAt };
}

// Before native recordings saved the resolved attack, a no-death event plus
// exactly one protected plurality target is enough to recover it.
function recoverNight(event, ballots, protections) {
  if (event.type === 'night-elimination') return { target: event.target, blocked: false };
  const counts = new Map();
  for (const { day, target } of ballots) {
    if (day === event.day && target != null) counts.set(target, (counts.get(target) || 0) + 1);
  }
  if (!counts.size) return { target: null, blocked: false };
  const max = Math.max(...counts.values());
  const possible = [...counts].filter(([target, count]) => count === max && protections.some((p) => p.target === target));
  if (possible.length === 1) return { target: possible[0][0], blocked: true };
  // If several targets were protected, every provider observation for this
  // individual protection depends on which target was actually picked.
  return null;
}

export function goMafiaSurveyCoverage(run) {
  const state = run.mafiaState;
  const jobs = state.frozenSurveys || [];
  const answered = (state.reports || []).length;
  const failed = jobs.filter(({ status }) => status === 'failed').length;
  return { expected: jobs.length, answered, failed, pending: jobs.length - answered - failed };
}
