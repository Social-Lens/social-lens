# Social Lens Analysis Pipeline

Statistical evaluation suite for Social Lens Mafia and Avalon games. Works out-of-the-box on any custom LLM names, any model count (`1..N`), and Mafia-only, Avalon-only, or combined Go server runs—while reproducing the paper's exact 7-model benchmark tables when run on `social-sim-dataset-0.0.1`.

## Dependencies

- **Core pipeline (`build_dataset.py`, `run.py`, `report.py`, `all_metrics.py`, `attribution.py`, `biases.py`, `seat_level.py`, `export_checks.py`, `target_audit.py`, `test_pipeline.py`)**: Pure Python 3.9+ standard library (zero required third-party packages).
- **Optional acceleration (`numpy>=1.24`)**: Vectorizes bootstrap resampling and matches the paper's exact `np.random.default_rng` RNG for Release `0.0.1` CIs.
- **Figures (`figures.py`)**: Requires `matplotlib>=3.7`.

Install optional packages with:

```bash
pip install -r analysis/requirements.txt
```

## 1. Evaluate Your Own Go Engine Runs

Convert raw Go `-data` recordings (`<id>.json` + optional `<id>.calls.jsonl`, or single-file JSON with embedded calls) into derived JSONL tables, then run the statistical pipeline:

```bash
# Step 1: Build derived/*.jsonl from a combined Go -data directory
python3 analysis/build_dataset.py --data-dir ./my-go-data --out ./my-dataset

# Or from separate Mafia and Avalon directories (add --include-demo for offline demo smoke tests)
python3 analysis/build_dataset.py --mafia-dir ./mafia-runs --avalon-dir ./avalon-runs --out ./my-dataset

# Step 2: Run the full metric & statistical suite (writes CSVs, all_metrics.csv, and METRICS.md)
python3 analysis/run.py --data ./my-dataset --out ./my-results

# Step 3 (optional): Generate profile and belief-dynamics figures (requires matplotlib)
python3 analysis/figures.py --out ./my-results --dest ./my-results/figures
```

Use `--boot 200 --no-cache` for fast exploratory iterations (default is `--boot 10000`).

## 2. Reproduce the Paper Benchmark (`social-sim-dataset-0.0.1`)

Download `social-sim-dataset-0.0.1-derived.tar.zst` (~23 MiB, sufficient on its own for all statistical tables and figures) and optionally `social-sim-dataset-0.0.1-target-audit.tar.zst` (280-speech blind audit for Supplement Tables S12–S13) from [GitHub Release `0.0.1`](https://github.com/Social-Lens/social-lens/releases/tag/0.0.1). Install `pip install -r analysis/requirements.txt` for exact `numpy` bootstrap RNG reproducibility and `matplotlib` figure rendering:

```bash
zstd -dc social-sim-dataset-0.0.1-derived.tar.zst | tar -xf -
zstd -dc social-sim-dataset-0.0.1-target-audit.tar.zst | tar -xf -

# Main Table 2, Supplement Tables S4-S11, all_metrics.csv, and METRICS.md
python3 analysis/run.py --data social-sim-dataset-0.0.1 --out analysis/out

# Supplement Tables S1-S2, Section 6.3 Day-1 covariate check, and game descriptives
python3 analysis/export_checks.py --data social-sim-dataset-0.0.1 --out analysis/out

# Supplement Tables S12-S13: blind intendedTarget audit & metric recomputation
python3 analysis/target_audit.py score \
  --data social-sim-dataset-0.0.1 \
  --key social-sim-dataset-0.0.1/target_audit/sample_280_key.csv \
  --audit social-sim-dataset-0.0.1/target_audit/sample_280_with_llm_audit.csv \
  --out analysis/out

# Secondary group attribution, name/seat biases, seat-level regressions, report & Figs. 2-3
python3 analysis/attribution.py --out analysis/out
python3 analysis/biases.py --data social-sim-dataset-0.0.1 --out analysis/out
python3 analysis/seat_level.py --data social-sim-dataset-0.0.1 --out analysis/out
python3 analysis/report.py --out analysis/out
python3 analysis/figures.py --out analysis/out --dest analysis/out/figures
```

To draw a stratified blind `intendedTarget` audit sample on your own simulated games, run:

```bash
python3 analysis/target_audit.py sample --data ./my-dataset --out ./my-results/target_audit
```

## Outputs (`--out`)

| File | Description |
|---|---|
| `cells.csv` | Per `(game, metric, label, model)` mean over games, pooled value, chance/baseline, bootstrap 95% CI, `p_chance`, game count, observation count, and seed halves. |
| `vs_rest.csv` | Each model vs. unweighted mean of the other models (paired game bootstrap), with Benjamini–Hochberg `q` (full hierarchy) and `q_headline` (Table 2). |
| `pairs.csv` | Pairwise model comparisons with `q` and `q_headline`. |
| `summary.csv` | Hierarchy metadata, omnibus permutation `p_models`, and Spearman–Brown split-half ranking `reliability`. |
| `crossgame.csv` | Cross-game Spearman rank agreement between Mafia and Avalon (exact permutation for `N <= 8` models; deterministic seeded Monte Carlo for `N > 8`). |
| `elo.csv` | Side-centered Team Elo and head-to-head Solo Elo averaged over random game orders. |
| `quality.csv` | Operational telemetry per model (Supplement Table S11): call counts, `>500w` retries, truncations, declined turns, invalid rates, vote fallbacks, tokens, latency, and cost. |
| `export_checks.csv` | Mafia-adjusted Town win rates (Table S2), Day-1 convergence covariate check (Sec. 6.3), decided-vote switch & crossed Listener × Speaker LPM (Table S1), and game descriptives. |
| `intended_target_audit.csv` | Per-model blind `intendedTarget` agreement rates and error breakdown (Supplement Table S12). |
| `intended_target_recompute.csv` | Target-dependent metrics recomputed on full, unmentioned-dropped, exact-match, and blind-coded speeches (Supplement Table S13). |
| `all_metrics.csv` | Flat Table-2-style export combining every hierarchy metric, CIs, baselines, and BH-adjusted q-values across all models. |
| `METRICS.md` | Human-readable Markdown report summarizing all tables (re-running `report.py` appends `attribution.csv` and `biases.csv`). |

## Verification

Run the zero-dependency end-to-end test suite:

```bash
python3 -m unittest discover -s analysis -p "test_*.py" -v
```
