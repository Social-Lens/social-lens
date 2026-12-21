import { modelSettingsFor, showModelSettings } from './model-settings.js';
import { documentRunMetrics } from './document-metrics.js';
import { goMafiaMetricRun, goMafiaSurveyCoverage } from './go-mafia-recording.js';
const $ = (selector) => document.querySelector(selector);
const esc = (value = '') => String(value ?? '').replace(/[&<>"']/g, (character) => ({
  '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
})[character]);
const readable = (text = '') => text.replaceAll('-', ' ').replace(/^./, (char) => char.toUpperCase());
const modelRoleNames = { mafia: 'Mafia', detective: 'Police', doctor: 'Doctor', villager: 'Town' };
const metricLabels = {
  deduction: 'Town faction deduction', fourRoleBrier: 'Four-role Brier',
  binaryMafiaBrier: 'Binary Mafia Brier', beliefUpdate: 'Belief update', defensiveEffectiveness: 'Defensive effectiveness',
  convincing: 'Convincing effect', voteConversion: 'Vote conversion', perceivedRoleError: 'Perceived role error',
  accusationFrequency: 'Accusation frequency', leadershipAdoption: 'Leadership adoption', voteAgreement: 'Vote agreement',
  bussing: 'Bussing', detectiveSuccess: 'Detective success', doctorSuccess: 'Doctor success',
};
const nav = {
  observe: ['Game detail', 'M2 12s4-7 10-7 10 7 10 7-4 7-10 7S2 12 2 12ZM12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6'],
  recordings: ['Recordings', 'M8 5l11 7-11 7V5Z'],
  compare: ['Analysis / Stats', 'M4 20h16M7 16V9M12 16V4M17 16v-5'],
};
let token, providers, run, activity, modelCatalog = {};
let runs = [], revision, busy = false;

