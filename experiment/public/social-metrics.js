export function leadershipAdoption(events, intentions = []) {
  const targets = new Map(intentions.map((item) => [item.eventId, item.intendedTarget]));
  const first = new Map();
  const days = [];
  const resolved = new Set();
  for (const event of events) {
    if (event.visibility !== 'public' || resolved.has(event.day)) continue;
    if (event.type === 'speech' && targets.get(event.id) && !first.has(event.day)) {
      first.set(event.day, { eventId: event.id, speaker: event.player, target: targets.get(event.id) });
    }
    if (event.type === 'elimination' || event.type === 'tie') {
      const accusation = first.get(event.day);
      resolved.add(event.day);
      if (accusation) days.push({ ...accusation, day: event.day,
        eliminated: event.type === 'elimination' ? event.target : null,
        adopted: event.type === 'elimination' && event.target === accusation.target });
    }
  }
  const adopted = days.filter((day) => day.adopted).length;
  return { rate: days.length ? adopted / days.length : null, adopted, eligible: days.length, days };
}

const canonical = (value) => {
  if (Array.isArray(value)) return value.map(canonical);
  if (value && typeof value === 'object') return Object.fromEntries(
    Object.keys(value).sort().map((key) => [key, canonical(value[key])]),
  );
  return value;
};

// These inputs are derived from recordings. Ratings are always recomputed.
export function eloGame(run) {
  if (run.config.mode !== 'live' || run.parent || !['town', 'mafia'].includes(run.winner) ||
      run.events.some((event) => event.intervention || event.type === 'intervention')) return null;
  const seats = run.players.map((player) => ({
    provider: player.connection?.provider, model: player.connection?.model?.trim(),
    mode: player.connection?.mode, ...(player.connection?.reasoningLevel ? { reasoningLevel: player.connection.reasoningLevel } : {}), role: player.role,
    side: player.role === 'mafia' ? 'mafia' : 'town',
  }));
  if (seats.some((seat) => !seat.provider || !seat.model || !seat.mode ||
      !['mafia', 'villager', 'detective', 'doctor'].includes(seat.role)) ||
      !seats.some((seat) => seat.side === 'mafia') || !seats.some((seat) => seat.side === 'town')) return null;
  const finished = run.events.find((event) => event.type === 'result')?.time ?? run.gameplayCompletedAt;
  if (!Number.isFinite(Date.parse(finished))) return null;
  const settings = Object.fromEntries([
    'contextMode', 'memoryUpdateTiming', 'memoryCharLimit', 'discussionMode', 'openingPhase',
    'dayVoteThreshold', 'allowVoteAbstention', 'allowSelfVoting', 'condition', 'roleCounts',
    'rounds', 'messagesPerRound', 'revealRolesOnDeath',
  ].map((key) => [key, run.config[key] ?? null]));
  const protocol = run.participantPromptVersion ?? run.protocolVersion ?? 'unknown';
  const reasoning = [...new Set(seats.filter((s) => s.reasoningLevel && s.reasoningLevel !== 'default')
    .map((s) => JSON.stringify([s.provider, s.model, s.reasoningLevel])))].sort();
  const cohort = JSON.stringify(canonical({ protocol, rules: run.rules ?? null, settings, ...(reasoning.length ? { reasoning } : {}) }));
  return { id: run.id, finished, winner: run.winner, protocol, cohort, seats };
}

export function eloRatings(inputs, { initial = 1500, k = 32, scale = 400 } = {}) {
  if (![initial, k, scale].every(Number.isFinite) || k <= 0 || scale <= 0)
    throw new Error('Elo requires finite initial rating, positive K and positive scale.');
  const cohorts = new Map();
  const seen = new Set();
  const games = inputs.filter(Boolean).slice().sort((a, b) =>
    Date.parse(a.finished) - Date.parse(b.finished) || a.id.localeCompare(b.id));
  for (const game of games) {
    if (seen.has(game.id)) continue;
    seen.add(game.id);
    if (!cohorts.has(game.cohort)) cohorts.set(game.cohort, {
      cohort: game.cohort, protocol: game.protocol, games: [], ratings: new Map(),
    });
    const group = cohorts.get(game.cohort);
    const key = (seat) => JSON.stringify([seat.provider, seat.model, seat.mode, seat.reasoningLevel || 'default', seat.role]);
    for (const seat of game.seats) if (!group.ratings.has(key(seat)))
      group.ratings.set(key(seat), { ...seat, rating: initial, games: 0, seats: 0, wins: 0 });
    const mafia = game.seats.filter((seat) => seat.side === 'mafia');
    const town = game.seats.filter((seat) => seat.side === 'town');
    const average = (team) => team.reduce((sum, seat) => sum + group.ratings.get(key(seat)).rating, 0) / team.length;
    const expected = 1 / (1 + 10 ** ((average(town) - average(mafia)) / scale));
    const delta = k * ((game.winner === 'mafia' ? 1 : 0) - expected);
    const played = new Set();
    // Compute expectations once, then distribute each team's change across seats.
    // Repeated seats of one model-role receive their combined share.
    for (const seat of game.seats) {
      const row = group.ratings.get(key(seat));
      row.rating += seat.side === 'mafia' ? delta / mafia.length : -delta / town.length;
      row.seats++;
      if (!played.has(key(seat))) {
        row.games++;
        row.wins += Number(seat.side === game.winner);
        played.add(key(seat));
      }
    }
    group.games.push(game.id);
  }
  return { version: 'team-role-elo-v1', initial, k, scale, cohorts: [...cohorts.values()].map((group) => ({
    ...group, ratings: [...group.ratings.values()].sort((a, b) => b.rating - a.rating || keyForSort(a).localeCompare(keyForSort(b))),
  })) };
}

const keyForSort = (row) => JSON.stringify([row.provider, row.model, row.mode, row.reasoningLevel || 'default', row.role]);
