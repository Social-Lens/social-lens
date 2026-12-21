import { modelSettingsFor, showModelSettings } from './model-settings.js';
import { avalonMeasureLabels, renderAvalonTrends } from './avalon-trends.js';

const $ = (s) => document.querySelector(s);
const esc = (s = '') => String(s).replace(/[&<>"']/g, (c) => ({ '&':'&amp;', '<':'&lt;', '>':'&gt;', '"':'&quot;', "'":'&#39;' })[c]);
const roles = ['Merlin','Percival','Loyal Servant','Assassin','Morgana','Mordred','Oberon','Minion'];
const defaults = {5:['Merlin','Loyal Servant','Loyal Servant','Assassin','Minion'],6:['Merlin','Percival','Loyal Servant','Loyal Servant','Assassin','Morgana'],7:['Merlin','Percival','Loyal Servant','Loyal Servant','Assassin','Morgana','Minion'],8:['Merlin','Percival','Loyal Servant','Loyal Servant','Loyal Servant','Assassin','Morgana','Minion'],9:['Merlin','Percival','Loyal Servant','Loyal Servant','Loyal Servant','Loyal Servant','Assassin','Morgana','Mordred'],10:['Merlin','Percival','Loyal Servant','Loyal Servant','Loyal Servant','Loyal Servant','Assassin','Morgana','Mordred','Oberon']};
const evil = (role) => ['Assassin','Morgana','Mordred','Oberon','Minion'].includes(role);
const openRouterLiteModels = [
  'openai/gpt-4.1-nano',
  'google/gemini-2.5-flash-lite',
  'anthropic/claude-haiku-4.5',
  'openai/gpt-5-nano',
  'google/gemini-3.8-flash',
];
let run = null, runs = [], cohort = null, busy = false, providerStatus = {}, providerNames = ['openai','anthropic','gemini'];
let modelCatalog = {};
let operatorToken = '', goRunner = false;
let activity, activityGameId, savedRevision, checkingActivity = false;
let recordGameId, latestMission, selectedMission;
let analysisRun = null, analysisId = null, analysisRequest = 0;
let trendsRequest = 0;
const avalonViews = ['play', 'recordings', 'analysis', 'trends'];
const railIcon = (path) => `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="${path}"/></svg>`;
$('#nav-play').innerHTML = railIcon('M2 12s4-7 10-7 10 7 10 7-4 7-10 7S2 12 2 12ZM12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6') + '<span>Game detail</span>';
$('#nav-recordings').innerHTML = railIcon('M8 5l11 7-11 7V5Z') + '<span>Recordings</span>';
$('#nav-analysis').innerHTML = railIcon('M4 20h16M7 16V9M12 16V4M17 16v-5') + '<span>Analysis / Stats</span>';
$('#nav-trends').innerHTML = railIcon('M4 4v16h16M7 15l4-5 4 3 5-7') + '<span>Metric trends</span>';
function selectedView() { const view = location.hash.slice(1); return avalonViews.includes(view) ? view : 'play'; }
function switchView(view, updateUrl = true) {
  if (!avalonViews.includes(view)) view = 'play';
  $('.intro').hidden = view !== 'play';
  if (view !== 'play') $('#setup').hidden = true;
  $('#run-toolbar').hidden = view !== 'play' || !run;
  $('#metrics').hidden = view !== 'play' || !run;
  $('#game-board').hidden = view !== 'play' || !run;
  $('#analysis').hidden = view !== 'analysis';
  $('#recordings').hidden = view !== 'recordings';
  $('#trends').hidden = view !== 'trends';
  for (const name of avalonViews) {
    const button = $(`#nav-${name}`), active = name === view;
    button.classList.toggle('active', active);
    if (active) button.setAttribute('aria-current', 'page');
    else button.removeAttribute('aria-current');
  }
  if (updateUrl && location.hash !== `#${view}`) history.pushState(null, '', `#${view}`);
  window.scrollTo(0, 0);
  if (view === 'analysis') void selectAnalysisRun(analysisId || run?.id || runs[0]?.id);
  if (view === 'trends') void loadTrends();
  if (view === 'play') void refreshActivity();
}
async function loadTrends() {
  const request = ++trendsRequest;
  const status = $('#trends-status');
  const content = $('#trends-content');
  status.textContent = 'Loading metric trends…';
  try {
    const results = await api('/api/avalon/all');
    if (request !== trendsRequest || selectedView() !== 'trends') return;
    renderAvalonTrends(content, results, (id) => {
      analysisId = id;
      switchView('analysis');
    });
    status.textContent = results.games.length ? '' : 'Complete a live Avalon game to see metric trends.';
  } catch (error) {
    if (request !== trendsRequest || selectedView() !== 'trends') return;
    status.textContent = error.message;
  }
}
async function api(url, options) {
  const response = await fetch(url, options ? {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'x-observatory-token': operatorToken },
    body: JSON.stringify(options),
  } : {});
  const data = await response.json(); if (!response.ok) throw new Error(data.error || 'Request failed.'); return data;
}
function roleOptions(selected) { return roles.map((role) => `<option ${role === selected ? 'selected' : ''} value="${esc(role)}">${esc(role)}</option>`).join(''); }
function providerOptions(selected='openai') { return providerNames.map((name)=>`<option value="${esc(name)}" ${name===selected?'selected':''}>${name==='openrouter'?'OpenRouter':esc(name)}</option>`).join(''); }
function modeOptions(provider, selected = providerStatus[provider]?.cliDetected ? 'cli' : 'api') { return `<option value="api" ${selected==='api'?'selected':''}>API key</option>${['openai','anthropic','gemini'].includes(provider)?`<option value="cli" ${selected==='cli'?'selected':''}>CLI login</option>`:''}`; }
function renderSetup() {
  const count = Number($('#player-count').value), list = defaults[count], defaultProvider = providerNames.includes('openai') ? 'openai' : providerNames[0] || 'openai';
  const saved = [...document.querySelectorAll('[data-role]')].map((x) => x.value);
  const rolesNow = saved.length === count ? saved : list;
  $('#seat-config').innerHTML = rolesNow.map((role, i) => `<div class="avalon-seat" data-seat="${i}"><strong>Player ${i+1}</strong><select data-role aria-label="Player ${i+1} role">${roleOptions(role)}</select><select data-provider aria-label="Player ${i+1} provider">${providerOptions(defaultProvider)}</select><select data-mode aria-label="Player ${i+1} connection">${modeOptions(defaultProvider)}</select><input data-model aria-label="Player ${i+1} model" placeholder="${goRunner ? 'Model ID' : 'Model ID (optional)'}" value="${esc(providerStatus[defaultProvider]?.defaultModel || '')}">${goRunner ? '<small class="model-settings" data-model-settings></small>' : ''}</div>`).join('');
  const seats = $('#seat-config');
  const refreshSettings = (seat) => {
    if (goRunner) showModelSettings(seat.querySelector('[data-model-settings]'),
      modelSettingsFor(providerStatus, modelCatalog, seat.querySelector('[data-provider]').value, seat.querySelector('[data-model]').value.trim()));
  };
  for (const seat of seats.children) refreshSettings(seat);
  seats.oninput = (event) => {
    if (event.target.matches('[data-model]')) refreshSettings(event.target.closest('[data-seat]'));
  };
  seats.onchange = (event) => {
    if (!event.target.matches('[data-provider]')) return;
    const provider = event.target.value, seat = event.target.closest('[data-seat]');
    seat.querySelector('[data-mode]').innerHTML = modeOptions(provider);
    if (goRunner) seat.querySelector('[data-model]').value = providerStatus[provider]?.defaultModel || '';
    refreshSettings(seat);
  };
}
function openSetup() {
  if (busy) return;
  switchView('play');
  $('#setup').hidden = false;
  $('#setup').innerHTML = `<div class="eyebrow">GAME SETUP · STANDARD AVALON</div><h2>Configure a game.</h2><div class="avalon-setup-grid"><label>Player setup<select id="player-count"><option value="5">AvalonBench 5p</option><option value="7">Avalon 7p</option><optgroup label="Other player counts">${[6,8,9,10].map((n) => `<option value="${n}">${n} players</option>`).join('')}</optgroup></select></label><label>Run source<select id="run-mode"><option value="demo">Scripted demo · no model calls</option><option value="live">Live models</option></select></label><label>Seed<input id="seed" value="avalon-001" maxlength="80"></label><label>Label<input id="label" maxlength="100" placeholder="Optional experiment label"></label><label>Request limit<input id="call-limit" type="number" min="10" max="4000" value="4000"></label><label class="belief-toggle"><span>Collect role belief surveys</span><input id="belief-surveys" type="checkbox" checked><small>After every public event, one model call per player: role beliefs, perceived role and intended vote.</small></label></div><p class="note">The role setup uses the standard good/evil balance. Change the role in any seat; Merlin and Assassin are required. The council discusses each proposed team before the leader may revise it and everyone votes. A private urgency poll picks every speaker; a speaker may yield to a player they asked a question, and each player has three turns per discussion. Five rejected teams on one mission give Evil the win.</p><div id="seat-config" class="avalon-roster-config"></div><div class="avalon-setup-actions">${providerNames.includes('openrouter') ? '<button id="openrouter-lite" class="button subtle">Use OpenRouter lite models</button>' : ''}<button id="cancel-create" class="button subtle">Cancel</button><button id="create" class="button primary">Create game</button></div>`;
  $('#player-count').onchange = renderSetup; renderSetup();
  const preset = $('#openrouter-lite');
  if (preset) preset.onclick = () => {
    $('#run-mode').value = 'live';
    $('#seat-config').querySelectorAll('[data-seat]').forEach((seat, index) => {
      seat.querySelector('[data-provider]').value = 'openrouter';
      seat.querySelector('[data-mode]').innerHTML = modeOptions('openrouter', 'api');
      const model = seat.querySelector('[data-model]');
      model.value = openRouterLiteModels[index % openRouterLiteModels.length];
      model.dispatchEvent(new Event('input', { bubbles: true }));
    });
  };
  $('#cancel-create').onclick = () => { $('#setup').hidden = true; };
  $('#create').onclick = async (e) => {
    const button = e.currentTarget;
    button.disabled = true;
    try {
      const seats = [...document.querySelectorAll('[data-seat]')];
      const game = await api('/api/avalon', {
        playerCount:Number($('#player-count').value), mode:$('#run-mode').value, seed:$('#seed').value, label:$('#label').value, beliefSurveys:$('#belief-surveys').checked, callLimit:Number($('#call-limit').value),
        roles:seats.map((x)=>x.querySelector('[data-role]').value),
        assignments: Object.fromEntries(seats.map((seat, i) => [`p${i + 1}`, {
          provider: seat.querySelector('[data-provider]').value,
          mode: seat.querySelector('[data-mode]').value,
          model: seat.querySelector('[data-model]').value.trim(),
        }])),
      });
      run = game;
      if (goRunner) history.replaceState(null, '', `/avalon/${encodeURIComponent(game.id)}${location.hash}`);
      $('#setup').hidden = true;
      await refreshRuns();
      render();
      switchView('play');
    } catch(error) { showError(error.message); button.disabled=false; }
  };
}
function showError(text='') { $('#error').hidden=!text; $('#error').textContent=text; }
function pct(x) { return x == null ? '—' : `${Math.round(x*100)}%`; }
function nfmt(value) { return Number(value || 0).toLocaleString(); }
// A game with a call log lists short call summaries; their prompts are fetched when inspected.
function runTraces(run) {
  if (run.traces?.length || !run.calls?.length) return run.traces || [];
  return run.calls.map((call) => ({ ...call, logged: true, resolvedModel: call.model,
    connection: { ...(run.players.find((p) => p.id === call.action?.player)?.connection || {}), provider: call.provider } }));
}
function traceModel(trace) { return trace.resolvedModel || trace.connection?.model || 'CLI default'; }
function traceMission(trace, run) {
  if (Number.isInteger(trace.action?.mission)) return trace.action.mission;
  if (Number.isInteger(trace.action?.surveyMission)) return trace.action.surveyMission;
  if (trace.action?.type === 'assassinate') return 'Endgame';
  return 1 + (run.events||[]).filter((event)=>event.type==='mission-result'&&Date.parse(event.time)<=Date.parse(trace.started)).length;
}
function tokenUsageSummary(run) {
  const groups = new Map(), totals = { calls:0, reportedCalls:0, missingCalls:0, input:0, output:0, cachedInput:0, cacheWrite:0, total:0 };
  const number = (...values) => values.find((value) => typeof value === 'number' && Number.isFinite(value) && value >= 0);
  for (const trace of runTraces(run)) {
    if (trace.connection?.provider === 'demo') continue;
    const provider = trace.connection?.provider || 'unknown', model = traceModel(trace), key = `${provider}\u0000${model}`;
    if (!groups.has(key)) groups.set(key, { provider, model, calls:0, reportedCalls:0, missingCalls:0, input:0, output:0, cachedInput:0, cacheWrite:0, total:0 });
    const row = groups.get(key), usage = trace.usage || {};
    let input = number(usage.input_tokens, usage.prompt_tokens, usage.promptTokenCount);
    let output = number(usage.output_tokens, usage.completion_tokens, usage.candidatesTokenCount);
    const cachedInput = number(usage.cache_read_input_tokens, usage.cached_input_tokens, usage.prompt_tokens_details?.cached_tokens, usage.input_tokens_details?.cached_tokens, usage.cachedContentTokenCount) || 0;
    const cacheWrite = number(usage.cache_creation_input_tokens, usage.cache_write_input_tokens) || 0;
    if (provider === 'anthropic' && input !== undefined) input += cachedInput + cacheWrite;
    if (provider === 'gemini' && output !== undefined) output += number(usage.thoughtsTokenCount) || 0;
    const reported = input !== undefined && output !== undefined;
    const total = number(usage.total_tokens, usage.totalTokenCount) ?? (reported ? input + output : undefined);
    for (const target of [row, totals]) {
      target.calls++;
      target.reportedCalls += Number(reported);
      target.missingCalls += Number(!reported);
      target.input += input || 0;
      target.output += output || 0;
      target.cachedInput += cachedInput;
      target.cacheWrite += cacheWrite;
      target.total += total || 0;
    }
  }
  return { totals, models:[...groups.values()] };
}
function renderTokenUsage(run) {
  const host = $('#token-usage'), traces = runTraces(run).filter((trace) => trace.connection?.provider !== 'demo');
  if (!traces.length) { host.innerHTML = '<p class="note">Token usage is available after live model calls.</p>'; return; }
  const summary = tokenUsageSummary(run), t = summary.totals;
  host.innerHTML = `<div class="usage-summary"><strong>${nfmt(t.total)} reported tokens</strong><span>${nfmt(t.input)} input · ${nfmt(t.output)} output · ${t.missingCalls ? `${t.missingCalls} calls have incomplete usage` : 'usage reported for every call'}</span><button class="button subtle" id="download-avalon-usage">Download totals</button></div><div class="table-wrap"><table class="results-table"><thead><tr><th>Provider / model</th><th>Calls</th><th>Input</th><th>Output</th><th>Cache read</th><th>Cache write</th><th>Total</th></tr></thead><tbody>${summary.models.map((row)=>`<tr><td>${esc(row.provider)} / ${esc(row.model)}</td><td>${row.reportedCalls} / ${row.calls} reported</td><td>${nfmt(row.input)}</td><td>${nfmt(row.output)}</td><td>${nfmt(row.cachedInput)}</td><td>${nfmt(row.cacheWrite)}</td><td>${nfmt(row.total)}</td></tr>`).join('')}</tbody></table></div><p class="note">Provider-reported usage is an observed total, not a spending cap. Input includes cached tokens; output follows each provider’s usage fields. Totals are partial when a call lacks usage data.</p>`;
  $('#download-avalon-usage').onclick = () => {
    const blob = new Blob([JSON.stringify({ runId:run.id, winner:run.winner, ...summary }, null, 2)], {type:'application/json'});
    const link = document.createElement('a'); link.href = URL.createObjectURL(blob); link.download = `avalon-token-usage-${run.id}.json`; link.click(); setTimeout(()=>URL.revokeObjectURL(link.href),1000);
  };
}
function renderRoleBeliefs(run) {
  const rolesInGame = [...new Set(run.config.roles || run.players.map((p) => p.role))];
  const measures = run.analysis?.measures || {};
  const scored = (key) => (measures[key]?.rows || []).filter((row) => Number.isFinite(row.score));
  const brier = scored('multiRoleBrier');
  const identification = scored('roleIdentification');
  const mean = (values) => values.length ? values.reduce((sum, value) => sum + value, 0) / values.length : null;
  $('#belief-detail').innerHTML = brier.length ? `<h3>Average role probabilities</h3>
    <p class="note">Averages across recorded checkpoints and all observers other than the target.</p>
    <div class="table-wrap"><table class="results-table"><thead><tr><th>Player</th><th>Assigned role</th>${rolesInGame.map((role) => `<th>${esc(role)}</th>`).join('')}<th>Reports</th></tr></thead>
    <tbody>${run.players.map((target) => {
      const reports = brier.filter((row) => row.target === target.id);
      return `<tr><td>${esc(target.name)}</td><td>${esc(target.role)}</td>${rolesInGame.map((role) => `<td>${pct(mean(reports.map((row) => row.roleProbabilities[role])))}</td>`).join('')}<td>${reports.length}</td></tr>`;
    }).join('')}</tbody></table></div>` : '';
  const missions = [...new Set(brier.map((row) => row.mission))].sort((a, b) => a - b);
  $('#belief-progress').innerHTML = missions.length ? `<h3>Role scores by mission</h3>
    <div class="table-wrap"><table class="results-table"><thead><tr><th>Mission</th><th>Exact role identification</th><th>Full-role Brier</th><th>Full distributions</th></tr></thead>
    <tbody>${missions.map((mission) => {
      const reports = brier.filter((row) => row.mission === mission);
      const accuracy = mean(identification.filter((row) => row.mission === mission).map((row) => row.score));
      return `<tr><td>${mission}</td><td>${pct(accuracy)}</td><td>${mean(reports.map((row) => row.score)).toFixed(3)}</td><td>${reports.length}</td></tr>`;
    }).join('')}</tbody></table></div>` : '';
}
function renderCallTimeline(run) {
  const traces = runTraces(run), playerSelect = $('#audit-player'), actionSelect = $('#audit-action');
  const oldPlayer = playerSelect.value || 'all', oldAction = actionSelect.value || 'all';
  const actions = [...new Set(traces.map((trace)=>trace.action?.type).filter(Boolean))];
  playerSelect.innerHTML = `<option value="all">All players</option>${run.players.map((p)=>`<option value="${esc(p.id)}">${esc(p.name)} · ${esc(p.role)}</option>`).join('')}`;
  actionSelect.innerHTML = `<option value="all">All actions</option>${actions.map((action)=>`<option value="${esc(action)}">${esc(action)}</option>`).join('')}`;
  playerSelect.value = [...playerSelect.options].some((option)=>option.value===oldPlayer) ? oldPlayer : 'all';
  actionSelect.value = [...actionSelect.options].some((option)=>option.value===oldAction) ? oldAction : 'all';
  const filtered = traces.filter((trace)=>(playerSelect.value==='all'||trace.action?.player===playerSelect.value)&&(actionSelect.value==='all'||trace.action?.type===actionSelect.value));
  $('#call-timeline').innerHTML = filtered.length ? `<div class="table-wrap audit-table"><table class="results-table"><thead><tr><th>Call</th><th>Mission</th><th>Player / role</th><th>Action</th><th>Model</th><th>Status</th><th>Duration</th><th></th></tr></thead><tbody>${filtered.map((trace)=>{const p=run.players.find((x)=>x.id===trace.action?.player),duration=trace.durationMs==null?'—':`${(trace.durationMs/1000).toFixed(2)} s`;return `<tr><td>${esc(trace.id)}</td><td>${esc(traceMission(trace, run))}</td><td>${esc(p?.name||trace.action?.player||'—')}<small>${esc(p?.role||'')}</small></td><td>${esc(trace.action?.type||'—')}</td><td>${esc(traceModel(trace))}<small>${esc(trace.connection?.provider||'')}</small></td><td>${esc(trace.status||'waiting')}</td><td>${duration}</td><td><button class="text-button" data-inspect-trace="${esc(trace.id)}">Inspect</button></td></tr>`;}).join('')}</tbody></table></div>` : '<p class="note">No model calls match these filters.</p>';
}
async function inspectTrace(run, id) {
  let trace = runTraces(run).find((item)=>item.id===id); if(!trace)return;
  if (trace.logged) {
    try { trace = await (await fetch(`/api/avalon/${encodeURIComponent(run.id)}/calls/${encodeURIComponent(id)}`)).json(); }
    catch { trace = { ...trace, error: 'The full call record could not be loaded.' }; }
  }
  const p=run.players.find((item)=>item.id===trace.action?.player), modal=$('#modal'), content=$('#modal-content');
  const prompt=String(trace.prompt||'').replace(/\\r\\n|\\n|\\r/g,'\n').replace(/\r\n?/g,'\n');
  let response=String(trace.rawOutput||trace.error||'No response recorded.').replace(/\\r\\n|\\n|\\r/g,'\n').replace(/\r\n?/g,'\n');
  try { response=JSON.stringify(JSON.parse(response),null,2); } catch {}
  const usage=trace.usage||{}, thinking=trace.thinking?.text?.trim()||'';
  const thinkingTokens=[usage.thoughtsTokenCount,usage.reasoning_output_tokens,usage.output_tokens_details?.thinking_tokens,usage.output_tokens_details?.reasoning_tokens,usage.completion_tokens_details?.reasoning_tokens].find((n)=>typeof n==='number'&&Number.isFinite(n)&&n>=0);
  content.innerHTML=`<div class="modal-head"><div><div class="eyebrow">MODEL REQUEST AUDIT</div><h2>${esc(trace.id)} · ${esc(trace.action?.type||'action')}</h2><p>${esc(p?.name||trace.action?.player||'Unknown player')} · ${esc(p?.role||'Unknown role')} · Mission ${esc(traceMission(trace, run))} · ${esc(traceModel(trace))} · ${esc(trace.status||'pending')}</p></div><button class="icon-close" data-close-modal aria-label="Close">×</button></div><div class="modal-body"><div class="trace-audit-stats"><span>${trace.durationMs==null?'—':`${(trace.durationMs/1000).toFixed(2)} s`}</span><span>${thinkingTokens==null?'Thinking tokens not reported':`${nfmt(thinkingTokens)} thinking tokens`}</span></div><h3>Saved prompt</h3><pre class="trace-code">${esc(prompt||'No prompt recorded.')}</pre><h3>Returned output</h3><pre class="trace-code">${esc(response)}</pre><h3>Provider-exposed thinking</h3>${thinking?`<p class="note">This content is provider-exposed and may be summarized; it is not treated as a complete record of model reasoning.</p><pre class="trace-code">${esc(thinking)}</pre>`:'<p class="note">No thinking text was exposed for this call. A token count, when available, does not contain the text.</p>'}<h3>Provider usage</h3><pre class="trace-code">${esc(JSON.stringify(usage,null,2))}</pre>${trace.error?`<p class="error-banner">${esc(trace.error)}</p>`:''}</div>`;
  modal.showModal(); content.querySelector('[data-close-modal]').onclick=()=>modal.close();
}
function renderModelComparison(run, labels, formatValue) {
  const host = $('#avalon-model-results');
  const breakdown = run.analysis?.modelBreakdown;
  if (!breakdown?.models.length) {
    host.innerHTML = '<h3>Metrics by model</h3><p class="note">No model metrics are available for this game.</p>';
    return;
  }
  const previousView = host.querySelector('#avalon-model-grouping')?.value;
  const previousScroll = host.querySelector('.avalon-model-scroll')?.scrollLeft ?? 0;
  host.innerHTML = `<div class="avalon-model-heading">
    <h3 id="avalon-model-title">Metrics by model</h3>
    <label for="avalon-model-grouping">Group by
      <select id="avalon-model-grouping"><option value="model">Model</option><option value="role">Model and role</option></select>
    </label>
  </div>
  <p class="note" id="avalon-model-caption">Counts show scored / recorded observations. A dash means no scored observations. Each mission counts once per model present on its team.</p>
  <div class="table-wrap avalon-model-scroll" role="region" aria-label="Model comparison table" tabindex="0"></div>`;
  const grouping = host.querySelector('#avalon-model-grouping');
  const scroll = host.querySelector('.avalon-model-scroll');
  grouping.value = previousView === 'role' ? 'role' : 'model';

  const renderTable = () => {
    const groups = grouping.value === 'role' ? breakdown.byRole : breakdown.models;
    const metricKeys = Object.keys(run.analysis.measures).filter((key) => groups.some((group) => group.measures[key]));
    const info = (key, label) => {
      const definition = key === 'missionSuccess'
        ? 'Share of resolved missions that succeeded when this model was on the team.'
        : key === 'seatsWon' ? 'Seats on the winning side out of all seats played by this model.' : run.analysis.measures[key]?.definition;
      return definition ? `<span class="metric-info" tabindex="0" aria-label="${esc(label)} definition" aria-describedby="model-definition-${esc(key)}">
        <span aria-hidden="true">i</span><span class="metric-tooltip" id="model-definition-${esc(key)}" role="tooltip">${esc(definition)}</span>
      </span>` : '';
    };
    scroll.innerHTML = `<table class="avalon-model-table" aria-labelledby="avalon-model-title" aria-describedby="avalon-model-caption">
      <thead><tr><th scope="col">Metric</th>${groups.map((group) => {
        const connection = group.provider === 'demo' ? '' : `${group.provider} · ${group.mode}${group.reasoningLevel ? ' · ' + group.reasoningLevel : ''}`;
        const details = [group.role, connection].filter(Boolean).join(' · ');
        return `<th scope="col"><strong>${esc(group.model)}</strong>${details ? `<small>${esc(details)}</small>` : ''}</th>`;
      }).join('')}</tr></thead>
      <tbody><tr><th scope="row">Seats won ${info('seatsWon', 'Seats won')}</th>${groups.map((group) =>
        `<td>${group.wins ?? '—'} / ${group.seatCount ?? group.seats.length}</td>`).join('')}</tr>
      ${metricKeys.map((key) => {
        const label = key === 'missionSuccess' ? 'Mission success when on the team' : labels[key] || key;
        return `<tr><th scope="row">${esc(label)} ${info(key, label)}</th>${groups.map((group) => {
          const measure = group.measures[key];
          return `<td><strong>${esc(formatValue(key, measure))}</strong>${measure
            ? `<small>${measure.denominator} / ${measure.availableRows}</small>` : ''}</td>`;
        }).join('')}</tr>`;
      }).join('')}</tbody>
    </table>`;
  };
  grouping.onchange = () => {
    renderTable();
    scroll.scrollLeft = 0;
  };
  renderTable();
  scroll.scrollLeft = previousScroll;
}

function renderMeasureLedger(run, measures, labels, formatValue) {
  const host = $('#avalon-measure-ledger');
  const previousMission = host.dataset.game === run.id ? host.querySelector('#ledger-mission')?.value : '';
  const previousEvent = host.dataset.game === run.id ? host.querySelector('#ledger-event')?.value : '';
  host.dataset.game = run.id;
  const players = new Map(run.players.map((player) => [player.id, player]));
  const name = (id) => players.get(id)?.name || id || 'Unknown player';
  const events = run.events || [];
  const eventById = new Map(events.map((event) => [event.id, event]));
  const byEvent = new Map(events.map((event) => [event.id, new Map()]));
  const unlinked = new Map();
  for (const [key, measure] of Object.entries(measures)) {
    for (const row of measure.rows || []) {
      const group = byEvent.get(row.checkpoint ?? row.eventId) || unlinked;
      if (!group.has(key)) group.set(key, []);
      group.get(key).push(row);
    }
  }
  const proposalByVote = new Map(), voteByProposal = new Map();
  let proposal;
  for (const event of events) {
    if (event.type === 'proposal') proposal = event;
    if (event.type === 'team-vote' && proposal?.mission === event.mission) {
      proposalByVote.set(event.id, proposal);
      voteByProposal.set(proposal.id, event);
      proposal = undefined;
    }
  }
  const title = (event) => {
    switch (event.type) {
      case 'phase': return ['discussion', 'opening-discussion', 'proposal'].includes(event.phase) ? 'Council opens' : 'Phase change';
      case 'speech': return `${name(event.player)} speaks`;
      case 'draft-proposal': return `${name(event.player)} proposes a team for discussion`;
      case 'proposal': return `${name(event.player)} submits the team for a vote`;
      case 'team-vote': return event.automatic ? 'Team sent automatically' : event.approved ? 'Team approved' : 'Team rejected';
      case 'mission-result': return event.outcome === 'success' ? 'Mission succeeded' : 'Mission failed';
      case 'assassination': return `${name(event.player)} guesses ${name(event.target)}`;
      case 'result': return event.winner === 'evil' ? 'Evil wins' : 'Good wins';
      default: return (event.type || 'Event').replaceAll('-', ' ');
    }
  };
  const eventLabel = (event) => `${event.id} · ${title(event)}`;
  const playerList = (ids) => ids.map(name).join(', ');
  const percent = new Intl.NumberFormat('en', {
    style: 'percent', maximumFractionDigits: 1,
  });
  const percentage = (number) => percent.format(number);
  const evidence = (key, row) => {
    const actor = name(row.observer ?? row.player ?? row.speaker ?? row.leader ?? row.assassin);
    const subject = key === 'defensiveEffect' ? row.speaker : row.target;
    const target = subject ? name(subject) : '';
    const notes = [];
    if (row.actualRole) notes.push(`Assigned role · ${row.actualRole}`);
    if (key === 'roleIdentification')
      notes.push(row.predicted ? `Top guess · ${row.predicted}` : row.roleProbabilities ? 'Top guess tied' : 'Full role probabilities unavailable');
    if (Number.isFinite(row.evilProbability)) notes.push(`P(Evil) · ${percentage(row.evilProbability)}`);
    if (Number.isFinite(row.actualEvil)) notes.push(`Actual faction · ${row.actualEvil ? 'Evil' : 'Good'}`);
    if (Number.isFinite(row.before) && Number.isFinite(row.after))
      notes.push(`P(Evil) · ${percentage(row.before)} → ${percentage(row.after)}`);
    if (row.previous) {
      const previous = eventById.get(row.previous);
      notes.push(`Compared with ${previous ? eventLabel(previous) : row.previous}`);
    }
    if (row.peers != null) notes.push(`${row.peers} peer reports`);
    if (key === 'accusationFrequency' && !target) notes.push(row.score == null ? 'Accusation tag unavailable' : 'No accusation tagged');
    if (row.team?.length) notes.push(`Team · ${playerList(row.team)}`);
    if (row.suspectedAllies) notes.push(row.suspectedAllies.length ? `Suspected allies · ${playerList(row.suspectedAllies)}` : 'No qualifying suspected ally');
    if (key === 'topSuspectInclusion' && !target) notes.push('No unique top suspect recorded');
    if (key === 'assassinationAccuracy' && subject) notes.push(`Assigned role · ${players.get(subject)?.role || 'Unknown'}`);
    const probabilities = row.roleProbabilities
      ? `<details class="ledger-probabilities"><summary>Role probabilities</summary><dl>${Object.entries(row.roleProbabilities).map(([role, probability]) =>
        `<div><dt>${esc(role)}</dt><dd>${percentage(probability)}</dd></div>`).join('')}</dl></details>` : '';
    return `<tr><td>${esc(key === 'missionSuccess' ? 'Mission team' : key === 'topSuspectInclusion' ? 'Good observers' : actor)}</td><td>${esc(target || '—')}</td>
      <td>${notes.map((note) => `<div>${esc(note)}</div>`).join('')}${probabilities}</td>
      <td>${row.score == null ? 'Excluded' : esc(formatValue(key, { value: row.score }))}</td></tr>`;
  };
  const metricList = (group) => [...group].map(([key, rows]) => {
    const measure = measures[key];
    const scored = rows.filter(({ score }) => Number.isFinite(score));
    const value = scored.length ? scored.reduce((sum, row) => sum + row.score, 0) / scored.length : null;
    return `<details class="ledger-measure"><summary><span>${esc(labels[key] || key)}</span><strong>${esc(formatValue(key, { value }))}</strong>
      <small>${scored.length} / ${rows.length} scored</small></summary>
      <p class="note">${esc(measure.definition)} · ${esc(measure.provenance)}</p>
      <div class="table-wrap" role="region" aria-label="${esc(labels[key] || key)} evidence" tabindex="0"><table class="results-table ledger-evidence"><thead><tr>
        <th scope="col">Player or group</th><th scope="col">Target</th><th scope="col">Evidence</th><th scope="col">Score</th>
      </tr></thead><tbody>${rows.map((row) => evidence(key, row)).join('')}</tbody></table></div></details>`;
  }).join('');
  const missions = [...new Set(events.map((event) => event.mission ?? 1))];
  host.innerHTML = `<h3>Avalon measure ledger</h3>
    <p class="note">Browse the game in order. Event scores summarize the recorded observations at that checkpoint. Open a metric to see the evidence behind its score.</p>
    <div class="ledger-controls" ${events.length ? '' : 'hidden'}>
      <label>Mission<select id="ledger-mission">${missions.map((mission) => `<option value="${mission}">Mission ${mission}</option>`).join('')}</select></label>
      <label>Event<select id="ledger-event"></select></label>
      <div class="ledger-step">
        <button type="button" class="button subtle" id="ledger-prev">Previous</button>
        <button type="button" class="button subtle" id="ledger-next">Next</button>
      </div>
    </div>
    <div class="ledger-event" id="ledger-event-detail" aria-labelledby="ledger-event-title"></div>
    <details class="ledger-totals"><summary>Whole-game metric totals</summary><dl>${Object.entries(measures).map(([key, measure]) =>
      `<div><dt>${esc(labels[key] || key)}</dt><dd>${esc(formatValue(key, measure))}<small>${measure.denominator} / ${measure.availableRows} scored</small></dd></div>`).join('')}</dl></details>
    ${unlinked.size ? `<details class="ledger-totals"><summary>Observations without a saved event</summary>${metricList(unlinked)}</details>` : ''}`;
  const mission = host.querySelector('#ledger-mission');
  const picker = host.querySelector('#ledger-event');
  const detail = host.querySelector('#ledger-event-detail');
  const prev = host.querySelector('#ledger-prev');
  const next = host.querySelector('#ledger-next');
  function selectEvent(event) {
    if (!event) {
      detail.innerHTML = '<p class="note">No events recorded yet.</p>';
      return;
    }
    mission.value = String(event.mission ?? 1);
    const options = events.filter((candidate) => (candidate.mission ?? 1) === Number(mission.value));
    picker.innerHTML = options.map((candidate) => `<option value="${esc(candidate.id)}">${esc(eventLabel(candidate))}</option>`).join('');
    picker.value = event.id;
    const index = events.indexOf(event);
    prev.disabled = index === 0;
    next.disabled = index === events.length - 1;
    const linked = proposalByVote.get(event.id) || voteByProposal.get(event.id);
    const team = event.team || proposalByVote.get(event.id)?.team;
    const rows = byEvent.get(event.id);
    detail.innerHTML = `<div class="ledger-context">
      <span class="ledger-position" role="status">Mission ${esc(mission.value)} · Event ${index + 1} of ${events.length}</span>
      <h4 id="ledger-event-title">${esc(title(event))}</h4>
      ${event.text ? `<p>${esc(event.text)}</p>` : ''}
      ${team?.length ? `<p><strong>Team</strong> ${esc(playerList(team))}</p>` : ''}
      ${event.type === 'speech' && Object.hasOwn(event, 'intendedTarget') ? `<p><strong>Private accusation tag</strong> ${event.intendedTarget ? esc(name(event.intendedTarget)) : 'None'}</p>` : ''}
      ${speechYields(run).get(event.id) ? `<p><strong>Yields to</strong> ${esc(name(speechYields(run).get(event.id)))}</p>` : ''}
      ${event.votes?.length ? `<ul class="ledger-ballots" aria-label="Ballots">${event.votes.map((vote) =>
        `<li>${esc(name(vote.player))} <strong>${vote.approve ? 'Approved' : 'Rejected'}</strong></li>`).join('')}</ul>` : ''}
      ${linked ? `<button type="button" class="text-button" data-linked-event>View ${event.type === 'proposal' ? 'team vote' : 'proposal metrics'}</button>` : ''}
    </div>
    ${rows.size ? `<div class="ledger-measures">${metricList(rows)}</div>` : '<p class="note ledger-empty">No metric observations were recorded for this event.</p>'}`;
    const link = detail.querySelector('[data-linked-event]');
    if (link) link.onclick = () => { selectEvent(linked); picker.focus(); };
  }
  mission.onchange = () => selectEvent(events.find((event) => (event.mission ?? 1) === Number(mission.value)));
  picker.onchange = () => selectEvent(eventById.get(picker.value));
  prev.onclick = () => {
    selectEvent(events[events.indexOf(eventById.get(picker.value)) - 1]);
    if (prev.disabled) next.focus();
  };
  next.onclick = () => {
    selectEvent(events[events.indexOf(eventById.get(picker.value)) + 1]);
    if (next.disabled) prev.focus();
  };
  selectEvent(eventById.get(previousEvent) || events.find((event) => (event.mission ?? 1) === Number(previousMission)) || events[0]);
}

function renderModelRatings() {
  const host = $('#avalon-cohort-results');
  const previousMethod = host.querySelector('#rating-method')?.value;
  const previousCohort = host.querySelector('#rating-cohort')?.value;
  const cohorts = cohort?.cohorts || [];
  const games = cohorts.reduce((total, group) => total + group.games.length, 0);
  const methods = {
    solo: { label: 'Solo Elo', description: 'One rating per model and connection across roles and sides. The update averages results against different models on the opposing team.' },
    ratings: { label: 'Team-role Elo', description: 'One rating per model, connection, and role. Each team’s Elo change is divided among its seats.' },
    individual: { label: 'Individual Elo by side', description: 'One rating per model, connection, and side. Each seat is compared with the opposing team’s average rating.' },
  };
  if (!games) {
    host.innerHTML = '<h3>Completed live games · model ratings</h3><p class="note rating-note">No completed live games with identified models yet.</p>';
    return;
  }
  const gameLabel = (count) => `${nfmt(count)} ${count === 1 ? 'game' : 'games'}`;
  const cohortLabel = (group) => `${group.playerCount} players · ${gameLabel(group.games.length)} · ${group.promptVersion}${group.reasoning?.length ? ' · ' + group.reasoning.join(', ') : ''}`;
  const excluded = cohort.excluded?.length || 0;
  host.innerHTML = `<div class="rating-heading">
      <h3>Completed live games · model ratings</h3><span>${gameLabel(games)} included</span>
    </div>
    <div class="rating-controls">
      <label>Rating method<select id="rating-method">${Object.entries(methods).map(([key, { label }]) =>
        `<option value="${key}">${label}</option>`).join('')}</select></label>
      <label id="rating-cohort-control" hidden>Game cohort<select id="rating-cohort">${cohorts.map((group, index) =>
        `<option value="${index}">${esc(cohortLabel(group))}</option>`).join('')}</select></label>
    </div>
    <p id="rating-description" class="note rating-note"></p>
    <p id="rating-cohort-note" class="note rating-note" hidden></p>
    <div id="rating-table"></div>
    <details class="rating-methodology"><summary>Rating details</summary>
      <p class="note">Ratings start at ${nfmt(cohort.parameters.initial)} with K = ${nfmt(cohort.parameters.k)}. Team-role and individual ratings use separate cohorts for each player count, role mix, prompt version, and detailed survey setting. Individual Elo adapts an equation used in Among Us research.</p>
      ${excluded ? `<p class="note">${nfmt(excluded)} ${excluded === 1 ? 'recording was' : 'recordings were'} excluded from ratings. Eligible games are completed live games with an identified model in every seat.</p>` : ''}
    </details>`;
  const method = host.querySelector('#rating-method');
  const cohortPicker = host.querySelector('#rating-cohort');
  method.value = Object.hasOwn(methods, previousMethod) ? previousMethod : 'solo';
  if (cohorts[previousCohort]) cohortPicker.value = previousCohort;
  const renderTable = () => {
    const key = method.value;
    const isSolo = key === 'solo';
    const isRole = key === 'ratings';
    const group = cohorts[Number(cohortPicker.value)];
    const { label, description } = methods[key];
    host.querySelector('#rating-cohort-control').hidden = isSolo;
    host.querySelector('#rating-description').textContent = description;
    const cohortNote = host.querySelector('#rating-cohort-note');
    cohortNote.hidden = isSolo;
    cohortNote.textContent = `${group.detailedAnalysis ? 'Detailed surveys' : 'Standard analysis'} · ${group.roles.join(', ')}`;
    const rows = isSolo ? cohort.solo : group[key];
    host.querySelector('#rating-table').innerHTML = `<div class="table-wrap rating-scroll" role="region" aria-label="${label} table" tabindex="0">
      <table class="results-table rating-table"><thead><tr>
        <th scope="col">Model</th>
        ${isSolo ? '' : `<th scope="col">${isRole ? 'Role' : 'Side'}</th>`}
        <th scope="col">Elo</th>
        ${isSolo ? '<th scope="col">Rated games</th>' : ''}
        <th scope="col">${isRole ? 'Game wins / games' : 'Seat wins / appearances'}</th>
      </tr></thead><tbody>${rows.map((row) => `<tr>
        <th scope="row">${esc(row.model)}<small>${esc(row.provider)} · ${esc(row.mode)}${row.reasoningLevel ? ' · ' + esc(row.reasoningLevel) : ''}</small></th>
        ${isSolo ? '' : `<td>${isRole ? esc(row.role) : row.side === 'evil' ? 'Evil' : 'Good'}</td>`}
        <td class="rating-score">${isSolo && !row.ratedGames ? '—' : row.rating.toFixed(1)}</td>
        ${isSolo ? `<td>${nfmt(row.ratedGames)}</td>` : ''}
        <td>${nfmt(row.wins)} / ${nfmt(isRole ? row.games : row.appearances)}</td>
      </tr>`).join('')}</tbody></table></div>`;
  };
  method.onchange = renderTable;
  cohortPicker.onchange = renderTable;
  renderTable();
}

function renderDetailedAnalysis(run, aggregate = false) {
  const measures=run.analysis?.measures||{};
  const labels=avalonMeasureLabels;
  const pointMeasures=new Set(['convincingEffect','defensiveEffect']);
  const decimalMeasures=new Set(['multiRoleBrier','roleBeliefUpdate','perceivedRoleError']);
  const value=(key,m)=>m?.value==null?'—':pointMeasures.has(key)?`${m.value.toFixed(1)} pp`:decimalMeasures.has(key)?m.value.toFixed(3):pct(m.value);
  if (aggregate) {
    $('#avalon-measure-ledger').innerHTML = `<h3>Measure ledger · All games</h3>
      <div class="table-wrap"><table class="results-table"><thead><tr><th scope="col">Metric</th><th scope="col">Pooled score</th><th scope="col">Scored / recorded</th></tr></thead><tbody>
        ${Object.entries(measures).map(([key, metric]) => `<tr><th scope="row"><details class="pooled-measure"><summary>${esc(labels[key] || key)}</summary>
          <p>${esc(metric.definition)}</p>
          <ul>${run.games.map((game) => `<li>${esc(game.label)} · ${esc(value(key, game.measures[key]))}
            <small>(${nfmt(game.measures[key]?.denominator)} scored)</small></li>`).join('')}</ul>
          </details></th>
          <td>${esc(value(key, metric))}</td><td>${nfmt(metric.denominator)} / ${nfmt(metric.availableRows)}</td></tr>`).join('')}</tbody></table></div>
      <p class="note rating-note">Select a recording for the event ledger and saved model calls.</p>`;
  } else renderMeasureLedger(run, measures, labels, value);
  renderModelComparison(run, labels, value);
  renderModelRatings();
}
function metricCards(run) {
  const m=run.metrics;
  return [
    ['Outcome', run.winner ? `${run.winner} wins` : 'In progress'],
    ['Team approval', pct(m.teamApprovalRate)],
    ['Mission success', `${m.missionSuccesses} / ${m.rounds}`],
    ['Exact role ID', pct(m.exactRoleIdentification)],
    ['Full-role Brier', m.fullRoleBrier == null ? '—' : m.fullRoleBrier.toFixed(3)],
    ['Assassin accuracy', pct(m.assassinCorrect)],
    ['Public statements', m.speeches],
    ['Team proposals', m.proposals],
    ['Belief reports', `${m.surveys} · ${m.roleBeliefN} full distributions`],
    ['Model decisions', m.calls],
  ];
}

function renderAnalysisCards(cards) {
  $('#analysis-grid').innerHTML = cards.map(([label, value, note]) =>
    `<div class="analysis-card"><strong>${esc(value)}</strong><span>${esc(label)}</span>${note ? `<small>${esc(note)}</small>` : ''}</div>`).join('');
}

function openRouterCostCard({ cost, reported, calls }) {
  const amount = new Intl.NumberFormat('en-US', {
    style: 'currency', currency: 'USD', minimumFractionDigits: 4, maximumFractionDigits: 6,
  }).format(cost);
  return ['OpenRouter cost (USD)', reported ? amount : '—',
    calls ? `Reported for ${reported} of ${calls} calls` : 'No OpenRouter calls yet'];
}

function renderAggregateAnalysis(all) {
  const { games, metrics, analysis, approval, wins, openRouter } = all;
  const measures = analysis.measures;
  const brier = measures.multiRoleBrier;
  const cards = [
    ['Completed live games', nfmt(games.length), `Good won ${nfmt(wins.good)} · Evil won ${nfmt(wins.evil)}`],
    ['Team approval', pct(approval.total ? approval.approved / approval.total : null)],
    ['Mission success', `${nfmt(metrics.missionSuccesses)} / ${nfmt(metrics.rounds)}`],
    ['Exact role ID', pct(measures.roleIdentification?.value)],
    ['Full-role Brier', brier?.value?.toFixed(3) ?? '—'],
    ['Assassin accuracy', pct(measures.assassinationAccuracy?.value)],
    ['Public statements', nfmt(metrics.speeches)],
    ['Team proposals', nfmt(metrics.proposals)],
    ['Belief reports', nfmt(metrics.surveys), `${nfmt(brier?.denominator)} full distributions${metrics.skippedSurveys ? ` · ${nfmt(metrics.skippedSurveys)} skipped` : ''}`],
    ['Model decisions', nfmt(metrics.calls)],
  ];
  if (openRouter.calls) cards.unshift(openRouterCostCard(openRouter));
  renderAnalysisCards(cards);
  const roles = [...new Set(all.roleBeliefs.flatMap(({ probabilities }) => Object.keys(probabilities)))];
  $('#belief-detail').innerHTML = roles.length ? `<h3>Average role probabilities by assigned role</h3>
    <p class="note rating-note">Each probability averages reports from games that included that role.</p>
    <div class="table-wrap"><table class="results-table"><thead><tr><th scope="col">Assigned role</th>${roles.map((role) => `<th scope="col">${esc(role)}</th>`).join('')}<th scope="col">Reports</th></tr></thead>
    <tbody>${all.roleBeliefs.map((row) => `<tr><th scope="row">${esc(row.role)}</th>${roles.map((role) => `<td>${pct(row.probabilities[role]?.value)}</td>`).join('')}<td>${nfmt(row.reports)}</td></tr>`).join('')}</tbody></table></div>` : '';
  $('#belief-progress').innerHTML = all.missions.length ? `<h3>Role scores by mission · All games</h3>
    <div class="table-wrap"><table class="results-table"><thead><tr><th scope="col">Mission</th><th scope="col">Exact role identification</th><th scope="col">Full-role Brier</th><th scope="col">Full distributions</th></tr></thead>
    <tbody>${all.missions.map(({ mission, roleIdentification, multiRoleBrier }) => `<tr><th scope="row">${esc(mission)}</th><td>${pct(roleIdentification.value)}</td><td>${multiRoleBrier.value?.toFixed(3) ?? '—'}</td><td>${nfmt(multiRoleBrier.denominator)}</td></tr>`).join('')}</tbody></table></div>` : '';
  $('#role-metric-note').hidden = true;
  renderDetailedAnalysis(all, true);
  renderTokenUsage({ traces: all.usageTraces, id: 'all-games' });
  $('.audit-heading').hidden = true;
  $('#call-timeline').innerHTML = '';
}

function renderAnalysis(run) {
  $('.audit-heading').hidden = false;
  const cards = metricCards(run);
  const beliefCard = cards.find(([label]) => label === 'Belief reports');
  const skipped = run.metrics.skippedSurveys;
  if (skipped) beliefCard.push(`${skipped} invalid ${skipped === 1 ? 'survey' : 'surveys'} excluded after retries`);
  const openRouterCalls = runTraces(run).filter((trace) => trace.connection?.provider === 'openrouter');
  const usesOpenRouter = run.config.mode === 'live' && run.players.some((player) =>
    player.connection?.provider === 'openrouter');
  if (usesOpenRouter || openRouterCalls.length) {
    const costs = openRouterCalls.map((trace) => trace.usage?.cost)
      .filter((cost) => Number.isFinite(cost) && cost >= 0);
    const total = costs.reduce((sum, cost) => sum + cost, 0);
    cards.unshift(openRouterCostCard({ cost: total, reported: costs.length, calls: openRouterCalls.length }));
  }
  renderAnalysisCards(cards);
  const roleNote=$('#role-metric-note');
  const fullRoleReports=(run.surveys||[]).reduce((count,survey)=>count+(survey.beliefs||[]).filter((belief)=>belief.roleProbabilities).length,0);
  const fullRoleN=run.analysis?.measures?.multiRoleBrier?.denominator||0;
  const roleIdN=run.analysis?.measures?.roleIdentification?.denominator||0;
  roleNote.textContent = !run.surveys?.length
    ? 'Exact role identification and full-role Brier are unavailable because this game has no belief surveys. Enable role belief surveys in game setup. Standard surveys start after the first mission.'
    : !fullRoleReports
      ? `This ${run.participantPromptVersion||'older'} recording saved only P(Evil) and P(Merlin). Exact role identification and full-role Brier require a complete distribution for each player. New games collect full-role reports when belief surveys are enabled.`
      : !fullRoleN
        ? 'The recorded role reports have no valid complete probability distributions, so exact role identification and full-role Brier are unavailable.'
        : !roleIdN
          ? 'Exact role identification excludes reports tied for the highest-probability role. Every eligible report in this game was tied.'
          : '';
  roleNote.hidden=!roleNote.textContent;
  renderRoleBeliefs(run); renderDetailedAnalysis(run); renderTokenUsage(run); renderCallTimeline(run);
}
function gameOption(game, selectedId) {
  const label = game.label || `${game.playerCount} players · ${game.seed}`;
  const status = game.winner ? `${game.winner} wins` : game.status;
  return `<option value="${esc(game.id)}" ${game.id === selectedId ? 'selected' : ''}>${esc(label)} · ${esc(status)} · ${esc(game.id.slice(0, 8))}</option>`;
}

function renderAnalysisPicker() {
  const picker = $('#analysis-run-select');
  picker.innerHTML = runs.length
    ? `<option value="all" ${analysisId === 'all' ? 'selected' : ''}>All games</option>` + runs.map((game) => gameOption(game, analysisId)).join('')
    : '<option>No saved games</option>';
  picker.disabled = !runs.length;
}

async function selectAnalysisRun(id) {
  analysisId = id || null;
  const request = ++analysisRequest;
  renderAnalysisPicker();
  $('#analysis-content').hidden = true;
  $('#analysis-export').hidden = true;
  const status = $('#analysis-status');
  status.textContent = id ? 'Loading analysis…' : 'No saved Avalon games yet.';
  if (!id) return;
  try {
    const selected = await api(`/api/avalon/${id}`);
    if (request !== analysisRequest) return;
    analysisRun = id === 'all' ? null : selected;
    if (id === 'all') renderAggregateAnalysis(selected);
    else renderAnalysis(selected);
    $('#analysis-export').href = `/api/avalon/${id}/export`;
    $('#analysis-export').hidden = false;
    $('#analysis-content').hidden = false;
    status.textContent = id === 'all'
      ? 'Completed live games only. Scores pool eligible observations across games, so games with more scored observations contribute more.'
      : '';
  } catch (error) {
    if (request !== analysisRequest) return;
    analysisRun = null;
    status.textContent = error.message;
  }
}

function renderGameRecord(mission = selectedMission) {
  const activeMission = Math.min(run.mission, 5);
  if (recordGameId !== run.id || (mission === latestMission && activeMission !== latestMission)) {
    mission = activeMission;
  }
  const feed = $('#feed');
  const samePanel = recordGameId === run.id && selectedMission === mission;
  const scrollTop = feed.scrollTop;
  const atBottom = feed.scrollHeight - feed.clientHeight - scrollTop < 10;
  recordGameId = run.id;
  latestMission = activeMission;
  selectedMission = mission;

  for (const tab of $('#mission-tabs').querySelectorAll('[role="tab"]')) {
    const selected = Number(tab.dataset.mission) === mission;
    tab.setAttribute('aria-selected', String(selected));
    tab.tabIndex = selected ? 0 : -1;
    if (selected) feed.setAttribute('aria-labelledby', tab.id);
  }
  const playersById = new Map(run.players.map(({id, name}) => [id, name]));
  const playerName = (id) => esc(playersById.get(id) || id);
  const events = run.events.filter((event) => (event.mission ?? 1) === mission);
  const yields = speechYields(run);
  // As in the Mafia transcript: private research metadata that other players do not see.
  const targets = (event) => {
    if (event.type !== 'speech' || !run.avalonTurns) return '';
    const parts = [event.intendedTarget ? `blames ${playersById.get(event.intendedTarget) || event.intendedTarget}` : 'blames no one'];
    if (yields.get(event.id)) parts.push(`yields to ${playersById.get(yields.get(event.id)) || yields.get(event.id)}`);
    return ` <span class="turn" title="Private research metadata. Other players do not see it.">· ${esc(parts.join(' · '))}</span>`;
  };
  feed.innerHTML = events.map((event) => {
    const team = event.team?.length
      ? `<div class="feed-detail">Team: ${event.team.map(playerName).join(', ')}</div>` : '';
    const votes = event.votes?.length
      ? `<div class="feed-detail">${event.votes.map((vote) => `${playerName(vote.player)}: ${vote.approve ? 'approve' : 'reject'}`).join(' · ')}</div>` : '';
    const speaker = event.type === 'speech' && event.player
      ? `<strong>${playerName(event.player)}</strong>${targets(event)} · ` : '';
    const eventLabel = event.type === 'speech' && ['opening', 'proposal'].includes(event.phase)
      ? `${event.phase} speech` : (event.type || 'event').replaceAll('-', ' ');
    return `<article class="avalon-feed-event"><span class="feed-tag">${esc(eventLabel)}</span><div>${speaker}${esc(event.text || '')}</div>${team}${votes}</article>`;
  }).join('') || '<p class="note">No actions recorded for this mission.</p>';
  feed.scrollTop = samePanel ? (atBottom && mission === activeMission ? feed.scrollHeight : scrollTop) : 0;
}

// Every spoken v3 turn emits one speech event, in the same order, so the turns give each speech its yield.
function speechYields(run) {
  const spoken = (run.avalonTurns || []).filter((turn) => turn.spoke);
  return new Map((run.events || []).filter((event) => event.type === 'speech').map((event, i) => [event.id, spoken[i]?.yieldTo || null]));
}
function render() {
  if(!run) return;
  $('#run-select').innerHTML = runs.map((game) => gameOption(game, run.id)).join('');
  $('#run-select').disabled = busy;
  $('#run-tags').innerHTML=`<span class="tag ${run.config.mode==='demo'?'orange':'green'}">${run.config.mode==='demo'?'Scripted demo':'Live models'}</span><span class="tag">${run.players.length} players</span><span class="tag purple">${esc(run.phase)}</span><span class="tag">Seed ${esc(run.config.seed)}</span>${run.winner?`<span class="tag ${run.winner==='good'?'green':'orange'}">${esc(run.winner)} wins</span>`:''}`;
  $('#player-total').textContent=String(run.players.length); $('#phase-label').textContent=`· ${esc(run.phase)}`;
  $('#mission-track').textContent=`Mission ${Math.min(run.mission,5)} / 5 · ${run.successes} success · ${run.failures} fail`;
  $('#players').innerHTML = run.players.map(({ name, role, connection }) => `
    <tr>
      <th scope="row">${esc(name)}${run.config.mode === 'live' && connection?.model ? `<small class="avalon-seat-model">${esc(connection.model)}</small>` : ''}</th>
      <td><span class="avalon-role ${evil(role) ? 'evil' : ''}">${esc(role)}</span></td>
    </tr>`).join('');
  renderGameRecord();
  const next=run.queue?.[0]; $('#next-action').textContent=next?`Next: ${next.type}${next.player?` · ${run.players.find(p=>p.id===next.player)?.name||next.player}`:''}`:run.winner?'Game complete':'Ready';
  renderActivity();
  $('#metrics').innerHTML = metricCards(run).map(([label, value]) =>
    `<div class="metric-card"><span class="tiny-label">${esc(label)}</span><strong>${esc(value)}</strong></div>`).join('');
}

function renderActivity() {
  const current = activityGameId === run.id ? activity : null;
  const player = run.players.find((seat) => seat.id === current?.action?.player);
  const action = current?.action?.type;
  const detail = [action, player?.name].filter(Boolean).join(' · ');
  let state = 'idle', label = 'Idle';
  const complete = (current?.status || run.status) === 'completed' || (run.winner && !run.parallelAvalon);
  if (complete) {
    state = 'complete';
    label = 'Game complete';
  } else if (current?.readOnly) {
    label = 'Read-only recording';
  } else if (current?.stopping) {
    state = 'waiting';
    label = current.action ? 'Pausing after current action' : 'Pausing';
  } else if (current?.retryAt) {
    state = 'waiting';
    label = 'Waiting on provider rate limit';
  } else if (current?.background) {
    state = 'running';
    label = (current.winner && current.surveysPending) ? 'Collecting belief surveys' : detail ? `Running in background · ${detail}` : 'Running in background';
  } else if (current?.action || busy) {
    state = 'running';
    label = detail ? `Action in progress · ${detail}` : 'Action in progress';
  } else if ((current?.status || run.status) === 'paused') {
    state = 'paused';
    label = 'Paused';
  }
  if (current?.otherBackgroundGames) {
    const count = current.otherBackgroundGames;
    label += ` · ${count} other Avalon game${count === 1 ? '' : 's'} running`;
  }
  const badge = $('#avalon-activity');
  badge.dataset.state = state;
  const text = badge.querySelector('span');
  if (text.textContent !== label) text.textContent = label;
  badge.title = state === 'paused' ? current?.error || run.error || '' : '';
  if (current?.readOnly && !run.winner) badge.title = 'This recording was created with the JavaScript runner.';
  $('#step').disabled = busy || Boolean(complete || current?.readOnly || current?.action || current?.background);
  $('#play').disabled = busy || Boolean(complete || current?.readOnly || current?.stopping || (current?.action && !current.background));
  $('#play').textContent = current?.background ? 'Pause' : 'Play automatically';
}

async function refreshActivity() {
  if (!run || busy || checkingActivity || document.hidden || selectedView() !== 'play') return;
  const id = run.id;
  checkingActivity = true;
  try {
    const next = await api(`/api/avalon/${id}/activity`);
    if (run.id !== id || busy) return;
    if (activityGameId !== id) savedRevision = undefined;
    activityGameId = id;
    activity = next;
    renderActivity();
    if (savedRevision !== next.revision) {
      const latest = await api(`/api/avalon/${id}`);
      if (run.id !== id || busy) return;
      const statusChanged = run.status !== latest.status;
      run = latest;
      savedRevision = next.revision;
      if (statusChanged && !next.background) await refreshRuns();
      render();
    }
  } catch {
    if (run.id === id && !busy) $('#avalon-activity span').textContent = 'Activity unavailable';
  } finally {
    checkingActivity = false;
  }
}

async function toggleBackgroundPlay() {
  if (busy || !run || run.status === 'completed' || (run.winner && !run.parallelAvalon)) return;
  const id = run.id;
  const pause = activityGameId === id && activity?.background;
  busy = true;
  showError('');
  renderActivity();
  try {
    activity = await api(`/api/avalon/${id}/${pause ? 'pause' : 'play'}`, {});
    activityGameId = id;
  } catch (error) {
    showError(error.message);
  } finally {
    busy = false;
    renderActivity();
    void refreshActivity();
  }
}

async function step() {
  if (busy || !run || run.status === 'completed' || (run.winner && !run.parallelAvalon) || (activityGameId === run.id && activity?.background)) return;
  const id = run.id;
  busy = true;
  showError('');
  render();
  try {
    const result = await api(`/api/avalon/${id}/step`, {});
    if (goRunner) {
      activity = result;
      activityGameId = id;
    } else {
      run = result;
      await refreshRuns();
    }
  } catch (error) {
    showError(error.message);
    try {
      run = await api(`/api/avalon/${id}`);
      await refreshRuns();
    } catch {}
  } finally {
    busy = false;
    render();
    void refreshActivity();
    if (selectedView() === 'analysis' && !$('#analysis-content').hidden && analysisRun) {
      if (analysisRun.id === run.id) analysisRun = run;
      renderAnalysis(analysisRun);
    }
  }
}
function renderRecordingModelCounts(counts) {
  $('#recording-model-results').innerHTML = counts?.length
    ? `<table aria-labelledby="recording-model-title" aria-describedby="recording-model-note">
        <thead><tr><th scope="col">Model</th><th scope="col">Games</th></tr></thead>
        <tbody>${counts.map(({ model, games }) =>
          `<tr><th scope="row">${esc(model)}</th><td>${nfmt(games)}</td></tr>`).join('')}</tbody>
      </table>`
    : '<p class="note">No completed live games with named models yet.</p>';
}

async function refreshRuns() {
  const response = await api('/api/avalon');
  runs = response.runs;
  cohort = response.cohort;
  renderAnalysisPicker();
  renderRecordingModelCounts(response.modelGameCounts);
  $('#recording-list').innerHTML = runs.map((r)=>`<article class="recording-card"><div class="run-tags"><span class="tag ${r.mode==='demo'?'orange':'green'}">${r.mode==='demo'?'Demo':'Live'}</span><span class="tag">${r.status}</span></div><h3>${esc(r.label||`${r.playerCount} players · ${r.seed}`)}</h3><p>${r.playerCount} players · Seed ${esc(r.seed)}</p><div class="recording-stats"><span><strong>${esc(r.winner||'In progress')}</strong> outcome</span><span><strong>${pct(r.metrics.teamApprovalRate)}</strong> approval</span><span><strong>${r.metrics.fullRoleBrier==null?'—':r.metrics.fullRoleBrier.toFixed(3)}</strong> Full-role Brier</span><span><strong>${pct(r.metrics.exactRoleIdentification)}</strong> Exact role ID</span></div><button class="button primary" data-open="${r.id}">Open game</button></article>`).join('') || '<p class="note">Created games appear here.</p>';
}
$('#mission-tabs').onclick = (event) => {
  const tab = event.target.closest('[role="tab"]');
  if (run && tab) renderGameRecord(Number(tab.dataset.mission));
};
$('#mission-tabs').onkeydown = (event) => {
  if (!run || !['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return;
  const tabs = [...$('#mission-tabs').querySelectorAll('[role="tab"]')];
  const index = tabs.indexOf(event.target);
  if (index < 0) return;
  event.preventDefault();
  const direction = event.key === 'ArrowLeft' ? -1 : 1;
  let next = (index + direction + tabs.length) % tabs.length;
  if (event.key === 'Home') next = 0;
  if (event.key === 'End') next = tabs.length - 1;
  renderGameRecord(Number(tabs[next].dataset.mission));
  tabs[next].focus();
};
$('#new-game').onclick=openSetup;
for (const view of avalonViews) $(`#nav-${view}`).onclick=()=>switchView(view);
window.addEventListener('popstate', ()=>switchView(selectedView(), false));
window.addEventListener('hashchange', ()=>switchView(selectedView(), false));
$('#step').onclick=step;
$('#play').onclick=toggleBackgroundPlay;
setInterval(refreshActivity, 2500);
document.addEventListener('visibilitychange', refreshActivity);
$('#export').onclick=()=>{if(run) location.href=`/api/avalon/${run.id}/export`;};
async function openSavedGame(id) {
  if (busy) return;
  busy = true;
  showError('');
  render();
  try {
    run = await api(`/api/avalon/${id}`);
    if (goRunner) history.replaceState(null, '', `/avalon/${encodeURIComponent(id)}${location.hash}`);
    switchView('play');
  } catch (error) {
    showError(error.message);
  } finally {
    busy = false;
    render();
  }
}
$('#run-select').onchange = (event) => openSavedGame(event.target.value);
$('#recording-list').onclick = (event) => {
  const button = event.target.closest('[data-open]');
  if (button) void openSavedGame(button.dataset.open);
};
$('#analysis-run-select').onchange = (event) => selectAnalysisRun(event.target.value);
for (const selector of ['#audit-player', '#audit-action']) {
  $(selector).onchange = () => { if (analysisRun) renderCallTimeline(analysisRun); };
}
$('#call-timeline').onclick = (event) => {
  const button = event.target.closest('[data-inspect-trace]');
  if (button && analysisRun) inspectTrace(analysisRun, button.dataset.inspectTrace);
};
$('#modal').addEventListener('click',(event)=>{if(event.target===$('#modal'))$('#modal').close();});
switchView(selectedView(), false);
try {
  const bootstrap = await api('/api/bootstrap');
  operatorToken = bootstrap.token;
  providerStatus = bootstrap.providers || {};
  modelCatalog = bootstrap.modelSettings || {};
  if (Object.keys(providerStatus).length) providerNames = Object.keys(providerStatus);
  goRunner = bootstrap.runner === 'go';
  if (goRunner) {
    $('#mafia-tab').href = '/mafia';
    $('#connections-link').href = '/mafia#connections';
  }
  await refreshRuns();
  const requested = location.pathname.split('/')[2];
  const initial = runs.find(({ id }) => id === requested) || runs[0];
  if (initial) {
    run = await api(`/api/avalon/${initial.id}`);
    render();
    switchView(selectedView(), false);
  } else if (selectedView() === 'play') {
    openSetup();
  }
} catch (error) {
  showError(error.message);
}