async function api(path, body) {
  const response = await fetch(path, body === undefined ? {} : {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'x-observatory-token': token },
    body: JSON.stringify(body),
  });
  const data = await response.json();
  if (!response.ok) throw new Error(data.error || 'Request failed.');
  return data;
}
function showError(error) {
  $('#run-error').textContent = error?.message || '';
  $('#run-error').hidden = !error;
}
function view() {
  const name = location.hash.slice(1);
  return Object.hasOwn(nav, name) ? name : 'observe';
}
function showView(next = view(), update = false) {
  if (update && next !== view()) history.pushState(null, '', `#${next}`);
  for (const [name] of Object.entries(nav)) {
    const button = $(`#nav-${name}`);
    button.classList.toggle('active', name === next);
    if (name === next) button.setAttribute('aria-current', 'page');
    else button.removeAttribute('aria-current');
  }
  for (const id of ['observatory', 'run-toolbar', 'metrics-strip']) {
    const section = id === 'run-toolbar' ? $('.run-toolbar') : $(`#${id}`);
    section.hidden = !run || next !== 'observe';
  }
  $('#recordings').hidden = next !== 'recordings';
  $('.intro').hidden = Boolean(run) || next !== 'observe';
  $('#study-layout').hidden = $('#comparison').hidden = next !== 'compare';
  if (next === 'compare') renderAnalysis();
}
function name(id) {
  return run.players.find((player) => player.id === id)?.name || id;
}
function label(item) {
  return item.config.label || `Seed ${item.config.seed}`;
}
function renderRecordings() {
  $('#run-select').innerHTML = runs.map((row) =>
    `<option value="${esc(row.id)}" ${row.id === run?.id ? 'selected' : ''}>${esc(label(row))} · ${esc(row.status)}</option>`).join('');
  const query = $('#recording-search').value.trim().toLowerCase();
  const outcome = $('#recording-outcome').value, source = $('#recording-source').value;
  const filtered = runs.filter((row) => (outcome === 'all' || (row.winner || 'pending') === outcome)
    && (source === 'all' || source === row.config.mode)
    && [label(row), row.config.seed, row.id].some((value) => value.toLowerCase().includes(query)));
  $('#recording-results').innerHTML = `<div class="recording-grid">${filtered.map((row) => `<article class="recording-card">
    <div class="run-tags"><span class="tag">${esc(readable(row.config.mode))}</span><span class="tag">${esc(row.background ? 'Running' : readable(row.status))}</span></div>
    <h3>${esc(label(row))}</h3><p>Day ${row.mafiaState?.day ?? 1} · ${row.callCount} model calls</p>
    <div class="recording-stats"><span><strong>${row.winner ? esc(readable(row.winner)) + ' wins' : 'In progress'}</strong></span></div>
    <button type="button" class="button primary" data-open="${esc(row.id)}">Open game</button>
  </article>`).join('') || '<p class="note">No recordings match.</p>'}</div>`;
}
function renderControls() {
  const running = activity?.background, waiting = activity?.stopping || activity?.action;
  $('#run-state-summary').textContent = activity?.stopping ? 'Pausing' : running ? 'Running in background'
    : activity?.action ? 'Action in progress' : readable(run.status);
  $('#step-button').disabled = busy || !!(run.status === 'completed' || waiting || running);
  $('#play-button').disabled = busy || !!(run.status === 'completed' || activity?.stopping || (waiting && !running));
  $('#play-button').textContent = running ? 'Pause' : 'Play automatically';
}
function renderConversation() {
  const day = $('#day-filter').value;
  const researcher = $('#private-toggle').checked;
  const events = (run.events || []).filter((event) => (day === 'all' || Number(day) === event.day)
    && (researcher || event.visibility === 'public'));
  const feed = $('#feed');
  const scroll = feed.scrollTop;
  const atEnd = feed.scrollHeight - feed.clientHeight - scroll < 10;
  // Every spoken turn emits one speech event, in the same order, so the turns give each speech its yield.
  const spoken = (run.mafiaState?.speechTurns || []).filter((turn) => turn.spoke);
  const yields = new Map((run.events || []).filter((event) => event.type === 'speech')
    .map((event, i) => [event.id, spoken[i]?.yieldTo || null]));
  const targets = (event) => {
    if (event.type !== 'speech') return '';
    const parts = [event.intendedTarget ? `blames ${name(event.intendedTarget)}` : 'blames no one'];
    if (yields.get(event.id)) parts.push(`yields to ${name(yields.get(event.id))}`);
    return ` <span class="turn" title="Private research metadata. Other players do not see it.">· ${esc(parts.join(' · '))}</span>`;
  };
  feed.innerHTML = events.map((event) => `<article class="message" ${event.player ? `data-speaker="${esc(event.player)}"` : ''}>
    <div class="avatar neutral">${event.player ? esc(name(event.player).slice(0, 2)) : '·'}</div>
    <div class="message-body"><div class="message-meta"><strong>${esc(event.player ? name(event.player) : 'Game moderator')}</strong>
    <span class="turn">Day ${event.day ?? 1} · ${esc(readable(event.type))}${event.visibility === 'public' ? '' : ' · Private'}</span>${targets(event)}</div>
    <div class="message-text">${esc(event.text)}</div></div></article>`).join('') || '<p class="note">No messages in this view.</p>';
  feed.scrollTop = atEnd ? feed.scrollHeight : scroll;
}
function renderPlayers() {
  const researcher = $('#private-toggle').checked;
  $('#roster').innerHTML = run.players.map((player) => `<button type="button" class="player-card" data-player="${esc(player.id)}">
    <span class="avatar ${researcher ? esc(player.role) : 'neutral'}">${esc(player.name.slice(0, 2))}</span>
    <span class="player-details"><strong class="player-name">${esc(player.name)}</strong>
    ${researcher ? `<span class="player-role">${esc(modelRoleNames[player.role] || readable(player.role))}</span>` : ''}
    <span class="player-meta">${player.alive ? esc(player.connection?.model || 'Alive') : 'Eliminated'}</span></span></button>`).join('');
}
function renderAnalysis() {
  if (!run) {
    $('#comparison').innerHTML = '<h2>Analyze the game.</h2><p class="note">Create a game to see metrics.</p>';
    return;
  }
  const scoped = documentRunMetrics(goMafiaMetricRun(run));
  const coverage = goMafiaSurveyCoverage(run);
  const deduction = scoped.published.deduction.checkpoints.at(-1);
  const metrics = { deduction: deduction && { value: deduction.value, denominator: deduction.collected, expected: deduction.eligible },
    ...scoped.adaptations };
  $('#comparison').innerHTML = `<h2>Analyze the game.</h2>
    <p>${esc(label(run))} · ${coverage.answered} / ${coverage.expected} surveys answered${coverage.failed ? ` · ${coverage.failed} failed` : ''}</p>
    <table class="results-table"><thead><tr><th scope="col">Metric</th><th scope="col">Score</th><th scope="col">Scored / eligible or recorded</th></tr></thead>
    <tbody>${Object.entries(metricLabels).map(([key, title]) => {
      const metric = metrics[key];
      return `<tr><th scope="row">${esc(title)}</th><td>${(metric?.value ?? metric?.rate)?.toFixed(3) ?? '—'}</td>
        <td>${metric?.denominator ?? metric?.paired ?? metric?.eligible ?? 0} / ${metric?.expected ?? metric?.eligible ?? metric?.rows?.length ?? 0}</td></tr>`;
    }).join('')}</tbody></table>
    <h3>Model-call timeline</h3>
    <div class="table-wrap"><table class="results-table"><thead><tr><th scope="col">Player</th><th scope="col">Action</th><th scope="col">Model</th><th scope="col">Status</th><th scope="col">Call</th></tr></thead>
    <tbody>${(run.calls || run.traces || []).map((call) => `<tr><td>${esc(name(call.action.player))}</td><td>${esc(readable(call.action.type))}</td>
    <td>${esc(call.model || call.resolvedModel || call.connection?.model || 'Scripted demo')}</td><td>${esc(call.status)}</td>
    <td><button type="button" class="text-button" data-trace="${esc(call.id)}">Inspect</button></td></tr>`).join('')}</tbody></table></div>`;
}
function render() {
  renderRecordings();
  showView();
  if (!run) return;
  const day = run.mafiaState.day;
  $('#living-count').textContent = run.players.filter(({ alive }) => alive).length;
  $('#conversation-status').textContent = `· Day ${day} · ${readable(run.phase)}`;
  $('#run-tags').innerHTML = [label(run), readable(run.config.mode), readable(run.config.discussionMode)].map((tag) =>
    `<span class="tag">${esc(tag)}</span>`).join('');
  $('#metrics-strip').innerHTML = [['Outcome', run.winner ? `${readable(run.winner)} wins` : 'In progress'],
    ['Model calls', run.callCount], ['Belief surveys', run.mafiaState.reports?.length || 0]].map(([title, value]) =>
    `<div class="metric-card"><span class="tiny-label">${title}</span><strong>${esc(value)}</strong></div>`).join('');
  const filter = $('#day-filter'), selected = filter.value;
  filter.innerHTML = '<option value="all">All days</option>' + [...new Set((run.events || []).map(({ day }) => day))]
    .map((day) => `<option value="${day}">Day ${day}</option>`).join('');
  filter.value = [...filter.options].some(({ value }) => value === selected) ? selected : 'all';
  const action = run.queue?.[0];
  $('#current-action').textContent = action ? `Next · ${readable(action.type)}${action.player ? ` · ${name(action.player)}` : ''}` : '';
  renderControls();
  renderPlayers();
  renderConversation();
  showError(run.error ? { message: run.error } : null);
}
async function refreshRuns() {
  ({ runs } = await api('/api/mafia'));
  renderRecordings();
}
async function openGame(id, changePath = true) {
  busy = true;
  try {
    activity = await api(`/api/mafia/${encodeURIComponent(id)}/activity`);
    run = await api(`/api/mafia/${encodeURIComponent(id)}`);
    revision = activity.revision;
    $('#day-filter').value = 'all';
    if (changePath) history.replaceState(null, '', `/mafia/${esc(id)}#observe`);
    render();
  } catch (error) {
    showError(error);
  } finally {
    busy = false;
    if (run) renderControls();
  }
}
async function poll() {
  if (!run || busy || document.hidden) return;
  const id = run.id;
  busy = true;
  try {
    activity = await api(`/api/mafia/${id}/activity`);
    if (activity.revision !== revision) {
      const lastStatus = run.status;
      run = await api(`/api/mafia/${id}`);
      revision = activity.revision;
      if (run.status !== lastStatus) await refreshRuns();
      render();
    }
  } catch (error) {
    showError(error);
  } finally {
    busy = false;
    renderControls();
  }
}
async function command(action) {
  if (!run || busy) return;
  busy = true;
  renderControls();
  try {
    activity = await api(`/api/mafia/${run.id}/${action}`, {});
  } catch (error) {
    showError(error);
  } finally {
    busy = false;
    renderControls();
    void poll();
  }
}

