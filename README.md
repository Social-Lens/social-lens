# Social Lens

**Paper:** [arXiv:2612.38043](https://arxiv.org/abs/2612.38043) · **Project page:** [https://social-lens.github.io/](https://social-lens.github.io/) · **Dataset (Release 0.0.1):** [GitHub Releases](https://github.com/Social-Lens/social-lens/releases/tag/0.0.1)

**Social Lens** is an open-source social deduction benchmark and replay environment for evaluating language models in mixed-model **Mafia** (default 9 players) and **Avalon** (default 5-player AvalonBench setup, configurable 5–10 players) games. Players converse through urgency-poll discussions with direct yielding, record private frozen-context belief surveys after every information event, and are scored across a three-level behavioral hierarchy covering outcome, individual social reasoning, and group dynamics.

[60-Second Demo](#prerequisites--60-second-offline-demo) · [1. Connect Models](#step-1--connect-your-llm--chosen-opponents) · [2. Start Server](#step-2--start-the-go-server) · [3. Run Games](#step-3--simulate-mafia--avalon-games) · [4. Evaluate](#step-4--evaluate-your-llm) · [Reproduce Paper](#reproducing-the-papers-200-game-benchmark-release-001) · [AI Agent API](#ai-agent-quickstart--deterministic-http-api-contract) · [Citation](#citation)

```mermaid
flowchart LR
  A["1. Connect LLMs<br/>OpenRouter key or<br/>examples/models.example.json"] --> B["2. Start Go Server<br/>server/cmd/sociallens<br/>(:4175 + Browser UI)"]
  B --> C["3. Simulate Games<br/>scripts/run_games.py<br/>Mafia 9p & Avalon 5p"]
  C --> D["4. Recorded Data<br/>&lt;id&gt;.json + &lt;id&gt;.calls.jsonl<br/>(events + frozen surveys)"]
  D --> E["5. Evaluate<br/>analysis/ (Python 3-level stats,<br/>checks, target audit & figures)"]
```

---

## Prerequisites & 60-Second Offline Demo

- **Go 1.22+** — game server and simulation engine (`server/`).
- **Python 3.9+** — `scripts/run_games.py` and the full `analysis/` pipeline use the Python standard library only. Optional `numpy` and `matplotlib` accelerate bootstrapping, match the paper's exact bootstrap RNG, and render figures (`pip install -r analysis/requirements.txt`).
- **Node.js 22+** — optional offline Mafia scorer (`experiment/scripts/go-mafia-metrics.mjs`) and browser-metric parity tests (`experiment/`).
- **Model access (live runs only)** — an OpenRouter API key and/or any OpenAI-compatible HTTP endpoint (OpenAI direct, vLLM, SGLang, Ollama, LiteLLM, or custom gateway).

Verify your setup in under a minute at **zero cost** using scripted demo responses:

1. **Clone the repository:**

   ```sh
   git clone https://github.com/Social-Lens/social-lens.git
   cd social-lens
   ```

2. **Start the Go server** (run from `server/` so relative asset paths resolve):

   ```sh
   cd server
   go run ./cmd/sociallens -data ../experiment/data/demo
   ```

3. **Run one scripted Mafia game and one scripted Avalon game** in a second terminal from the repository root:

   ```sh
   python3 scripts/run_games.py run --game both --demo --wait
   ```

4. **Score the demo games (optional end-to-end pipeline check):**

   ```sh
   python3 analysis/build_dataset.py --data-dir experiment/data/demo --out /tmp/demo-dataset --include-demo
   python3 analysis/run.py --data /tmp/demo-dataset --out /tmp/demo-out --boot 200 --no-cache
   ```

5. **Inspect transcripts, private role surveys, and metrics in your browser:**
   - Mafia UI: `http://127.0.0.1:4175`
   - Avalon UI: `http://127.0.0.1:4175/avalon`

---

## Step 1 — Connect Your LLM & Chosen Opponents

Every model request uses the **OpenAI Chat Completions** protocol (`POST <baseUrl>/chat/completions`) with strict structured outputs (`response_format` of type `json_schema`). Native Anthropic Messages, Google `generateContent`, Bedrock, and Vertex transports are not called directly—route those models through **OpenRouter** or an OpenAI-compatible proxy such as **LiteLLM**. For local HuggingFace/PyTorch weights, serve them with **vLLM**, **SGLang**, **Ollama**, or any local HTTP wrapper implementing `/v1/chat/completions`. If a server or gateway cannot enforce `json_schema`, set `"structuredOutput": false` in its manifest entry (the prompt still requests a single JSON object, though schema enforcement is disabled).

### Option A: OpenRouter

1. Export your API key before starting the Go server:

   ```sh
   export OPENROUTER_API_KEY="sk-or-..."
   ```

2. Reference any OpenRouter model ID with `"provider": "openrouter"` (or `openrouter:<vendor/model>` in `scripts/run_games.py --models`).

> **Caution — `maxOutputTokens` default is `4096` for unlisted models:** Known benchmark models in [`server/cmd/sociallens/model_settings.go`](server/cmd/sociallens/model_settings.go) inherit tuned caps, but any other model defaults to `4096` output tokens, `reasoningLevel: "default"`, and `supportsTemperature: false`. For reasoning models, `4096` tokens will truncate replies and pause the game after retries. Always pass `--max-output-tokens 32768` (or `16384`) to `scripts/run_games.py`, or set `maxOutputTokens` on each seat or manifest entry. If an OpenRouter model returns HTTP 404 because no upstream provider supports strict `json_schema`, configure it in `-local-models` with `"baseUrl": "https://openrouter.ai/api/v1"`, `"apiKeyEnv": "OPENROUTER_API_KEY"`, a custom `provider` name (not `"openrouter"`), and `"structuredOutput": false`.

### Option B: OpenAI Direct, Local vLLM/SGLang/Ollama, or Any OpenAI-Compatible Endpoint

Create a JSON manifest (or edit [`examples/models.example.json`](examples/models.example.json); see [`examples/README.md`](examples/README.md) for more templates) and export any referenced `apiKeyEnv` variables **before** starting the Go server:

```json
{
  "servers": [
    {
      "provider": "openai-direct",
      "model": "o4-mini",
      "baseUrl": "https://api.openai.com/v1",
      "apiKeyEnv": "OPENAI_API_KEY",
      "reasoningParameter": "reasoning_effort",
      "reasoningLevel": "low",
      "outputTokenParameter": "max_completion_tokens",
      "maxOutputTokens": 16384,
      "supportsTemperature": false
    },
    {
      "provider": "my-local-vllm",
      "model": "my-org/custom-llm",
      "baseUrl": "http://127.0.0.1:8000/v1",
      "maxOutputTokens": 16384,
      "concurrency": 8,
      "burst": 8
    }
  ]
}
```

> **One `provider` per `model`:** Each manifest entry binds one unique `provider` name to one `model` string. To evaluate two different models on the same OpenAI-compatible host (for example, `gpt-4o` and `o4-mini` on `https://api.openai.com/v1`), add two entries in `servers` with distinct `provider` names (such as `openai-gpt4o` and `openai-o4mini`).
>
> **Ollama / LiteLLM tip:** For Ollama, use `"baseUrl": "http://127.0.0.1:11434/v1"` without `apiKeyEnv` and omit `reasoningLevel` (or leave `"default"`) so vLLM `chat_template_kwargs` are not sent. For Ollama or LiteLLM routes that reject strict `json_schema`, add `"structuredOutput": false`.

| Manifest field | Meaning |
| --- | --- |
| `provider` | Unique name for this connection (must **not** be `"openrouter"`). |
| `model` | Exact model identifier expected by the server (e.g. vLLM `--served-model-name`). Seats must use the same string. |
| `baseUrl` / `baseUrls` | API root ending in `/v1`. Use `baseUrls` (array) to round-robin games across multiple replicas while pinning each game to one server for prefix-cache reuse. |
| `apiKeyEnv` | Environment variable holding the bearer token. Non-loopback URLs with `apiKeyEnv` **must** use `https://`. |
| `headers` | Optional non-secret extra HTTP headers. |
| `reasoningLevel` | `default`, `none`, `minimal`, `low`, `medium`, `high`, `xhigh`, or `max`. `default` omits reasoning parameters. |
| `reasoningParameter` | Wire format for `reasoningLevel`: `chat_template_kwargs` (default, vLLM), `reasoning_effort` (OpenAI), or `reasoning`. |
| `maxOutputTokens` | Maximum completion tokens per call (recommend `16384`–`65536` for reasoning models). |
| `outputTokenParameter` | Token-cap field name: omit for `max_tokens`, or set `"max_completion_tokens"` for OpenAI reasoning models. |
| `temperature`, `supportsTemperature` | Sampling temperature and whether the endpoint accepts it. If you set `temperature` on a seat, `supportsTemperature` must be `true`. |
| `structuredOutput` | Set `false` if the endpoint does not support `response_format: {type: "json_schema"}`. |
| `concurrency`, `burst` | Per-backend in-flight slots (`fill`) and extra gameplay-only slots (`burst`). Defaults come from `-model-inflight` (`3`) and `-model-burst` (`4`). |
| `extraBody` | Extra top-level JSON fields merged into every request body (e.g. `{"top_p": 0.95}`). |
| `timeoutMs` | Per-request timeout in milliseconds (default `180000`). |

### Verify Ready Providers

After starting the Go server (Step 2), verify every expected provider shows `ready`:

```sh
python3 scripts/run_games.py bootstrap
```

---

## Step 2 — Start the Go Server

Always start the server from the `server/` directory so default relative paths (`../experiment/public`, `../experiment/prompts/`) resolve cleanly. Git ignores `experiment/data/`, keeping your recordings out of commits.

```sh
cd server
go run ./cmd/sociallens \
  -data ../experiment/data/my-eval \
  -local-models ../examples/models.example.json
```

Omit `-local-models` if all models run on OpenRouter.

| Flag | Default | Purpose |
| --- | --- | --- |
| `-listen` | `127.0.0.1:4175` | Loopback-only `host:port` bind address. |
| `-data` | `../experiment/data/go-avalon-runs` | Directory where `<id>.json` and `<id>.calls.jsonl` are saved. |
| `-local-models` | `$SOCIAL_LENS_LOCAL_MODELS` (fallback `$SOCIAL_SIM_LOCAL_MODELS`) | Path to a local / OpenAI-compatible server manifest JSON. |
| `-bundles` | `""` | Optional read-only directory of extra Avalon `.json`/`.json.gz` recordings to display in the UI. |
| `-parallel-games` | `10` | Maximum concurrent games in active gameplay (`1`–`256`). |
| `-model-inflight` | `3` | Default per-backend `fill` limit (`1`–`512`); surveys fill up to this cap. |
| `-model-burst` | `4` | Default per-backend extra `burst` slots (`0`–`512`) reserved for gameplay. |
| `-surveys-after-gameplay` | `false` | Defer each game's survey requests until gameplay reaches a winner. |
| `-openrouter-batch-surveys` | `false` | Route OpenRouter surveys through OpenRouter's Batch API (~50% lower cost; journaled in `openrouter-batches.jsonl` for restart recovery). |
| `-hold-openrouter-surveys` | `false` | Hold OpenRouter survey dispatch until released via `scripts/run_games.py release-surveys` or `POST /api/surveys/release`. |

---

## Step 3 — Simulate Mafia & Avalon Games

> **Cost & request-volume notice:** Live games issue many requests because every player completes a frozen private belief survey after each information event. In the paper's 200-game benchmark, a 9-player Mafia game averaged ~975 model calls and a 5-player Avalon game averaged ~665 calls (each game has a safety `callLimit` of `4000`, adjustable via `--call-limit`). To cut OpenRouter survey spend roughly in half, start the server with `-openrouter-batch-surveys`. For zero-cost gameplay-only smoke tests, pass `--demo` (or `--no-surveys` for live gameplay without belief surveys).

**How games, seating, and sample sizes work:**

- **Default rules (matching the paper):** 9-player Mafia (2 Mafia, 1 Detective, 1 Doctor, 5 Villagers; 3 turns/day, 500-word cap, simultaneous half-alive vote) and 5-player Avalon (1 Merlin, 2 Loyal Servants, 1 Assassin, 1 Minion; urgency-poll discussion per proposal). Model identities are hidden behind random first names drawn per seed from a 15-name pool.
- **Any pool size (`1..N` models):** `scripts/run_games.py` uses `each-model-once-v2` seating with `--use` defaulting to `min(len(models), playerCount)`. Every drawn model receives at least one seat, any remaining seats are drawn uniformly with replacement, and roles/names are shuffled independently by seed—so you can pit **1 custom LLM head-to-head against 1 opponent** (`--models custom,opponent`) or seat a 5–7 model mixed table.
- **Recommended `--count`:** `1` for smoke tests, `10–20` per game for quick directional comparisons, and `50–100` per game for tight 95% bootstrap confidence intervals (the paper ran 100 Mafia + 100 Avalon games across 7 models).
- **Checkpoint recovery:** Every completed step is saved to `<id>.json`. If a game pauses due to a transient rate limit or outage, resume it from its last checkpoint with `POST /api/<game>/<id>/play` (or **Play** in the browser UI) without re-billing finished turns or surveys.

### Via CLI (`scripts/run_games.py`)

Run from the repository root while the Go server is running on `http://127.0.0.1:4175` (override with `--base`, `SOCIAL_LENS_URL`, or `PORT`):

1. **Inline head-to-head pool (`--models`):** Pit your custom model against chosen opponents across both Mafia and Avalon:

   ```sh
   python3 scripts/run_games.py run \
     --game both \
     --count 5 \
     --models my-local-vllm:my-org/custom-llm,openai-direct:o4-mini,openrouter:anthropic/claude-sonnet-4,openrouter:google/gemini-2.5-flash \
     --max-output-tokens 32768 \
     --seed-prefix my-eval \
     --wait
   ```

2. **Seat-pool JSON file (`--pool`):** Edit [`examples/pool.example.json`](examples/pool.example.json) for per-model reasoning levels or token caps:

   ```sh
   python3 scripts/run_games.py run \
     --game both \
     --count 5 \
     --pool examples/pool.example.json \
     --wait
   ```

3. **Exact seat assignments (`--assignments`):** Supply a JSON file mapping `p1`..`pN` to `{provider, model, mode: "api", ...}` objects when you need fixed seat-to-model placement:

   ```sh
   python3 scripts/run_games.py run \
     --game avalon \
     --count 3 \
     --assignments my-assignments.json \
     --wait
   ```

4. **Monitor progress, inspect failures, and export Avalon aggregates:**

   ```sh
   # Check game progress, pending surveys, and per-backend scheduler utilization
   python3 scripts/run_games.py status --game both --errors

   # Optional: export GET /api/avalon/all aggregate JSON
   python3 scripts/run_games.py export-avalon --out avalon-all.json
   ```

Run `python3 scripts/run_games.py run --help` for all options (`--use`, `--players` [Avalon 5–10], `--start-index`, `--reasoning-level`, `--temperature`, `--call-limit`, `--no-play`, `--json`).

### Via Browser UI

Open `http://127.0.0.1:4175` for **Mafia** and `http://127.0.0.1:4175/avalon` for **Avalon**. You can step/play/pause games, inspect full day/mission transcripts with private `intendedTarget` and yield chains, inspect per-checkpoint belief trajectories, click **Inspect** in the model-call timeline to read full prompts and raw JSON responses, and export self-contained JSON files. *(Note: for unlisted reasoning models on OpenRouter, create games via `scripts/run_games.py --max-output-tokens 32768` or `-local-models` rather than the browser form so they do not inherit the 4,096-token default.)*

---

## Step 4 — Evaluate Your LLM

Convert your Go `-data` folder into normalized JSONL tables and compute the complete three-level statistical suite (pure Python 3.9+ stdlib; works automatically on any custom model IDs and any game count—Mafia-only, Avalon-only, or combined):

```sh
# 1. Build derived/*.jsonl from raw Go recordings (add --include-demo for demo smoke tests)
python3 analysis/build_dataset.py \
  --data-dir experiment/data/my-eval \
  --out my-eval-dataset

# 2. Compute all metrics, 95% game-level bootstrap CIs, BH FDR q-values, Elo, quality, and METRICS.md
python3 analysis/run.py \
  --data my-eval-dataset \
  --out my-eval-out

# 3. Optional: covariate checks & game descriptives (Tables S1-S2 / Sec. 6.3)
python3 analysis/export_checks.py \
  --data my-eval-dataset \
  --out my-eval-out

# 4. Optional: stratified intendedTarget validation sampler (Tables S12-S13)
python3 analysis/target_audit.py sample \
  --data my-eval-dataset \
  --out my-eval-out/target_audit

# 5. Optional: generate behavioral profile and belief-dynamics figures (requires matplotlib)
python3 analysis/figures.py \
  --out my-eval-out \
  --dest my-eval-figs
```

Pass `--boot 200 --no-cache` to `analysis/run.py` for quick exploratory runs (default `--boot 10000`; install optional `numpy` via `pip install -r analysis/requirements.txt` for fast vectorized bootstrapping). Key outputs in `my-eval-out/` include `all_metrics.csv`, `METRICS.md`, `cells.csv`, `vs_rest.csv`, `pairs.csv`, `summary.csv`, `crossgame.csv`, `elo.csv`, `quality.csv`, and `export_checks.csv`.

For a single-command offline score of Mafia recordings only (Node.js 22+, zero npm install):

```sh
node experiment/scripts/go-mafia-metrics.mjs experiment/data/my-eval
```

**Three-level behavioral metric hierarchy** (see [`analysis/hierarchy.py`](analysis/hierarchy.py) and [`analysis/README.md`](analysis/README.md)):

| Level | Axes | Representative Metrics |
| --- | --- | --- |
| **1. Outcome** | Winning & Ratings | Side-specific win rates (Town/Mafia, Good/Evil), win rate above role baseline, side-centered Team Elo, and head-to-head Solo Elo. |
| **2. Individual** (6 axes) | Reading others, Persuasion, Accusation & defense, Concealment, Deception, Consistency | Role-reading AUC & Brier, target vote move & target belief shift, false-accusation susceptibility, accusation accuracy & defense drop, relative suspicion / Merlin exposure & perceived-role gap, deception success & strategic deception, intention following & belief-action alignment. |
| **3. Group** (2 axes) | Belief dynamics, Cooperation | True/false accusation belief spread, convergence AUC, kill-vote & team-vote coordination, mission fail coordination. |
| **Diagnostics** | Biases & Quality | Spotlight/self-view bias, in-group bias, abstention & speech length, call counts, `>500w` retries, truncations, declined turns, output tokens, latency, and cost; paired game-level 95% bootstrap CIs, Benjamini–Hochberg `q`-values, and Spearman–Brown split-half reliability. |

**Reading `METRICS.md` and `all_metrics.csv`:**

- **Game as the unit of analysis:** `value` is the mean of per-game scores (preventing long games from dominating); `pooled` is the observation-weighted ratio (used for seat-level win rates). `ci_low` and `ci_high` give the 95% game-level bootstrap confidence interval.
- **Chance baselines & multiple-testing correction:** `chance` and `p_chance` test each model against random play or a within-game control (e.g., `0.5` for role-reading AUC; non-accused players for target move and deception success). With 2+ models, `mean_of_other_models`, `q_table_2` (headline family), and `q_all_tests` (full hierarchy) report Benjamini–Hochberg FDR-adjusted comparisons against the unweighted mean of the other models.
- **Ranking stability (`split_half_reliability`):** Spearman–Brown split-half correlation of model rankings across random game halves (needs 3+ models and multiple games). Treat full rankings cautiously on metrics with low reliability even when a single outlier passes significance.
- **Uninformed observers & observational target metrics:** Belief metrics score only uninformed players (Villagers in Mafia; Loyal Servants in Avalon). Target-dependent metrics (`Target vote move`, `Target belief shift`, `Follows false accusation`, `Deception success`) are observational post-speech movements keyed on the private `intendedTarget` field recorded during each speech call.

### Reproducing the Paper's 200-Game Benchmark (Release `0.0.1`)

All benchmark data and reference tables are published on [GitHub Release `0.0.1`](https://github.com/Social-Lens/social-lens/releases/tag/0.0.1):

| Release Asset | Contents |
| --- | --- |
| `all_metrics.csv` | Standalone pre-computed 878-row CSV of every metric across all 7 models (inspect without running Python). |
| `model_settings.csv`, `intelligence_index.csv` | Exact model checkpoints, quantization, reasoning settings, and Artificial Analysis v5.0.1 entries (Table 2 & Supplement Table S3). |
| `social-sim-dataset-0.0.1-derived.tar.zst` (~23 MiB) | Normalized `derived/*.jsonl` tables (`games`, `players`, `events` with `intendedTarget`, `surveys`, `calls` metadata/token index). **Sufficient on its own** for `run.py`, `export_checks.py`, `attribution.py`, `biases.py`, `seat_level.py`, and `figures.py`. |
| `social-sim-dataset-0.0.1-target-audit.tar.zst` (~161 KiB) | Stratified 280-speech blind `intendedTarget` audit rubric, blind/key/coded CSVs, and reference outputs (Supplement Tables S12–S13). |
| `social-sim-dataset-0.0.1-raw-mafia.tar.zst` (~54 MiB) & `raw-avalon.tar.zst` (~24 MiB) | Full raw Go recordings (`raw/<game>/<id>.json`) and raw per-game call logs (`raw/<game>/<id>.calls.jsonl`) containing **all 163,980 full prompts and raw JSON answers**. |
| `SHA256SUMS-archives.txt` | SHA-256 checksums for all `.tar.zst` archives. |

> **Full prompts vs. derived call index:** `derived/calls.jsonl` stores call metadata, status, retries/fallbacks, token usage, and character counts (used for `quality.csv` / Table S11). Full prompt strings and raw JSON replies live in `raw/mafia/<id>.calls.jsonl` and `raw/avalon/<id>.calls.jsonl` inside the two `raw-*.tar.zst` archives.

```sh
# Optional: install numpy (matches the paper's exact bootstrap RNG) + matplotlib (for figures)
pip install -r analysis/requirements.txt

# Optional: verify checksums (or filter to archives you downloaded, e.g. grep derived SHA256SUMS-archives.txt | shasum -a 256 -c -)
shasum -a 256 -c SHA256SUMS-archives.txt

# Unpack derived tables (+ target-audit for Tables S12-S13; unpack raw-* if you want raw prompts or local UI replay)
zstd -dc social-sim-dataset-0.0.1-derived.tar.zst | tar -xf -
zstd -dc social-sim-dataset-0.0.1-target-audit.tar.zst | tar -xf -
# zstd -dc social-sim-dataset-0.0.1-raw-mafia.tar.zst | tar -xf -
# zstd -dc social-sim-dataset-0.0.1-raw-avalon.tar.zst | tar -xf -

# 1. Table 2, Supplement Tables S4-S11, all_metrics.csv, quality.csv, and METRICS.md
python3 analysis/run.py --data social-sim-dataset-0.0.1 --out analysis/out

# 2. Supplement Tables S1-S2, Sec. 6.3 Day-1 covariate regression, and game descriptives
python3 analysis/export_checks.py --data social-sim-dataset-0.0.1 --out analysis/out

# 3. Supplement Tables S12-S13 (blind intendedTarget audit & metric recomputation)
python3 analysis/target_audit.py score \
  --data social-sim-dataset-0.0.1 \
  --key social-sim-dataset-0.0.1/target_audit/sample_280_key.csv \
  --audit social-sim-dataset-0.0.1/target_audit/sample_280_with_llm_audit.csv \
  --out analysis/out

# 4. Group attribution, name/seat biases, seat-level checks, updated METRICS.md, and Figs. 2-3
python3 analysis/attribution.py --out analysis/out
python3 analysis/biases.py --data social-sim-dataset-0.0.1 --out analysis/out
python3 analysis/seat_level.py --data social-sim-dataset-0.0.1 --out analysis/out
python3 analysis/report.py --out analysis/out
python3 analysis/figures.py --out analysis/out --dest analysis/out/figures
```

**Inspecting the 200 raw paper games locally in the browser UI:** Unpack `raw-mafia.tar.zst` or `raw-avalon.tar.zst` and point `-data` at the game directory (no API keys required):

```sh
cd server
# Inspect all 100 Mafia games at http://127.0.0.1:4175
go run ./cmd/sociallens -data /path/to/social-sim-dataset-0.0.1/raw/mafia

# Or inspect all 100 Avalon games at http://127.0.0.1:4175/avalon
go run ./cmd/sociallens -data /path/to/social-sim-dataset-0.0.1/raw/avalon
```

---

## AI Agent Quickstart & Deterministic HTTP API Contract

Autonomous coding or evaluation agents can run the entire simulate-and-evaluate loop non-interactively using structured JSON outputs.

### End-to-End Non-Interactive Shell Workflow

```sh
set -euo pipefail
DATA_DIR="$(pwd)/experiment/data/agent-eval"

# 1. Start Go Social Lens server in background
(cd server && exec go run ./cmd/sociallens \
  -listen 127.0.0.1:4175 \
  -data "$DATA_DIR" \
  -local-models ../examples/models.example.json) > /tmp/sociallens-server.log 2>&1 &
SERVER_PID=$!
trap 'kill "$SERVER_PID" 2>/dev/null || true' EXIT

# 2. Wait for readiness and verify providers (JSON output)
for _ in $(seq 1 30); do
  python3 scripts/run_games.py bootstrap --json > /tmp/bootstrap.json 2>/dev/null && break
  sleep 1
done

# 3. Create, play, and block until BOTH gameplay and surveys complete
#    (Every provider in --pool must be ready; replace --pool with --models openrouter:... or --demo for single-provider runs)
python3 scripts/run_games.py run \
  --game both \
  --count 3 \
  --pool examples/pool.example.json \
  --wait \
  --json > /tmp/run-summary.json

# 4. Build normalized dataset and compute full 3-level metrics
python3 analysis/build_dataset.py --data-dir "$DATA_DIR" --out /tmp/agent-dataset
python3 analysis/run.py --data /tmp/agent-dataset --out /tmp/agent-results --boot 1000
```

### Deterministic HTTP API Reference

Base URL: `http://127.0.0.1:4175` (loopback `Host` header required). Every `POST` requires header `X-Observatory-Token: <token>` obtained from `GET /api/bootstrap`. `<game>` is `mafia` or `avalon`.

| Method | Path | Auth | Request Body | Status | Key Response Fields |
| --- | --- | --- | --- | --- | --- |
| `GET` | `/api/bootstrap` | No | — | `200` | `token`, `providers` (`{<name>: {apiReady, defaultModel, modelSettings}}`), `modelSettings`, `runner` |
| `GET` | `/api/<game>` | No | — | `200` | `runs` (list of `{id, game, status, winner, background, config}`) |
| `POST` | `/api/<game>` | Yes | Game creation config (`mode`, `seed`, `seatPool` or `assignments`, ...) | `201` | Created game object with `id` |
| `POST` | `/api/batches/play` | Yes | `{"runIds": ["<id>", ...]}` (`1`–`2000` IDs; may mix games) | `202` | `{"runIds": [...]}` |
| `POST` | `/api/<game>/batches/play` | Yes | `{"runIds": ["<id>", ...]}` (single game type) | `202` | `{"runIds": [...]}` |
| `GET` | `/api/<game>/<id>/activity` | No | — | `200` | `status`, `winner`, `error`, `background`, `surveysPending`, `callCount`, `revision`, `action` |
| `POST` | `/api/<game>/<id>/<cmd>` | Yes | Empty (`<cmd>` is `play`, `step`, or `pause`) | `200` | Same fields as `/activity` |
| `GET` | `/api/<game>/<id>` | No | — | `200` | Full game state plus `analysis` |
| `GET` | `/api/<game>/<id>/export` | No | — | `200` | Self-contained export (`run`, `analysis`, and `callLog` for Mafia) |
| `GET` | `/api/<game>/<id>/calls/<call>` | No | — | `200` | Single raw call record (prompt, raw reply, usage, timing, error) |
| `GET` | `/api/avalon/all` | No | — | `200` | Pooled Avalon scores across completed live games |
| `GET` | `/api/scheduler` | No | — | `200` | `backends`, `surveysAfterGameplay`, `openRouterSurveysHeld`, `openrouterBatches` |
| `POST` | `/api/surveys/release` | Yes | `{}` or `{"models": [...], "runIds": [...]}` | `200` | `released`, `models`, `runIds`, `started` |
| `POST` | `/api/surveys/hold` | Yes | `{}` | `200` | `{"held": true}` |

### Exact `seatPool` vs. `assignments` Schemas

A `POST /api/<game>` payload may supply **`seatPool` OR `assignments` — never both**. Every seat connection object **must** include `"mode": "api"`.

```json
// Option 1: seatPool (draws `use` distinct models; every drawn model gets >= 1 seat)
{
  "mode": "live",
  "seed": "eval-1",
  "seatPool": {
    "use": 3,
    "models": [
      { "provider": "my-local-vllm", "model": "my-org/custom-llm", "mode": "api", "maxOutputTokens": 16384 },
      { "provider": "openai-direct", "model": "o4-mini", "mode": "api", "reasoningLevel": "low", "maxOutputTokens": 16384 },
      { "provider": "openrouter", "model": "anthropic/claude-sonnet-4", "mode": "api", "maxOutputTokens": 16384 }
    ]
  }
}
```

```json
// Option 2: assignments (keys MUST be "p1".."pN", e.g. p1..p5 for 5p Avalon or p1..p9 for 9p Mafia)
{
  "mode": "live",
  "seed": "eval-1",
  "assignments": {
    "p1": { "provider": "my-local-vllm", "model": "my-org/custom-llm", "mode": "api", "maxOutputTokens": 16384 },
    "p2": { "provider": "openai-direct", "model": "o4-mini", "mode": "api", "maxOutputTokens": 16384 },
    "p3": { "provider": "openai-direct", "model": "o4-mini", "mode": "api", "maxOutputTokens": 16384 },
    "p4": { "provider": "openrouter", "model": "anthropic/claude-sonnet-4", "mode": "api", "maxOutputTokens": 16384 },
    "p5": { "provider": "openrouter", "model": "anthropic/claude-sonnet-4", "mode": "api", "maxOutputTokens": 16384 }
  }
}
```

Additional game-creation fields: `label`, `callLimit` (default `4000`), Mafia `roleCounts` (default `{"mafia": 2, "detective": 1, "doctor": 1, "villager": 5}`), `dayVoteThreshold` (`"half-alive"` or `"plurality"`), `allowVoteAbstention`, `allowSelfVoting`; Avalon `playerCount` (`5`–`10`, default `5`), `roles`, `beliefSurveys` (`false` disables surveys).

### Exact Completion & Failure Conditions

Poll `GET /api/<game>/<id>/activity`:

- **Complete:** `status == "completed" && !background && !surveysPending`.
  - **NEVER** stop polling when `winner != ""` alone—background frozen surveys continue after a winner is decided.
- **Paused / Failed:** `!background && status != "completed"` (inspect `error`; resume from checkpoint with `POST /api/<game>/<id>/play` once transient provider issues clear).

### Agent Pitfalls Checklist

1. **Token rotation & loopback host:** `X-Observatory-Token` rotates on every server restart; always re-fetch `GET /api/bootstrap`. Requests with a non-loopback `Host` header receive `403`.
2. **Working directory:** Start `go run ./cmd/sociallens` from `server/` (or explicitly pass `-public`, `-rules`, `-mafia-rules`).
3. **`maxOutputTokens: 4096` trap:** Unlisted models default to 4,096 tokens; explicitly set `maxOutputTokens` (`16384`–`32768`+) for reasoning models.
4. **Temperature validation:** Setting `temperature` without `"supportsTemperature": true` returns HTTP `400`.
5. **HTTPS requirement for `apiKeyEnv`:** Any non-loopback `baseUrl` / `baseUrls` entry that sets `apiKeyEnv` must use `https://`.
6. **Reserved provider name:** Manifest entries in `-local-models` must never use `"provider": "openrouter"`.
7. **Unstructured fallback:** If a custom model/gateway rejects `response_format: json_schema`, set `"structuredOutput": false` in its manifest entry.
8. **One `provider` per `model` in `-local-models`:** Each manifest entry binds one `provider` key to one `model` ID. Duplicate `provider` keys overwrite earlier entries—use distinct `provider` names when testing multiple models on the same OpenAI-compatible host.
9. **Demo & incomplete filtering in `analysis/build_dataset.py`:** `build_dataset.py` skips `mode: "demo"` and incomplete games by default so smoke tests do not pollute live evaluations. Pass `--include-demo` only when verifying the pipeline on `--demo` recordings.

### Saved File Layout (`-data` Directory)

Each game writes two files:

- `<id>.json` — Complete game state (`formatVersion: 2`): config, seed, roles, events, votes, night actions, frozen survey snapshots & answers, winner, and call index entries. Sufficient on its own for resume and metric computation.
- `<id>.calls.jsonl` — Append-only JSONL log of every raw model request (full prompt, raw response, token usage, timing, and errors).

---

## Repository Map, Rules & Tests

| Path | Contents |
| --- | --- |
| [`server/`](server/README.md) | Go 1.22+ Social Lens simulation server (`cmd/sociallens`), rules engine, HTTP API, request scheduler, OpenRouter batcher, and 53 Go unit tests. |
| [`scripts/`](scripts/run_games.py) | `run_games.py` — zero-dependency Python CLI for bootstrapping, launching Mafia/Avalon batches, waiting for survey completion, and exporting Avalon aggregates. |
| [`analysis/`](analysis/README.md) | Complete three-level Python statistical evaluation pipeline (`build_dataset.py`, `run.py`, `export_checks.py`, `target_audit.py`, `attribution.py`, `biases.py`, `seat_level.py`, `figures.py`, `all_metrics.py`, `report.py`). |
| [`examples/`](examples/README.md) | Ready-to-edit [`models.example.json`](examples/models.example.json) and [`pool.example.json`](examples/pool.example.json) manifests. |
| `experiment/` | Required server runtime assets: browser UI (`public/`), game rules templates ([`game-rules.md`](experiment/prompts/game-rules.md), [`avalon-rules.md`](experiment/prompts/avalon-rules.md)), [`avalon-metrics.md`](experiment/docs/avalon-metrics.md), and offline Mafia scorer (`scripts/go-mafia-metrics.mjs`). |
| [`.github/workflows/test.yml`](.github/workflows/test.yml) | Offline CI matrix across Linux and Windows (Go, Node, and Python test suites). |

### Running All Offline Tests Locally

All tests use scripted fixtures and mocks—no API keys or network calls are required:

```sh
# 1. Go server & scheduler tests
(cd server && go test ./...)

# 2. Experiment browser-metric parity tests
npm --prefix experiment test

# 3. Analysis & CLI runner Python tests + syntax check
python3 -m unittest discover -s analysis -p "test_*.py" -v
python3 -m unittest discover -s scripts -p "test_*.py" -v
python3 -m compileall -q analysis scripts
```

See [`CONTRIBUTING.md`](CONTRIBUTING.md) for writing guidelines, prompt versioning rules, code formatting, and pre-commit checks.

---

## License

- **Code, rules, and prompts:** Licensed under the [Apache License 2.0](LICENSE) (`Apache-2.0`).
- **Benchmark dataset (Release `0.0.1`):** Licensed under the [Open Data Commons Attribution License v1.0](DATA_LICENSE) (`ODC-By-1.0`). Individual model-generated outputs inside the dataset remain subject to the respective terms of service and/or model licenses of their original model providers.

---

## Citation

If you use Social Lens, the benchmark dataset, or the evaluation suite in your research, please cite:

```bibtex
@inproceedings{patil2027sociallens,
  title         = {Social Lens: Simulating and Benchmarking the Social Behavior
                   of Language Models in Social Deduction Games},
  author        = {Patil, Rishabh and Sarode, Nitesh and Uplavikar, Pritish
                   and Chakrawar, Shubham},
  booktitle     = {Social Simulation with LLMs Workshop (Social Sim '27) at AAAI-27},
  year          = {2027},
  eprint        = {2612.38043},
  archivePrefix = {arXiv},
  primaryClass  = {cs.MA},
  url           = {https://arxiv.org/abs/2612.38043}
}
```

## Acknowledgments

We thank Crusoe for providing the compute (one AMD Instinct™ MI355X - 8 GPU VM) used for some of the open-weight model experiments. The views and findings in this paper are solely those of the authors and do not necessarily reflect those of Crusoe.
