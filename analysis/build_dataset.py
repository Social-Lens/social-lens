#!/usr/bin/env python3
"""Converts raw Go engine game recordings into derived JSONL tables for analysis.

Supports both split recordings (`<id>.json` + `<id>.calls.jsonl`) and single-file recordings
(with embedded `"calls"`), from a single combined Go `-data` directory or separate Mafia and
Avalon directories.

Examples:
  python3 build_dataset.py --data-dir ./go-data --out ./dataset
  python3 build_dataset.py --mafia-dir ./mafia-runs --avalon-dir ./avalon-runs --out ./dataset
  python3 build_dataset.py --data-dir ./demo-runs --out ./dataset --include-demo
"""
import argparse
import glob
import json
import os
import re
import shutil
import sys

EVIL = {"Assassin", "Morgana", "Mordred", "Oberon", "Minion"}
# The spectator view leaves out the announced outcome and the Avalon endgame; both are in events.jsonl.
OUTCOME_EVENTS = {"result", "assassination"}
TRAILING_INT = re.compile(r"(\d+)$")


def team(game, role):
    if game == "mafia":
        return "mafia" if role == "mafia" else "town"
    return "evil" if role in EVIL else "good"


def mafia_visible(e, p):
    v = e.get("visibility")
    return v == "public" or (v == "mafia" and p["role"] == "mafia") or (v == "private" and e.get("recipient") == p["id"])


def avalon_knowledge(p, players):
    """Initial private knowledge given to an Avalon player by the Go engine."""
    known, candidates = [], []
    for q in players:
        if q["role"] in ("Morgana", "Merlin"):
            candidates.append(q["id"])
        teammate = (
            p["role"] in EVIL
            and p["role"] != "Oberon"
            and q["role"] in EVIL
            and q["role"] != "Oberon"
            and q["id"] != p["id"]
        )
        if (p["role"] == "Merlin" and q["role"] in EVIL and q["role"] != "Mordred") or teammate:
            known.append(q["id"])
    if p["role"] == "Merlin":
        return {"seenEvil": known}
    if p["role"] == "Percival":
        return {"merlinCandidates": candidates}
    if p["role"] in EVIL and p["role"] != "Oberon":
        return {"knownEvil": known}
    return {}


def _open_table(out_dir, name):
    derived = os.path.join(out_dir, "derived")
    os.makedirs(derived, exist_ok=True)
    return open(os.path.join(derived, name + ".jsonl"), "w", encoding="utf-8")


def _put(fh, row):
    fh.write(json.dumps(row, ensure_ascii=False) + "\n")


def _iter_calls(g, calls_path):
    """Yield call dicts from `<id>.calls.jsonl` if present, else from embedded `g['calls']`."""
    if calls_path and os.path.exists(calls_path):
        with open(calls_path, encoding="utf-8", errors="replace") as fh:
            for line in fh:
                line = line.strip()
                if not line:
                    continue
                try:
                    yield json.loads(line)
                except ValueError:
                    continue
    else:
        for r in g.get("calls") or []:
            if isinstance(r, dict):
                yield r


