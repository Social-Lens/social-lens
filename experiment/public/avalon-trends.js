export const avalonMeasureLabels = {
  roleIdentification: 'Exact role identification',
  multiRoleBrier: 'Full-role Brier',
  factionDeduction: 'Servant faction deduction',
  roleBeliefUpdate: 'Full-role belief update',
  perceivedRoleError: 'Perceived role error',
  accusationFrequency: 'Accusation frequency',
  forecastAgreement: 'Vote forecast agreement',
  convincingEffect: 'Convincing effect',
  defensiveEffect: 'Defensive effect',
  evilAllyRejection: 'Evil ally rejection',
  topSuspectInclusion: 'Top suspect team inclusion',
  leaderApproval: 'Leader approval',
  missionSuccess: 'Mission success',
  assassinationAccuracy: 'Assassin accuracy',
};

const decimal = new Set(['multiRoleBrier', 'roleBeliefUpdate', 'perceivedRoleError']);
const points = new Set(['convincingEffect', 'defensiveEffect']);
const colors = ['#6244bd', '#087864', '#ad4f18', '#2360b4', '#963c69', '#636a14', '#8b402d', '#45647a', '#6a5681'];
const plotInset = { left: 74, right: 26 };
const seriesPreferences = new WeakMap();
const esc = (value) => String(value).replace(/[&<>"']/g, (character) => ({
  '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
})[character]);
const count = (number) => number.toLocaleString();
const modelKey = ({ provider, model, mode, reasoningLevel }) => JSON.stringify([provider, model, mode, reasoningLevel || 'default']);

const gameMetrics = {
  teamApproval: { label: 'Team approval', unit: 'percent', read: ({ approval }) => rate(approval.approved, approval.total) },
  goodWins: { label: 'Good win rate', unit: 'percent', read: ({ winner }) => rate(Number(winner === 'good'), 1) },
  evilWins: { label: 'Evil win rate', unit: 'percent', read: ({ winner }) => rate(Number(winner === 'evil'), 1) },
  calls: { label: 'Model decisions', unit: 'count' },
  speeches: { label: 'Public statements', unit: 'count' },
  proposals: { label: 'Team proposals', unit: 'count' },
  missionSuccesses: { label: 'Successful missions', unit: 'count' },
  missionFailures: { label: 'Failed missions', unit: 'count' },
  rounds: { label: 'Resolved missions', unit: 'count' },
  surveys: { label: 'Belief reports', unit: 'count' },
  skippedSurveys: { label: 'Skipped belief reports', unit: 'count' },
  roleBeliefN: { label: 'Full role distributions', unit: 'count' },
  playersOnSuccessfulTeams: { label: 'Players on successful teams', unit: 'count' },
  routerCost: {
    label: 'Reported OpenRouter cost', unit: 'usd',
    read: ({ openRouter }) => ({ value: openRouter.reported ? openRouter.cost : null, coverage: openRouter.reported, total: openRouter.calls }),
  },
};

function rate(numerator, denominator) {
  return { numerator, denominator, availableRows: denominator, value: denominator ? numerator / denominator : null };
}

function format(value, unit, change = false) {
  if (!Number.isFinite(value)) return '—';
  const sign = change && value > 0 ? '+' : '';
  if (unit === 'percent') return sign + (value * 100).toFixed(change ? 1 : 0) + (change ? ' pp' : '%');
  if (unit === 'points') return sign + value.toFixed(1) + ' pp';
  if (unit === 'decimal') return sign + value.toFixed(3);
  if (unit === 'usd') return sign + new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD', maximumFractionDigits: 4 }).format(value);
  return sign + count(value);
}