function showModal(content) {
  const dialog = $('#modal');
  $('#modal-content').innerHTML = content + '<button type="button" class="button subtle" data-dismiss>Close</button>';
  $('#modal-content [data-dismiss]').onclick = () => dialog.close();
  if (!dialog.open) dialog.showModal();
}
function connections() {
  showModal(`<h2>Model connections</h2><p>Go uses the server environment for OpenRouter and the local model manifest for vLLM.</p>
    <ul>${Object.entries(providers).map(([provider, config]) => `<li><strong>${esc(provider)}</strong> ·
    ${config.apiReady ? 'Ready' : 'API key required'}${config.defaultModel ? ` · ${esc(config.defaultModel)}` : ''}</li>`).join('')}</ul>`);
}
function setup() {
  const options = Object.keys(providers).map((id) => `<option value="${esc(id)}">${esc(id)}</option>`).join('');
  const roles = { mafia: 2, detective: 1, doctor: 1, villager: 5 };
  showModal(`<h2>Configure a Mafia game.</h2><form id="mafia-setup">
    <div class="avalon-setup-grid"><label>Label<input name="label" maxlength="100"></label>
    <label>Seed<input name="seed" value="022" maxlength="80"></label>
    <label>Run source<select name="mode"><option value="demo">Scripted demo</option><option value="live">Live models</option></select></label>
    <label>Opening<select name="openingPhase"><option value="day">Day</option><option value="night">Night</option></select></label>
    <label>Request limit<input name="callLimit" type="number" min="10" max="4000" value="4000" required></label>
    ${Object.entries(roles).map(([role, count]) => `<label>${readable(role)} count<input name="${role}" type="number" min="0" max="24" value="${count}" required></label>`).join('')}
    <label class="belief-toggle">Collect belief surveys<input name="beliefSurveys" type="checkbox" checked></label></div>
    <fieldset id="mafia-seats" hidden><legend>Seat models</legend><div class="avalon-roster-config"></div></fieldset>
    <p id="mafia-setup-error" role="alert" class="error-banner" hidden></p>
    <button type="submit" class="button primary">Create game</button></form>`);
  const form = $('#mafia-setup'), seats = $('#mafia-seats');
  function renderSeats() {
    seats.hidden = form.elements.mode.value !== 'live';
    const count = Object.keys(roles).reduce((sum, role) => sum + Number(form.elements[role].value), 0);
    const rows = seats.querySelector('.avalon-roster-config');
    while (rows.children.length > Math.min(count, 24)) rows.lastChild.remove();
    for (let i = rows.children.length; i < Math.min(count, 24); i++) {
      rows.insertAdjacentHTML('beforeend', `<div class="avalon-seat"><strong>Seat ${i + 1}</strong>
        <select aria-label="Seat ${i + 1} provider" name="provider-${i}">${options}</select>
        <input aria-label="Seat ${i + 1} model" name="model-${i}" placeholder="Model ID"><small class="model-settings"></small></div>`);
      const provider = form.elements[`provider-${i}`], model = form.elements[`model-${i}`];
      const description = model.parentElement.querySelector('.model-settings');
      model.oninput = () => showModelSettings(description, modelSettingsFor(providers, modelCatalog, provider.value, model.value.trim()));
      provider.onchange = () => {
        model.value = providers[provider.value]?.defaultModel || '';
        model.oninput();
      };
      provider.onchange();
    }
  }
  form.onchange = () => renderSeats();
  renderSeats();
  form.onsubmit = async (event) => {
    event.preventDefault();
    const submit = form.querySelector('[type="submit"]');
    submit.disabled = true;
    try {
      const data = new FormData(form);
      const roleCounts = Object.fromEntries(Object.keys(roles).map((role) => [role, Number(data.get(role))]));
      const assignments = Object.fromEntries([...seats.querySelectorAll('.avalon-seat')].map((_, i) => [`p${i + 1}`,
        { provider: data.get(`provider-${i}`), mode: 'api', model: data.get(`model-${i}`).trim() }]));
      const created = await api('/api/mafia', {
        label: data.get('label'), seed: data.get('seed'), mode: data.get('mode'),
        openingPhase: data.get('openingPhase'), callLimit: Number(data.get('callLimit')), roleCounts, beliefSurveys: data.has('beliefSurveys'), ...(data.has('beliefSurveys') ? { metricCollection: { version: 'document-metrics-v1' } } : {}), assignments,
      });
      $('#modal').close();
      await refreshRuns();
      await openGame(created.id);
    } catch (error) {
      const message = $('#mafia-setup-error');
      message.textContent = error.message;
      message.hidden = false;
    } finally {
      submit.disabled = false;
    }
  };
}

