#!/usr/bin/env python3
"""Unified, model-agnostic CLI for running and monitoring Social Lens games.

Talks to the Go Social Lens HTTP API (default http://127.0.0.1:4175;
override with --base, SOCIAL_LENS_URL, or PORT). Pure Python 3 standard library.

Examples:
  # Check server health and ready providers
  python3 scripts/run_games.py bootstrap

  # 0-cost scripted dry-run (Mafia + Avalon) and wait for completion
  python3 scripts/run_games.py run --game both --count 1 --demo --wait

  # Run 5 Mafia + 5 Avalon games from a seat-pool JSON and wait for completion
  python3 scripts/run_games.py run --game both --count 5 --pool examples/pool.example.json --wait

  # Run quick ad-hoc models without a pool file
  python3 scripts/run_games.py run --game avalon --count 2 \\
      --models my-local-vllm:my-org/custom-llm,openrouter:openai/gpt-4o,openrouter:anthropic/claude-sonnet-4 \\
      --max-output-tokens 16384 --wait

  # Inspect status of both Mafia and Avalon runs + scheduler utilization
  python3 scripts/run_games.py status --game both --errors

  # Export Avalon aggregate metrics from GET /api/avalon/all
  python3 scripts/run_games.py export-avalon --out avalon-all.json
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any

DEFAULT_PLAYERS = {"mafia": 9, "avalon": 5}
VALID_REASONING_LEVELS = ("default", "none", "minimal", "low", "medium", "high", "xhigh", "max")


def default_base_url() -> str:
    env_url = os.environ.get("SOCIAL_LENS_URL")
    if env_url:
        return env_url.rstrip("/")
    port = os.environ.get("PORT", "4175")
    return f"http://127.0.0.1:{port}"


class ApiError(RuntimeError):
    """Raised when the observatory server returns an HTTP or transport error."""


def api_get(base: str, path: str, timeout: float = 30.0) -> Any:
    url = base.rstrip("/") + path
    try:
        with urllib.request.urlopen(url, timeout=timeout) as resp:
            return json.load(resp)
    except urllib.error.HTTPError as exc:
        body = exc.read().decode("utf-8", errors="replace")[:400]
        raise ApiError(f"GET {path} failed ({exc.code}): {body}") from exc
    except urllib.error.URLError as exc:
        raise ApiError(f"GET {path} failed ({exc.reason}); is the Go server running at {base}?") from exc


def api_post(base: str, path: str, body: dict[str, Any], token: str, timeout: float = 60.0) -> Any:
    url = base.rstrip("/") + path
    data = json.dumps(body).encode("utf-8")
    req = urllib.request.Request(
        url,
        data=data,
        method="POST",
        headers={
            "Content-Type": "application/json",
            "X-Observatory-Token": token,
        },
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return json.load(resp)
    except urllib.error.HTTPError as exc:
        err_body = exc.read().decode("utf-8", errors="replace")[:400]
        raise ApiError(f"POST {path} failed ({exc.code}): {err_body}") from exc
    except urllib.error.URLError as exc:
        raise ApiError(f"POST {path} failed ({exc.reason}); is the Go server running at {base}?") from exc


def parse_model_spec(spec: str) -> dict[str, Any]:
    """Parse a single model spec into a Go observatory connection object.

    Accepted formats:
      - 'openrouter:openai/gpt-4o' -> provider='openrouter', model='openai/gpt-4o'
      - 'my-local:llama-3' -> provider='my-local', model='llama-3'
      - 'my-local:org/model-v1' -> provider='my-local', model='org/model-v1'
      - 'openai/gpt-4o' -> provider='openrouter', model='openai/gpt-4o'
      - 'thinkingmachines/inkling-2-small:free' -> provider='openrouter', model='thinkingmachines/inkling-2-small:free'
    """
    raw = spec.strip()
    if not raw:
        raise ValueError("Empty model specification")
    if ":" in raw:
        left, right = raw.split(":", 1)
        if "/" in left:
            # Tag on an OpenRouter model ID (e.g. org/model:free)
            provider, model = "openrouter", raw
        else:
            provider, model = left.strip(), right.strip()
            if not provider or not model:
                raise ValueError(f"Invalid model spec {spec!r}; expected provider:model or openrouter model ID")
    else:
        provider, model = "openrouter", raw
    return {"provider": provider, "model": model, "mode": "api"}


def parse_models_csv(raw: str) -> list[dict[str, Any]]:
    specs = [s.strip() for s in raw.split(",") if s.strip()]
    if not specs:
        raise ValueError("--models must contain at least one model spec")
    return [parse_model_spec(s) for s in specs]


def load_pool_file(path: str | Path) -> tuple[list[dict[str, Any]], int | None]:
    """Load a seat-pool JSON file: either {"models": [...], "use": K} or [...]."""
    data = json.loads(Path(path).read_text(encoding="utf-8"))
    if isinstance(data, list):
        models = data
        use = None
    elif isinstance(data, dict) and isinstance(data.get("models"), list):
        models = data["models"]
        use = data.get("use")
    else:
        raise ValueError(f"{path}: expected JSON list of connections or object with 'models' list")
    if not models:
        raise ValueError(f"{path}: pool contains no models")
    normalized: list[dict[str, Any]] = []
    for entry in models:
        if isinstance(entry, str):
            normalized.append(parse_model_spec(entry))
        elif isinstance(entry, dict):
            item = dict(entry)
            if not item.get("provider") or not item.get("model"):
                raise ValueError(f"{path}: every model entry requires 'provider' and 'model': {entry!r}")
            item.setdefault("mode", "api")
            normalized.append(item)
        else:
            raise ValueError(f"{path}: unsupported model entry: {entry!r}")
    if use is not None and (not isinstance(use, int) or use < 1):
        raise ValueError(f"{path}: 'use' must be a positive integer, got {use!r}")
    return normalized, use


def load_assignments_file(path: str | Path) -> dict[str, dict[str, Any]]:
    """Load an explicit seat-assignments JSON file: {"p1": {...}, ...} or {"assignments": {...}}."""
    data = json.loads(Path(path).read_text(encoding="utf-8"))
    if isinstance(data, dict) and isinstance(data.get("assignments"), dict):
        raw = data["assignments"]
    elif isinstance(data, dict):
        raw = data
    else:
        raise ValueError(f"{path}: expected JSON object mapping seat IDs (p1..pN) to connections")
    if not raw:
        raise ValueError(f"{path}: assignments map is empty")
    out: dict[str, dict[str, Any]] = {}
    for seat, conn in raw.items():
        if not isinstance(conn, dict) or not conn.get("provider") or not conn.get("model"):
            raise ValueError(f"{path}: seat {seat!r} must have 'provider' and 'model'")
        item = dict(conn)
        item.setdefault("mode", "api")
        out[seat] = item
    return out


def apply_connection_overrides(
    conn: dict[str, Any],
    *,
    max_output_tokens: int | None = None,
    reasoning_level: str | None = None,
    temperature: float | None = None,
) -> dict[str, Any]:
    out = dict(conn)
    if max_output_tokens is not None:
        out["maxOutputTokens"] = max_output_tokens
    if reasoning_level is not None:
        out["reasoningLevel"] = reasoning_level
    if temperature is not None:
        out["temperature"] = temperature
        out["supportsTemperature"] = True
    return out


def build_game_payload(
    game_kind: str,
    *,
    seed: str,
    label: str,
    demo: bool = False,
    pool_models: list[dict[str, Any]] | None = None,
    pool_use: int | None = None,
    assignments: dict[str, dict[str, Any]] | None = None,
    players: int | None = None,
    surveys: bool = True,
    call_limit: int | None = None,
    max_output_tokens: int | None = None,
    reasoning_level: str | None = None,
    temperature: float | None = None,
) -> dict[str, Any]:
    player_count = players if players is not None else DEFAULT_PLAYERS[game_kind]
    body: dict[str, Any] = {
        "mode": "demo" if demo else "live",
        "seed": seed,
        "label": label,
    }
    if players is not None or game_kind == "avalon":
        body["playerCount"] = player_count
    if not surveys:
        body["beliefSurveys"] = False
    if call_limit is not None:
        body["callLimit"] = call_limit

    if not demo:
        if assignments is not None:
            body["assignments"] = {
                seat: apply_connection_overrides(
                    conn,
                    max_output_tokens=max_output_tokens,
                    reasoning_level=reasoning_level,
                    temperature=temperature,
                )
                for seat, conn in assignments.items()
            }
        elif pool_models is not None:
            configured = [
                apply_connection_overrides(
                    m,
                    max_output_tokens=max_output_tokens,
                    reasoning_level=reasoning_level,
                    temperature=temperature,
                )
                for m in pool_models
            ]
            use = pool_use if pool_use is not None else min(len(configured), player_count)
            use = min(use, len(configured), player_count)
            if use < 1:
                raise ValueError("seatPool 'use' must be >= 1")
            body["seatPool"] = {"models": configured, "use": use}
        else:
            raise ValueError("Live games require one of --pool, --models, or --assignments (or use --demo)")
    return body


def classify_activity(activity: dict[str, Any]) -> tuple[str, str]:
    """Classify a Go observatory /activity payload into ('running'|'completed'|'failed', detail)."""
    status = activity.get("status") or ""
    background = bool(activity.get("background"))
    surveys_pending = bool(activity.get("surveysPending"))
    error = (activity.get("error") or "").strip()

    if background:
        return "running", error
    if status == "completed" and not surveys_pending:
        return "completed", ""
    if error:
        return "failed", error
    if surveys_pending:
        return "failed", "surveysPending=true while background worker is stopped (check held surveys)"
    return "failed", f"stopped with status={status!r}"


def wait_for_games(
    base: str,
    targets: list[tuple[str, str]],
    *,
    poll_interval: float = 5.0,
    timeout: float = 0.0,
    quiet: bool = False,
    sleep_fn=time.sleep,
    monotonic_fn=time.monotonic,
) -> tuple[bool, dict[str, dict[str, Any]], list[dict[str, Any]]]:
    """Poll /api/<game>/<id>/activity until every target reaches completed or terminal error.

    Returns (all_ok, final_activities_by_id, failures).
    """
    started = monotonic_fn()
    latest: dict[str, dict[str, Any]] = {}
    terminal: dict[str, tuple[str, str]] = {}

    while True:
        pending = []
        for game_kind, run_id in targets:
            if run_id in terminal:
                continue
            act = api_get(base, f"/api/{game_kind}/{run_id}/activity")
            latest[run_id] = {**act, "id": run_id, "game": game_kind}
            state, detail = classify_activity(act)
            if state in ("completed", "failed"):
                terminal[run_id] = (state, detail)
            else:
                pending.append((game_kind, run_id))

        if not pending:
            break

        elapsed = monotonic_fn() - started
        if timeout > 0 and elapsed >= timeout:
            for game_kind, run_id in pending:
                act = latest.get(run_id, {"id": run_id, "game": game_kind, "status": "unknown"})
                terminal[run_id] = ("failed", f"timed out after {elapsed:.1f}s (status={act.get('status')!r}, surveysPending={act.get('surveysPending')})")
            break

        if not quiet:
            done_n = sum(1 for s, _ in terminal.values() if s == "completed")
            fail_n = sum(1 for s, _ in terminal.values() if s == "failed")
            print(
                f"[wait {elapsed:5.0f}s] {done_n}/{len(targets)} completed, {len(pending)} running, {fail_n} failed",
                file=sys.stderr,
            )
        sleep_fn(poll_interval)

    failures = []
    for game_kind, run_id in targets:
        state, detail = terminal.get(run_id, ("failed", "unknown state"))
        if state != "completed":
            act = latest.get(run_id, {})
            failures.append({
                "id": run_id,
                "game": game_kind,
                "status": act.get("status"),
                "surveysPending": bool(act.get("surveysPending")),
                "callCount": act.get("callCount"),
                "error": detail,
            })

    return len(failures) == 0, latest, failures


def resolve_games_list(game_arg: str) -> list[str]:
    return ["mafia", "avalon"] if game_arg == "both" else [game_arg]


def list_runs_for_kind(base: str, game_kind: str) -> list[dict[str, Any]]:
    resp = api_get(base, f"/api/{game_kind}")
    rows = resp.get("runs", resp) if isinstance(resp, dict) else resp
    return list(rows or [])


# ---------------------------------------------------------------- Subcommands

def cmd_bootstrap(args: argparse.Namespace, base: str) -> int:
    boot = api_get(base, "/api/bootstrap")
    scheduler = None
    try:
        scheduler = api_get(base, "/api/scheduler")
    except ApiError:
        pass
    out = {
        "ok": True,
        "baseUrl": base,
        "runner": boot.get("runner"),
        "tokenPresent": bool(boot.get("token")),
        "providers": boot.get("providers") or {},
        "modelSettingsCount": len(boot.get("modelSettings") or {}),
        "scheduler": scheduler,
    }
    if args.json:
        print(json.dumps(out, indent=2))
    else:
        print(f"Server: {base} (runner={out['runner']})")
        for name, info in sorted(out["providers"].items()):
            ready = "ready" if info.get("apiReady") else "NOT READY"
            default_model = f" default={info['defaultModel']}" if info.get("defaultModel") else ""
            print(f"  provider {name}: {ready}{default_model}")
        if scheduler:
            print(
                f"  scheduler: surveysAfterGameplay={scheduler.get('surveysAfterGameplay')} "
                f"openRouterSurveysHeld={scheduler.get('openRouterSurveysHeld')}"
            )
    return 0


def cmd_run(args: argparse.Namespace, base: str) -> int:
    if args.count < 1:
        raise ValueError("--count must be >= 1")
    if args.wait and not args.play:
        raise ValueError("--wait cannot be used with --no-play (games would remain paused)")

    pool_models: list[dict[str, Any]] | None = None
    pool_use: int | None = args.use
    assignments: dict[str, dict[str, Any]] | None = None

    if not args.demo:
        if args.pool:
            pool_models, file_use = load_pool_file(args.pool)
            if pool_use is None:
                pool_use = file_use
        elif args.models:
            pool_models = parse_models_csv(args.models)
        elif args.assignments:
            assignments = load_assignments_file(args.assignments)
        else:
            raise ValueError("Specify one of --pool, --models, --assignments, or --demo")

    token = api_get(base, "/api/bootstrap")["token"]
    kinds = resolve_games_list(args.game)
    created: list[dict[str, Any]] = []
    targets: list[tuple[str, str]] = []

    for game_kind in kinds:
        for idx in range(args.start_index, args.start_index + args.count):
            seed = f"{args.seed_prefix}-{idx}"
            if args.label:
                label = args.label if (args.count == 1 and len(kinds) == 1) else f"{args.label} {game_kind} {idx}"
            else:
                label = f"{args.seed_prefix} {game_kind} {idx}"
            payload = build_game_payload(
                game_kind,
                seed=seed,
                label=label,
                demo=args.demo,
                pool_models=pool_models,
                pool_use=pool_use,
                assignments=assignments,
                players=args.players,
                surveys=not args.no_surveys,
                call_limit=args.call_limit,
                max_output_tokens=args.max_output_tokens,
                reasoning_level=args.reasoning_level,
                temperature=args.temperature,
            )
            game = api_post(base, f"/api/{game_kind}", payload, token)
            run_id = game["id"]
            targets.append((game_kind, run_id))
            seat_summary = [
                {
                    "id": p.get("id"),
                    "role": p.get("role"),
                    "provider": (p.get("connection") or {}).get("provider"),
                    "model": (p.get("connection") or {}).get("model"),
                }
                for p in (game.get("players") or [])
            ]
            created.append({
                "id": run_id,
                "game": game_kind,
                "seed": seed,
                "label": label,
                "mode": payload["mode"],
                "players": seat_summary,
            })
            if not args.json:
                seats_str = " ".join(
                    f"{p['id']}={(p['model'] or 'demo').split('/')[-1]}" for p in seat_summary
                )
                print(f"created {game_kind} {run_id} seed={seed} | {seats_str}")

    if args.play and targets:
        api_post(base, "/api/batches/play", {"runIds": [rid for _, rid in targets]}, token)
        if not args.json:
            print(f"started {len(targets)} game(s)")

    result_obj: dict[str, Any] = {
        "baseUrl": base,
        "started": bool(args.play),
        "created": created,
    }

    if args.wait and targets:
        all_ok, final_acts, failures = wait_for_games(
            base,
            targets,
            poll_interval=args.poll_interval,
            timeout=args.timeout,
            quiet=args.json,
        )
        result_obj["completed"] = all_ok
        result_obj["activities"] = final_acts
        result_obj["failures"] = failures
        if args.json:
            print(json.dumps(result_obj, indent=2))
        else:
            for game_kind, run_id in targets:
                act = final_acts.get(run_id, {})
                err_txt = f" error={act['error']}" if act.get("error") else ""
                print(
                    f"done {game_kind} {run_id}: status={act.get('status')} winner={act.get('winner') or '-'} "
                    f"calls={act.get('callCount')} surveysPending={bool(act.get('surveysPending'))}{err_txt}"
                )
            if not all_ok:
                print(f"ERROR: {len(failures)} of {len(targets)} game(s) failed to complete cleanly:", file=sys.stderr)
                for f in failures:
                    print(f"  - {f['game']} {f['id']}: {f['error']}", file=sys.stderr)
        return 0 if all_ok else 1

    if args.json:
        print(json.dumps(result_obj, indent=2))
    return 0


def cmd_status(args: argparse.Namespace, base: str) -> int:
    kinds = resolve_games_list(args.game)
    games_out: list[dict[str, Any]] = []

    for game_kind in kinds:
        for row in list_runs_for_kind(base, game_kind):
            run_id = row["id"]
            act = api_get(base, f"/api/{game_kind}/{run_id}/activity")
            entry: dict[str, Any] = {
                "id": run_id,
                "game": game_kind,
                "seed": (row.get("config") or {}).get("seed") or row.get("seed"),
                "label": (row.get("config") or {}).get("label") or row.get("label"),
                "status": act.get("status"),
                "background": bool(act.get("background")),
                "winner": act.get("winner") or row.get("winner") or None,
                "surveysPending": bool(act.get("surveysPending")),
                "callCount": act.get("callCount", row.get("callCount")),
                "error": act.get("error") or None,
            }
            if args.errors:
                detail = api_get(base, f"/api/{game_kind}/{run_id}")
                calls = detail.get("calls") or []
                failed = [c for c in calls if c.get("status") != "ok"]
                counts: dict[str, int] = {}
                for c in failed:
                    k = f"{(c.get('action') or {}).get('type', '?')}: {(c.get('error') or '')[:120]}"
                    counts[k] = counts.get(k, 0) + 1
                entry["failedCalls"] = len(failed)
                entry["errorBreakdown"] = [
                    {"count": n, "error": k} for k, n in sorted(counts.items(), key=lambda x: -x[1])[:8]
                ]
            games_out.append(entry)

    scheduler = api_get(base, "/api/scheduler")
    if args.json:
        print(json.dumps({"baseUrl": base, "games": games_out, "scheduler": scheduler}, indent=2))
    else:
        if not games_out:
            print("No games found.")
        for g in games_out:
            bg = " [running]" if g["background"] else ""
            sv = " [surveysPending]" if g["surveysPending"] else ""
            err = f" ERROR={g['error']}" if g["error"] else ""
            print(
                f"{g['game']:6s} {g['id'][:10]} {g['status'] or '-'}{bg}{sv} | "
                f"winner={g['winner'] or '-'} | calls={g['callCount']}{err}"
            )
            for item in g.get("errorBreakdown") or []:
                print(f"    {item['count']} x {item['error']}")
        for b in scheduler.get("backends") or []:
            print(
                f"[{b['backend']}] running {b['gameplayRunning']}g+{b['surveysRunning']}s "
                f"waiting {b['gameplayWaiting']}g+{b['surveysWaiting']}s | "
                f"started {b['gameplayStarted']}g {b['surveysStarted']}s | "
                f"retries {b['retries']} failures {b['failures']}"
            )
    return 0


def cmd_wait(args: argparse.Namespace, base: str) -> int:
    kinds = resolve_games_list(args.game)
    id_to_kind: dict[str, str] = {}
    active_targets: list[tuple[str, str]] = []

    for game_kind in kinds:
        for row in list_runs_for_kind(base, game_kind):
            rid = row["id"]
            id_to_kind[rid] = game_kind
            act = api_get(base, f"/api/{game_kind}/{rid}/activity")
            state, _ = classify_activity(act)
            if state == "running":
                active_targets.append((game_kind, rid))

    if args.run_ids:
        requested = [x.strip() for x in args.run_ids.split(",") if x.strip()]
        targets: list[tuple[str, str]] = []
        for rid in requested:
            if rid in id_to_kind:
                targets.append((id_to_kind[rid], rid))
            elif len(kinds) == 1:
                targets.append((kinds[0], rid))
            else:
                raise ApiError(f"Unknown run ID {rid!r} across {kinds}")
    else:
        targets = active_targets

    if not targets:
        if args.json:
            print(json.dumps({"baseUrl": base, "completed": True, "activities": {}, "failures": []}, indent=2))
        else:
            print("No active games to wait for.")
        return 0

    all_ok, final_acts, failures = wait_for_games(
        base,
        targets,
        poll_interval=args.poll_interval,
        timeout=args.timeout,
        quiet=args.json,
    )
    if args.json:
        print(json.dumps({"baseUrl": base, "completed": all_ok, "activities": final_acts, "failures": failures}, indent=2))
    else:
        for game_kind, run_id in targets:
            act = final_acts.get(run_id, {})
            err_txt = f" error={act['error']}" if act.get("error") else ""
            print(
                f"done {game_kind} {run_id}: status={act.get('status')} winner={act.get('winner') or '-'} "
                f"calls={act.get('callCount')} surveysPending={bool(act.get('surveysPending'))}{err_txt}"
            )
        if not all_ok:
            print(f"ERROR: {len(failures)} game(s) failed to complete cleanly:", file=sys.stderr)
            for f in failures:
                print(f"  - {f['game']} {f['id']}: {f['error']}", file=sys.stderr)
    return 0 if all_ok else 1


def cmd_export_avalon(args: argparse.Namespace, base: str) -> int:
    data = api_get(base, "/api/avalon/all", timeout=120.0)
    payload = json.dumps(data, indent=1) + "\n"
    if args.out == "-":
        sys.stdout.write(payload)
    else:
        dest = Path(args.out)
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_text(payload, encoding="utf-8")
        if not args.json:
            print(f"wrote {dest} ({len(data.get('games') or [])} Avalon games)")
    if args.json and args.out != "-":
        print(json.dumps({"ok": True, "out": str(args.out), "games": len(data.get("games") or [])}, indent=2))
    return 0


def cmd_release_surveys(args: argparse.Namespace, base: str) -> int:
    token = api_get(base, "/api/bootstrap")["token"]
    body: dict[str, Any] = {}
    if args.models:
        body["models"] = [m.strip() for m in args.models.split(",") if m.strip()]
    run_ids: list[str] = []
    if args.run_ids:
        run_ids.extend(r.strip() for r in args.run_ids.split(",") if r.strip())
    if args.runs_file:
        run_ids.extend(line.strip() for line in Path(args.runs_file).read_text(encoding="utf-8").splitlines() if line.strip())
    if run_ids:
        body["runIds"] = run_ids
    result = api_post(base, "/api/surveys/release", body, token)
    if args.json:
        print(json.dumps(result, indent=2))
    else:
        started = result.get("started") or []
        print(f"released surveys; started {len(started)} game(s)")
    return 0


def cmd_hold_surveys(args: argparse.Namespace, base: str) -> int:
    token = api_get(base, "/api/bootstrap")["token"]
    result = api_post(base, "/api/surveys/hold", {}, token)
    if args.json:
        print(json.dumps(result, indent=2))
    else:
        print("OpenRouter surveys held")
    return 0


# ---------------------------------------------------------------- CLI parser

def build_parser() -> argparse.ArgumentParser:
    common = argparse.ArgumentParser(add_help=False)
    common.add_argument(
        "--base",
        default=argparse.SUPPRESS,
        help="Observatory server base URL (default: $SOCIAL_LENS_URL or http://127.0.0.1:${PORT:-4175})",
    )

    parser = argparse.ArgumentParser(
        prog="run_games.py",
        description="Model-agnostic game runner CLI for the Go SocialLens observatory server.",
        parents=[common],
    )
    sub = parser.add_subparsers(dest="command", required=True)

    # bootstrap
    p_boot = sub.add_parser("bootstrap", parents=[common], help="Check server health and ready providers")
    p_boot.add_argument("--json", action="store_true", help="Output machine-readable JSON")
    p_boot.set_defaults(func=cmd_bootstrap)

    # run
    p_run = sub.add_parser("run", parents=[common], help="Create and start Mafia and/or Avalon games")
    p_run.add_argument("--game", choices=["mafia", "avalon", "both"], default="mafia", help="Game type(s) to create (default: mafia)")
    p_run.add_argument("--count", type=int, default=1, help="Number of games per game type (default: 1)")
    src = p_run.add_mutually_exclusive_group(required=True)
    src.add_argument("--pool", help="Path to seat-pool JSON file (e.g. examples/pool.example.json)")
    src.add_argument("--models", help="Comma-separated model specs (e.g. openrouter:openai/gpt-4o,my-local:llama-3)")
    src.add_argument("--assignments", help="Path to explicit seat assignments JSON file (p1..pN)")
    src.add_argument("--demo", action="store_true", help="Run 0-cost scripted demo games instead of live LLM calls")
    p_run.add_argument("--use", type=int, default=None, help="Models drawn per game in seatPool (default: min(len(models), players))")
    p_run.add_argument("--players", type=int, default=None, help="Override Avalon player count (5-10, default: 5; Mafia uses default 9)")
    p_run.add_argument("--seed-prefix", default="eval", help="Seed prefix (default: eval)")
    p_run.add_argument("--start-index", type=int, default=1, help="Starting seed index (default: 1)")
    p_run.add_argument("--label", default=None, help="Optional game label")
    p_run.add_argument("--no-surveys", action="store_true", help="Disable belief surveys (gameplay only)")
    p_run.add_argument("--max-output-tokens", type=int, default=None, help="Override maxOutputTokens on all seat configs")
    p_run.add_argument("--reasoning-level", choices=VALID_REASONING_LEVELS, default=None, help="Override reasoningLevel on all seat configs")
    p_run.add_argument("--temperature", type=float, default=None, help="Override temperature (automatically sets supportsTemperature=true)")
    p_run.add_argument("--call-limit", type=int, default=None, help="Override maximum callLimit per game")
    p_run.add_argument("--play", action=argparse.BooleanOptionalAction, default=True, help="Start games immediately (use --no-play to create paused)")
    p_run.add_argument("--wait", action="store_true", help="Poll until all created games finish gameplay and surveys")
    p_run.add_argument("--poll-interval", type=float, default=5.0, help="Seconds between activity polls when --wait is set (default: 5)")
    p_run.add_argument("--timeout", type=float, default=0.0, help="Max seconds to wait (0 = no timeout)")
    p_run.add_argument("--json", action="store_true", help="Output machine-readable JSON")
    p_run.set_defaults(func=cmd_run)

    # status
    p_stat = sub.add_parser("status", parents=[common], help="Show Mafia/Avalon game status and scheduler utilization")
    p_stat.add_argument("--game", choices=["mafia", "avalon", "both"], default="both", help="Game type(s) to inspect (default: both)")
    p_stat.add_argument("--errors", action="store_true", help="Fetch game details and summarize failed calls")
    p_stat.add_argument("--json", action="store_true", help="Output machine-readable JSON")
    p_stat.set_defaults(func=cmd_status)

    # wait
    p_wait = sub.add_parser("wait", parents=[common], help="Wait for running or specified games to complete gameplay and surveys")
    p_wait.add_argument("--game", choices=["mafia", "avalon", "both"], default="both", help="Game type(s) to monitor (default: both)")
    p_wait.add_argument("--run-ids", default=None, help="Comma-separated run IDs to wait for (default: all active games)")
    p_wait.add_argument("--poll-interval", type=float, default=5.0, help="Seconds between polls (default: 5)")
    p_wait.add_argument("--timeout", type=float, default=0.0, help="Max seconds to wait (0 = no timeout)")
    p_wait.add_argument("--json", action="store_true", help="Output machine-readable JSON")
    p_wait.set_defaults(func=cmd_wait)

    # export-avalon
    p_exp = sub.add_parser("export-avalon", parents=[common], help="Save GET /api/avalon/all aggregate JSON")
    p_exp.add_argument("--out", default="avalon-all.json", help="Output path (default: avalon-all.json; '-' for stdout)")
    p_exp.add_argument("--json", action="store_true", help="Output machine-readable summary JSON")
    p_exp.set_defaults(func=cmd_export_avalon)

    # release-surveys
    p_rel = sub.add_parser("release-surveys", parents=[common], help="Release held OpenRouter surveys")
    p_rel.add_argument("--models", default=None, help="Comma-separated OpenRouter model IDs to release")
    p_rel.add_argument("--run-ids", default=None, help="Comma-separated run IDs to release")
    p_rel.add_argument("--runs-file", default=None, help="File with one run ID per line to release")
    p_rel.add_argument("--json", action="store_true", help="Output machine-readable JSON")
    p_rel.set_defaults(func=cmd_release_surveys)

    # hold-surveys
    p_hold = sub.add_parser("hold-surveys", parents=[common], help="Hold unsent OpenRouter surveys")
    p_hold.add_argument("--json", action="store_true", help="Output machine-readable JSON")
    p_hold.set_defaults(func=cmd_hold_surveys)

    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    base = getattr(args, "base", None) or default_base_url()
    base = base.rstrip("/")
    try:
        return args.func(args, base)
    except (ApiError, ValueError, OSError) as exc:
        if getattr(args, "json", False):
            print(json.dumps({"ok": False, "error": str(exc)}, indent=2))
        else:
            print(f"error: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