function seriesPoints(samples, running) {
  let numerator = 0, denominator = 0, total = 0, coverage = 0, calls = 0, available = 0, previous;
  return samples.map((sample) => {
    numerator += sample?.numerator ?? 0;
    denominator += sample?.denominator ?? 0;
    available += sample?.availableRows ?? 0;
    total += sample?.value ?? 0;
    coverage += sample?.coverage ?? 0;
    calls += sample?.total ?? 0;
    if (!Number.isFinite(sample?.value)) return { value: null, sample };
    const value = running ? (sample.denominator == null ? total : numerator / denominator) : sample.value;
    const change = previous == null ? null : value - previous;
    previous = value;
    return {
      value, change, sample,
      scored: running ? denominator : sample.denominator,
      available: running ? available : sample.availableRows,
      coverage: running ? coverage : sample.coverage,
      calls: running ? calls : sample.total,
    };
  });
}

function drawChart(container, series, unit, gameCount, selected) {
  const canvas = container.querySelector('canvas');
  const width = canvas.clientWidth;
  const height = canvas.clientHeight;
  if (!width || !height) return;
  const pixelRatio = window.devicePixelRatio || 1;
  canvas.width = Math.round(width * pixelRatio);
  canvas.height = Math.round(height * pixelRatio);
  const ctx = canvas.getContext('2d');
  ctx.scale(pixelRatio, pixelRatio);
  const left = plotInset.left, right = width - plotInset.right, top = 24, bottom = height - 34;
  const x = (index) => gameCount === 1 ? (left + right) / 2 : left + (right - left) * index / (gameCount - 1);
  const values = series.flatMap(({ data }) => data.map(({ value }) => value)).filter(Number.isFinite);
  const lower = unit === 'points' ? values.reduce((min, value) => Math.min(min, value), 0) : 0;
  const upper = unit === 'percent' || unit === 'decimal' ? 1 : values.reduce((max, value) => Math.max(max, value), 0) || (lower < 0 ? 0 : 1);
  const y = (value) => bottom - (bottom - top) * (value - lower) / (upper - lower);
  const line = (x1, y1, x2, y2) => {
    ctx.beginPath();
    ctx.moveTo(x1, y1);
    ctx.lineTo(x2, y2);
    ctx.stroke();
  };
  ctx.font = '11px system-ui';
  ctx.textBaseline = 'middle';
  ctx.textAlign = 'right';
  ctx.fillStyle = '#596174';
  ctx.strokeStyle = '#e2e4ec';
  for (let step = 0; step <= 4; step++) {
    const value = lower + (upper - lower) * step / 4;
    const label = unit === 'count' ? Number(value.toFixed(1)).toLocaleString() : format(value, unit);
    ctx.fillText(label, left - 10, y(value));
    line(left, y(value), right, y(value));
  }
  ctx.strokeStyle = '#a5a0b7';
  if (lower < 0 && upper > 0) line(left, y(0), right, y(0));
  line(x(selected), top, x(selected), bottom);
  for (const { color, data } of series) {
    ctx.strokeStyle = ctx.fillStyle = color;
    ctx.lineWidth = 2;
    data.forEach(({ value }, index) => {
      if (value == null) return;
      const prior = data[index - 1]?.value;
      if (prior != null) line(x(index - 1), y(prior), x(index), y(value));
      ctx.beginPath();
      ctx.arc(x(index), y(value), index === selected ? 5 : 3.5, 0, 2 * Math.PI);
      ctx.fill();
    });
  }
}