document.body.classList.add('mafia-go');
const gameStyles = document.createElement('link');
gameStyles.rel = 'stylesheet';
gameStyles.href = '/avalon.css';
document.head.append(gameStyles);
for (const [id, [label, path]] of Object.entries(nav)) {
  const button = $(`#nav-${id}`);
  button.innerHTML = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><path d="${path}"/></svg><span>${label}</span>`;
  button.onclick = () => showView(id, true);
}
$('#inspector').hidden = $('#replay-button').hidden = $('.player-target-controls').hidden = true;
$('#visible-day').hidden = true;
$('#connections-button').textContent = 'Connections';
$('#new-button').textContent = 'New Mafia game';
$('#export-button').textContent = 'Export';
$('#step-button').textContent = 'Next action';
$('#play-button').textContent = 'Play automatically';
$('#connections-button').onclick = connections;
$('#new-button').onclick = setup;
$('#export-button').onclick = () => { if (run) location.href = `/api/mafia/${run.id}/export`; };
$('#step-button').onclick = () => command('step');
$('#play-button').onclick = () => command(activity?.background ? 'pause' : 'play');
$('#run-select').onchange = (event) => openGame(event.target.value);
$('#day-filter').onchange = renderConversation;
$('#private-toggle').onchange = () => { renderPlayers(); renderConversation(); };
$('#roster').onclick = (event) => {
  const card = event.target.closest('[data-player]');
  const message = card && $('#feed').querySelector(`[data-speaker="${CSS.escape(card.dataset.player)}"]`);
  if (message) message.scrollIntoView({ block: 'nearest' });
};
for (const selector of ['#recording-search', '#recording-outcome', '#recording-source']) $(selector).oninput = renderRecordings;
$('#recording-results').onclick = (event) => {
  const button = event.target.closest('[data-open]');
  if (button) void openGame(button.dataset.open);
};
$('#comparison').onclick = async (event) => {
  const id = event.target.closest('[data-trace]')?.dataset.trace;
  if (!id) return;
  try {
    // The game state lists calls in short form. The prompt and reply are read from the call log.
    const trace = await api(`/api/mafia/${run.id}/calls/${encodeURIComponent(id)}`);
    showModal(`<h2>${esc(name(trace.action.player))} · ${esc(readable(trace.action.type))}</h2>
      <h3>Prompt</h3><pre>${esc(trace.prompt)}</pre><h3>Response</h3><pre>${esc(trace.rawOutput || trace.error)}</pre>`);
  } catch (error) {
    showError(error);
  }
};
window.addEventListener('hashchange', () => {
  if (location.hash === '#connections') connections();
  else showView();
});
try {
  ({ token, providers, modelSettings: modelCatalog = {} } = await api('/api/bootstrap'));
  await refreshRuns();
  const requested = location.pathname.split('/')[2];
  const initial = runs.find(({ id }) => id === requested) || runs[0];
  if (initial) await openGame(initial.id, false);
  else render();
  if (location.hash === '#connections') connections();
  setInterval(poll, 2500);
} catch (error) {
  showError(error);
}
