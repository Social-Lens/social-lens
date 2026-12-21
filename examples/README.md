# Example Configurations (`examples/`)

Ready-to-edit JSON manifests for connecting any OpenAI-compatible model endpoint to the Go Social Lens server and `scripts/run_games.py`.

## `models.example.json` (`-local-models`)

Pass this manifest to the Go server from `server/` via `-local-models ../examples/models.example.json` (or `SOCIAL_LENS_LOCAL_MODELS=...`). It demonstrates three common endpoint setups:

1. **`openai-direct` (OpenAI direct HTTPS):** Uses `apiKeyEnv: "OPENAI_API_KEY"`, `reasoningParameter: "reasoning_effort"`, and `outputTokenParameter: "max_completion_tokens"`.
2. **`my-local-vllm` (Local vLLM / SGLang):** Connects to `http://127.0.0.1:8000/v1` with `reasoningParameter: "chat_template_kwargs"` and higher concurrency.
3. **`custom-gateway` (Custom OpenAI-compatible gateway):** Sets `"structuredOutput": false` as a fallback for gateways or models that do not support `response_format: json_schema`.

> Note: Non-loopback endpoints with `apiKeyEnv` must use `https://`.

## `pool.example.json` (`scripts/run_games.py run --pool`)

Seat-pool configuration pitting a custom local model (`my-local-vllm` / `my-org/custom-llm`) against OpenAI direct and OpenRouter opponents. Each model sets an explicit `maxOutputTokens` budget (`8192`–`16384`) so reasoning models do not truncate structured JSON outputs.

```bash
python3 scripts/run_games.py run \
  --game both \
  --count 5 \
  --pool examples/pool.example.json \
  --wait
```
