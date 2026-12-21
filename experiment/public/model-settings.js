export function modelSettingsFor(providers, catalog, provider, model) {
  return provider === 'openrouter' ? catalog[model] : providers[provider]?.modelSettings;
}

export function showModelSettings(container, settings) {
  const effort = settings?.reasoningLevel || 'default';
  container.textContent = `Reasoning ${effort} · output cap ${(settings?.maxOutputTokens || 4096).toLocaleString()} · temperature ${settings?.supportsTemperature ? 'supported' : 'omitted'}`;
}