export function renderAvalonTrends(host, results, openGame) {
  const previousMetric = host.querySelector('#trend-metric')?.value;
  const previousMode = host.querySelector('#trend-mode')?.value;
  const previousGame = host.querySelector('#trend-game')?.value;
  const games = [...results.games].sort((a, b) => a.finished.localeCompare(b.finished) || a.id.localeCompare(b.id));
  if (!games.length) {
    host.replaceChildren();
    return;
  }
  const modelIndex = new Map();
  const gameModels = games.map(({ modelBreakdown }) => new Map(modelBreakdown.models.map((row) => {
    const key = modelKey(row);
    modelIndex.set(key, row);
    return [key, row];
  })));
  const byModel = [...modelIndex].map(([key, row], index) => ({
    key, label: row.model, detail: row.provider + ' · ' + row.mode + (row.reasoningLevel ? ' · ' + row.reasoningLevel : ''), color: colors[(index + 1) % colors.length],
  }));
  const metrics = Object.fromEntries(Object.entries(results.analysis.measures).map(([key, metric]) => [
    key, { label: avalonMeasureLabels[key] || key, unit: decimal.has(key) ? 'decimal' : points.has(key) ? 'points' : 'percent', definition: metric.definition },
  ]));
  metrics.seatWins = { label: 'Seat win rate', unit: 'percent', definition: 'Share of seats on the winning side.' };
  Object.assign(metrics, gameMetrics);

  host.innerHTML = `
    <p class="note">${count(games.length)} completed live ${games.length === 1 ? 'game' : 'games'} in finish order. Models may play different roles across games.</p>
    <div class="trend-card">
      <div class="trend-controls">
        <label>Metric<select id="trend-metric">${Object.entries(metrics).map(([key, { label }]) =>
          `<option value="${esc(key)}">${esc(label)}</option>`).join('')}</select></label>
        <label>View<select id="trend-mode"><option value="game">Per game</option><option value="running">Running aggregate</option></select></label>
        <label>Inspect game<select id="trend-game">${games.map((game, index) =>
          `<option value="${esc(game.id)}">Game ${index + 1} · ${esc(game.label)}</option>`).join('')}</select></label>
      </div>
      <p class="note" id="trend-definition"></p>
      <p class="note" id="trend-method"></p>
      <fieldset class="trend-legend"><legend>Series</legend></fieldset>
      <div class="trend-scroll">
        <div class="trend-plot" style="min-width:${Math.max(420, games.length * 42 + 100)}px">
          <canvas aria-hidden="true"></canvas>
          <div class="trend-game-points">${games.map((game, index) =>
            `<button type="button" data-trend-game="${index}" aria-label="Game ${index + 1} · ${esc(game.label)}">${index + 1}</button>`).join('')}</div>
        </div>
      </div>
      <div class="trend-inspect">
        <div><h3 id="trend-game-title"></h3><p class="note" id="trend-game-result"></p></div>
        <button type="button" class="button subtle" id="trend-open-game">Open game analysis</button>
      </div>
      <div class="table-wrap" id="trend-details"></div>
    </div>`;
  const find = (selector) => host.querySelector(selector);
  const metricPicker = find('#trend-metric');
  const modePicker = find('#trend-mode');
  const gamePicker = find('#trend-game');
  const legend = find('.trend-legend');
  const plot = find('.trend-plot');
  const gameButtons = [...plot.querySelectorAll('button')];
  const hiddenSeries = seriesPreferences.get(host) || new Set();
  seriesPreferences.set(host, hiddenSeries);
  metricPicker.value = Object.hasOwn(metrics, previousMetric) ? previousMetric : 'roleIdentification';
  modePicker.value = previousMode === 'running' ? 'running' : 'game';
  gamePicker.value = games.some(({ id }) => id === previousGame) ? previousGame : games.at(-1).id;
  let series = [];
  let unit;
  let selected;

  const repaint = () => drawChart(plot, series, unit, games.length, selected);
  function inspect(index) {
    selected = index;
    const game = games[index];
    gamePicker.value = game.id;
    gameButtons.forEach((button, i) => button.setAttribute('aria-pressed', String(index === i)));
    find('#trend-game-title').textContent = 'Game ' + (index + 1) + ' · ' + game.label;
    find('#trend-game-result').textContent = (game.winner === 'evil' ? 'Evil won' : 'Good won') + ' · ' + new Date(game.finished).toLocaleDateString();
    find('#trend-details').innerHTML = series.length ? `
      <table class="results-table trend-table"><thead><tr><th scope="col">Series</th><th scope="col">Score</th>
      <th scope="col">Change vs. previous scored game</th><th scope="col">Scored / recorded</th></tr></thead>
      <tbody>${series.map(({ label, detail, color, data }) => {
        const point = data[index];
        const samples = point.sample;
        const coverage = samples?.denominator != null
          ? count(point.scored ?? samples.denominator) + ' / ' + count(point.available ?? samples.availableRows)
          : samples?.coverage != null ? count(point.coverage ?? samples.coverage) + ' / ' + count(point.calls ?? samples.total) + ' calls' : '—';
        return `<tr><th scope="row"><span class="trend-dot" style="--series-color:${color}"></span>${esc(label)}
          ${detail ? `<small>${esc(detail)}</small>` : ''}</th><td>${format(point.value, unit)}</td>
          <td>${format(point.change, unit, true)}</td><td>${coverage}</td></tr>`;
      }).join('')}</tbody></table>` : '<p class="note">Select a series to display its scores.</p>';
    repaint();
  }

  function render() {
    const key = metricPicker.value;
    const running = modePicker.value === 'running';
    const { unit: metricUnit, definition } = metrics[key];
    unit = metricUnit;
    const readGame = (game) => game.measures[key] ?? gameMetrics[key]?.read?.(game) ??
      (key === 'seatWins' ? rate(game.playersWon, game.players) : { value: game.metrics[key] });
    const overall = { key: 'overall', label: 'All models', color: colors[0], samples: games.map(readGame) };
    const modelSeries = gameMetrics[key] ? [] : byModel.map((model) => ({
      ...model,
      samples: gameModels.map((rows) => {
        const row = rows.get(model.key);
        return key === 'seatWins' && row ? rate(row.wins, row.seatCount) : row?.measures[key];
      }),
    }));
    const candidates = [overall, ...modelSeries];
    series = candidates.filter(({ key }) => !hiddenSeries.has(key)).map(({ samples, ...line }) =>
      ({ ...line, data: seriesPoints(samples, running) }));
    find('#trend-definition').textContent = definition || '';
    const method = running
      ? (unit === 'count' || unit === 'usd' ? 'Totals accumulate through each game.' : 'Scores pool all eligible observations through each game.')
      : 'Each point shows the score from one game.';
    const hasScores = series.some(({ data }) => data.some(({ value }) => value != null));
    find('#trend-method').textContent = series.length && !hasScores
      ? 'No scored observations for the selected metric and series.'
      : method + ' Gaps mark games without a score. Changes use the previous scored game for each series.';
    legend.innerHTML = '<legend>Series</legend>' + candidates.map(({ key, label, detail, color }) =>
      `<label title="${esc(detail || label)}"><input type="checkbox" data-trend-series value="${esc(key)}" ${hiddenSeries.has(key) ? '' : 'checked'}>
      <span class="trend-dot" style="--series-color:${color}"></span>${esc(label)}</label>`).join('');
    inspect(games.findIndex(({ id }) => id === gamePicker.value));
  }
  legend.onchange = ({ target }) => {
    if (target.checked) hiddenSeries.delete(target.value);
    else hiddenSeries.add(target.value);
    render();
    [...legend.querySelectorAll('input')].find(({ value }) => value === target.value)?.focus();
  };
  metricPicker.onchange = modePicker.onchange = render;
  gamePicker.onchange = () => inspect(games.findIndex(({ id }) => id === gamePicker.value));
  gameButtons.forEach((button, index) => {
    button.onpointerenter = button.onfocus = button.onclick = () => inspect(index);
  });
  const canvas = plot.querySelector('canvas');
  canvas.onpointermove = canvas.onclick = (event) => {
    const fraction = (event.offsetX - plotInset.left) / (canvas.clientWidth - plotInset.left - plotInset.right);
    const index = Math.min(games.length - 1, Math.max(0, Math.round(fraction * (games.length - 1))));
    if (index !== selected) inspect(index);
  };
  find('#trend-open-game').onclick = () => openGame(games[selected].id);
  const resize = new ResizeObserver(() => {
    if (!plot.isConnected) resize.disconnect();
    else repaint();
  });
  resize.observe(plot);
  render();
}