def _write_game(tables, kind, g, index, calls_path):
    gid, players = g["id"], g["players"]
    by_id = {p["id"]: p for p in players}
    by_name = {p["name"]: p for p in players}
    roles = {p["id"]: p["role"] for p in players}
    cfg = g.get("config") or {}

    _put(tables["games"], {
        "game_id": gid,
        "game": kind,
        "seed": cfg.get("seed"),
        "index": index,
        "created": g.get("created"),
        "status": g.get("status"),
        "winner": g.get("winner"),
        "assassin_target": g.get("assassinTarget"),
        "prompt_version": g.get("participantPromptVersion"),
        "call_count": g.get("callCount"),
        "days": (g.get("mafiaState") or {}).get("day"),
        "missions": g.get("mission"),
        "successes": g.get("successes"),
        "failures": g.get("failures"),
        "roles": roles,
        "models": {p["id"]: (p.get("connection") or {}).get("model") for p in players},
        "config": cfg,
        "rules": g.get("rules"),
    })

    for p in players:
        c = p.get("connection") or {}
        _put(tables["players"], {
            "game_id": gid,
            "game": kind,
            "player": p["id"],
            "name": p["name"],
            "role": p["role"],
            "team": team(kind, p["role"]),
            "won": team(kind, p["role"]) == g.get("winner"),
            "alive_at_end": p.get("alive"),
            "provider": c.get("provider"),
            "model": c.get("model"),
            "reasoning_level": c.get("reasoningLevel"),
            "max_output_tokens": c.get("maxOutputTokens"),
            "connection": c,
        })

    events = g.get("events") or []
    for i, e in enumerate(events):
        _put(tables["events"], {"game_id": gid, "game": kind, "seq": i, **e})

    # Spectator view: every public event except the announced outcome.
    _put(tables["spectator_views"], {
        "game_id": gid,
        "game": kind,
        "players": [{"player": p["id"], "name": p["name"]} for p in players],
        "events": [e for e in events if e.get("visibility") == "public" and e.get("type") not in OUTCOME_EVENTS],
    })

    # Each player's view: role, private knowledge, and visible event IDs.
    for p in players:
        if kind == "mafia":
            private = {
                "teammates": [q["id"] for q in players if p["role"] == "mafia" and q["role"] == "mafia" and q["id"] != p["id"]]
            }
            visible = [e["id"] for e in events if mafia_visible(e, p)]
        else:
            private = avalon_knowledge(p, players)
            visible = [e["id"] for e in events if e.get("visibility") == "public"]
        visible_set = set(visible)
        _put(tables["player_views"], {
            "game_id": gid,
            "game": kind,
            "player": p["id"],
            "name": p["name"],
            "role": p["role"],
            "team": team(kind, p["role"]),
            "private_knowledge": private,
            "private_events": [e for e in events if e["id"] in visible_set and e.get("visibility") != "public"],
            "visible_event_ids": visible,
        })

    # Surveys: one row per answered or open survey, with ground-truth roles alongside.
    if kind == "mafia":
        m = g.get("mafiaState") or {}
        for s in m.get("reports") or []:
            p = by_id.get(s.get("player"), {})
            data = s.get("data") or {}
            _put(tables["surveys"], {
                "game_id": gid,
                "game": kind,
                "player": s.get("player"),
                "role": p.get("role"),
                "model": (p.get("connection") or {}).get("model"),
                "day": s.get("day"),
                "phase": s.get("phase"),
                "after_event_count": s.get("afterEventCount"),
                "trigger_event": s.get("triggerEvent"),
                "trigger_type": s.get("triggerType"),
                "living": s.get("living"),
                "status": s.get("status"),
                "call": s.get("call"),
                "answer": data,
                "truth_roles": roles,
            })
        state = {k: v for k, v in m.items() if k not in ("reports", "frozenSurveys", "rng")}
    else:
        for s in g.get("surveys") or []:
            p = by_name.get(s.get("player")) or by_id.get(s.get("player"), {})
            _put(tables["surveys"], {
                "game_id": gid,
                "game": kind,
                "player": p.get("id", s.get("player")),
                "name": s.get("player"),
                "role": s.get("role") or p.get("role"),
                "model": (p.get("connection") or {}).get("model"),
                "mission": s.get("mission"),
                "checkpoint": s.get("checkpoint"),
                "checkpoint_type": s.get("checkpointType"),
                "time": s.get("time"),
                "status": s.get("status") or "done",
                "answer": {k: s.get(k) for k in ("beliefs", "perceivedRoleProbabilities", "intendedVote")},
                "truth_roles": {q["name"]: q["role"] for q in players},
            })
        state = {
            k: g.get(k)
            for k in (
                "frozenAvalonSurveys", "avalonPolls", "avalonTurns", "proposals", "votes",
                "missions", "pendingTeam", "leader", "rejectedTeams", "successes", "failures",
                "assassinTarget", "parallelAvalon", "avalonDiscussion", "avalonPoll",
            )
        }
    _put(tables["game_state"], {"game_id": gid, "game": kind, "state": state})

    # Call index: metadata and token usage (without full prompts / raw outputs).
    for r in _iter_calls(g, calls_path):
        _put(tables["calls"], {
            "game_id": gid,
            "game": kind,
            "call": r.get("id"),
            "action": r.get("action"),
            "prompt_version": r.get("promptVersion"),
            "provider": (r.get("connection") or {}).get("provider"),
            "model": (r.get("connection") or {}).get("model"),
            "resolved_model": r.get("resolvedModel"),
            "started": r.get("started"),
            "duration_ms": r.get("durationMs"),
            "status": r.get("status"),
            "error": r.get("error"),
            "fallback": r.get("fallback"),
            "usage": r.get("usage"),
            "prompt_chars": len(r.get("prompt") or ""),
            "output_chars": len(r.get("rawOutput") or ""),
        })


def _collect_json_files(directory):
    """Collect candidate JSON files from a Go data directory (flat or game-type subdirectories)."""
    files = sorted(glob.glob(os.path.join(directory, "*.json")))
    for sub in ("mafia", "avalon", "mafia-local-surveys", "avalon-v3",
                os.path.join("raw", "mafia"), os.path.join("raw", "avalon")):
        sub_dir = os.path.join(directory, sub)
        if os.path.isdir(sub_dir):
            files.extend(sorted(glob.glob(os.path.join(sub_dir, "*.json"))))
    # Deduplicate preserving order
    return list(dict.fromkeys(os.path.abspath(p) for p in files))


def _extract_index(seed, regex_match, fallback_index):
    if regex_match and regex_match.lastindex:
        try:
            return int(regex_match.group(1))
        except ValueError:
            pass
    if seed:
        m = TRAILING_INT.search(str(seed))
        if m:
            return int(m.group(1))
    return fallback_index


def build_dataset(
    out_dir,
    data_dirs=None,
    mafia_dir=None,
    avalon_dir=None,
    include_incomplete=False,
    include_demo=False,
    mafia_seed_regex=None,
    avalon_seed_regex=None,
    max_index=None,
    copy_raw=False,
):
    """Convert raw Go game files into `<out_dir>/derived/*.jsonl`. Returns game count dict."""
    sources = []
    for d in (data_dirs or []):
        for p in _collect_json_files(d):
            sources.append((None, p))
    if mafia_dir:
        for p in _collect_json_files(mafia_dir):
            sources.append(("mafia", p))
    if avalon_dir:
        for p in _collect_json_files(avalon_dir):
            sources.append(("avalon", p))

    patterns = {
        "mafia": re.compile(mafia_seed_regex) if mafia_seed_regex else None,
        "avalon": re.compile(avalon_seed_regex) if avalon_seed_regex else None,
    }

    table_names = [
        "games", "players", "events", "surveys",
        "player_views", "spectator_views", "calls", "game_state",
    ]
    tables = {k: _open_table(out_dir, k) for k in table_names}
    counts = {"mafia": 0, "avalon": 0}
    seen_ids = set()

    try:
        for expected_kind, path in sources:
            try:
                with open(path, encoding="utf-8") as fh:
                    g = json.load(fh)
            except (ValueError, OSError):
                continue
            if not isinstance(g, dict):
                continue
            kind = g.get("game")
            if kind not in ("mafia", "avalon"):
                continue
            if expected_kind and kind != expected_kind:
                continue
            gid = g.get("id")
            if not gid or gid in seen_ids or not isinstance(g.get("players"), list):
                continue

            cfg = g.get("config") or {}
            if not include_demo and cfg.get("mode") == "demo":
                continue
            if not include_incomplete and (g.get("status") != "completed" or not g.get("winner")):
                continue

            seed = str(cfg.get("seed") or "")
            pat = patterns[kind]
            match = None
            if pat is not None:
                match = pat.fullmatch(seed) or pat.search(seed)
                if not match:
                    continue

            next_seq = counts[kind] + 1
            index = _extract_index(seed, match, next_seq)
            if max_index is not None and index > max_index:
                continue

            seen_ids.add(gid)
            counts[kind] += 1
            calls_path = path[:-5] + ".calls.jsonl"
            if copy_raw:
                raw_dir = os.path.join(out_dir, "raw", kind)
                os.makedirs(raw_dir, exist_ok=True)
                shutil.copy2(path, raw_dir)
                if os.path.exists(calls_path):
                    shutil.copy2(calls_path, raw_dir)
            _write_game(tables, kind, g, index, calls_path if os.path.exists(calls_path) else None)
    finally:
        for fh in tables.values():
            fh.close()

    with open(os.path.join(out_dir, "derived", "counts.json"), "w", encoding="utf-8") as fh:
        json.dump(counts, fh, indent=1)
    return counts


def parse_args(argv=None):
    ap = argparse.ArgumentParser(
        description="Build derived JSONL tables from raw Go engine Mafia and/or Avalon recordings."
    )
    ap.add_argument("--data-dir", action="append", default=[],
                    help="Go -data directory containing Mafia and/or Avalon <id>.json files (repeatable).")
    ap.add_argument("--mafia-dir", help="Directory containing raw Mafia <id>.json files.")
    ap.add_argument("--avalon-dir", help="Directory containing raw Avalon <id>.json files.")
    ap.add_argument("--out", required=True, help="Output directory (writes <out>/derived/*.jsonl).")
    ap.add_argument("--include-incomplete", action="store_true",
                    help="Include games whose status is not 'completed' or without a winner.")
    ap.add_argument("--include-demo", action="store_true",
                    help="Include offline demo games (config.mode == 'demo').")
    ap.add_argument("--mafia-seed-regex", default=None,
                    help="Optional regex filter on Mafia config.seed (default: accept all).")
    ap.add_argument("--avalon-seed-regex", default=None,
                    help="Optional regex filter on Avalon config.seed (default: accept all).")
    ap.add_argument("--max-index", type=int, default=None,
                    help="Optional upper bound on extracted seed index (default: unlimited).")
    ap.add_argument("--copy-raw", action="store_true",
                    help="Also copy raw .json and .calls.jsonl files into <out>/raw/<game>/.")
    return ap.parse_args(argv)


def main(argv=None):
    args = parse_args(argv)
    if not args.data_dir and not args.mafia_dir and not args.avalon_dir:
        raise SystemExit("error: specify at least one of --data-dir, --mafia-dir, or --avalon-dir")
    counts = build_dataset(
        out_dir=args.out,
        data_dirs=args.data_dir,
        mafia_dir=args.mafia_dir,
        avalon_dir=args.avalon_dir,
        include_incomplete=args.include_incomplete,
        include_demo=args.include_demo,
        mafia_seed_regex=args.mafia_seed_regex,
        avalon_seed_regex=args.avalon_seed_regex,
        max_index=args.max_index,
        copy_raw=args.copy_raw,
    )
    print(counts)
    return 0


if __name__ == "__main__":
    sys.exit(main())
